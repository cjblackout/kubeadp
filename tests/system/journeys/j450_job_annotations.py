"""Journey J450: the kubeadp.io job annotations as one operator workflow.

A run finishes; the operator drives it further from the command line and the
product answers: kubeadp.io/retry (+ kubeadp.io/retry-prompt and
kubeadp.io/retry-compact, with the invalid value refused by an event),
kubeadp.io/reviewed-from on the review child, and kubeadp.io/retain-worker-job
keeping the worker record when the Job is deleted.

Annotations are merge-patched over REST (kubectl apply on a REST-created
object fails on a missing annotation); every annotation is proven by its
effect on the object, never by reading the annotation back.

kubeadp.io/job is not covered here: the product never sets that label
(only internal/controller/job_controller.go:47 defines it and
internal/server/handlers/a2a_auth.go:264 reads it) - unreachable, reported.
"""

from __future__ import annotations

from framework import CaseSpec
from lib.wait import poll_until

ENGINES = ["opencode"]
_BASE = "kubeadp.io/"
_RETRIES = 24
_WAIT = 60.0


def _patch(ctx, path, body):
    """Merge-patch annotations directly on the Job CR via kubectl.

    REST PATCH /api/v1/namespaces/{ns}/jobs/{name} maps to
    JobHandler.PatchDisplayName (internal/server/handlers/job_handler.go:396),
    which only accepts displayName and rejects metadata.annotations with 400.
    """
    if getattr(ctx.env, "mode", "") != "real":
        code, _h, raw = ctx.env.rest.request("PATCH", path, body)
        return code, raw
    import json
    import subprocess
    parts = path.strip("/").split("/")
    ns, name = parts[3], parts[5]
    proc = subprocess.run(
        ["kubectl", "patch", "job.kubeadp.io", name, "-n", ns,
         "--type=merge", "-p", json.dumps(body)],
        capture_output=True, text=True, check=False)
    return (200 if proc.returncode == 0 else 500), (proc.stdout + proc.stderr).encode("utf-8")


def _actions(ctx, name, ns):
    obj = ctx.env.cluster.get("job", name, ns) or {}
    return (obj.get("status") or {}).get("actions") or []


def run_retry_review(ctx, engine):
    """Retry a finished run from an annotation, then ask for its review."""
    ns = ctx.env.namespace
    base = "/api/v1/namespaces/%s" % ns

    job = ctx.env.create_job("J450-01", engine, "noop", "scenario:noop",
                             wait_terminal=True)
    name = (job.get("metadata") or {}).get("name", "")
    ctx.assert_eq("j450.first.name.set", name != "", True,
                  detail="the runner returned no job name")
    stored = (ctx.env.cluster.get("job", name, ns) or {}).get("spec") or {}
    ctx.assert_eq("j450.first.agentRef",
                  ((stored.get("agentRef") or {}).get("name", "")),
                  ((job.get("spec") or {}).get("agentRef") or {}).get("name", ""),
                  detail="the stored job does not carry the agentRef the runner asked for")

    # 1. The retry annotations: one merge patch from the operator.
    path = "%s/jobs/%s" % (base, name)
    anns = {_BASE + "retry": "j450r1",
            _BASE + "retry-prompt": "j450 follow-up",
            _BASE + "retry-compact": "true"}
    code, raw = _patch(ctx, path, {"metadata": {"annotations": anns}})
    ctx.assert_eq("j450.retry.patch", code, 200,
                  detail="the retry annotation patch failed: %s" % str(raw)[-200:])

    # Effect: the status carries the annotation retry exactly once, with the
    # follow-up prompt delivered to the run's messages and the compact flag
    # honoured, and the run finishes again.
    # JobAction (api/v1alpha1/job_types.go:762-784) only records id/type/by/
    # time/result/error, not prompt or compact.
    try:
        found = poll_until(lambda: [a for a in _actions(ctx, name, ns)
                                    if a.get("id") == "annotation-retry-j450r1"],
                           timeout=240.0, interval=5.0,
                           desc="annotation retry action recorded")
    except TimeoutError:
        found = [a for a in _actions(ctx, name, ns)
                 if a.get("id") == "annotation-retry-j450r1"]
    ctx.assert_true("j450.retry.action.count", len(found) == 1,
                    detail="actions=%s" % str(_actions(ctx, name, ns))[-300:])
    ctx.prove('kubeadp_io', _BASE + "retry", len(found) == 1, True,
              label="j450.retry.annotation.effect")
    try:
        poll_until(lambda: (ctx.env.cluster.get("job", name, ns) or {})
                   .get("status", {}).get("phase") in ("Completed", "Failed", "Stopped"),
                   timeout=240.0, interval=5.0, desc="retried run terminal")
    except TimeoutError:
        ctx.fail("j450.retry.terminal",
                 "phase=%r" % (ctx.env.cluster.get("job", name, ns) or {})
                 .get("status", {}).get("phase"))
        return
    mcode, mbody = ctx.env.rest.get_json("%s/jobs/%s/session/messages" % (base, name))
    mtext = str(mbody) if mcode == 200 else ""
    ctx.prove_in('kubeadp_io', _BASE + "retry-prompt",
                 "j450 follow-up", mtext,
                 label="j450.retry.prompt.effect")
    compacted = [a for a in _actions(ctx, name, ns) if a.get("type") == "compact"]
    ctx.prove('kubeadp_io', _BASE + "retry-compact",
              len(compacted) >= 1, True, label="j450.retry.compact.effect")
    ctx.assert_eq("j450.retry.compacted", len(compacted) >= 1, True,
                  detail="no compact action recorded alongside the retry")

    # 2. An invalid retry-compact value: the retry must NOT start and the
    # product must answer with the InvalidRetryCompact event.
    code, raw = _patch(ctx, path, {"metadata": {"annotations": {
        _BASE + "retry": "j450r2", _BASE + "retry-compact": "bogus"}}})
    ctx.assert_eq("j450.bad.patch", code, 200,
                  detail="the invalid annotation patch failed: %s" % str(raw)[-200:])
    reasons = []
    try:
        def _event():
            nonlocal reasons
            reasons = ctx.env.cluster.events_for("job", name, ns)
            return "InvalidRetryCompact" in reasons
        poll_until(_event, timeout=_WAIT, interval=2.0,
                   desc="InvalidRetryCompact event")
    except TimeoutError:
        reasons = ctx.env.cluster.events_for("job", name, ns)
    ctx.assert_in("j450.bad.event", "InvalidRetryCompact", reasons,
                  detail="events=%s" % str(reasons)[-200:])
    ctx.prove_in("event", "InvalidRetryCompact", "InvalidRetryCompact", reasons,
                 label="j450.bad.event.proven")
    ctx.prove_in('kubeadp_io', _BASE + "retry-compact",
                 "InvalidRetryCompact", reasons,
                 label="j450.bad.compact.event")
    stuck = [a for a in _actions(ctx, name, ns)
             if a.get("id") == "annotation-retry-j450r2"]
    ctx.assert_eq("j450.bad.not.started", stuck, [],
                  detail="the invalid retry-compact must not start the retry")

    # 3. The corrected value lets the second retry through.
    code, raw = _patch(ctx, path, {"metadata": {"annotations": {
        _BASE + "retry-compact": "true"}}})
    ctx.assert_eq("j450.fixed.patch", code, 200,
                  detail="the correction patch failed: %s" % str(raw)[-200:])
    try:
        poll_until(lambda: [a for a in _actions(ctx, name, ns)
                            if a.get("id") == "annotation-retry-j450r2"],
                   timeout=120.0, interval=5.0,
                   desc="corrected retry action recorded")
    except TimeoutError:
        fixed = []
    else:
        fixed = [a for a in _actions(ctx, name, ns)
                 if a.get("id") == "annotation-retry-j450r2"]
    ctx.assert_true("j450.fixed.action.count", len(fixed) == 1,
                    detail="actions=%s" % str(_actions(ctx, name, ns))[-300:])

    # 4. The review: the operator asks for a review of the finished run and
    # the review child carries kubeadp.io/reviewed-from.
    code, _h, raw = ctx.env.rest.request(
        "POST", "%s/jobs/%s/review" % (base, name), {})
    ctx.assert_in("j450.review.code", code, (200, 201, 202),
                  detail="review refused: %s" % str(raw)[-200:])
    children = []
    try:
        def _child():
            nonlocal children
            children = ctx.env.cluster.list_labeled(
                "job", ns, _BASE + "reviewed-from", name)
            return bool(children)
        poll_until(_child, timeout=_WAIT, interval=2.0,
                   desc="review child job")
    except TimeoutError:
        children = ctx.env.cluster.list_labeled(
            "job", ns, _BASE + "reviewed-from", name)
    child_names = sorted((c.get("metadata") or {}).get("name", "")
                         for c in children)
    ctx.assert_eq("j450.review.child", child_names != [], True,
                  detail="no job carries kubeadp.io/reviewed-from=%s" % name)
    labelled = sorted(((c.get("metadata") or {}).get("labels") or {})
                      .get(_BASE + "reviewed-from", "")
                      for c in children)
    ctx.assert_eq("j450.reviewed-from.value", labelled,
                  [name] * len(labelled),
                  detail="the review children do not name %s" % name)
    ctx.prove('kubeadp_io', _BASE + "reviewed-from", labelled,
              [name] * len(labelled), label="j450.reviewed-from.effect")

    for child in children:
        ctx.env.cluster.delete_job(
            (child.get("metadata") or {}).get("name", ""), ns)


def run_retain_worker(ctx, engine):
    """Delete a finished run with and without the retain annotation."""
    ns = ctx.env.namespace
    base = "/api/v1/namespaces/%s" % ns

    ids = {}
    for tag, keep in (("kept", True), ("dropped", False)):
        job = ctx.env.create_job("J450-02" + tag[0], engine, "noop",
                                 "scenario:noop", wait_terminal=True)
        name = (job.get("metadata") or {}).get("name", "")
        ctx.assert_eq("j450.%s.name.set" % tag, name != "", True,
                      detail="the runner returned no job name")
        jid = ((job.get("status") or {}).get("jobId") or "")
        ctx.assert_eq("j450.%s.jobid.set" % tag, jid != "", True,
                      detail="the job never reached the worker")
        agent = ((job.get("spec") or {}).get("agentRef") or {}).get("name", "")
        if keep:
            code, raw = _patch(ctx, "%s/jobs/%s" % (base, name),
                               {"metadata": {"annotations": {
                                   _BASE + "retain-worker-job": "true"}}})
            ctx.assert_eq("j450.%s.patch" % tag, code, 200,
                          detail="the retain patch failed: %s" % str(raw)[-200:])
        code, _h, raw = ctx.env.rest.request(
            "DELETE", "%s/jobs/%s" % (base, name))
        ctx.assert_in("j450.%s.delete" % tag, code, (200, 202, 204),
                      detail="delete refused: %s" % str(raw)[-200:])
        ids[tag] = (jid, agent, name)

    def _worker_jobs(agent):
        code, obj = ctx.env.rest.get_json(
            "%s/agents/%s/worker/jobs" % (base, agent))
        if code != 200:
            return None
        return obj if isinstance(obj, list) else (obj.get("jobs") or [])

    def _worker_ids(agent):
        jobs = _worker_jobs(agent)
        if jobs is None:
            return []
        return [j.get("job_id", "") for j in jobs]

    kept_id, kept_agent, kept_name = ids["kept"]
    try:
        def _kept():
            return kept_id in _worker_ids(kept_agent)
        poll_until(_kept, timeout=120.0, interval=5.0,
                   desc="retained worker job still listed")
    except TimeoutError:
        kept_listed = False
    else:
        kept_listed = kept_id in _worker_ids(kept_agent)
    ctx.assert_eq("j450.retain.listed", kept_listed, True,
                  detail="the worker list lost the retained job %s" % kept_id)
    ctx.prove('kubeadp_io', _BASE + "retain-worker-job", kept_listed, True,
              label="j450.retain.effect")

    dropped_id, dropped_agent, dropped_name = ids["dropped"]
    try:
        def _gone():
            return dropped_id not in _worker_ids(dropped_agent)
        poll_until(_gone, timeout=180.0, interval=5.0,
                   desc="unretained worker job removed")
    except TimeoutError:
        gone = False
    else:
        gone = dropped_id not in _worker_ids(dropped_agent)
    ctx.assert_eq("j450.drop.gone", gone, True,
                  detail="without the annotation the worker record is gone")
    ctx.prove('kubeadp_io', _BASE + "retain-worker-job", gone, True,
              label="j450.drop.effect")


CASES = [
    CaseSpec("J450-01", "retry and review a finished run by annotation",
             "annotations", "the operator drives a finished run from annotations",
             run=run_retry_review),
    CaseSpec("J450-02", "keep the worker record of a deleted run",
             "annotations", "kubeadp.io/retain-worker-job keeps the worker job",
             run=run_retain_worker),
]
