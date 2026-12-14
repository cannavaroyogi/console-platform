#!/usr/bin/env bash
# init.sh <hostname-or-ip of this DB VM>
set -euo pipefail
cd "$(dirname "$0")"
HOST=${1:?usage: init.sh <db-vm hostname or IP>}
umask 077; mkdir -p secrets
[ -f secrets/db_password ] || head -c 48 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 32 > secrets/db_password
if [[ $HOST =~ ^[0-9.]+$ ]]; then ./gen-certs.sh certs "$HOST" "IP:$HOST"; else ./gen-certs.sh certs "$HOST"; fi
chmod 644 secrets/db_password certs/ca.crt certs/server.crt certs/server.key
echo "DB password: secrets/db_password · CA for clients: certs/ca.crt"
