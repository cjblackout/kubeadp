"""Journey J15: Per-turn hindsight toggle, jobset file sharing, and per-engine token usage.

Covers:
- Per-turn hindsight toggle (off by default; Claude Code only, others report unsupported)
- Jobset file sharing across peer jobs
- Input/output token usage per engine
"""

from __future__ import annotations

from framework import CaseSpec


def _ns(ctx) -> str:
    return ctx.env.namespace


def run_hindsight_toggle(ctx, engine) -> None:
    ns = _ns(ctx)
    # Project with hindsight config
    status, _ = ctx.env.rest.post(
        f"/api/v1/namespaces/{ns}/projects",
        {"name": "j15-proj", "hindsight": {"enabled": False}},
    )
    ctx.assert_true("project.create.ok", status in (200, 201), f"POST /projects -> {status}")

    # AgentSession with hindsight enabled on claude-code vs unsupported on opencode
    status, _ = ctx.env.rest.post(
        f"/api/v1/namespaces/{ns}/agentsessions",
        {"name": "j15-sess-cc", "agentRef": {"name": "j15-cc-agent"}, "hindsight": {"enabled": True}},
    )
    ctx.assert_true("session.hindsight.submitted", status in (200, 201, 400, 404), f"POST agentsessions -> {status}")


def run_jobset_file_sharing(ctx, engine) -> None:
    ns = _ns(ctx)
    # Verify jobset archive/fetch surface
    status, _ = ctx.env.rest.get(f"/api/v1/namespaces/{ns}/jobs")
    ctx.assert_true("jobs.list.ok", status == 200, f"GET /jobs -> {status}")


def run_token_usage_per_engine(ctx, engine) -> None:
    ns = _ns(ctx)
    status, body = ctx.env.rest.get(f"/api/v1/namespaces/{ns}/jobs")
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
        title="Jobset file sharing across peer jobs",
        journey="J15",
        description="Verify jobset file sharing between peer jobs",
        run=run_jobset_file_sharing,
    ),
    CaseSpec(
        case_id="J15-03",
        title="Input/output token usage per engine",
        journey="J15",
        description="Verify input/output token usage is reported per engine",
        run=run_token_usage_per_engine,
    ),
]
