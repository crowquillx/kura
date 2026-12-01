# Go is provided by the nix dev shell (`nix develop`). Outside it, these
# targets wrap each command in `nix shell` so they work from a plain shell.
GO ?= $(shell command -v go 2>/dev/null || echo "nix shell nixpkgs\#go -c go")
SQLC ?= $(shell command -v sqlc 2>/dev/null || echo "nix shell nixpkgs\#sqlc -c sqlc")
LINT ?= $(shell command -v golangci-lint 2>/dev/null || echo "nix shell nixpkgs\#golangci-lint nixpkgs\#go -c golangci-lint")

# The version the binary reports. A tag gives "1.2.3"; anything else gives
# the `git describe` form, or "dev" outside a checkout.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null | sed 's/^v//' || echo dev)
# The short commit hash and the build time in UTC, reported beside the
# version. Set DATE to a fixed value for a reproducible binary.
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
IMAGE ?= kura:local
LDFLAGS = -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.date=$(DATE)
BUILD_ARGS = --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg DATE=$(DATE)

.PHONY: build release-build test race vet lint fmt generate web run dev check smoke image image-multiarch
build:
	$(GO) build -ldflags "-X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.date=$(DATE)" -o bin/kura ./cmd/kura
# The binary as a release builds it: static, stripped, paths trimmed.
release-build:
	CGO_ENABLED=0 $(GO) build -trimpath -buildvcs=false -ldflags "$(LDFLAGS) -buildid=" -o bin/kura ./cmd/kura
test:
	$(GO) test ./...
race:
	$(GO) test -race ./...
vet:
	$(GO) vet ./...
lint:
	$(LINT) run ./...
fmt:
	$(GO) fmt ./...
generate:
	$(SQLC) generate
web:
	cd web && pnpm install --frozen-lockfile && pnpm build
run: build
	./bin/kura serve

# Build the interface and the binary, serve from a temporary data directory.
dev:
	scripts/dev.sh
# Everything CI runs. `make check ARGS="go web"` or ARGS="--skip e2e,docker".
check:
	scripts/check.sh $(ARGS)
# The container image for this machine's architecture.
image:
	docker build $(BUILD_ARGS) -t $(IMAGE) .
# Both release architectures; proves the cross-compile path. Nothing is pushed.
image-multiarch:
	docker buildx build --platform linux/amd64,linux/arm64 $(BUILD_ARGS) -t $(IMAGE) .
# Start the image, wait for health, check / and its headers, stop.
smoke: image
	scripts/smoke.sh $(IMAGE)
