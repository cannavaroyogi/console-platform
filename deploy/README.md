# Deploying Dev Console

The platform is one image (Go API + embedded UI). It needs **PostgreSQL**
(required), **Redis** (optional, shared rate limits/cache between replicas),
two secrets mounted as files (**KEK** for envelope encryption, **session key**)
and, optionally, a Jenkins API token.

The database connection always comes from environment variables, so the DB can
move to another machine by changing env only:

| Env | Meaning | Default |
|---|---|---|
| `DB_HOST` | PostgreSQL host / IP | `localhost` |
| `DB_PORT` | port | `5432` |
| `DB_NAME` | database | `devconsole` |
| `DB_USER` | user | `devconsole` |
| `DB_PASSWORD` / `DB_PASSWORD_FILE` | password (from a Secret) | — |
| `DB_SSLMODE` | `require`, `verify-ca`, `verify-full`, `disable` | `require` |
| `DB_SSLROOTCERT` | CA file for `verify-*` | — |
| `DATABASE_URL` / `DATABASE_URL_FILE` | full DSN, overrides all of the above | — |

Other env: `REDIS_URL(_FILE)`, `KEK_FILE`, `SESSION_KEY_FILE`, `JENKINS_URL`,
`JENKINS_USER`, `JENKINS_API_TOKEN_FILE`, `JENKINS_CA_FILE`, `CLIENT_IP_HEADER`,
`SESSION_IDLE_TIMEOUT` (30m), `SESSION_ABSOLUTE_TIMEOUT` (8h),
`EXEC_IDLE_TIMEOUT` (15m), `EXEC_MAX_DURATION` (2h), `EXEC_MAX_PER_USER` (3),
`LOGS_MAX_STREAMS_PER_USER` (5), `COOKIE_SECURE` (true). See
`internal/config/config.go`.

## Options

| Folder | Where | What runs where |
|---|---|---|
| `vm-local/` | **this VM** (k3s, no Docker) | ns `devconsole-system`: API ×2, PostgreSQL, Redis, small registry; host `console.goylearncloud.xyz` |
| `k8s-other/values-bundled.yaml` | any other Kubernetes / k3s | API + PostgreSQL + Redis in one namespace (Helm) |
| `k8s-other/values-external-db.yaml` | Kubernetes + DB on another VM | API + Redis in the cluster, PostgreSQL from `db-vm/` |
| `compose-full/` | plain VM / server with Docker | API + PostgreSQL + Redis (+ optional Caddy for TLS) |
| `db-vm/` | separate DB VM with Docker | PostgreSQL only, TLS + scram, `hostssl` only |
| `helm/devconsole/` | the chart used by the Kubernetes options | |
| `cluster-bootstrap/` | every cluster the platform manages | ServiceAccount + ClusterRoles (+ RoleBinding per namespace) |

Opening namespaces to users (RoleBinding + web access): **`AKSES-NAMESPACE.md`**.

### A. This VM (`vm-local/`)

```bash
./deploy/vm-local/install.sh          # build binary → kaniko image → helm upgrade --install
# first admin (password from stdin, 2FA enrollment at first login):
read -rs PW; echo "$PW" | kubectl -n devconsole-system exec -i deploy/devconsole-api -- /devconsole create-admin you@example.com "Your Name"
```

The script creates the KEK once and prints how to **back it up**, copies the
`*.goylearncloud.xyz` wildcard certificate into `console-tls`, and registers
this k3s as cluster `local` (ServiceAccount token from `devconsole-token`).

**Move PostgreSQL off this VM later:** set up `db-vm/` on the new machine,
copy the data (`pg_dump`/`pg_restore`), then:

```bash
kubectl -n devconsole-system create secret generic devconsole-db-ca --from-file=ca.crt=deploy/db-vm/certs/ca.crt
# the existing Secret devconsole-db (key "password") can be reused if you keep the password
helm upgrade devconsole deploy/helm/devconsole -n devconsole-system -f deploy/vm-local/values.yaml \
  --set image.tag=$(cat bin/.last-tag) --set postgres.enabled=false \
  --set database.host=<db-vm-ip> --set database.sslmode=verify-full --set database.caSecret=devconsole-db-ca
```

Only the `DB_*` env of the API pods changes; nothing else.

### B. Another Kubernetes cluster (`k8s-other/`)

```bash
docker build -t registry.example.com/devconsole:1.0.0 . && docker push …
kubectl create ns devconsole-system
deploy/k8s-other/create-secrets.sh devconsole-system           # KEK + session (back up the KEK)
kubectl -n devconsole-system create secret tls devconsole-tls --cert=… --key=…
kubectl -n devconsole-system create secret generic devconsole-jenkins --from-literal=token=…   # optional
helm upgrade --install devconsole deploy/helm/devconsole -n devconsole-system \
  -f deploy/k8s-other/values-bundled.yaml [-f deploy/k8s-other/values-external-db.yaml]
```

Not on Traefik? Set `ingressRoute.enabled=false`, `ingress.enabled=true`,
`ingress.className=nginx` (raise proxy timeouts for WebSockets: exec/logs).

### C. Plain VM with Docker (`compose-full/`)

```bash
cd deploy/compose-full
./init.sh console.example.com        # secrets/, certs/, .env
docker compose up -d --build         # add --profile caddy for automatic HTTPS
echo 'StrongPassw0rd!' | docker compose exec -T api /devconsole create-admin you@example.com "Your Name"
```

To use an external DB: set `DB_HOST` in `.env`, copy that DB's `ca.crt` to
`certs/ca.crt` and its password to `secrets/db_password`, and remove the
`postgres` service (or leave it stopped).

### D. PostgreSQL on its own VM (`db-vm/`)

```bash
cd deploy/db-vm && ./init.sh 10.0.0.50 && docker compose up -d
```

Gives `secrets/db_password` and `certs/ca.crt` for the platform. Firewall 5432
to the platform's nodes only.

## After installing (all options)

1. Sign in as the admin, enroll TOTP, store the backup codes.
2. On each managed cluster: `kubectl apply -f deploy/cluster-bootstrap/devconsole-rbac.yaml`,
   one `namespace-rolebinding.example.yaml` per namespace opened to developers,
   then `deploy/cluster-bootstrap/register-info.sh` and paste the values into
   **Administration → Clusters & access → Add cluster**.
3. Add users / groups and grant cluster access (namespaces + permissions).
4. Jenkins: **Administration → Integrations** (token stored encrypted) or the
   `jenkins.*` Helm values / `JENKINS_*` env.
5. Back up the KEK offline (two people). Without it, stored kubeconfigs,
   tokens, TOTP secrets and exec recordings cannot be decrypted.

## KEK rotation

Add a new version to the KEK Secret (`{"current":"v2","keys":{"v1":"…","v2":"…"}}`),
roll the API pods, then **Administration** → `POST /api/admin/kek/rewrap` (or
`devconsole rewrap` in a pod). When it reports 0 remaining, drop `v1`.
