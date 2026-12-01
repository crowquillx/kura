# syntax=docker/dockerfile:1
#
# Kura container image. Two stages: build with the official Go image, run on
# distroless (no shell, no package manager, non-root).
#
# The web interface is built first, in a Node stage (`pnpm build` in web/),
# and its output replaces web/dist before the Go build embeds it. The UI
# stage has not been run in a container yet: it was written with the
# interface and is expected to work; build the image to confirm.
#
# Multi-architecture images (amd64 and arm64) are a later task. The Go build
# below already cross-compiles from TARGETOS and TARGETARCH, so
# `docker buildx build --platform linux/amd64,linux/arm64` is expected to
# work; it has not been run.

ARG GO_VERSION=1.27
ARG NODE_VERSION=22

# UI stage. The output is static files, so it runs on the build platform only.
FROM --platform=$BUILDPLATFORM node:${NODE_VERSION}-slim AS ui
WORKDIR /src/web
RUN corepack enable
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml* ./
RUN --mount=type=cache,target=/root/.local/share/pnpm/store pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION} AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
# The built interface, in place of whatever web/dist the context held.
COPY --from=ui /src/web/dist ./web/dist
ARG TARGETOS TARGETARCH
ARG VERSION=dev
# CGO is off: SQLite is modernc.org/sqlite, pure Go, so the binary is static.
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/kura ./cmd/kura
# The final image has no shell to create the data directory with.
RUN mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
# UID and GID 65532 ("nonroot" in the base image). Override with `user:` in
# Compose when the mounted directories belong to another user.
COPY --from=build /out/kura /usr/local/bin/kura
COPY --from=build --chown=65532:65532 /out/data /data
ENV KURA_DATA_DIR=/data \
    KURA_LISTEN=0.0.0.0:8484
VOLUME /data
EXPOSE 8484
USER 65532:65532
# No shell and no curl in the image: the binary checks itself.
HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
    CMD ["/usr/local/bin/kura", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/kura"]
CMD ["serve"]
