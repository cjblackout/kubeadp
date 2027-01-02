# kubeadp-agent image: the one image every Agent pod runs, for both roles
# (worker and orchestrator, chosen by the subcommand or KUBEADP_ROLE).
#
# Contents: the kubeadp-agent and kubeadp-cli binaries, the three engines
# (claude-code with its node runtime, opencode, agy),
# tini as PID 1, and the command line tools an agent works with. Language
# toolchains are not included: they come from the optional tools volume at
# /opt/tools. The container runs as uid and gid 1000.
#
# Stage: CI checks (fmt, clippy across the crate's feature sets, tests).
# Built via `docker build --target check` in CI. Not in the default
# final-image dependency chain.
FROM rust:1.99.0-slim-bookworm AS check

RUN apt_update() { for i in 1 2 3 4 5 6; do apt-get -o Acquire::Retries=5 update && [ -n "$(ls /var/lib/apt/lists/*_Packages* /var/lib/apt/lists/*_Packages.* 2>/dev/null)" ] && return 0; echo "apt update retry $i" >&2; sleep 10; done; return 1; }; \
    apt_update && apt-get -o Acquire::Retries=5 install -y --no-install-recommends \
    gcc libc6-dev binutils git python3 \
    bubblewrap=0.12.0-1~deb12u1 \
    && rm -rf /var/lib/apt/lists/* \
    && rustup component add clippy rustfmt

# The crate's tests drive real git repositories (worktrees, commits) and a python3 child (pty tests): git, a commit identity and python3 are needed. The black-box suites have jobs of their own in the workflow.
ENV GIT_AUTHOR_NAME=ci GIT_AUTHOR_EMAIL=ci@localhost GIT_COMMITTER_NAME=ci GIT_COMMITTER_EMAIL=ci@localhost

# The tests read files they share with the operator, so the layout of the repository is kept.
WORKDIR /build/src/kubeadp-agent
COPY src/kubeadp-agent /build/src/kubeadp-agent
COPY tests/run-creds-policy.json /build/tests/run-creds-policy.json
COPY tests/testdata /build/tests/testdata
COPY internal/kubeadp/auth.go /build/internal/kubeadp/auth.go

ENV CARGO_BUILD_JOBS=2
ENV CARGO_INCREMENTAL=0
ENV CARGO_PROFILE_RELEASE_DEBUG=0
ENV CARGO_NET_RETRY=10
ENV CARGO_HTTP_TIMEOUT=60

RUN for i in 1 2 3 4 5 6; do \
      [ "$i" -gt 1 ] && { sleep 10; echo "cargo fetch retry $i" >&2; }; \
      cargo fetch --locked && break; \
    done \
    && cargo fmt --check \
    && cargo clippy --locked --all-targets -- -D warnings \
    && cargo clippy --locked --all-targets --features a2a,test-hooks -- -D warnings \
    && cargo clippy --locked --all-targets --no-default-features --features cli -- -D warnings \
    && cargo clippy --locked --all-targets --no-default-features --features server -- -D warnings \
    && cargo test --locked --no-fail-fast --features a2a,test-hooks -- --skip blackbox_

# Stage 1: tini, the pod's PID 1. tini is invoked WITHOUT -g (as the orchestrator
# manifest documents): the orchestrator entrypoint installs its own TERM trap and
# signals only the children it started by PID. The worker role's agent-run-api
# server also sets PR_SET_CHILD_SUBREAPER itself at startup (source comment in
# src/kubeadp-agent/src/worker/entry.rs), so under tini orphaned job children
# reparent to the subreaper server exactly as they did when the server was its
# own PID 1 (tini only reaps what the server does not: the server's own direct
# children that exit before being wait()ed; the documented agent-run-api
# behaviour -- antigravity in its own session, PR_SET_CHILD_SUBREAPER at startup -- is
# unchanged).
FROM debian:bookworm-slim AS cli-tools
RUN apt_update() { for i in 1 2 3 4 5 6; do apt-get -o Acquire::Retries=5 update && [ -n "$(ls /var/lib/apt/lists/*_Packages* /var/lib/apt/lists/*_Packages.* 2>/dev/null)" ] && return 0; echo "apt update retry $i" >&2; sleep 10; done; return 1; }; \
    apt_update && apt-get -o Acquire::Retries=5 install -y --no-install-recommends \
      curl \
      ca-certificates \
      && rm -rf /var/lib/apt/lists/* \
      && mkdir -p /payload/usr/local/bin \
      && curl -fsSL --retry 5 --retry-delay 5 --retry-all-errors -o /payload/usr/local/bin/tini \
         "https://github.com/krallin/tini/releases/download/v0.19.0/tini-amd64" \
      && chmod 755 /payload/usr/local/bin/tini

# Stage 2: build the binaries of the one agent package (src/kubeadp-agent).
# The default feature set is cli+server, which is what the image needs: the
# server binary requires `server`, kubeadp-cli requires cli.
# BUILD_SHA is compiled in from AGENT_RUN_BUILD_SHA.
# Released binaries are stripped. Only src/kubeadp-agent is copied.
FROM rust:1.99.0-slim-bookworm AS agent-builder
# gcc + libc6-dev: the only link packages this build needs (rusqlite's bundled
# sqlite is compiled from C via the cc crate); binutils supplies `strip`.
RUN apt_update() { for i in 1 2 3 4 5 6; do apt-get -o Acquire::Retries=5 update && [ -n "$(ls /var/lib/apt/lists/*_Packages* /var/lib/apt/lists/*_Packages.* 2>/dev/null)" ] && return 0; echo "apt update retry $i" >&2; sleep 10; done; return 1; }; \
    apt_update && apt-get -o Acquire::Retries=5 install -y --no-install-recommends \
    gcc libc6-dev binutils \
    && rm -rf /var/lib/apt/lists/*
COPY src/kubeadp-agent /build/kubeadp-agent
WORKDIR /build/kubeadp-agent
# CARGO_BUILD_JOBS=2: on the 16 vCPU runner the default codegen wave (16 rustc
# processes) OOM-killed the gvisor_sentry at the 8Gi memcg limit. Capping to 2
# keeps the peak under the limit; the runner is memory-bandwidth-bound, so wall
# time is barely affected.
ENV CARGO_BUILD_JOBS=2
# No incremental metadata, no debuginfo in the release profile: lower per-rustc
# memory peak. The binaries are stripped either way.
ENV CARGO_INCREMENTAL=0
ENV CARGO_PROFILE_RELEASE_DEBUG=0
# CARGO_NET_RETRY=10 + CARGO_HTTP_TIMEOUT=60: the ARC runner pods resolve DNS
# through the cluster resolver over a VPN that intermittently times out.
ENV CARGO_NET_RETRY=10
ENV CARGO_HTTP_TIMEOUT=60
ARG BUILD_SHA=unknown
ENV AGENT_RUN_BUILD_SHA=$BUILD_SHA
# KUBEADP_VERSION is baked into both kubeadp-agent and kubeadp-cli at build
# time; local builds without it report `dev`.
ARG KUBEADP_VERSION=dev
ENV KUBEADP_VERSION=$KUBEADP_VERSION
# Dependencies are fetched in the SAME RUN as the build with up to 6 attempts
# (10s apart): one failed fetch must not kill the RUN, but all 6 failing MUST
# fail the build. The fetch is deliberately the LAST command of the loop body,
# so the for-loop's exit status is 0 when `break` ran after a successful fetch,
# or cargo's error when attempt 6 fails.
RUN for i in 1 2 3 4 5 6; do \
      [ "$i" -gt 1 ] && { sleep 10; echo "cargo fetch retry $i" >&2; }; \
      cargo fetch --locked && break; \
    done \
    && cargo build --release --locked --features a2a --bin kubeadp-agent --bin kubeadp-cli \
    && strip target/release/kubeadp-agent target/release/kubeadp-cli \
    && mkdir -p /payload/usr/local/bin \
    && cp -a target/release/kubeadp-agent /payload/usr/local/bin/kubeadp-agent \
    && cp -a target/release/kubeadp-cli /payload/usr/local/bin/kubeadp-cli \
    && test -x /payload/usr/local/bin/kubeadp-agent \
    && test -x /payload/usr/local/bin/kubeadp-cli \
    && rm -rf /build/kubeadp-agent/target

# Stage 3: Build & install Node.js v26 and the npm-based claude-code CLI,
# staged as a /payload root so the final stage picks up claude + node + the
# npm tree in one root-merge COPY.
FROM node:26.11.1-bookworm-slim AS tools-builder
ARG CLAUDE_CODE_VERSION=2.1.358
# apt + claude + payload staging all in ONE layer (vfs runners: an extra RUN
# layer is a full on-disk re-copy of this stage rootfs).
RUN apt_update() { for i in 1 2 3 4 5 6; do apt-get -o Acquire::Retries=5 update && [ -n "$(ls /var/lib/apt/lists/*_Packages* /var/lib/apt/lists/*_Packages.* 2>/dev/null)" ] && return 0; echo "apt update retry $i" >&2; sleep 10; done; return 1; }; \
    apt_update && apt-get -o Acquire::Retries=5 install -y --no-install-recommends \
      curl \
      ca-certificates \
      && rm -rf /var/lib/apt/lists/* \
      && npm install -g --fetch-retries=5 --fetch-retry-mintimeout=5000 "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" \
      && npm cache clean --force \
      && claude --version \
      && mkdir -p /payload/usr/local/bin /payload/usr/local/libexec /payload/usr/local/lib \
      && cp -a /usr/local/bin/node /payload/usr/local/bin/ \
      && cp -a /usr/local/bin/claude /payload/usr/local/bin/ \
      && ln -sf /usr/local/lib/node_modules/npm/bin/npm-cli.js /payload/usr/local/bin/npm \
      && ln -sf /usr/local/lib/node_modules/npm/bin/npx-cli.js /payload/usr/local/bin/npx \
      && cp -a /usr/local/lib/node_modules /payload/usr/local/lib/ \
      && test -x /payload/usr/local/lib/node_modules/@anthropic-ai/claude-code/bin/claude.exe \
      && test -x /payload/usr/local/bin/node \
      && test -x /payload/usr/local/bin/claude

# Stage 3b: fetch the opencode CLI from GitHub Releases. The engine
# binary of the opencode harness is downloaded and verified here on a glibc
# base and carried into the final runtime stage at /usr/local/bin/opencode.
# OPENCODE_VERSION is the single
# source of truth in agents/Makefile; this Dockerfile's ARG default must be
# kept in sync with it (the workflow passes it explicitly on every build).
FROM debian:bookworm-slim AS opencode-downloader
ARG OPENCODE_VERSION=2.6.7
ARG TARGETARCH
RUN apt_update() { for i in 1 2 3 4 5 6; do apt-get -o Acquire::Retries=5 update && [ -n "$(ls /var/lib/apt/lists/*_Packages* /var/lib/apt/lists/*_Packages.* 2>/dev/null)" ] && return 0; echo "apt update retry $i" >&2; sleep 10; done; return 1; }; \
    apt_update && apt-get -o Acquire::Retries=5 install -y --no-install-recommends \
    curl \
    ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && set -ex; \
    case "${TARGETARCH}" in \
        amd64) ARCH="x64" ;; \
        arm64) ARCH="arm64" ;; \
        *) echo "Unsupported architecture: ${TARGETARCH}" && exit 1 ;; \
    esac; \
    FILENAME="opencode-linux-${ARCH}.tar.gz"; \
    URL="https://github.com/anomalyco/opencode/releases/download/v${OPENCODE_VERSION}/${FILENAME}"; \
    echo "Downloading OpenCode v${OPENCODE_VERSION} from ${URL}..."; \
    curl -fsSL --retry 5 --retry-delay 5 --retry-all-errors "${URL}" -o /tmp/opencode.tar.gz; \
    tar -xzf /tmp/opencode.tar.gz -C /tmp; \
    mkdir -p /payload/usr/local/bin; \
    mv /tmp/opencode /payload/usr/local/bin/opencode; \
    chmod 755 /payload/usr/local/bin/opencode; \
    rm -f /tmp/opencode.tar.gz

# Stage 3c: prebake opencode's @opencode/plugin dependency tree at the exact
# bundled opencode version. On a fresh worker pod opencode auto-installs this
# package (and its transitive deps) into $HOME/.config/opencode on first start;
# that npm install takes over a minute, and the worker's first `opencode models`
# probe (15 s timeout) kills it mid-flight, leaving a half-installed tree the
# first job then waits on. Baking the tree here lets kubeadp-agent seed
# ~/.config/opencode from /opt/opencode-deps BEFORE any opencode process runs,
# so opencode finds the plugin already present + locked and skips the install
# (see src/kubeadp-agent/src/worker/opencode_config.rs `seed_opencode_deps`).
# A dedicated node stage: node/npm are build-only here (the runtime base is
# debian:bookworm-slim); the final stage copies just /opt/opencode-deps in.
# OPENCODE_VERSION is the single source of truth in agents/Makefile; this ARG
# default must stay in sync (the workflow passes it explicitly on every build),
# exactly as the opencode-downloader stage above.
FROM node:26.11.1-bookworm-slim AS opencode-deps
ARG OPENCODE_VERSION=2.6.7
RUN mkdir -p /opt/opencode-deps \
    && cd /opt/opencode-deps \
    && npm init -y >/dev/null \
    && npm install --no-bin-links --fetch-retries=5 --fetch-retry-mintimeout=5000 \
         "@opencode/plugin@${OPENCODE_VERSION}" \
    && npm cache clean --force \
    && test -d /opt/opencode-deps/node_modules/@opencode/plugin \
    && test -f /opt/opencode-deps/package.json \
    && test -f /opt/opencode-deps/package-lock.json

# Stage 4: the runtime image.
FROM debian:bookworm-slim AS runtime

# gcc and libc6-dev are the linker and C toolchain that rustc, cgo and Python C
# extensions need. python3 and jq come from the tools volume. No sudo, acl or
# libcap2-bin: the agent has no privilege separation.
RUN apt_update() { for i in 1 2 3 4 5 6; do apt-get -o Acquire::Retries=5 update && [ -n "$(ls /var/lib/apt/lists/*_Packages* /var/lib/apt/lists/*_Packages.* 2>/dev/null)" ] && return 0; echo "apt update retry $i" >&2; sleep 10; done; return 1; }; \
    apt_update && apt-get -o Acquire::Retries=5 install -y --no-install-recommends \
    git \
    curl \
    ca-certificates \
    procps \
    rsync \
    gcc \
    libc6-dev \
    make \
    pkg-config \
    openssh-client \
    patch \
    less \
    git-lfs \
    bubblewrap=0.12.0-1~deb12u1 \
    && rm -rf /var/lib/apt/lists/*

# One user, `agent` (uid 1000, gid 1000): it matches the runAsUser, runAsGroup and
# fsGroup of the pods.
RUN groupadd -g 1000 agent && useradd -m -u 1000 -g 1000 -s /bin/bash agent

# The sandbox mounts the credentials of a run below this folder. It has to create
# the mount points there, whatever user the pod runs as.
RUN install -d -m 1777 /etc/kubeadp-run

# agy (Antigravity CLI), at the default antigravity_path of kubeadp-agent. The
# release name and the checksums come from the manifest the official installer
# reads (docs/dependencies.md).
ARG AGY_RELEASE=1.6.7-6098544143237120
ARG AGY_SHA512_AMD64=2de21550d8eebf98b21e7c5bbb430dadece3dc66a1ae021cab3feeab2fe42b76fc5729f446f4d7158f645225034b78465dcbdbcda4b7cab20500744de58fba6b
ARG AGY_SHA512_ARM64=07912ba513449f8804faf28dccf258482a104121f1c661f517f61dba1518533abcccef3451ef7b0463648a7260745ef2f088964a1c2de82d9727aacbab57eddd
RUN case "$(dpkg --print-architecture)" in \
      amd64) file=linux-x64/cli_linux_x64.tar.gz sum="$AGY_SHA512_AMD64" ;; \
      arm64) file=linux-arm/cli_linux_arm64.tar.gz sum="$AGY_SHA512_ARM64" ;; \
      *) echo "no agy for this architecture" >&2; exit 1 ;; \
    esac \
    && mkdir -p /usr/local/libexec /tmp/agy \
    && curl -fsSL --retry 5 --retry-delay 5 --retry-all-errors -o /tmp/agy/agy.tar.gz \
      "https://storage.googleapis.com/antigravity-public/antigravity-cli/${AGY_RELEASE}/${file}" \
    && echo "${sum}  /tmp/agy/agy.tar.gz" | sha512sum -c - \
    && tar -xzf /tmp/agy/agy.tar.gz -C /tmp/agy \
    && install -m 755 /tmp/agy/antigravity /usr/local/libexec/agy \
    && rm -rf /tmp/agy

# The engines stay at the versions of the image.
ENV DISABLE_AUTOUPDATER=1
ENV OPENCODE_DISABLE_AUTOUPDATE=1
ENV AGY_CLI_DISABLE_AUTO_UPDATE=1

# Pods mount their persistent home and workspace volumes over these paths.
ENV HOME=/home/agent
WORKDIR /home/agent

# Build caches live on the persistent workspace volume. The /opt/tools entries in
# PATH are harmless when the tools volume is not mounted.
ENV CARGO_HOME=/workspace/.cache/cargo
ENV GOPATH=/workspace/.cache/go
ENV GOCACHE=/workspace/.cache/go-build
ENV PIP_CACHE_DIR=/workspace/.cache/pip
ENV GOTOOLCHAIN=local
ENV PATH="/opt/tools/bin:/opt/tools/go/bin:/opt/tools/rust/bin:/opt/tools/python/bin:/opt/tools/node/bin:${CARGO_HOME}/bin:${PATH}"

# The binaries of the one agent package (one root-merge COPY, stripped).
COPY --from=agent-builder /payload/. /

# tools-builder payload: node runtime + npm tree + claude-code -- one
# root-merge COPY.
COPY --from=tools-builder /payload/. /

# opencode-downloader payload: the opencode CLI at /usr/local/bin/opencode.
COPY --from=opencode-downloader /payload/. /

# Prebaked @opencode/plugin dependency tree at the bundled opencode version
# (baked in the opencode-deps node stage above, at exactly OPENCODE_VERSION).
# kubeadp-agent seeds $HOME/.config/opencode from here at worker/orchestrator
# start, session/job spawn and the models probe, so opencode never runs its
# multi-minute first-start install. Read-only data; the runtime does not need
# node/npm for it (the tree is a plain file tree opencode resolves locally).
COPY --from=opencode-deps /opt/opencode-deps /opt/opencode-deps

# tini, the pod's PID 1.
COPY --from=cli-tools /payload/. /

# No systemd, no code-server: the image's ENTRYPOINT is tini in front of the
# role binary, and the pod manifest provides the actual command/args (role env
# KUBEADP_ROLE and the per-role listeners/sidecars). `tini` without -g, so the
# entrypoint forwards signals only to its direct child.
ENTRYPOINT ["/usr/local/bin/tini", "--", "/usr/local/bin/kubeadp-agent"]

# Documentation only (no runtime effect): both the worker and orchestrator
# roles listen on 0.0.0.0:8002 by default (DEFAULT_LISTEN in worker and
# orchestrate).
EXPOSE 8002

USER agent
