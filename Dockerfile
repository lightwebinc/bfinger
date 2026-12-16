# syntax=docker/dockerfile:1.29.0@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183
#
# Multi-stage Dockerfile for bfinger. Produces a single static binary at
# /usr/local/bin/bfinger on a distroless nonroot base.
#
# The builder is pinned by digest and matches go.mod's Go version, so the
# stdlib scanning sees is the one that ships.
#
# No ENV defaults are baked in. The host and the facade are addresses of
# somebody's deployment and have no default anywhere; the header source
# defaults to the public WhatsOnChain service on the network, and every
# header it answers is checked for its proof of work. Pass settings as flags,
# BFINGER_* variables or a config file. See docs/configuration.md.
#
# The command keeps state (a pinned-key store, and for a publisher a wallet
# and a journal) under $BFINGER_HOME, ~/.bfinger by default,
# which is /home/nonroot/.bfinger here. Mount a volume there for anything but
# a one-shot read:
#
#   docker run --rm -v bfinger-state:/home/nonroot/.bfinger \
#     ghcr.io/lightwebinc/bfinger:<tag> \
#     -header-url https://headers.example.com alice@example.com
#
# The image carries that directory, empty, owned by nonroot and mode 0700, so
# a new named volume mounted there starts with the same owner and mode. A
# volume mounted on a path the image lacks is created root-owned, and every
# write the command makes to it is then refused. A bind mount keeps the host
# directory's owner instead: make it writable by uid 65532, or run with
# --user. See docs/configuration.md.

# The builder runs on the build machine's own platform and cross-compiles to
# the target's, so an arm64 image needs no emulation.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS builder
RUN apk add --no-cache git ca-certificates
WORKDIR /src

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY . .
ARG VERSION=dev
# The platform BuildKit is building for. Declared without a value: a
# default here would replace BuildKit's value, and every platform's image
# would carry a binary for the default architecture.
ARG TARGETOS
ARG TARGETARCH
ARG TARGETPLATFORM
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    set -eux; \
    mkdir -p /out /state/.bfinger; \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
      go build -trimpath -buildvcs=false \
        -ldflags "-s -w -X main.version=${VERSION}" \
        -o /out/bfinger ./cmd/bfinger; \
    # Refuse an image whose binary is not for its platform: the ELF \
    # machine (bytes 18-19) must match TARGETPLATFORM, read apart from \
    # the TARGETARCH the build used. \
    case "${TARGETPLATFORM}" in linux/amd64*) want='3e 00';; linux/arm64*) want='b7 00';; \
      *) echo "unsupported TARGETPLATFORM '${TARGETPLATFORM}'" >&2; exit 1;; esac; \
    got=$(od -An -tx1 -j18 -N2 /out/bfinger | xargs); \
    [ "$got" = "$want" ] || { echo "/out/bfinger: ELF machine '$got', want '$want' for ${TARGETPLATFORM}" >&2; exit 1; }

FROM gcr.io/distroless/static:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
USER nonroot:nonroot
COPY --from=builder /out/ /usr/local/bin/
COPY --from=builder --chown=65532:65532 --chmod=0700 /state/.bfinger /home/nonroot/.bfinger

# The licenses travel with the image. The binary above statically contains
# go-sdk, whose license requires its own text to be included in any copy or
# substantial portion of the software, and static linking leaves that file
# behind. Source-tree-only compliance does not cover a published image.
COPY LICENSE NOTICE LICENSE-THIRD-PARTY /usr/share/doc/bfinger/

# No EXPOSE: bfinger listens on nothing reachable from outside the container
# (serve-wallet binds loopback only). It is a client of an overlay host, a
# header service and, for a publisher, a node and a submit facade.
ENTRYPOINT ["/usr/local/bin/bfinger"]
