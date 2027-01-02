# Copyright Contributors to the kubeadp project
"""Unit and planted-defect tests for the Schemathesis API trial."""

from __future__ import annotations

import json
import os
import subprocess
import sys
from pathlib import Path
from typing import Any

import pytest

HERE = Path(__file__).resolve().parent
if str(HERE) not in sys.path:
    sys.path.insert(0, str(HERE))

import fake_server  # noqa: E402
import generate_openapi  # noqa: E402
import run_trial  # noqa: E402

SCHEMATHESIS_BIN = HERE / ".venv" / "bin" / "schemathesis"


class _FakeKubectl:
    def __init__(self, server_url: str = "https://127.0.0.1:6443", token: str = "fake-token") -> None:
        self.server_url = server_url
        self.token = token
        self.calls: list[tuple[list[str], str | None]] = []

    def __call__(
        self,
        args: list[str],
        stdin: str | None,
        env: dict[str, str],
    ) -> subprocess.CompletedProcess[str]:
        self.calls.append((args, stdin))
        if args[:3] == ["config", "view", "--minify"]:
            return subprocess.CompletedProcess(args, 0, stdout=self.server_url + "\n", stderr="")
        if args[:2] == ["create", "-f"]:
            return subprocess.CompletedProcess(args, 0, stdout="namespace/created\n", stderr="")
        if args[:2] == ["apply", "-f"]:
            return subprocess.CompletedProcess(args, 0, stdout="applied\n", stderr="")
        if "create" in args and "token" in args:
            return subprocess.CompletedProcess(args, 0, stdout=self.token + "\n", stderr="")
        if args[:2] == ["delete", "namespace"]:
            return subprocess.CompletedProcess(args, 0, stdout="deleted\n", stderr="")
        return subprocess.CompletedProcess(args, 1, stdout="", stderr=f"unexpected args: {args}")


def _write_dummy_kubeconfig(tmp_path: Path) -> Path:
    kc = tmp_path / "kubeconfig"
    kc.write_text("apiVersion: v1\nkind: Config\n", encoding="utf-8")
    return kc


def test_refuses_without_kubeconfig(tmp_path: Path) -> None:
    kb = _FakeKubectl()
    with pytest.raises(SystemExit, match="KUBECONFIG"):
        run_trial.run_trial(
            base_url="http://127.0.0.1:2746",
            expect_server="https://127.0.0.1:6443",
            budget_minutes=1,
            report_dir=tmp_path / "reports",
            env={},
            kubectl=kb,
            schemathesis_run=lambda _a, _e: 0,
        )
    assert kb.calls == []


def test_refuses_wrong_api_server(tmp_path: Path) -> None:
    kc = _write_dummy_kubeconfig(tmp_path)
    kb = _FakeKubectl(server_url="https://wrong-cluster.example:6443")
    with pytest.raises(SystemExit, match="does not match --expect-server"):
        run_trial.run_trial(
            base_url="http://127.0.0.1:2746",
            expect_server="https://expected-cluster.example:6443",
            budget_minutes=1,
            report_dir=tmp_path / "reports",
            env={"KUBECONFIG": str(kc)},
            kubectl=kb,
            schemathesis_run=lambda _a, _e: 0,
        )
    # Must never create or delete anything on a mismatched cluster.
    assert len(kb.calls) == 1
    assert kb.calls[0][0][:3] == ["config", "view", "--minify"]


def test_refuses_non_trial_namespace(tmp_path: Path) -> None:
    kc = _write_dummy_kubeconfig(tmp_path)
    kb = _FakeKubectl()
    with pytest.raises(SystemExit, match="kubeadp-trial-"):
        run_trial.run_trial(
            base_url="http://127.0.0.1:2746",
            expect_server="https://127.0.0.1:6443",
            budget_minutes=1,
            report_dir=tmp_path / "reports",
            namespace="default",
            env={"KUBECONFIG": str(kc)},
            kubectl=kb,
            schemathesis_run=lambda _a, _e: 0,
        )
    assert not any(c[0][:2] == ["create", "-f"] for c in kb.calls)


def test_creates_labeled_namespace_namespaced_rbac_and_cleans_up(tmp_path: Path) -> None:
    kc = _write_dummy_kubeconfig(tmp_path)
    kb = _FakeKubectl(server_url="https://127.0.0.1:6443/")
    seen_args: list[str] = []

    def fake_st(args: list[str], env: dict[str, str]) -> int:
        seen_args.extend(args)
        assert env["SCHEMATHESIS_HOOKS"] == "checks"
        return 0

    rc = run_trial.run_trial(
        base_url="http://127.0.0.1:2746",
        expect_server="https://127.0.0.1:6443",
        budget_minutes=2,
        report_dir=tmp_path / "reports",
        env={"KUBECONFIG": str(kc)},
        kubectl=kb,
        schemathesis_run=fake_st,
    )
    assert rc == 0

    ns_call = next(c for c in kb.calls if c[0][:2] == ["create", "-f"])
    ns_obj = json.loads(ns_call[1] or "{}")
    ns_name = ns_obj["metadata"]["name"]
    assert ns_name.startswith("kubeadp-trial-")
    assert ns_obj["metadata"]["labels"] == {
        "kubeadp.io/tool-trial": "true",
        "pod-security.kubernetes.io/enforce": "baseline",
    }

    applied = [json.loads(c[1] or "{}") for c in kb.calls if c[0][:2] == ["apply", "-f"]]
    kinds = [obj["kind"] for obj in applied]
    assert kinds == ["ServiceAccount", "Role", "RoleBinding"]
    for obj in applied:
        assert obj["metadata"]["namespace"] == ns_name

    # Delete must always happen at the end for the created trial namespace.
    del_calls = [c for c in kb.calls if c[0][:2] == ["delete", "namespace"]]
    assert len(del_calls) == 1
    assert del_calls[0][0][2] == ns_name
    assert "--max-time" in seen_args
    assert "120" in seen_args


def test_cleans_up_namespace_on_interrupt(tmp_path: Path) -> None:
    kc = _write_dummy_kubeconfig(tmp_path)
    kb = _FakeKubectl()

    def interrupt_st(_args: list[str], _env: dict[str, str]) -> int:
        raise KeyboardInterrupt("simulated interrupt")

    with pytest.raises(KeyboardInterrupt, match="simulated interrupt"):
        run_trial.run_trial(
            base_url="http://127.0.0.1:2746",
            expect_server="https://127.0.0.1:6443",
            budget_minutes=1,
            report_dir=tmp_path / "reports",
            namespace="kubeadp-trial-inttest",
            env={"KUBECONFIG": str(kc)},
            kubectl=kb,
            schemathesis_run=interrupt_st,
        )

    del_calls = [c for c in kb.calls if c[0][:2] == ["delete", "namespace"]]
    assert len(del_calls) == 1
    assert del_calls[0][0][2] == "kubeadp-trial-inttest"


def test_openapi_slice_structure() -> None:
    spec = generate_openapi.build_openapi_spec(namespace="kubeadp-trial-spec")
    assert spec["openapi"] == "3.1.0"
    for crd_kind in ("Job", "AgentSession", "CronJob", "Agent", "Project"):
        assert f"{crd_kind}Spec" in spec["components"]["schemas"]
        assert f"{crd_kind}Status" in spec["components"]["schemas"]

    ops: list[tuple[str, str]] = []
    for path, methods in spec["paths"].items():
        for m in methods:
            if m in ("get", "post", "patch", "delete", "put"):
                ops.append((m.upper(), path))
    assert len(ops) == 17

    # Links exist for create -> get/patch/delete and delete -> get.
    for resource in ("jobs", "agentsessions", "cronjobs"):
        create_201 = spec["paths"][f"/api/v1/namespaces/{{namespace}}/{resource}/"]["post"]["responses"]["201"]
        assert len(create_201["links"]) == 3
        delete_204 = spec["paths"][f"/api/v1/namespaces/{{namespace}}/{resource}/{{name}}"]["delete"]["responses"]["204"]
        assert len(delete_204["links"]) == 1


def _run_schemathesis_against_fake(
    tmp_path: Path,
    defect: str | None,
    extra_args: list[str] | None = None,
) -> tuple[int, str]:
    ns = "kubeadp-trial-fake"
    server, _thread, base_url, _state = fake_server.start_fake_server(namespace=ns, defect=defect)
    try:
        spec_path = tmp_path / "openapi.json"
        spec = generate_openapi.build_openapi_spec(namespace=ns)
        spec_path.write_text(json.dumps(spec), encoding="utf-8")

        env = dict(os.environ)
        env["SCHEMATHESIS_HOOKS"] = "checks"
        env["PYTHONPATH"] = str(HERE)

        cmd = [
            str(SCHEMATHESIS_BIN),
            "run",
            str(spec_path),
            "--url",
            base_url,
            "-H",
            f"Authorization: Bearer {fake_server.VALID_TOKEN}",
            "--phases",
            "examples,stateful",
            "--max-examples",
            "3",
            "--seed",
            "42",
            "--workers",
            "1",
            "--no-color",
            "--continue-on-failure",
            "--checks",
            run_trial.CHECKS,
        ]
        if extra_args:
            cmd.extend(extra_args)

        proc = subprocess.run(cmd, env=env, text=True, capture_output=True, check=False, timeout=120)
        return proc.returncode, proc.stdout + "\n" + proc.stderr
    finally:
        server.shutdown()
        server.server_close()


def test_schemathesis_passes_clean_fake_server(tmp_path: Path) -> None:
    rc, output = _run_schemathesis_against_fake(tmp_path, defect=None)
    assert rc == 0, output


@pytest.mark.parametrize(
    ("defect", "expected_marker"),
    [
        ("ignore_unknown_fields", "Unknown JSON field accepted"),
        ("missing_auth_on_jobs_list", "Authentication"),
        ("omit_session_project", "project"),
    ],
)
def test_schemathesis_catches_planted_defect(tmp_path: Path, defect: str, expected_marker: str) -> None:
    rc, output = _run_schemathesis_against_fake(tmp_path, defect=defect)
    assert rc != 0, f"Expected Schemathesis to catch {defect}, but it passed:\n{output}"
    assert expected_marker.lower() in output.lower(), f"Expected marker {expected_marker!r} in:\n{output}"
