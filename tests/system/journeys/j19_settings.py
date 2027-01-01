# Copyright Contributors to the kubeadp project
"""J19 - the settings sweep: one walk per world drawn by the planner.

The plan generator (runner/plan.py) draws WORLDS that carry the still-open
dimension value pairs and triples of the last run's coverage records; the
same seed printed by the runner repeats the run exactly. ONE WORLD IS ONE
CASE (J19-W<number>-<seed>): a world can be run alone with --only, it runs
on the engine its settings drew, and its report says in one sentence what
was set, done, expected, seen (CaseResult.summary).

The walker takes every world through its life:

  create   the project, the template (when the settings ask for one) and
           the agent, with the world's settings on the accepted manifests
  rows     every row of the contract (model/contract.py) whose object the
           world has is changed to its first value, on the live product,
           in the order the rows are registered (the order matters)
  run      the world's job (and its session): the run's settings are read
           back from the stored objects and proven with ctx.prove_run
  next     every row is changed to its next value and the effect is proven
           when it is due: now, next run (one more run) or restart (the
           operator rolls the agent pod by itself); a row whose effect is
           refused proves the refusal - the field that cannot change
  end      the contract's invariants are asked after every step, the cron
           child of a scheduled world is triggered and read back, the
           world is deleted

Surfaces proven:
- kind "pair" and "triple": applied on acceptance (the product stored the
  values on the objects), and covered when the run that carried the
  settings shows the effect - ctx.prove_run, once the case read the
  settings back from the product.
- the contract rows: their crd_field point through the row's probe, their
  live_field point with the row's second value (the stored value is not
  the proof of a live change: the API server stores every valid value),
  and the "<point>: refusal" live_field point when the product refused
  the change.
- the run's outcome: the job reaches a terminal phase (or stays Queued
  while the agent is suspended) and a no-fault run ends with
  status.worker.status "done".
"""
from __future__ import annotations

import json
import os
import time

from lib.cleanup import CleanupStack
from lib.wait import poll_until

from framework import CaseSpec

_MODEL = "mock-model-a"
_ACCEPTED = (200, 201, 202, 204)


def _model():
    import plan as plan_mod

    return plan_mod.model()


def _contract():
    _model()  # tests/system/model on the path
    import contract as c

    c.load()
    return c


def _phase(ctx, name, ns):
    obj = ctx.env.cluster.get("job", name, ns) or {}
    return ((obj.get("status") or {}).get("phase")) or ""


def _wait_terminal(ctx, name, ns, tag, kind, fake):
    """Poll one job to a terminal phase; the label carries the run kind."""
    def _terminal():
        return _phase(ctx, name, ns) in ("Completed", "Failed", "Stopped")

    try:
        poll_until(_terminal, timeout=15.0 if fake else 300.0, interval=0.5,
                   desc="world job %s terminal" % name)
    except TimeoutError:
        ctx.fail("world.%s.job.%s.terminal" % (tag, kind),
                 "phase=%r" % _phase(ctx, name, ns))
        return False
    ctx.assert_in("world.%s.job.%s.phase" % (tag, kind),
                  _phase(ctx, name, ns), ("Completed", "Failed", "Stopped"))
    return True


def _integrity(ctx, w, tag, step):
    """The contract's invariants, asked after every step of the walk."""
    c = _contract()
    try:
        violations = c.broken(w)
    except Exception as e:  # the broken product may answer nothing
        violations = ["invariants raised %r" % (e,)]
    ctx.assert_eq("world.%s.%s.integrity" % (tag, step), violations, [])


def _rows_for(c, created, settings):
    """The contract rows this world walks, in registration order (the
    rows files order their rows for the walk: a row's value may depend
    on an earlier row's effect). The object exists and the world's
    settings satisfy the row's needs."""
    out = []
    for r in c.ROWS.values():
        if r.kind not in created:
            continue
        if not all(settings.get(k) == v for k, v in r.needs.items()):
            continue
        out.append(r)
    return out


def _stored(w, r):
    """The value the product stored at the row's path: the truth the
    change is compared against."""
    node = w.get(r.kind)  # the path of a row starts at the object: spec.suspend
    for part in r.path.split("."):
        if not isinstance(node, dict):
            return None
        node = node.get(part)
    return node


def _deep_merge(base, extra):
    """Merge a nested patch dict into base in place (row patches are nested
    under spec)."""
    for k, v in (extra or {}).items():
        if isinstance(v, dict) and isinstance(base.get(k), dict):
            _deep_merge(base[k], v)
        else:
            base[k] = v


def _set_row(ctx, w, tag, r, value):
    """Change a field on a live object. Returns True when the product
    accepted the change; proves the refusal when the field cannot change."""
    c = _contract()
    path = w.url(r.kind)
    before = _stored(w, r)
    # The row's patch is the object body (already nested under spec).
    code, _h, _raw = ctx.env.rest.request("PATCH", path, r.patch(value))
    if r.effect == c.REFUSED:
        # The refusal is the point: the change must not land, and the proof
        # is the effect of it -- the stored value keeps what the product
        # had before the attempt.
        ctx.assert_not_in("world.%s.%s.refused" % (tag, r.point), code,
                          _ACCEPTED)
        ctx.prove("live_field", "%s: refusal" % r.point, _stored(w, r),
                  before, label="world.%s.%s.still" % (tag, r.point))
        return False
    ctx.assert_in("world.%s.%s.set" % (tag, r.point), code, _ACCEPTED)
    # The acceptance check: the product stored the value at the row's path.
    # No point counts here - the stored value is not the proof of the
    # change's effect (the API server stores every valid value); the row's
    # probe proves the effect.
    ctx.assert_eq("world.%s.%s.stored" % (tag, r.point),
                  json.dumps(_stored(w, r)), json.dumps(value))
    return True


def _fx(c, w, r, fixed):
    """The row's fixture, once per walk: it creates what the row's values
    need in this world and returns this world's values (None keeps the
    row's own), kept for c.values_of."""
    fx = c.fixture_for(r)
    if fx and r.point not in fixed:
        fixed.add(r.point)
        got = fx(w, r)
        if got is not None:
            w.notes.setdefault("fixture_values", {})[r.point] = tuple(got)


def _first_values(ctx, w, tag, c, rows, pending, done, fixed):
    """Set each row to its first value; the proof is due when the effect
    is due (now, with the run, or with a restart)."""
    for r in rows:
        if r.effect == c.REFUSED:
            continue  # the refusal is due in the next-value step
        _fx(c, w, r, fixed)
        vals = c.values_of(w, r)
        if not _set_row(ctx, w, tag, r, vals[0]):
            continue
        if r.effect == c.NOW:
            c.prove_row(w, r, vals[0])
        else:
            pending.append(r)
        _integrity(ctx, w, tag, "set")
        done.add(r.point)


def _run_world(ctx, w, tag, kind, model, settings, fake, created,
               with_session, job_overrides=None):
    """One run of the world's settings. Returns (ran, session): the run
    reached a terminal phase (and a session was created, when the world
    hosts sessions); False while the agent is suspended."""
    ns = ctx.env.namespace
    agent, proj = w.names["Agent"], w.names["Project"]
    job = w.names["Job"] + ("" if kind == "run" else "-" + kind)
    jspec = {"agentRef": {"name": agent}, "project": proj,
             "model": _MODEL,
             "description": "world %s %s" % (tag, kind)}
    jspec.update(model.spec_patch("Job", settings))
    # A value the walk changed on the job kind carries to the next run: the
    # new job is built from the world's settings plus those live changes.
    _deep_merge(jspec, job_overrides or {})
    ctx.env.cluster.create_job(job, ns, jspec, "noop",
                               settings.get("engine", "opencode"),
                               "world %s %s" % (tag, kind),
                               wait_terminal=False)
    created.add("Job")  # the job's rows are due with the live object
    # A suspended agent cannot run: the job stays Queued (the effect of
    # the setting, read from the stored agent, not the drawn settings).
    if (w.get("Agent").get("spec") or {}).get("suspend") is True:
        deadline = time.time() + (15.0 if fake else 180.0)
        while time.time() < deadline and _phase(ctx, job, ns) != "Queued":
            time.sleep(0.5)
        ctx.assert_eq("world.%s.job.%s.queued" % (tag, kind),
                      _phase(ctx, job, ns), "Queued")
        return False, None
    if not _wait_terminal(ctx, job, ns, tag, kind, fake):
        return False, None
    # The run's truth: a no-fault run ends with the worker done. The phase
    # is not the worker's state (a failed job may end in phase Completed).
    obj = ctx.env.cluster.get("job", job, ns) or {}
    ctx.assert_eq("world.%s.job.%s.worker" % (tag, kind),
                  (((obj.get("status") or {}).get("worker")) or {}).get("status"),
                  "done")
    sess = None
    if with_session:
        sspec = {"acceptTerms": True}
        sspec.update(model.spec_patch("AgentSession", settings))
        sess = w.names["AgentSession"]
        code, _body = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/agentsessions" % ns,
            {"name": sess, "agentName": agent, "project": proj,
             "model": _MODEL, "spec": sspec})
        ctx.assert_eq("world.%s.session.accepted" % tag, code, 201)
        # The session's effect: it is stored and attached to the agent.
        sess_obj = ctx.env.cluster.get("agentsession", sess, ns) or {}
        ctx.assert_eq("world.%s.session.stored" % tag,
                      (sess_obj.get("spec") or {}).get("agentRef", {}).get("name"),
                      agent)
        created.add("AgentSession")
    return True, sess


def _read_back(ctx, w, tag, kind, name, caller, role, fake):
    """The settings a run carried, read back from the stored objects: the
    view the recorder would compute for the run, plus the caller the case
    drove it with. The case proves this view with ctx.prove_run."""
    model = _model()
    import prove_run

    ns = ctx.env.namespace
    ctx.surfaces.set_context(caller=caller, caller_role=role)
    view = dict(prove_run.run_view(ctx, kind, name))
    if kind == "Job":
        # The engine the run answered with, read from the run's own status
        # (not from the configuration it was given): the independent
        # read-back of the run.
        obj = ctx.env.cluster.get("job", name, ns) or {}
        eng = (((obj.get("status") or {}).get("worker")) or {}).get("engine")
        if eng:
            view["engine"] = eng
    ctx.prove_run({"kind": kind, "name": name}, view)
    return True


def _run_cron(ctx, w, tag, model, settings, fake, created):
    # The cron child carries the schedule settings together with the
    # settings its job template materializes onto the run.
    if "cron-concurrency" not in settings and "suspend" not in settings:
        return
    created.add("CronJob")
    ns = ctx.env.namespace
    agent, proj, cron = w.names["Agent"], w.names["Project"], w.names["CronJob"]
    cspec = {"schedule": "0 5 31 2 *"}
    cspec.update(model.spec_patch("CronJob", settings))
    jt = {"agentRef": {"name": agent}, "project": proj, "model": _MODEL}
    jt.update(model.spec_patch("Job", settings))
    cspec["jobTemplate"] = {"spec": jt}
    cobj = {
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob",
        "metadata": {"name": cron, "namespace": ns},
        "spec": cspec,
        # The controller materializes the status on admission; the raw
        # apply starts without one and the trigger records into it.
        "status": {},
    }
    ctx.env.cluster.apply(cobj)
    if settings.get("suspend") is True:
        # A suspended cron job creates no runs: its trigger is refused
        # (proven by J8), so no child can record its settings.
        return
    # One manual trigger materializes a child run: the run carries the
    # schedule as its caller together with the settings it inherited.
    trig_path = "/api/v1/namespaces/%s/cronjobs/%s/trigger" % (ns, cron)
    code, _tbody = ctx.env.rest.post_json(trig_path, {})
    ctx.assert_in("world.%s.cron.triggered" % tag, code, (200, 202))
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
        ctx.fail("world.%s.cron.child" % tag, "no child job appeared")
        return
    # The trigger's effect: a child CronJob run was materialized.
    ctx.prove("rest", "POST " + trig_path, bool(children), True,
              label="world.%s.cron.child.created" % tag)
    for child in children:
        cname = child.get("metadata", {}).get("name", "")
        if not cname:
            continue
        if not _wait_terminal(ctx, cname, ns, tag, "cron", fake):
            continue
        # The child's settings, read back: the schedule as its caller with
        # the settings its job template inherited onto it.
        _read_back(ctx, w, tag, "Job", cname, "cronjob", "admin", fake)
        _read_back(ctx, w, tag, "CronJob", cron, "cronjob", "admin", fake)
        ctx.surfaces.set_context(caller="rest", caller_role="admin")
        ctx.env.cluster.delete_job(cname, ns)


def _walk(ctx, engine, world, tag, seed):
    """One world through its life: create, rows, run, next, end, delete."""
    ns = ctx.env.namespace
    fake = ctx.env.mode != "real"
    model = _model()
    c = _contract()

    settings = dict(world)
    names = {kind: "sys-plan-%s-%s" % (tag, sfx) for kind, sfx in (
        ("Project", "p"), ("Agent", "a"), ("Job", "j"),
        ("AgentSession", "s"), ("CronJob", "c"), ("AgentTemplate", "t"))}
    w = c.World(ctx=ctx, settings=settings, names=names)
    # The self-proof stub answers nothing: probes and invariants give up
    # within the offline budget there, not the real-cluster one.
    w.notes["probe_timeout"] = 5.0 if fake else 240.0
    w.notes["invariant_timeout"] = 3.0 if fake else 10.0

    created = set()
    run_n = 0
    extra_jobs = []
    job_overrides: dict = {}
    fixed: set = set()

    def next_run():
        nonlocal run_n
        run_n += 1
        kind = "run%d" % run_n
        extra_jobs.append(names["Job"] + "-" + kind)
        ran, _sess = _run_world(ctx, w, tag, kind, model, settings, fake,
                                created, with_session=False,
                                job_overrides=job_overrides)
        return ran

    with CleanupStack() as cleanup:
        cleanup.add(lambda a=names["Agent"]: ctx.env.cluster.delete_agent(a, ns),
                    "delete agent " + names["Agent"])
        cleanup.add(lambda cj=names["CronJob"]: ctx.env.cluster.delete_kind(
            "cronjob", cj, ns), "delete cronjob " + names["CronJob"])
        cleanup.add(lambda s=names["AgentSession"]: ctx.env.cluster.delete_kind(
            "agentsession", s, ns), "delete session " + names["AgentSession"])
        cleanup.add(lambda j=names["Job"]: ctx.env.cluster.delete_job(j, ns),
                    "delete job " + names["Job"])
        cleanup.add(lambda p=names["Project"]: ctx.env.cluster.delete_project(
            p, ns), "delete project " + names["Project"])

        # create: the world's settings on the accepted manifests.
        pspec = {"displayName": "world %s" % tag}
        pspec.update(model.spec_patch("Project", settings))
        ctx.env.cluster.create_project(names["Project"], ns, pspec)
        created.add("Project")

        apatch = model.spec_patch("Agent", dict(settings))
        apatch.pop("engine", None)
        if settings.get("settings-source") == "template":
            tpl_obj = {"apiVersion": "kubeadp.io/v1alpha1",
                       "kind": "AgentTemplate",
                       "metadata": {"name": names["AgentTemplate"],
                                    "namespace": ns},
                       "spec": {"workspaceDir": "/workspace"}}
            ctx.env.cluster.apply(tpl_obj)
            cleanup.add(lambda: ctx.env.cluster.delete_kind(
                "agenttemplate", names["AgentTemplate"], ns),
                "delete template " + names["AgentTemplate"])
            ref = ((apatch.get("templateRef") or {}).get("name"))
            if ref == "__TEMPLATE__":
                apatch["templateRef"]["name"] = names["AgentTemplate"]
            created.add("AgentTemplate")

        # The agent carries the world's settings from its first manifest
        # (the recorder pairs and triples them with the run's).
        aspec = {"engine": settings.get("engine", engine),
                 "projects": [{"name": names["Project"]}],
                 "teamRef": {"name": "journeys"},
                 "workspaceDir": "/workspace"}
        aspec.update(apatch)
        ctx.env.cluster.create_agent(names["Agent"], ns, aspec)
        created.add("Agent")
        _integrity(ctx, w, tag, "create")
        ctx.summary = ("world %s (seed %d, engine %s): %d settings drawn, "
                       "objects created"
                       % (tag, seed, settings.get("engine", engine),
                          len(settings)))

        # rows: first values, in the order the objects exist - the agent's
        # rows now, the job's rows when the live job exists.
        pending = []
        done = set()
        _first_values(ctx, w, tag, c, _rows_for(c, created, settings),
                      pending, done, fixed)

        # run: the run's objects carry the settings; the run's settings are
        # read back from the stored objects and proven with the run.
        hosts = settings.get("hosts", "both")
        ran, sess = _run_world(ctx, w, tag, "run", model, settings, fake,
                               created, with_session=hosts in ("sessions",
                                                               "both"),
                               job_overrides=job_overrides)
        for r in [x for x in pending if x.effect == c.NEXT_RUN and ran]:
            c.prove_row(w, r, c.values_of(w, r)[0])
        if ran:
            _read_back(ctx, w, tag, "Job", names["Job"], "rest", "admin",
                       fake)
            if sess:
                _read_back(ctx, w, tag, "AgentSession", sess, "rest", "admin",
                           fake)
            ctx.summary += ("; run terminal with the worker done, the "
                            "settings it carried read back")
        # the job's and the session's rows are due with the live objects
        _first_values(ctx, w, tag, c,
                      [r for r in _rows_for(c, created, settings)
                       if r.point not in done], pending, done, fixed)
        _integrity(ctx, w, tag, "run")

        # next: every row to its next value, the effect proven when due.
        for r in _rows_for(c, created, settings):
            _fx(c, w, r, fixed)
            vals = c.values_of(w, r)
            if r.effect == c.REFUSED:
                # The refusal is the point of the row: attempting the
                # change is the proof, and the row's probe proves the
                # refusal by its rule and the stored value's staying.
                _set_row(ctx, w, tag, r, vals[1])
                c.prove_row(w, r, vals[1])
                _integrity(ctx, w, tag, "refused")
                continue
            if not _set_row(ctx, w, tag, r, vals[1]):
                continue
            if r.kind == "Job":
                # The next run's job carries the live change.
                _deep_merge(job_overrides,
                            (r.patch(vals[1]) or {}).get("spec") or {})
            if r.effect == c.NOW:
                # A live change: the stored value is not its proof, the
                # row's probe seeing the effect with the new value is.
                c.prove_row(w, r, vals[1], live=True)
            elif r.effect == c.NEXT_RUN:
                if next_run():
                    c.prove_row(w, r, vals[1], live=True)
            elif r.effect == c.RESTART:
                # The operator rolls the agent pod by itself for a
                # restart-classified change: the row's probe waits for the
                # roll (the new pod) and proves it. No deletion, no new
                # run: the roll is the product's doing.
                c.prove_row(w, r, vals[1], live=True)
            _integrity(ctx, w, tag, "next")

        _run_cron(ctx, w, tag, model, settings, fake, created)
        _integrity(ctx, w, tag, "end")
        ctx.summary += "; invariants held after every step"
        for jn in extra_jobs:
            cleanup.add(lambda j=jn: ctx.env.cluster.delete_job(j, ns),
                        "delete job " + jn)


def _make(i, world, seed):
    def _run(ctx, engine):
        _walk(ctx, engine, world, "w%02d" % i, seed)
    return _run


def _cases():
    # The runner publishes the drawn plan before the journeys are loaded
    # (KUBEADP_PLAN_JSON / KUBEADP_PLAN_SEED): one case per world, in the
    # plan's order. With --no-plan the plan is empty and the baseline
    # world keeps the case honest offline.
    plan = json.loads(os.environ.get("KUBEADP_PLAN_JSON", "[]"))
    seed = int(os.environ.get("KUBEADP_PLAN_SEED", "42"))
    if not plan:
        plan = [{}]
    desc = ("One walk through one drawn world: the world's settings on the "
            "project, template, agent, job, session and cron job; every "
            "contract row first value and next value, each effect proven "
            "by its row's probe when due; the run's settings read back "
            "with the run; the invariants asked after every step; "
            "everything cleaned up.")
    out = []
    for i, wsettings in enumerate(plan):
        engines = ((wsettings["engine"],) if wsettings.get("engine") else None)
        out.append(CaseSpec(
            case_id="J19-W%02d-%d" % (i, seed),
            title="settings sweep, world %02d of the drawn plan (seed %d)"
                  % (i, seed),
            journey="J19",
            description=desc,
            run=_make(i, wsettings, seed),
            engines=engines or ("opencode", "claude-code", "antigravity"),
            capabilities=()))
    return out


CASES = _cases()
