package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

type User struct {
	ID           int64      `json:"id"`
	Email        string     `json:"email"`
	Name         string     `json:"name"`
	PasswordHash string     `json:"-"`
	Role         string     `json:"role"`
	IsActive     bool       `json:"is_active"`
	FailedLogins int        `json:"-"`
	LockedUntil  *time.Time `json:"locked_until,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	MFAEnabled   bool       `json:"mfa_enabled"`
}

const userCols = `u.id, u.email, u.name, u.password_hash, u.role, u.is_active, u.failed_logins, u.locked_until, u.created_at,
	EXISTS(SELECT 1 FROM user_mfa m WHERE m.user_id = u.id AND m.enabled_at IS NOT NULL)`

func scanUser(r pgx.Row) (*User, error) {
	var u User
	err := r.Scan(&u.ID, &u.Email, &u.Name, &u.PasswordHash, &u.Role, &u.IsActive, &u.FailedLogins, &u.LockedUntil, &u.CreatedAt, &u.MFAEnabled)
	if err != nil {
		return nil, notFound(err)
	}
	return &u, nil
}

func (s *Store) UserByEmail(ctx context.Context, email string) (*User, error) {
	return scanUser(s.Pool.QueryRow(ctx, `SELECT `+userCols+` FROM users u WHERE lower(u.email) = lower($1)`, email))
}

func (s *Store) UserByID(ctx context.Context, id int64) (*User, error) {
	return scanUser(s.Pool.QueryRow(ctx, `SELECT `+userCols+` FROM users u WHERE u.id = $1`, id))
}

func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+userCols+` FROM users u ORDER BY u.email`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n, err
}

func (s *Store) CreateUser(ctx context.Context, email, name, hash, role string) (*User, error) {
	var id int64
	err := s.Pool.QueryRow(ctx,
		`INSERT INTO users (email, name, password_hash, role) VALUES (lower($1), $2, $3, $4) RETURNING id`,
		email, name, hash, role).Scan(&id)
	if err != nil {
		return nil, err
	}
	return s.UserByID(ctx, id)
}

func (s *Store) UpdateUser(ctx context.Context, id int64, name, role string, active bool) error {
	_, err := s.Pool.Exec(ctx, `UPDATE users SET name=$2, role=$3, is_active=$4, updated_at=now() WHERE id=$1`, id, name, role, active)
	return err
}

func (s *Store) SetPassword(ctx context.Context, id int64, hash string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE users SET password_hash=$2, failed_logins=0, locked_until=NULL, updated_at=now() WHERE id=$1`, id, hash)
	return err
}

func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, id)
	return err
}

// RecordFailedLogin increments the counter and locks the account after max failures.
func (s *Store) RecordFailedLogin(ctx context.Context, id int64, max int, lock time.Duration) error {
	_, err := s.Pool.Exec(ctx, `UPDATE users SET failed_logins = failed_logins + 1,
		locked_until = CASE WHEN failed_logins + 1 >= $2 THEN now() + $3::interval ELSE locked_until END
		WHERE id = $1`, id, max, lock.String())
	return err
}

func (s *Store) ResetFailedLogins(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `UPDATE users SET failed_logins = 0, locked_until = NULL WHERE id = $1`, id)
	return err
}

// ---- MFA ----

type MFA struct {
	UserID       int64
	SecretEnc    []byte
	KeyVersion   string
	EnabledAt    *time.Time
	LastUsedStep int64
}

func (s *Store) GetMFA(ctx context.Context, userID int64) (*MFA, error) {
	var m MFA
	err := s.Pool.QueryRow(ctx, `SELECT user_id, totp_secret_enc, key_version, enabled_at, last_used_step FROM user_mfa WHERE user_id=$1`, userID).
		Scan(&m.UserID, &m.SecretEnc, &m.KeyVersion, &m.EnabledAt, &m.LastUsedStep)
	if err != nil {
		return nil, notFound(err)
	}
	return &m, nil
}

func (s *Store) UpsertPendingMFA(ctx context.Context, userID int64, enc []byte, ver string) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO user_mfa (user_id, totp_secret_enc, key_version) VALUES ($1,$2,$3)
		ON CONFLICT (user_id) DO UPDATE SET totp_secret_enc=$2, key_version=$3, enabled_at=NULL, last_used_step=0`, userID, enc, ver)
	return err
}

// UseTOTPStep atomically records a used step; returns false when the step (or a
// later one) was already used — anti-replay.
func (s *Store) UseTOTPStep(ctx context.Context, userID, step int64, enable bool) (bool, error) {
	tag, err := s.Pool.Exec(ctx, `UPDATE user_mfa SET last_used_step=$2,
		enabled_at = CASE WHEN $3 THEN COALESCE(enabled_at, now()) ELSE enabled_at END
		WHERE user_id=$1 AND last_used_step < $2`, userID, step, enable)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (s *Store) DeleteMFA(ctx context.Context, userID int64) error {
	return s.InTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM user_mfa WHERE user_id=$1`, userID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM user_backup_codes WHERE user_id=$1`, userID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE trusted_devices SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`, userID)
		return err
	})
}

func (s *Store) ReplaceBackupCodes(ctx context.Context, userID int64, hashes []string) error {
	return s.InTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM user_backup_codes WHERE user_id=$1`, userID); err != nil {
			return err
		}
		for _, h := range hashes {
			if _, err := tx.Exec(ctx, `INSERT INTO user_backup_codes (user_id, code_hash) VALUES ($1,$2)`, userID, h); err != nil {
				return err
			}
		}
		return nil
	})
}

type BackupCode struct {
	ID   int64
	Hash string
}

func (s *Store) UnusedBackupCodes(ctx context.Context, userID int64) ([]BackupCode, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, code_hash FROM user_backup_codes WHERE user_id=$1 AND used_at IS NULL`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BackupCode
	for rows.Next() {
		var b BackupCode
		if err := rows.Scan(&b.ID, &b.Hash); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) UseBackupCode(ctx context.Context, id int64) (bool, error) {
	tag, err := s.Pool.Exec(ctx, `UPDATE user_backup_codes SET used_at=now() WHERE id=$1 AND used_at IS NULL`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// ---- Sessions ----

type Session struct {
	ID         int64     `json:"id"`
	UserID     int64     `json:"user_id"`
	MFAPassed  bool      `json:"mfa_passed"`
	IP         string    `json:"ip"`
	UserAgent  string    `json:"user_agent"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	TokenHash  []byte    `json:"-"`
}

func (s *Store) CreateSession(ctx context.Context, userID int64, tokenHash []byte, mfa bool, ip, ua string, exp time.Time) (*Session, error) {
	var se Session
	err := s.Pool.QueryRow(ctx, `INSERT INTO user_sessions (user_id, token_hash, mfa_passed, ip, user_agent, expires_at)
		VALUES ($1,$2,$3,$4,$5,$6) RETURNING id, user_id, mfa_passed, ip, user_agent, created_at, last_seen_at, expires_at, token_hash`,
		userID, tokenHash, mfa, ip, ua, exp).
		Scan(&se.ID, &se.UserID, &se.MFAPassed, &se.IP, &se.UserAgent, &se.CreatedAt, &se.LastSeenAt, &se.ExpiresAt, &se.TokenHash)
	return &se, err
}

func (s *Store) SessionByHash(ctx context.Context, h []byte) (*Session, error) {
	var se Session
	err := s.Pool.QueryRow(ctx, `SELECT id, user_id, mfa_passed, ip, user_agent, created_at, last_seen_at, expires_at, token_hash
		FROM user_sessions WHERE token_hash=$1`, h).
		Scan(&se.ID, &se.UserID, &se.MFAPassed, &se.IP, &se.UserAgent, &se.CreatedAt, &se.LastSeenAt, &se.ExpiresAt, &se.TokenHash)
	if err != nil {
		return nil, notFound(err)
	}
	return &se, nil
}

func (s *Store) TouchSession(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `UPDATE user_sessions SET last_seen_at=now() WHERE id=$1`, id)
	return err
}

func (s *Store) DeleteSession(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM user_sessions WHERE id=$1`, id)
	return err
}

func (s *Store) DeleteUserSessions(ctx context.Context, userID int64) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM user_sessions WHERE user_id=$1`, userID)
	return err
}

func (s *Store) ListUserSessions(ctx context.Context, userID int64) ([]Session, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, user_id, mfa_passed, ip, user_agent, created_at, last_seen_at, expires_at, token_hash
		FROM user_sessions WHERE user_id=$1 AND mfa_passed AND expires_at > now() ORDER BY last_seen_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var se Session
		if err := rows.Scan(&se.ID, &se.UserID, &se.MFAPassed, &se.IP, &se.UserAgent, &se.CreatedAt, &se.LastSeenAt, &se.ExpiresAt, &se.TokenHash); err != nil {
			return nil, err
		}
		out = append(out, se)
	}
	return out, rows.Err()
}

// PromoteSession marks an mfa_pending session as fully authenticated, rotating its token.
func (s *Store) PromoteSession(ctx context.Context, id int64, newHash []byte, exp time.Time) error {
	_, err := s.Pool.Exec(ctx, `UPDATE user_sessions SET mfa_passed=TRUE, token_hash=$2, expires_at=$3, last_seen_at=now() WHERE id=$1`, id, newHash, exp)
	return err
}

func (s *Store) PurgeExpired(ctx context.Context) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM user_sessions WHERE expires_at < now()`)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `DELETE FROM trusted_devices WHERE expires_at < now() - interval '30 days'`)
	return err
}

// ---- Trusted devices ----

type TrustedDevice struct {
	ID        int64      `json:"id"`
	UserID    int64      `json:"user_id"`
	Label     string     `json:"label"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
}

func (s *Store) CreateTrustedDevice(ctx context.Context, userID int64, h []byte, label string, exp time.Time) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO trusted_devices (user_id, token_hash, label, expires_at) VALUES ($1,$2,$3,$4)`, userID, h, label, exp)
	return err
}

func (s *Store) ValidTrustedDevice(ctx context.Context, userID int64, h []byte) (bool, error) {
	var ok bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM trusted_devices WHERE user_id=$1 AND token_hash=$2 AND revoked_at IS NULL AND expires_at > now())`, userID, h).Scan(&ok)
	return ok, err
}

func (s *Store) ListTrustedDevices(ctx context.Context, userID int64) ([]TrustedDevice, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, user_id, label, created_at, expires_at, revoked_at FROM trusted_devices
		WHERE user_id=$1 AND revoked_at IS NULL AND expires_at > now() ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TrustedDevice
	for rows.Next() {
		var d TrustedDevice
		if err := rows.Scan(&d.ID, &d.UserID, &d.Label, &d.CreatedAt, &d.ExpiresAt, &d.RevokedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) RevokeTrustedDevice(ctx context.Context, userID, id int64) error {
	_, err := s.Pool.Exec(ctx, `UPDATE trusted_devices SET revoked_at=now() WHERE user_id=$1 AND id=$2`, userID, id)
	return err
}

func (s *Store) RevokeAllTrustedDevices(ctx context.Context, userID int64) error {
	_, err := s.Pool.Exec(ctx, `UPDATE trusted_devices SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`, userID)
	return err
}
