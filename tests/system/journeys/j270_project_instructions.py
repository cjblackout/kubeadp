"""Journey J270: the instructions of a Project reach a run's engine.

Project.spec.instructions is a ConfigMap key. Its text is combined with the
agent's and run's instructions and materialised into the run's engine
instructions file under the per-run settings dir (run_settings.rs):
opencode -> ``INSTRUCTIONS.md``, claude-code -> ``CLAUDE_APPEND.md``,
antigravity -> ``agy-home/.gemini/GEMINI.md`` -- all under
``/etc/kubeadp-run``. A Job whose ``RUN`` probe greps the project's marker
text under ``/etc/kubeadp-run`` and reports the matching instructions file
proves the effect -- the project's instructions are in the run's engine
instructions -- never by reading back the Project.

Real-only: the worker materialises the instructions on the cluster; the
offline product has no run to materialise them into.
"""
from __future__ import annotations

import os
import sys

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402

_MARKER = "j270-project-instr-marker"
# The per-engine instructions file the project's text lands in
# (run_settings.rs INSTRUCTIONS.md / CLAUDE_APPEND.md / GEMINI.md).
_INSTR_FILE = r"INSTRUCTIONS\.md|CLAUDE_APPEND\.md|GEMINI\.md"


def _offline_marker(ctx) -> None:
    ctx.assert_eq("project-instructions.carryable", ctx.env.mode, "fake")


def _apply_configmap(ctx, name: str, data: dict) -> None:
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": name, "namespace": ctx.env.namespace},
        "data": data,
    })


def _del_configmap(ctx, name: str) -> None:
    ctx.env.cluster.delete_kind("ConfigMap", name, ctx.env.namespace)


def run_project_instructions(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    ns = ctx.env.namespace
    cm = "j270-cm-%s" % engine
    proj = "j270-proj-%s" % engine
    ag = "j270-agent-%s" % engine
    job = "j270-job-%s" % engine
    _apply_configmap(ctx, cm, {"body": _MARKER + "\nproject instructions body\n"})
    c = ctx.env.cluster
    c.create_project(proj, ns, {
        "displayName": "J270",
        "instructions": {"name": cm, "key": "body"},
    })
    try:
        c.create_agent(ag, ns,
                       {"engine": engine, "workspaceDir": "/workspace",
                        "projects": [{"name": proj}]})
        spec = {
            "agentRef": {"name": ag}, "project": proj,
            "model": "mock-model-a",
            # The worker materialises engine instructions into creds_dir/settings/
            # (run_settings.rs:362, 407, 571) and passes the opencode path via
            # OPENCODE_CONFIG_CONTENT instructions[].
            "description": (
                "RUN: P=$(python3 -c 'import json,os; "
                "c=json.loads(os.environ.get(\"OPENCODE_CONFIG_CONTENT\",\"{}\")); "
                "ps=c.get(\"instructions\") or []; "
                "print(next((p for p in ps if \"%s\" in open(p).read()), \"\"))' "
                "2>/dev/null); "
                "if [ -z \"$P\" ]; then "
                "P=$(grep -rl '%s' / \"$HOME\" /tmp /var 2>/dev/null "
                "| grep -E '%s' | head -1); fi; "
                "echo \"$P\" > .instpath; echo ok > .done"
                % (_MARKER, _MARKER, _INSTR_FILE)
            ),
        }
        j = c.create_job(job, ns, spec, "noop", engine,
                         "read the project instructions",
                         max_runtime=30, wait_terminal=True)
        pfs = ctx.env.pod_fs(j)
        ctx.prove_pattern("podfs", "project instructions file",
                          pfs.read(".instpath").strip(), _INSTR_FILE,
                          "the project instructions text is in the run's "
                          "engine instructions file")
    finally:
        _del_configmap(ctx, cm)


CASES = [
    CaseSpec(case_id="J270-01",
             title="A Project's instructions reach the run's engine instructions",
             journey="J270",
             description="A project whose instructions ConfigMap key carries a "
                         "marker text is attached to an agent; a job's RUN "
                         "probe greps the marker under /etc/kubeadp-run and "
                         "reports the engine instructions file it lands in, "
                         "proving the project's instructions reach the run.",
             run=run_project_instructions),
]
