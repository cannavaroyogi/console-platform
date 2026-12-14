# Progress & konteks kerja — Dev Console

Catatan untuk melanjutkan pekerjaan kalau riwayat chat hilang. Terakhir diperbarui: **2026-12-13**.
Spesifikasi lengkap ada di `plan.md`; dokumen ini mencatat keputusan, status, dan sisa pekerjaan.

## 1. Permintaan user (ringkas)

1. Bangun platform sesuai `plan.md`: Go backend + Next.js static export (di-embed), login + TOTP 2FA wajib,
   RBAC per cluster/namespace, topology, pods, exec, live logs, Jenkins Multibranch, audit log hash-chain,
   envelope encryption (KEK di Secret, di-mount sebagai file).
2. PostgreSQL di VM ini di-deploy di **namespace yang sama** dengan platform (`devconsole-system`).
   Pod platform **wajib** punya env koneksi DB (`DB_HOST`, `DB_PORT`, `DB_NAME`, `DB_USER`, `DB_SSLMODE`,
   `DB_PASSWORD` dari Secret) supaya DB bisa dipindah ke VM lain cukup dengan ganti env.
3. IngressRoute di VM ini: **`console.goylearncloud.xyz`**.
4. Folder `deploy/` berisi pilihan siap pakai (dengan dependensi) untuk VM/server lain.
5. Hapus semua kata "paydia" (sudah selesai, lihat bagian 5).
6. Tulis tata cara akses namespace (selesai: `deploy/AKSES-NAMESPACE.md`).

## 2. Lingkungan VM ini

| Hal | Nilai |
|---|---|
| Cluster | k3s v1.34.6 single-node `vm-4-137-opencloudos` (10.11.4.137), 2 CPU, RAM sempit (~2.8 GB free) |
| User OS | `dev`, **tanpa sudo, tanpa Docker** → image dibangun di dalam k3s pakai kaniko |
| Ingress | Traefik 3.6 (entrypoints `web`, `websecure`), Cloudflare di depan |
| TLS | wildcard `*.goylearncloud.xyz` disalin dari `lms/lms-tls` → `devconsole-system/console-tls` |
| Go | 1.24.11, `GOTOOLCHAIN=local`, `GOSUMDB=off` → versi dependensi di-pin (lihat `go.mod`) |
| Node | v26 (Next.js 16, React 19) |
| Cluster dipakai bersama | namespace `lab-*`, `labdemo-*`, `lms`, `werewolf3d`, `topology-demo`, `sigil-test`. **Jangan ubah config Traefik di kube-system.** Perubahan di namespace project lain perlu izin user. |

## 3. Status deploy saat ini (VM ini)

- URL: **https://console.goylearncloud.xyz** (sudah jalan).
- Helm release `devconsole` di `devconsole-system`, revision terbaru, image `localhost:5001/devconsole:<tag di bin/.last-tag>`.
- Pod: `devconsole-api` ×2, `devconsole-postgres-0` (TLS on, scram), `devconsole-redis`, `registry` (hostPort 127.0.0.1:5001).
- Env DB di pod: `DB_HOST=devconsole-postgres.devconsole-system.svc.cluster.local`, `DB_SSLMODE=require`, password dari Secret `devconsole-db`.
- Cluster terdaftar di platform: `local` (id 1, env sandbox, `https://kubernetes.default.svc`), status connected.
- User: admin **`goy@learncloud.xyz`** (aktif). Akun tes `*@devconsole.test` sudah **dinonaktifkan**.
- Secret penting: `devconsole-kek` (KEK — **harus di-backup offline**), `devconsole-session`, `devconsole-db`, `console-tls`, `devconsole-token` (token SA untuk register cluster).
- Namespace yang sudah dibuka ke `devconsole:developers` (RoleBinding `devconsole-developers`):
  - `topology-demo` (via Helm, `developerNamespaces`)
  - `devconsole-demo` (via `deploy/vm-local/demo-app.yaml`, namespace demo milik kita)
  - `werewolf3d` (**dibuat manual oleh user** dengan kubectl, 2026-12-13 — jangan tambahkan juga ke `developerNamespaces`, Helm akan bentrok)

## 4. Hasil tes

- `go test ./...` lulus (auth, cluster, crypto, jenkins, logs, rbac). `helm lint` lulus.
- E2E `go run ./test/e2e` ke URL publik: **0 failure** — login/2FA/CSRF/logout, topology lengkap + watch WS,
  describe/YAML/events, pods + metrics, logs WS + level, exec (termasuk setelah idle 75 detik, jadi timeout
  Traefik 60s aman), restart/rollout, RBAC developer, audit chain, rekaman asciicast.
- Belum dites: **halaman Jenkins** (belum ada Jenkins terhubung), opsi `compose-full/` dan `db-vm/` belum
  pernah dijalankan (tidak ada Docker di VM ini; hanya lolos `docker compose config`).

## 5. Riwayat perubahan penting

| Kapan | Perubahan |
|---|---|
| 12-12 | Implementasi penuh backend, frontend, Helm chart, deploy VM ini |
| 12-12 | Fix: migrasi tidak melepas koneksi → CLI di pod hang (`internal/store/store.go`) |
| 12-12 | Fix: exec tidak menerima input setelah fallback `/bin/bash` → `/bin/sh` (`internal/exec/exec.go`, stdin per percobaan + antrian sampai shell siap) |
| 12-12 | Fix: template NetworkPolicy rusak (`deploy/helm/devconsole/templates/networkpolicy.yaml`) |
| 12-13 | Hapus "paydia": anotasi jadi **`devconsole/jenkins-job`** dan **`devconsole/build`**, teks UI "Developer Platform", contoh host `devconsole.example.com`; `plan.md` ikut diubah |
| 12-13 | Pesan error "Kubernetes RBAC denied" ditambah petunjuk cara membuka namespace (`internal/httpapi/server.go`) — sudah di-deploy |
| 12-13 | Dokumen `deploy/AKSES-NAMESPACE.md` (dua lapis izin, RoleBinding, cabut akses) |
| 12-13 | Halaman login dibuat ulang sesuai mockup `project/Login.dc.html` (artifact Gktmcev2TFw5sfCh4WTEDe): panel kiri animasi (grid, orbit, terminal deploy, kartu fitur bergantian), kotak OTP bergetar saat salah, ring 30 detik sinkron dengan waktu TOTP, layar "You're in". CSS di `web/app/globals.css` (prefix `lg-`). Teks "Paydia" dari mockup diganti netral; tombol passkey dan link reset password dari mockup tidak dibuat (fiturnya belum ada) |

## 6. Sisa pekerjaan / langkah berikutnya

1. **Backup KEK** offline (belum dikonfirmasi user):
   `kubectl -n devconsole-system get secret devconsole-kek -o jsonpath='{.data.keys\.json}' | base64 -d`
2. **Jenkins**: isi di Administration → Integrations, lalu tes halaman Jenkins (services, build, console, rollout).
   Deployment yang mau ter-mapping butuh anotasi `devconsole/jenkins-job: "<service>"`.
3. Opsional (ditawarkan, belum diminta): sembunyikan graph/daftar pods kalau RoleBinding namespace belum ada
   (sekarang graph & daftar pods tetap tampil via SA platform; describe/logs/exec/restart/scale ditolak).
4. Opsional: namespace lain yang mau dibuka → lihat `deploy/AKSES-NAMESPACE.md`.
5. Kode sudah di git: `git@github.com:cannavaroyogi/console-platform.git` (branch `main`, repo GitHub memakai object format SHA-256 — clone dengan git ≥ 2.42).

## 7. Peta file

| Path | Isi |
|---|---|
| `cmd/devconsole/main.go` | server + CLI: `gen-kek`, `migrate`, `create-admin`, `register-cluster`, `list-clusters`, `rewrap` |
| `internal/` | `config`, `crypto` (envelope), `store` (pgx), `audit`, `auth` (Argon2id, TOTP, sesi), `rbac`, `cluster` (impersonation, informer), `topology`, `pods`, `exec`, `logs`, `jenkins`, `httpapi`, `webui` (embed) |
| `migrations/` | skema SQL (embedded) |
| `web/` | Next.js: login, topology, pods, logs, jenkins, admin, account |
| `test/e2e/main.go` | smoke test end-to-end |
| `deploy/README.md` | semua opsi deploy + daftar env |
| `deploy/vm-local/` | VM ini: `install.sh`, `build-image.sh` (kaniko), `registry.yaml`, `values.yaml`, `demo-app.yaml` |
| `deploy/k8s-other/` | Kubernetes lain: `values-bundled.yaml`, `values-external-db.yaml`, `create-secrets.sh` |
| `deploy/compose-full/` | VM Docker: app + Postgres + Redis (+ Caddy) |
| `deploy/db-vm/` | PostgreSQL saja di VM terpisah (TLS + scram) |
| `deploy/helm/devconsole/` | Helm chart |
| `deploy/cluster-bootstrap/` | RBAC untuk cluster yang dikelola + `register-info.sh` |
| `deploy/AKSES-NAMESPACE.md` | tata cara akses namespace |

## 8. Perintah yang sering dipakai

```bash
cd /home/dev/dev-console
make build && make test                       # build web+binary, unit test
./deploy/vm-local/install.sh                  # build image + helm upgrade (VM ini)
kubectl -n devconsole-system get pods
kubectl -n devconsole-system logs deploy/devconsole-api --tail=50
kubectl -n devconsole-system exec deploy/devconsole-api -- /devconsole list-clusters
# e2e (butuh admin tanpa 2FA atau E2E_TOTP_SECRET)
E2E_URL=https://console.goylearncloud.xyz E2E_ADMIN=... E2E_ADMIN_PASSWORD=... GOTOOLCHAIN=local go run ./test/e2e
```

## 9. Penyimpangan dari plan.md

- Rekaman exec disimpan terenkripsi di PostgreSQL (`exec_recordings`), bukan OSS.
- Query DB ditulis manual dengan pgx, bukan sqlc.
- Anotasi memakai prefix `devconsole/` (bukan domain), sesuai permintaan hapus "paydia".
