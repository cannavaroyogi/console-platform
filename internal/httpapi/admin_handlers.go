package httpapi

import (
	"context"
	"net/http"
	"net/mail"
	"regexp"
	"strconv"
	"strings"
	"time"

	"devconsole/internal/audit"
	"devconsole/internal/auth"
	"devconsole/internal/cluster"
	"devconsole/internal/crypto"
	"devconsole/internal/rbac"
	"devconsole/internal/store"
)

// ---- users ----

func (s *Server) adminListUsers(w http.ResponseWriter, r *http.Request) {
	us, err := s.St.ListUsers(r.Context())
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if us == nil {
		us = []store.User{}
	}
	writeJSON(w, http.StatusOK, us)
}

type userIn struct {
	Email    string `json:"email"`
	Name     string `json:"name"`
	Role     string `json:"role"`
	Password string `json:"password"`
	IsActive *bool  `json:"is_active"`
}

func validRole(r string) bool { return r == "admin" || r == "developer" }

func (s *Server) adminCreateUser(w http.ResponseWriter, r *http.Request) {
	var in userIn
	if err := decode(r, &in); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	if _, err := mail.ParseAddress(in.Email); err != nil || in.Name == "" {
		httpError(w, http.StatusBadRequest, "valid email and name are required")
		return
	}
	if in.Role == "" {
		in.Role = "developer"
	}
	if !validRole(in.Role) {
		httpError(w, http.StatusBadRequest, "role must be admin or developer")
		return
	}
	if err := auth.ValidatePasswordPolicy(in.Password); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	h, _ := auth.HashPassword(in.Password)
	u, err := s.St.CreateUser(r.Context(), in.Email, in.Name, h, in.Role)
	if err != nil {
		httpError(w, http.StatusConflict, "could not create user (email already exists?)")
		return
	}
	s.audit(r, audit.Entry{Action: "admin.user.create", Target: u.Email, Metadata: map[string]any{"role": u.Role}})
	writeJSON(w, http.StatusCreated, u)
}

func (s *Server) adminUpdateUser(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "uid")
	var in userIn
	if !ok || decode(r, &in) != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	u, err := s.St.UserByID(r.Context(), id)
	if err != nil {
		httpError(w, http.StatusNotFound, "user not found")
		return
	}
	name, role, active := u.Name, u.Role, u.IsActive
	if in.Name != "" {
		name = in.Name
	}
	if in.Role != "" {
		if !validRole(in.Role) {
			httpError(w, http.StatusBadRequest, "invalid role")
			return
		}
		role = in.Role
	}
	if in.IsActive != nil {
		active = *in.IsActive
	}
	if id == userFrom(r).ID && (role != "admin" || !active) {
		httpError(w, http.StatusBadRequest, "you cannot demote or deactivate yourself")
		return
	}
	if err := s.St.UpdateUser(r.Context(), id, name, role, active); err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !active {
		_ = s.St.DeleteUserSessions(r.Context(), id)
	}
	s.audit(r, audit.Entry{Action: "admin.user.update", Target: u.Email, Metadata: map[string]any{"role": role, "active": active}})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) adminDeleteUser(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "uid")
	if !ok || id == userFrom(r).ID {
		httpError(w, http.StatusBadRequest, "cannot delete this user")
		return
	}
	u, err := s.St.UserByID(r.Context(), id)
	if err != nil {
		httpError(w, http.StatusNotFound, "user not found")
		return
	}
	// Users with exec history are deactivated rather than deleted (audit trail).
	if err := s.St.DeleteUser(r.Context(), id); err != nil {
		_ = s.St.UpdateUser(r.Context(), id, u.Name, u.Role, false)
		_ = s.St.DeleteUserSessions(r.Context(), id)
		s.audit(r, audit.Entry{Action: "admin.user.deactivate", Target: u.Email})
		writeJSON(w, http.StatusOK, map[string]any{"deactivated": true})
		return
	}
	s.audit(r, audit.Entry{Action: "admin.user.delete", Target: u.Email})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) adminResetMFA(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "uid")
	u, err := s.St.UserByID(r.Context(), id)
	if !ok || err != nil {
		httpError(w, http.StatusNotFound, "user not found")
		return
	}
	if err := s.Auth.ResetMFA(r.Context(), id); err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, audit.Entry{Action: "admin.user.reset_mfa", Target: u.Email})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) adminSetPassword(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "uid")
	var in struct {
		Password string `json:"password"`
	}
	if !ok || decode(r, &in) != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	u, err := s.St.UserByID(r.Context(), id)
	if err != nil {
		httpError(w, http.StatusNotFound, "user not found")
		return
	}
	if err := auth.ValidatePasswordPolicy(in.Password); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	h, _ := auth.HashPassword(in.Password)
	_ = s.St.SetPassword(r.Context(), id, h)
	_ = s.St.DeleteUserSessions(r.Context(), id)
	s.audit(r, audit.Entry{Action: "admin.user.set_password", Target: u.Email})
	w.WriteHeader(http.StatusNoContent)
}

// ---- groups ----

func (s *Server) adminListGroups(w http.ResponseWriter, r *http.Request) {
	gs, err := s.St.ListGroups(r.Context())
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if gs == nil {
		gs = []store.Group{}
	}
	writeJSON(w, http.StatusOK, gs)
}

type groupIn struct {
	Name    string  `json:"name"`
	Members []int64 `json:"members"`
}

func (s *Server) adminCreateGroup(w http.ResponseWriter, r *http.Request) {
	var in groupIn
	if decode(r, &in) != nil || strings.TrimSpace(in.Name) == "" {
		httpError(w, http.StatusBadRequest, "name is required")
		return
	}
	id, err := s.St.CreateGroup(r.Context(), strings.TrimSpace(in.Name))
	if err != nil {
		httpError(w, http.StatusConflict, "group exists")
		return
	}
	if len(in.Members) > 0 {
		_ = s.St.UpdateGroup(r.Context(), id, in.Name, in.Members)
	}
	s.audit(r, audit.Entry{Action: "admin.group.create", Target: in.Name})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) adminUpdateGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "gid")
	var in groupIn
	if !ok || decode(r, &in) != nil || in.Name == "" {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	if err := s.St.UpdateGroup(r.Context(), id, in.Name, in.Members); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.audit(r, audit.Entry{Action: "admin.group.update", Target: in.Name, Metadata: map[string]any{"members": in.Members}})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) adminDeleteGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "gid")
	if !ok {
		httpError(w, http.StatusBadRequest, "bad id")
		return
	}
	_ = s.St.DeleteGroup(r.Context(), id)
	s.audit(r, audit.Entry{Action: "admin.group.delete", Target: strconv.FormatInt(id, 10)})
	w.WriteHeader(http.StatusNoContent)
}

// ---- clusters ----

var nameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
var colorRe = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

type clusterIn struct {
	Name        string `json:"name"`
	Environment string `json:"environment"`
	Color       string `json:"color"`
	Method      string `json:"method"` // token | kubeconfig
	Server      string `json:"server"`
	CA          string `json:"ca"`
	Token       string `json:"token"`
	Kubeconfig  string `json:"kubeconfig"`
	Context     string `json:"context"`
}

func (in *clusterIn) credential() *cluster.Credential {
	if in.Method == "kubeconfig" {
		return &cluster.Credential{Type: "kubeconfig", Kubeconfig: in.Kubeconfig, Context: in.Context}
	}
	return &cluster.Credential{Type: "token", Server: strings.TrimSpace(in.Server), CA: strings.TrimSpace(in.CA), Token: strings.TrimSpace(in.Token)}
}

func validEnv(e string) bool { return e == "sandbox" || e == "staging" || e == "production" }

func (s *Server) adminListClusters(w http.ResponseWriter, r *http.Request) {
	cs, err := s.St.ListClusters(r.Context())
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if cs == nil {
		cs = []store.Cluster{}
	}
	writeJSON(w, http.StatusOK, cs)
}

func (s *Server) adminInspectKubeconfig(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kubeconfig string `json:"kubeconfig"`
	}
	if decode(r, &in) != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	ctxs, cur, err := cluster.KubeconfigContexts(in.Kubeconfig)
	if err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"contexts": ctxs, "current": cur})
}

func (s *Server) adminCreateCluster(w http.ResponseWriter, r *http.Request) {
	var in clusterIn
	if err := decode(r, &in); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if !nameRe.MatchString(in.Name) {
		httpError(w, http.StatusBadRequest, "name must be a DNS label (lower case, digits, '-')")
		return
	}
	if in.Environment == "" {
		in.Environment = "sandbox"
	}
	if in.Color == "" {
		in.Color = "#5B8CFF"
	}
	if !validEnv(in.Environment) || !colorRe.MatchString(in.Color) {
		httpError(w, http.StatusBadRequest, "invalid environment or color")
		return
	}
	cred := in.credential()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	res, cfg := cluster.Test(ctx, cred)
	if !res.OK {
		s.audit(r, audit.Entry{Action: "admin.cluster.create", Target: in.Name, Result: "failure", Metadata: map[string]any{"reason": res.Error}})
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "connection test failed: " + res.Error, "test": res})
		return
	}
	plain, _ := cred.Marshal()
	rec := &store.Cluster{Name: in.Name, Environment: in.Environment, Color: in.Color, APIServer: cfg.Host, CAFingerprint: res.Fingerprint}
	id, err := s.St.CreateCluster(r.Context(), rec, userFrom(r).ID, func(id int64) ([]byte, string, error) {
		return s.Sealer.Seal(plain, crypto.AAD("clusters", "credential_enc", id))
	})
	if err != nil {
		httpError(w, http.StatusConflict, "could not save cluster (name already used?)")
		return
	}
	_ = s.St.SetClusterStatus(r.Context(), id, "connected", res.Version)
	s.audit(r, audit.Entry{Action: "admin.cluster.create", Target: in.Name, ClusterID: &id,
		Metadata: map[string]any{"api_server": cfg.Host, "method": cred.Type, "environment": in.Environment}})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "test": res})
}

func (s *Server) adminUpdateCluster(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "cid")
	var in clusterIn
	if !ok || decode(r, &in) != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	c, err := s.St.GetCluster(r.Context(), id)
	if err != nil {
		httpError(w, http.StatusNotFound, "cluster not found")
		return
	}
	if in.Name == "" {
		in.Name = c.Name
	}
	if in.Environment == "" {
		in.Environment = c.Environment
	}
	if in.Color == "" {
		in.Color = c.Color
	}
	if !nameRe.MatchString(in.Name) || !validEnv(in.Environment) || !colorRe.MatchString(in.Color) {
		httpError(w, http.StatusBadRequest, "invalid name, environment or color")
		return
	}
	if err := s.St.UpdateClusterMeta(r.Context(), id, in.Name, in.Environment, in.Color); err != nil {
		httpError(w, http.StatusConflict, err.Error())
		return
	}
	s.Clusters.Invalidate(id)
	s.audit(r, audit.Entry{Action: "admin.cluster.update", Target: in.Name, ClusterID: &id, Metadata: map[string]any{"environment": in.Environment}})
	w.WriteHeader(http.StatusNoContent)
}

// adminRotateCluster replaces the stored credential (e.g. new SA token).
func (s *Server) adminRotateCluster(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "cid")
	var in clusterIn
	if !ok || decode(r, &in) != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	c, err := s.St.GetCluster(r.Context(), id)
	if err != nil {
		httpError(w, http.StatusNotFound, "cluster not found")
		return
	}
	cred := in.credential()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	res, cfg := cluster.Test(ctx, cred)
	if !res.OK {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "connection test failed: " + res.Error, "test": res})
		return
	}
	plain, _ := cred.Marshal()
	enc, ver, err := s.Sealer.Seal(plain, crypto.AAD("clusters", "credential_enc", id))
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.St.UpdateClusterCredential(r.Context(), id, cfg.Host, res.Fingerprint, enc, ver); err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Clusters.Invalidate(id)
	_ = s.St.SetClusterStatus(r.Context(), id, "connected", res.Version)
	s.audit(r, audit.Entry{Action: "admin.cluster.rotate_credential", Target: c.Name, ClusterID: &id, Metadata: map[string]any{"method": cred.Type}})
	writeJSON(w, http.StatusOK, map[string]any{"test": res})
}

func (s *Server) adminTestCluster(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "cid")
	c, err := s.St.GetCluster(r.Context(), id)
	if !ok || err != nil {
		httpError(w, http.StatusNotFound, "cluster not found")
		return
	}
	cred, err := s.Clusters.Credential(c)
	if err != nil {
		httpError(w, http.StatusInternalServerError, "cannot decrypt credential")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	res, _ := cluster.Test(ctx, cred)
	if res.OK {
		_ = s.St.SetClusterStatus(r.Context(), id, "connected", res.Version)
	} else {
		_ = s.St.SetClusterStatus(r.Context(), id, "unreachable", res.Error)
	}
	s.audit(r, audit.Entry{Action: "admin.cluster.test", Target: c.Name, ClusterID: &id, Result: map[bool]string{true: "success", false: "failure"}[res.OK]})
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) adminDeleteCluster(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "cid")
	c, err := s.St.GetCluster(r.Context(), id)
	if !ok || err != nil {
		httpError(w, http.StatusNotFound, "cluster not found")
		return
	}
	if err := s.St.DeleteCluster(r.Context(), id); err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Clusters.Invalidate(id)
	s.audit(r, audit.Entry{Action: "admin.cluster.delete", Target: c.Name, ClusterID: &id})
	w.WriteHeader(http.StatusNoContent)
}

// ---- bindings ----

func (s *Server) adminListBindings(w http.ResponseWriter, r *http.Request) {
	id, _ := pathID(r, "cid")
	bs, err := s.St.ListBindings(r.Context(), id)
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if bs == nil {
		bs = []store.Binding{}
	}
	writeJSON(w, http.StatusOK, bs)
}

var nsRe = regexp.MustCompile(`^(\*|[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?)$`)

func validateBinding(ns, perms []string) string {
	if len(ns) == 0 || len(perms) == 0 {
		return "at least one namespace and one permission are required"
	}
	for _, n := range ns {
		if !nsRe.MatchString(n) {
			return "invalid namespace " + n
		}
	}
	for _, p := range perms {
		if !rbac.Valid(p) {
			return "invalid permission " + p
		}
	}
	return ""
}

func (s *Server) adminCreateBinding(w http.ResponseWriter, r *http.Request) {
	cid, ok := pathID(r, "cid")
	var in store.Binding
	if !ok || decode(r, &in) != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	in.ClusterID = cid
	if in.SubjectType != "user" && in.SubjectType != "group" {
		httpError(w, http.StatusBadRequest, "subject_type must be user or group")
		return
	}
	if msg := validateBinding(in.Namespaces, in.Permissions); msg != "" {
		httpError(w, http.StatusBadRequest, msg)
		return
	}
	id, err := s.St.CreateBinding(r.Context(), &in)
	if err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.audit(r, audit.Entry{Action: "admin.binding.create", Target: in.SubjectType + ":" + strconv.FormatInt(in.SubjectID, 10), ClusterID: &cid,
		Metadata: map[string]any{"namespaces": in.Namespaces, "permissions": in.Permissions}})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) adminUpdateBinding(w http.ResponseWriter, r *http.Request) {
	cid, ok1 := pathID(r, "cid")
	bid, ok2 := pathID(r, "bid")
	var in store.Binding
	if !ok1 || !ok2 || decode(r, &in) != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	if msg := validateBinding(in.Namespaces, in.Permissions); msg != "" {
		httpError(w, http.StatusBadRequest, msg)
		return
	}
	if err := s.St.UpdateBinding(r.Context(), cid, bid, in.Namespaces, in.Permissions); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.audit(r, audit.Entry{Action: "admin.binding.update", Target: strconv.FormatInt(bid, 10), ClusterID: &cid,
		Metadata: map[string]any{"namespaces": in.Namespaces, "permissions": in.Permissions}})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) adminDeleteBinding(w http.ResponseWriter, r *http.Request) {
	cid, _ := pathID(r, "cid")
	bid, _ := pathID(r, "bid")
	_ = s.St.DeleteBinding(r.Context(), cid, bid)
	s.audit(r, audit.Entry{Action: "admin.binding.delete", Target: strconv.FormatInt(bid, 10), ClusterID: &cid})
	w.WriteHeader(http.StatusNoContent)
}

// ---- integrations (Jenkins credentials stored encrypted) ----

func (s *Server) adminListIntegrations(w http.ResponseWriter, r *http.Request) {
	is, err := s.St.ListIntegrations(r.Context())
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if is == nil {
		is = []store.Integration{}
	}
	_, src := s.jenkins(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"items": is, "jenkins_source": src, "env_configured": s.Cfg.JenkinsURL != ""})
}

type integrationIn struct {
	Name     string `json:"name"`
	BaseURL  string `json:"base_url"`
	Username string `json:"username"`
	Token    string `json:"token"`
}

func (s *Server) adminCreateIntegration(w http.ResponseWriter, r *http.Request) {
	var in integrationIn
	if decode(r, &in) != nil || in.Name == "" || !strings.HasPrefix(in.BaseURL, "https://") || in.Username == "" || in.Token == "" {
		httpError(w, http.StatusBadRequest, "name, https base_url, username and API token are required")
		return
	}
	id, err := s.St.CreateIntegration(r.Context(), &store.Integration{Type: "jenkins", Name: in.Name, BaseURL: in.BaseURL, Username: in.Username},
		func(id int64) ([]byte, string, error) {
			return s.Sealer.Seal([]byte(in.Token), crypto.AAD("integrations", "token_enc", id))
		})
	if err != nil {
		httpError(w, http.StatusConflict, err.Error())
		return
	}
	s.resetJenkins()
	s.audit(r, audit.Entry{Action: "admin.integration.create", Target: in.Name, Metadata: map[string]any{"base_url": in.BaseURL, "username": in.Username}})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) adminUpdateIntegration(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "iid")
	var in integrationIn
	if !ok || decode(r, &in) != nil || in.Name == "" || !strings.HasPrefix(in.BaseURL, "https://") {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	var enc []byte
	var ver string
	if in.Token != "" {
		var err error
		if enc, ver, err = s.Sealer.Seal([]byte(in.Token), crypto.AAD("integrations", "token_enc", id)); err != nil {
			httpError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if err := s.St.UpdateIntegration(r.Context(), id, in.Name, in.BaseURL, in.Username, enc, ver); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.resetJenkins()
	s.audit(r, audit.Entry{Action: "admin.integration.update", Target: in.Name, Metadata: map[string]any{"token_rotated": in.Token != ""}})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) adminDeleteIntegration(w http.ResponseWriter, r *http.Request) {
	id, _ := pathID(r, "iid")
	_ = s.St.DeleteIntegration(r.Context(), id)
	s.resetJenkins()
	s.audit(r, audit.Entry{Action: "admin.integration.delete", Target: strconv.FormatInt(id, 10)})
	w.WriteHeader(http.StatusNoContent)
}

// ---- audit & exec recordings ----

func (s *Server) adminAuditLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := audit.Filter{Action: q.Get("action")}
	f.Limit, _ = strconv.Atoi(q.Get("limit"))
	f.BeforeID, _ = strconv.ParseInt(q.Get("before"), 10, 64)
	if a, err := strconv.ParseInt(q.Get("actor"), 10, 64); err == nil {
		f.ActorID = &a
	}
	list, err := s.Audit.List(r.Context(), f)
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if list == nil {
		list = []audit.Entry{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) adminAuditVerify(w http.ResponseWriter, r *http.Request) {
	n, broken, err := s.Audit.Verify(r.Context())
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"checked": n, "intact": broken == 0, "broken_at": broken})
}

func (s *Server) adminExecSessions(w http.ResponseWriter, r *http.Request) {
	list, err := s.St.ListExecSessions(r.Context(), 200)
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if list == nil {
		list = []store.ExecSession{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) adminExecRecording(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "eid")
	if !ok {
		httpError(w, http.StatusBadRequest, "bad id")
		return
	}
	enc, err := s.St.ExecRecording(r.Context(), id)
	if err != nil {
		httpError(w, http.StatusNotFound, "recording not found")
		return
	}
	pt, err := s.Sealer.Open(enc, crypto.AAD("exec_recordings", "data_enc", id))
	if err != nil {
		httpError(w, http.StatusInternalServerError, "cannot decrypt recording")
		return
	}
	s.audit(r, audit.Entry{Action: "admin.exec.recording.view", Target: strconv.FormatInt(id, 10)})
	w.Header().Set("Content-Type", "application/x-asciicast")
	w.Header().Set("Content-Disposition", "attachment; filename=exec-"+strconv.FormatInt(id, 10)+".cast")
	w.Write(pt)
}

// adminRewrap re-encrypts every DEK with the current KEK (after a KEK rotation).
func (s *Server) adminRewrap(w http.ResponseWriter, r *http.Request) {
	if err := s.KP.Reload(); err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	n, err := Rewrap(r.Context(), s.St, s.Sealer, s.KP)
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, audit.Entry{Action: "admin.kek.rewrap", Metadata: map[string]any{"rewrapped": n}})
	writeJSON(w, http.StatusOK, map[string]any{"rewrapped": n})
}

// Rewrap is shared with the CLI `devconsole rewrap`.
func Rewrap(ctx context.Context, st *store.Store, sealer *crypto.Sealer, kp crypto.KeyProvider) (int, error) {
	cur, _, err := kp.Current()
	if err != nil {
		return 0, err
	}
	_ = st.RegisterKeyVersion(ctx, cur)
	rows, err := st.SealedRowsNotAt(ctx, cur)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, row := range rows {
		nb, ver, changed, err := sealer.Rewrap(row.Blob)
		if err != nil {
			return n, err
		}
		if changed {
			if err := st.UpdateSealedRow(ctx, row, nb, ver); err != nil {
				return n, err
			}
			n++
		}
	}
	// Exec recordings have no key_version column; rewrap them all.
	recs, err := st.Pool.Query(ctx, `SELECT session_id, data_enc FROM exec_recordings`)
	if err != nil {
		return n, err
	}
	type rec struct {
		id   int64
		blob []byte
	}
	var list []rec
	for recs.Next() {
		var x rec
		if err := recs.Scan(&x.id, &x.blob); err == nil {
			list = append(list, x)
		}
	}
	recs.Close()
	for _, x := range list {
		nb, _, changed, err := sealer.Rewrap(x.blob)
		if err != nil {
			return n, err
		}
		if changed {
			if _, err := st.Pool.Exec(ctx, `UPDATE exec_recordings SET data_enc=$2 WHERE session_id=$1`, x.id, nb); err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}
