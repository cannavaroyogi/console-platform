-- Dev Console schema (plan.md section 8)

CREATE TABLE users (
    id              BIGSERIAL PRIMARY KEY,
    email           TEXT NOT NULL UNIQUE,
    name            TEXT NOT NULL,
    password_hash   TEXT NOT NULL,
    role            TEXT NOT NULL DEFAULT 'developer' CHECK (role IN ('admin', 'developer')),
    is_active       BOOLEAN NOT NULL DEFAULT TRUE,
    failed_logins   INT NOT NULL DEFAULT 0,
    locked_until    TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE user_mfa (
    user_id         BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    totp_secret_enc BYTEA NOT NULL,
    key_version     TEXT NOT NULL,
    enabled_at      TIMESTAMPTZ,            -- NULL = enrollment started, not confirmed
    last_used_step  BIGINT NOT NULL DEFAULT 0
);

CREATE TABLE user_backup_codes (
    id          BIGSERIAL PRIMARY KEY,
    user_id     BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    code_hash   TEXT NOT NULL,
    used_at     TIMESTAMPTZ
);
CREATE INDEX ON user_backup_codes (user_id);

CREATE TABLE user_sessions (
    id              BIGSERIAL PRIMARY KEY,
    user_id         BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash      BYTEA NOT NULL UNIQUE,
    mfa_passed      BOOLEAN NOT NULL DEFAULT FALSE,
    ip              TEXT NOT NULL DEFAULT '',
    user_agent      TEXT NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at      TIMESTAMPTZ NOT NULL
);
CREATE INDEX ON user_sessions (user_id);

CREATE TABLE trusted_devices (
    id          BIGSERIAL PRIMARY KEY,
    user_id     BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash  BYTEA NOT NULL UNIQUE,
    label       TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at  TIMESTAMPTZ NOT NULL,
    revoked_at  TIMESTAMPTZ
);
CREATE INDEX ON trusted_devices (user_id);

CREATE TABLE groups (
    id      BIGSERIAL PRIMARY KEY,
    name    TEXT NOT NULL UNIQUE
);

CREATE TABLE group_members (
    group_id    BIGINT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    user_id     BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    PRIMARY KEY (group_id, user_id)
);

CREATE TABLE clusters (
    id              BIGSERIAL PRIMARY KEY,
    name            TEXT NOT NULL UNIQUE,
    environment     TEXT NOT NULL DEFAULT 'sandbox' CHECK (environment IN ('sandbox', 'staging', 'production')),
    color           TEXT NOT NULL DEFAULT '#5B8CFF',
    api_server      TEXT NOT NULL,
    ca_fingerprint  TEXT NOT NULL DEFAULT '',
    credential_enc  BYTEA NOT NULL,
    key_version     TEXT NOT NULL,
    status          TEXT NOT NULL DEFAULT 'unknown',
    status_message  TEXT NOT NULL DEFAULT '',
    last_checked_at TIMESTAMPTZ,
    created_by      BIGINT REFERENCES users(id) ON DELETE SET NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE cluster_bindings (
    id              BIGSERIAL PRIMARY KEY,
    cluster_id      BIGINT NOT NULL REFERENCES clusters(id) ON DELETE CASCADE,
    subject_type    TEXT NOT NULL CHECK (subject_type IN ('user', 'group')),
    subject_id      BIGINT NOT NULL,
    namespaces      TEXT[] NOT NULL DEFAULT '{}',
    permissions     TEXT[] NOT NULL DEFAULT '{view}',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX ON cluster_bindings (subject_type, subject_id);

CREATE TABLE integrations (
    id          BIGSERIAL PRIMARY KEY,
    type        TEXT NOT NULL CHECK (type IN ('jenkins')),
    name        TEXT NOT NULL UNIQUE,
    base_url    TEXT NOT NULL,
    username    TEXT NOT NULL,
    token_enc   BYTEA NOT NULL,
    key_version TEXT NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE service_mappings (
    cluster_id  BIGINT NOT NULL REFERENCES clusters(id) ON DELETE CASCADE,
    namespace   TEXT NOT NULL,
    deployment  TEXT NOT NULL,
    jenkins_job TEXT NOT NULL,
    PRIMARY KEY (cluster_id, namespace, deployment)
);

CREATE TABLE exec_sessions (
    id                  BIGSERIAL PRIMARY KEY,
    user_id             BIGINT NOT NULL REFERENCES users(id),
    cluster_id          BIGINT NOT NULL REFERENCES clusters(id) ON DELETE CASCADE,
    namespace           TEXT NOT NULL,
    pod                 TEXT NOT NULL,
    container           TEXT NOT NULL,
    shell               TEXT NOT NULL DEFAULT '',
    started_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    ended_at            TIMESTAMPTZ,
    end_reason          TEXT NOT NULL DEFAULT '',
    recording_uri       TEXT NOT NULL DEFAULT '',
    recording_dek_enc   BYTEA,
    recording_bytes     BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX ON exec_sessions (user_id, started_at DESC);

-- Encrypted asciicast recordings. Default storage backend ("db://<id>") so that
-- every replica can serve them; an OSS backend can replace it later.
CREATE TABLE exec_recordings (
    session_id  BIGINT PRIMARY KEY REFERENCES exec_sessions(id) ON DELETE CASCADE,
    data_enc    BYTEA NOT NULL
);

CREATE TABLE audit_logs (
    id          BIGSERIAL PRIMARY KEY,
    ts          TIMESTAMPTZ NOT NULL DEFAULT now(),
    actor_id    BIGINT,
    actor_email TEXT NOT NULL DEFAULT '',
    action      TEXT NOT NULL,
    target      TEXT NOT NULL DEFAULT '',
    cluster_id  BIGINT,
    namespace   TEXT NOT NULL DEFAULT '',
    result      TEXT NOT NULL,
    ip          TEXT NOT NULL DEFAULT '',
    metadata    JSONB NOT NULL DEFAULT '{}',
    prev_hash   TEXT NOT NULL,
    hash        TEXT NOT NULL
);
CREATE INDEX ON audit_logs (ts DESC);
CREATE INDEX ON audit_logs (actor_id, ts DESC);

CREATE TABLE encryption_keys (
    version     TEXT PRIMARY KEY,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    retired_at  TIMESTAMPTZ
);
