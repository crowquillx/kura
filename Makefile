# Go is provided by the nix dev shell (`nix develop`). Outside it, these
# targets wrap each command in `nix shell` so they work from a plain shell.
GO ?= $(shell command -v go 2>/dev/null || echo "nix shell nixpkgs\#go -c go")
SQLC ?= $(shell command -v sqlc 2>/dev/null || echo "nix shell nixpkgs\#sqlc -c sqlc")

.PHONY: build test vet generate web run
build:
	$(GO) build -o bin/kura ./cmd/kura
test:
	$(GO) test ./...
vet:
	$(GO) vet ./...
generate:
	$(SQLC) generate
web:
	cd web && pnpm install --frozen-lockfile && pnpm build
run: build
	./bin/kura serve
