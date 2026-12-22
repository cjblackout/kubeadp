# Go Version Upgrade SOP

Standard Operating Procedure for upgrading the Go version used by kubeadp.

## Prerequisites

- Verify the target Go version is **stable** (not RC/beta):
  ```bash
  curl -s https://go.dev/dl/?mode=json | python3 -c "import json,sys; data=json.load(sys.stdin); [print(r['version'], 'stable' if r.get('stable') else 'unstable') for r in data[:5]]"
  ```
- Ensure the target version is installed locally (or `GOTOOLCHAIN=auto` is set so it downloads automatically).

## Files to Update

### 1. `go.mod` (project root)

Update the `go` directive:
```
go 1.XX.0
```

### 2. CI Workflows (`.github/workflows/`)

CI has no `setup-go` step or `GO_VERSION` variable — Go builds run inside the container images, so the root `Dockerfile` builder image (step 3) is the only Go version source for CI. No workflow changes are needed.

### 3. `Dockerfile` (project root)

Update the builder base image:
```dockerfile
FROM golang:1.XX-alpine AS builder
```

> **Note**: `docker/kubeadp-agent/Dockerfile` pins its own Go toolchain via `ARG GO_VERSION` (used inside the kubeadp-agent image, not for building kubeadp). Update it only if the kubeadp-agent toolchain should track the new Go version.

## Post-Update Steps

Run these commands **in order**:

```bash
# 1. Update dependencies and vendor
go mod tidy

# 2. Build
make build

# 3. Run unit tests
make test

# 4. Run integration tests
make integration-test

# 5. Verify generated code is up to date
make verify

# 6. Lint
make lint
```

## Common Issues

### envtest assets

The `Makefile` integration-test target auto-detects the Kubernetes version and `setup-envtest` from `go.mod` (`ci/envtest/ensure-envtest.sh`), so no manual pinning is needed after an upgrade. If asset download fails, re-run `make integration-test` (it fetches on demand).

### `GOTOOLCHAIN=local` in CI

CI has no `setup-go` step: Go compilation happens inside the root `Dockerfile` builder stage, which always uses the base image declared there. If `go.mod` specifies a newer version than the builder image provides, image builds fail.

**Fix**: Ensure the `Dockerfile` builder image (`golang:1.XX-alpine`) matches or exceeds the version in `go.mod`.

## Checklist

- [ ] `go.mod` — `go` directive updated
- [ ] `Dockerfile` — builder image updated
- [ ] `go mod tidy` — ran successfully
- [ ] `make build` — passed
- [ ] `make test` — passed
- [ ] `make integration-test` — passed
- [ ] `make verify` — passed

## History

| Date | From | To | Notes |
|------|------|----|-------|
| 2026-04-01 | Go 1.25 | Go 1.26 | `setup-envtest@latest` started requiring Go 1.26; Dockerfile already had `golang:1.26-alpine` |
