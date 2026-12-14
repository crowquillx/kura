# syntax=docker/dockerfile:1
#
# Kura container image. Three stages: the web interface (Node), the binary
# (Go) and the runtime (distroless: no shell, no package manager, non-root).
#
# Both build stages run on the build platform. The interface is static files
# and the Go compiler cross-compiles from TARGETOS and TARGETARCH, so
#   docker buildx build --platform linux/amd64,linux/arm64 .
# needs no emulation: the runtime stage has no RUN instruction.
#
# Build arguments:
#   VERSION            reported by the server and the log (default "dev")
#   COMMIT             short hash of the built commit (default "unknown"):
#                      `git rev-parse --short HEAD`; the context has no .git
#   DATE               build time in UTC, RFC 3339 (default "unknown"):
#                      `date -u +%Y-%m-%dT%H:%M:%SZ`, or the commit time for
#                      a reproducible binary
#   SOURCE_DATE_EPOCH  BuildKit sets image timestamps from it when given
#
# The base tags are written out in the FROM lines, not held in ARGs, so that
# Dependabot can raise them.

# UI stage.
FROM --platform=$BUILDPLATFORM node:22-slim AS ui
WORKDIR /src/web
ENV CI=true
# pnpm at the version package.json names, through corepack. This layer and
# the install below change only with the manifest and the lockfile.
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml* ./
RUN corepack enable && corepack prepare --activate
RUN --mount=type=cache,target=/pnpm/store,sharing=locked \
    pnpm install --frozen-lockfile --store-dir /pnpm/store
COPY web/ ./
RUN pnpm build

# Binary stage.
FROM --platform=$BUILDPLATFORM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
# Only what the Go build reads: a change to the interface sources alone
# reaches this stage through web/dist below and nothing else.
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY api/ ./api/
COPY web/embed.go ./web/embed.go
COPY --from=ui /src/web/dist ./web/dist
ARG TARGETOS TARGETARCH
ARG VERSION=dev
ARG COMMIT=unknown
ARG DATE=unknown
# CGO is off: SQLite is modernc.org/sqlite, pure Go, so the binary is static.
# Reproducible: -trimpath removes local paths, -buildvcs=false keeps the
# state of the checkout out of the binary (the context has no .git anyway),
# -buildid= empties the linker's build ID. main.version, main.commit and
# main.date are what the binary reports; with the same three arguments the
# same sources give the same binary.
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} GOFLAGS=-mod=readonly \
    go build -trimpath -buildvcs=false \
      -ldflags "-s -w -buildid= -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${DATE}" \
      -o /out/kura ./cmd/kura
# The final image has no shell to create the data directory with.
RUN mkdir -p /out/data

# The bare binary, for `docker buildx build --target binary --output
# type=local,dest=dist`: the release workflow takes its binaries from here,
# so a released binary is the one in the released image.
FROM scratch AS binary
COPY --from=build /out/kura /kura

# Runtime stage. Keep it last: it is the default target.
FROM gcr.io/distroless/static-debian12:nonroot
# UID and GID 65532 ("nonroot" in the base image). Any other UID works when
# /data is a mount that UID can write: set `user:` in Compose.
COPY --from=build /out/kura /usr/local/bin/kura
COPY --from=build --chown=65532:65532 /out/data /data
ENV KURA_DATA_DIR=/data \
    KURA_LISTEN=0.0.0.0:8484
VOLUME /data
EXPOSE 8484
USER 65532:65532
ARG VERSION=dev
LABEL org.opencontainers.image.title="Kura" \
      org.opencontainers.image.description="Anime-only acquisition and library manager for remotely mounted media" \
      org.opencontainers.image.source="https://github.com/crowquillx/kura" \
      org.opencontainers.image.licenses="AGPL-3.0-only" \
      org.opencontainers.image.version="${VERSION}"
# No shell and no curl in the image: the binary checks itself.
HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
    CMD ["/usr/local/bin/kura", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/kura"]
CMD ["serve"]
