"""Journey J11: health under load.

An Agent's worker pod is capped by its own CPU limit (spec.podSpec.resources
limits), not by the Job. Under concurrent jobs on that Agent the worker pod is
restarted only if it crashes; every Job the pod serves carries the pod's
bootId, so a stable bootId across concurrent Jobs is the no-restart proof. The
controller answers /health and /ready without auth, and the job-status API
must stay correct and within a latency bound while the Agent is under load.

Every case asserts the outcome against independent truth: the CPU limit the
case set (read back from the Agent CRD), the shared worker.bootId, and the
/health payload.
"""

from __future__ import annotations

import time

from framework import CaseSpec
from truth import job_worker

AGENT = "j11-agent"
CPU = "100m"
# The worker's documented minimum is memory request 512Mi / limit 4Gi
# (src/kubeadp-agent/docs/installation.md). A pod with a memory limit below
# that OOMs concurrent engine child processes (failing jobs even when the
# worker daemon survives). Keep the CPU cap at 100m and honour the documented
# 512Mi request / 4Gi limit floor.
MEM_REQUEST = "512Mi"
MEM = "4Gi"
CONCURRENCY = 4
ROUNDS = 6
BOUND = 5.0  # seconds, the per-call latency bound under load
# The worker's own concurrency cap (maxConcurrentJobs) defaults to 3
# (src/kubeadp-agent/src/core/config.rs). The case fires CONCURRENCY jobs, so
# raise the cap to match -- otherwise the excess job waits/fails at the worker
# (website/docs/operator-guide/capacity-and-quota.md).
MAX_PARALLEL = CONCURRENCY


def _ns(ctx) -> str:
    return ctx.env.namespace


def _pod_spec(cpu: str = CPU, mem: str = MEM, mem_req: str = MEM_REQUEST) -> dict:
    return {"limits": {"cpu": cpu, "memory": mem},
            "requests": {"cpu": cpu, "memory": mem_req}}


def _agent_spec(cpu: str = CPU, mem: str = MEM) -> dict:
    return {"workspaceDir": "/ws",
            "podSpec": {"resources": _pod_spec(cpu, mem)},
            "maxConcurrentJobs": MAX_PARALLEL}


def _agent(ctx, name: str = AGENT, spec: dict = None) -> dict:
    return ctx.env.cluster.create_agent(name, _ns(ctx), spec or _agent_spec())


def _cpu(agent: dict) -> str:
    res = ((agent or {}).get("spec") or {}).get("podSpec", {}) or {}
    return (((res.get("resources") or {}).get("limits") or {}).get("cpu")) or ""


def _mem(agent: dict) -> str:
    res = ((agent or {}).get("spec") or {}).get("podSpec", {}) or {}
    return (((res.get("resources") or {}).get("limits") or {}).get("memory")) or ""


def _fresh_job(ctx, name: str) -> dict:
    return ctx.env.cluster.get("job", name, _ns(ctx)) or {}


def _bootid(job: dict) -> str:
    return (job_worker(job).get("bootId")) or ""


def _status_path(ctx, name: str) -> str:
    return "/api/v1/namespaces/%s/jobs/%s" % (_ns(ctx), name)


# ---------------------------------------------------------------------------
# J11-01 the smallest CPU limit round-trips to the Agent CRD
# ---------------------------------------------------------------------------
def run_smallest_cpu(ctx, engine):
    agent = _agent(ctx)
    crd = ctx.env.cluster.get("agent", AGENT, _ns(ctx)) or {}
    ctx.assert_eq("agent.podSpec.limits.cpu", _cpu(crd), CPU)
    ctx.assert_eq("agent.podSpec.limits.memory", _mem(crd), MEM)


# ---------------------------------------------------------------------------
# J11-02 concurrent jobs on a CPU-limited agent, no restarts (stable bootId)
# ---------------------------------------------------------------------------
def run_concurrent_no_restarts(ctx, engine):
    _agent(ctx)
    jobs = [ctx.env.create_job(ctx.case.case_id, engine, "noop", "concurrent load",
                               agent=AGENT)
            for _ in range(CONCURRENCY)]
    names = [j["metadata"]["name"] for j in jobs]
    first = ""
    for n in names:
        crd = _fresh_job(ctx, n)
        ctx.assert_eq("job.phase %s" % n, (crd.get("status") or {}).get("phase"),
                      "Completed")
        bid = _bootid(crd)
        if not first:
            first = bid
            ctx.assert_true("bootId present", bid != "")
        else:
            ctx.assert_eq("bootId stable %s" % n, bid, first)


# ---------------------------------------------------------------------------
# J11-03 the job-status API stays correct and within a latency bound under load
# ---------------------------------------------------------------------------
def run_api_latency_under_load(ctx, engine):
    _agent(ctx)
    jobs = [ctx.env.create_job(ctx.case.case_id, engine, "noop", "load",
                               agent=AGENT)
            for _ in range(CONCURRENCY)]
    names = [j["metadata"]["name"] for j in jobs]
    detail = ""
    worst = 0.0
    for _ in range(ROUNDS):
        for n in names:
            t0 = time.monotonic()
            code, body = ctx.env.rest.get_json(_status_path(ctx, n))
            elapsed = time.monotonic() - t0
            worst = max(worst, elapsed)
            phase = (body or {}).get("phase")
            ok = (code == 200 and phase == "Completed" and elapsed < BOUND)
            if ok:
                ctx.prove("rest", "GET " + _status_path(ctx, n), phase, "Completed",
                          "job-status.content.%s" % n)
            else:
                detail = "%s code=%s phase=%r elapsed=%.3fs" % (n, code, phase, elapsed)
                break
        if detail:
            break
    ctx.assert_true("all %d rounds x %d job-status calls returned 200/Completed within "
                    "%.0fs (worst %.3fs)" % (ROUNDS, len(names), BOUND, worst),
                    detail == "", detail)


# ---------------------------------------------------------------------------
# J11-04 /health and /ready answer ok without auth
# ---------------------------------------------------------------------------
def run_health_ready(ctx, engine):
    code, body = ctx.env.rest.get_json("/health")
    ctx.assert_eq("health.code", code, 200)
    ctx.prove("rest", "GET /health", (body or {}).get("status"), "ok", "health.status")
    # The version is the build/image version (handlers.Version), not a
    # literal the case can hardcode; it must be a non-empty string.
    version = (body or {}).get("version")
    ctx.assert_true("health.version.nonempty", isinstance(version, str) and len(version) > 0,
                    "version=%r" % (version,))
    code, body = ctx.env.rest.get_json("/ready")
    ctx.assert_eq("ready.code", code, 200)
    ctx.prove("rest", "GET /ready", (body or {}).get("status"), "ok", "ready.status")


def run_engine_enum_admission(ctx, engine):
    name = f"j11-eng-{engine}"
    accepted = False
    try:
        ctx.env.cluster.create_agent(
            name, _ns(ctx), {"engine": engine, "workspaceDir": "/workspace"}
        )
        accepted = True
    except Exception:
        accepted = False
    ctx.assert_true("valid.engine.accepted", accepted, f"valid engine {engine} accepted")
    rejected = False
    err_msg = ""
    try:
        ctx.env.cluster.create_agent(
            f"j11-eng-bad-{engine}",
            _ns(ctx),
            {"engine": "unknown-engine", "workspaceDir": "/workspace"},
        )
    except Exception as exc:
        err_msg = str(exc)
        rejected = all(valid in err_msg for valid in ("antigravity", "claude-code", "opencode"))
    ctx.assert_true(
        "unknown.engine.rejected",
        rejected,
        f"unknown engine rejected at admission naming valid ids (got: {err_msg})",
    )


CASES = [
    CaseSpec(case_id="J11-01", title="smallest CPU limit round-trips to the Agent CRD",
             journey="J11",
             description="podSpec.resources.limits.cpu (and memory) the case set are "
                         "stored verbatim in the Agent CRD",
             run=run_smallest_cpu),
    CaseSpec(case_id="J11-02", title="concurrent jobs on a CPU-limited agent share one bootId",
             journey="J11",
             description="%d concurrent jobs on the same agent all complete and share a "
                         "single stable worker.bootId (no worker restart)" % CONCURRENCY,
             run=run_concurrent_no_restarts),
    CaseSpec(case_id="J11-03", title="job-status API is correct and within a latency bound under load",
             journey="J11",
             description="%d rounds of job-status calls over %d loaded jobs all return "
                         "200/Completed within %.0fs" % (ROUNDS, CONCURRENCY, BOUND),
             run=run_api_latency_under_load),
    CaseSpec(case_id="J11-04", title="/health and /ready answer ok without auth",
              journey="J11",
              description="GET /health -> 200 {status:ok, version:<non-empty build version>}; "
                          "GET /ready -> 200 {status:ok}",
              run=run_health_ready),
    CaseSpec(case_id="J11-05", title="Agent.spec.engine accepts declared set and refuses unknown",
             journey="J11",
             description="each engine id of the declared set is accepted for Agent.spec.engine "
                         "and an unknown engine value is refused at admission",
             run=run_engine_enum_admission),
]
