#!/usr/bin/env bash
set -euo pipefail

CHART_DIR="$(cd "$(dirname "$0")/../../charts/kubeadp" && pwd)"

default_out="$(helm template test "$CHART_DIR")"
grep -q -- '--default-agent-image-pull-policy=IfNotPresent' <<<"$default_out" || {
  echo "FAIL: default render missing --default-agent-image-pull-policy=IfNotPresent" >&2
  exit 1
}

always_out="$(helm template test "$CHART_DIR" --set agent.image.pullPolicy=Always)"
grep -q -- '--default-agent-image-pull-policy=Always' <<<"$always_out" || {
  echo "FAIL: Always render missing --default-agent-image-pull-policy=Always" >&2
  exit 1
}

never_out="$(helm template test "$CHART_DIR" --set agent.image.pullPolicy=Never)"
grep -q -- '--default-agent-image-pull-policy=Never' <<<"$never_out" || {
  echo "FAIL: Never render missing --default-agent-image-pull-policy=Never" >&2
  exit 1
}

echo "PASS: agent.image.pullPolicy propagated to controller deployment"
