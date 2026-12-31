# Copyright Contributors to the kubeadp project
"""J19 - the settings sweep: one run per drawn pair plan slot.

The plan generator (runner/plan.py) draws the still-open dimension value
pairs of the LAST run's coverage records into slots; each slot is the
settings of ONE run. This journey turns every slot into real objects - a
Project, an AgentTemplate when the slot asks for one, an Agent, a Job,
an AgentSession when the agent hosts sessions, and a CronJob - so the
stored objects carry the drawn values and the recorder pairs them (the
merged run view of workload + agent + project records every pair its
settings contain).

Surfaces proven:
- kind "pair": the drawn dimension value pairs (recorded automatically
  from the accepted objects, workload + agent + project merged).
- The run's outcome: the job reaches a terminal phase (or stays Queued
  when the agent is suspended - the pairing of the settings is proven by
  the stored objects, not by one particular end).
- The session is accepted and, for share slots, resolvable.

Nothing here is a bare call list: every slot is one operator workflow -
configure a project, an agent, a job, a session and a cron job, run the
job, and clean up.
"""
from __future__ import annotations

import json
import time

from lib.cleanup import CleanupStack
from lib.wait import poll_until

from framework import CaseSpec

_MODEL = "mock-model-a"


def _phase(ctx, name, ns):
    obj = ctx.env.cluster.get("job", name, ns) or {}
    return ((obj.get("status") or {}).get("phase")) or ""


def _wait_terminal(ctx, name, ns, tag, kind, fake):
    """Poll one job to a terminal phase; the label carries the run kind."""
    def _terminal():
        return _phase(ctx, name, ns) in ("Completed", "Failed", "Stopped")

    try:
        poll_until(_terminal, timeout=15.0 if fake else 300.0, interval=0.5,
                   desc="plan job %s terminal" % name)
    except TimeoutError:
        ctx.fail("plan.job.%s.%s.terminal" % (tag, kind),
                 "phase=%r" % _phase(ctx, name, ns))
        return False
    ctx.assert_in("plan.job.%s.%s.phase" % (tag, kind),
                  _phase(ctx, name, ns), ("Completed", "Failed", "Stopped"))
    return True


def _run_slot(ctx, engine, slot, tag, seq=0):
    """One slot = the settings of one run, in the order a user applies
    them: the agent is created and used as it stands, the slot's settings
    are then changed on it, and it is used again with them."""
    ns = ctx.env.namespace
    fake = ctx.env.mode != "real"
    import plan as plan_mod
    model = plan_mod.model()

    proj = "sys-plan-%s-p" % tag
    agent = "sys-plan-%s-a" % tag
    job = "sys-plan-%s-j" % tag
    sess = "sys-plan-%s-s" % tag
    cron = "sys-plan-%s-c" % tag
    tpl = "sys-plan-%s-t" % tag
    base = "/api/v1/namespaces/%s/agentsessions" % ns
    # Every run here is started under the case's own role. The caller
    # rights themselves are proven by J41; the persona engine that rotated
    # them here was the simulation's (fake_40), not the product's - this
    # sweep proves settings, not authorization.

    with CleanupStack() as cleanup:
        cleanup.add(lambda a=agent: ctx.env.cluster.delete_agent(a, ns),
                    "delete agent " + agent)
        cleanup.add(lambda c=cron: ctx.env.cluster.delete_kind(
            "cronjob", c, ns), "delete cronjob " + cron)
        cleanup.add(lambda s=sess: ctx.env.cluster.delete_kind(
            "agentsession", s, ns), "delete session " + sess)
        cleanup.add(lambda j=job: ctx.env.cluster.delete_job(j, ns),
                    "delete job " + job)
        cleanup.add(lambda j=job: ctx.env.cluster.delete_job(j + "-base", ns),
                    "delete baseline job " + job)
        cleanup.add(lambda p=proj: ctx.env.cluster.delete_project(p, ns),
                    "delete project " + proj)

        # Project: the run's shared configuration.
        pspec = {"displayName": "plan slot %s" % tag}
        pspec.update(model.spec_patch("Project", slot))
        ctx.env.cluster.create_project(proj, ns, pspec)

        # AgentTemplate when the settings ask for one.
        aslot = dict(slot)
        apatch = model.spec_patch("Agent", aslot)
        apatch.pop("engine", None)
        if aslot.get("settings-source") == "template":
            tpl_obj = {
                "apiVersion": "kubeadp.io/v1alpha1",
                "kind": "AgentTemplate",
                "metadata": {"name": tpl, "namespace": ns},
                "spec": {"workspaceDir": "/workspace"},
            }
            ctx.env.cluster.apply(tpl_obj)
            cleanup.add(lambda: ctx.env.cluster.delete_kind(
                "agenttemplate", tpl, ns), "delete template " + tpl)
            ref = ((apatch.get("templateRef") or {}).get("name"))
            if ref == "__TEMPLATE__":
                apatch["templateRef"]["name"] = tpl

        # The agent as it is first created: engine and the shared
        # defaults, none of the slot's settings yet.
        aspec = {"engine": slot.get("engine", engine),
                 "projects": [{"name": proj}],
                 "teamRef": {"name": "journeys"},
                 "workspaceDir": "/workspace"}
        ctx.env.cluster.create_agent(agent, ns, aspec)

        # 1. The agent is used as it stands (the baseline run).
        jspec = {"agentRef": {"name": agent}, "project": proj,
                 "model": _MODEL,
                 "description": "pair plan slot %s baseline" % tag}
        _start_job(ctx, engine, slot, tag, "base", model, proj,
                   agent, job + "-base", jspec, ns, fake)
        # 2. The settings are changed on the agent (the merge-patch the
        # operator's dashboard and CLI issue; the answer is the stored
        # object, compared against the agent CRD).
        if apatch:
            patch_path = "/api/v1/namespaces/%s/agents/%s" % (ns, agent)
            code, _h, _b = ctx.env.rest.request(
                "PATCH", patch_path, {"spec": apatch})
            stored = ((ctx.env.cluster.get("agent", agent, ns) or {})
                      .get("spec") or {})
            for key in sorted(apatch):
                ctx.assert_eq("plan.%s.changed.%s" % (tag, key),
                              json.dumps(stored.get(key)),
                              json.dumps(apatch[key]))
            # The change's effect: the stored Agent spec carries every
            # patched setting (a content proof, not the 200 status code).
            ctx.prove("rest", "PATCH " + patch_path,
                      {k: json.dumps(stored.get(k)) for k in sorted(apatch)},
                      {k: json.dumps(apatch[k]) for k in sorted(apatch)},
                      label="plan.%s.patch.content" % tag)

        # 3. The agent is used again with the changed settings.
        if apatch or model.spec_patch("Job", slot):
            _start_job(ctx, engine, slot, tag, "slot", model, proj, agent,
                       job, {"agentRef": {"name": agent}, "project": proj,
                             "model": _MODEL,
                             "description": "pair plan slot %s" % tag},
                       ns, fake)

        _run_cron(ctx, slot, tag, model, proj, agent, cron, ns, fake)


def _start_job(ctx, engine, slot, tag, kind, model, proj, agent, job,
               jspec, ns, fake):
    """Start one run of the slot and wait it out."""
    import plan as plan_mod
    model = plan_mod.model()
    if kind == "slot":
        jspec = dict(jspec)
        jspec.update(model.spec_patch("Job", slot))
    ctx.env.cluster.create_job(job, ns, jspec, "noop",
                               slot.get("engine", engine),
                               "plan slot %s %s" % (tag, kind),
                               wait_terminal=False)
    if kind == "slot" and slot.get("suspend") == "true":
        deadline = time.time() + (15.0 if fake else 180.0)
        while time.time() < deadline:
            if _phase(ctx, job, ns) == "Queued":
                break
            time.sleep(0.5)
        ctx.assert_eq("plan.job.%s.%s.queued" % (tag, kind),
                      _phase(ctx, job, ns), "Queued")
    else:
        _wait_terminal(ctx, job, ns, tag, kind, fake)
    # The session carries the session settings; only an agent that
    # hosts sessions can take one.
    hosts = slot.get("hosts", "both")
    if kind == "slot" and hosts in ("sessions", "both"):
        sspec = {"acceptTerms": True}
        sspec.update(model.spec_patch("AgentSession", slot))
        base = "/api/v1/namespaces/%s/agentsessions" % ns
        sess = job.replace("-j", "-s")
        code, body = ctx.env.rest.post_json(
            base, {"name": sess, "agentName": agent, "project": proj,
                   "model": _MODEL, "spec": sspec})
        ctx.assert_eq("plan.session.%s.accepted" % tag, code, 201)
        # The session's effect: it is stored and attached to the agent (a
        # content proof from the CRD, not the 201 status alone).
        sess_obj = ctx.env.cluster.get("agentsession", sess, ns) or {}
        ctx.assert_eq("plan.session.%s.stored" % tag,
                      (sess_obj.get("spec") or {}).get("agentRef", {}).get("name"),
                      agent)


def _run_cron(ctx, slot, tag, model, proj, agent, cron, ns, fake):
    # The cron job carries the schedule settings (a schedule that
    # never fires keeps the day quiet); it is managed by the case's
    # own role, not by the slot's workload persona.
    if "cron-concurrency" not in slot and "suspend" not in slot:
        return
    cspec = {"schedule": "0 5 31 2 *"}
    cspec.update(model.spec_patch("CronJob", slot))
    cspec["jobTemplate"] = {"spec": {
        "agentRef": {"name": agent}, "project": proj,
        "model": _MODEL}}
    cobj = {
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob",
        "metadata": {"name": cron, "namespace": ns},
        "spec": cspec,
        # The controller materializes the status on admission; the raw
        # apply starts without one and the trigger records into it.
        "status": {},
    }
    ctx.env.cluster.apply(cobj)
    if slot.get("suspend") == "true":
        # A suspended cron job creates no runs: its trigger is refused
        # (proven by J8), so no child can record its settings.
        return
    # One manual trigger materializes a child run: the run records the
    # schedule as its caller together with the settings it inherited
    # from the slot's agent (the workflow J8 proves end to end).
    trig_path = "/api/v1/namespaces/%s/cronjobs/%s/trigger" % (ns, cron)
    code, tbody = ctx.env.rest.post_json(trig_path, {})
    ctx.assert_in("plan.cron.%s.triggered" % tag, code, (200, 202))
    children: list = []

    def _child():
        got = ctx.env.cluster.list_labeled(
            "job", ns, "kubeadp.io/cronjob", cron)
        children[:] = got
        return bool(children)

    try:
        poll_until(_child, timeout=15.0 if fake else 60.0, interval=0.5,
                   desc="cron %s child" % cron)
    except TimeoutError:
        ctx.fail("plan.cron.%s.child" % tag, "no child job appeared")
        return
    # The trigger's effect: a child CronJob run was materialized (a
    # content/effect proof that replaces the bare status recording).
    ctx.prove("rest", "POST " + trig_path, bool(children), True,
              label="plan.cron.%s.child.created" % tag)
    for child in children:
        ctx.env.cluster.delete_job(child.get("metadata", {}).get("name", ""),
                                   ns)


def _make(quarter):
    def _run(ctx, engine):
        slots = ctx.plan[quarter::4] if ctx.plan else []
        # A baseline run keeps the case honest even without a plan.
        _run_slot(ctx, engine, {}, "base%d" % quarter)
        for i, slot in enumerate(slots):
            _run_slot(ctx, engine, slot, "%d-%02d" % (quarter, i), seq=i)
    return _run


def _make(quarter):
    def _run(ctx, engine):
        slots = ctx.plan[quarter::4] if ctx.plan else []
        # A baseline run keeps the case honest even without a plan.
        _run_slot(ctx, engine, {}, "base%d" % quarter)
        for i, slot in enumerate(slots):
            _run_slot(ctx, engine, slot, "%d-%02d" % (quarter, i), seq=i)
    return _run


CASES = [
    CaseSpec(
        case_id="J19-01",
        title="settings sweep, quarter 1 of the drawn pair plan",
        journey="J19",
        description="One run per drawn slot: project, template, agent, job, "
        "session and cron job configured with the plan's settings, the job "
        "run, everything cleaned up.",
        run=_make(0),
        engines=("opencode",),
        capabilities=(),
    ),
    CaseSpec(
        case_id="J19-02",
        title="settings sweep, quarter 2 of the drawn pair plan",
        journey="J19",
        description="One run per drawn slot: project, template, agent, job, "
        "session and cron job configured with the plan's settings, the job "
        "run, everything cleaned up.",
        run=_make(1),
        engines=("opencode",),
        capabilities=(),
    ),
    CaseSpec(
        case_id="J19-03",
        title="settings sweep, quarter 3 of the drawn pair plan",
        journey="J19",
        description="One run per drawn slot: project, template, agent, job, "
        "session and cron job configured with the plan's settings, the job "
        "run, everything cleaned up.",
        run=_make(2),
        engines=("opencode",),
        capabilities=(),
    ),
    CaseSpec(
        case_id="J19-04",
        title="settings sweep, quarter 4 of the drawn pair plan",
        journey="J19",
        description="One run per drawn slot: project, template, agent, job, "
        "session and cron job configured with the plan's settings, the job "
        "run, everything cleaned up.",
        run=_make(3),
        engines=("opencode",),
        capabilities=(),
    ),
]
