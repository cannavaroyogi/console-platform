#!/usr/bin/env bash
# Packs bin/devconsole (built on the host by `make build`) into an image with
# kaniko inside k3s and pushes it to the in-cluster registry. No Docker needed.
set -euo pipefail
NS=${NS:-devconsole-system}
TAG=${TAG:-$(date +%Y%m%d%H%M%S)}
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
JOB=devconsole-build-$TAG
[ -x "$ROOT/bin/devconsole" ] || { echo "bin/devconsole missing: run make build" >&2; exit 1; }

kubectl -n "$NS" delete job -l app=devconsole-build --ignore-not-found >/dev/null
cat <<YAML | kubectl apply -f - >/dev/null
apiVersion: batch/v1
kind: Job
metadata:
  name: $JOB
  namespace: $NS
  labels: { app: devconsole-build }
spec:
  backoffLimit: 0
  ttlSecondsAfterFinished: 3600
  template:
    metadata: { labels: { app: devconsole-build } }
    spec:
      restartPolicy: Never
      automountServiceAccountToken: false
      containers:
        - name: kaniko
          image: gcr.io/kaniko-project/executor:v1.23.2
          args:
            - --context=dir:///workspace
            - --dockerfile=/workspace/Dockerfile.prebuilt
            - --destination=registry.$NS.svc.cluster.local:5000/devconsole:$TAG
            - --destination=registry.$NS.svc.cluster.local:5000/devconsole:latest
            - --insecure
            - --skip-tls-verify
            - --cache=false
            - --snapshot-mode=redo
            - --ignore-path=/workspace/web
          volumeMounts: [{ name: src, mountPath: /workspace, readOnly: true }]
          resources:
            requests: { cpu: 200m, memory: 256Mi }
            limits: { memory: 1Gi }
      volumes:
        - name: src
          hostPath: { path: $ROOT, type: Directory }
YAML
echo "building localhost:5001/devconsole:$TAG ..."
for i in $(seq 1 180); do
  s=$(kubectl -n "$NS" get job "$JOB" -o jsonpath='{.status.succeeded}{.status.failed}')
  [ "$s" = "1" ] && break
  if [ -n "$(kubectl -n "$NS" get job "$JOB" -o jsonpath='{.status.failed}')" ]; then
    kubectl -n "$NS" logs "job/$JOB" | tail -30; echo "BUILD FAILED" >&2; exit 1
  fi
  sleep 2
done
kubectl -n "$NS" logs "job/$JOB" | tail -3
echo "$TAG" > "$ROOT/bin/.last-tag"
echo "built localhost:5001/devconsole:$TAG"
