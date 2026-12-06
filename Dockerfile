# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X github.com/sidimam/unraid-gateway/internal/server.Version=${VERSION}" \
    -o /out/unraid-gateway ./cmd/unraid-gateway

# Alpine fixed by digest (Dependabot proposes updates); `apk upgrade` takes the security fixes published since then,
# and the weekly rebuild of the workflow keeps them coming without code changes.
FROM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf
# Links the GHCR package to this repository (the link is lost when the repository is recreated).
LABEL org.opencontainers.image.source="https://github.com/sidimam/unraid-gateway" \
      org.opencontainers.image.description="Single authenticated port for mobile apps: Unraid API-key auth, streaming file API over your shares" \
      org.opencontainers.image.licenses="MIT"
RUN apk upgrade --no-cache && apk add --no-cache ca-certificates tzdata curl su-exec
COPY --from=build /out/unraid-gateway /usr/local/bin/unraid-gateway
# Console walkthrough: `docker exec -it … sh` (Unraid's Console button) sources $ENV and gets the `gw` helper.
COPY console/gw /usr/local/bin/gw
COPY console/profile.sh /etc/unraid-gateway-profile.sh
ENV ENV=/etc/unraid-gateway-profile.sh
COPY console/entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod +x /usr/local/bin/entrypoint.sh /usr/local/bin/gw
# The entrypoint starts as root only to open Unraid's notification spool for user 99, then drops to
# Unraid's default "nobody:users" (99:100) so files created through the gateway get the same
# ownership as files created via SMB.
ENV LISTEN_ADDR=:8484 DATA_ROOT=/data UNRAID_NOTIFY_DIR=/unraid-notifications
EXPOSE 8484
VOLUME ["/data"]
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s \
  CMD curl -fsS http://127.0.0.1:8484/healthz || exit 1
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
