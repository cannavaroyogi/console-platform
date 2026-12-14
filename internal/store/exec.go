package store

import (
	"context"
	"time"
)

type ExecSession struct {
	ID             int64      `json:"id"`
	UserID         int64      `json:"user_id"`
	UserEmail      string     `json:"user_email"`
	ClusterID      int64      `json:"cluster_id"`
	Namespace      string     `json:"namespace"`
	Pod            string     `json:"pod"`
	Container      string     `json:"container"`
	Shell          string     `json:"shell"`
	StartedAt      time.Time  `json:"started_at"`
	EndedAt        *time.Time `json:"ended_at"`
	EndReason      string     `json:"end_reason"`
	RecordingURI   string     `json:"recording_uri"`
	RecordingBytes int64      `json:"recording_bytes"`
}

func (s *Store) CreateExecSession(ctx context.Context, e *ExecSession) (int64, error) {
	var id int64
	err := s.Pool.QueryRow(ctx, `INSERT INTO exec_sessions (user_id, cluster_id, namespace, pod, container, shell) VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`,
		e.UserID, e.ClusterID, e.Namespace, e.Pod, e.Container, e.Shell).Scan(&id)
	return id, err
}

// FinishExecSession stores the encrypted recording and closes the session row.
func (s *Store) FinishExecSession(ctx context.Context, id int64, shell, reason string, recEnc []byte, size int64) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	uri := ""
	if recEnc != nil {
		if _, err := tx.Exec(ctx, `INSERT INTO exec_recordings (session_id, data_enc) VALUES ($1,$2) ON CONFLICT (session_id) DO UPDATE SET data_enc=$2`, id, recEnc); err != nil {
			return err
		}
		uri = "db://exec_recordings/" + itoa(id)
	}
	if _, err := tx.Exec(ctx, `UPDATE exec_sessions SET ended_at=now(), shell=$2, end_reason=$3, recording_uri=$4, recording_bytes=$5 WHERE id=$1`, id, shell, reason, uri, size); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) ListExecSessions(ctx context.Context, limit int) ([]ExecSession, error) {
	rows, err := s.Pool.Query(ctx, `SELECT e.id, e.user_id, COALESCE(u.email,''), e.cluster_id, e.namespace, e.pod, e.container, e.shell,
		e.started_at, e.ended_at, e.end_reason, e.recording_uri, e.recording_bytes
		FROM exec_sessions e LEFT JOIN users u ON u.id = e.user_id ORDER BY e.started_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ExecSession
	for rows.Next() {
		var e ExecSession
		if err := rows.Scan(&e.ID, &e.UserID, &e.UserEmail, &e.ClusterID, &e.Namespace, &e.Pod, &e.Container, &e.Shell, &e.StartedAt, &e.EndedAt, &e.EndReason, &e.RecordingURI, &e.RecordingBytes); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) ExecRecording(ctx context.Context, id int64) ([]byte, error) {
	var b []byte
	err := s.Pool.QueryRow(ctx, `SELECT data_enc FROM exec_recordings WHERE session_id=$1`, id).Scan(&b)
	return b, notFound(err)
}

// CloseDanglingExecSessions marks sessions left open by a crashed replica.
func (s *Store) CloseDanglingExecSessions(ctx context.Context, olderThan time.Duration) error {
	_, err := s.Pool.Exec(ctx, `UPDATE exec_sessions SET ended_at=now(), end_reason='orphaned' WHERE ended_at IS NULL AND started_at < now() - $1::interval`, olderThan.String())
	return err
}

func itoa(i int64) string {
	const digits = "0123456789"
	if i == 0 {
		return "0"
	}
	var b [20]byte
	p := len(b)
	for i > 0 {
		p--
		b[p] = digits[i%10]
		i /= 10
	}
	return string(b[p:])
}
