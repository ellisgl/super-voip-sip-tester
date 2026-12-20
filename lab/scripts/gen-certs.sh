#!/usr/bin/env bash
# Generate a lab CA and a server certificate for the svst lab PBXs.
# Output: lab/certs/ (gitignored). Re-run with --force to regenerate.
set -euo pipefail

cd "$(dirname "$0")/.."
OUT=certs
FORCE=${1:-}

# Pick up LAB_BIND_IP / LAB_HOSTNAME from .env if present
if [ -f .env ]; then set -a; . ./.env; set +a; fi
LAB_BIND_IP=${LAB_BIND_IP:-127.0.0.1}
LAB_HOSTNAME=${LAB_HOSTNAME:-pbx.lab.local}

mkdir -p "$OUT/freeswitch"
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT

# Client certificate for the TLS transport that requires one (Asterisk 5063), signed by the lab CA.
make_client_cert() {
  printf 'basicConstraints=CA:FALSE\nkeyUsage=critical,digitalSignature,keyEncipherment\nextendedKeyUsage=clientAuth\n' > "$tmp/client.cnf"
  openssl req -newkey rsa:2048 -nodes -subj "/CN=svst lab client" \
    -keyout "$OUT/client.key" -out "$tmp/client.csr" 2>/dev/null
  openssl x509 -req -in "$tmp/client.csr" -CA "$OUT/ca.crt" -CAkey "$OUT/ca.key" \
    -CAserial "$tmp/ca.srl" -CAcreateserial -days 825 -sha256 -extfile "$tmp/client.cnf" -out "$OUT/client.crt" 2>/dev/null
  chmod 644 "$OUT/client.key" "$OUT/client.crt"
  echo "certs: client certificate in lab/$OUT/client.crt"
}

if [ -f "$OUT/server.crt" ] && [ "$FORCE" != "--force" ]; then
  [ -f "$OUT/client.crt" ] || make_client_cert
  echo "certs: already present in lab/$OUT (use --force to regenerate)"
  exit 0
fi

# --- CA ---
openssl req -x509 -newkey rsa:2048 -nodes -days 3650 \
  -subj "/CN=svst lab CA" \
  -addext "basicConstraints=critical,CA:TRUE" \
  -addext "keyUsage=critical,keyCertSign,cRLSign" \
  -addext "subjectKeyIdentifier=hash" \
  -keyout "$OUT/ca.key" -out "$OUT/ca.crt" 2>/dev/null

# --- Server cert ---
san="DNS:localhost,DNS:${LAB_HOSTNAME},IP:127.0.0.1"
[ "$LAB_BIND_IP" != "127.0.0.1" ] && [ "$LAB_BIND_IP" != "0.0.0.0" ] && san="$san,IP:${LAB_BIND_IP}"

cat > "$tmp/ext.cnf" <<CNF
basicConstraints=CA:FALSE
keyUsage=critical,digitalSignature,keyEncipherment
authorityKeyIdentifier=keyid
extendedKeyUsage=serverAuth,clientAuth
subjectAltName=$san
CNF

openssl req -newkey rsa:2048 -nodes -subj "/CN=${LAB_HOSTNAME}" \
  -keyout "$OUT/server.key" -out "$tmp/server.csr" 2>/dev/null
openssl x509 -req -in "$tmp/server.csr" -CA "$OUT/ca.crt" -CAkey "$OUT/ca.key" \
  -CAcreateserial -days 825 -sha256 -extfile "$tmp/ext.cnf" -out "$OUT/server.crt" 2>/dev/null
rm -f "$OUT/ca.srl"

# --- FreeSWITCH layout (cert + key in one PEM) ---
cat "$OUT/server.crt" "$OUT/server.key" > "$OUT/freeswitch/agent.pem"
cp "$OUT/freeswitch/agent.pem" "$OUT/freeswitch/wss.pem"
# DTLS-SRTP: FreeSWITCH requires a >= 4096-bit key; peers verify by fingerprint, so self-signed is fine
openssl req -x509 -newkey rsa:4096 -nodes -days 825 -subj "/CN=svst lab DTLS" \
  -keyout "$tmp/dtls.key" -out "$tmp/dtls.crt" 2>/dev/null
cat "$tmp/dtls.crt" "$tmp/dtls.key" > "$OUT/freeswitch/dtls-srtp.pem"
cp "$OUT/ca.crt" "$OUT/freeswitch/cafile.pem"

make_client_cert

# Containers run as different users; keys are lab-only, so make them readable.
chmod 644 "$OUT"/*.key "$OUT"/*.crt "$OUT"/freeswitch/*.pem
chmod 600 "$OUT/ca.key"

echo "certs: generated in lab/$OUT (SAN: $san)"
echo "certs: trust lab/$OUT/ca.crt in Super VoIP SIP Tester to test certificate verification"
