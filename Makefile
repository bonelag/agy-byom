BINARY := agy-byom
DIST_DIR := dist

# How the binary self-identifies in `doctor` build info: "source" for local
# builds; the release workflow overrides it with BUILD_ORIGIN=release.
BUILD_ORIGIN ?= source
UPDATE_REPO ?= minhdevtry/agy-byom
LDFLAGS := -s -w -X agy-byom/internal/version.BuildOrigin=$(BUILD_ORIGIN) -X agy-byom/internal/version.DefaultUpdateRepo=$(UPDATE_REPO)

.PHONY: all build test check clean cross install-local setup sync-plugin

all: test build

test: sync-plugin
	go test -v -race ./...

# Fast pre-commit gate: formatting, plugin sync, vet, JS/shell syntax.
check:
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	node scripts/build_studio.mjs --check
	diff -ru --exclude=src plugin internal/plugin/dist
	go vet ./...
	node --check plugin/sidecars/byom_studio/main.mjs
	node --check scripts/build_studio.mjs
	node --check plugin/sidecars/byom_studio/autostart.mjs
	node --test tests/studio_autostart_test.mjs
	bash -n install.sh get.sh
	bash tests/get_checksum_test.sh

setup:
	bash ./install.sh

# Keep the embedded plugin copy (used by release binaries) in sync with plugin/.
sync-plugin:
	node scripts/build_studio.mjs
	rm -rf internal/plugin/dist
	mkdir -p internal/plugin/dist
	cp -r plugin/. internal/plugin/dist/
	rm -rf internal/plugin/dist/sidecars/byom_studio/src

build: sync-plugin
	go build -trimpath -ldflags="$(LDFLAGS)" -o $(BINARY) ./cmd/agy-byom

install-local: build
	mkdir -p ~/.local/bin
	install -m 755 $(BINARY) ~/.local/bin/$(BINARY)
	@echo "Installed to ~/.local/bin/$(BINARY)"

cross: sync-plugin
	mkdir -p $(DIST_DIR)
	GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags="$(LDFLAGS)" -o $(DIST_DIR)/$(BINARY)-linux-amd64   ./cmd/agy-byom
	GOOS=linux   GOARCH=arm64 go build -trimpath -ldflags="$(LDFLAGS)" -o $(DIST_DIR)/$(BINARY)-linux-arm64   ./cmd/agy-byom
	GOOS=darwin  GOARCH=arm64 go build -trimpath -ldflags="$(LDFLAGS)" -o $(DIST_DIR)/$(BINARY)-darwin-arm64  ./cmd/agy-byom
	GOOS=darwin  GOARCH=amd64 go build -trimpath -ldflags="$(LDFLAGS)" -o $(DIST_DIR)/$(BINARY)-darwin-amd64  ./cmd/agy-byom
	GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="$(LDFLAGS)" -o $(DIST_DIR)/$(BINARY)-windows-amd64.exe ./cmd/agy-byom
	cd $(DIST_DIR) && { \
		if command -v sha256sum >/dev/null 2>&1; then \
			sha256sum $(BINARY)-* > SHA256SUMS.txt; \
		elif command -v shasum >/dev/null 2>&1; then \
			shasum -a 256 $(BINARY)-* > SHA256SUMS.txt; \
		else \
			echo "error: no sha256sum or shasum available to generate SHA256SUMS.txt" >&2; exit 1; \
		fi; \
	}
	@ls -lh $(DIST_DIR)

clean:
	rm -rf $(BINARY) $(DIST_DIR)
