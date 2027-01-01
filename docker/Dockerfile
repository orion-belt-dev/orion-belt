# Build stage: runs on the build machine and cross-compiles for the target
# platform, so multi-arch builds need no emulation for Go or the UI.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS builder

# Go tools + Node (React console → web/static, embedded via go:embed)
RUN apk add --no-cache git make nodejs npm

# Set working directory
WORKDIR /build

# Copy go mod files
COPY go.mod go.sum ./

# Download dependencies
RUN go mod download

# Copy source code
COPY . .

# build-ui then binaries; UI lands in web/static and is compiled into the server.
# Plugins (audit-logger, slack/email/webhook notifications, chatops-access-request)
# are compiled directly into orion-belt-server — no separate build step.
# .git is not in the build context, so the Makefile cannot work out the
# version itself: pass VERSION, COMMIT and DATE as build args (release.yml and
# make docker-build do). Unset ones keep the Makefile's defaults.
ARG TARGETOS TARGETARCH TARGETVARIANT VERSION COMMIT DATE
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH GOARM=${TARGETVARIANT#v} make build \
    ${VERSION:+VERSION=$VERSION} ${COMMIT:+COMMIT=$COMMIT} ${DATE:+DATE=$DATE}

# Server image
FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS server

# su-exec: the entrypoint starts as root only to hand the mounted volumes to
# the service user (volumes from earlier images are root-owned), then runs
# the server as that user.
# apk upgrade: take package fixes released after the pinned base image.
RUN apk upgrade --no-cache \
    && apk add --no-cache ca-certificates openssh-keygen su-exec \
    && addgroup -S -g 10001 orionbelt \
    && adduser -S -D -H -u 10001 -G orionbelt -h /var/lib/orion-belt -s /sbin/nologin orionbelt

WORKDIR /app

COPY --from=builder /build/bin/orion-belt-server /app/
COPY docker/server-entrypoint.sh /app/entrypoint.sh
RUN chmod +x /app/entrypoint.sh

# Create directories. The SSH host key is deliberately NOT generated here —
# baking it into the image would give every container from this image the
# same host key, defeating host-key verification. entrypoint.sh generates a
# unique one on first run and persists it in the mounted volume instead.
RUN mkdir -p /var/lib/orion-belt/recordings /etc/orion-belt /var/log/orion-belt \
    && chown -R orionbelt:orionbelt /var/lib/orion-belt /etc/orion-belt /var/log/orion-belt

EXPOSE 2222 8080

ENTRYPOINT ["/app/entrypoint.sh"]
