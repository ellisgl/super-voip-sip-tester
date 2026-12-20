# svst lab. Run from the repo root as: make -C lab <target>
SHELL := /bin/bash
.SHELLFLAGS := -o pipefail -c
COMPOSE := docker compose
FORCE ?=
UP_BUILD ?= --build   # CI builds the images first (with a cache) and passes UP_BUILD=

.PHONY: help up down restart build logs ps certs reset status smoke calltest webrtctest probe dhcptest test ast-cli fs-cli provd-golden provd-log

help:
	@echo "Targets: up down restart build logs ps status smoke calltest webrtctest probe dhcptest test certs reset ast-cli fs-cli provd-golden provd-log"
	@echo "  make calltest ARGS='--only asterisk -v'   pass options to a test client"
	@echo "  make certs FORCE=1   regenerate certificates (e.g. after changing LAB_BIND_IP)"

certs:
	@./scripts/gen-certs.sh $(if $(FORCE),--force,)

build:
	$(COMPOSE) --profile clients build

up: certs
	$(COMPOSE) up -d $(UP_BUILD) --wait
	@$(MAKE) --no-print-directory status

down:
	$(COMPOSE) --profile dhcp down

restart: down up

logs:
	$(COMPOSE) logs -f --tail=200

ps:
	$(COMPOSE) ps

status:
	@echo "== Asterisk transports"; docker exec svst-asterisk asterisk -rx 'pjsip show transports' | grep -E 'Transport:' || true
	@echo "== Asterisk HTTP (WS/WSS)"; docker exec svst-asterisk asterisk -rx 'http show status' | grep -E 'Enabled|bound' || true
	@echo "== Trunks (FreeSWITCH gateways → Asterisk)"; docker exec svst-freeswitch fs_cli -x 'sofia status' | grep -E 'trunks::' || true
	@echo "== PBX APIs"; H=$${LAB_BIND_IP:-127.0.0.1}; \
	  (printf 'Action: Login\r\nUsername: lab-ro\r\nSecret: lab-ro\r\n\r\nAction: Logoff\r\n\r\n' | timeout 3 nc $$H 5038 | grep -q 'Authentication accepted' && echo "AMI      $$H:5038  ok") || echo "AMI      $$H:5038  FAIL"; \
	  (curl -sf -u lab:lab-ari http://$$H:8088/ari/asterisk/ping >/dev/null && echo "ARI      http://$$H:8088/ari  ok") || echo "ARI      http://$$H:8088/ari  FAIL"; \
	  (printf 'auth ClueCon\n\nexit\n\n' | timeout 3 nc $$H 8021 | grep -q '+OK accepted' && echo "ESL      $$H:8021  ok") || echo "ESL      $$H:8021  FAIL"
	@echo "== provd"; curl -sf http://$${LAB_BIND_IP:-127.0.0.1}:8780/_devices | python3 -c 'import json,sys; print(len(json.load(sys.stdin)), "devices")' || true
	@echo "== FreeSWITCH profile"; docker exec svst-freeswitch fs_cli -x 'sofia status profile internal' | grep -E 'BIND-URL|WS-BIND|TLS-BIND|^State' || true

smoke:
	@./scripts/smoke.py $(ARGS)

# SIP calls with audio checks (baresip): transports, codecs, transcoding, SDES-SRTP, echo
calltest:
	$(COMPOSE) run --rm --build baresip $(ARGS)

# WebRTC calls (headless Chromium + JsSIP): WS/WSS, DTLS-SRTP, ICE, Opus
webrtctest:
	$(COMPOSE) run --rm --build webrtc $(ARGS)

# Our own Go stack (sipgo + diago + our codecs): register + call matrix incl. G.729 and WebRTC
# ARGS e.g. ARGS="-pbx asterisk -filter webrtc -v"
probe:
	cd .. && go run ./cmd/svst-probe register $(ARGS) && go run ./cmd/svst-probe call $(ARGS)

# Emulated phones' DHCP discovery on the isolated lab network (never the host's network)
dhcptest:
	@./scripts/dhcptest.sh

test: smoke calltest webrtctest probe dhcptest

# Emulated phones: render lab/provd's templates for 127.0.0.1 into internal/provision's
# golden files (run after changing templates or devices.yaml, and commit the result).
provd-golden:
	cd provd && go run . render -host 127.0.0.1 -out ../../internal/provision/testdata

# provd's request log (which files the emulated phones asked for)
provd-log:
	@curl -s http://$${LAB_BIND_IP:-127.0.0.1}:8780/_log | python3 -m json.tool

reset:
	$(COMPOSE) --profile clients --profile dhcp down -v
	rm -rf certs

ast-cli:
	docker exec -it svst-asterisk asterisk -rvvv

fs-cli:
	docker exec -it svst-freeswitch fs_cli
