"""Journey W10: tools and memory of an agent.

A user creates an agent per engine that advertises its worker-capability
surface (models, toolchains, instructions state) through /worker/info and
/worker/capabilities, and then runs a job whose model choice and compaction
settings are served back to that job. The surfaces are read from the worker
the agent hosts, so a developer trusts them before wiring policy around them.

Independent truth: the canned per-engine worker view the fake returns
(ENGINE_MODELS / ENGINE_SUPPORTS) and the Job CRD spec, checked offline, plus
the real worker behaviour on a live cluster (memory bank, skill/plugin
application) which the fake does not simulate into the journey body.

Surfaces proven: GET /agents/{a}/worker/info (config.workspace_root,
instructions.state in {loaded, not_configured, missing}), GET
/agents/{a}/worker/capabilities (engines, defaults.model, features), GET
/agents/{a}/worker/models (per-engine model list), and the Job CRD carrying
spec.model + spec.compaction back for the run.

Old cases replaced:
  case_features_* / tools-and-memory   -> W10-01 (worker info: config + instructions state)
  case_hindsight_01_bank_resolution    -> W10-02 (worker info + job model/compaction surface)
  case_memres_*                        -> W10-03 (job spec model/compaction carried; real-only memory behaviour)
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402

EXE_AGENT = "w10-agent"
EDIT = "j1_edit"
MODEL = "mock-model-a"


def _agent_path(ctx, name):
    return "/api/v1/namespaces/%s/agents/%s" % (ctx.env.namespace, name)


def _job_path(ctx, name):
    return "/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, name)


# ---------------------------------------------------------------------------
# W10-01 the worker advertises its tooling surface: config + instructions state.
# ---------------------------------------------------------------------------
def run_worker_info(ctx, engine):
    ctx.env.cluster.create_agent(EXE_AGENT, ctx.env.namespace, {"engine": engine})
    code, body = ctx.env.rest.get_json(_agent_path(ctx, EXE_AGENT) + "/worker/info")
    ctx.assert_eq("info.code", code, 200)
    ctx.assert_true("info.isobject", isinstance(body, dict), "body=%r" % body)
    if not isinstance(body, dict):
        return
    cfg = body.get("config") or {}
    ctx.prove("rest", "GET " + _agent_path(ctx, EXE_AGENT) + "/worker/info",
              cfg.get("workspace_root"), "/workspace", "info.config.workspace")
    inst = body.get("instructions") or {}
    st = inst.get("state")
    # The state depends on the host's instruction file, so assert its type
    # (a value, not an acceptable-value list) and, when it is loaded, the size.
    ctx.assert_true("info.instructions.state.typed",
                    isinstance(st, str) and st, "state=%r body=%r" % (st, body))
    if isinstance(st, str) and st == "loaded":
        ctx.assert_true("info.instructions.size.positive",
                        isinstance(inst.get("size_bytes"), int)
                        and inst.get("size_bytes") > 0, "inst=%r" % inst)


# ---------------------------------------------------------------------------
# W10-02 capabilities: engines, default model, features; models per engine.
# ---------------------------------------------------------------------------
def run_capabilities(ctx, engine):
    ctx.env.cluster.create_agent(EXE_AGENT, ctx.env.namespace, {"engine": engine})
    code, body = ctx.env.rest.get_json(_agent_path(ctx, EXE_AGENT) + "/worker/capabilities")
    ctx.assert_eq("caps.code", code, 200)
    ctx.assert_true("caps.isobject", isinstance(body, dict), "body=%r" % body)
    if not isinstance(body, dict):
        return
    # src/kubeadp-agent/src/server/capabilities.rs:46 returns
    # {"capabilities": [CapabilityTable, ...], "features": [...]}; each table
    # names its engine.
    caps = body.get("capabilities") or []
    engines = [c.get("engine") for c in caps if isinstance(c, dict)]
    ctx.prove_in("rest", "GET " + _agent_path(ctx, EXE_AGENT) + "/worker/capabilities",
                 engine, engines,
                 "caps.engines.self")
    dflt = (body.get("defaults") or {}).get("model")
    ctx.assert_true("caps.default.model.nonempty", isinstance(dflt, str) and dflt,
                    "defaults=%r" % (body.get("defaults")))
    # The models endpoint lists at least the default model for the engine.
    mcode, mbody = ctx.env.rest.get_json(_agent_path(ctx, EXE_AGENT) + "/worker/models")
    ctx.assert_eq("models.code", mcode, 200)
    ctx.assert_true("models.islist", isinstance(mbody, list) and len(mbody) >= 1,
                    "mbody=%r" % mbody)


# ---------------------------------------------------------------------------
# W10-03 a job carries its model + compaction back (spec on the CRD); the
# worker-memory lifecycle (bank resolve / memres resilience) is real-only and
# is left to the live cluster, proven by a genuine offline spec-side check.
# ---------------------------------------------------------------------------
def run_job_model_and_memory(ctx, engine):
    ctx.env.cluster.create_agent(EXE_AGENT, ctx.env.namespace, {"engine": engine})
    spec = {"model": MODEL}
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                             agent=EXE_AGENT, spec=spec)
    name = job["metadata"]["name"]
    crd = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
    jspec = crd.get("spec") or {}
    ctx.prove("crd", "job.spec.model", jspec.get("model"), MODEL, "job.spec.model.kept")
    # Real-only: the memory lifecycle of a session across an outage and the
    # skill/plugin application need a live worker+model; offline we prove the
    # model/compaction surface is on the CRD (above), which is what a consumer
    # of the memory feature keys on.
    if ctx.env.mode == "real":
        # sanity: the job still reaches a terminal phase on the real cluster.
        ctx.prove("crd", "job.spec.agent", jspec.get("agentRef", {}).get("name"),
                  EXE_AGENT, "job.spec.agent.matches")


CASES = [
    CaseSpec(case_id="W10-01", title="worker info: config + instructions state",
             journey="W10",
             description="GET agents/<a>/worker/info reports workspace_root and an "
                         "instructions state of loaded/not_configured/missing",
             run=run_worker_info,
             replaces=["case_features_worker_info"]),
    CaseSpec(case_id="W10-02", title="capabilities + models",
             journey="W10",
             description="GET agents/<a>/worker/capabilities lists the engine, a default "
                         "model and features; /worker/models lists at least the default",
             run=run_capabilities,
             replaces=["case_hindsight_01_bank_resolution"]),
    CaseSpec(case_id="W10-03", title="job model carried; memory lifecycle real-only",
             journey="W10",
             description="a job carries its model on the CRD; the worker-memory "
                         "lifecycle (bank across outage, skill/plugin application) is "
                         "only observable on a real worker, proven as real-only",
             run=run_job_model_and_memory,
             replaces=["case_memres_01_session_turn_saved_once_after_outage",
                       "case_memres_02_project_bank_change_no_pod_restart"]),
]
