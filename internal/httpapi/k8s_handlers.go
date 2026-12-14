package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	"k8s.io/apimachinery/pkg/labels"

	"devconsole/internal/audit"
	"devconsole/internal/cluster"
	"devconsole/internal/crypto"
	execpkg "devconsole/internal/exec"
	"devconsole/internal/logs"
	"devconsole/internal/pods"
	"devconsole/internal/rbac"
	"devconsole/internal/store"
	"devconsole/internal/topology"
)

var dnsLabel = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`)

// clusterAccess resolves the cluster connection and checks the user's
// permission on the namespace in the URL.
func (s *Server) clusterAccess(w http.ResponseWriter, r *http.Request, p rbac.Permission) (*cluster.Conn, *rbac.Access, string, bool) {
	cid, ok := pathID(r, "cid")
	if !ok {
		httpError(w, http.StatusBadRequest, "bad cluster id")
		return nil, nil, "", false
	}
	acc, err := s.RBAC.ForCluster(r.Context(), userFrom(r), cid)
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return nil, nil, "", false
	}
	if acc == nil {
		httpError(w, http.StatusForbidden, "no access to this cluster")
		return nil, nil, "", false
	}
	ns := chi.URLParam(r, "ns")
	if ns != "" {
		if !dnsLabel.MatchString(ns) {
			httpError(w, http.StatusBadRequest, "bad namespace")
			return nil, nil, "", false
		}
		if !acc.Can(ns, p) {
			s.audit(r, audit.Entry{Action: "authz.denied", Target: string(p), ClusterID: &cid, Namespace: ns, Result: "denied"})
			httpError(w, http.StatusForbidden, fmt.Sprintf("permission %q not granted in namespace %s", p, ns))
			return nil, nil, "", false
		}
	}
	c, err := s.Clusters.Get(r.Context(), cid)
	if err != nil {
		httpError(w, http.StatusBadGateway, "cluster unavailable: "+err.Error())
		return nil, nil, "", false
	}
	if err := c.EnsureInformers(r.Context(), s.Log); err != nil {
		httpError(w, http.StatusBadGateway, "cluster cache not ready: "+err.Error())
		return nil, nil, "", false
	}
	return c, acc, ns, true
}

func (s *Server) listMyClusters(w http.ResponseWriter, r *http.Request) {
	m, err := s.RBAC.ForUser(r.Context(), userFrom(r))
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	all, err := s.St.ListClusters(r.Context())
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := []map[string]any{}
	for _, c := range all {
		if m[c.ID] == nil {
			continue
		}
		out = append(out, map[string]any{"id": c.ID, "name": c.Name, "environment": c.Environment, "color": c.Color,
			"status": c.Status, "status_message": c.StatusMessage, "api_server": c.APIServer})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) listNamespaces(w http.ResponseWriter, r *http.Request) {
	c, acc, _, ok := s.clusterAccess(w, r, rbac.View)
	if !ok {
		return
	}
	all, granted := acc.Namespaces()
	out := []map[string]any{}
	if all {
		list, err := c.Factory.Core().V1().Namespaces().Lister().List(labels.Everything())
		if err != nil {
			s.k8sError(w, c.Name, err)
			return
		}
		for _, n := range list {
			out = append(out, map[string]any{"name": n.Name, "permissions": acc.Permissions(n.Name)})
		}
	} else {
		for _, n := range granted {
			out = append(out, map[string]any{"name": n, "permissions": acc.Permissions(n)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i]["name"].(string) < out[j]["name"].(string) })
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) topology(w http.ResponseWriter, r *http.Request) {
	c, _, ns, ok := s.clusterAccess(w, r, rbac.View)
	if !ok {
		return
	}
	g, err := topology.Build(c, ns)
	if err != nil {
		s.k8sError(w, c.Name, err)
		return
	}
	writeJSON(w, http.StatusOK, g)
}

func acceptWS(w http.ResponseWriter, r *http.Request) (*websocket.Conn, error) {
	// Origin must match Host (default policy) — protects against cross-site WebSocket hijacking.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionContextTakeover})
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(1 << 20)
	return conn, nil
}

// topologyWatch pushes a fresh graph whenever informers report changes in the
// namespace (debounced), so the browser never polls the cluster.
func (s *Server) topologyWatch(w http.ResponseWriter, r *http.Request) {
	c, _, ns, ok := s.clusterAccess(w, r, rbac.View)
	if !ok {
		return
	}
	conn, err := acceptWS(w, r)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx := conn.CloseRead(r.Context())
	ch, unsub := c.Hub.Subscribe(ns)
	defer unsub()

	var lastSum [32]byte
	send := func() error {
		g, err := topology.Build(c, ns)
		if err != nil {
			return err
		}
		b, _ := json.Marshal(g.Nodes)
		e, _ := json.Marshal(g.Edges)
		sum := sha256.Sum256(append(b, e...))
		if sum == lastSum {
			return nil
		}
		lastSum = sum
		msg, _ := json.Marshal(map[string]any{"type": "graph", "graph": g})
		wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return conn.Write(wctx, websocket.MessageText, msg)
	}
	if err := send(); err != nil {
		return
	}
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ping.C:
			pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := conn.Ping(pctx)
			cancel()
			if err != nil {
				return
			}
		case <-ch:
			// debounce bursts (rolling updates fire many events)
			select {
			case <-time.After(time.Second):
			case <-ctx.Done():
				return
			}
			if err := send(); err != nil {
				return
			}
		}
	}
}

func (s *Server) describe(w http.ResponseWriter, r *http.Request) {
	c, _, ns, ok := s.clusterAccess(w, r, rbac.View)
	if !ok {
		return
	}
	cfg, _, _, err := c.As(userFrom(r).Email)
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out, err := topology.Describe(r.Context(), c, cfg, ns, chi.URLParam(r, "kind"), chi.URLParam(r, "name"))
	if err != nil {
		s.k8sError(w, c.Name, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"text": out})
}

func (s *Server) yaml(w http.ResponseWriter, r *http.Request) {
	c, _, ns, ok := s.clusterAccess(w, r, rbac.View)
	if !ok {
		return
	}
	_, _, dyn, err := c.As(userFrom(r).Email)
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	y, _, err := topology.YAML(r.Context(), c, dyn, ns, chi.URLParam(r, "kind"), chi.URLParam(r, "name"))
	if err != nil {
		s.k8sError(w, c.Name, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"yaml": y})
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	c, _, ns, ok := s.clusterAccess(w, r, rbac.View)
	if !ok {
		return
	}
	_, cs, dyn, err := c.As(userFrom(r).Email)
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_, obj, err := topology.YAML(r.Context(), c, dyn, ns, chi.URLParam(r, "kind"), chi.URLParam(r, "name"))
	if err != nil {
		s.k8sError(w, c.Name, err)
		return
	}
	ev, err := topology.Events(r.Context(), cs, ns, string(obj.GetUID()))
	if err != nil {
		s.k8sError(w, c.Name, err)
		return
	}
	writeJSON(w, http.StatusOK, ev)
}

func (s *Server) listPods(w http.ResponseWriter, r *http.Request) {
	c, acc, ns, ok := s.clusterAccess(w, r, rbac.View)
	if !ok {
		return
	}
	var sel labels.Selector
	if q := r.URL.Query().Get("selector"); q != "" {
		var err error
		if sel, err = labels.Parse(q); err != nil {
			httpError(w, http.StatusBadRequest, "bad selector")
			return
		}
	}
	list, err := pods.List(r.Context(), c, ns, sel)
	if err != nil {
		s.k8sError(w, c.Name, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"pods": list, "permissions": acc.Permissions(ns), "environment": c.Env})
}

func (s *Server) restart(w http.ResponseWriter, r *http.Request) {
	c, _, ns, ok := s.clusterAccess(w, r, rbac.Restart)
	if !ok {
		return
	}
	name := chi.URLParam(r, "name")
	_, cs, _, err := c.As(userFrom(r).Email)
	if err == nil {
		err = pods.Restart(r.Context(), cs, ns, name)
	}
	e := audit.Entry{Action: "k8s.deployment.restart", Target: "deployment/" + name, ClusterID: &c.ID, Namespace: ns}
	if err != nil {
		e.Result, e.Metadata = "failure", map[string]any{"error": err.Error()}
		s.audit(r, e)
		s.k8sError(w, c.Name, err)
		return
	}
	s.audit(r, e)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) scale(w http.ResponseWriter, r *http.Request) {
	c, _, ns, ok := s.clusterAccess(w, r, rbac.Scale)
	if !ok {
		return
	}
	var in struct {
		Replicas int32 `json:"replicas"`
	}
	if decode(r, &in) != nil || in.Replicas < 0 || in.Replicas > 100 {
		httpError(w, http.StatusBadRequest, "replicas must be 0..100")
		return
	}
	name := chi.URLParam(r, "name")
	_, cs, _, err := c.As(userFrom(r).Email)
	var prev int32
	if err == nil {
		prev, err = pods.Scale(r.Context(), cs, ns, name, in.Replicas)
	}
	e := audit.Entry{Action: "k8s.deployment.scale", Target: "deployment/" + name, ClusterID: &c.ID, Namespace: ns,
		Metadata: map[string]any{"from": prev, "to": in.Replicas}}
	if err != nil {
		e.Result, e.Metadata["error"] = "failure", err.Error()
		s.audit(r, e)
		s.k8sError(w, c.Name, err)
		return
	}
	s.audit(r, e)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) rollout(w http.ResponseWriter, r *http.Request) {
	c, _, ns, ok := s.clusterAccess(w, r, rbac.View)
	if !ok {
		return
	}
	st, err := pods.Rollout(c, ns, chi.URLParam(r, "name"))
	if err != nil {
		s.k8sError(w, c.Name, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// ---- exec ----

func (s *Server) execWS(w http.ResponseWriter, r *http.Request) {
	c, _, ns, ok := s.clusterAccess(w, r, rbac.Exec)
	if !ok {
		return
	}
	u := userFrom(r)
	podName := chi.URLParam(r, "pod")
	q := r.URL.Query()
	container := q.Get("container")
	pod, err := c.Factory.Core().V1().Pods().Lister().Pods(ns).Get(podName)
	if err != nil {
		httpError(w, http.StatusNotFound, "pod not found")
		return
	}
	found := false
	for _, ct := range pod.Spec.Containers {
		if container == "" {
			container = ct.Name
		}
		if ct.Name == container {
			found = true
		}
	}
	if !found {
		httpError(w, http.StatusBadRequest, "container not found in pod")
		return
	}
	release, ok := s.acquire(s.execCount, u.ID, s.Cfg.ExecMaxPerUser)
	if !ok {
		httpError(w, http.StatusTooManyRequests, fmt.Sprintf("max %d concurrent exec sessions", s.Cfg.ExecMaxPerUser))
		return
	}
	defer release()
	cfg, cs, _, err := c.As(u.Email)
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	conn, err := acceptWS(w, r)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	mExec.Inc()
	defer mExec.Dec()

	shell := q.Get("shell")
	sid, err := s.St.CreateExecSession(r.Context(), &store.ExecSession{UserID: u.ID, ClusterID: c.ID, Namespace: ns, Pod: podName, Container: container, Shell: shell})
	if err != nil {
		conn.Close(websocket.StatusInternalError, "cannot create session")
		return
	}
	s.audit(r, audit.Entry{Action: "k8s.exec.start", Target: "pod/" + podName, ClusterID: &c.ID, Namespace: ns,
		Metadata: map[string]any{"container": container, "shell": shell, "exec_session_id": sid}})

	cols, _ := strconv.Atoi(q.Get("cols"))
	rows, _ := strconv.Atoi(q.Get("rows"))
	var block []string
	if c.Env == "production" {
		block = s.Cfg.ExecBlockCommands
	}
	res := execpkg.Run(r.Context(), conn, cfg, cs, execpkg.Options{Namespace: ns, Pod: podName, Container: container, Shell: shell,
		IdleTimeout: s.Cfg.ExecIdleTimeout, MaxDuration: s.Cfg.ExecMaxDuration, BlockCommands: block, Cols: uint16(cols), Rows: uint16(rows)})

	ctx := context.WithoutCancel(r.Context())
	enc, _, err := s.Sealer.Seal(res.Recording, crypto.AAD("exec_recordings", "data_enc", sid))
	if err != nil {
		s.Log.Error("seal recording", "err", err)
		enc = nil
	}
	if err := s.St.FinishExecSession(ctx, sid, res.Shell, res.Reason, enc, int64(len(res.Recording))); err != nil {
		s.Log.Error("finish exec session", "err", err)
	}
	s.Audit.Record(ctx, audit.Entry{ActorID: &u.ID, ActorEmail: u.Email, IP: s.clientIP(r), Action: "k8s.exec.end", Target: "pod/" + podName,
		ClusterID: &c.ID, Namespace: ns, Metadata: map[string]any{"container": container, "shell": res.Shell, "reason": res.Reason, "exec_session_id": sid, "recording_bytes": len(res.Recording)}})
	conn.Close(websocket.StatusNormalClosure, res.Reason)
}

// ---- logs ----

func (s *Server) logsWS(w http.ResponseWriter, r *http.Request) {
	c, _, ns, ok := s.clusterAccess(w, r, rbac.Logs)
	if !ok {
		return
	}
	u := userFrom(r)
	q := r.URL.Query()
	names := strings.Split(q.Get("pods"), ",")
	container := q.Get("container")
	var targets []logs.Target
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		p, err := c.Factory.Core().V1().Pods().Lister().Pods(ns).Get(n)
		if err != nil {
			continue
		}
		for _, ct := range p.Spec.Containers {
			if container == "" || container == "*" || ct.Name == container {
				targets = append(targets, logs.Target{Pod: n, Container: ct.Name})
				if container == "" {
					break
				}
			}
		}
	}
	if len(targets) == 0 {
		httpError(w, http.StatusBadRequest, "no matching pods/containers")
		return
	}
	if len(targets) > 30 {
		targets = targets[:30]
	}
	release, ok := s.acquire(s.logCount, u.ID, s.Cfg.LogsMaxPerUser)
	if !ok {
		httpError(w, http.StatusTooManyRequests, fmt.Sprintf("max %d concurrent log streams", s.Cfg.LogsMaxPerUser))
		return
	}
	defer release()
	_, cs, _, err := c.As(u.Email)
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	conn, err := acceptWS(w, r)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	mLogs.Inc()
	defer mLogs.Dec()
	ctx := conn.CloseRead(r.Context())

	since, _ := strconv.ParseInt(q.Get("sinceSeconds"), 10, 64)
	tail, _ := strconv.ParseInt(q.Get("tailLines"), 10, 64)
	flushMs, _ := strconv.Atoi(q.Get("flush"))
	if flushMs < 250 || flushMs > 10000 {
		flushMs = 1000
	}
	if since <= 0 && tail <= 0 {
		since = 900
	}
	opts := logs.Options{Namespace: ns, Targets: targets, Previous: q.Get("previous") == "true", Follow: q.Get("previous") != "true",
		SinceSeconds: since, TailLines: tail, Flush: time.Duration(flushMs) * time.Millisecond}
	var tnames []string
	for _, t := range targets {
		tnames = append(tnames, t.Pod+"/"+t.Container)
	}
	s.audit(r, audit.Entry{Action: "k8s.logs.stream", Target: strings.Join(names, ","), ClusterID: &c.ID, Namespace: ns,
		Metadata: map[string]any{"targets": tnames, "previous": opts.Previous}})
	_ = logs.Stream(ctx, cs, opts, func(b logs.Batch) error {
		msg, _ := json.Marshal(b)
		wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return conn.Write(wctx, websocket.MessageText, msg)
	})
	conn.Close(websocket.StatusNormalClosure, "")
}
