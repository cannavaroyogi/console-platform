# Dev Console

Internal developer platform (see `plan.md`): Kubernetes topology, pods, exec,
live logs and Jenkins Multibranch deploys behind login + mandatory TOTP 2FA,
per-cluster/namespace access and a hash-chained audit log.

- Backend: Go (`cmd/devconsole`, `internal/…`), PostgreSQL (migrations embedded), optional Redis.
- Frontend: Next.js static export in `web/`, embedded into the binary (`make build`).
- Deploy: see **`deploy/README.md`** (this VM, other Kubernetes, Docker Compose, separate DB VM).
- Work status / handoff notes: **`PROGRESS.md`** (update it when continuing work).

```bash
make build                      # web → internal/webui/dist → bin/devconsole
make test                       # unit tests
./deploy/vm-local/install.sh    # build image in k3s + helm upgrade (this VM)
E2E_URL=https://console.goylearncloud.xyz E2E_ADMIN=… E2E_ADMIN_PASSWORD=… go run ./test/e2e
```

CLI (inside the pod: `kubectl -n devconsole-system exec -i deploy/devconsole-api -- /devconsole …`):
`gen-kek [ver]`, `migrate`, `create-admin <email> [name]` (password on stdin),
`register-cluster <name> <server> [env]` (`{"ca":…,"token":…}` on stdin), `list-clusters`, `rewrap`.
