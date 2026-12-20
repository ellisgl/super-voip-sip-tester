#!/usr/bin/env bash
# Lab DHCP test (PLAN.md §6.2): every emulated model finds its provisioning server by DHCP
# on the isolated lab network (svst-labdhcp, internal: true), then fetches and checks its
# files. svst-cli runs in a container on that network only, so no DHCP packet reaches the
# host's network. Checks: lab DISCOVER for every model, one INFORM, no REQUEST sent, and
# that lab DHCP refuses an interface outside the lab network.
set -euo pipefail
cd "$(dirname "$0")/.."
COMPOSE="docker compose"

echo "== static svst-cli for the container"
(cd .. && CGO_ENABLED=0 go build -trimpath -tags "noopus noaudio nolibopusfile" -o bin/svst-cli-lab ./cmd/svst-cli)

$COMPOSE --profile dhcp up -d --wait provd-dhcp
cleanup() { $COMPOSE --profile dhcp rm -sf provd-dhcp >/dev/null 2>&1 || true; }
trap cleanup EXIT
dhcpd() { docker exec svst-provd-dhcp wget -qO- "$@"; }
cli() { $COMPOSE --profile dhcp run --rm -T dhcpclient "$@" </dev/null; }

fail=0
devices=$(dhcpd http://172.31.69.2/_devices | python3 -c '
import json, sys
for d in json.load(sys.stdin):
    if d["pbx"] == "ast":
        print(d["model"], d["mac"])')

echo "== lab DHCP: DISCOVER/OFFER per model, then fetch"
while read -r model mac; do
  if out=$(cli provision -model "$model" -mac "$mac" -discovery lab -interface eth0 2>&1); then
    echo "ok    $model $(grep -m1 '^server:' <<<"$out")"
  else
    echo "FAIL  $model"; sed 's/^/      /' <<<"$out"; fail=1
  fi
done <<<"$devices"

echo "== DHCPINFORM (Grandstream GXP2120)"
if out=$(cli provision -model grandstream-gxp2120 -mac 000b82a00006 -discovery inform -interface eth0 -v 2>&1) \
   && grep -q 'DHCPINFORM option 66' <<<"$out"; then
  echo "ok    $(grep -m1 '^server:' <<<"$out")"
else
  echo "FAIL  inform"; sed 's/^/      /' <<<"$out"; fail=1
fi

echo "== guard: lab DHCP on loopback is refused"
if out=$(cli provision -model yealink-t28p -discovery lab -interface lo 2>&1) || ! grep -q refusing <<<"$out"; then
  echo "FAIL  guard"; sed 's/^/      /' <<<"$out"; fail=1
else
  echo "ok    refused"
fi

echo "== server counts (no REQUEST, DECLINE or RELEASE)"
counts=$(dhcpd http://172.31.69.2/_dhcp | python3 -c 'import json,sys; print(json.dumps(json.load(sys.stdin)["counts"], sort_keys=True))')
echo "      $counts"
if grep -q '"violation"\|REQUEST\|DECLINE\|RELEASE' <<<"$counts"; then echo "FAIL  a lab client sent a lease request"; fail=1; fi

exit $fail
