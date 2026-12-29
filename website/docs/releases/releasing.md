---
title: Releasing
description: "Cut a kubeadp release, verify published container images and Helm charts, and check release assets."
---

# Releasing

Releases are built and published from `main` using calendar versioning (`YYYY.MM.N`, for example `2026.12.2`). Each release publishes the `kubeadp` operator/server image, the `kubeadp-agent` image, the OCI Helm chart (`oci://ghcr.io/cjblackout/helm-charts/kubeadp`), `kubeadp-cli` binaries, and checksums.

## Prerequisites

- Write access to `main` and a clean working tree.
- Green CI checks on the pull request before merging.
- `helm`, `kubectl`, and `gh` installed locally for post-release verification.

## Release steps

1. Run local generation and checks before opening the release pull request:

   ```bash
   make generate manifests
   make test
   make lint
   helm template kubeadp ./charts/kubeadp | grep "image:"
   ```

   You see generated files clean, tests passing, no lint errors, and image tags matching the chart `appVersion`.

2. Merge the pull request into `main` once all required checks pass.
3. Monitor the release build workflow until it completes:

   ```bash
   gh run list --workflow=release.yml --limit 5
   gh run watch <run-id>
   ```

   The workflow finishes with conclusion `success`.

4. Verify published artifacts:

   ```bash
   helm show crds oci://ghcr.io/cjblackout/helm-charts/kubeadp --version <NEW_VERSION> > /dev/null
   gh release view <NEW_VERSION> --json assets --jq '.assets[].name'
   ```

   The release assets include `SHA256SUMS`, `kubeadp-chart-<NEW_VERSION>.tgz`, `kubeadp-image-<NEW_VERSION>.tar`, `kubeadp-agent-image-<NEW_VERSION>.tar`, `kubeadp-cli-linux-amd64`, and `kubeadp-cli-linux-arm64`.

5. Confirm the CLI checksum and version after downloading into a temporary directory:

   ```bash
   sha256sum -c SHA256SUMS --ignore-missing
   ./kubeadp-cli version
   ```

   You see `OK` for the downloaded binary and the expected version string.

## Versioning notes

- `kubeadp` and the Helm chart use calendar version `YYYY.MM.N`; CI computes the sequence number automatically.
- `kubeadp-agent` images are pinned by digest in `charts/kubeadp/values.yaml` under `agent.image.digest`.
- Whenever CRDs change, regenerate both `charts/kubeadp/crds/` and `deploy/crds/` before merging.

## Related pages

- [Install kubeadp](../operator-guide/install.md)
- [Upgrade kubeadp](../operator-guide/upgrade.md)
