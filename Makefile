# Super VoIP SIP Tester: build the desktop app (Wails v3, Bun frontend).
#   make            frontend + bindings + app (cgo: needs libgtk-4-dev libwebkitgtk-6.0-dev on Linux)
#   make PUREGO=1   no cgo (experimental Wails purego backend; Opus disabled)
#   make cli        bin/svst-cli, the headless scenario runner (no GUI libraries needed)
#   make test       Go + frontend checks;  make lab-test  integration tests against lab/
#   make fuzz       run every Go fuzz target for FUZZTIME each (default 30s)
#   make lint       govulncheck (known vulnerabilities) and staticcheck, here and in lab/provd
#   make scenarios  run scenarios/ against the lab with svst-cli; reports in bin/reports/
#   make ui-test    click through the real UI (server mode + headless Chromium) against the lab
WAILS3 ?= $(shell command -v wails3 2>/dev/null || echo $(HOME)/go/bin/wails3)
BUN    ?= $(shell command -v bun 2>/dev/null || echo $(HOME)/.bun/bin/bun)
OUT    ?= bin/svst
CLI    ?= bin/svst-cli
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
# Package version: v1.2.3 -> 1.2.3, v1.0.0-beta.1 -> 1.0.0~beta.1 (sorts before 1.0.0);
# anything else (dev, a commit) -> 0.0.0~<it>.
PKG_VERSION ?= $(shell echo "$(VERSION)" | sed -E 's/^v([0-9])/\1/; /^[0-9]/!s/^/0.0.0~/; s/-/~/; s/[^A-Za-z0-9.~+]/./g')
LDFLAGS := -X main.version=$(VERSION)

# Analysis tools, pinned; `go run` fetches them into the module cache (not go.mod).
GOVULNCHECK ?= golang.org/x/vuln/cmd/govulncheck@v1.11.0
STATICCHECK ?= honnef.co/go/tools/cmd/staticcheck@v0.8.2

# nolibopusfile: we only use the Opus codec, not Ogg files (one less library to ship).
ifdef PUREGO
GOENV  := CGO_ENABLED=0
GOTAGS := -tags purego
else
GOTAGS := -tags nolibopusfile
endif

.PHONY: all app cli server frontend bindings run test lint fuzz lab-test scenarios ui-test notices icons social-preview docs-shots package-linux package-macos package-windows

all: app cli

frontend/node_modules: frontend/package.json
	cd frontend && $(BUN) install
	@touch $@

bindings:
	$(GOENV) $(WAILS3) generate bindings -silent -ts -i -f "$(GOTAGS)" -d frontend/bindings ./cmd/svst

frontend: frontend/node_modules bindings
	cd frontend && $(BUN) x tsc --noEmit -p . && $(BUN) run build

app: frontend
	$(GOENV) go build $(GOTAGS) -ldflags "$(LDFLAGS) $(APP_LDFLAGS)" -o $(OUT) ./cmd/svst

# The CLI needs no GUI libraries; PUREGO=1 builds it without cgo (and without Opus).
cli:
	$(GOENV) go build $(GOTAGS) -ldflags "$(LDFLAGS)" -o $(CLI) ./cmd/svst-cli

# The app in Wails server mode (UI served over HTTP, no window): for the UI test.
server: frontend
	go build -tags server -o bin/svst-server ./cmd/svst

ui-test: server
	scripts/ui-test.sh

# Refresh the README screenshots from a UI test run.
DOC_SHOTS := 01b-call 02-call-diagnostics 04-gear 04b-gear-audio 07-scenarios-results 09-main-narrow 04c-gear-model 04d-keypanel 11-pbx-events 12-pbx-ari 14-display 15-main-light
docs-shots: ui-test
	mkdir -p docs/screenshots
	for s in $(DOC_SHOTS); do cp bin/ui-shots/$$s.png docs/screenshots/; done

run: app
	./$(OUT) $(ARGS)

# Go fuzzing runs one target at a time: find them all and give each FUZZTIME. A failing
# input is saved in the package's testdata/fuzz/ and becomes a seed: commit it with the fix.
FUZZTIME ?= 30s
fuzz:
	@set -e; for pkg in $$(go list $(GOTAGS) ./...); do \
	  dir=$$(go list -f '{{.Dir}}' $(GOTAGS) $$pkg); \
	  for t in $$(grep -ho '^func Fuzz[A-Za-z0-9_]*' $$dir/*_test.go 2>/dev/null | cut -c6-); do \
	    echo "== $$pkg $$t"; \
	    $(GOENV) go test $(GOTAGS) $$pkg -run '^$$' -fuzz "^$$t\$$" -fuzztime $(FUZZTIME); \
	  done; \
	done

# cmd/svst embeds frontend/dist: build the frontend first (make frontend).
lint:
	$(GOENV) go run $(GOVULNCHECK) $(GOTAGS) ./...
	$(GOENV) go run $(STATICCHECK) $(GOTAGS) ./...
	cd lab/provd && go run $(GOVULNCHECK) ./... && go run $(STATICCHECK) ./...

test: frontend/node_modules
	go vet ./internal/... ./cmd/svst-probe ./cmd/svst-cli ./scenarios && go test ./internal/... ./cmd/svst-probe ./cmd/svst-cli
	go run ./cmd/svst-cli check scenarios
	$(GOENV) go vet $(GOTAGS) ./cmd/svst
	@test -z "$$(gofmt -l cmd internal)" || (gofmt -l cmd internal; exit 1)
	cd frontend && $(BUN) x tsc --noEmit -p . && $(BUN) test && $(BUN) scripts/contrast.ts --strict

lab-test:
	SVST_LAB=1 go test -race -p 1 ./internal/phone ./internal/app ./internal/pbxapi -run TestLab -count=1  # -p 1: both use the same lab extensions

scenarios: cli
	./$(CLI) run --lab --junit bin/reports/junit.xml --html bin/reports/report.html --artifacts bin/reports/sip $(ARGS) scenarios/

notices:
	scripts/gen-notices.sh

# Icons from build/appicon.svg (needs inkscape + python3-pil; the results are committed).
icons:
	scripts/gen-icons.sh

# Social preview (GitHub Settings → Social preview, and the site's og:image): 1280×640 PNG.
social-preview:
	inkscape build/social-preview.svg --export-type=png --export-width=1280 --export-filename=site/social-preview.png

# Installers, in bin/dist/. Each runs on its own OS (CI: release.yml).
#   Linux:   .deb, .rpm, Arch package and a .tar.gz
#   macOS:   .app in a .dmg; signed + notarized when MACOS_SIGN_IDENTITY etc. are set
#   Windows: NSIS installer and a .zip (run from an MSYS2 UCRT64 shell)
package-linux: all
	VERSION=$(VERSION) PKG_VERSION=$(PKG_VERSION) WAILS3=$(WAILS3) scripts/package-linux.sh

package-macos: all
	VERSION=$(VERSION) PKG_VERSION=$(PKG_VERSION) scripts/package-macos.sh

package-windows:
	VERSION=$(VERSION) PKG_VERSION=$(PKG_VERSION) WAILS3=$(WAILS3) scripts/package-windows.sh
