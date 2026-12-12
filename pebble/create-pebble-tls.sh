#!/bin/sh
set -eu
umask 077

dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)/.tls
mkdir -p "$dir/server" "$dir/trust"
if [ -e "$dir/server/pebble.pem" ] || [ -e "$dir/server/pebble.key" ] || [ -e "$dir/trust/transport-ca.pem" ]; then
  printf '%s\n' 'Pebble transport TLS files already exist under pebble/.tls' >&2
  exit 1
fi

tmp=$(mktemp -d "$dir/pebble-tls.XXXXXX")
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes   -subj '/CN=Go CDN Pebble Transport Test CA' -days 7 -sha256   -addext 'basicConstraints=critical,CA:TRUE,pathlen:0'   -addext 'keyUsage=critical,keyCertSign,cRLSign'   -keyout "$tmp/ca.key" -out "$tmp/ca.pem"
openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes   -subj '/CN=pebble' -keyout "$tmp/pebble.key" -out "$tmp/pebble.csr"
printf '%s\n' 'basicConstraints=critical,CA:FALSE' 'keyUsage=critical,digitalSignature'   'extendedKeyUsage=serverAuth' 'subjectAltName=DNS:pebble' > "$tmp/pebble.ext"
openssl x509 -req -in "$tmp/pebble.csr" -CA "$tmp/ca.pem" -CAkey "$tmp/ca.key"   -days 7 -sha256 -extfile "$tmp/pebble.ext" -out "$tmp/pebble.pem"

mv "$tmp/pebble.key" "$dir/server/pebble.key"
mv "$tmp/pebble.pem" "$dir/server/pebble.pem"
mv "$tmp/ca.pem" "$dir/trust/transport-ca.pem"
