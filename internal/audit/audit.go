// Package audit writes a hash-chained audit log: every row stores the hash of
// the previous row, so editing or deleting a row breaks the chain.
package audit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"devconsole/internal/store"
)

const chainLockID = 0x64657663 // "devc"

type Entry struct {
	ID         int64          `json:"id"`
	TS         time.Time      `json:"ts"`
	ActorID    *int64         `json:"actor_id"`
	ActorEmail string         `json:"actor_email"`
	Action     string         `json:"action"`
	Target     string         `json:"target"`
	ClusterID  *int64         `json:"cluster_id"`
	Namespace  string         `json:"namespace"`
	Result     string         `json:"result"`
	IP         string         `json:"ip"`
	Metadata   map[string]any `json:"metadata"`
	PrevHash   string         `json:"prev_hash"`
	Hash       string         `json:"hash"`
}

type Logger struct {
	st  *store.Store
	log *slog.Logger
}

func New(st *store.Store, log *slog.Logger) *Logger { return &Logger{st: st, log: log} }

var sensitiveKeys = []string{"token", "password", "kubeconfig", "authorization", "secret", "code"}

func redact(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		lk := strings.ToLower(k)
		red := false
		for _, s := range sensitiveKeys {
			if strings.Contains(lk, s) {
				red = true
				break
			}
		}
		if red {
			out[k] = "[REDACTED]"
		} else {
			out[k] = v
		}
	}
	return out
}

func hashEntry(e *Entry) string {
	meta, _ := json.Marshal(e.Metadata)
	actor, cluster := int64(0), int64(0)
	if e.ActorID != nil {
		actor = *e.ActorID
	}
	if e.ClusterID != nil {
		cluster = *e.ClusterID
	}
	s := fmt.Sprintf("%s|%s|%d|%s|%s|%s|%d|%s|%s|%s|%s",
		e.PrevHash, e.TS.UTC().Format(time.RFC3339Nano), actor, e.ActorEmail, e.Action, e.Target,
		cluster, e.Namespace, e.Result, e.IP, meta)
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// Record appends an entry. Errors are logged, never returned: auditing must
// not hide the outcome of the action itself, but failures are visible in logs.
func (l *Logger) Record(ctx context.Context, e Entry) {
	e.Metadata = redact(e.Metadata)
	e.TS = time.Now().UTC().Truncate(time.Microsecond)
	if e.Result == "" {
		e.Result = "success"
	}
	err := l.st.InTx(context.WithoutCancel(ctx), func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, chainLockID); err != nil {
			return err
		}
		prev := "genesis"
		err := tx.QueryRow(ctx, `SELECT hash FROM audit_logs ORDER BY id DESC LIMIT 1`).Scan(&prev)
		if err != nil && err != pgx.ErrNoRows {
			return err
		}
		e.PrevHash = prev
		e.Hash = hashEntry(&e)
		meta, _ := json.Marshal(e.Metadata)
		return tx.QueryRow(ctx, `INSERT INTO audit_logs (ts, actor_id, actor_email, action, target, cluster_id, namespace, result, ip, metadata, prev_hash, hash)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id`,
			e.TS, e.ActorID, e.ActorEmail, e.Action, e.Target, e.ClusterID, e.Namespace, e.Result, e.IP, meta, e.PrevHash, e.Hash).Scan(&e.ID)
	})
	// Structured copy for ELK / Wazuh forwarding.
	l.log.Info("audit", "audit", true, "action", e.Action, "actor", e.ActorEmail, "target", e.Target,
		"cluster_id", e.ClusterID, "namespace", e.Namespace, "result", e.Result, "ip", e.IP, "metadata", e.Metadata, "hash", e.Hash)
	if err != nil {
		l.log.Error("audit write failed", "err", err, "action", e.Action)
	}
}

type Filter struct {
	ActorID  *int64
	Action   string
	Limit    int
	BeforeID int64
}

func (l *Logger) List(ctx context.Context, f Filter) ([]Entry, error) {
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 100
	}
	q := `SELECT id, ts, actor_id, actor_email, action, target, cluster_id, namespace, result, ip, metadata, prev_hash, hash FROM audit_logs WHERE true`
	args := []any{}
	if f.ActorID != nil {
		args = append(args, *f.ActorID)
		q += fmt.Sprintf(" AND actor_id=$%d", len(args))
	}
	if f.Action != "" {
		args = append(args, f.Action+"%")
		q += fmt.Sprintf(" AND action LIKE $%d", len(args))
	}
	if f.BeforeID > 0 {
		args = append(args, f.BeforeID)
		q += fmt.Sprintf(" AND id < $%d", len(args))
	}
	args = append(args, f.Limit)
	q += fmt.Sprintf(" ORDER BY id DESC LIMIT $%d", len(args))
	rows, err := l.st.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		var meta []byte
		if err := rows.Scan(&e.ID, &e.TS, &e.ActorID, &e.ActorEmail, &e.Action, &e.Target, &e.ClusterID, &e.Namespace, &e.Result, &e.IP, &meta, &e.PrevHash, &e.Hash); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(meta, &e.Metadata)
		out = append(out, e)
	}
	return out, rows.Err()
}

// Verify walks the whole chain and returns the id of the first broken row (0 = intact).
func (l *Logger) Verify(ctx context.Context) (checked int, brokenAt int64, err error) {
	rows, err := l.st.Pool.Query(ctx, `SELECT id, ts, actor_id, actor_email, action, target, cluster_id, namespace, result, ip, metadata, prev_hash, hash FROM audit_logs ORDER BY id`)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	prev := "genesis"
	for rows.Next() {
		var e Entry
		var meta []byte
		if err := rows.Scan(&e.ID, &e.TS, &e.ActorID, &e.ActorEmail, &e.Action, &e.Target, &e.ClusterID, &e.Namespace, &e.Result, &e.IP, &meta, &e.PrevHash, &e.Hash); err != nil {
			return checked, 0, err
		}
		_ = json.Unmarshal(meta, &e.Metadata)
		if e.Metadata == nil {
			e.Metadata = map[string]any{}
		}
		checked++
		if e.PrevHash != prev || hashEntry(&e) != e.Hash {
			return checked, e.ID, nil
		}
		prev = e.Hash
	}
	return checked, 0, rows.Err()
}
