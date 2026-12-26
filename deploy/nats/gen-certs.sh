#!/usr/bin/env bash
# Private CA and server certificate for NATS.
#   gen-certs.sh <out-dir> [extra-hostname...]
set -euo pipefail
out=${1:?usage: gen-certs.sh <out-dir> [extra-hostname...]}
shift
san="DNS:localhost,IP:127.0.0.1"
for h in "$@"; do san="$san,DNS:$h"; done
mkdir -p "$out"
umask 077
openssl req -x509 -newkey rsa:2048 -nodes -days 825 -subj "/CN=aegis-nats-ca" \
  -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign,cRLSign" \
  -keyout "$out/ca-key.pem" -out "$out/ca.pem" 2>/dev/null
openssl req -newkey rsa:2048 -nodes -subj "/CN=nats" \
  -keyout "$out/server-key.pem" -out "$out/server.csr" 2>/dev/null
openssl x509 -req -in "$out/server.csr" -CA "$out/ca.pem" -CAkey "$out/ca-key.pem" -CAcreateserial \
  -days 825 -out "$out/server.pem" \
  -extfile <(printf 'subjectAltName=%s\nextendedKeyUsage=serverAuth\n' "$san") 2>/dev/null
rm -f "$out/server.csr" "$out/ca.srl"
chmod 644 "$out/ca.pem" "$out/server.pem"
echo "wrote $out/{ca.pem,server.pem,server-key.pem} for $san"
