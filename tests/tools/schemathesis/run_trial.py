#!/usr/bin/env python3
# Copyright Contributors to the kubeadp project
"""Run the Schemathesis API trial safely in an isolated kubeadp-trial-* namespace.

Enforces:
  - Explicit KUBECONFIG environment variable pointing to an existing file.
  - API server URL in KUBECONFIG matches --expect-server exactly (ignoring
    trailing slash). Refuses to start otherwise.
  - Creates a fresh namespace named kubeadp-trial-<suffix> labelled:
      kubeadp.io/tool-trial=true
      pod-security.kubernetes.io/enforce=baseline
  - Creates a ServiceAccount + namespaced Role + namespaced RoleBinding ONLY in
    that trial namespace (never cluster-scoped).
  - Generates the OpenAPI 3.1 slice from deploy/crds/*.yaml restricted to that
    trial namespace so no other route or namespace can be touched.
  - Deletes the trial namespace on exit, including after SIGINT/SIGTERM or any
    exception (only when it starts with kubeadp-trial- and was created here).
"""

from __future__ import annotations

import argparse
import json
import os
import signal
import subprocess
import sys
import uuid
from pathlib import Path
from typing import Any, Callable

HERE = Path(__file__).resolve().parent
if str(HERE) not in sys.path:
    sys.path.insert(0, str(HERE))

import generate_openapi  # noqa: E402

TRIAL_NS_PREFIX = "kubeadp-trial-"
TRIAL_SA_NAME = "trial-runner"
TRIAL_ROLE_NAME = "trial-runner"
CHECKS = (
    "not_a_server_error,"
    "response_schema_conformance,"
    "content_type_conformance,"
    "status_code_conformance,"
    "ignored_auth,"
    "use_after_free,"
    "unknown_field_refused,"
    "deleted_get_is_404"
)

KubectlRunner = Callable[[list[str], str | None, dict[str, str]], subprocess.CompletedProcess[str]]
SchemathesisRunner = Callable[[list[str], dict[str, str]], int]


def _default_kubectl(args: list[str], stdin: str | None, env: dict[str, str]) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        ["kubectl", *args],
        input=stdin,
        text=True,
        capture_output=True,
        env=env,
        check=False,
    )


def _default_schemathesis(args: list[str], env: dict[str, str]) -> int:
    exe = HERE / ".venv" / "bin" / "schemathesis"
    cmd = [str(exe) if exe.exists() else "schemathesis", *args]
    return subprocess.run(cmd, env=env, check=False).returncode


def _normalize_url(url: str) -> str:
    return url.strip().rstrip("/")


def _verify_kubeconfig_and_server(
    expect_server: str,
    env: dict[str, str],
    kubectl: KubectlRunner,
) -> None:
    kubeconfig = env.get("KUBECONFIG", "").strip()
    if not kubeconfig:
        raise SystemExit("Refusing to start: KUBECONFIG environment variable must be set explicitly.")
    if not Path(kubeconfig).is_file():
        raise SystemExit(f"Refusing to start: KUBECONFIG file does not exist: {kubeconfig}")

    res = kubectl(
        ["config", "view", "--minify", "-o", "jsonpath={.clusters[0].cluster.server}"],
        None,
        env,
    )
    if res.returncode != 0:
        raise SystemExit(f"Refusing to start: failed to read API server from KUBECONFIG: {res.stderr.strip()}")
    actual = _normalize_url(res.stdout)
    expected = _normalize_url(expect_server)
    if not actual or actual != expected:
        raise SystemExit(
            f"Refusing to start: KUBECONFIG server {actual!r} does not match --expect-server {expected!r}."
        )


def _trial_manifests(namespace: str) -> list[dict[str, Any]]:
    """Build namespace, ServiceAccount, namespaced Role and RoleBinding manifests."""
    if not namespace.startswith(TRIAL_NS_PREFIX):
        raise ValueError(f"Trial namespace must start with {TRIAL_NS_PREFIX!r}, got {namespace!r}")
    return [
        {
            "apiVersion": "v1",
            "kind": "Namespace",
            "metadata": {
                "name": namespace,
                "labels": {
                    "kubeadp.io/tool-trial": "true",
                    "pod-security.kubernetes.io/enforce": "baseline",
                },
            },
        },
        {
            "apiVersion": "v1",
            "kind": "ServiceAccount",
            "metadata": {
                "name": TRIAL_SA_NAME,
                "namespace": namespace,
            },
        },
        {
            "apiVersion": "rbac.authorization.k8s.io/v1",
            "kind": "Role",
            "metadata": {
                "name": TRIAL_ROLE_NAME,
                "namespace": namespace,
            },
            "rules": [
                {
                    "apiGroups": ["kubeadp.io"],
                    "resources": ["jobs", "agentsessions", "cronjobs"],
                    "verbs": ["get", "list", "create", "update", "patch", "delete"],
                },
                {
                    "apiGroups": ["kubeadp.io"],
                    "resources": ["agents", "projects"],
                    "verbs": ["get", "list"],
                },
            ],
        },
        {
            "apiVersion": "rbac.authorization.k8s.io/v1",
            "kind": "RoleBinding",
            "metadata": {
                "name": TRIAL_ROLE_NAME,
                "namespace": namespace,
            },
            "subjects": [
                {
                    "kind": "ServiceAccount",
                    "name": TRIAL_SA_NAME,
                    "namespace": namespace,
                }
            ],
            "roleRef": {
                "apiGroup": "rbac.authorization.k8s.io",
                "kind": "Role",
                "name": TRIAL_ROLE_NAME,
            },
        },
    ]


def _delete_trial_namespace(namespace: str, env: dict[str, str], kubectl: KubectlRunner) -> None:
    if not namespace.startswith(TRIAL_NS_PREFIX):
        return
    kubectl(["delete", "namespace", namespace, "--ignore-not-found=true", "--wait=false"], None, env)


def run_trial(
    base_url: str,
    expect_server: str,
    budget_minutes: float,
    report_dir: Path,
    namespace: str | None = None,
    agent_name: str = "trial-agent",
    project_name: str = "trial-project",
    model_name: str = "trial-model",
    seed: int | None = None,
    max_examples: int | None = None,
    env: dict[str, str] | None = None,
    kubectl: KubectlRunner | None = None,
    schemathesis_run: SchemathesisRunner | None = None,
) -> int:
    """Execute the Schemathesis trial in a newly created kubeadp-trial-* namespace."""
    if budget_minutes <= 0:
        raise SystemExit("Refusing to start: --budget-minutes must be > 0.")

    run_env = dict(os.environ if env is None else env)
    kb = kubectl or _default_kubectl
    st = schemathesis_run or _default_schemathesis

    _verify_kubeconfig_and_server(expect_server, run_env, kb)

    ns = namespace or f"{TRIAL_NS_PREFIX}{uuid.uuid4().hex[:8]}"
    if not ns.startswith(TRIAL_NS_PREFIX):
        raise SystemExit(f"Refusing to start: namespace {ns!r} must start with {TRIAL_NS_PREFIX!r}.")

    created_ns = False

    def _handle_signal(signum: int, _frame: Any) -> None:
        raise KeyboardInterrupt(f"Received signal {signum}")

    prev_sigint = signal.getsignal(signal.SIGINT)
    prev_sigterm = signal.getsignal(signal.SIGTERM)
    signal.signal(signal.SIGINT, _handle_signal)
    signal.signal(signal.SIGTERM, _handle_signal)

    try:
        manifests = _trial_manifests(ns)
        # Create the namespace first so we strictly prove we created it ourselves.
        ns_res = kb(["create", "-f", "-"], json.dumps(manifests[0]), run_env)
        if ns_res.returncode != 0:
            raise SystemExit(f"Failed to create trial namespace {ns}: {ns_res.stderr.strip()}")
        created_ns = True

        # Apply ServiceAccount, namespaced Role, and RoleBinding inside that namespace only.
        for obj in manifests[1:]:
            res = kb(["apply", "-f", "-"], json.dumps(obj), run_env)
            if res.returncode != 0:
                raise SystemExit(f"Failed to apply {obj['kind']} in {ns}: {res.stderr.strip()}")

        duration_mins = max(15, int(budget_minutes) + 10)
        tok_res = kb(
            ["-n", ns, "create", "token", TRIAL_SA_NAME, f"--duration={duration_mins}m"],
            None,
            run_env,
        )
        if tok_res.returncode != 0 or not tok_res.stdout.strip():
            raise SystemExit(f"Failed to create trial token in {ns}: {tok_res.stderr.strip()}")
        token = tok_res.stdout.strip()

        report_dir.mkdir(parents=True, exist_ok=True)
        openapi_path = report_dir / "openapi.json"
        spec = generate_openapi.build_openapi_spec(
            namespace=ns,
            agent_name=agent_name,
            project_name=project_name,
            model_name=model_name,
        )
        openapi_path.write_text(json.dumps(spec, indent=2) + "\n", encoding="utf-8")

        max_time_secs = max(1, int(budget_minutes * 60))
        st_args = [
            "run",
            str(openapi_path),
            "--url",
            _normalize_url(base_url),
            "-H",
            f"Authorization: Bearer {token}",
            "--max-time",
            str(max_time_secs),
            "--checks",
            CHECKS,
            "--report",
            "json,junit",
            "--report-dir",
            str(report_dir),
            "--continue-on-failure",
            "--workers",
            "1",
        ]
        if seed is not None:
            st_args.extend(["--seed", str(seed)])
        if max_examples is not None:
            st_args.extend(["--max-examples", str(max_examples)])

        st_env = dict(run_env)
        st_env["SCHEMATHESIS_HOOKS"] = "checks"
        existing_pp = st_env.get("PYTHONPATH", "")
        st_env["PYTHONPATH"] = f"{HERE}:{existing_pp}" if existing_pp else str(HERE)

        return st(st_args, st_env)
    finally:
        signal.signal(signal.SIGINT, prev_sigint)
        signal.signal(signal.SIGTERM, prev_sigterm)
        if created_ns:
            _delete_trial_namespace(ns, run_env, kb)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Run Schemathesis API trial against a kubeadp server.")
    parser.add_argument("--base-url", required=True, help="Base URL of the kubeadp REST server")
    parser.add_argument("--expect-server", required=True, help="Expected Kubernetes API server URL in KUBECONFIG")
    parser.add_argument("--budget-minutes", required=True, type=float, help="Wall-clock budget in minutes")
    parser.add_argument("--report-dir", required=True, help="Directory for OpenAPI spec and reports")
    parser.add_argument("--namespace", default=None, help="Optional kubeadp-trial-* namespace name")
    parser.add_argument("--agent-name", default="trial-agent", help="Example agent name for generated requests")
    parser.add_argument("--project-name", default="trial-project", help="Example project name for generated requests")
    parser.add_argument("--model-name", default="trial-model", help="Example model name for generated requests")
    parser.add_argument("--seed", default=None, type=int, help="Optional deterministic random seed")
    parser.add_argument("--max-examples", default=None, type=int, help="Optional max examples per operation")
    args = parser.parse_args(argv)

    return run_trial(
        base_url=args.base_url,
        expect_server=args.expect_server,
        budget_minutes=args.budget_minutes,
        report_dir=Path(args.report_dir),
        namespace=args.namespace,
        agent_name=args.agent_name,
        project_name=args.project_name,
        model_name=args.model_name,
        seed=args.seed,
        max_examples=args.max_examples,
    )


if __name__ == "__main__":
    raise SystemExit(main())
