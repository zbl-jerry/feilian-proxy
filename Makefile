APP := dist/Feilian Proxy.app
CONTENTS := $(APP)/Contents
DMG := dist/Feilian-Proxy-arm64.dmg
GOFLAGS := -trimpath -buildvcs=false -ldflags="-s -w"
IMAGE ?= feilian-proxy:local-3.3.24
DEB ?= $(firstword $(wildcard FeiLian_Linux_arm64_v3.3.24_*.deb ../FeiLian_Linux_arm64_v3.3.24_*.deb))
export IMAGE DEB

.PHONY: all test agent image test-image cli app smoke dmg
all: app cli

test:
	go test -race -count=1 ./...
	go vet ./...
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go vet ./cmd/agent ./internal/agent/...

agent:
	mkdir -p build
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build $(GOFLAGS) -o build/feilian-agent ./cmd/agent

image: agent
	@set -eu; \
	test -f "$$DEB" || { echo 'Specify the local arm64 package with DEB=/path/to/feilian.deb' >&2; exit 1; }; \
	stage=$$(mktemp -d); trap 'rm -rf "$$stage"' EXIT; \
	cp docker/Dockerfile build/feilian-agent "$$stage/"; \
	cp internal/corplink/LICENSE "$$stage/Corplink-headless-LICENSE"; \
	cp "$$DEB" "$$stage/feilian.deb"; \
	docker --host "unix://$$HOME/.orbstack/run/docker.sock" build --platform linux/arm64 --tag "$$IMAGE" "$$stage"

test-image:
	docker --host "unix://$$HOME/.orbstack/run/docker.sock" run --rm -i --network none \
		--pull never --platform linux/arm64 --entrypoint /bin/sh "$$IMAGE" < docker/test-image.sh

cli:
	mkdir -p dist
	GOOS=darwin GOARCH=arm64 go build $(GOFLAGS) -o dist/feilianctl ./cmd/feilianctl

build/AppIcon.icns: packaging/AppIcon.png
	@set -eu; dir=build/AppIcon.iconset; mkdir -p "$$dir"; \
	for size in 16 32 128 256 512; do \
		sips -z $$size $$size "$<" --out "$$dir/icon_$${size}x$$size.png" >/dev/null; \
		double=$$((size * 2)); \
		sips -z $$double $$double "$<" --out "$$dir/icon_$${size}x$${size}@2x.png" >/dev/null; \
	done
	iconutil -c icns build/AppIcon.iconset -o "$@"

app: agent build/AppIcon.icns
	mkdir -p "$(CONTENTS)/MacOS" "$(CONTENTS)/Resources"
	cp packaging/Info.plist "$(CONTENTS)/"
	cp docker/Dockerfile build/feilian-agent build/AppIcon.icns "$(CONTENTS)/Resources/"
	cp internal/corplink/LICENSE "$(CONTENTS)/Resources/Corplink-headless-LICENSE"
	GOOS=darwin GOARCH=arm64 go build $(GOFLAGS) -o "$(CONTENTS)/MacOS/feilian-proxy" ./cmd/desktop
	plutil -lint "$(CONTENTS)/Info.plist"
	codesign --force -s - "$(APP)"
	codesign --verify --strict "$(APP)"

smoke: app
	"$(CONTENTS)/MacOS/feilian-proxy" --smoke

dmg: app
	@set -eu; \
	stage=$$(mktemp -d); trap 'rm -rf "$$stage"' EXIT; \
	ditto "$(APP)" "$$stage/Feilian Proxy.app"; \
	ln -s /Applications "$$stage/Applications"; \
	hdiutil create -ov -format UDZO -volname "将 Feilian Proxy 拖入应用程序" -srcfolder "$$stage" "$(DMG)"
	sh packaging/test-dmg.sh "$(DMG)"
	cd "$(dir $(DMG))" && shasum -a 256 "$(notdir $(DMG))" > SHA256SUMS
