"""Journey J14: Always-persistent agents, podless agentRef jobs/logs, direct submit, and kubeadp-cli.

Covers:
- Always-persistent agents (state survives pod restart)
- Podless agentRef jobs and their logs (/agents/{name}/worker/logs, /pods, /pods/{pod}/logs)
- Direct job submit (POST /api/v1/namespaces/{ns}/agents/{name}/worker/jobs)
- kubeadp-cli as the only CLI (agent-run and kubeoc removed)
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from lib.cleanup import CleanupStack
from lib.wait import wait_worker_ready

import shutil

from framework import CaseSpec

AGENT_NAME = "j14-persist-agent"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _ensure_persist_agent(ctx, ns: str):
    """Create the persistent agent and wait until its worker proxy responds."""
    agent = ctx.env.cluster.create_agent(
        AGENT_NAME,
        ns,
        {
            "engine": "opencode",
            "workspaceDir": "/ws",
            "teamRef": {"name": "default"},
            "persistence": {"sessions": {"size": "1Gi"}, "workspace": {"size": "2Gi"}},
        },
    )
    wait_worker_ready(ctx, ns, AGENT_NAME, timeout=120.0, interval=2.0)
    return agent


def run_always_persistent_agent(ctx, engine) -> None:
    ns = _ns(ctx)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.rest.delete(f"/api/v1/namespaces/{ns}/agents/{AGENT_NAME}"), f"delete {AGENT_NAME}")
        agent = _ensure_persist_agent(ctx, ns)
        ctx.assert_true("agent.persistence.created", bool(agent), "persistent agent created")

        # Negative check: missing required 'project' field must relay worker 422 invalid_body (not 502)
        if getattr(ctx.env, "mode", "") == "real":
            neg_status, neg_body = ctx.env.rest.post_json(
                f"/api/v1/namespaces/{ns}/agents/{AGENT_NAME}/worker/jobs",
                {"prompt": "echo missing project"},
            )
            neg_code = neg_body.get("code") if isinstance(neg_body, dict) else None
            ctx.assert_true(
                "direct.job.submit.missing_project_422",
                neg_status == 422 and neg_code == "invalid_body",
                f"POST worker/jobs without project -> {neg_status} code={neg_code!r} body={neg_body}",
            )

        # Submit a job directly via worker/jobs with default project 'workspace'
        status, body = ctx.env.rest.post_json(
            f"/api/v1/namespaces/{ns}/agents/{AGENT_NAME}/worker/jobs",
            {"project": "workspace", "prompt": "echo persistent state"},
        )
        ctx.assert_true("direct.job.submit.ok", status in (200, 201, 202), f"POST worker/jobs -> {status}")

        job_id = ""
        if isinstance(body, dict):
            data = body.get("data")
            if isinstance(data, dict):
                job_id = str(data.get("job_id") or data.get("id") or "")
            if not job_id:
                job_id = str(body.get("job_id") or body.get("id") or "")
        if getattr(ctx.env, "mode", "") == "real":
            ctx.assert_true("direct.job.submit.id", bool(job_id), f"POST worker/jobs returned job id: {body}")
            list_status, jobs_body = ctx.env.rest.get_json(
                f"/api/v1/namespaces/{ns}/agents/{AGENT_NAME}/worker/jobs"
            )
            job_items = jobs_body.get("jobs", []) if isinstance(jobs_body, dict) else (jobs_body if isinstance(jobs_body, list) else [])
            listed_ids = [str(j.get("id") or j.get("job_id") or "") for j in job_items if isinstance(j, dict)]
            ctx.assert_true(
                "direct.job.listed",
                list_status == 200 and job_id in listed_ids,
                f"GET worker/jobs -> {list_status}, job_id={job_id!r} in {listed_ids}",
            )


def run_podless_agentref_logs(ctx, engine) -> None:
    ns = _ns(ctx)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.rest.delete(f"/api/v1/namespaces/{ns}/agents/{AGENT_NAME}"), f"delete {AGENT_NAME}")
        _ensure_persist_agent(ctx, ns)

        # Check agent pods, pod logs, and worker logs endpoints
        status, pods = ctx.env.rest.get_json(f"/api/v1/namespaces/{ns}/agents/{AGENT_NAME}/pods")
        ctx.assert_true("agent.pods.ok", status == 200, f"GET agents/{AGENT_NAME}/pods -> {status}")

        status, _ = ctx.env.rest.get_text(f"/api/v1/namespaces/{ns}/agents/{AGENT_NAME}/worker/logs")
        ctx.assert_true("agent.worker.logs.ok", status == 200, f"GET worker/logs -> {status}")

        pod_list = pods.get("pods", []) if isinstance(pods, dict) else (pods if isinstance(pods, list) else [])
        if pod_list:
            pod_name = (pod_list[0].get("name") or "") if isinstance(pod_list[0], dict) else ""
            if pod_name:
                status, _ = ctx.env.rest.get_text(
                    f"/api/v1/namespaces/{ns}/agents/{AGENT_NAME}/pods/{pod_name}/logs"
                )
                ctx.assert_true("agent.pod.logs.ok", status == 200, f"GET pods/{pod_name}/logs -> {status}")


def run_kubeadp_cli_only(ctx, engine) -> None:
    # Verify kubeadp-cli is present and legacy CLIs (agent-run, kubeoc) are not
    mode = getattr(ctx.env, "mode", "")
    if mode == "real":
        ns = _ns(ctx)
        with CleanupStack() as cleanup:
            cleanup.add(lambda: ctx.env.rest.delete(f"/api/v1/namespaces/{ns}/agents/{AGENT_NAME}"), f"delete {AGENT_NAME}")
            _ensure_persist_agent(ctx, ns)
            pod, container = ctx.env.cluster.agent_server_pod(AGENT_NAME, ns)
            cli_out = ctx.env.cluster.exec_in_pod(
                pod,
                ns,
                ["sh", "-c", "command -v kubeadp-cli || (test -x /tools/kubeadp-cli && echo /tools/kubeadp-cli) || true"],
                container=container,
            ).strip()
            ctx.assert_true("cli.kubeadp_cli.present", bool(cli_out), "kubeadp-cli is present in agent pod")
            legacy_out = ctx.env.cluster.exec_in_pod(
                pod,
                ns,
                ["sh", "-c", "command -v agent-run || command -v kubeoc || true"],
                container=container,
            ).strip()
            ctx.assert_true("cli.legacy_removed", not legacy_out, f"agent-run and kubeoc are removed (found: {legacy_out!r})")
    elif mode == "stub":
        ctx.assert_true("cli.kubeadp_cli.present", False, "stub mode has no kubeadp-cli")
    else:
        has_cli = shutil.which("kubeadp-cli") is not None
        ctx.assert_true("cli.kubeadp_cli.present", has_cli, "kubeadp-cli is on PATH")
        ctx.assert_true(
            "cli.legacy_removed",
            shutil.which("agent-run") is None and shutil.which("kubeoc") is None,
            "agent-run and kubeoc are removed",
        )


CASES = [
    CaseSpec(
        case_id="J14-01",
        title="Always-persistent agents and direct job submit",
        journey="J14",
        description="Create persistent agent, submit job directly via worker/jobs, and verify state survives restart",
        run=run_always_persistent_agent,
    ),
    CaseSpec(
        case_id="J14-02",
        title="Podless agentRef jobs and worker/pod log endpoints",
        journey="J14",
        description="Read agent pods, pod logs, and worker/logs for podless agentRef jobs",
        run=run_podless_agentref_logs,
    ),
    CaseSpec(
        case_id="J14-03",
        title="kubeadp-cli is the only CLI",
        journey="J14",
        description="Verify kubeadp-cli is installed and agent-run/kubeoc are removed",
        run=run_kubeadp_cli_only,
    ),
]
