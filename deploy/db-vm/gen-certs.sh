#!/usr/bin/env bash
# gen-certs.sh <dir> <hostname> [extra SANs, comma separated: IP:10.0.0.50,DNS:db.internal]
# Creates a private CA and a PostgreSQL server certificate (10 years).
# The platform verifies it with DB_SSLMODE=verify-full + DB_SSLROOTCERT=ca.crt.
set -euo pipefail
DIR=${1:?dir}; HOST=${2:?hostname}; EXTRA=${3:-}
mkdir -p "$DIR"; cd "$DIR"
[ -f server.crt ] && { echo "certs exist in $DIR (delete them to regenerate)"; exit 0; }
SAN="DNS:$HOST,DNS:localhost,IP:127.0.0.1"
[ -n "$EXTRA" ] && SAN="$SAN,$EXTRA"
openssl req -x509 -newkey rsa:3072 -nodes -days 3650 -subj "/CN=devconsole-db-ca" -keyout ca.key -out ca.crt 2>/dev/null
openssl req -newkey rsa:2048 -nodes -subj "/CN=$HOST" -keyout server.key -out server.csr 2>/dev/null
printf 'subjectAltName=%s\nextendedKeyUsage=serverAuth\n' "$SAN" > ext.cnf
openssl x509 -req -in server.csr -CA ca.crt -CAkey ca.key -CAcreateserial -days 3650 -extfile ext.cnf -out server.crt 2>/dev/null
rm -f server.csr ext.cnf ca.srl
echo "certs written to $DIR (SAN: $SAN)"
