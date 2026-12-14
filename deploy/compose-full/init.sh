#!/usr/bin/env bash
# Generates secrets/ (KEK, passwords, session key) and certs/ (CA + PostgreSQL
# server certificate) for docker-compose.yml. Safe to re-run: never overwrites.
set -euo pipefail
cd "$(dirname "$0")"
HOST=${1:-${DEVCONSOLE_HOST:-devconsole.example.com}}
mkdir -p secrets certs
umask 077
rnd() { head -c "$1" /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c "$1"; }
[ -f secrets/db_password ]    || rnd 32 > secrets/db_password
[ -f secrets/redis_password ] || rnd 32 > secrets/redis_password
[ -f secrets/redis_url ]      || printf 'redis://:%s@redis:6379/0' "$(cat secrets/redis_password)" > secrets/redis_url
[ -f secrets/session_key ]    || rnd 48 > secrets/session_key
[ -f secrets/jenkins_token ]  || : > secrets/jenkins_token
if [ ! -f secrets/kek.json ]; then
  printf '{"current":"v1","keys":{"v1":"%s"}}\n' "$(head -c 32 /dev/urandom | base64 | tr -d '\n')" > secrets/kek.json
  echo ">>> secrets/kek.json created — BACK IT UP OFFLINE. Losing it = encrypted data unrecoverable."
fi
../db-vm/gen-certs.sh certs postgres "${DB_EXTRA_SANS:-}"
# Containers run as non-root: secrets must be readable by them.
chmod 644 secrets/* certs/ca.crt certs/server.crt certs/server.key; chmod 600 certs/ca.key
[ -f .env ] || printf 'DEVCONSOLE_HOST=%s\nDB_SSLMODE=verify-full\nJENKINS_URL=\n' "$HOST" > .env
echo "ready: edit .env, then docker compose up -d --build"
