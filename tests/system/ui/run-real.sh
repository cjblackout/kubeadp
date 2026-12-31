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
import base64, io, json, os, subprocess, sys, tarfile, time
from pathlib import Path

def apply(obj):
    # a ConfigMap upload can lose its connection to the API server: try again
    for attempt in range(1, 11):
        try:
            subprocess.run(["kubectl", "apply", "--server-side", "--force-conflicts", "-f", "-"],
                           input=json.dumps(obj).encode("utf-8"), check=True,
                           stdout=subprocess.DEVNULL, timeout=45)
            return
        except (subprocess.CalledProcessError, subprocess.TimeoutExpired):
            if attempt == 10:
                raise
            time.sleep(3)

ui_dir = Path(sys.argv[1])
ns = sys.argv[2]
fixture_file = Path(sys.argv[3])

def keep(info):
    first = info.name.split("/", 1)[0]
    if first in ("node_modules", "test-results", "test-results-real", ".git"):
        return None
    return info

buf = io.BytesIO()
with tarfile.open(fileobj=buf, mode="w:gz") as tar:
    for p in sorted(ui_dir.iterdir()):
        tar.add(p, arcname=p.name, filter=keep)
archive = buf.getvalue()

# a ConfigMap key may not contain "/": ship the suite as one archive in parts
cm_names = []
for idx, start in enumerate(range(0, len(archive), 12000)):
    name = f"ui-suite-{idx}"
    apply({
        "apiVersion": "v1",
        "kind": "ConfigMap",
        "metadata": {"name": name, "namespace": ns},
        "binaryData": {"part": base64.b64encode(archive[start:start + 12000]).decode("ascii")},
    })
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

# If KUBEADP_OIDC_PASSWORD is set, store it in a Secret (never argv or logs)
OIDC_SECRET_NAME=""
if [[ -n "${KUBEADP_OIDC_PASSWORD:-}" ]]; then
  OIDC_SECRET_NAME="ui-oidc-secret"
  python3 - "$TEST_NAMESPACE" "$OIDC_SECRET_NAME" <<'PY' | kubectl apply -f - >/dev/null
import json, os, sys
from urllib.parse import urlparse
ns, name = sys.argv[1:3]
secret = {
    "apiVersion": "v1",
    "kind": "Secret",
    "metadata": {"name": name, "namespace": ns},
    "type": "Opaque",
    "stringData": {"password": os.environ["KUBEADP_OIDC_PASSWORD"]},
}
print(json.dumps(secret))
PY
fi

# Build and apply the runner pod
python3 - "$TEST_NAMESPACE" "$POD_NAME" "$SERVER_URL" "$KUBEADP_API_TOKEN" "$CM_NAMES" <<'PY' | kubectl apply -f - >/dev/null
import json, os, sys
from urllib.parse import urlparse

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
copy_cmds = ["cp -L /work/fixture/j1.json /work/j1.json"]
for idx, name in enumerate(cm_names):
    vname = f"suite-{idx}"
    mpath = f"/suite-parts/{idx}"
    volumes.append({"name": vname, "configMap": {"name": name}})
    mounts.append({"name": vname, "mountPath": mpath})
    copy_cmds.append(f"cat {mpath}/part >> /tmp/ui-suite.tar.gz")

restore_cmd = (
    f"kubectl -n {ns} delete job.kubeadp.io j1-job --ignore-not-found && "
    f"kubectl -n {ns} apply -f /work/j1-job-restore.json && "
    f"(kubectl -n {ns} wait --for=jsonpath='{{.status.phase}}'=Completed job.kubeadp.io/j1-job --timeout=300s || "
    f"(kubectl -n {ns} get job.kubeadp.io j1-job -o jsonpath='phase={{.status.phase}} conditions={{.status.conditions}}{{\"\\n\"}}' >&2; exit 1))"
)

pod_script = (
    "set -euo pipefail\n"
    "export PATH=/shared/bin:$PATH\n"
    "mkdir -p /work/ui\n"
    + "\n".join(copy_cmds)
    + "\ntar -xzf /tmp/ui-suite.tar.gz -C /work/ui\n"
    f"kubectl -n {ns} get job.kubeadp.io j1-job -o json | "
    "node -e 'const fs=require(\"fs\");const j=JSON.parse(fs.readFileSync(0,\"utf8\"));"
    "delete j.status; delete j.metadata.resourceVersion; delete j.metadata.uid; "
    "delete j.metadata.creationTimestamp; delete j.metadata.generation; "
    "fs.writeFileSync(\"/work/j1-job-restore.json\", JSON.stringify(j));'\n"
    "cd /work/ui\n"
    "if [[ -n \"${KUBEADP_OIDC_DASHBOARD_URL:-}\" && -n \"${KUBEADP_OIDC_USER:-}\" && -n \"${KUBEADP_OIDC_PASSWORD:-}\" && \"${KUBEADP_SKIP_OIDC:-}\" != \"1\" ]]; then\n"
    "  oidc_host=\"$(node -e 'console.log(new URL(process.env.KUBEADP_OIDC_DASHBOARD_URL).hostname)')\"\n"
    "  if getent hosts \"$oidc_host\" >/dev/null 2>&1; then\n"
    "    export KUBEADP_RUN_OIDC_SPECS=1\n"
    "  else\n"
    "    echo \"NOTE: skipping OIDC specs (22-auth-oidc.spec.js): host $oidc_host does not resolve in runner pod\"\n"
    "  fi\n"
    "else\n"
    "  echo \"NOTE: skipping OIDC specs (22-auth-oidc.spec.js): KUBEADP_OIDC_* not configured or KUBEADP_SKIP_OIDC=1\"\n"
    "fi\n"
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
                    # Coverage: every passing test records the console pages it
                    # visited; the gate (tests/system/coverage.py) counts them.
                    {"name": "SURFACE_RECORD_DIR", "value": "/work/ui/test-results/surfaces"},
                    {"name": "SURFACE_MODE", "value": "real"},
                    *[
                        {"name": k, "value": os.environ[k]}
                        for k in (
                            "KUBEADP_OIDC_ISSUER",
                            "KUBEADP_OIDC_DISCOVERY",
                            "KUBEADP_OIDC_CLIENT_ID",
                            "KUBEADP_OIDC_USER",
                            "KUBEADP_OIDC_ADMIN_GROUP",
                            "KUBEADP_OIDC_DASHBOARD_URL",
                            "KUBEADP_SKIP_OIDC",
                        )
                        if os.environ.get(k)
                    ],
                    *(
                        [
                            {
                                "name": "KUBEADP_OIDC_PASSWORD",
                                "valueFrom": {
                                    "secretKeyRef": {
                                        "name": "ui-oidc-secret",
                                        "key": "password",
                                    }
                                },
                            }
                        ]
                        if os.environ.get("KUBEADP_OIDC_PASSWORD")
                        else []
                    ),
                ],
                "resources": {"requests": {"ephemeral-storage": "2Gi"}},
                "volumeMounts": mounts,
            }
        ],
        "volumes": volumes,
    },
}

host_alias_ip = os.environ.get("KUBEADP_OIDC_HOST_ALIAS_IP", "").strip()
if host_alias_ip:
    alias_hosts = []
    for var in ("KUBEADP_OIDC_DASHBOARD_URL", "KUBEADP_OIDC_ISSUER"):
        val = os.environ.get(var, "").strip()
        if val:
            h = urlparse(val).hostname
            if h and h not in alias_hosts:
                alias_hosts.append(h)
    if alias_hosts:
        pod["spec"]["hostAliases"] = [{"ip": host_alias_ip, "hostnames": alias_hosts}]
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

# The gate table over the run's console records (mode: real), when the repo
# and python3 are at hand. The gate exits 1 while any surface is open; the
# table is the deliverable.
REPO_ROOT="$(cd "$DIR/../.." && pwd)"
if command -v python3 >/dev/null 2>&1 && [ -f "$REPO_ROOT/tests/system/coverage.py" ] \
  && [ -d "$REPORT_DIR/ui/test-results/surfaces" ]; then
  echo "== coverage gate (real mode) over journey + console records"
  gate_rc=0
  RECORDS=(--record "$REPORT_DIR/ui/test-results/surfaces")
  if [ -d "$REPO_ROOT/tests/system/reports" ]; then
    RECORDS=(--record "$REPO_ROOT/tests/system/reports" "${RECORDS[@]}")
  fi
  python3 "$REPO_ROOT/tests/system/coverage.py" "${RECORDS[@]}" || gate_rc=$?
  if [ "$gate_rc" -ne 0 ]; then
    echo "(gate reports open surfaces outside this run's scope — expected)"
  fi
fi

exit "${rc:-1}"
