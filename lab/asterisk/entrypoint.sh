#!/bin/sh
# Render config templates from /lab/etc into /etc/asterisk, substituting lab variables.
set -eu
: "${LAB_BIND_IP:=127.0.0.1}"
: "${LAB_BIND_IP6:=::1}"
export LAB_BIND_IP LAB_BIND_IP6

if [ ! -f /lab/certs/server.crt ] || [ ! -f /lab/certs/server.key ]; then
  echo "lab: certificates missing in /lab/certs - run 'make -C lab certs' first" >&2
  exit 1
fi

mkdir -p /etc/asterisk
for f in /lab/etc/*.conf; do
  envsubst '${LAB_BIND_IP} ${LAB_BIND_IP6}' < "$f" > "/etc/asterisk/$(basename "$f")"
done

exec "$@"
