#!/usr/bin/env bash
# One-shot install / upgrade of Dev Console on THIS VM (k3s).
#   ./deploy/vm-local/install.sh            build binary + image, install/upgrade
#   SKIP_BUILD=1 ./deploy/vm-local/install.sh
set -euo pipefail
NS=devconsole-system
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
cd "$ROOT"

kubectl get ns "$NS" >/dev/null 2>&1 || kubectl create ns "$NS"
kubectl apply -f deploy/vm-local/registry.yaml >/dev/null
kubectl -n "$NS" rollout status deploy/registry --timeout=120s >/dev/null

# --- secrets that must survive reinstalls (created once) ---
if ! kubectl -n "$NS" get secret devconsole-kek >/dev/null 2>&1; then
  GOTOOLCHAIN=local go run ./cmd/devconsole gen-kek v1 > /tmp/devconsole-kek.$$.json
  kubectl -n "$NS" create secret generic devconsole-kek --from-file=keys.json=/tmp/devconsole-kek.$$.json
  kubectl -n "$NS" annotate secret devconsole-kek devconsole/backup="REQUIRED: store offline"
  shred -u /tmp/devconsole-kek.$$.json 2>/dev/null || rm -f /tmp/devconsole-kek.$$.json
  echo ">>> KEK created. BACK IT UP NOW (password manager / vault):"
  echo "    kubectl -n $NS get secret devconsole-kek -o jsonpath='{.data.keys\\.json}' | base64 -d"
fi
if ! kubectl -n "$NS" get secret devconsole-session >/dev/null 2>&1; then
  kubectl -n "$NS" create secret generic devconsole-session --from-literal=key="$(head -c 48 /dev/urandom | base64 -w0)"
fi
# wildcard certificate *.goylearncloud.xyz (same one Traefik already serves)
if ! kubectl -n "$NS" get secret console-tls >/dev/null 2>&1; then
  kubectl -n lms get secret lms-tls -o json \
    | python3 -c 'import json,sys; s=json.load(sys.stdin); print(json.dumps({"apiVersion":"v1","kind":"Secret","type":s["type"],"metadata":{"name":"console-tls","namespace":"'"$NS"'"},"data":s["data"]}))' \
    | kubectl apply -f - >/dev/null
fi

# --- build ---
if [ -z "${SKIP_BUILD:-}" ]; then
  make build
  TAG=$(date +%Y%m%d%H%M%S) ./deploy/vm-local/build-image.sh
fi
TAG=$(cat bin/.last-tag)

helm upgrade --install devconsole deploy/helm/devconsole -n "$NS" \
  -f deploy/vm-local/values.yaml --set image.tag="$TAG" --wait --timeout 10m
kubectl -n "$NS" rollout status deploy/devconsole-api --timeout=300s

# --- register this cluster in the platform (first install only) ---
if ! kubectl -n "$NS" exec deploy/devconsole-api -- /devconsole list-clusters 2>/dev/null | grep -q '^local '; then
  CA=$(kubectl -n "$NS" get secret devconsole-token -o jsonpath='{.data.ca\.crt}' | base64 -d)
  TOKEN=$(kubectl -n "$NS" get secret devconsole-token -o jsonpath='{.data.token}' | base64 -d)
  python3 -c 'import json,sys; print(json.dumps({"ca":sys.argv[1],"token":sys.argv[2]}))' "$CA" "$TOKEN" \
    | kubectl -n "$NS" exec -i deploy/devconsole-api -- /devconsole register-cluster local https://kubernetes.default.svc sandbox || true
fi
echo
echo "Dev Console: https://console.goylearncloud.xyz"
echo "Create the first admin (password read from stdin):"
echo "  read -rs PW; echo \"\$PW\" | kubectl -n $NS exec -i deploy/devconsole-api -- /devconsole create-admin you@example.com 'Your Name'"
