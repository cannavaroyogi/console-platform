#!/usr/bin/env bash
# Prints the values to paste in Admin → Clusters → Add cluster (ServiceAccount token).
set -euo pipefail
NS=${NS:-devconsole-system}
echo "API server: $(kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}')"
echo "--- CA certificate ---"
kubectl -n "$NS" get secret devconsole-token -o jsonpath='{.data.ca\.crt}' | base64 -d
echo "--- Token ---"
kubectl -n "$NS" get secret devconsole-token -o jsonpath='{.data.token}' | base64 -d; echo
