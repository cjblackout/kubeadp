# Release SOP (Standard Operating Procedure)

This document describes how to release a new version of kubeadp. It is designed to be followed step-by-step by either a human or an AI agent.

## Overview

A kubeadp release produces the following artifacts:

| Artifact | Registry reference | File on the GitHub Release |
|----------|----------|---------|
| Operator and server image | `ghcr.io/cjblackout/kubeadp:2026.12.1` | `kubeadp-image-2026.12.1.tar` |
| Agent image | `ghcr.io/cjblackout/kubeadp-agent@sha256:<digest>` (pinned by the chart) | `kubeadp-agent-image-2026.12.1.tar` |
| Helm chart | `oci://ghcr.io/cjblackout/helm-charts/kubeadp`, version `2026.12.1` | `kubeadp-chart-2026.12.1.tgz` |
| kubeadp-cli binaries | - | `kubeadp-cli-linux-amd64`, `kubeadp-cli-linux-arm64` |
| Checksums of all files | - | `SHA256SUMS` |
| Git tag | `2026.12.1` | source archives |

**Rule:** a release is complete only when every file of this table is attached to the GitHub Release. The `release` job keeps the release a draft until then and fails when a file is missing.

The image files are OCI archives with all platforms and the original digests. Use without access to `ghcr.io`:

```bash
sha256sum -c --ignore-missing SHA256SUMS
skopeo copy --all oci-archive:kubeadp-image-2026.12.1.tar docker://registry.example.com/kubeadp:2026.12.1
skopeo copy --all oci-archive:kubeadp-agent-image-2026.12.1.tar docker://registry.example.com/kubeadp-agent:2026.12.1
helm install kubeadp kubeadp-chart-2026.12.1.tgz --namespace kubeadp-system --create-namespace
```

The text of the GitHub Release is the table of the artifacts followed by `docs/releases/<version>.md`: write that file (upgrade steps, breaking changes, new features) before the release.

## Versioning Convention

kubeadp uses calendar versioning (`YYYY.M.N`) computed automatically by CI (`.github/workflows/build.yaml`) on every push to `main` (and `workflow_dispatch`):

- **Git tag**: `YYYY.M.N` (e.g., `2026.12.1`, `2027.1.1`, no `v` prefix) — current UTC year and unpadded month plus an unpadded sequence within the month. CI creates the tag itself; no manual tagging.
- **Image tag**: Same as git tag (e.g., `2026.12.1`).
- **Go binary version**: Same as git tag when built by CI (`VERSION=YYYY.M.N`); `dev` for local builds (`VERSION ?= dev` in `Makefile`).
- **kubeadp-cli binary version**: Same as git tag when built by CI (the `KUBEADP_VERSION` build arg, passed by the `cli` job in `.github/workflows/build.yaml`); `dev` for local builds. See [kubeadp-cli Binary Versioning](#kubeadp-cli-binary-versioning).
- **Helm chart version**: Same as git tag (`YYYY.M.N`, e.g., `2026.12.1`, `2027.1.1`), valid strict SemVer 2.0.0 because both month and sequence are unpadded (no leading zeros).
- **Helm chart appVersion**: Same as git tag (quoted string, e.g., `"2026.12.1"`), used to resolve default image tags.
- **Pull request builds**: Images are tagged `pr-<number>-<shortsha>` and the chart version is `YYYY.M.0-pr.<number>.<run_number>` (packaged as a build artifact only, never pushed or git-tagged).

### How CI Computes the Sequence

1. Take the current UTC year and unpadded month (`date -u +%Y.%-m`, e.g., `2026.12` or `2027.1`).
2. List remote git tags matching `^YYYY\.M\.[0-9]+$`.
3. Take the highest `N` plus `1`, or `1` if none exist yet for the month.
4. Format `V` (and `semver`) as `YYYY.M.N` (unpadded, e.g., `2026.12.1`, `2027.1.1`).
5. When the newest file in `docs/releases/` names a version without a git tag, that version is used instead. A hotfix keeps its number that way when the month changes.

### kubeadp-agent Image Versioning

The kubeadp-agent daemon image (`agent.image` in `charts/kubeadp/values.yaml`, with `FallbackKubeadpImage` in `internal/controller/pod_builder.go`) is versioned **separately** by `.github/workflows/build-kubeadp-agent.yml` as `YYYY.MM.<X>`:

- Pull request builds do not create a git tag; their image is tagged `pr-<number>-<shortsha>` (matching `.github/workflows/build.yaml`) so commits never overwrite each other on a stuck `rc1` tag.
- A push to `main` (of `src/kubeadp-agent/` or `docker/kubeadp-agent/`) computes the next stable `YYYY.MM.<X>` for the month, pushes the image, and git-tags it `kubeadp-agent-<version>`.
- Released versions are pinned by digest: to ship a new agent image as the bundled default, bump `agent.image.digest` in `charts/kubeadp/values.yaml` and `FallbackKubeadpImage` in `internal/controller/pod_builder.go` to the digest of the **release** build (never a pull request build).
- **Release check**: before the chart is pushed and the release is tagged, the `chart` job of `.github/workflows/build.yaml` refuses the release unless `values.yaml` and `FallbackKubeadpImage` name the same image, that image is a tagged release build whose `kubeadp-agent` and `kubeadp-cli` report the same version, and the agent program has not changed since. A push to `main` that changes the agent therefore only builds the new agent image; the push that pins it makes the release.

### kubeadp-cli Binary Versioning

The `kubeadp-cli` binary (the unified worker/cluster-plane CLI, cargo bin `kubeadp-cli` in `src/kubeadp-agent`, feature `cli`) is versioned with the calendar release:

- **Release assets**: On push to `main`, the `cli` job in `.github/workflows/build.yaml` builds the binary natively for `linux/amd64` and `linux/arm64` with the calendar version baked in, and the `release` job attaches `kubeadp-cli-linux-amd64`, `kubeadp-cli-linux-arm64` and a `SHA256SUMS` file as assets to the GitHub Release named after the computed version (the `tag` job creates the tag the release points at). The `release` job is idempotent: a re-run reuses the existing release and replaces its previous assets.
- **PR builds**: the same job runs, but the binaries are kept only as build artifacts (`kubeadp-cli-amd64`/`kubeadp-cli-arm64`); no GitHub Release is created.
- **`--version`**: `kubeadp-cli --version` prints the calendar version baked in from the `KUBEADP_VERSION` environment variable at compile time (`dev` when unset). Release builds and the kubeadp-agent image pass the computed version.
- **kubeadp-agent image**: the binary is installed on `PATH` next to `kubeadp-agent` in the kubeadp-agent image (`docker/kubeadp-agent/Dockerfile`), and `docker/kubeadp-agent/smoke-test.sh` checks it; the image build passes the calendar version as the `KUBEADP_VERSION` build arg.
- **Install**: download the two platform binaries (or a single one) from the release assets, verify with `sha256sum -c --ignore-missing SHA256SUMS`, and install on `PATH`.

## Release Steps

Releases are automated on push to `main` via `.github/workflows/build.yaml`. No `VERSION` file or manual `Chart.yaml` version bump is required — CI computes the version, builds and pushes the images, packages and pushes the Helm chart (rewriting `Chart.yaml` version/appVersion in the build workspace only), and creates the git tag.

### Step 1: Verify Locally

Run the following commands to ensure everything is correct:

```bash
# Verify generated code is up to date
make verify

# Run all test levels
make test
make integration-test

# Run lint and fix ALL issues before proceeding
make lint

# Verify version command works
go run -ldflags "-X main.Version=NEW_VERSION" ./cmd/kubeadp version
# Expected output: kubeadp version dev (or 2026.12.1 in CI)

# Verify Helm chart renders correct image tags
helm template kubeadp charts/kubeadp | grep 'image:'
# Expected: ghcr.io/cjblackout/kubeadp:dev (or 2026.12.1 in CI)
```

> **IMPORTANT**: `make lint` must report **0 issues** before merging the release PR. The lint version is auto-detected from Go version (see `ci/lint/run-lint.sh`), so upgrading Go may surface new lint findings. Fix all issues on the release branch before creating the PR.

### Step 2: Create PR, and Merge to `main`

```bash
git push origin release/NEW_VERSION
gh pr create --title "chore: release NEW_VERSION" --body "..."
```

Wait for all CI checks to pass, then merge:

```bash
# Poll until checks pass (or fail)
gh pr checks <PR_NUMBER> --watch

# If all checks pass, merge immediately
gh pr merge <PR_NUMBER> --merge --delete-branch
```

> **IMPORTANT (for AI assistants)**: This step is fully automated. Do NOT stop to ask the user for merge approval. If CI checks pass, merge the PR and proceed to Step 3. Only escalate to the user if CI checks fail.

### Step 3: What the Build Workflow Does

Merging to `main` triggers `.github/workflows/build.yaml`, which runs these jobs in order:

1. `version` — computes the calendar version from remote tags (see above).
2. `operator` — builds the UI and the multi-arch controller image, pushed as `ghcr.io/cjblackout/kubeadp:YYYY.M.N`.
3. `cli` — builds the `kubeadp-cli` binary for `linux/amd64` and `linux/arm64` with the calendar version baked in (every run: release and PR); kept as build artifacts.
4. `chart` — rewrites `charts/kubeadp/Chart.yaml` version/appVersion to the computed version in the build workspace, packages and pushes the chart to `oci://ghcr.io/cjblackout/helm-charts`.
5. `tag` — creates the git tag `YYYY.M.N` on the released commit via the GitHub API (idempotent: an existing tag answers HTTP 422 and is not an error).
6. `release` — copies both images by digest into OCI archives, adds the chart and the `kubeadp-cli` binaries, writes `SHA256SUMS`, attaches all files to a draft of the GitHub Release `YYYY.M.N`, checks that none is missing and publishes it (idempotent: a re-run replaces the files).

Pull request runs of the same workflow build the images under `pr-<number>-<shortsha>` tags and package the chart as an artifact only, keep the `kubeadp-cli` binaries as build artifacts and collect the release files without publishing them — they never push a release tag, never push the chart, never create a GitHub Release, and never move a mutable image tag such as `:latest`.

### Step 4: Monitor the Build Workflow

Wait for the build workflow to complete:

```bash
gh run list --workflow=build --limit=1
gh run watch <RUN_ID>
```

> **IMPORTANT (for AI assistants)**: Monitor the workflow automatically. If all jobs pass, proceed to Step 5. Only escalate to the user if any job fails.
>
> **IMPORTANT (for AI assistants)**: Use a **minimum 30-minute polling interval** when monitoring long-running workflows. Frequent polling (e.g., every 1-5 minutes) wastes conversation context without meaningful progress. A single workflow run typically takes 20-40 minutes; polling every 30 minutes is sufficient. If the workflow is still running after the first check, wait another 30 minutes before checking again.

### Step 5: Verify Published Artifacts

```bash
# Verify container images
docker pull ghcr.io/cjblackout/kubeadp:NEW_VERSION
docker run --rm ghcr.io/cjblackout/kubeadp:NEW_VERSION version
# Expected output: kubeadp version NEW_VERSION

# Verify Helm chart (download to .output to avoid polluting the project directory)
helm pull oci://ghcr.io/cjblackout/helm-charts/kubeadp --version NEW_VERSION --destination .output

# Test Helm install (dry-run)
helm install kubeadp oci://ghcr.io/cjblackout/helm-charts/kubeadp \
  --version NEW_VERSION \
  --namespace kubeadp-system \
  --create-namespace \
  --dry-run

# Verify that every file is attached
gh release view NEW_VERSION --json assets --jq '.assets[].name'
# Expected: SHA256SUMS, kubeadp-agent-image-NEW_VERSION.tar, kubeadp-chart-NEW_VERSION.tgz,
# kubeadp-cli-linux-amd64, kubeadp-cli-linux-arm64, kubeadp-image-NEW_VERSION.tar

# Verify the kubeadp-cli release assets (download to .output to avoid
# polluting the project directory)
cd .output
curl -fsSL -O "https://github.com/cjblackout/kubeadp/releases/download/NEW_VERSION/kubeadp-cli-linux-amd64"
curl -fsSL -O "https://github.com/cjblackout/kubeadp/releases/download/NEW_VERSION/SHA256SUMS"
# Expected: kubeadp-cli-linux-amd64: OK
grep "kubeadp-cli-linux-amd64" SHA256SUMS | sha256sum -c -
# Expected output: kubeadp-cli NEW_VERSION
chmod +x kubeadp-cli-linux-amd64 && ./kubeadp-cli-linux-amd64 --version
cd ..
```

### Step 6: Releasing a New kubeadp-agent Image

The bundled agent image is released by its own pipeline, independent of the operator release:

1. Merge the kubeadp-agent changes (`src/kubeadp-agent/`, `docker/kubeadp-agent/`) to `main`. `.github/workflows/build-kubeadp-agent.yml` builds, smoke-tests and pushes `ghcr.io/cjblackout/kubeadp-agent:YYYY.MM.<X>` and git-tags `kubeadp-agent-YYYY.MM.<X>`.
2. To make the new image the default for Agent Deployments, pin its digest in `agent.image.digest` in `charts/kubeadp/values.yaml` and in `FallbackKubeadpImage` in `internal/controller/pod_builder.go`, and ship it with the next operator release (see [kubeadp-agent Image Versioning](#kubeadp-agent-image-versioning)).

## Troubleshooting

### Image build fails

Check the workflow logs. Common causes:
- `GITHUB_TOKEN` permissions issue (ensure `packages: write` is set)
- Docker buildx platform issues

### Helm chart push fails

Ensure the Helm OCI registry login is working:
```bash
echo "$GITHUB_TOKEN" | helm registry login ghcr.io -u $GITHUB_ACTOR --password-stdin
```

### Tag creation fails

The `tag` job treats HTTP 201 (created) and 422 (already exists) as success. Any other failure (permissions, API errors) is logged in the job output; fix the cause and re-run the workflow.

## Key Files

| File | Purpose |
|------|---------|
| `Makefile` | `VERSION ?=` default, build targets with ldflags |
| `charts/kubeadp/Chart.yaml` | Helm chart `version` and `appVersion` (rewritten by CI in the build workspace) |
| `cmd/kubeadp/main.go` | `Version`, `GitCommit`, `BuildDate` variables (set via ldflags) |
| `Dockerfile` | `ARG VERSION` passed to Go ldflags at build time |
| `.github/workflows/build.yaml` | Automated release on push to `main`: images, kubeadp-cli assets, chart, git tag, GitHub Release |
| `.github/workflows/build-kubeadp-agent.yml` | kubeadp-agent image pipeline (`YYYY.MM.<X>`, tags `kubeadp-agent-<version>`) |
| `src/kubeadp-agent/src/cli/kubeadp_cli.rs` | `kubeadp-cli` parser; version from the `KUBEADP_VERSION` build-time env var (`dev` otherwise) |
| `docker/kubeadp-agent/Dockerfile` | kubeadp-agent image: builds `kubeadp-cli` (`KUBEADP_VERSION` build arg) next to `kubeadp-agent` |
| `internal/controller/pod_builder.go` | `DefaultKubeadpImage` (bundled agent image default) |

## CRD Change Reminder

> **IMPORTANT FOR AI ASSISTANTS**: When a release includes **any** CRD changes (added/removed/modified fields in `api/v1alpha1/`), you **must**:
> 1. Mention this prominently in the release notes under "Breaking Changes" or "New Features"
> 2. Remind the user that `helm upgrade` does **not** update CRDs automatically
> 3. Point the user to the [Upgrade SOP](upgrading.md) for manual CRD update instructions
> 4. Update the "Version History with CRD Changes" table in `docs/upgrading.md`

## Notes

- `DefaultKubeadpImage` (`internal/controller/pod_builder.go`) is pinned to an immutable kubeadp-agent image (a digest of the agent build that was tested with the operator) and is bumped deliberately when a new agent image is adopted (see Step 6).
- `DefaultOperatorImage` and `DefaultKubeadpImage` stay as `:latest`. Users who want pinned versions configure them via `KubeadpConfig.spec.systemImage` (operator) or explicit Agent images. For local-dev (Kind), the Makefile sets `systemImage` to `:dev` via Helm to avoid `PullAlways`.
- No "development version" reset is needed after a release. The Go code defaults to `Version = "dev"` for untagged builds.
- No mutable tag is ever moved: the workflows never push `:latest` or `:stable`; every image carries its calendar version tag.
