# Release SOP (Standard Operating Procedure)

This document describes how to release a new version of kubeadp. It is designed to be followed step-by-step by either a human or an AI agent.

## Overview

A kubeadp release produces the following artifacts:

| Artifact | Registry | Example |
|----------|----------|---------|
| Controller image | `ghcr.io/cjblackout/kubeadp` | `:2026.12.1` |
| kubeadp-agent server image | `ghcr.io/cjblackout/kubeadp-agent` | `:2026.12.4` |
| Agent Devbox image | `ghcr.io/cjblackout/kubeadp-devbox` | `:2026.12.1` |
| Helm chart | `oci://ghcr.io/cjblackout/helm-charts/kubeadp` | `2026.12.1` |
| GitHub Release | github.com/cjblackout/kubeadp/releases | `2026.12.1` |

All container images are built for `linux/amd64` and `linux/arm64`.

## Versioning Convention

kubeadp uses calendar versioning (`YYYY.M.N`) computed automatically by CI (`.github/workflows/build.yaml`) on every push to `main` (and `workflow_dispatch`):

- **Git tag**: `YYYY.M.N` (e.g., `2026.12.1`, `2027.1.1`, no `v` prefix) — current UTC year and unpadded month plus an unpadded sequence within the month.
- **Image tag**: Same as git tag (e.g., `2026.12.1`).
- **Go binary version**: Same as git tag when built by CI (`VERSION=YYYY.M.N`); `dev` for local builds (`VERSION ?= dev` in `Makefile`).
- **Helm chart version**: Same as git tag (`YYYY.M.N`, e.g., `2026.12.1`, `2027.1.1`), valid strict SemVer 2.0.0 because both month and sequence are unpadded (no leading zeros).
- **Helm chart appVersion**: Same as git tag (quoted string, e.g., `"2026.12.1"`), used to resolve default image tags.
- **Pull request builds**: Images are tagged `pr-<number>-<shortsha>` and the chart version is `YYYY.M.0-pr.<number>.<run_number>` (packaged as a build artifact only, never pushed or git-tagged).

### How CI Computes the Sequence

1. Take the current UTC year and unpadded month (`date -u +%Y.%-m`, e.g., `2026.12` or `2027.1`).
2. List remote git tags matching `^YYYY\.M\.[0-9]+$`.
3. Take the highest `N` plus `1`, or `1` if none exist yet for the month.
4. Format `V` (and `semver`) as `YYYY.M.N` (unpadded, e.g., `2026.12.1`, `2027.1.1`).

## Release Steps

Releases are automated on push to `main` via `.github/workflows/build.yaml`. No `VERSION` file or manual `Chart.yaml` version bump is required — CI computes the version, builds and pushes the images, packages and pushes the Helm chart, and creates the git tag.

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

> **IMPORTANT**: `make lint` must report **0 issues** before proceeding to Step 4. The lint version is auto-detected from Go version (see `ci/lint/run-lint.sh`), so upgrading Go may surface new lint findings. Fix all issues on the release branch before creating the PR.

### Step 4: Commit, Create PR, and Merge

```bash
git add Makefile agents/Makefile charts/kubeadp/Chart.yaml AGENTS.md
git commit -s -m "chore: prepare NEW_VERSION release

- Update VERSION to NEW_VERSION in Makefile and agents/Makefile
- Update Chart.yaml version and appVersion to match NEW_VERSION
- Update AGENTS.md project status version"

git push origin release/NEW_VERSION
```

Create a PR targeting `main`:

```bash
gh pr create --title "chore: release NEW_VERSION" --body "..."
```

Wait for all CI checks to pass, then merge:

```bash
# Poll until checks pass (or fail)
gh pr checks <PR_NUMBER> --watch

# If all checks pass, merge immediately
gh pr merge <PR_NUMBER> --merge --delete-branch
```

> **IMPORTANT (for AI assistants)**: This step is fully automated. Do NOT stop to ask the user for merge approval. If CI checks pass, merge the PR and proceed to Step 5. Only escalate to the user if CI checks fail.

### Step 5: Tag and Push

After the PR is merged:

```bash
git checkout main
git pull origin main
git tag -a NEW_VERSION -m "Release NEW_VERSION"
git push origin NEW_VERSION
```

This triggers the `.github/workflows/release.yaml` workflow, which:
1. Verifies `Chart.yaml` appVersion matches the tag
2. Runs all tests (unit, integration, e2e)
3. Builds and pushes all container images (multi-arch)
4. Packages and pushes the Helm chart to OCI registry
5. Creates a GitHub Release with auto-generated release notes

### Step 6: Monitor the Release Workflow

Wait for the Release workflow to complete:

```bash
# Get the workflow run triggered by the tag
gh run list --workflow=release.yaml --limit=1
gh run watch <RUN_ID>
```

> **IMPORTANT (for AI assistants)**: Monitor the workflow automatically. If all jobs pass, proceed to Step 7. Only escalate to the user if any job fails.
>
> **IMPORTANT (for AI assistants)**: Use a **minimum 30-minute polling interval** when monitoring long-running workflows. Frequent polling (e.g., every 1-5 minutes) wastes conversation context without meaningful progress. A single workflow run typically takes 20-40 minutes; polling every 30 minutes is sufficient. If the workflow is still running after the first check, wait another 30 minutes before checking again.

Expected jobs:

- `verify-versions`
- `unit-test`, `integration-test`, `e2e-test`
- `build-kubeadp`
- `build-agent-devbox`
- `push-helm-chart`
- `github-release`

### Step 7: Verify Published Artifacts

```bash
# Verify container images
docker pull ghcr.io/cjblackout/kubeadp:NEW_VERSION
docker run --rm ghcr.io/cjblackout/kubeadp:NEW_VERSION version
# Expected output: kubeadp version NEW_VERSION

# Verify Helm chart (download to .output to avoid polluting the project directory)
# Note: Helm chart version uses bare number without v prefix (e.g., 0.2.0)
helm pull oci://ghcr.io/cjblackout/helm-charts/kubeadp --version NEW_VERSION_BARE --destination .output

# Test Helm install (dry-run)
helm install kubeadp oci://ghcr.io/cjblackout/helm-charts/kubeadp \
  --version NEW_VERSION_BARE \
  --namespace kubeadp-system \
  --create-namespace \
  --dry-run
```

### Step 8: Update GitHub Release Notes

Update the GitHub Release notes using the `gh` CLI. The release notes **must** follow this standard format:

```bash
gh release edit NEW_VERSION --notes "$(cat <<'EOF'
## Highlights

<1-2 sentence summary of the most important changes in this release.>

## Breaking Changes

- **<Change title>** (#PR): <Description of what changed and migration guidance.>

## New Features

- **<Feature title>** (#PR): <Brief description.>

## Bug Fixes

- **<Fix title>** (#PR): <Brief description.>

## Refactoring

- <Description> (#PR)

## Dependencies

- <Description> (#PR)

## Installation

\```bash
# Helm install
helm install kubeadp oci://ghcr.io/cjblackout/helm-charts/kubeadp \
  --version NEW_VERSION_BARE \
  --namespace kubeadp-system \
  --create-namespace

# Or upgrade
helm upgrade kubeadp oci://ghcr.io/cjblackout/helm-charts/kubeadp \
  --version NEW_VERSION_BARE \
  --namespace kubeadp-system
\```

## All Changes

<Keep the auto-generated changelog from GitHub Actions as-is.>

**Full Changelog**: https://github.com/cjblackout/kubeadp/compare/PREV_VERSION...NEW_VERSION
EOF
)"
```

**Format guidelines:**
- Omit any section that has no entries (e.g., skip "Bug Fixes" if there are none)
- "Breaking Changes" section is required whenever there are incompatible API changes
- "All Changes" section preserves the auto-generated PR list from GitHub Actions
- "Installation" section always includes both fresh install and upgrade commands

## Troubleshooting

### Release workflow fails at `verify-versions`

The `Chart.yaml` `appVersion` does not match the git tag. Ensure `appVersion` is set to the tag value (e.g., `v0.1.0`). You need to fix it, merge, delete the tag, and re-tag.

```bash
git tag -d NEW_VERSION
git push origin :refs/tags/NEW_VERSION
# Fix Chart.yaml, commit, merge, then re-tag
```

### Image build fails

Check the workflow logs. Common causes:
- `GITHUB_TOKEN` permissions issue (ensure `packages: write` is set)
- Docker buildx platform issues

### Helm chart push fails

Ensure the Helm OCI registry login is working:
```bash
echo "$GITHUB_TOKEN" | helm registry login ghcr.io -u $GITHUB_ACTOR --password-stdin
```

## Key Files

| File | Purpose |
|------|---------|
| `Makefile` | `VERSION ?=` default, build targets with ldflags |
| `agents/Makefile` | Agent image `VERSION ?=` default |
| `charts/kubeadp/Chart.yaml` | Helm chart `version` and `appVersion` |
| `cmd/kubeadp/main.go` | `Version`, `GitCommit`, `BuildDate` variables (set via ldflags) |
| `Dockerfile` | `ARG VERSION` passed to Go ldflags at build time |
| `.github/workflows/release.yaml` | Release workflow triggered by `v*` tags |
| `ui/package.json` | UI version (auto-synced by `make ui-build`) |
| `AGENTS.md` | Project status version |

## CRD Change Reminder

> **IMPORTANT FOR AI ASSISTANTS**: When a release includes **any** CRD changes (added/removed/modified fields in `api/v1alpha1/`), you **must**:
> 1. Mention this prominently in the release notes under "Breaking Changes" or "New Features"
> 2. Remind the user that `helm upgrade` does **not** update CRDs automatically
> 3. Point the user to the [Upgrade SOP](upgrading.md) for manual CRD update instructions
> 4. Update the "Version History with CRD Changes" table in `docs/upgrading.md`

## Notes

- The `DefaultOperatorImage` in `internal/controller/pod_builder.go` stays as `:latest` intentionally. Users who want pinned versions configure it via `KubeadpConfig.spec.systemImage`. For local-dev (Kind), the Makefile sets `systemImage` to `:dev` via Helm to avoid `PullAlways`.
- Agent image defaults (`DefaultAgentImage`, `DefaultExecutorImage`) also stay as `:latest`. Production users set explicit images in Agent CRDs.
- No "development version" reset is needed after a release. The Go code defaults to `Version = "dev"` for untagged builds.
- The `:latest` tag is also updated on every release, keeping it in sync with the most recent version.
