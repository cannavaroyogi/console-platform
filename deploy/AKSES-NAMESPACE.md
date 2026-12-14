# Memberi akses namespace di Dev Console

Panduan untuk membuka namespace Kubernetes ke user Dev Console, memberi akses
di web, memeriksa hasilnya, dan mencabutnya lagi.

## 1. Konsep: dua lapis izin

Semua aksi user ke Kubernetes dikirim atas nama user itu (impersonation):

- user `devconsole:<email>`, contoh `devconsole:goy@learncloud.xyz`
- grup `devconsole:developers`

Sebuah aksi hanya berhasil kalau **dua lapis** sama-sama mengizinkan:

| Lapis | Diatur di | Menentukan |
|---|---|---|
| 1. Web | Administration → Clusters & access → Access | user/grup mana boleh ke cluster dan namespace mana, dengan izin apa |
| 2. Kubernetes | RoleBinding `devconsole-developers` di namespace | apakah Kubernetes menerima request atas nama `devconsole:developers` di namespace itu |

Akses di web saja tidak cukup. Tanpa RoleBinding, Kubernetes menolak dengan error seperti ini:

```
Kubernetes RBAC denied: deployments.apps "werewolf3d" is forbidden:
User "devconsole:goy@learncloud.xyz" cannot get resource "deployments" in API group "apps" in the namespace "werewolf3d"
```

### Apa yang tetap tampil tanpa RoleBinding

Beberapa halaman dibaca oleh ServiceAccount platform (ClusterRole
`devconsole-reader`), bukan atas nama user. Halaman ini tetap memerlukan
akses web (lapis 1).

| Fitur | Tanpa RoleBinding |
|---|---|
| Graph topology dan update live-nya | tetap tampil |
| Daftar pods (status, CPU/memori) | tetap tampil |
| Status rollout | tetap tampil |
| Describe, YAML, events | **ditolak** |
| Logs | **ditolak** |
| Exec | **ditolak** |
| Restart, scale | **ditolak** |

## 2. Objek RBAC: dibuat sekali per cluster

Objek di bawah dibuat sekali untuk seluruh cluster. Tidak perlu dibuat lagi per namespace.

| Objek | Fungsi |
|---|---|
| ClusterRole `devconsole-reader` + ClusterRoleBinding | ServiceAccount platform bisa membaca resource untuk graph dan informer |
| ClusterRole `devconsole-impersonator` + ClusterRoleBinding | ServiceAccount platform boleh bertindak atas nama `devconsole:<email>` |
| ClusterRole `devconsole-developer` | daftar izin user: baca resource, logs, exec, restart, scale. **Tanpa akses ke Secret.** |

Cara membuatnya tergantung di mana platform berjalan:

- **Cluster tempat platform berjalan (VM ini):** sudah dibuat otomatis oleh Helm
  (`bootstrapLocalCluster.enabled: true` di `deploy/vm-local/values.yaml`).
- **Cluster lain yang mau dikelola:** jalankan sekali di cluster itu:
  ```bash
  kubectl apply -f deploy/cluster-bootstrap/devconsole-rbac.yaml
  deploy/cluster-bootstrap/register-info.sh   # API server, CA, token untuk form "Add cluster"
  ```
  Lalu daftarkan di Administration → Clusters & access → Add cluster → ServiceAccount token.

Cek di cluster:

```bash
kubectl get clusterrole,clusterrolebinding | grep devconsole
```

Per namespace, yang perlu dibuat hanya **RoleBinding** (lihat bagian 3 dan 4).

## 3. Membuka satu namespace

Pilih **salah satu** cara. Jangan dicampur untuk namespace yang sama: kalau
RoleBinding sudah dibuat manual, Helm gagal karena objeknya bukan milik Helm.
Kalau mau pindah dari cara A ke cara B, hapus dulu RoleBinding manualnya.

### Cara A: kubectl (manual, langsung berlaku)

Ganti `werewolf3d` dengan namespace yang mau dibuka:

```bash
kubectl apply -f - <<'EOF'
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: devconsole-developers
  namespace: werewolf3d
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: devconsole-developer
subjects:
  - kind: Group
    name: "devconsole:developers"
    apiGroup: rbac.authorization.k8s.io
EOF
```

Atau satu baris:

```bash
kubectl create rolebinding devconsole-developers -n werewolf3d \
  --clusterrole=devconsole-developer --group='devconsole:developers'
```

Template yang sama ada di `deploy/cluster-bootstrap/namespace-rolebinding.example.yaml`.
Platform tidak perlu di-restart.

### Cara B: Helm (tercatat di konfigurasi, hanya untuk cluster tempat platform berjalan)

1. Edit `deploy/vm-local/values.yaml`:
   ```yaml
   bootstrapLocalCluster:
     enabled: true
     developerNamespaces: [topology-demo, werewolf3d]
   ```
2. Terapkan:
   ```bash
   ./deploy/vm-local/install.sh
   ```

## 4. Membuka semua namespace

### Disarankan: RoleBinding di semua namespace kecuali namespace sistem

```bash
EXCLUDE='^(kube-system|kube-public|kube-node-lease|devconsole-system)$'
for ns in $(kubectl get ns -o jsonpath='{.items[*].metadata.name}'); do
  [[ $ns =~ $EXCLUDE ]] && continue
  kubectl create rolebinding devconsole-developers -n "$ns" \
    --clusterrole=devconsole-developer --group='devconsole:developers' \
    --dry-run=client -o yaml | kubectl apply -f -
done
```

- Aman dijalankan berulang.
- `devconsole-system` dikecualikan supaya user tidak bisa exec ke pod platform,
  yang memegang KEK dan password DB.
- Namespace yang dibuat nanti **belum ikut**: jalankan ulang script ini, atau
  buka namespace baru itu dengan cara A.

### Tidak disarankan: ClusterRoleBinding

```bash
kubectl create clusterrolebinding devconsole-developers-all \
  --clusterrole=devconsole-developer --group='devconsole:developers'
```

Satu objek ini berlaku untuk semua namespace, termasuk yang dibuat nanti.
Tapi `kube-system` dan `devconsole-system` ikut terbuka, sehingga user bisa
exec, restart atau scale Traefik, CoreDNS, metrics-server, bahkan pod platform
sendiri. Pembatas tinggal lapis web saja.

## 5. Memberi akses user di web (lapis 1)

1. Login sebagai admin, lalu buka **Administration → Clusters & access**.
2. Pada cluster yang dimaksud, klik **Access**, lalu **Grant access**.
3. Isi:
   - **Subject type / Subject:** satu user, atau grup (lebih rapi untuk tim;
     buat grup di tab Groups).
   - **Namespaces:** namespace yang diizinkan. `*` berarti semua namespace yang sudah dibuka di Kubernetes.
   - **Permissions:**

     | Izin | Untuk |
     |---|---|
     | `view` | topology, pods, describe/YAML/events. Izin lain otomatis termasuk view. |
     | `logs` | live logs |
     | `exec` | terminal ke container (direkam) |
     | `restart` | restart rollout deployment |
     | `scale` | ubah jumlah replica |
     | `deploy` | build/deploy dari halaman Jenkins |

Admin platform otomatis punya akses web ke semua cluster dan namespace, tapi
tetap butuh RoleBinding di Kubernetes (lapis 2).

## 6. Memeriksa hasilnya

Ganti email dan namespace sesuai kebutuhan:

```bash
U=devconsole:goy@learncloud.xyz; G=devconsole:developers; NS=werewolf3d
kubectl auth can-i get deployments.apps -n $NS --as $U --as-group $G   # yes
kubectl auth can-i create pods --subresource=exec -n $NS --as $U --as-group $G   # yes
kubectl auth can-i get secrets          -n $NS --as $U --as-group $G   # no
kubectl auth can-i delete deployments.apps -n $NS --as $U --as-group $G # no

# namespace mana saja yang sudah dibuka
kubectl get rolebinding -A --field-selector metadata.name=devconsole-developers
kubectl get clusterrolebinding devconsole-developers-all 2>/dev/null
```

Setelah itu refresh halaman di Dev Console. Klik salah satu Deployment di
Topology; panel Describe harus terbuka tanpa error RBAC.

## 7. Mencabut akses

| Yang dicabut | Perintah / langkah |
|---|---|
| Satu namespace (cara A) | `kubectl -n werewolf3d delete rolebinding devconsole-developers` |
| Satu namespace (cara B) | hapus dari `developerNamespaces`, lalu `./deploy/vm-local/install.sh` |
| Semua RoleBinding hasil script | `for ns in $(kubectl get rolebinding -A --field-selector metadata.name=devconsole-developers -o jsonpath='{.items[*].metadata.namespace}'); do kubectl -n $ns delete rolebinding devconsole-developers; done` |
| ClusterRoleBinding | `kubectl delete clusterrolebinding devconsole-developers-all` |
| Akses satu user di web | Administration → Clusters & access → Access → **Remove** pada binding-nya, atau nonaktifkan user di tab Users |

Pencabutan di Kubernetes langsung berlaku untuk request berikutnya. Sesi
exec/logs yang sedang berjalan baru berhenti ketika ditutup.

## 8. Ringkasan cepat

| Situasi | Yang dilakukan |
|---|---|
| Error `Kubernetes RBAC denied ... in the namespace X` | buat RoleBinding di namespace X (bagian 3) |
| Namespace tidak muncul di dropdown | user belum diberi akses web untuk namespace itu (bagian 5) |
| Cluster baru | `devconsole-rbac.yaml` sekali, daftarkan cluster, lalu RoleBinding per namespace |
| Namespace baru dibuat | buat RoleBinding untuk namespace itu, atau jalankan ulang script di bagian 4 |
