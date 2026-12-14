#!/usr/bin/env bash
# Creates the KEK (envelope encryption) and the session key in a namespace.
# Requires the devconsole binary (make build) or Go to generate the KEK.
set -euo pipefail
NS=${1:-devconsole-system}
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
GEN="$ROOT/bin/devconsole"
[ -x "$GEN" ] || GEN="go run $ROOT/cmd/devconsole"
if ! kubectl -n "$NS" get secret devconsole-kek >/dev/null 2>&1; then
  tmp=$(mktemp); $GEN gen-kek v1 > "$tmp"
  kubectl -n "$NS" create secret generic devconsole-kek --from-file=keys.json="$tmp"
  rm -f "$tmp"
  echo ">>> KEK created — back it up offline NOW:"
  echo "    kubectl -n $NS get secret devconsole-kek -o jsonpath='{.data.keys\\.json}' | base64 -d"
fi
kubectl -n "$NS" get secret devconsole-session >/dev/null 2>&1 || \
  kubectl -n "$NS" create secret generic devconsole-session --from-literal=key="$(head -c 48 /dev/urandom | base64 | tr -d '\n')"
echo "secrets ready in $NS"
