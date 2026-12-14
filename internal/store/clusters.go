package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// ---- Groups ----

type Group struct {
	ID      int64   `json:"id"`
	Name    string  `json:"name"`
	Members []int64 `json:"members"`
}

func (s *Store) ListGroups(ctx context.Context) ([]Group, error) {
	rows, err := s.Pool.Query(ctx, `SELECT g.id, g.name, COALESCE(array_agg(m.user_id) FILTER (WHERE m.user_id IS NOT NULL), '{}')
		FROM groups g LEFT JOIN group_members m ON m.group_id = g.id GROUP BY g.id ORDER BY g.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Group
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.ID, &g.Name, &g.Members); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) CreateGroup(ctx context.Context, name string) (int64, error) {
	var id int64
	err := s.Pool.QueryRow(ctx, `INSERT INTO groups (name) VALUES ($1) RETURNING id`, name).Scan(&id)
	return id, err
}

func (s *Store) UpdateGroup(ctx context.Context, id int64, name string, members []int64) error {
	return s.InTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE groups SET name=$2 WHERE id=$1`, id, name); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM group_members WHERE group_id=$1`, id); err != nil {
			return err
		}
		for _, u := range members {
			if _, err := tx.Exec(ctx, `INSERT INTO group_members (group_id, user_id) VALUES ($1,$2)`, id, u); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) DeleteGroup(ctx context.Context, id int64) error {
	return s.InTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM cluster_bindings WHERE subject_type='group' AND subject_id=$1`, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM groups WHERE id=$1`, id)
		return err
	})
}

// ---- Clusters ----

type Cluster struct {
	ID            int64      `json:"id"`
	Name          string     `json:"name"`
	Environment   string     `json:"environment"`
	Color         string     `json:"color"`
	APIServer     string     `json:"api_server"`
	CAFingerprint string     `json:"ca_fingerprint"`
	CredentialEnc []byte     `json:"-"`
	KeyVersion    string     `json:"key_version"`
	Status        string     `json:"status"`
	StatusMessage string     `json:"status_message"`
	LastCheckedAt *time.Time `json:"last_checked_at"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

const clusterCols = `id, name, environment, color, api_server, ca_fingerprint, credential_enc, key_version, status, status_message, last_checked_at, created_at, updated_at`

func scanCluster(r pgx.Row) (*Cluster, error) {
	var c Cluster
	err := r.Scan(&c.ID, &c.Name, &c.Environment, &c.Color, &c.APIServer, &c.CAFingerprint, &c.CredentialEnc, &c.KeyVersion, &c.Status, &c.StatusMessage, &c.LastCheckedAt, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return &c, nil
}

func (s *Store) ListClusters(ctx context.Context) ([]Cluster, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+clusterCols+` FROM clusters ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Cluster
	for rows.Next() {
		c, err := scanCluster(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

func (s *Store) GetCluster(ctx context.Context, id int64) (*Cluster, error) {
	return scanCluster(s.Pool.QueryRow(ctx, `SELECT `+clusterCols+` FROM clusters WHERE id=$1`, id))
}

// CreateCluster inserts the row first (to obtain the id used in the AAD), then
// stores the credential sealed by the caller-provided function.
func (s *Store) CreateCluster(ctx context.Context, c *Cluster, createdBy int64, seal func(id int64) ([]byte, string, error)) (int64, error) {
	var id int64
	err := s.InTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO clusters (name, environment, color, api_server, ca_fingerprint, credential_enc, key_version, created_by)
			VALUES ($1,$2,$3,$4,$5,'\x00','pending',NULLIF($6::bigint,0)) RETURNING id`, c.Name, c.Environment, c.Color, c.APIServer, c.CAFingerprint, createdBy).Scan(&id); err != nil {
			return err
		}
		enc, ver, err := seal(id)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE clusters SET credential_enc=$2, key_version=$3 WHERE id=$1`, id, enc, ver)
		return err
	})
	return id, err
}

func (s *Store) UpdateClusterMeta(ctx context.Context, id int64, name, env, color string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE clusters SET name=$2, environment=$3, color=$4, updated_at=now() WHERE id=$1`, id, name, env, color)
	return err
}

func (s *Store) UpdateClusterCredential(ctx context.Context, id int64, apiServer, caFP string, enc []byte, ver string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE clusters SET api_server=$2, ca_fingerprint=$3, credential_enc=$4, key_version=$5, updated_at=now() WHERE id=$1`, id, apiServer, caFP, enc, ver)
	return err
}

func (s *Store) SetClusterStatus(ctx context.Context, id int64, status, msg string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE clusters SET status=$2, status_message=$3, last_checked_at=now() WHERE id=$1`, id, status, msg)
	return err
}

func (s *Store) DeleteCluster(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM clusters WHERE id=$1`, id)
	return err
}

// ---- Bindings ----

type Binding struct {
	ID          int64     `json:"id"`
	ClusterID   int64     `json:"cluster_id"`
	SubjectType string    `json:"subject_type"`
	SubjectID   int64     `json:"subject_id"`
	SubjectName string    `json:"subject_name"`
	Namespaces  []string  `json:"namespaces"`
	Permissions []string  `json:"permissions"`
	CreatedAt   time.Time `json:"created_at"`
}

func (s *Store) ListBindings(ctx context.Context, clusterID int64) ([]Binding, error) {
	rows, err := s.Pool.Query(ctx, `SELECT b.id, b.cluster_id, b.subject_type, b.subject_id,
		COALESCE(CASE WHEN b.subject_type='user' THEN (SELECT email FROM users WHERE id=b.subject_id) ELSE (SELECT name FROM groups WHERE id=b.subject_id) END, '?'),
		b.namespaces, b.permissions, b.created_at
		FROM cluster_bindings b WHERE b.cluster_id=$1 ORDER BY b.id`, clusterID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanBindings(rows)
}

func scanBindings(rows pgx.Rows) ([]Binding, error) {
	var out []Binding
	for rows.Next() {
		var b Binding
		if err := rows.Scan(&b.ID, &b.ClusterID, &b.SubjectType, &b.SubjectID, &b.SubjectName, &b.Namespaces, &b.Permissions, &b.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// BindingsForUser returns the user's direct and group bindings.
func (s *Store) BindingsForUser(ctx context.Context, userID int64) ([]Binding, error) {
	rows, err := s.Pool.Query(ctx, `SELECT b.id, b.cluster_id, b.subject_type, b.subject_id, '', b.namespaces, b.permissions, b.created_at
		FROM cluster_bindings b
		WHERE (b.subject_type='user' AND b.subject_id=$1)
		   OR (b.subject_type='group' AND b.subject_id IN (SELECT group_id FROM group_members WHERE user_id=$1))`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanBindings(rows)
}

func (s *Store) CreateBinding(ctx context.Context, b *Binding) (int64, error) {
	var id int64
	err := s.Pool.QueryRow(ctx, `INSERT INTO cluster_bindings (cluster_id, subject_type, subject_id, namespaces, permissions) VALUES ($1,$2,$3,$4,$5) RETURNING id`,
		b.ClusterID, b.SubjectType, b.SubjectID, b.Namespaces, b.Permissions).Scan(&id)
	return id, err
}

func (s *Store) UpdateBinding(ctx context.Context, clusterID, id int64, ns, perms []string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE cluster_bindings SET namespaces=$3, permissions=$4 WHERE cluster_id=$1 AND id=$2`, clusterID, id, ns, perms)
	return err
}

func (s *Store) DeleteBinding(ctx context.Context, clusterID, id int64) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM cluster_bindings WHERE cluster_id=$1 AND id=$2`, clusterID, id)
	return err
}

// ---- Integrations ----

type Integration struct {
	ID         int64     `json:"id"`
	Type       string    `json:"type"`
	Name       string    `json:"name"`
	BaseURL    string    `json:"base_url"`
	Username   string    `json:"username"`
	TokenEnc   []byte    `json:"-"`
	KeyVersion string    `json:"key_version"`
	UpdatedAt  time.Time `json:"updated_at"`
}

func (s *Store) ListIntegrations(ctx context.Context) ([]Integration, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, type, name, base_url, username, token_enc, key_version, updated_at FROM integrations ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Integration
	for rows.Next() {
		var i Integration
		if err := rows.Scan(&i.ID, &i.Type, &i.Name, &i.BaseURL, &i.Username, &i.TokenEnc, &i.KeyVersion, &i.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func (s *Store) CreateIntegration(ctx context.Context, i *Integration, seal func(id int64) ([]byte, string, error)) (int64, error) {
	var id int64
	err := s.InTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO integrations (type, name, base_url, username, token_enc, key_version) VALUES ($1,$2,$3,$4,'\x00','pending') RETURNING id`,
			i.Type, i.Name, i.BaseURL, i.Username).Scan(&id); err != nil {
			return err
		}
		enc, ver, err := seal(id)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE integrations SET token_enc=$2, key_version=$3 WHERE id=$1`, id, enc, ver)
		return err
	})
	return id, err
}

func (s *Store) UpdateIntegration(ctx context.Context, id int64, name, baseURL, username string, enc []byte, ver string) error {
	if enc == nil {
		_, err := s.Pool.Exec(ctx, `UPDATE integrations SET name=$2, base_url=$3, username=$4, updated_at=now() WHERE id=$1`, id, name, baseURL, username)
		return err
	}
	_, err := s.Pool.Exec(ctx, `UPDATE integrations SET name=$2, base_url=$3, username=$4, token_enc=$5, key_version=$6, updated_at=now() WHERE id=$1`, id, name, baseURL, username, enc, ver)
	return err
}

func (s *Store) DeleteIntegration(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM integrations WHERE id=$1`, id)
	return err
}

// ---- KEK rotation helpers ----

type SealedRow struct {
	Table, Column string
	ID            int64
	Blob          []byte
	Version       string
}

// SealedRowsNotAt lists every encrypted column whose key_version differs from ver.
func (s *Store) SealedRowsNotAt(ctx context.Context, ver string) ([]SealedRow, error) {
	q := `SELECT 'clusters','credential_enc', id, credential_enc, key_version FROM clusters WHERE key_version <> $1
	UNION ALL SELECT 'integrations','token_enc', id, token_enc, key_version FROM integrations WHERE key_version <> $1
	UNION ALL SELECT 'user_mfa','totp_secret_enc', user_id, totp_secret_enc, key_version FROM user_mfa WHERE key_version <> $1`
	rows, err := s.Pool.Query(ctx, q, ver)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SealedRow
	for rows.Next() {
		var r SealedRow
		if err := rows.Scan(&r.Table, &r.Column, &r.ID, &r.Blob, &r.Version); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) UpdateSealedRow(ctx context.Context, r SealedRow, blob []byte, ver string) error {
	var q string
	switch r.Table {
	case "clusters":
		q = `UPDATE clusters SET credential_enc=$2, key_version=$3 WHERE id=$1`
	case "integrations":
		q = `UPDATE integrations SET token_enc=$2, key_version=$3 WHERE id=$1`
	case "user_mfa":
		q = `UPDATE user_mfa SET totp_secret_enc=$2, key_version=$3 WHERE user_id=$1`
	default:
		return ErrNotFound
	}
	_, err := s.Pool.Exec(ctx, q, r.ID, blob, ver)
	return err
}

func (s *Store) RegisterKeyVersion(ctx context.Context, ver string) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO encryption_keys (version) VALUES ($1) ON CONFLICT DO NOTHING`, ver)
	return err
}
