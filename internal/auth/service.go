// Package auth implements login, mandatory TOTP 2FA, backup codes, trusted
// devices, sessions and CSRF protection (plan.md section 6).
package auth

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"image/png"
	"strings"
	"time"

	"github.com/pquerna/otp/totp"

	"devconsole/internal/crypto"
	"devconsole/internal/kv"
	"devconsole/internal/store"
)

const (
	SessionCookie   = "dc_session"
	TrustedCookie   = "dc_trusted"
	pendingTTL      = 5 * time.Minute
	maxFailed       = 5
	lockDuration    = 15 * time.Minute
	ipLimit         = 30
	acctLimit       = 10
	limitWindow     = 15 * time.Minute
	backupCodeCount = 10
)

var (
	ErrInvalidCredentials = errors.New("invalid email or password")
	ErrLocked             = errors.New("account temporarily locked, try again later")
	ErrRateLimited        = errors.New("too many attempts, try again later")
	ErrInvalidCode        = errors.New("invalid or already used code")
	ErrUnauthenticated    = errors.New("not authenticated")
)

type Options struct {
	Idle, Absolute, TrustedTTL time.Duration
	Issuer                     string
	SessionKey                 []byte
}

type Service struct {
	st     *store.Store
	sealer *crypto.Sealer
	kv     kv.KV
	opt    Options
}

func NewService(st *store.Store, sealer *crypto.Sealer, k kv.KV, opt Options) *Service {
	return &Service{st: st, sealer: sealer, kv: k, opt: opt}
}

type LoginResult struct {
	Token   string    // new session cookie value
	Expires time.Time // cookie expiry
	State   string    // "ok", "mfa_verify", "mfa_enroll"
	User    *store.User
}

// Login checks the password. With a valid trusted-device cookie and enrolled
// 2FA the session is complete; otherwise it is mfa_pending for 5 minutes.
func (s *Service) Login(ctx context.Context, email, password, ip, ua, trustedTok string) (*LoginResult, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if n, _ := s.kv.Incr(ctx, "rl:login:ip:"+ip, limitWindow); n > ipLimit {
		return nil, ErrRateLimited
	}
	if n, _ := s.kv.Incr(ctx, "rl:login:acct:"+email, limitWindow); n > acctLimit {
		return nil, ErrRateLimited
	}
	u, err := s.st.UserByEmail(ctx, email)
	if errors.Is(err, store.ErrNotFound) {
		VerifyPassword(dummyHash, password)
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	if u.LockedUntil != nil && u.LockedUntil.After(time.Now()) {
		return nil, ErrLocked
	}
	if !VerifyPassword(u.PasswordHash, password) || !u.IsActive {
		_ = s.st.RecordFailedLogin(ctx, u.ID, maxFailed, lockDuration)
		return &LoginResult{User: u}, ErrInvalidCredentials
	}
	_ = s.st.ResetFailedLogins(ctx, u.ID)
	_ = s.kv.Del(ctx, "rl:login:acct:"+email)

	if u.MFAEnabled && trustedTok != "" {
		if ok, _ := s.st.ValidTrustedDevice(ctx, u.ID, HashToken(trustedTok)); ok {
			tok, h := RandomToken()
			exp := time.Now().Add(s.opt.Absolute)
			if _, err := s.st.CreateSession(ctx, u.ID, h, true, ip, ua, exp); err != nil {
				return nil, err
			}
			return &LoginResult{Token: tok, Expires: exp, State: "ok", User: u}, nil
		}
	}
	tok, h := RandomToken()
	exp := time.Now().Add(pendingTTL)
	if _, err := s.st.CreateSession(ctx, u.ID, h, false, ip, ua, exp); err != nil {
		return nil, err
	}
	state := "mfa_verify"
	if !u.MFAEnabled {
		state = "mfa_enroll"
	}
	return &LoginResult{Token: tok, Expires: exp, State: state, User: u}, nil
}

// Authenticate resolves a session cookie. requireMFA=false allows mfa_pending sessions.
func (s *Service) Authenticate(ctx context.Context, token string, requireMFA bool) (*store.Session, *store.User, error) {
	if token == "" {
		return nil, nil, ErrUnauthenticated
	}
	se, err := s.st.SessionByHash(ctx, HashToken(token))
	if err != nil {
		return nil, nil, ErrUnauthenticated
	}
	now := time.Now()
	if now.After(se.ExpiresAt) || (se.MFAPassed && now.Sub(se.LastSeenAt) > s.opt.Idle) {
		_ = s.st.DeleteSession(ctx, se.ID)
		return nil, nil, ErrUnauthenticated
	}
	if requireMFA && !se.MFAPassed {
		return nil, nil, ErrUnauthenticated
	}
	u, err := s.st.UserByID(ctx, se.UserID)
	if err != nil || !u.IsActive {
		return nil, nil, ErrUnauthenticated
	}
	if se.MFAPassed && now.Sub(se.LastSeenAt) > 30*time.Second {
		_ = s.st.TouchSession(ctx, se.ID)
	}
	return se, u, nil
}

// CSRFToken is derived from the session, so it needs no storage.
func (s *Service) CSRFToken(se *store.Session) string {
	m := hmac.New(sha256.New, s.opt.SessionKey)
	m.Write([]byte("csrf:"))
	m.Write(se.TokenHash)
	return hex.EncodeToString(m.Sum(nil))
}

func (s *Service) CheckCSRF(se *store.Session, tok string) bool {
	return hmac.Equal([]byte(s.CSRFToken(se)), []byte(tok))
}

type Completed struct {
	Token        string
	Expires      time.Time
	TrustedToken string
	TrustedExp   time.Time
	BackupCodes  []string
}

func (s *Service) complete(ctx context.Context, se *store.Session, u *store.User, trust bool, label string) (*Completed, error) {
	tok, h := RandomToken() // rotate the token: no session fixation across the MFA step
	exp := se.CreatedAt.Add(s.opt.Absolute)
	if err := s.st.PromoteSession(ctx, se.ID, h, exp); err != nil {
		return nil, err
	}
	c := &Completed{Token: tok, Expires: exp}
	if trust {
		tt, th := RandomToken()
		texp := time.Now().Add(s.opt.TrustedTTL)
		if err := s.st.CreateTrustedDevice(ctx, u.ID, th, label, texp); err != nil {
			return nil, err
		}
		c.TrustedToken, c.TrustedExp = tt, texp
	}
	return c, nil
}

func (s *Service) mfaRateLimit(ctx context.Context, userID int64) error {
	if n, _ := s.kv.Incr(ctx, fmt.Sprintf("rl:mfa:%d", userID), 5*time.Minute); n > 10 {
		return ErrRateLimited
	}
	return nil
}

func (s *Service) secret(ctx context.Context, userID int64) (*store.MFA, string, error) {
	m, err := s.st.GetMFA(ctx, userID)
	if err != nil {
		return nil, "", err
	}
	pt, err := s.sealer.Open(m.SecretEnc, crypto.AAD("user_mfa", "totp_secret_enc", userID))
	if err != nil {
		return nil, "", err
	}
	return m, string(pt), nil
}

// VerifyTOTP completes login for an enrolled user.
func (s *Service) VerifyTOTP(ctx context.Context, se *store.Session, u *store.User, code string, trust bool, label string) (*Completed, error) {
	if err := s.mfaRateLimit(ctx, u.ID); err != nil {
		return nil, err
	}
	m, sec, err := s.secret(ctx, u.ID)
	if err != nil || m.EnabledAt == nil {
		return nil, ErrInvalidCode
	}
	step := MatchTOTP(sec, code, time.Now())
	if step == 0 {
		return nil, ErrInvalidCode
	}
	ok, err := s.st.UseTOTPStep(ctx, u.ID, step, false)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrInvalidCode // replay
	}
	return s.complete(ctx, se, u, trust, label)
}

// VerifyBackup completes login with a single-use backup code.
func (s *Service) VerifyBackup(ctx context.Context, se *store.Session, u *store.User, code string, trust bool, label string) (*Completed, error) {
	if err := s.mfaRateLimit(ctx, u.ID); err != nil {
		return nil, err
	}
	if !u.MFAEnabled {
		return nil, ErrInvalidCode
	}
	code = NormalizeBackupCode(code)
	codes, err := s.st.UnusedBackupCodes(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	for _, c := range codes {
		if VerifyPassword(c.Hash, code) {
			ok, err := s.st.UseBackupCode(ctx, c.ID)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, ErrInvalidCode
			}
			return s.complete(ctx, se, u, trust, label)
		}
	}
	return nil, ErrInvalidCode
}

type Enrollment struct {
	Secret     string `json:"secret"`
	OTPAuthURL string `json:"otpauth_url"`
	QRDataURL  string `json:"qr"`
}

// StartEnrollment creates (or replaces) a not-yet-confirmed TOTP secret.
func (s *Service) StartEnrollment(ctx context.Context, u *store.User) (*Enrollment, error) {
	if u.MFAEnabled {
		return nil, errors.New("2FA already enabled")
	}
	key, err := totp.Generate(totp.GenerateOpts{Issuer: s.opt.Issuer, AccountName: u.Email})
	if err != nil {
		return nil, err
	}
	enc, ver, err := s.sealer.Seal([]byte(key.Secret()), crypto.AAD("user_mfa", "totp_secret_enc", u.ID))
	if err != nil {
		return nil, err
	}
	if err := s.st.UpsertPendingMFA(ctx, u.ID, enc, ver); err != nil {
		return nil, err
	}
	img, err := key.Image(220, 220)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return &Enrollment{Secret: key.Secret(), OTPAuthURL: key.URL(), QRDataURL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())}, nil
}

// ConfirmEnrollment enables 2FA after a valid code, issues 10 backup codes and completes login.
func (s *Service) ConfirmEnrollment(ctx context.Context, se *store.Session, u *store.User, code string, trust bool, label string) (*Completed, error) {
	if err := s.mfaRateLimit(ctx, u.ID); err != nil {
		return nil, err
	}
	m, sec, err := s.secret(ctx, u.ID)
	if err != nil || m.EnabledAt != nil {
		return nil, ErrInvalidCode
	}
	step := MatchTOTP(sec, code, time.Now())
	if step == 0 {
		return nil, ErrInvalidCode
	}
	ok, err := s.st.UseTOTPStep(ctx, u.ID, step, true)
	if err != nil || !ok {
		return nil, ErrInvalidCode
	}
	codes, err := s.RegenerateBackupCodes(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	u.MFAEnabled = true
	c, err := s.complete(ctx, se, u, trust, label)
	if err != nil {
		return nil, err
	}
	c.BackupCodes = codes
	return c, nil
}

func (s *Service) RegenerateBackupCodes(ctx context.Context, userID int64) ([]string, error) {
	codes := NewBackupCodes(backupCodeCount)
	hashes := make([]string, len(codes))
	for i, c := range codes {
		h, err := HashPassword(c)
		if err != nil {
			return nil, err
		}
		hashes[i] = h
	}
	return codes, s.st.ReplaceBackupCodes(ctx, userID, hashes)
}

// ResetMFA (admin) removes 2FA, backup codes, trusted devices and sessions.
func (s *Service) ResetMFA(ctx context.Context, userID int64) error {
	if err := s.st.DeleteMFA(ctx, userID); err != nil {
		return err
	}
	return s.st.DeleteUserSessions(ctx, userID)
}
