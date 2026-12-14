package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"devconsole/internal/audit"
	"devconsole/internal/auth"
	"devconsole/internal/store"
)

func deviceLabel(ua string) string {
	l := strings.ToLower(ua)
	os, br := "Unknown OS", "Browser"
	switch {
	case strings.Contains(l, "windows"):
		os = "Windows"
	case strings.Contains(l, "mac os"):
		os = "macOS"
	case strings.Contains(l, "android"):
		os = "Android"
	case strings.Contains(l, "iphone"), strings.Contains(l, "ipad"):
		os = "iOS"
	case strings.Contains(l, "linux"):
		os = "Linux"
	}
	switch {
	case strings.Contains(l, "edg/"):
		br = "Edge"
	case strings.Contains(l, "firefox"):
		br = "Firefox"
	case strings.Contains(l, "chrome"):
		br = "Chrome"
	case strings.Contains(l, "safari"):
		br = "Safari"
	}
	return br + " on " + os
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decode(r, &in); err != nil || in.Email == "" || in.Password == "" {
		httpError(w, http.StatusBadRequest, "email and password are required")
		return
	}
	trusted := ""
	if c, err := r.Cookie(auth.TrustedCookie); err == nil {
		trusted = c.Value
	}
	res, err := s.Auth.Login(r.Context(), in.Email, in.Password, s.clientIP(r), r.UserAgent(), trusted)
	if err != nil {
		mLoginFail.Inc()
		e := audit.Entry{Action: "auth.login", Target: strings.ToLower(in.Email), Result: "failure", ActorEmail: strings.ToLower(in.Email),
			Metadata: map[string]any{"reason": err.Error()}}
		if res != nil && res.User != nil {
			e.ActorID = ptr(res.User.ID)
		}
		s.audit(r, e)
		switch {
		case errors.Is(err, auth.ErrRateLimited), errors.Is(err, auth.ErrLocked):
			httpError(w, http.StatusTooManyRequests, err.Error())
		case errors.Is(err, auth.ErrInvalidCredentials):
			httpError(w, http.StatusUnauthorized, err.Error())
		default:
			s.Log.Error("login", "err", err)
			httpError(w, http.StatusInternalServerError, "login failed")
		}
		return
	}
	s.setCookie(w, auth.SessionCookie, res.Token, res.Expires)
	if res.State == "ok" {
		s.audit(r, audit.Entry{ActorID: ptr(res.User.ID), ActorEmail: res.User.Email, Action: "auth.login", Target: res.User.Email,
			Metadata: map[string]any{"mfa": "trusted_device"}})
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": res.State})
}

func (s *Server) authState(w http.ResponseWriter, r *http.Request) {
	se, u := sessionFrom(r), userFrom(r)
	state := "ok"
	if !se.MFAPassed {
		state = "mfa_verify"
		if !u.MFAEnabled {
			state = "mfa_enroll"
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": state, "email": u.Email})
}

type mfaIn struct {
	Code  string `json:"code"`
	Trust bool   `json:"trust_device"`
}

func (s *Server) finishMFA(w http.ResponseWriter, r *http.Request, method string, c *auth.Completed, err error) {
	u := userFrom(r)
	if err != nil {
		mLoginFail.Inc()
		s.audit(r, audit.Entry{Action: "auth.mfa", Target: u.Email, Result: "failure", Metadata: map[string]any{"method": method, "reason": err.Error()}})
		code := http.StatusUnauthorized
		if errors.Is(err, auth.ErrRateLimited) {
			code = http.StatusTooManyRequests
		}
		httpError(w, code, err.Error())
		return
	}
	s.setCookie(w, auth.SessionCookie, c.Token, c.Expires)
	if c.TrustedToken != "" {
		s.setCookie(w, auth.TrustedCookie, c.TrustedToken, c.TrustedExp)
	}
	s.audit(r, audit.Entry{Action: "auth.login", Target: u.Email, Metadata: map[string]any{"mfa": method, "trusted_device": c.TrustedToken != ""}})
	out := map[string]any{"state": "ok"}
	if c.BackupCodes != nil {
		out["backup_codes"] = c.BackupCodes
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) mfaVerify(w http.ResponseWriter, r *http.Request) {
	var in mfaIn
	if err := decode(r, &in); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	c, err := s.Auth.VerifyTOTP(r.Context(), sessionFrom(r), userFrom(r), in.Code, in.Trust, deviceLabel(r.UserAgent()))
	s.finishMFA(w, r, "totp", c, err)
}

func (s *Server) mfaBackup(w http.ResponseWriter, r *http.Request) {
	var in mfaIn
	if err := decode(r, &in); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	c, err := s.Auth.VerifyBackup(r.Context(), sessionFrom(r), userFrom(r), in.Code, in.Trust, deviceLabel(r.UserAgent()))
	s.finishMFA(w, r, "backup_code", c, err)
}

func (s *Server) mfaEnrollStart(w http.ResponseWriter, r *http.Request) {
	if sessionFrom(r).MFAPassed {
		httpError(w, http.StatusBadRequest, "already authenticated")
		return
	}
	e, err := s.Auth.StartEnrollment(r.Context(), userFrom(r))
	if err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, e)
}

func (s *Server) mfaEnrollConfirm(w http.ResponseWriter, r *http.Request) {
	var in mfaIn
	if err := decode(r, &in); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	c, err := s.Auth.ConfirmEnrollment(r.Context(), sessionFrom(r), userFrom(r), in.Code, in.Trust, deviceLabel(r.UserAgent()))
	if err == nil {
		s.audit(r, audit.Entry{Action: "auth.mfa.enroll", Target: userFrom(r).Email})
	}
	s.finishMFA(w, r, "totp_enroll", c, err)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	se := sessionFrom(r)
	if se.MFAPassed && !s.Auth.CheckCSRF(se, r.Header.Get("X-CSRF-Token")) {
		httpError(w, http.StatusForbidden, "invalid CSRF token")
		return
	}
	_ = s.St.DeleteSession(r.Context(), se.ID)
	s.clearCookie(w, auth.SessionCookie)
	s.audit(r, audit.Entry{Action: "auth.logout", Target: userFrom(r).Email})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	u, se := userFrom(r), sessionFrom(r)
	jk, src := s.jenkins(r.Context())
	jenkins := map[string]any{"configured": jk != nil, "source": src}
	if jk != nil {
		jenkins["url"] = jk.BaseURL
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user": u, "csrf_token": s.Auth.CSRFToken(se), "session_expires_at": se.ExpiresAt,
		"idle_timeout_seconds": int(s.Cfg.SessionIdle.Seconds()), "jenkins": jenkins,
	})
}

func (s *Server) mySessions(w http.ResponseWriter, r *http.Request) {
	list, err := s.St.ListUserSessions(r.Context(), userFrom(r).ID)
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cur := sessionFrom(r).ID
	out := []map[string]any{}
	for _, se := range list {
		out = append(out, map[string]any{"id": se.ID, "ip": se.IP, "device": deviceLabel(se.UserAgent), "created_at": se.CreatedAt,
			"last_seen_at": se.LastSeenAt, "expires_at": se.ExpiresAt, "current": se.ID == cur})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) revokeMySession(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "sid")
	if !ok {
		httpError(w, http.StatusBadRequest, "bad id")
		return
	}
	list, _ := s.St.ListUserSessions(r.Context(), userFrom(r).ID)
	for _, se := range list {
		if se.ID == id {
			_ = s.St.DeleteSession(r.Context(), id)
			s.audit(r, audit.Entry{Action: "auth.session.revoke", Target: userFrom(r).Email, Metadata: map[string]any{"session_id": id}})
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	httpError(w, http.StatusNotFound, "session not found")
}

func (s *Server) myDevices(w http.ResponseWriter, r *http.Request) {
	list, err := s.St.ListTrustedDevices(r.Context(), userFrom(r).ID)
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if list == nil {
		list = []store.TrustedDevice{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) revokeMyDevice(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "did")
	if !ok {
		httpError(w, http.StatusBadRequest, "bad id")
		return
	}
	_ = s.St.RevokeTrustedDevice(r.Context(), userFrom(r).ID, id)
	s.audit(r, audit.Entry{Action: "auth.device.revoke", Target: userFrom(r).Email, Metadata: map[string]any{"device_id": id}})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := decode(r, &in); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	u := userFrom(r)
	if !auth.VerifyPassword(u.PasswordHash, in.Current) {
		httpError(w, http.StatusUnauthorized, "current password is wrong")
		return
	}
	if err := auth.ValidatePasswordPolicy(in.New); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	h, _ := auth.HashPassword(in.New)
	if err := s.St.SetPassword(r.Context(), u.ID, h); err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, audit.Entry{Action: "auth.password.change", Target: u.Email})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) regenBackupCodes(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	codes, err := s.Auth.RegenerateBackupCodes(r.Context(), u.ID)
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, audit.Entry{Action: "auth.backup_codes.regenerate", Target: u.Email})
	writeJSON(w, http.StatusOK, map[string]any{"backup_codes": codes})
}
