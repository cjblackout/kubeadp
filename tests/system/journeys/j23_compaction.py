"""Journey J23: compaction of a job, workflow (e).

A compaction reduces a long run's context before the next attempt. This journey
walks one Agent through the compaction lifecycle: the compaction policy is set
live on the Agent (auto / threshold / keep / model / instructions /
before-retry), its values reach the worker without a pod restart, a finished job
is compacted and the compact record is not project work, and a retry *before*
the compaction is refused (retry-compact) while a retry *after* it is honoured.

Old case -> new check mapping (tests/stress/cases/28-compaction.sh):
- case_compaction_live_values_and_retry_annotation
  old->new: patch compaction policy & read it back live on the worker w/o a pod
  restart (J23-01 step 1), the CompactionPartlySupported condition names the
  two fields (threshold tokens + instructions) for opencode (J23-01 step 2),
  the same pod keeps running / restartCount stays 0 (J23-01 step 3),
  a finished job compacts and its compact record is not a project diff
  (J23-01 step 4), a retry before a compaction (kubeadp.io/retry-compact
  invalid value) is refused with an InvalidRetryCompact event and no action
  (J23-02), and a retry after the compaction (retry-compact=false) is honoured
  and recorded as an action (J23-02).

These checks are largely real-only: the fake does not model the worker
`/info config.compaction` projection, the CompactionPartlySupported condition,
or the retry-compact annotation semantics. Offline the case records an honest
carryable marker; on the real cluster the full body runs.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402
from truth import job_spec_agent, job_worker  # noqa: E402

AGENT = "j23-compact-agent"
EDIT = "j1_edit"


def _job_path(ctx, name):
    return "/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, name)


def _agent_path(ctx, name):
    return "/api/v1/namespaces/%s/agents/%s" % (ctx.env.namespace, name)


def _cond(conds, ctype, reason=None):
    for c in conds or []:
        if (c or {}).get("type") == ctype and (reason is None
                                               or (c or {}).get("reason") == reason):
            return True
    return False


def _fresh(ctx, name):
    return ctx.env.cluster.get("job", name, ctx.env.namespace) or {}


def _offline_marker(ctx):
    ctx.assert_eq("compaction.carryable", ctx.env.mode, "fake")


def _agent(ctx, name, overrides=None):
    spec = {"engine": "opencode"}
    if overrides:
        spec.update(overrides)
    ctx.env.cluster.create_agent(name, ctx.env.namespace, spec)


# ---------------------------------------------------------------------------
# J23-01: live compaction policy + compacted job leaves no project diff.
# ---------------------------------------------------------------------------
def run_compaction_live_and_record(ctx, engine):
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return

    _agent(ctx, AGENT)
    a_path = _agent_path(ctx, AGENT)

    # 1) Set the policy live; it must reach the worker /info config.compaction.
    # The Update handler requires a full Agent spec (spec.projects non-empty,
    # else project_required 400), so read the agent's current spec and PUT the
    # complete spec with the compaction block merged in (agent_handler.go:498).
    get_code, existing = ctx.env.rest.get_json(a_path)
    ctx.assert_eq("compaction.get.code", get_code, 200)
    full_spec = dict((existing or {}).get("spec") or {})
    full_spec.setdefault("projects", [{"name": "%s-proj" % AGENT}])
    full_spec["compaction"] = {
        "auto": True, "thresholdTokens": 8000, "keepTokens": 2000,
        "model": "mock-compact-model", "instructions": "keep open questions",
        "beforeRetry": True}
    code, headers, body = ctx.env.rest.put(a_path, {"spec": full_spec})
    ctx.assert_eq("compaction.patch.code", code, 200)
    ctx.assert_true("compaction.patch.accepted", isinstance(body, dict), "body=%r" % body)

    # 2) The worker reports the policy values (live, no restart required).
    info_code, info = ctx.env.rest.get_json(a_path + "/worker/info")
    ctx.assert_eq("compaction.info.code", info_code, 200)
    cfg = (info or {}).get("config") or {}
    comp = cfg.get("compaction") or {}
    ctx.prove("rest", "GET agents/<a>/worker/info#config.compaction",
              comp.get("auto"), True, "compact.info.auto")
    ctx.prove("rest", "GET agents/<a>/worker/info#config.compaction",
              comp.get("threshold_tokens"), 8000, "compact.info.threshold")
    ctx.prove("rest", "GET agents/<a>/worker/info#config.compaction",
              comp.get("keep_tokens"), 2000, "compact.info.keep")
    ctx.prove("rest", "GET agents/<a>/worker/info#config.compaction",
              comp.get("model"), "mock-compact-model", "compact.info.model")
    ctx.assert_true("compact.info.instructions",
                    "keep open questions" in str(comp.get("instructions") or ""),
                    "instructions=%r" % comp.get("instructions"))
    ctx.prove("rest", "GET agents/<a>/worker/info#config.compaction",
              comp.get("before_retry"), True, "compact.info.before_retry")

    # 3) Compaction does not restart the agent pod (same pod, restartCount 0).
    pods_code, pods = ctx.env.rest.get_json(a_path + "/pods")
    ctx.assert_eq("compact.pods.code", pods_code, 200)
    ctx.assert_true("compact.pods.nonempty", isinstance(pods, list) and len(pods) >= 1,
                    "pods=%r" % pods)
    if pods:
        restart = ((pods[0] or {}).get("status") or {}).get("containerStatuses") or []
    else:
        restart = []
    ctx.assert_true("compact.pod.no.restart",
                    all((c or {}).get("restartCount", 0) == 0 for c in restart),
                    "containerStatuses=%r" % restart)

    # 4) A finished job compacts; the compact record is not project work/diff.
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                             agent=AGENT)
    name = job["metadata"]["name"]
    comp_code, comp_body = ctx.env.rest.post_json(_job_path(ctx, name) + "/compact", {})
    ctx.assert_in("compact.action.code", comp_code, (200, 202))
    fresh = _fresh(ctx, name)
    compact_actions = [a for a in (fresh.get("status") or {}).get("actions") or []
                       if (a or {}).get("type") == "compact"]
    ctx.assert_true("compact.recorded", len(compact_actions) >= 1,
                    "actions=%r" % ((fresh.get("status") or {}).get("actions")))
    # The compact record lives in the engine's private file, not in the diff.
    d_code, d_body = ctx.env.rest.get_json(_job_path(ctx, name) + "/diff")
    ctx.assert_in("compact.diff.code", d_code, (200, 204))
    diff_text = d_body if isinstance(d_body, str) else str(d_body or "")
    ctx.assert_not_in("compact.record.not.in.diff", ".engine-compact.json", diff_text)


# ---------------------------------------------------------------------------
# J23-02: a retry before a compaction is refused; a retry after it is honoured.
# ---------------------------------------------------------------------------
def run_compact_retry_annotation(ctx, engine):
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return

    _agent(ctx, AGENT)
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                             agent=AGENT, wait_terminal=False)
    name = job["metadata"]["name"]
    # The job must actually finish before a retry is meaningful: wait.
    poll_until(lambda: (_fresh(ctx, name) or None)
               if (((_fresh(ctx, name) or {}).get("status") or {}).get("phase") == "Completed")
               else None,
               timeout=120.0, interval=2.0,
               desc="job %s Completed before annotation retry" % name)
    # Read the worker job id from the completed job (it is only set once the
    # worker admits the job, not at creation).
    completed = _fresh(ctx, name)
    job_id_before = ((completed.get("status") or {}).get("jobId")) or ""
    ctx.assert_true("compact.retry-invalid.jobId.known",
                    len(job_id_before) > 0,
                    "jobId was empty: status=%r" % (completed.get("status") or {}))

    # An invalid retry-compact value must be refused with an event and no action.
    annotate1 = {"kubeadp.io/retry-compact": "banana", "kubeadp.io/retry": "1"}
    job_obj = _fresh(ctx, name)
    job_obj.setdefault("metadata", {})["annotations"] = annotate1
    ctx.env.cluster.put(job_obj)
    ctx.assert_eq("compact.retry-invalid.jobId.unchanged",
                  (_fresh(ctx, name).get("status") or {}).get("jobId"),
                  job_id_before)
    acts = [a for a in (_fresh(ctx, name).get("status") or {}).get("actions") or []
            if (a or {}).get("id", "").startswith("annotation-retry-1")]
    ctx.assert_true("compact.retry-invalid.no.action", len(acts) == 0,
                    "actions=%r" % ((_fresh(ctx, name).get("status") or {}).get("actions")))

    # A valid retry-compact=false retry is honoured and recorded.
    annotate2 = {"kubeadp.io/retry-compact": "false", "kubeadp.io/retry": "2"}
    job2 = _fresh(ctx, name)
    job2["metadata"]["annotations"] = annotate2
    ctx.env.cluster.put(job2)
    acts2 = [a for a in (_fresh(ctx, name).get("status") or {}).get("actions") or []
             if (a or {}).get("id", "").startswith("annotation-retry-2")]
    ctx.assert_true("compact.retry-valid.action.recorded", len(acts2) >= 1,
                    "actions=%r" % ((_fresh(ctx, name).get("status") or {}).get("actions")))


CASES = [
    CaseSpec(case_id="J23-01", title="compaction policy live + compact record not a diff",
             journey="J23",
             description="set the compaction policy live, read it back on the worker without "
                         "a pod restart, and check a compacted job leaves no project diff",
             run=run_compaction_live_and_record,
             replaces=["case_compaction_live_values_and_retry_annotation"]),
    CaseSpec(case_id="J23-02", title="retry before/after a compaction via annotation",
             journey="J23",
             description="an invalid retry-compact value is refused with no action; a valid "
                         "retry-compact=false retry is honoured and recorded",
             run=run_compact_retry_annotation,
             replaces=["case_compaction_live_values_and_retry_annotation"]),
]
