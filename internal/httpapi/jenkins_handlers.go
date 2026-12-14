package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	"k8s.io/apimachinery/pkg/labels"

	"devconsole/internal/audit"
	"devconsole/internal/crypto"
	"devconsole/internal/jenkins"
	"devconsole/internal/rbac"
	"devconsole/internal/topology"
)

// jenkins returns the active client: an integration stored (encrypted) in the
// DB takes precedence over the bootstrap env/file configuration.
func (s *Server) jenkins(ctx context.Context) (*jenkins.Client, string) {
	s.jkMu.Lock()
	defer s.jkMu.Unlock()
	if s.jkLoaded {
		return s.jkClient, s.jkSource
	}
	s.jkLoaded = true
	s.jkClient, s.jkSource = nil, "none"
	if list, err := s.St.ListIntegrations(ctx); err == nil {
		for _, in := range list {
			if in.Type != "jenkins" {
				continue
			}
			tok, err := s.Sealer.Open(in.TokenEnc, crypto.AAD("integrations", "token_enc", in.ID))
			if err != nil {
				s.Log.Error("decrypt jenkins token", "err", err)
				continue
			}
			c, err := jenkins.New(in.BaseURL, in.Username, string(tok), s.Cfg.JenkinsCAFile, s.KV, s.Cfg.JenkinsCacheTTL)
			if err == nil {
				s.jkClient, s.jkSource = c, "integration:"+in.Name
				return s.jkClient, s.jkSource
			}
		}
	}
	if s.Cfg.JenkinsURL != "" && s.Cfg.JenkinsAPIToken != "" {
		c, err := jenkins.New(s.Cfg.JenkinsURL, s.Cfg.JenkinsUser, s.Cfg.JenkinsAPIToken, s.Cfg.JenkinsCAFile, s.KV, s.Cfg.JenkinsCacheTTL)
		if err != nil {
			s.Log.Error("jenkins client", "err", err)
		} else {
			s.jkClient, s.jkSource = c, "env"
		}
	}
	return s.jkClient, s.jkSource
}

func (s *Server) resetJenkins() {
	s.jkMu.Lock()
	s.jkLoaded = false
	s.jkMu.Unlock()
}

func (s *Server) jk(w http.ResponseWriter, r *http.Request) *jenkins.Client {
	c, _ := s.jenkins(r.Context())
	if c == nil {
		httpError(w, http.StatusServiceUnavailable, "Jenkins is not configured")
	}
	return c
}

func (s *Server) jenkinsErr(w http.ResponseWriter, err error) {
	mJenkinsErr.Inc()
	var ae *jenkins.APIError
	if errors.As(err, &ae) {
		code := http.StatusBadGateway
		if ae.Status == 404 {
			code = 404
		}
		httpError(w, code, err.Error())
		return
	}
	httpError(w, http.StatusBadGateway, "jenkins: "+err.Error())
}

var jobNameRe = regexp.MustCompile(`^[^\x00-\x1f]{1,200}$`)

func (s *Server) jenkinsStatus(w http.ResponseWriter, r *http.Request) {
	c, src := s.jenkins(r.Context())
	if c == nil {
		writeJSON(w, http.StatusOK, map[string]any{"configured": false})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	ver, err := c.Ping(ctx)
	out := map[string]any{"configured": true, "url": c.BaseURL, "source": src, "connected": err == nil, "version": ver}
	if err != nil {
		out["error"] = err.Error()
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) jenkinsServices(w http.ResponseWriter, r *http.Request) {
	c := s.jk(w, r)
	if c == nil {
		return
	}
	list, err := c.Services(r.Context())
	if err != nil {
		s.jenkinsErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) jenkinsJobs(w http.ResponseWriter, r *http.Request) {
	c := s.jk(w, r)
	if c == nil {
		return
	}
	list, err := c.Jobs(r.Context(), chi.URLParam(r, "svc"))
	if err != nil {
		s.jenkinsErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) jenkinsJob(w http.ResponseWriter, r *http.Request) {
	c := s.jk(w, r)
	if c == nil {
		return
	}
	d, err := c.Job(r.Context(), chi.URLParam(r, "svc"), chi.URLParam(r, "job"))
	if err != nil {
		s.jenkinsErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) jenkinsStages(w http.ResponseWriter, r *http.Request) {
	c := s.jk(w, r)
	if c == nil {
		return
	}
	n, err := strconv.Atoi(chi.URLParam(r, "n"))
	if err != nil {
		httpError(w, http.StatusBadRequest, "bad build number")
		return
	}
	d, err := c.Stages(r.Context(), chi.URLParam(r, "svc"), chi.URLParam(r, "job"), n)
	if err != nil {
		s.jenkinsErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) jenkinsConsoleWS(w http.ResponseWriter, r *http.Request) {
	c := s.jk(w, r)
	if c == nil {
		return
	}
	n, err := strconv.Atoi(chi.URLParam(r, "n"))
	if err != nil {
		httpError(w, http.StatusBadRequest, "bad build number")
		return
	}
	svc, job := chi.URLParam(r, "svc"), chi.URLParam(r, "job")
	conn, err := acceptWS(w, r)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx := conn.CloseRead(r.Context())
	var off int64
	for {
		text, next, more, err := c.ProgressiveText(ctx, svc, job, n, off)
		if err != nil {
			msg, _ := json.Marshal(map[string]any{"type": "error", "error": err.Error()})
			_ = conn.Write(ctx, websocket.MessageText, msg)
			return
		}
		if text != "" {
			msg, _ := json.Marshal(map[string]any{"type": "text", "text": text})
			if err := conn.Write(ctx, websocket.MessageText, msg); err != nil {
				return
			}
		}
		off = next
		if !more {
			msg, _ := json.Marshal(map[string]any{"type": "end"})
			_ = conn.Write(ctx, websocket.MessageText, msg)
			conn.Close(websocket.StatusNormalClosure, "")
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(1500 * time.Millisecond):
		}
	}
}

type mappedDeployment struct {
	ClusterID   int64  `json:"cluster_id"`
	ClusterName string `json:"cluster_name"`
	Environment string `json:"environment"`
	Namespace   string `json:"namespace"`
	Name        string `json:"name"`
	CanDeploy   bool   `json:"can_deploy"`
}

// mappedDeployments finds deployments annotated devconsole/jenkins-job=<svc>
// in clusters/namespaces the user can view.
func (s *Server) mappedDeployments(ctx context.Context, r *http.Request, svc string) ([]mappedDeployment, map[int64]*rbac.Access) {
	out := []mappedDeployment{}
	m, err := s.RBAC.ForUser(ctx, userFrom(r))
	if err != nil {
		return out, nil
	}
	for cid, acc := range m {
		c, err := s.Clusters.Get(ctx, cid)
		if err != nil || c.EnsureInformers(ctx, s.Log) != nil {
			continue
		}
		deps, _ := c.Factory.Apps().V1().Deployments().Lister().List(labels.Everything())
		for _, d := range deps {
			if d.Annotations[topology.AnnoJenkinsJob] != svc || !acc.Can(d.Namespace, rbac.View) {
				continue
			}
			out = append(out, mappedDeployment{ClusterID: cid, ClusterName: c.Name, Environment: c.Env, Namespace: d.Namespace,
				Name: d.Name, CanDeploy: acc.Can(d.Namespace, rbac.Deploy)})
		}
	}
	return out, m
}

func (s *Server) jenkinsDeployments(w http.ResponseWriter, r *http.Request) {
	deps, _ := s.mappedDeployments(r.Context(), r, chi.URLParam(r, "svc"))
	writeJSON(w, http.StatusOK, deps)
}

// canDeploy: deploy permission on a namespace holding a mapped deployment;
// when the service is not mapped to any deployment, deploy anywhere suffices.
func (s *Server) canDeploy(r *http.Request, svc string) bool {
	if userFrom(r).Role == "admin" {
		return true
	}
	deps, m := s.mappedDeployments(r.Context(), r, svc)
	if len(deps) > 0 {
		for _, d := range deps {
			if d.CanDeploy {
				return true
			}
		}
		return false
	}
	for _, a := range m {
		if a.CanAny(rbac.Deploy) {
			return true
		}
	}
	return false
}

func (s *Server) jenkinsBuild(w http.ResponseWriter, r *http.Request) {
	c := s.jk(w, r)
	if c == nil {
		return
	}
	svc, job := chi.URLParam(r, "svc"), chi.URLParam(r, "job")
	if !jobNameRe.MatchString(svc) || !jobNameRe.MatchString(job) {
		httpError(w, http.StatusBadRequest, "bad job name")
		return
	}
	if !s.canDeploy(r, svc) {
		httpError(w, http.StatusForbidden, "deploy permission required")
		return
	}
	var in struct {
		Params map[string]string `json:"params"`
	}
	if err := decode(r, &in); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	if in.Params == nil {
		in.Params = map[string]string{}
	}
	in.Params["TRIGGERED_BY"] = userFrom(r).Email // Jenkins only sees the service account
	ctx, cancel := context.WithTimeout(r.Context(), 75*time.Second)
	defer cancel()
	n, err := c.Build(ctx, svc, job, in.Params)
	e := audit.Entry{Action: "jenkins.build", Target: svc + "/" + job, Metadata: map[string]any{"params": in.Params, "build": n}}
	if err != nil {
		e.Result = "failure"
		e.Metadata["error"] = err.Error()
		s.audit(r, e)
		s.jenkinsErr(w, err)
		return
	}
	s.audit(r, e)
	writeJSON(w, http.StatusAccepted, map[string]any{"build": n})
}

func (s *Server) jenkinsAbort(w http.ResponseWriter, r *http.Request) {
	c := s.jk(w, r)
	if c == nil {
		return
	}
	svc, job := chi.URLParam(r, "svc"), chi.URLParam(r, "job")
	n, err := strconv.Atoi(chi.URLParam(r, "n"))
	if err != nil {
		httpError(w, http.StatusBadRequest, "bad build number")
		return
	}
	if !s.canDeploy(r, svc) {
		httpError(w, http.StatusForbidden, "deploy permission required")
		return
	}
	err = c.Abort(r.Context(), svc, job, n)
	e := audit.Entry{Action: "jenkins.abort", Target: svc + "/" + job + "#" + strconv.Itoa(n)}
	if err != nil {
		e.Result = "failure"
		s.audit(r, e)
		s.jenkinsErr(w, err)
		return
	}
	s.audit(r, e)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) jenkinsScan(w http.ResponseWriter, r *http.Request) {
	c := s.jk(w, r)
	if c == nil {
		return
	}
	svc := chi.URLParam(r, "svc")
	if !s.canDeploy(r, svc) {
		httpError(w, http.StatusForbidden, "deploy permission required")
		return
	}
	err := c.Scan(r.Context(), svc)
	e := audit.Entry{Action: "jenkins.scan", Target: svc}
	if err != nil {
		e.Result = "failure"
		s.audit(r, e)
		s.jenkinsErr(w, err)
		return
	}
	s.audit(r, e)
	w.WriteHeader(http.StatusNoContent)
}
