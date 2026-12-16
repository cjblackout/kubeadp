#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
CHART="${REPO_ROOT}/charts/kubeadp"

if ! command -v helm >/dev/null 2>&1; then
  echo "ERROR: helm not found on PATH" >&2
  exit 1
fi
if ! command -v yq >/dev/null 2>&1; then
  echo "ERROR: yq not found on PATH" >&2
  exit 1
fi

APP_VERSION="$(yq '.appVersion' "${CHART}/Chart.yaml")"
DEFAULT_DIGEST="$(yq '.agent.image.digest' "${CHART}/values.yaml")"
DEFAULT_AGENT_REPO="ghcr.io/cjblackout/kubeadp-agent"
DEFAULT_EXEC_REPO="ghcr.io/cjblackout/kubeadp-devbox"
DEFAULT_CTRL_REPO="ghcr.io/cjblackout/kubeadp"

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

render_ctrl_args() {
  helm template rel "$CHART" "$@" \
    | yq 'select(.kind == "Deployment" and .metadata.name == "rel-kubeadp-controller") | .spec.template.spec.containers[0].args[]'
}

assert_has_arg() {
  local label="$1"
  local args="$2"
  local expected="$3"
  if ! printf '%s\n' "$args" | grep -Fxq -- "$expected"; then
    echo "FAIL [${label}]: expected arg '${expected}'" >&2
    echo "Rendered args:" >&2
    printf '%s\n' "$args" >&2
    exit 1
  fi
  echo "PASS [${label}]: ${expected}"
}

# Scenario 1: Fresh install (default values.yaml)
args="$(render_ctrl_args)"
assert_has_arg "fresh-install" "$args" "--default-agent-image=${DEFAULT_AGENT_REPO}@${DEFAULT_DIGEST}"
assert_has_arg "fresh-install" "$args" "--default-executor-image=${DEFAULT_EXEC_REPO}:latest"

# Scenario 2: --set agent.image=null (missing agent.image map under --reuse-values)
args="$(render_ctrl_args --set agent.image=null)"
assert_has_arg "agent.image=null" "$args" "--default-agent-image=${DEFAULT_AGENT_REPO}:${APP_VERSION}"
assert_has_arg "agent.image=null" "$args" "--default-executor-image=${DEFAULT_EXEC_REPO}:latest"

# Scenario 3: --set agent=null (missing entire agent map under --reuse-values)
args="$(render_ctrl_args --set agent=null)"
assert_has_arg "agent=null" "$args" "--default-agent-image=${DEFAULT_AGENT_REPO}:${APP_VERSION}"
assert_has_arg "agent=null" "$args" "--default-executor-image=${DEFAULT_EXEC_REPO}:${APP_VERSION}"

# Scenario 4: Only agent.image.digest set (repository missing)
TEST_DIGEST="sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
args="$(render_ctrl_args --set agent.image.repository=null --set "agent.image.digest=${TEST_DIGEST}")"
assert_has_arg "digest-only" "$args" "--default-agent-image=${DEFAULT_AGENT_REPO}@${TEST_DIGEST}"

# Scenario 5: Digest wins over tag
TEST_DIGEST_2="sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
args="$(render_ctrl_args \
  --set agent.image.repository=ghcr.io/example/kubeadp-agent \
  --set agent.image.tag=1.2.3 \
  --set "agent.image.digest=${TEST_DIGEST_2}")"
assert_has_arg "digest-wins-over-tag" "$args" "--default-agent-image=ghcr.io/example/kubeadp-agent@${TEST_DIGEST_2}"

# Scenario 6: Neither digest nor tag set -> falls back to Chart.AppVersion
args="$(render_ctrl_args --set agent.image.digest= --set agent.image.tag=)"
assert_has_arg "empty-digest-and-tag" "$args" "--default-agent-image=${DEFAULT_AGENT_REPO}:${APP_VERSION}"

# Scenario 7: Legacy values file (only legacy keys; agent & image maps nulled to simulate --reuse-values)
cat >"${TMP_DIR}/legacy-values.yaml" <<'EOF'
controller:
  replicas: 1
  image: null
server:
  enabled: true
  image: null
agent: null
EOF
rendered="$(helm template rel "$CHART" -f "${TMP_DIR}/legacy-values.yaml")"
args="$(printf '%s\n' "$rendered" | yq 'select(.kind == "Deployment" and .metadata.name == "rel-kubeadp-controller") | .spec.template.spec.containers[0].args[]')"
assert_has_arg "legacy-values" "$args" "--default-agent-image=${DEFAULT_AGENT_REPO}:${APP_VERSION}"
assert_has_arg "legacy-values" "$args" "--default-executor-image=${DEFAULT_EXEC_REPO}:${APP_VERSION}"

ctrl_img="$(printf '%s\n' "$rendered" | yq 'select(.kind == "Deployment" and .metadata.name == "rel-kubeadp-controller") | .spec.template.spec.containers[0].image')"
ctrl_pp="$(printf '%s\n' "$rendered" | yq 'select(.kind == "Deployment" and .metadata.name == "rel-kubeadp-controller") | .spec.template.spec.containers[0].imagePullPolicy')"
if [[ "$ctrl_img" != "${DEFAULT_CTRL_REPO}:${APP_VERSION}" ]]; then
  echo "FAIL [legacy-values]: expected controller image '${DEFAULT_CTRL_REPO}:${APP_VERSION}', got '${ctrl_img}'" >&2
  exit 1
fi
if [[ "$ctrl_pp" != "IfNotPresent" ]]; then
  echo "FAIL [legacy-values]: expected controller imagePullPolicy 'IfNotPresent', got '${ctrl_pp}'" >&2
  exit 1
fi
echo "PASS [legacy-values]: controller image=${ctrl_img}, imagePullPolicy=${ctrl_pp}"

echo "ALL reuse-values chart tests passed."
