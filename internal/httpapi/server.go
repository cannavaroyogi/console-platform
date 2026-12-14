// Package httpapi exposes the REST + WebSocket API and serves the embedded UI.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"devconsole/internal/audit"
	"devconsole/internal/auth"
	"devconsole/internal/cluster"
	"devconsole/internal/config"
	"devconsole/internal/crypto"
	"devconsole/internal/jenkins"
	"devconsole/internal/kv"
	"devconsole/internal/rbac"
	"devconsole/internal/store"
)

type Server struct {
	Cfg      *config.Config
	Log      *slog.Logger
	St       *store.Store
	Sealer   *crypto.Sealer
	KP       *crypto.FileKeyProvider
	KV       kv.KV
	Auth     *auth.Service
	RBAC     *rbac.Resolver
	Clusters *cluster.Manager
	Audit    *audit.Logger
	UI       fs.FS

	jkMu     sync.Mutex
	jkClient *jenkins.Client
	jkSource string
	jkLoaded bool

	streamsMu sync.Mutex
	execCount map[int64]int
	logCount  map[int64]int
}

var (
	mReq = promauto.NewCounterVec(prometheus.CounterOpts{Name: "devconsole_http_requests_total", Help: "HTTP requests"}, []string{"route", "method", "code"})
	mDur = promauto.NewHistogramVec(prometheus.HistogramOpts{Name: "devconsole_http_request_duration_seconds", Help: "HTTP latency",
		Buckets: prometheus.DefBuckets}, []string{"route", "method"})
	mExec       = promauto.NewGauge(prometheus.GaugeOpts{Name: "devconsole_exec_sessions_active", Help: "Active exec sessions"})
	mLogs       = promauto.NewGauge(prometheus.GaugeOpts{Name: "devconsole_log_streams_active", Help: "Active log streams"})
	mLoginFail  = promauto.NewCounter(prometheus.CounterOpts{Name: "devconsole_login_failures_total", Help: "Failed logins (password or 2FA)"})
	mK8sErr     = promauto.NewCounterVec(prometheus.CounterOpts{Name: "devconsole_k8s_errors_total", Help: "Errors from Kubernetes APIs"}, []string{"cluster"})
	mJenkinsErr = promauto.NewCounter(prometheus.CounterOpts{Name: "devconsole_jenkins_errors_total", Help: "Errors from Jenkins"})
)

type ctxKey int

const (
	keyUser ctxKey = iota
	keySession
)

func userFrom(r *http.Request) *store.User {
	u, _ := r.Context().Value(keyUser).(*store.User)
	return u
}
func sessionFrom(r *http.Request) *store.Session {
	s, _ := r.Context().Value(keySession).(*store.Session)
	return s
}

func (s *Server) Router() http.Handler {
	s.execCount, s.logCount = map[int64]int{}, map[int64]int{}
	r := chi.NewRouter()
	r.Use(middleware.RequestID, s.recoverer, securityHeaders, s.metrics)

	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	r.Get("/readyz", s.readyz)

	r.Route("/api", func(r chi.Router) {
		r.Use(noStore)
		r.Post("/auth/login", s.login)
		r.Group(func(r chi.Router) { // mfa_pending sessions allowed
			r.Use(s.requireSession(false))
			r.Post("/auth/mfa/verify", s.mfaVerify)
			r.Post("/auth/mfa/backup", s.mfaBackup)
			r.Get("/auth/mfa/enroll", s.mfaEnrollStart)
			r.Post("/auth/mfa/enroll", s.mfaEnrollConfirm)
			r.Post("/auth/logout", s.logout)
			r.Get("/auth/state", s.authState)
		})
		r.Group(func(r chi.Router) {
			r.Use(s.requireSession(true), s.csrf)
			r.Get("/me", s.me)
			r.Get("/me/sessions", s.mySessions)
			r.Delete("/me/sessions/{sid}", s.revokeMySession)
			r.Get("/me/devices", s.myDevices)
			r.Delete("/me/devices/{did}", s.revokeMyDevice)
			r.Post("/me/password", s.changePassword)
			r.Post("/me/backup-codes", s.regenBackupCodes)

			r.Get("/clusters", s.listMyClusters)
			r.Route("/clusters/{cid}", func(r chi.Router) {
				r.Get("/namespaces", s.listNamespaces)
				r.Route("/namespaces/{ns}", func(r chi.Router) {
					r.Get("/topology", s.topology)
					r.Get("/topology/watch", s.topologyWatch)
					r.Get("/resources/{kind}/{name}/describe", s.describe)
					r.Get("/resources/{kind}/{name}/yaml", s.yaml)
					r.Get("/resources/{kind}/{name}/events", s.events)
					r.Get("/pods", s.listPods)
					r.Get("/pods/{pod}/exec", s.execWS)
					r.Get("/logs", s.logsWS)
					r.Get("/deployments/{name}/rollout", s.rollout)
					r.Post("/deployments/{name}/restart", s.restart)
					r.Post("/deployments/{name}/scale", s.scale)
				})
			})

			r.Route("/jenkins", func(r chi.Router) {
				r.Get("/status", s.jenkinsStatus)
				r.Get("/services", s.jenkinsServices)
				r.Get("/services/{svc}/jobs", s.jenkinsJobs)
				r.Get("/services/{svc}/deployments", s.jenkinsDeployments)
				r.Get("/services/{svc}/jobs/{job}", s.jenkinsJob)
				r.Get("/services/{svc}/jobs/{job}/builds/{n}/stages", s.jenkinsStages)
				r.Get("/services/{svc}/jobs/{job}/builds/{n}/console", s.jenkinsConsoleWS)
				r.Post("/services/{svc}/jobs/{job}/build", s.jenkinsBuild)
				r.Post("/services/{svc}/jobs/{job}/builds/{n}/abort", s.jenkinsAbort)
				r.Post("/services/{svc}/scan", s.jenkinsScan)
			})

			r.Route("/admin", func(r chi.Router) {
				r.Use(requireAdmin)
				r.Get("/users", s.adminListUsers)
				r.Post("/users", s.adminCreateUser)
				r.Put("/users/{uid}", s.adminUpdateUser)
				r.Delete("/users/{uid}", s.adminDeleteUser)
				r.Post("/users/{uid}/reset-mfa", s.adminResetMFA)
				r.Post("/users/{uid}/password", s.adminSetPassword)
				r.Get("/groups", s.adminListGroups)
				r.Post("/groups", s.adminCreateGroup)
				r.Put("/groups/{gid}", s.adminUpdateGroup)
				r.Delete("/groups/{gid}", s.adminDeleteGroup)
				r.Get("/clusters", s.adminListClusters)
				r.Post("/clusters", s.adminCreateCluster)
				r.Post("/clusters/inspect", s.adminInspectKubeconfig)
				r.Put("/clusters/{cid}", s.adminUpdateCluster)
				r.Delete("/clusters/{cid}", s.adminDeleteCluster)
				r.Post("/clusters/{cid}/test", s.adminTestCluster)
				r.Post("/clusters/{cid}/rotate", s.adminRotateCluster)
				r.Get("/clusters/{cid}/bindings", s.adminListBindings)
				r.Post("/clusters/{cid}/bindings", s.adminCreateBinding)
				r.Put("/clusters/{cid}/bindings/{bid}", s.adminUpdateBinding)
				r.Delete("/clusters/{cid}/bindings/{bid}", s.adminDeleteBinding)
				r.Get("/integrations", s.adminListIntegrations)
				r.Post("/integrations", s.adminCreateIntegration)
				r.Put("/integrations/{iid}", s.adminUpdateIntegration)
				r.Delete("/integrations/{iid}", s.adminDeleteIntegration)
				r.Get("/audit-logs", s.adminAuditLogs)
				r.Get("/audit-logs/verify", s.adminAuditVerify)
				r.Get("/exec-sessions", s.adminExecSessions)
				r.Get("/exec-sessions/{eid}/recording", s.adminExecRecording)
				r.Post("/kek/rewrap", s.adminRewrap)
			})
		})
		r.NotFound(func(w http.ResponseWriter, _ *http.Request) { httpError(w, http.StatusNotFound, "not found") })
	})

	r.Handle("/*", s.static())
	return r
}

// ---- middleware ----

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}

func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil && v != http.ErrAbortHandler {
				s.Log.Error("panic", "err", v, "path", r.URL.Path)
				httpError(w, http.StatusInternalServerError, "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) metrics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		route := chi.RouteContext(r.Context()).RoutePattern()
		if route == "" || route == "/*" {
			route = "static"
		}
		mReq.WithLabelValues(route, r.Method, strconv.Itoa(ww.Status())).Inc()
		mDur.WithLabelValues(route, r.Method).Observe(time.Since(start).Seconds())
		if strings.HasPrefix(r.URL.Path, "/api/") {
			s.Log.Debug("request", "method", r.Method, "route", route, "status", ww.Status(), "dur_ms", time.Since(start).Milliseconds())
		}
	})
}

func (s *Server) requireSession(mfa bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := r.Cookie(auth.SessionCookie)
			if err != nil {
				httpError(w, http.StatusUnauthorized, "not authenticated")
				return
			}
			se, u, err := s.Auth.Authenticate(r.Context(), c.Value, mfa)
			if err != nil {
				s.clearCookie(w, auth.SessionCookie)
				httpError(w, http.StatusUnauthorized, "not authenticated")
				return
			}
			ctx := context.WithValue(context.WithValue(r.Context(), keyUser, u), keySession, se)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// csrf requires X-CSRF-Token on state-changing requests (cookie is also SameSite=Strict).
func (s *Server) csrf(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if !s.Auth.CheckCSRF(sessionFrom(r), r.Header.Get("X-CSRF-Token")) {
				httpError(w, http.StatusForbidden, "invalid CSRF token")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u := userFrom(r); u == nil || u.Role != "admin" {
			httpError(w, http.StatusForbidden, "admin only")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := s.St.Ping(ctx); err != nil {
		http.Error(w, "database: "+err.Error(), http.StatusServiceUnavailable)
		return
	}
	if err := s.KV.Ping(ctx); err != nil {
		http.Error(w, "kv: "+err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.Write([]byte("ready"))
}

// ---- static UI (Next.js static export, embedded) ----

func (s *Server) static() http.Handler {
	files := http.FileServer(http.FS(s.UI))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		try := []string{p, path.Join(p, "index.html"), p + ".html"}
		if p == "" || p == "." {
			try = []string{"index.html"}
		}
		for _, t := range try {
			if st, err := fs.Stat(s.UI, t); err == nil && !st.IsDir() {
				if strings.HasPrefix(t, "_next/static/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				} else {
					w.Header().Set("Cache-Control", "no-cache")
				}
				r2 := r.Clone(r.Context())
				r2.URL.Path = "/" + t
				if strings.HasSuffix(t, "index.html") {
					// FileServer redirects */index.html; serve content directly.
					b, _ := fs.ReadFile(s.UI, t)
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					w.Write(b)
					return
				}
				files.ServeHTTP(w, r2)
				return
			}
		}
		if b, err := fs.ReadFile(s.UI, "404.html"); err == nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			w.Write(b)
			return
		}
		http.NotFound(w, r)
	})
}

// ---- helpers ----

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func httpError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 2<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func pathID(r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, name), 10, 64)
	return id, err == nil && id > 0
}

// k8sError maps Kubernetes API errors to HTTP responses.
func (s *Server) k8sError(w http.ResponseWriter, clusterName string, err error) {
	var se *apierrors.StatusError
	switch {
	case apierrors.IsForbidden(err):
		httpError(w, http.StatusForbidden, "Kubernetes RBAC denied: "+err.Error()+
			". This namespace is not opened to Dev Console on this cluster: a cluster admin must bind ClusterRole devconsole-developer"+
			" to group \"devconsole:developers\" in it (see deploy/cluster-bootstrap/namespace-rolebinding.example.yaml).")
	case apierrors.IsNotFound(err):
		httpError(w, http.StatusNotFound, err.Error())
	case apierrors.IsConflict(err):
		httpError(w, http.StatusConflict, err.Error())
	case errors.As(err, &se):
		mK8sErr.WithLabelValues(clusterName).Inc()
		httpError(w, int(se.ErrStatus.Code), err.Error())
	default:
		mK8sErr.WithLabelValues(clusterName).Inc()
		httpError(w, http.StatusBadGateway, err.Error())
	}
}

func (s *Server) clientIP(r *http.Request) string {
	if h := s.Cfg.ClientIPHeader; h != "" {
		if v := r.Header.Get(h); v != "" {
			parts := strings.Split(v, ",")
			ip := strings.TrimSpace(parts[len(parts)-1])
			if net.ParseIP(ip) != nil {
				return ip
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) setCookie(w http.ResponseWriter, name, val string, exp time.Time) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: val, Path: "/", Expires: exp, HttpOnly: true,
		Secure: s.Cfg.CookieSecure, SameSite: http.SameSiteStrictMode})
}

func (s *Server) clearCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: s.Cfg.CookieSecure, SameSite: http.SameSiteStrictMode})
}

func (s *Server) audit(r *http.Request, e audit.Entry) {
	if u := userFrom(r); u != nil && e.ActorID == nil {
		id := u.ID
		e.ActorID, e.ActorEmail = &id, u.Email
	}
	if e.IP == "" {
		e.IP = s.clientIP(r)
	}
	s.Audit.Record(r.Context(), e)
}

func ptr[T any](v T) *T { return &v }

// acquire enforces per-user concurrent stream limits (per replica).
func (s *Server) acquire(m map[int64]int, user int64, max int) (func(), bool) {
	s.streamsMu.Lock()
	defer s.streamsMu.Unlock()
	if m[user] >= max {
		return nil, false
	}
	m[user]++
	return func() {
		s.streamsMu.Lock()
		m[user]--
		s.streamsMu.Unlock()
	}, true
}
