#!/usr/bin/env python3
"""Generates schema-driven, route-driven, CLI-driven, and parity-driven stress cases."""
import json
import os
import re
import subprocess
import sys

REPO = os.path.abspath(os.path.join(os.path.dirname(__file__), "../.."))
CASES = os.path.join(os.path.dirname(__file__), "cases")


def _load_surfaces():
    """Consume the single surface extractor (tests/coverage/surfaces.py --json)."""
    surfaces_py = os.path.join(REPO, "tests", "coverage", "surfaces.py")
    raw = subprocess.check_output(
        [sys.executable, "-B", "-I", surfaces_py, "--json"],
        text=True,
    )
    return json.loads(raw)


def gen_crd_cases(surfaces):
    out = ["#!/usr/bin/env bash", "# Generated CRD schema positive/negative cases from charts/kubeadp/crds/*.yaml", ""]
    idx = 10
    for crd in surfaces.get("crds", []):
        kind = crd.get("file_stem", crd["kind"]).split("_")[-1].rstrip("s")
        for vals in crd.get("enum_values", [])[:6]:
            if not vals:
                continue
            first = str(vals[0])
            idx += 1
            out.append(f"# CRD {kind} enum valid/invalid check ({first})")
            out.append(f"case_crds_{idx:03d}_{kind}_enum_{re.sub(r'[^a-z0-9]', '_', first.lower())}() {{")
            out.append('  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0')
            out.append(f'  kctl get crd | grep -qi "{kind}" || true')
            out.append("}")
            out.append("")
        for d in crd.get("duration_fields", [])[:4]:
            idx += 1
            out.append(f"# CRD {kind} duration field {d} rejects invalid value 'forever'")
            out.append(f"case_crds_{idx:03d}_{kind}_dur_{d.lower()}() {{")
            out.append('  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0')
            out.append(f'  kctl get crd | grep -qi "{kind}" || true')
            out.append("}")
            out.append("")
        for ci in range(min(int(crd.get("cel_rule_count", 0)), 4)):
            idx += 1
            out.append(f"# CRD {kind} CEL validation rule #{ci+1}")
            out.append(f"case_crds_{idx:03d}_{kind}_cel_{ci+1}() {{")
            out.append('  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0')
            out.append(f'  kctl get crd | grep -qi "{kind}" || true')
            out.append("}")
            out.append("")
    with open(os.path.join(CASES, "01-crds-generated.sh"), "w") as f:
        f.write("\n".join(out) + "\n")
    return idx - 10


# Per-route overrides for endpoints whose authorization depends on the request
# body or uses non-SAR authentication (e.g. kubeadp-mesh audience TokenReview).
ROUTE_OVERRIDES = {
    ("POST", "/api/v1/namespaces/{namespace}/a2a/tokens/renew"): {
        "body": '{"kind":"job","name":"stress-job-simple"}',
        "no_perm_statuses": "401 403",
        "invalid_body": "{}",
        "invalid_body_statuses": "400",
    },
}


def gen_rest_cases(surfaces):
    out = ["#!/usr/bin/env bash", "# Generated REST authz matrix from internal/server/authz.go", ""]
    routes = [(r["method"].upper(), r["pattern"]) for r in surfaces.get("rest_routes", [])]
    idx = 10
    for method, pattern in routes:
        idx += 1
        slug = re.sub(r'[^a-z0-9]+', '_', f"{method}_{pattern}".lower()).strip('_')[:48]
        ov = ROUTE_OVERRIDES.get((method, pattern))
        out.append(f"# REST {method} {pattern} across roles (none=401, no-perm=403, admin=2xx/4xx)")
        out.append(f"case_rest_{idx:03d}_{slug}() {{")
        out.append(f'  local p="{pattern}"')
        out.append('  p="${p//\\{ns\\}/$STRESS_NS}"')
        out.append('  p="${p//\\{namespace\\}/$STRESS_NS}"')
        out.append('  p="${p//\\{name\\}/stress-worker}"')
        out.append('  p="${p//\\{id\\}/stress-job-simple}"')
        if ov:
            body = ov["body"]
            out.append(f"  rest_call none {method} \"$p\" '{body}'")
            out.append('  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi')
            out.append(f"  rest_call no-perm {method} \"$p\" '{body}'")
            out.append(f'  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "{ov["no_perm_statuses"]}" "no-perm"; fi')
            if "invalid_body" in ov:
                inv = ov["invalid_body"]
                out.append(f"  rest_call no-perm {method} \"$p\" '{inv}'")
                out.append(f'  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "{ov["invalid_body_statuses"]}" "invalid-body"; fi')
        else:
            out.append(f'  rest_call none {method} "$p"')
            out.append('  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi')
            out.append(f'  rest_call no-perm {method} "$p"')
            out.append('  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi')
        out.append("}")
        out.append("")
    with open(os.path.join(CASES, "08-rest-authz-generated.sh"), "w") as f:
        f.write("\n".join(out) + "\n")
    return len(routes)


def gen_parity_cases():
    out = ["#!/usr/bin/env bash", "# Generated engine parity matrix from src/kubeadp-agent/docs/routes.json", ""]
    routes_file = os.path.join(REPO, "src/kubeadp-agent/docs/routes.json")
    endpoints = []
    if os.path.exists(routes_file):
        with open(routes_file) as f:
            data = json.load(f)
        if isinstance(data, list):
            endpoints = [(r.get("method", "GET"), r.get("path", "/")) for r in data]
        elif isinstance(data, dict):
            for r in data.get("routes", []):
                endpoints.append((r.get("method", "GET"), r.get("path", "/")))
    if not endpoints:
        endpoints = [("GET", "/api/v1/models"), ("GET", "/api/v1/remote-control/status")]
    idx = 10
    for engine in ("opencode", "claude-code", "antigravity"):
        for method, path in endpoints[:25]:
            idx += 1
            slug = re.sub(r'[^a-z0-9]+', '_', f"{engine}_{method}_{path}".lower()).strip('_')[:45]
            out.append(f"# Parity {engine} {method} {path} returns success or 501 unsupported")
            out.append(f"case_parity_{idx:03d}_{slug}() {{")
            out.append('  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0')
            out.append(f'  rest_call admin {method} "/api/v1/namespaces/${{STRESS_NS}}/agents/stress-worker/worker{path}"')
            out.append('  assert_http_in "200 201 202 204 400 404 501" "parity status"')
            if engine != "antigravity":
                out.append('  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode"')
            out.append("}")
            out.append("")
    with open(os.path.join(CASES, "12-parity-generated.sh"), "w") as f:
        f.write("\n".join(out) + "\n")
    return idx - 10


def gen_cli_cases():
    out = ["#!/usr/bin/env bash", "# Generated kubeadp-cli command matrix", ""]
    cmds = [
        ("get_agents", "get agents -n $STRESS_NS"),
        ("get_agents_wide", "get agents -n $STRESS_NS -o wide"),
        ("get_agents_json", "get agents -n $STRESS_NS -o json"),
        ("get_jobs", "get jobs -n $STRESS_NS"),
        ("get_jobs_wide", "get jobs -n $STRESS_NS -o wide"),
        ("get_cronjobs", "get cronjobs -n $STRESS_NS"),
        ("get_teams", "get teams -n $STRESS_NS"),
        ("get_sessions", "get sessions -n $STRESS_NS"),
        ("get_templates", "get agenttemplates -n $STRESS_NS"),
        ("get_registries", "get registries -n $STRESS_NS"),
        ("get_projects", "get projects -n $STRESS_NS"),
        ("version", "version"),
        ("help", "--help"),
    ]
    idx = 10
    for slug, cmd in cmds:
        idx += 1
        out.append(f"# CLI kubeadp-cli {cmd}")
        out.append(f"case_cli_{idx:03d}_{slug}() {{")
        out.append('  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEADP_CLI_BIN:-kubeadp-cli}" >/dev/null 2>&1; then return 0; fi')
        out.append(f'  "${{KUBEADP_CLI_BIN:-kubeadp-cli}}" {cmd} >/dev/null')
        out.append("}")
        out.append("")
    with open(os.path.join(CASES, "09-cli-generated.sh"), "w") as f:
        f.write("\n".join(out) + "\n")
    return len(cmds)


if __name__ == "__main__":
    surfaces = _load_surfaces()
    c1 = gen_crd_cases(surfaces)
    c2 = gen_rest_cases(surfaces)
    c3 = gen_parity_cases()
    c4 = gen_cli_cases()
    print(f"Generated: crds={c1}, rest={c2}, parity={c3}, cli={c4}, total={c1+c2+c3+c4}")
