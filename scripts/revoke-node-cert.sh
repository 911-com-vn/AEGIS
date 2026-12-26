#!/usr/bin/env bash
# Adds a node certificate to the revocation list the gateway reads from
# AEGIS_TLS_CLIENT_CRL_FILE. Without a node certificate it only writes the list,
# which is how to start with an empty one.
#
#   scripts/revoke-node-cert.sh ca.pem ca-key.pem <state-dir> [node.pem]
#
# <state-dir> remembers every revoked certificate: keep it, or the next list
# forgets them. Copy <state-dir>/crl.pem to the gateway; it is read within 30s.
set -euo pipefail
[ $# -ge 3 ] || { sed -n '2,10p' "$0"; exit 1; }
ca=$1 key=$2 dir=$3 node=${4:-}
mkdir -p "$dir"
touch "$dir/index.txt" "$dir/index.txt.attr"
[ -s "$dir/crlnumber" ] || echo 01 >"$dir/crlnumber"
cat >"$dir/openssl.cnf" <<CNF
[ca]
default_ca = node_ca
[node_ca]
database = $dir/index.txt
crlnumber = $dir/crlnumber
default_md = sha256
default_crl_days = 3650
CNF
args=(-config "$dir/openssl.cnf" -cert "$ca" -keyfile "$key")
if [ -n "$node" ]; then
  openssl verify -CAfile "$ca" "$node" >/dev/null || { echo "$node is not signed by $ca" >&2; exit 1; }
  openssl ca "${args[@]}" -revoke "$node"
fi
openssl ca "${args[@]}" -gencrl -out "$dir/crl.pem.tmp"
mv "$dir/crl.pem.tmp" "$dir/crl.pem"
echo "wrote $dir/crl.pem"
