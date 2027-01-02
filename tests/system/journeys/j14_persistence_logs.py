"""Journey J14: persistence, agent logs, and the CLI of the agent image.

Covers:
- The record and files of a job survive a restart of the agent
- The pods of an agent and their logs (/pods, /pods/{pod}/logs, /worker/logs)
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

from framework import CaseSpec

AGENT_NAME = "j14-persist-agent"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _ensure_persist_agent(ctx, ns: str, engine: str) -> None:
    """Create the agent and wait until its worker answers."""
    ctx.env.cluster.create_agent(AGENT_NAME, ns, {
        "engine": engine,
        "persistence": {"sessions": {"size": "1Gi"}, "workspace": {"size": "2Gi"}},
    })
    wait_worker_ready(ctx, ns, AGENT_NAME, timeout=120.0, interval=2.0)


def run_always_persistent_agent(ctx, engine) -> None:
    ns = _ns(ctx)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(AGENT_NAME, ns), f"delete {AGENT_NAME}")
        _ensure_persist_agent(ctx, ns, engine)
        job = ctx.env.create_job(ctx.case.case_id, engine, "j1_edit", "scenario:j1_edit", agent=AGENT_NAME)
        name = job["metadata"]["name"]
        job_id = (job.get("status") or {}).get("jobId") or ""
        ctx.assert_regex("job.id", r"^[A-Za-z0-9-]+$", job_id)
        ctx.env.cluster.restart_worker_job(name, ns, persist=False)
        wait_worker_ready(ctx, ns, AGENT_NAME, timeout=120.0, interval=2.0)
        # The record and the files of the ended job are still there.
        code, jobs = ctx.env.rest.get_json(f"/api/v1/namespaces/{ns}/agents/{AGENT_NAME}/worker/jobs")
        ctx.assert_eq("worker.jobs.code", code, 200)
        ctx.prove_in("rest", "GET /api/v1/namespaces/%s/agents/%s/worker/jobs" % (ns, AGENT_NAME),
                     job_id, [j.get("job_id") for j in jobs or []], "worker.jobs.after.restart")
        code, files = ctx.env.rest.get_json(f"/api/v1/namespaces/{ns}/jobs/{name}/files", {"depth": "3"})
        ctx.assert_eq("job.files.code", code, 200)
        ctx.prove_in("rest", "GET /api/v1/namespaces/%s/jobs/%s/files" % (ns, name),
                     "notes/plan.md", [f.get("name") for f in files or []],
                     "job.files.after.restart")


def run_agent_logs(ctx, engine) -> None:
    ns = _ns(ctx)
    base = f"/api/v1/namespaces/{ns}/agents/{AGENT_NAME}"
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(AGENT_NAME, ns), f"delete {AGENT_NAME}")
        _ensure_persist_agent(ctx, ns, engine)
        code, body = ctx.env.rest.get_json(f"{base}/pods")
        ctx.assert_eq("agent.pods.code", code, 200)
        pods = (body or {}).get("pods") or []
        # Independent source: the pods the cluster itself reports for the
        # Agent (label kubeadp.io/agent=<name>, internal/controller/
        # server_builder.go getServerLabels) and the executor container the
        # product puts into the server Deployment pod (ServerContainerName).
        cluster_pods = ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent", AGENT_NAME)
        want = sorted(
            str(((p or {}).get("metadata") or {}).get("name", ""))
            for p in cluster_pods
        )
        ctx.prove("rest", "GET " + base + "/pods",
                  sorted(str((p or {}).get("name", "")) for p in pods),
                  want, "agent.pods.names")
        containers = sorted(
            c.get("name", "")
            for p in cluster_pods
            for c in ((p or {}).get("spec") or {}).get("containers") or []
        )
        ctx.assert_eq("agent.pods.server-container", containers, ["kubeadp-agent"])
        code, text = ctx.env.rest.get_text(f"{base}/pods/{pods[0].get('name')}/logs")
        ctx.assert_eq("pod.logs.code", code, 200)
        ctx.prove_in("rest", "GET " + base + "/pods/" + str(pods[0].get("name", "")) + "/logs",
                     '"level"', text or "", "pod.logs.content")
        # The Logs console page lists the control-plane sources running in the
        # server's namespace (controller, server, and optional tracker-bridge
        # when tracker.enabled=true) via GET /api/v1/system/logs.
        # tracker.enabled defaults to false (charts/kubeadp/values.yaml:377),
        # so tracker-bridge is present only when enabled.
        code, logs = ctx.env.rest.get_json("/api/v1/system/logs")
        ctx.assert_eq("system.logs.code", code, 200)
        sources = (logs or {}).get("sources") or []
        components = sorted(s.get("component") for s in sources)
        ctx.prove("rest", "GET /api/v1/system/logs",
                  {"controller", "server"} <= set(components)
                  and set(components) <= {"controller", "server", "tracker-bridge"},
                  True,
                  "system.logs.components")
        # Maintenance surfaces through the operator: the worker's gc and
        # init (server proxies POST /agents/{name}/worker/gc|init;
        # mod.rs gc_job/init_job answer the CommandOutput envelope).
        for sub in ("gc", "init"):
            m_code, m_body = ctx.env.rest.post_json(f"{base}/worker/{sub}", {})
            ctx.assert_eq(f"worker.{sub}.status", m_code, 200)
            ctx.assert_eq(f"worker.{sub}.exit_code",
                          (m_body or {}).get("exit_code"), 0)
            # CommandOutput envelope (src/kubeadp-agent/... mod.rs CommandOutput):
            # the answer carries a stdout_lines section on success. Same shape
            # on real and fake, so this is not a simulation-only check.
            ctx.prove_in("rest", "POST " + base + "/worker/" + sub,
                         "stdout_lines", list((m_body or {}).keys()),
                         f"worker.{sub}.envelope")


def run_kubeadp_cli_only(ctx, engine) -> None:
    """The agent image carries kubeadp-cli and none of the former CLIs."""
    ns = _ns(ctx)
    found = ctx.env.agent_binaries(AGENT_NAME, ns, engine, ["kubeadp-cli", "agent-run", "kubeoc"])
    ctx.env.cluster.delete_agent(AGENT_NAME, ns)
    ctx.assert_eq("cli.binaries", found, ["kubeadp-cli"])


CASES = [
    CaseSpec(
        case_id="J14-01",
        title="Job state survives a restart of the agent",
        journey="J14",
        description="Run a job, restart the agent, and read the job record and its files again",
        run=run_always_persistent_agent,
    ),
    CaseSpec(
        case_id="J14-02",
        title="Agent pods and their logs",
        journey="J14",
        description="Read the pods of an agent and their logs",
        run=run_agent_logs,
    ),
    CaseSpec(
        case_id="J14-03",
        title="kubeadp-cli is the only CLI",
        journey="J14",
        description="Verify kubeadp-cli is installed and agent-run/kubeoc are removed",
        run=run_kubeadp_cli_only,
    ),
]
