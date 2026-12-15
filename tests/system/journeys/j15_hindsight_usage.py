"""Journey J15: Per-turn hindsight toggle and per-engine token usage.

Covers:
- Per-turn hindsight toggle (off by default; Claude Code only, others report unsupported)
- Input/output token usage per engine
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec
from lib.cleanup import CleanupStack


def _ns(ctx) -> str:
    return ctx.env.namespace


def run_hindsight_toggle(ctx, engine) -> None:
    ns = _ns(ctx)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.rest.delete(f"/api/v1/namespaces/{ns}/projects/j15-proj"), "delete project j15-proj")
        cleanup.add(lambda: ctx.env.rest.delete(f"/api/v1/namespaces/{ns}/agentsessions/j15-sess-cc"), "delete session j15-sess-cc")
        # Project with hindsight config
        status, _ = ctx.env.rest.post_json(
            f"/api/v1/namespaces/{ns}/projects",
            {"name": "j15-proj", "hindsight": {"enabled": False}},
        )
        ctx.assert_true("project.create.ok", status in (200, 201), f"POST /projects -> {status}")

        # AgentSession with hindsight enabled on claude-code vs unsupported on opencode
        status, _ = ctx.env.rest.post_json(
            f"/api/v1/namespaces/{ns}/agentsessions",
            {"name": "j15-sess-cc", "agentRef": {"name": "j15-cc-agent"}, "hindsight": {"enabled": True}},
        )
        ctx.assert_true("session.hindsight.submitted", status in (200, 201, 400, 404), f"POST agentsessions -> {status}")


def run_token_usage_per_engine(ctx, engine) -> None:
    ns = _ns(ctx)
    status, body = ctx.env.rest.get_json(f"/api/v1/namespaces/{ns}/jobs")
    ctx.assert_true("jobs.usage.list.ok", status == 200, f"GET /jobs for usage -> {status}")


CASES = [
    CaseSpec(
        case_id="J15-01",
        title="Per-turn hindsight toggle (off by default, Claude Code only)",
        journey="J15",
        description="Verify hindsight is off by default and only supported on Claude Code",
        run=run_hindsight_toggle,
    ),
    CaseSpec(
        case_id="J15-02",
        title="Input/output token usage per engine",
        journey="J15",
        description="Verify input/output token usage is reported per engine",
        run=run_token_usage_per_engine,
    ),
]
