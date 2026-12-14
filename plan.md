# Dev Console — Rencana Implementasi
 
Platform internal untuk developer: melihat topology deployment, mengelola pod, exec ke container, live logs, dan mengelola pipeline Jenkins (Multibranch). Dibangun dengan **Go** dan di-deploy di **Kubernetes**, mengikuti mockup desain (Login + 2FA, Topology, Pods & Exec, Live logs, Jenkins pipelines).
 
**Mockup desain:** https://claude.ai/artifact/Gktmcev2TFw5sfCh4WTEDe
 
| Artboard | Isi |
|---|---|
| 00 · Sign in + 2FA | Login email/password, verifikasi TOTP 6 digit, backup code / security key, trust device |
| 01 · Topology | Graph IngressRoute → Service → Deployment → Pods (+ HPA, ConfigMap, Secret), detail & events |
| 02 · Pods & Exec | Tabel pod, aksi Logs/Exec, terminal web dengan tab sesi, pilih container & shell |
| 03 · Live logs | Stream realtime, pilih container / all containers / previous instance, filter level, auto-refresh |
| 04 · Jenkins pipelines | Multibranch per service (branches / PR / tags), stage view, console, build with parameters |
 
---
 
## 1. Tujuan & Prinsip
 
- Developer bisa debug dan deploy **tanpa memegang kubeconfig** dan tanpa akses langsung ke Jenkins.
- **Admin** yang mendaftarkan cluster (kubeconfig) dan menentukan user mana boleh mengakses cluster/namespace apa, dengan aksi apa.
- **Semua data sensitif dienkripsi at rest** (kubeconfig, token Jenkins, secret TOTP, rekaman sesi exec). Password dan token sesi di-hash, bukan dienkripsi.
- Semua aksi penting tercatat di **audit log** (siapa, kapan, cluster/namespace/pod mana, aksi apa), sesuai kebutuhan audit OJK/BI.
- Least privilege di dua lapis: RBAC di platform **dan** RBAC Kubernetes (melalui impersonation).
 
---
 
## 2. Scope
 
### MVP (fase 1–4)
| Modul | Fitur |
|---|---|
| Auth | Login email + password, 2FA TOTP wajib, backup codes, trust device 30 hari, session management |
| Admin | CRUD cluster (upload kubeconfig terenkripsi), test koneksi, assign cluster + namespace + permission ke user/group |
| Topology | Graph IngressRoute/Ingress → Service → Deployment → ReplicaSet → Pod, plus HPA, ConfigMap, Secret (nama saja), auto-refresh realtime |
| Pods | List pod per namespace, status, restart, CPU/memory (metrics-server), restart rollout, scale |
| Exec | Terminal web (xterm.js) via WebSocket, pilih container & shell, rekaman sesi, idle timeout |
| Live logs | Stream realtime, pilih container, all containers, previous instance, filter level & teks, pause/resume, interval auto-refresh |
| Jenkins | List Multibranch project per service → branches/PR/tags, status build, stage view, console output realtime, trigger build with parameters, abort, scan repository |
| Audit | Audit log semua aksi, export ke ELK/Wazuh |
 
### Setelah MVP
- WebAuthn / passkey sebagai faktor kedua.
- Approval flow untuk exec ke production (JIT access).
- Multi Jenkins instance.
- Notifikasi (Slack/Telegram) untuk build gagal & pod CrashLoopBackOff.
 
---
 
## 3. Arsitektur
 
```
                 ┌──────────────────────────────────────────────┐
 Browser  ──TLS──▶  Traefik IngressRoute (devconsole.example.com)  │
 (Next.js SPA)   └───────────────┬──────────────────────────────┘
                                 │ HTTP + WebSocket
                     ┌───────────▼───────────┐
                     │  devconsole-api (Go)   │  2+ replicas
                     │  ─ REST API            │
                     │  ─ WS: exec, logs,     │
                     │    topology events     │
                     │  ─ Cluster manager     │──── client-go ───▶ K8s API cluster A, B, C
                     │  ─ Jenkins client      │──── HTTPS REST ──▶ Jenkins (VM terpisah, di luar cluster)
                     │  ─ Crypto (envelope)   │◀─── KEK (file dari K8s Secret)
                     └──────┬──────────┬──────┘
                            │          │
                     ┌──────▼───┐  ┌───▼────┐
                     │PostgreSQL│  │ Redis  │ (session cache, rate limit,
                     │ (RDS)    │  │        │  pub/sub antar replica)
                     └──────────┘  └────────┘
                            │
                     Object storage (OSS) — rekaman sesi exec terenkripsi
```
 
### Tech stack
 
**Backend (Go)**
| Kebutuhan | Library |
|---|---|
| HTTP router | `github.com/go-chi/chi/v5` |
| WebSocket | `github.com/coder/websocket` |
| Kubernetes | `k8s.io/client-go` (typed + dynamic client untuk CRD Traefik), `k8s.io/client-go/tools/remotecommand` untuk exec, `k8s.io/metrics` |
| Database | `github.com/jackc/pgx/v5` + `sqlc` (query type-safe), `golang-migrate` |
| Crypto | standard library `crypto/aes`, `crypto/cipher` (AES-256-GCM), `golang.org/x/crypto/argon2`, `golang.org/x/crypto/hkdf` |
| 2FA | `github.com/pquerna/otp` (TOTP RFC 6238), nanti `github.com/go-webauthn/webauthn` |
| Config | env var + file dari Secret (`caarlos0/env`) |
| Logging | `log/slog` (JSON) |
| Metrics | `prometheus/client_golang` |
 
**Frontend**
- Next.js (static export, di-embed ke binary Go dengan `go:embed` → satu image, satu deployment).
- `@xterm/xterm` untuk terminal exec, React Flow untuk graph topology, virtualized list untuk live logs (ribuan baris tetap ringan).
 
**Kenapa Go cocok:** client-go adalah library resmi Kubernetes (exec, logs, informer semuanya tersedia), goroutine pas untuk banyak stream logs/exec bersamaan, dan hasilnya satu binary kecil yang mudah di-container-kan.
 
---
 
## 4. Manajemen Cluster & Kubeconfig (Admin)
 
### 4.1 Alur admin menambah cluster
1. Admin buka **Admin → Clusters → Add cluster**.
2. Pilih metode:
   - **Upload kubeconfig** (file atau paste).
   - **Service account token**: isi API server URL, CA cert, dan token.
3. Backend memvalidasi:
   - Parse kubeconfig, ambil **satu context** saja (admin pilih context jika ada beberapa).
   - Tolak kubeconfig dengan `exec` credential plugin atau `auth-provider` yang menjalankan command lokal (risiko eksekusi command di pod platform).
   - Test koneksi: `GET /version` dan `SelfSubjectRulesReview` untuk menampilkan permission yang dimiliki credential tersebut.
4. Kubeconfig **dienkripsi** (lihat bagian 5) lalu disimpan. Plaintext tidak pernah ditulis ke disk atau log.
5. Admin set label cluster: nama, environment (`sandbox` / `staging` / `production`), warna badge.
 
### 4.2 Onboarding cluster: ServiceAccount & ClusterRole
Jangan pakai kubeconfig `cluster-admin` pribadi sebagai credential tersimpan. Di setiap cluster dibuat ServiceAccount khusus `devconsole` beserta RBAC-nya. Ada dua cara:
 
**Cara A — Manual sekali per cluster (MVP).** Repo menyediakan satu file `deploy/cluster-bootstrap/devconsole-rbac.yaml`. Admin cukup menjalankan:
 
```bash
kubectl apply -f devconsole-rbac.yaml
kubectl -n devconsole-system get secret devconsole-token -o jsonpath='{.data.token}' | base64 -d
kubectl -n devconsole-system get secret devconsole-token -o jsonpath='{.data.ca\.crt}' | base64 -d
```
 
Lalu API server URL, CA, dan token di-paste ke **Admin → Clusters → Add cluster**.
 
**Cara B — Bootstrap wizard (setelah MVP).** Admin upload kubeconfig admin **sekali**. Platform memakai credential itu untuk meng-apply manifest yang sama, membuat token SA, menyimpan **hanya token SA** (terenkripsi), lalu membuang kubeconfig admin dari memory. Kubeconfig admin tidak pernah disimpan.
 
Isi `devconsole-rbac.yaml`:
 
```yaml
apiVersion: v1
kind: Namespace
metadata:
  name: devconsole-system
---
apiVersion: v1
kind: ServiceAccount
metadata:
  name: devconsole
  namespace: devconsole-system
---
# Token long-lived (K8s >= 1.24 tidak lagi membuat otomatis)
apiVersion: v1
kind: Secret
metadata:
  name: devconsole-token
  namespace: devconsole-system
  annotations:
    kubernetes.io/service-account.name: devconsole
type: kubernetes.io/service-account-token
---
# 1) Read-only untuk informer topology & list pod (identitas platform sendiri)
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: devconsole-reader
rules:
  - apiGroups: [""]
    resources: ["pods", "services", "endpoints", "configmaps", "namespaces", "events"]
    verbs: ["get", "list", "watch"]
  - apiGroups: ["apps"]
    resources: ["deployments", "replicasets", "statefulsets", "daemonsets"]
    verbs: ["get", "list", "watch"]
  - apiGroups: ["autoscaling"]
    resources: ["horizontalpodautoscalers"]
    verbs: ["get", "list", "watch"]
  - apiGroups: ["networking.k8s.io"]
    resources: ["ingresses"]
    verbs: ["get", "list", "watch"]
  - apiGroups: ["traefik.io", "traefik.containo.us"]
    resources: ["ingressroutes"]
    verbs: ["get", "list", "watch"]
  - apiGroups: ["metrics.k8s.io"]
    resources: ["pods"]
    verbs: ["get", "list"]
---
# 2) Boleh impersonate HANYA user/group berprefix devconsole:
#    (nama user divalidasi di platform; group dibatasi resourceNames)
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: devconsole-impersonator
rules:
  - apiGroups: [""]
    resources: ["users"]
    verbs: ["impersonate"]
  - apiGroups: [""]
    resources: ["groups"]
    verbs: ["impersonate"]
    resourceNames: ["devconsole:viewers", "devconsole:developers", "devconsole:operators"]
---
# 3) Role yang dipakai saat impersonation (aksi user)
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: devconsole-developer
rules:
  - apiGroups: [""]
    resources: ["pods", "pods/log"]
    verbs: ["get", "list", "watch"]
  - apiGroups: [""]
    resources: ["pods/exec"]
    verbs: ["create", "get"]
  - apiGroups: ["apps"]
    resources: ["deployments"]
    verbs: ["get", "list", "patch"]          # restart rollout
  - apiGroups: ["apps"]
    resources: ["deployments/scale"]
    verbs: ["get", "patch", "update"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: devconsole-reader
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: devconsole-reader}
subjects: [{kind: ServiceAccount, name: devconsole, namespace: devconsole-system}]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: devconsole-impersonator
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: devconsole-impersonator}
subjects: [{kind: ServiceAccount, name: devconsole, namespace: devconsole-system}]
```
 
**RoleBinding per namespace.** Group hasil impersonation baru punya hak di namespace yang di-bind. Contoh untuk namespace `payment`:
 
```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: devconsole-developers
  namespace: payment
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: devconsole-developer}
subjects: [{kind: Group, name: "devconsole:developers", apiGroup: rbac.authorization.k8s.io}]
```
 
- MVP: RoleBinding ini dibuat manual (atau lewat Helm/Kustomize/GitOps) untuk namespace yang dibuka ke developer. Jumlahnya sedikit dan jarang berubah.
- Granular per user (exec boleh/tidak, namespace mana) tetap diatur di platform lewat cluster binding (4.3). RBAC Kubernetes menjadi pagar terluar.
- Opsional nanti: platform membuat RoleBinding otomatis saat admin assign namespace. Ini butuh izin `create rolebindings` plus verb `bind` yang dibatasi `resourceNames` ke ClusterRole `devconsole-*` saja, supaya platform tidak bisa memberi dirinya hak lebih besar.
 
**Rotasi token SA:** hapus dan buat ulang Secret `devconsole-token`, lalu update di UI admin (**Rotate credential**). Jadwalkan misalnya tiap 90 hari.
 
### 4.3 Assign cluster ke user (ditentukan admin)
Model akses:
 
```
User / Group ──▶ Cluster Binding
                   ├─ cluster_id
                   ├─ namespaces: ["payment", "merchant"]  (atau "*")
                   └─ permissions: view | logs | exec | restart | scale | deploy
```
 
- User hanya melihat cluster yang di-assign ke dirinya (dropdown cluster di sidebar mockup).
- Permission dicek di platform **sebelum** request diteruskan ke Kubernetes.
- Request ke K8s dikirim dengan **impersonation** (`Impersonate-User: devconsole:<username>`, `Impersonate-Group: devconsole:developers`), jadi RBAC Kubernetes juga ikut menjaga. Jika ada bug di platform, K8s tetap menolak aksi di luar hak user.
- Di cluster dibuat RoleBinding per namespace untuk group `devconsole:developers`, `devconsole:admins`, dan seterusnya.
 
---
 
## 5. Desain Enkripsi
 
### 5.1 Envelope encryption (tanpa KMS)
```
KEK (Key Encryption Key)  ── 32 byte random, disimpan di K8s Secret `devconsole-kek`,
        │                    di-mount sebagai FILE ke pod (bukan env var)
        ▼
DEK (Data Encryption Key) ── random 32 byte per record, dibungkus (AES-256-GCM) oleh KEK
        │
        ▼
Data (kubeconfig, token) ── AES-256-GCM dengan DEK, nonce random 12 byte
```
 
Setiap kolom terenkripsi disimpan sebagai:
 
```
{ key_version, encrypted_dek, nonce, ciphertext }
```
 
- **AAD (Additional Authenticated Data)** = `table:column:record_id`. Ciphertext tidak bisa dipindah ke record lain (anti swap attack).
- **Pemisahan lokasi**: KEK ada di cluster (Secret), data terenkripsi ada di PostgreSQL (RDS). Bocornya backup DB saja tidak cukup untuk membuka kubeconfig.
- **Lindungi Secret di etcd**: aktifkan encryption at rest. Di K3s: jalankan server dengan `--secrets-encryption` (atau `k3s secrets-encrypt enable` lalu `k3s secrets-encrypt reencrypt` untuk cluster yang sudah jalan). Tanpa ini, Secret di etcd hanya base64.
- **RBAC**: hanya ServiceAccount pod devconsole yang boleh `get` Secret `devconsole-kek` (Role dengan `resourceNames`). Admin cluster lain tidak perlu akses namespace `devconsole-system`.
- **Rotasi KEK**: Secret menyimpan beberapa versi (`kek-v1`, `kek-v2`, `current: v2`). Data baru memakai versi terbaru, lalu job background me-rewrap DEK lama. Data tidak perlu didekripsi ulang seluruhnya. Versi lama dihapus setelah rewrap selesai.
- **Backup KEK offline** (WAJIB): simpan salinan KEK di password manager/brankas tim dengan akses terbatas (dua orang). **Jika KEK hilang, semua kubeconfig dan token terenkripsi tidak bisa dipulihkan.**
- Interface `KeyProvider` dibuat abstrak (`FileKeyProvider` untuk sekarang), supaya nanti bisa diganti ke KMS atau vault internal tanpa mengubah kode lain.
- Kubeconfig yang sudah didekripsi hanya hidup di memory (cache `rest.Config` per cluster). Tidak pernah ditulis ke disk.
 
### 5.2 Klasifikasi data
| Data | Perlakuan |
|---|---|
| Kubeconfig / SA token cluster | **Enkripsi** (envelope, AES-256-GCM) |
| Jenkins API token | **Enkripsi** |
| TOTP secret user | **Enkripsi** (harus bisa didekripsi untuk verifikasi kode) |
| Password user | **Hash** Argon2id (bukan enkripsi) |
| Backup codes 2FA | **Hash** Argon2id, sekali pakai |
| Session token, trusted-device token | **Hash** SHA-256 di DB; nilai asli hanya di cookie |
| Rekaman sesi exec | **Enkripsi** sebelum di-upload ke OSS (DEK per rekaman) |
| Audit log | Plaintext, tapi **hash chain** (setiap baris menyimpan hash baris sebelumnya) agar perubahan terdeteksi; kolom sensitif di-redact |
| Koneksi DB, Redis, K8s API, Jenkins | **TLS** wajib |
 
### 5.3 Aturan tambahan
- Secret tidak pernah dikirim balik ke frontend. API hanya mengembalikan metadata (nama cluster, server URL, fingerprint CA, waktu update).
- Logger punya redaction untuk field `token`, `password`, `kubeconfig`, `authorization`.
- Nilai Secret Kubernetes di halaman Topology/Config hanya menampilkan **nama dan key**, bukan isinya.
 
---
 
## 6. Autentikasi & 2FA (sesuai mockup login)
 
1. **Login**: email + password → verifikasi Argon2id. Rate limit per IP dan per akun; lockout sementara setelah 5 kali gagal.
2. **2FA wajib**: setelah password benar, sesi masih berstatus `mfa_pending` (cookie berumur 5 menit, hanya boleh memanggil endpoint verifikasi).
3. **Verifikasi TOTP**: kode 6 digit, toleransi ±1 step (30 detik), dan **anti-replay** (kode yang sama tidak bisa dipakai dua kali dalam window-nya).
4. **Alternatif**: backup code (sekali pakai), nanti security key/passkey (WebAuthn).
5. **Trust this device 30 hari**: cookie trusted-device terpisah, di-hash di DB, bisa dicabut user/admin.
6. **Enrollment pertama kali**: tampilkan QR code, user wajib memasukkan kode valid sebelum 2FA aktif, lalu tampilkan 10 backup code sekali saja.
7. **Session**: cookie `HttpOnly`, `Secure`, `SameSite=Strict`, idle timeout 30 menit, absolute timeout 8 jam (sesuai teks mockup). Proteksi CSRF untuk request yang mengubah data.
8. Admin bisa reset 2FA user (tercatat di audit log).
 
---
 
## 7. Detail Fitur Sesuai Mockup
 
### 7.1 Topology
- Per cluster, jalankan **SharedInformer** (list + watch) untuk Pod, Service, Endpoints, Deployment, ReplicaSet, HPA, ConfigMap, Ingress, dan IngressRoute (dynamic informer, CRD Traefik).
- Graph dibangun dari:
  - IngressRoute/Ingress → Service: dari `routes[].services[].name`.
  - Service → Pod: dari `spec.selector` cocok dengan label pod.
  - Deployment → ReplicaSet → Pod: dari `ownerReferences`.
  - ConfigMap/Secret: dari `envFrom`, `env.valueFrom`, dan `volumes` di pod template.
- Update dikirim ke browser via WebSocket/SSE (event `node.updated`), jadi auto-refresh tanpa polling berat.
- Informer berjalan dengan credential SA platform (read-only). Data yang dikirim ke user **difilter** sesuai namespace yang di-assign.
- **Describe per card** (IngressRoute, Service, Deployment, HPA, ConfigMap, Secret, Pod), dengan panel 3 tab:
  - **Describe**: memakai package resmi `k8s.io/kubectl/pkg/describe` (`describe.DescriberFor` untuk resource bawaan, `describe.GenericDescriberFor` untuk CRD seperti IngressRoute), sehingga hasilnya sama dengan `kubectl describe`. Bisa dikirim sebagai teks, atau di-parse ke key/value untuk tampilan rapi seperti di mockup.
  - **YAML**: object dari API dengan `managedFields` dibuang. Untuk **Secret**, nilai `data` selalu disamarkan; hanya nama key dan ukuran byte yang ditampilkan.
  - **Events**: `events.k8s.io/v1` dengan field selector `regarding.uid=<uid>`.
  - Request describe memakai impersonation user, jadi user hanya bisa describe resource di namespace yang diizinkan. Membaca Secret (nama key saja) butuh izin `get secrets`; jika tidak diberikan, kartu Secret hanya menampilkan nama.
 
### 7.2 Pods & aksi
- List dari cache informer + metrics dari `metrics.k8s.io` (polling 15 detik).
- Restart rollout = patch annotation `kubectl.kubernetes.io/restartedAt`. Scale = patch subresource `scale`. Keduanya memakai impersonation dan tercatat di audit.
 
### 7.3 Exec
- Endpoint: `GET /api/clusters/{id}/namespaces/{ns}/pods/{pod}/exec?container=app&shell=/bin/sh` (upgrade ke WebSocket).
- Backend memakai `remotecommand.NewWebSocketExecutor` (fallback SPDY) dengan impersonation, `TTY=true`, dan stream stdin/stdout/resize.
- Fallback shell: `/bin/bash` → `/bin/sh` → `sh`.
- **Recording**: output (dan input) disimpan dalam format asciicast v2, dienkripsi, lalu di-upload ke OSS. Metadata disimpan di DB: user, pod, container, durasi.
- Idle timeout 15 menit, max durasi sesi, dan max sesi bersamaan per user.
- Opsional: blocklist command berbahaya di production (dicek dari input stream; sifatnya best-effort, bukan pengganti RBAC).
 
### 7.4 Live logs
- `GET /api/.../pods/{pod}/logs?container=app&previous=false&follow=true&sinceSeconds=900&timestamps=true` (WebSocket).
- Backend: `Pods(ns).GetLogs(pod, &PodLogOptions{Container, Follow, Previous, Timestamps, SinceSeconds, TailLines})`.
- **All containers / multi-pod**: buka satu stream per pod/container dengan goroutine,gabungkan ke satu channel, urutkan berdasarkan timestamp, dan beri tag `pod` + `container` di setiap baris (sesuai kolom di mockup).
- Deteksi level log (INFO/WARN/ERROR) dari JSON field `level` atau regex fallback.
- Pause, filter level, dan filter teks dilakukan di client. Interval auto-refresh = interval flush buffer ke browser (1s/2s/5s), sementara stream dari K8s tetap follow.
- Backpressure: buffer per koneksi dibatasi. Jika client lambat, baris dibuang dan dihitung sebagai `dropped`. Batasi jumlah stream aktif per user.
 
### 7.5 Jenkins (Multibranch Pipeline)
Struktur: satu Multibranch project per service → job per branch/PR/tag.
 
| Fungsi | Endpoint Jenkins |
|---|---|
| List service & branch | `GET /api/json?tree=jobs[name,url,_class,jobs[name,url,color,lastBuild[number,result,timestamp,duration,building]]]` |
| Detail branch | `GET /job/{svc}/job/{branch}/api/json` |
| Stage view | `GET /job/{svc}/job/{branch}/{n}/wfapi/describe` (plugin Pipeline Stage View) |
| Console realtime | `GET /job/{svc}/job/{branch}/{n}/logText/progressiveText?start={offset}` (header `X-Text-Size`, `X-More-Data`) |
| Trigger build | `POST /job/{svc}/job/{branch}/buildWithParameters` → baca header `Location` (queue item) → poll `/queue/item/{id}/api/json` sampai dapat nomor build |
| Abort | `POST /job/{svc}/job/{branch}/{n}/stop` |
| Scan repository | `POST /job/{svc}/build` (branch indexing) |
 
Catatan implementasi:
- Nama branch dengan `/` di-encode dua kali di URL: `release/2.8` → `release%252F2.8`.
- Bedakan tab Branches / Pull requests / Tags dari `_class` dan pola nama (`PR-*`), atau dari kategori `branch-api`.
- Cache list job di Redis (TTL 10–15 detik) agar Jenkins tidak dibanjiri request dari banyak user.
- Mapping service ↔ deployment lewat annotation di Deployment:
  ```yaml
  metadata:
    annotations:
      devconsole/jenkins-job: "payment-gateway"
  ```
  Tombol "Deploy via Jenkins" di Topology memakai mapping ini.
- Identitas pemicu: Jenkins akan melihat user service account. Kirim parameter tambahan `TRIGGERED_BY=<username>` dan catat di audit log platform.
- Approval production (IT Head) tetap di Jenkins (`input` step). Platform cukup menampilkan status "Waiting for approval".
 
#### Credential Jenkins
- Gunakan **user service account** di Jenkins (mis. `svc-devconsole`) dengan **API token**, **bukan password**. API token bisa dicabut tanpa mengganti password, tidak memerlukan crumb CSRF, dan bisa dibatasi aksesnya via Role-based Authorization Strategy (folder/project tertentu, permission Read + Build + Cancel).
- **Bootstrap (MVP, satu Jenkins):** `JENKINS_URL`, `JENKINS_USER`, `JENKINS_API_TOKEN` dari Kubernetes Secret, di-mount sebagai **file** (`/etc/devconsole/jenkins/token`). Env var tetap bisa dipakai, tapi file lebih aman karena env var gampang bocor lewat `kubectl describe`, crash dump, atau child process.
- **Tahap berikutnya:** credential Jenkins dikelola admin lewat UI (Admin → Integrations), disimpan **terenkripsi** di DB seperti kubeconfig. Mendukung multi Jenkins dan rotasi token tanpa redeploy.
 
### 7.6 Rollout (panel di halaman Jenkins)
Panel Rollout membaca status langsung dari Kubernetes, bukan dari Jenkins, jadi tetap jalan walaupun Jenkinsfile hanya berisi `helm upgrade --install`.
 
- **Sumber data** (informer Deployment & ReplicaSet): ReplicaSet lama vs baru (`pod-template-hash`, image), `status.updatedReplicas`, `availableReplicas`, `observedGeneration`, dan condition `Progressing` (`ProgressDeadlineExceeded` = macet). Logika sama dengan `kubectl rollout status`.
- **Korelasi build → rollout**:
  1. Annotation `devconsole/build` di metadata Deployment (paling akurat, lihat Jenkinsfile di bawah).
  2. Fallback: perubahan ReplicaSet pada Deployment yang ter-mapping (`devconsole/jenkins-job`) selama build berjalan, dicocokkan dengan tag image = parameter `IMAGE_TAG`.
- **State panel**: *Rolling out* (progres per pod), *Completed*, *Stuck* (merah, tampilkan alasan pod: ImagePullBackOff / CrashLoopBackOff / readiness gagal), dan *No rollout* (build tidak memicu perubahan Deployment).
- Panel tetap menampilkan kondisi sebenarnya walaupun build Jenkins sudah hijau. Ini penting karena `helm upgrade` tanpa `--wait` akan sukses begitu manifest ter-apply.
 
**Perubahan Jenkinsfile yang disarankan** (saat ini hanya `helm upgrade --install`):
 
```groovy
stage('Helm upgrade') {
  steps {
    sh """
      helm upgrade --install ${SVC} ./charts/${SVC} -n ${NS} \\
        --set image.tag=${IMAGE_TAG} \\
        --set-string deploymentAnnotations.devconsole/build=${env.JOB_NAME}#${env.BUILD_NUMBER} \\
        --wait --atomic --timeout 5m
    """
  }
}
```
 
- `--wait`: Jenkins menunggu sampai pod baru Ready, jadi status build = status rollout sebenarnya.
- `--atomic`: kalau rollout gagal atau timeout, Helm otomatis rollback ke revisi sebelumnya dan build ditandai FAILED.
- `--timeout`: sesuaikan dengan waktu start aplikasi (lebih besar dari `progressDeadlineSeconds` jika diubah).
- Annotation ditaruh di **metadata Deployment**, bukan di pod template. Kalau di pod template, setiap build akan memaksa restart pod walaupun image tidak berubah.
 
Tambahan di template chart (`templates/deployment.yaml`):
 
```yaml
metadata:
  name: {{ include "app.fullname" . }}
  annotations:
    {{- with .Values.deploymentAnnotations }}
    {{- toYaml . | nindent 4 }}
    {{- end }}
```
 
---
 
## 8. Data Model (PostgreSQL)
 
```
users                (id, email, name, password_hash, role, is_active, created_at)
user_mfa             (user_id, totp_secret_enc, enabled_at, last_used_step)
user_backup_codes    (id, user_id, code_hash, used_at)
user_sessions        (id, user_id, token_hash, mfa_passed, ip, user_agent, expires_at)
trusted_devices      (id, user_id, token_hash, label, expires_at, revoked_at)
groups               (id, name)
group_members        (group_id, user_id)
 
clusters             (id, name, environment, api_server, ca_fingerprint,
                      credential_enc, key_version, status, last_checked_at, created_by)
cluster_bindings     (id, cluster_id, subject_type[user|group], subject_id,
                      namespaces text[], permissions text[])
 
integrations         (id, type[jenkins], name, base_url, username,
                      token_enc, key_version)
service_mappings     (cluster_id, namespace, deployment, jenkins_job)
 
exec_sessions        (id, user_id, cluster_id, namespace, pod, container,
                      started_at, ended_at, recording_uri, recording_dek_enc)
audit_logs           (id, ts, actor_id, action, target, cluster_id, namespace,
                      result, ip, metadata jsonb, prev_hash, hash)
encryption_keys      (version, created_at, retired_at)   # metadata versi KEK, bukan isi key
```
 
---
 
## 9. API (ringkas)
 
```
POST   /api/auth/login
POST   /api/auth/mfa/verify
POST   /api/auth/mfa/backup
POST   /api/auth/logout
GET    /api/me
 
GET    /api/clusters                                   # hanya yang di-assign
GET    /api/clusters/{id}/namespaces
GET    /api/clusters/{id}/namespaces/{ns}/topology
WS     /api/clusters/{id}/namespaces/{ns}/topology/watch
GET    /api/clusters/{id}/namespaces/{ns}/pods
POST   /api/clusters/{id}/namespaces/{ns}/deployments/{name}/restart
POST   /api/clusters/{id}/namespaces/{ns}/deployments/{name}/scale
WS     /api/clusters/{id}/namespaces/{ns}/pods/{pod}/exec
WS     /api/clusters/{id}/namespaces/{ns}/logs        # ?pods=...&container=...&previous=...
 
GET    /api/jenkins/services
GET    /api/jenkins/services/{svc}/jobs                # branches, PR, tags
GET    /api/jenkins/services/{svc}/jobs/{job}/builds/{n}/stages
WS     /api/jenkins/services/{svc}/jobs/{job}/builds/{n}/console
POST   /api/jenkins/services/{svc}/jobs/{job}/build
POST   /api/jenkins/services/{svc}/jobs/{job}/builds/{n}/abort
POST   /api/jenkins/services/{svc}/scan
 
# Admin
CRUD   /api/admin/users, /api/admin/groups
CRUD   /api/admin/clusters          (+ POST /{id}/test, POST /{id}/rotate)
CRUD   /api/admin/clusters/{id}/bindings
CRUD   /api/admin/integrations
GET    /api/admin/audit-logs
GET    /api/admin/exec-sessions/{id}/recording
```
 
---
 
## 10. Deployment di Kubernetes
 
- **Namespace**: `devconsole-system`.
- **Deployment** `devconsole-api`: 2 replica, `PodDisruptionBudget` minAvailable 1, resource request/limit, readiness & liveness probe (`/healthz`, `/readyz`).
- **securityContext**: `runAsNonRoot`, `readOnlyRootFilesystem`, drop all capabilities, `seccompProfile: RuntimeDefault`.
- **Secrets** (di-mount sebagai file):
  - `devconsole-db` (DSN PostgreSQL)
  - `devconsole-kek` (KEK enkripsi, versioned)
  - `devconsole-jenkins` (bootstrap token)
  - `devconsole-session` (signing key cookie)
- **Ingress**: Traefik IngressRoute dengan TLS, middleware rate limit, IP allowlist (kantor/VPN/ZTNA). WebSocket didukung Traefik tanpa konfigurasi tambahan. Set timeout idle yang cukup panjang untuk exec dan logs.
- **NetworkPolicy**: egress hanya ke API server cluster terdaftar, Jenkins, PostgreSQL, Redis, dan OSS.
- **Jenkins di VM terpisah (di luar cluster)**:
  - Egress ke Jenkins lewat `ipBlock` (IP VM Jenkins/32, port 443) di NetworkPolicy, plus rule firewall (FortiGate/security group) dari node cluster ke VM Jenkins.
  - Jenkins diakses via **HTTPS** (reverse proxy Nginx di depan Jenkins). Jika memakai CA internal, mount CA bundle ke pod dan set di HTTP client Go; jangan pakai `InsecureSkipVerify`.
  - Platform hanya **memanggil** Jenkins (polling + progressive console). Jenkins tidak perlu akses balik ke platform; webhook dari Jenkins opsional.
- **Multi-replica**: koneksi WebSocket hidup di satu pod (tidak perlu sticky session). Session disimpan di DB/Redis. Event topology di-fanout lewat Redis pub/sub.
- **Database**: PostgreSQL managed (RDS) dengan TLS dan backup harian.
- **Helm chart** sendiri. Pipeline-nya Jenkins Multibranch untuk repo devconsole: test → build image → push ACR → helm upgrade.
 
---
 
## 11. Observability & Audit
 
- Metrics Prometheus: jumlah sesi exec aktif, stream logs aktif, latency per endpoint, error ke K8s/Jenkins, login gagal.
- Dashboard Grafana + alert (login gagal beruntun, banyak exec ke production, cluster unreachable).
- Log aplikasi JSON (`slog`) dikirim ke ELK; audit log juga di-forward ke Wazuh untuk korelasi keamanan.
- Retensi audit log & rekaman exec mengikuti kebijakan internal/regulasi (mis. minimal 1 tahun; dikonfirmasi dengan tim compliance).
 
---
 
## 12. Struktur Repository
 
```
devconsole/
├── cmd/devconsole/main.go
├── internal/
│   ├── auth/          # login, session, TOTP, backup codes, middleware
│   ├── rbac/          # cluster bindings, permission check
│   ├── crypto/        # envelope encryption, KeyProvider (file), rotation
│   ├── cluster/       # registry, rest.Config cache, impersonation, informers
│   ├── topology/      # graph builder, watch events
│   ├── pods/          # list, restart, scale
│   ├── exec/          # websocket ↔ remotecommand, recorder
│   ├── logs/          # multi-stream merge, level parser
│   ├── jenkins/       # API client, multibranch, progressive console
│   ├── audit/         # hash-chained audit log
│   ├── store/         # sqlc queries, migrations
│   └── httpapi/       # router, handlers, ws
├── web/               # Next.js (static export → embed)
├── deploy/helm/devconsole/
├── migrations/
└── Jenkinsfile
```
 
---
 
## 13. Milestone
 
| Fase | Isi | Estimasi |
|---|---|---|
| 0. Fondasi | Repo, CI, skeleton Go + Next.js, migrasi DB, modul crypto (envelope + test), Helm chart dasar, manifest `devconsole-rbac.yaml` | 1–2 minggu |
| 1. Auth & Admin | Login, TOTP 2FA, backup codes, trusted device, CRUD user/group, CRUD cluster + kubeconfig terenkripsi, cluster bindings, audit log | 2–3 minggu |
| 2. Workloads | Cluster manager + impersonation, Topology (informer + graph + realtime), Pods list, restart/scale | 2–3 minggu |
| 3. Exec & Logs | Terminal WebSocket + recording, live logs multi container/pod, previous instance, filter | 2–3 minggu |
| 4. Jenkins | Multibranch list, stage view, console progrssive, trigger with parameters, abort, scan, mapping ke deployment | 2 minggu |
| 5. Hardening | Pentest internal, NetworkPolicy, rate limit, load test stream logs/exec, dokumentasi SOP & audit | 1–2 minggu |
| 6. Lanjutan | WebAuthn, approval exec production, notifikasi | menyusul |
 
---
 
## 14. Risiko & Pertanyaan Terbuka
 
- **KEK**: diputuskan memakai K8s Secret (file) + secrets encryption di K3s, karena belum ada KMS. Risiko utama: kehilangan KEK, jadi backup offline wajib sebelum go-live.
- **Onboarding cluster** di MVP masih manual (apply `devconsole-rbac.yaml` + RoleBinding per namespace). Bootstrap wizard menyusul.
- **Exec ke production**: apakah boleh langsung, atau wajib approval/JIT? Mempengaruhi desain fase 3.
- **Metrics-server** harus terpasang di semua cluster untuk kolom CPU/Memory.
- **Plugin Jenkins** yang wajib: Pipeline Stage View (untuk `wfapi`), Role-based Authorization Strategy (membatasi token `svc-devconsole`).
- **Retensi** rekaman exec dan audit log perlu dikonfirmasi dengan compliance.
- **Kubeconfig dengan exec plugin** (mis. dari managed K8s yang memakai CLI auth) ditolak di MVP. Untuk cluster seperti itu, gunakan ServiceAccount token.
 
