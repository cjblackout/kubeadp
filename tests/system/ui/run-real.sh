#!/usr/bin/env bash
# run-real.sh — produce the J1 fixture against a real cluster, run the UI suite
# inside an in-cluster Playwright pod (default) or locally (--local), and tear
# down on exit.

set -euo pipefail

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
RUNNER_DIR="$(cd "$DIR/../runner" && pwd)"

LOCAL_MODE=0
PASS_ARGS=()
for arg in "$@"; do
  case "$arg" in
    --local) LOCAL_MODE=1 ;;
    *) PASS_ARGS+=("$arg") ;;
  esac
done

: "${KUBECONFIG:?KUBECONFIG is required}"
: "${KUBEADP_API_BASE:?KUBEADP_API_BASE is required}"
: "${KUBEADP_API_TOKEN:?KUBEADP_API_TOKEN is required}"
: "${KUBEADP_AGENT_IMAGE:?KUBEADP_AGENT_IMAGE is required}"
: "${KUBEADP_EXECUTOR_IMAGE:?KUBEADP_EXECUTOR_IMAGE is required}"

export TEST_NAMESPACE="${TEST_NAMESPACE:-kubeadp-ui-test}"
export FIXTURE_FILE="${FIXTURE_FILE:-/tmp/j1-fixture-${TEST_NAMESPACE}.json}"
export KUBEADP_SERVER_NAMESPACE="${KUBEADP_SERVER_NAMESPACE:-kubeadp-system}"
export KUBEADP_SERVER_SERVICE="${KUBEADP_SERVER_SERVICE:-kubeadp-server}"
export KUBEADP_SERVER_PORT="${KUBEADP_SERVER_PORT:-2746}"

POD_NAME="kubeadp-ui-runner-pod"
REPORT_DIR="${REPORT_DIR:-$DIR/test-results-real}"

cleanup() {
  set +e
  if [ "$LOCAL_MODE" -eq 0 ]; then
    if ! kubectl -n "$TEST_NAMESPACE" delete pod "$POD_NAME" --ignore-not-found >/dev/null 2>&1; then
      echo "warning: failed to delete pod $POD_NAME" >&2
    fi
  fi
  if ! python3 "$RUNNER_DIR/ui_fixture.py" --namespace "$TEST_NAMESPACE" --teardown >/dev/null 2>&1; then
    echo "warning: teardown of namespace $TEST_NAMESPACE failed" >&2
  fi
}
trap cleanup EXIT

python3 "$RUNNER_DIR/ui_fixture.py" \
  --namespace "$TEST_NAMESPACE" \
  --output "$FIXTURE_FILE"

if [ "$LOCAL_MODE" -eq 1 ]; then
  export KUBADP_SERVER_URL="${KUBADP_SERVER_URL:-$KUBEADP_API_BASE}"
  export BASE_URL="${BASE_URL:-$KUBADP_SERVER_URL}"
  export TOKEN="${TOKEN:-$KUBEADP_API_TOKEN}"
  export J1_RESTORE_CMD="python3 '$RUNNER_DIR/ui_fixture.py' --namespace '$TEST_NAMESPACE' --output '$FIXTURE_FILE' --restore"
  exec bash "$DIR/run.sh" "${PASS_ARGS[@]}"
fi

# ---- In-cluster pod mode ----
kubectl -n "$TEST_NAMESPACE" apply -f "$DIR/manifests/ui-runner-rbac.yaml" >/dev/null

# Upload tests/system/ui as chunked ConfigMaps (<= 28000 bytes each) + fixture
CM_NAMES="$(python3 - "$DIR" "$TEST_NAMESPACE" "$FIXTURE_FILE" <<'PY'
import base64, json, os, subprocess, sys, time
from pathlib import Path

def apply(obj):
    # a ConfigMap upload can lose its connection to the API server: try again
    for attempt in range(1, 6):
        try:
            subprocess.run(["kubectl", "apply", "--server-side", "--force-conflicts", "-f", "-"],
                           input=json.dumps(obj).encode("utf-8"), check=True,
                           stdout=subprocess.DEVNULL, timeout=90)
            return
        except (subprocess.CalledProcessError, subprocess.TimeoutExpired):
            if attempt == 5:
                raise
            time.sleep(5 * attempt)

ui_dir = Path(sys.argv[1])
ns = sys.argv[2]
fixture_file = Path(sys.argv[3])

files = []
for p in sorted(ui_dir.rglob("*")):
    if not p.is_file():
        continue
    rel = p.relative_to(ui_dir).as_posix()
    if rel.startswith(("node_modules/", "test-results/", "test-results-real/", ".git/")):
        continue
    files.append((rel, p.read_bytes()))

chunks = []
cur = {}
cur_size = 0
for rel, data in files:
    b64 = base64.b64encode(data).decode("ascii")
    entry_size = len(rel) + len(b64) + 32
    if cur and cur_size + entry_size > 28000:
        chunks.append(cur)
        cur = {}
        cur_size = 0
    cur[rel] = b64
    cur_size += entry_size
if cur:
    chunks.append(cur)

cm_names = []
for idx, chunk in enumerate(chunks):
    name = f"ui-suite-{idx}"
    cm = {
        "apiVersion": "v1",
        "kind": "ConfigMap",
        "metadata": {"name": name, "namespace": ns},
        "binaryData": chunk,
    }
    apply(cm)
    cm_names.append(name)

fx_cm = {
    "apiVersion": "v1",
    "kind": "ConfigMap",
    "metadata": {"name": "ui-fixture-manifest", "namespace": ns},
    "data": {"j1.json": fixture_file.read_text(encoding="utf-8")},
}
apply(fx_cm)
print(" ".join(cm_names))
PY
)"

SERVER_URL="http://${KUBEADP_SERVER_SERVICE}.${KUBEADP_SERVER_NAMESPACE}.svc.cluster.local:${KUBEADP_SERVER_PORT}"

# Build and apply the runner pod
python3 - "$TEST_NAMESPACE" "$POD_NAME" "$SERVER_URL" "$KUBEADP_API_TOKEN" "$CM_NAMES" <<'PY' | kubectl apply -f - >/dev/null
import json, sys

ns, pod_name, server_url, token, cm_names_str = sys.argv[1:6]
cm_names = cm_names_str.split()

volumes = [
    {"name": "shared-bin", "emptyDir": {}},
    {"name": "work", "emptyDir": {}},
    {"name": "fixture", "configMap": {"name": "ui-fixture-manifest"}},
]
mounts = [
    {"name": "shared-bin", "mountPath": "/shared/bin"},
    {"name": "work", "mountPath": "/work"},
    {"name": "fixture", "mountPath": "/work/fixture"},
]
copy_cmds = ["cp -a /work/fixture/j1.json /work/j1.json"]
for idx, name in enumerate(cm_names):
    vname = f"suite-{idx}"
    mpath = f"/suite-parts/{idx}"
    volumes.append({"name": vname, "configMap": {"name": name}})
    mounts.append({"name": vname, "mountPath": mpath})
    copy_cmds.append(f"cp -a {mpath}/. /work/ui/")

restore_cmd = (
    f"kubectl -n {ns} delete job.kubeadp.io j1-job --ignore-not-found && "
    f"kubectl -n {ns} apply -f /work/j1-job-restore.json && "
    f"kubectl -n {ns} wait --for=jsonpath='{{.status.phase}}'=Completed job.kubeadp.io/j1-job --timeout=180s"
)

pod_script = (
    "set -euo pipefail\n"
    "export PATH=/shared/bin:$PATH\n"
    "mkdir -p /work/ui\n"
    + "\n".join(copy_cmds)
    + "\n"
    f"kubectl -n {ns} get job.kubeadp.io j1-job -o json | "
    "node -e 'const fs=require(\"fs\");const j=JSON.parse(fs.readFileSync(0,\"utf8\"));"
    "delete j.status; delete j.metadata.resourceVersion; delete j.metadata.uid; "
    "delete j.metadata.creationTimestamp; delete j.metadata.generation; "
    "fs.writeFileSync(\"/work/j1-job-restore.json\", JSON.stringify(j));'\n"
    "cd /work/ui\n"
    "rc=0\n"
    "bash run.sh --cluster || rc=$?\n"
    "echo \"$rc\" > /work/done.rc\n"
    "for _ in $(seq 1 60); do\n"
    "  [ -f /work/collected ] && break\n"
    "  sleep 2\n"
    "done\n"
    "exit \"$rc\"\n"
)

pod = {
    "apiVersion": "v1",
    "kind": "Pod",
    "metadata": {"name": pod_name, "namespace": ns},
    "spec": {
        "restartPolicy": "Never",
        "serviceAccountName": "kubeadp-ui-runner",
        "initContainers": [
            {
                "name": "kubectl-init",
                "image": "bitnami/kubectl:latest",
                "command": ["sh", "-c", "cp /opt/bitnami/kubectl/bin/kubectl /shared/bin/kubectl"],
                "volumeMounts": [{"name": "shared-bin", "mountPath": "/shared/bin"}],
            }
        ],
        "containers": [
            {
                "name": "playwright",
                "image": "mcr.microsoft.com/playwright:v1.56.0-noble",
                "command": ["bash", "-c", pod_script],
                "env": [
                    {"name": "TEST_NAMESPACE", "value": ns},
                    {"name": "KUBADP_SERVER_URL", "value": server_url},
                    {"name": "BASE_URL", "value": server_url},
                    {"name": "TOKEN", "value": token},
                    {"name": "FIXTURE_FILE", "value": "/work/j1.json"},
                    {"name": "J1_RESTORE_CMD", "value": restore_cmd},
                ],
                "resources": {"requests": {"ephemeral-storage": "2Gi"}},
                "volumeMounts": mounts,
            }
        ],
        "volumes": volumes,
    },
}
print(json.dumps(pod))
PY

# Wait for suite completion marker (while container is still alive for kubectl cp)
rc=""
while true; do
  if rc="$(kubectl -n "$TEST_NAMESPACE" exec "$POD_NAME" -c playwright -- cat /work/done.rc 2>/dev/null)"; then
    break
  fi
  phase="$(kubectl -n "$TEST_NAMESPACE" get pod "$POD_NAME" -o jsonpath='{.status.phase}' 2>/dev/null || echo "")"
  if [ "$phase" = "Succeeded" ] || [ "$phase" = "Failed" ]; then
    break
  fi
  sleep 5
done

mkdir -p "$REPORT_DIR"
if [ -n "$rc" ]; then
  if ! kubectl -n "$TEST_NAMESPACE" cp "$POD_NAME:/work/ui/test-results" "$REPORT_DIR" -c playwright; then
    echo "warning: failed to copy test-results from pod $POD_NAME" >&2
  fi
  if ! kubectl -n "$TEST_NAMESPACE" exec "$POD_NAME" -c playwright -- touch /work/collected; then
    echo "warning: failed to signal collection complete to pod $POD_NAME" >&2
  fi
  while true; do
    phase="$(kubectl -n "$TEST_NAMESPACE" get pod "$POD_NAME" -o jsonpath='{.status.phase}' 2>/dev/null || echo "")"
    if [ "$phase" = "Succeeded" ] || [ "$phase" = "Failed" ]; then
      break
    fi
    sleep 2
  done
else
  rc="$(kubectl -n "$TEST_NAMESPACE" get pod "$POD_NAME" -o jsonpath='{.status.containerStatuses[0].state.terminated.exitCode}' 2>/dev/null || echo 1)"
fi

if ! kubectl -n "$TEST_NAMESPACE" logs "$POD_NAME" -c playwright; then
  echo "warning: failed to fetch logs from pod $POD_NAME" >&2
fi

exit "${rc:-1}"
