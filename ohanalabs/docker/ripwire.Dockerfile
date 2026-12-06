# syntax=docker/dockerfile:1.7
# OhanaLabs Vionix integration (not upstream): the `ripwire` CLI image (ghcr.io/ohanalabs-ai/redhat-ripwire/ripwire).
#
# What it is: the official redhat-et/ripwire CLI. Branch vionix/main is an upstream release tag plus ohanalabs/ files
# only. Rekorda (vionix-engram) runs it on the Substrate workspace behind the `code_*` MCP tools
# (docs/design/reib20-code-intelligence-and-ripwire.md).
#
# Two ways to get the binary (build arg RIPWIRE_BUILD):
#   - `release` (the default): upstream's own release artifact for the target architecture, the profile-guided build
#     upstream CI ships, checked against the SHA-256 pinned below (the same values as the release's .sha256 files).
#   - `source`: a Release + LTO build of THIS checkout, with FETCHCONTENT_FULLY_DISCONNECTED=ON to prove vendoring.
#     src/main.cpp is one very large translation unit: cc1plus needs well over 6 GB, so a 5.7 GB Docker VM OOM-kills it
#     (observed 2026-12-02 after 72 min). Use it on a CI runner or a large builder.
#
# The runtime contract matches the other Vionix tool images (the graphify image):
#   - an Ubuntu base;
#   - the user app has uid/gid 10001;
#   - WORKDIR /workspace;
#   - ENTRYPOINT ["ripwire"];
#   - git is on the PATH for the history verbs;
#   - /opt/engram/bin/ripwire-engram (static, ohanalabs/engram) is the Substrate manifest entrypoint, and /engram/analyzer.yaml
#     is that manifest (ohanalabs/engram/engram-analyzer.yaml); the image ENTRYPOINT stays `ripwire` for direct use;
#   - no network is needed at run time. Never pass a git URL as the root; Rekorda mounts a checkout read-only.
#
# Build: docker compose -f docker-compose.vionix.yaml build ripwire     (repo root; see ohanalabs/README.md)
ARG BASE_IMAGE=ubuntu:24.04
ARG RIPWIRE_BUILD=release

# ---- binary from the upstream release (default) ----
FROM ${BASE_IMAGE} AS bin-release
ARG TARGETARCH
ARG RIPWIRE_UPSTREAM_VERSION=0.7.0
# The SHA-256 of ripwire-<version>-linux-<arch>.tar.gz. Bump these with the version (ohanalabs/README.md).
ARG RIPWIRE_SHA256_ARM64=127e79428f0f0b7eeffedeee7b462c041c7066e8c645702999be8903ea659f6d
ARG RIPWIRE_SHA256_X64=480494c9a0606088bec95f9fcceca82add9e5c9e3e98b60961fba012773117a3
RUN apt-get update \
    && apt-get install -y --no-install-recommends curl ca-certificates \
    && rm -rf /var/lib/apt/lists/*
RUN set -eu; \
    case "${TARGETARCH}" in \
      arm64) arch=linux-arm64; sum="${RIPWIRE_SHA256_ARM64}" ;; \
      amd64) arch=linux-x64;   sum="${RIPWIRE_SHA256_X64}" ;; \
      *) echo "unsupported TARGETARCH=${TARGETARCH}"; exit 1 ;; \
    esac; \
    f="ripwire-${RIPWIRE_UPSTREAM_VERSION}-${arch}.tar.gz"; \
    curl -fsSL -o "/tmp/${f}" "https://github.com/redhat-et/ripwire/releases/download/v${RIPWIRE_UPSTREAM_VERSION}/${f}"; \
    echo "${sum}  /tmp/${f}" | sha256sum -c -; \
    tar -xzf "/tmp/${f}" -C /tmp; \
    install -m 0755 "/tmp/ripwire-${RIPWIRE_UPSTREAM_VERSION}-${arch}/ripwire" /usr/local/bin/ripwire; \
    /usr/local/bin/ripwire --version

# ---- binary built from this checkout ----
FROM ${BASE_IMAGE} AS bin-source
RUN apt-get update \
    && apt-get install -y --no-install-recommends build-essential cmake ninja-build ca-certificates \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY . /src
RUN cmake -S . -B build -G Ninja -DCMAKE_BUILD_TYPE=Release -DFETCHCONTENT_FULLY_DISCONNECTED=ON \
    && cmake --build build --target ripwire -j"$(nproc)" \
    && install -m 0755 build/ripwire /usr/local/bin/ripwire \
    && /usr/local/bin/ripwire --version

FROM bin-${RIPWIRE_BUILD} AS bin

# ---- the Rekorda wrapper (ohanalabs/engram): the manifest entrypoint the Substrate runner starts (engram-analyzer/v1) ----
# A static Go binary (no libc dependency), so it runs on this Ubuntu base and in any sandbox. It is the ONLY thing the runner
# starts: it sets HOME/TMPDIR/XDG_CACHE_HOME to scratch, materializes the history snapshot and maps ripwire's exit codes.
FROM golang:1.23-bookworm AS wrapper
# VCS_REF = the fork commit (compose: GITHUB_SHA in CI) -> metadata.revision; IMAGE_REPO -> metadata.image when the runner sets no
# ANALYZER_IMAGE. The wrapper version is a constant equal to engram-analyzer.yaml `version` (tested).
ARG VCS_REF=unknown
ARG IMAGE_REPO=ghcr.io/ohanalabs-ai/redhat-ripwire/ripwire
WORKDIR /src
COPY ohanalabs/engram/ /src/
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.revision=${VCS_REF} -X main.image=${IMAGE_REPO}" -o /out/ripwire-engram ./cmd/ripwire-engram \
    && CGO_ENABLED=0 go test ./...

FROM ${BASE_IMAGE} AS runtime
ARG RIPWIRE_UPSTREAM_VERSION=0.7.0
ARG RIPWIRE_BUILD=release
ARG VCS_REF=unknown
LABEL org.opencontainers.image.title="ripwire" \
      org.opencontainers.image.description="Ripwire CLI (OhanaLabs Vionix integration of redhat-et/ripwire)" \
      org.opencontainers.image.source="https://github.com/ohanalabs-ai/redhat-ripwire" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.version="${RIPWIRE_UPSTREAM_VERSION}" \
      org.opencontainers.image.revision="${VCS_REF}" \
      ai.ohanalabs.upstream.repository="https://github.com/redhat-et/ripwire" \
      ai.ohanalabs.upstream.version="${RIPWIRE_UPSTREAM_VERSION}" \
      ai.ohanalabs.ripwire.build="${RIPWIRE_BUILD}"
RUN apt-get update \
    && apt-get install -y --no-install-recommends git \
    && rm -rf /var/lib/apt/lists/*
COPY --from=bin /usr/local/bin/ripwire /usr/local/bin/ripwire
COPY LICENSE THIRD_PARTY.md /usr/share/doc/ripwire/
COPY --from=wrapper /out/ripwire-engram /opt/engram/bin/ripwire-engram
COPY ohanalabs/engram/engram-analyzer.yaml /engram/analyzer.yaml
COPY ohanalabs/engram/engram-analyzer.query.yaml /engram/modes/query.yaml
COPY ohanalabs/engram/engram-analyzer.verify.yaml /engram/modes/verify.yaml
RUN groupadd --gid 10001 app \
    && useradd --uid 10001 --gid 10001 --no-create-home --shell /usr/sbin/nologin app \
    && git config --system --add safe.directory '*'
USER 10001:10001
WORKDIR /workspace
ENTRYPOINT ["ripwire"]
CMD ["--help"]
