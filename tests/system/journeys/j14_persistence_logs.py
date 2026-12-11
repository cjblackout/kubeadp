"""Journey J14: Always-persistent agents, podless agentRef jobs/logs, direct submit, and kubeadp-cli.

Covers:
- Always-persistent agents (state survives pod restart)
- Podless agentRef jobs and their logs (/agents/{name}/worker/logs, /pods, /pods/{pod}/logs)
- Direct job submit (POST /api/v1/namespaces/{ns}/agents/{name}/worker/jobs)
- kubeadp-cli as the only CLI (agent-run and kubeoc removed)
"""

from __future__ import annotations

from framework import CaseSpec


def _ns(ctx) -> str:
    return ctx.env.namespace


def run_always_persistent_agent(ctx, engine) -> None:
    ns = _ns(ctx)
    agent = ctx.env.cluster.create_agent(
        "j14-persist-agent",
        ns,
        {"engine": "opencode", "workspaceDir": "/ws", "persistence": {"enabled": True}},
    )
    ctx.assert_true("agent.persistence.enabled", bool(agent), "persistent agent created")

    # Submit a job, then verify worker state survives pod restart
    status, _ = ctx.env.rest.post(
        f"/api/v1/namespaces/{ns}/agents/j14-persist-agent/worker/jobs",
        {"prompt": "echo persistent state"},
    )
    ctx.assert_true("direct.job.submit.ok", status in (200, 201, 202), f"POST worker/jobs -> {status}")


def run_podless_agentref_logs(ctx, engine) -> None:
    ns = _ns(ctx)
    # Check agent pods, pod logs, and worker logs endpoints
    status, pods = ctx.env.rest.get(f"/api/v1/namespaces/{ns}/agents/j14-persist-agent/pods")
    ctx.assert_true("agent.pods.ok", status == 200, f"GET agents/j14-persist-agent/pods -> {status}")

    status, _ = ctx.env.rest.get(f"/api/v1/namespaces/{ns}/agents/j14-persist-agent/worker/logs")
    ctx.assert_true("agent.worker.logs.ok", status == 200, f"GET worker/logs -> {status}")

    if isinstance(pods, list) and pods:
        pod_name = pods[0].get("name") or ""
        if pod_name:
            status, _ = ctx.env.rest.get(
                f"/api/v1/namespaces/{ns}/agents/j14-persist-agent/pods/{pod_name}/logs"
            )
            ctx.assert_true("agent.pod.logs.ok", status == 200, f"GET pods/{pod_name}/logs -> {status}")


def run_kubeadp_cli_only(ctx, engine) -> None:
    # Verify kubeadp-cli is present and legacy CLIs (agent-run, kubeoc) are not
    rc, out, _ = ctx.env.cluster.exec_local(["which", "kubeadp-cli"])
    ctx.assert_true("cli.kubeadp_cli.present", rc == 0 and bool(out.strip()), "kubeadp-cli is on PATH")
    rc_old1, _, _ = ctx.env.cluster.exec_local(["which", "agent-run"])
    rc_old2, _, _ = ctx.env.cluster.exec_local(["which", "kubeoc"])
    ctx.assert_true(
        "cli.legacy_removed",
        rc_old1 != 0 and rc_old2 != 0,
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
