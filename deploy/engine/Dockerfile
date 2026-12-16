# syntax=docker/dockerfile:1.29.0@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183
#
# The finger host on the Go overlay host: overlay-engine, which compiles in
# this repository's module/ (tm_finger, ls_finger) and mounts it when
# OVERLAY_MODULES names finger, and bheaderd, the header daemon the engine
# reads merkle roots from. Both are built from their released modules at the
# versions below; the Go checksum database fixes what each version is.
#
# The finger module in the image is the one that overlay-engine release
# requires (its go.mod), not this checkout: a new module/ reaches a host
# through an overlay-engine release, then ENGINE_VERSION here.
#
# One image, two commands, so a host pins one digest:
#
#   /usr/local/bin/overlay-engine   the host (the default command)
#   /usr/local/bin/bheaderd         the header daemon (compose's `headers`)
#
# No ENV defaults are baked in: every setting comes from the compose file
# beside this one. See docs/self-host.md.

FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS builder
ARG ENGINE_VERSION=v0.31.1
ARG BHEADER_VERSION=v0.2.0
# The platform BuildKit is building for. Declared without a value: a
# default here would replace BuildKit's value, and every platform's image
# would carry binaries for the default architecture.
ARG TARGETOS
ARG TARGETARCH
ARG TARGETPLATFORM
# A cross build installs under /go/bin/<os>_<arch>, a native one in /go/bin:
# collect both binaries from wherever they landed.
RUN --mount=type=cache,target=/root/.cache/go-build \
    set -eux; \
    export CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} GOFLAGS=-trimpath; \
    go install -ldflags "-s -w -X main.Version=${ENGINE_VERSION#v}" \
      github.com/lightwebinc/overlay-engine/cmd/overlay-engine@${ENGINE_VERSION}; \
    go install -ldflags "-s -w" \
      github.com/lightwebinc/bheader/cmd/bheaderd@${BHEADER_VERSION}; \
    mkdir -p /out /doc/overlay-engine /doc/bheader /state/overlay-engine /state/backup /state/bheader; \
    find /go/bin -type f \( -name overlay-engine -o -name bheaderd \) -exec cp {} /out/ \; ; \
    test -x /out/overlay-engine; test -x /out/bheaderd; \
    # Refuse an image whose binaries are not for its platform: the ELF \
    # machine (bytes 18-19) must match TARGETPLATFORM, read apart from \
    # the TARGETARCH the build used. \
    case "${TARGETPLATFORM}" in linux/amd64*) want='3e 00';; linux/arm64*) want='b7 00';; \
      *) echo "unsupported TARGETPLATFORM '${TARGETPLATFORM}'" >&2; exit 1;; esac; \
    for b in /out/overlay-engine /out/bheaderd; do \
      got=$(od -An -tx1 -j18 -N2 "$b" | xargs); \
      [ "$got" = "$want" ] || { echo "$b: ELF machine '$got', want '$want' for ${TARGETPLATFORM}" >&2; exit 1; }; \
    done; \
    mod=/go/pkg/mod/github.com/lightwebinc; \
    cp "$mod/overlay-engine@${ENGINE_VERSION}/LICENSE" "$mod/overlay-engine@${ENGINE_VERSION}/NOTICE" \
       "$mod/overlay-engine@${ENGINE_VERSION}/LICENSE-THIRD-PARTY" /doc/overlay-engine/; \
    cp "$mod/bheader@${BHEADER_VERSION}/LICENSE" "$mod/bheader@${BHEADER_VERSION}/NOTICE" /doc/bheader/

# Alpine, not distroless: the compose healthchecks need a shell and wget.
# It carries the CA bundle both commands need. No RUN in this stage, so an
# image for another architecture builds without emulation.
FROM alpine:3.25@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc
COPY --from=builder /out/ /usr/local/bin/
# The licenses travel with the image: both binaries statically contain
# their dependencies.
COPY --from=builder /doc/ /usr/share/doc/
# The state directories exist in the image, owned by the user the commands
# run as, so a new named volume mounted on any of them starts writable.
COPY --from=builder --chown=65532:65532 --chmod=0700 /state/overlay-engine /var/lib/overlay-engine
COPY --from=builder --chown=65532:65532 --chmod=0700 /state/backup /var/lib/overlay-engine-backup
COPY --from=builder --chown=65532:65532 --chmod=0700 /state/bheader /var/lib/bheader
USER 65532:65532

# What the image holds, readable with `docker image inspect`: VERSION is the
# bfinger release the image was published for (it names this Dockerfile and
# compose file, not the module inside), then the two releases built in.
ARG VERSION=dev
ARG ENGINE_VERSION=v0.31.1
ARG BHEADER_VERSION=v0.2.0
LABEL org.opencontainers.image.title="finger-host (overlay-engine)" \
      org.opencontainers.image.source="https://github.com/lightwebinc/bfinger" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.version="${VERSION}-engine" \
      io.github.lightwebinc.bfinger.version="${VERSION}" \
      io.github.lightwebinc.overlay-engine.version="${ENGINE_VERSION}" \
      io.github.lightwebinc.bheader.version="${BHEADER_VERSION}"

# No EXPOSE: the compose file publishes neither command; Caddy fronts the
# host and nothing outside the project reaches the header daemon.
ENTRYPOINT ["/usr/local/bin/overlay-engine"]
