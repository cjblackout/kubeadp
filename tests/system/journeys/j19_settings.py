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
import sys
import time

from lib.cleanup import CleanupStack
from lib.wait import poll_until

from framework import CaseError, CaseSpec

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


def _wait_terminal(ctx, name, ns, tag, kind, fake, hard=True):
    """Poll one job to a terminal phase; the label carries the run kind.
    A non-hard timeout records the failure and lets the walk go on: the
    offline products do not finish the cron child they admit."""
    def _terminal():
        return _phase(ctx, name, ns) in ("Completed", "Failed", "Stopped")

    try:
        poll_until(_terminal, timeout=15.0 if fake else 300.0, interval=0.5,
                   desc="world job %s terminal" % name)
    except TimeoutError:
        if hard:
            ctx.fail("world.%s.job.%s.terminal" % (tag, kind),
                     "phase=%r" % _phase(ctx, name, ns))
        else:
            # Record the failure without raising: the walk goes on (a
            # ctx.assert would abort it, and its check would never land).
            ctx.recorder.record("world.%s.job.%s.terminal" % (tag, kind),
                                False, "phase=%r (never finished here)"
                                % _phase(ctx, name, ns))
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
    change is compared against. A `x[]` path part names the list the
    row's value holds, so the read stops at the list key."""
    node = w.get(r.kind)  # the path of a row starts at the object: spec.suspend
    for part in r.path.split("."):
        if not isinstance(node, dict):
            return None
        if part.endswith("[]"):
            return node.get(part[:-2])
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


def _key_path(path):
    """The parts of a row path up to the first list part (stripped):
    the part of the object the row's patch writes."""
    parts = []
    for part in path.split("."):
        parts.append(part[:-2] if part.endswith("[]") else part)
        if part.endswith("[]"):
            break
    return parts


def _paths_touch(p1, p2):
    """Do two row paths write to one part of the object (one contains
    the other)? Rows of a batch must not touch: the merged patch would
    apply one row's value over the other's."""
    a, b = _key_path(p1), _key_path(p2)
    n = min(len(a), len(b))
    return a[:n] == b[:n]


def _apply_batch(ctx, w, tag, c, group, done, fixed):
    """The batch as one step: one apply for the rows (they do not
    influence each other), then each row's stored value and effect in
    order."""
    prepared = []
    for r in group:
        _fx(c, w, r, fixed)
        prepared.append((r, c.values_of(w, r)[0]))
    body = {}
    for r, value in prepared:
        _deep_merge(body, r.patch(value))
    code, _h, _raw = ctx.env.rest.request("PATCH", w.url(group[0].kind), body)
    ctx.assert_in("world.%s.batch.set" % tag, code, _ACCEPTED,
                  "%d rows of %s in one step" % (len(group), group[0].kind))
    for r, value in prepared:
        ctx.assert_eq("world.%s.%s.stored" % (tag, r.point),
                      json.dumps(_stored(w, r)), json.dumps(value))
        c.prove_row(w, r, value)
        done.add(r.point)
    _integrity(ctx, w, tag, "set")


def _first_values(ctx, w, tag, c, rows, pending, done, fixed):
    """Set each row to its first value; the proof is due when the effect
    is due (now, with the run, or with a restart). Consecutive rows of
    one object that do not write to the other's part are changed in one
    step; a row whose effect is not now stands alone."""
    i = 0
    while i < len(rows):
        r = rows[i]
        if r.effect == c.REFUSED:
            i += 1  # the refusal is due in the next-value step
            continue
        if r.effect != c.NOW:
            _fx(c, w, r, fixed)
            vals = c.values_of(w, r)
            if _set_row(ctx, w, tag, r, vals[0]):
                pending.append(r)
            _integrity(ctx, w, tag, "set")
            done.add(r.point)
            i += 1
            continue
        group = [r]
        j = i + 1
        while j < len(rows):
            r2 = rows[j]
            if (r2.effect != c.NOW or r2.kind != r.kind
                    or any(_paths_touch(g.path, r2.path) for g in group)):
                break
            group.append(r2)
            j += 1
        if len(group) > 1:
            _apply_batch(ctx, w, tag, c, group, done, fixed)
        else:
            _fx(c, w, r, fixed)
            vals = c.values_of(w, r)
            if _set_row(ctx, w, tag, r, vals[0]):
                c.prove_row(w, r, vals[0])
            _integrity(ctx, w, tag, "set")
            done.add(r.point)
        i = j


def _run_world(ctx, w, tag, kind, model, settings, fake, created,
               with_session, job_overrides=None, life=None, performed=None,
               skipped=None, extra_jobs=None, life_done=None, sess_done=None):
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
    # The world's expected outcome for this run, read before the create
    # (model/outcomes.py: the documented refusals and holds, from the
    # webhook and controller code). A documented form is a proof of the
    # world; any other refusal is a failure.
    _model()
    import outcomes
    # The fault world: the run executes the fault scenario (the FAULTS
    # table in model/rows/agents.py), and the table entry is the
    # run's expected outcome.
    fault = settings.get("fault") or "none"
    faulted = fault != "none"
    if faulted:
        # The same module instance the tables registered (contract.load
        # names it; a fresh import would re-execute the area file).
        import importlib
        rows = importlib.import_module("model_rows_agents")
        want_worker = {e["scenario"]: e for e in rows.FAULTS}[fault]["worker"]
    else:
        want_worker = "done"
    # The stored agent is the truth (the rows walked so far drive it):
    # the expected outcome is read from it, not from the drawn settings.
    aspec = w.get("Agent").get("spec") or {}
    hosts0 = aspec.get("hosts") or []
    sessions_only = bool(hosts0) and "jobs" not in hosts0
    strict_quota = (((aspec.get("quota") or {}).get("provider") or {})
                    .get("enforcement") == "Strict")
    suspended = aspec.get("suspend") is True
    wakes = suspended and bool(aspec.get("standby"))
    # The mock resolves the scenario named in the job instruction
    # (spec.description is the prompt); the cron children's templates
    # carry no instruction: the fault stays with this run.
    scenario = fault if faulted else "noop"
    prompt = ("scenario:%s" % fault if faulted
              else "world %s %s" % (tag, kind))
    try:
        ctx.env.cluster.create_job(job, ns, jspec, scenario,
                                   settings.get("engine", "opencode"),
                                   prompt, wait_terminal=False)
    except Exception as e:
        # The quota webhook refuses at create (before the controller
        # admits): only a Strict world expects a refusal there. The
        # documented refusal text is the proof of the world; any other
        # refusal is a failure.
        if strict_quota:
            documented = outcomes.create_refusal_documented(agent, str(e))
            if documented:
                ctx.assert_true("world.%s.job.%s.quota" % (tag, kind),
                                documented,
                                "create refused by the documented quota text")
                return False, None
        raise
    created.add("Job")  # the job's rows are due with the live object
    if sessions_only:
        # The agent does not host jobs: the controller fails the job in
        # its documented form before anything else (the cluster path of
        # the refusal; the REST route answers 422 with the same text).
        deadline = time.time() + (15.0 if fake else 180.0)
        while time.time() < deadline and _phase(ctx, job, ns) != "Failed":
            time.sleep(0.5)
        jobj = ctx.env.cluster.get("job", job, ns) or {}
        ctx.assert_true("world.%s.job.%s.hosts" % (tag, kind),
                        outcomes.hosts_failed(agent, jobj),
                        "phase=%r" % _phase(ctx, job, ns))
        return False, None
    if suspended:
        # A suspended agent cannot run: the job holds, in the documented
        # form (the effect of the setting, read from the stored agent; a
        # reason or message outside the table is a failure). A standby
        # agent wakes for its queued jobs (reconcileStandby) and the
        # world's run then goes on.
        def resumed():
            return (ctx.env.cluster.get("agent", agent, ns) or {}) \
                .get("spec", {}).get("suspend") is not True
        if not (wakes and resumed()):
            deadline = time.time() + (15.0 if fake else 180.0)
            while time.time() < deadline and _phase(ctx, job, ns) \
                    != "Queued":
                time.sleep(0.5)
            ctx.assert_eq("world.%s.job.%s.queued" % (tag, kind),
                          _phase(ctx, job, ns), "Queued")
            reason, message = outcomes.queued_condition(
                ctx.env.cluster.get("job", job, ns) or {})
            ctx.assert_true("world.%s.job.%s.queued.reason" % (tag, kind),
                            outcomes.queued_documented(
                                "real" if not fake else "fake",
                                agent, reason, message),
                            "reason=%r message=%r" % (reason, message))
            if not wakes:
                return False, None
            deadline = time.time() + (15.0 if fake else 180.0)
            while time.time() < deadline and not resumed():
                time.sleep(0.5)
        ctx.assert_true("world.%s.agent.%s.wake" % (tag, kind), resumed(),
                        "the standby agent stayed suspended")
    # The life's live actions, while the run is live (or its terminal state
    # already is the only moment it gets). The life belongs to the world,
    # not to this run: whoever runs it first carries it (the flag).
    if life is not None:
        _life_live(ctx, w, tag, job, life, fake, performed, skipped)
        if life_done is not None:
            life_done[0] = True
    if not _wait_terminal(ctx, job, ns, tag, kind, fake):
        return False, None
    if faulted:
        # The outcome is now checkable: the run reached its end, and the
        # invariant every_fault_ends_terminal verifies the FAULTS entry
        # at every remaining integrity step.
        w.notes["fault"] = fault
    # The run's truth: the worker ends in the state the world expects
    # (a no-fault run ends done; the phase is not the worker's state, a
    # failed job may end in phase Completed).
    obj = ctx.env.cluster.get("job", job, ns) or {}
    ctx.assert_eq("world.%s.job.%s.worker" % (tag, kind),
                  (((obj.get("status") or {}).get("worker")) or {}).get("status"),
                  want_worker)
    if life is not None:
        _life_end(ctx, w, tag, job, life, fake, performed, skipped,
                  extra_jobs)
        # The re-run must end in the expected state, too (the retry's own
        # end check).
        obj = ctx.env.cluster.get("job", job, ns) or {}
        ctx.assert_eq("world.%s.job.%s.worker.retry" % (tag, kind),
                      (((obj.get("status") or {}).get("worker")) or {})
                      .get("status"), want_worker)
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
        if life is not None:
            _life_session(ctx, w, tag, sess, life, fake, performed, skipped)
            if sess_done is not None:
                sess_done[0] = True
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


def _run_cron(ctx, w, tag, model, settings, fake, created, life=None,
              performed=None, skipped=None, life_done=None, extra_jobs=None):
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
    # The world's life, when the main run never ran (a suspended agent
    # queues it): the first cron child is the world's run and carries it.
    life_child = None
    if life is not None and not life_done[0]:
        for ch in children:
            if (ch.get("metadata") or {}).get("name"):
                life_child = ch["metadata"]["name"]
                break
    for child in children:
        cname = child.get("metadata", {}).get("name", "")
        if not cname:
            continue
        if cname == life_child:
            _life_live(ctx, w, tag, cname, life, fake, performed, skipped)
            life_done[0] = True
        # The offline product admits the child but never finishes it: the
        # timeout there is a known gap, not a product defect, so it is
        # non-hard (the read-back of an unrun child would prove nothing).
        term = _wait_terminal(ctx, cname, ns, tag, "cron", fake,
                              hard=not fake)
        if cname == life_child:
            # Runs when the child is terminal (the cluster) or not (the
            # offline products: its guard records the end actions the
            # child never got).
            _life_end(ctx, w, tag, cname, life, fake, performed, skipped,
                      extra_jobs)
        if not term:
            continue
        # The child's settings, read back: the schedule as its caller with
        # the settings its job template inherited onto it.
        _read_back(ctx, w, tag, "Job", cname, "cronjob", "admin", fake)
        _read_back(ctx, w, tag, "CronJob", cron, "cronjob", "admin", fake)
        ctx.surfaces.set_context(caller="rest", caller_role="admin")
        ctx.env.cluster.delete_job(cname, ns)


# --- the world's life: the drawn actions, performed when due -----------------
# The life is drawn by plan.life from the model's transition table,
# restricted to the actions with a registered driver. The from/to states of
# every observed transition come from the table; only the observed argument
# is read from the product, and it is what decides covered from applied.


def _transitions():
    """The model's transition table (tests/system/model/transitions.py)."""
    mp = os.path.join(os.path.dirname(os.path.abspath(__file__)),
                      os.pardir, "model")
    if mp not in sys.path:
        sys.path.insert(0, mp)
    import transitions
    return transitions


_JOB_TERMINAL = ("Completed", "Failed")


def _job_state(obj):
    """The job's state as the table names it (a paused run is Paused)."""
    st = obj.get("status") or {}
    phase = st.get("phase") or ""
    if phase == "Running" and \
            ((st.get("worker") or {}).get("status") or "") == "paused":
        return "Paused"
    return phase


def _job_now(ctx, name, ns):
    return _job_state(ctx.env.cluster.get("job", name, ns) or {})


def _sess_now(ctx, name, ns):
    return (((ctx.env.cluster.get("agentsession", name, ns) or {})
             .get("status") or {}).get("phase") or "")


def _due(t, resource, action, state):
    """The action is due in the state: an ALLOWED entry whose states hold
    it, or a TRANSITIONS entry that leaves from it."""
    for a in t.ALLOWED:
        if a["resource"] == resource and a["action"] == action \
                and state in a["states"]:
            return True
    for x in t.TRANSITIONS:
        if x["resource"] == resource and x["action"] == action \
                and x["from"] == state:
            return True
    return False


def _seen(ctx, resource, action, from_s, to_s, key, new):
    """One observed transition. Covered and asserted when the product's
    own read shows the target state; applied and open while it does not."""
    if new == to_s:
        ctx.observe(resource, action, from_s, to_s, key=key, observed=new)
    else:
        ctx.observe(resource, action, from_s, to_s, key=key)


def _emit_job(state, emitted, worker):
    """The run's OWN transition into the state (no action rules: they are
    emitted where the action is performed, on the same key)."""
    if state == "Pending" and emitted == "":
        return "submit", ""
    if state == "Queued" and emitted == "Pending":
        return "capacity", "Pending"
    if state == "Running" and emitted in ("Pending", "Queued"):
        return "worker-start", emitted
    if state in _JOB_TERMINAL and emitted == "Running":
        return ("worker-finish" if worker == "done" else "worker-fail"), \
            "Running"
    return None


def _watch_job(ctx, job, key, em, budget, interval, stop_on=None,
               on_state=None, stop_at_terminal=True):
    """Poll the job's state; on each new distinct state, emit the run's own
    transition into it (observed: the state is the product's). Returns the
    last state read."""
    ns = ctx.env.namespace
    last = None
    deadline = time.time() + budget
    while time.time() < deadline:
        obj = ctx.env.cluster.get("job", job, ns) or {}
        state = _job_state(obj)
        worker = ((obj.get("status") or {}).get("worker") or {}).get(
            "status") or ""
        if state != last:
            last = state
            hit = _emit_job(state, em[0], worker)
            if hit:
                _seen(ctx, "job", hit[0], hit[1], state, key, state)
            em[0] = state
            if on_state:
                on_state(state)
        if (stop_at_terminal and state in _JOB_TERMINAL) \
                or (stop_on and stop_on(state)):
            return state
        time.sleep(interval)
    return last or ""


def _emit_session(state, emitted):
    """The session's OWN transition into the state (same rule: the action
    rules are emitted where the action is performed, on the same key)."""
    if state == "Pending" and emitted in ("", "Running"):
        return ("submit" if emitted == "" else "pod-roll"), emitted
    if state == "Running" and emitted in ("Pending", "Stopped"):
        return "start", emitted
    if state == "Stopped" and emitted in ("Pending", "Running"):
        return "stop", emitted
    return None


def _life_live(ctx, w, tag, job, life, fake, performed, skipped):
    """The drawn live actions, performed while the run is live: each when
    the product's state makes it due, its transition observed between the
    product's own reads; the run's own transitions emitted on new states.
    An action whose moment never comes (the run ended first) is missed."""
    ns = ctx.env.namespace
    t = _transitions()
    actions = life["live"]
    pos = [0]
    em = [""]
    key = "job/" + job

    def on_state(state):
        while pos[0] < len(actions) \
                and _due(t, "job", actions[pos[0]], state):
            a = actions[pos[0]]
            pos[0] += 1
            # The drivers act on the named job: the run that carries the
            # life, not necessarily the world's main job. A driver whose
            # answer it cannot prove records its failure and raises: the
            # life keeps walking (the case keeps the driver's check).
            try:
                way = w.act(a, job=job)
            except CaseError:
                skipped.append("%s (the %s way refused it)"
                               % (a, w.last_way))
                continue
            performed.append((a, way))
            ent = next((x for x in t.TRANSITIONS
                        if x["resource"] == "job" and x["action"] == a
                        and x["from"] == state), None)
            to = (ent or {}).get("to") or state
            if to != state:
                settle = time.time() + (15.0 if fake else 120.0)
                interval = 0.5 if fake else 2.0
                while time.time() < settle \
                        and _job_now(ctx, job, ns) != to:
                    time.sleep(interval)
            new = _job_now(ctx, job, ns)
            _seen(ctx, "job", a, state, to, key, new)
            if new == to:
                em[0] = to

    _watch_job(ctx, job, key, em, 15.0 if fake else 300.0,
               0.5 if fake else 2.0, on_state=on_state)
    for a in actions[pos[0]:]:
        skipped.append("%s (the run ended %s)"
                       % (a, _job_now(ctx, job, ns) or "unseen"))


def _life_end(ctx, w, tag, job, life, fake, performed, skipped, extra_jobs):
    """The drawn end actions on the finished job: each on the job's own
    terminal state when it is due; a re-run's transitions are observed on
    the same key, where they pair with the run's end."""
    ns = ctx.env.namespace
    t = _transitions()
    budget = 15.0 if fake else 300.0
    interval = 0.5 if fake else 2.0
    key = "job/" + job
    # The end actions act on the finished job; offline the cron child is
    # admitted but never finished, so here they are noted, not performed.
    if fake and _job_now(ctx, job, ns) not in _JOB_TERMINAL:
        for a in life["end"]:
            skipped.append("%s (the job never reached a terminal state)" % a)
        return
    for a in life["end"]:
        cur = _job_now(ctx, job, ns)
        if not _due(t, "job", a, cur):
            skipped.append("%s (the job ended %s)" % (a, cur or "unseen"))
            continue
        try:
            way = w.act(a, job=job)
        except CaseError:
            # The driver recorded its failure; the action did not happen,
            # so there is no re-run to watch: noted, and the walk goes on.
            skipped.append("%s (the %s way refused it)" % (a, w.last_way))
            continue
        performed.append((a, way))
        if a == "retry":
            new = _watch_job(ctx, job, key, [cur], budget, interval,
                             stop_on=lambda s: s not in _JOB_TERMINAL,
                             stop_at_terminal=False)
            if new and new not in _JOB_TERMINAL:
                _seen(ctx, "job", "retry", cur, "Queued", key, new)
                _watch_job(ctx, job, key, [new], budget, interval)
            else:
                # The retry did not move the job (held or refused): applied.
                _seen(ctx, "job", "retry", cur, "Queued", key, cur)
        elif a == "fork":
            _seen(ctx, "job", "fork", cur, cur, key, cur)
            children = ctx.env.cluster.list_labeled(
                "job", ns, "kubeadp.io/forked-from", job)
            for child in children:
                cname = child.get("metadata", {}).get("name", "")
                if not cname or cname in extra_jobs:
                    continue
                extra_jobs.append(cname)
                _wait_terminal(ctx, cname, ns, tag, "fork", fake)
        else:  # review
            _seen(ctx, "job", "review", cur, cur, key, cur)


def _life_session(ctx, w, tag, sess, life, fake, performed, skipped):
    """The drawn session actions while the session is up: observed between
    the product's own phase reads, the run's transitions and the same way."""
    ns = ctx.env.namespace
    t = _transitions()
    actions = life["session"]
    pos = [0]
    em = [""]
    key = "session/" + sess
    last = None
    stable = 0
    deadline = time.time() + (15.0 if fake else 300.0)
    interval = 0.5 if fake else 2.0
    while time.time() < deadline:
        state = _sess_now(ctx, sess, ns)
        if state != last:
            last = state
            stable = 0
            hit = _emit_session(state, em[0])
            if hit:
                _seen(ctx, "session", hit[0], hit[1], state, key, state)
            em[0] = state
        # The watch is done once the state is stable and no drawn action
        # can still be due in it (the table says which states that is).
        stuck = not any(
            _due(t, "session", a.split()[0], state) for a in actions[pos[0]:])
        if state == last and stuck:
            stable += 1
            if stable >= 2:
                break
        else:
            stable = 0
        if pos[0] < len(actions):
            base = actions[pos[0]].split()[0]
            if _due(t, "session", base, state):
                a = actions[pos[0]]
                pos[0] += 1
                try:
                    way = w.act(a)
                except CaseError:
                    skipped.append("%s (the %s way refused it)"
                                   % (a, w.last_way))
                    continue
                performed.append((a, way))
                ent = next((x for x in t.TRANSITIONS
                            if x["resource"] == "session"
                            and x["action"] == base and x["from"] == state),
                           None)
                to = (ent or {}).get("to") or state
                if to != state:
                    settle = time.time() + (15.0 if fake else 120.0)
                    while time.time() < settle \
                            and _sess_now(ctx, sess, ns) != to:
                        time.sleep(interval)
                new = _sess_now(ctx, sess, ns)
                _seen(ctx, "session", base, state, to, key, new)
                if new == to:
                    em[0] = to
                last = new
                continue
        time.sleep(interval)
    for a in actions[pos[0]:]:
        skipped.append("%s (the session was %s)" % (a, last or "unseen"))


def _walk(ctx, engine, world, tag, seed, index):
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

    # The world's life, drawn from the transition table with the seed and
    # the world's index: performed by the FIRST run when the product's
    # state makes each action due; the later runs stay untroubled.
    import plan
    life = plan.life(seed, index, settings, set(c.DRIVERS))
    performed: list = []
    skipped: list = []
    life_done = [False]  # the first run that runs carries the life
    sess_done = [False]

    def next_run():
        nonlocal run_n
        run_n += 1
        kind = "run%d" % run_n
        extra_jobs.append(names["Job"] + "-" + kind)
        ran, _sess = _run_world(ctx, w, tag, kind, model, settings, fake,
                                created, with_session=False,
                                job_overrides=job_overrides,
                                life=None if life_done[0] else life,
                                performed=performed, skipped=skipped,
                                extra_jobs=extra_jobs, life_done=life_done,
                                sess_done=sess_done)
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
                               job_overrides=job_overrides, life=life,
                               performed=performed, skipped=skipped,
                               extra_jobs=extra_jobs, life_done=life_done,
                               sess_done=sess_done)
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

        _run_cron(ctx, w, tag, model, settings, fake, created, life=life,
                  performed=performed, skipped=skipped, life_done=life_done,
                  extra_jobs=extra_jobs)
        if life["session"] and not sess_done[0]:
            skipped.extend("%s (the world's session never ran)" % a
                           for a in life["session"])
        if not life_done[0]:
            skipped.extend("%s (the world's run never started)" % a
                           for a in life["live"] + life["end"])
        _integrity(ctx, w, tag, "end")
        ctx.summary += "; invariants held after every step"
        if performed or skipped:
            life_txt = []
            if performed:
                life_txt.append("performed " + ", ".join(
                    "%s by %s" % (a, way) for a, way in performed))
            if skipped:
                life_txt.append("missed " + ", ".join(skipped))
            ctx.summary += "; life: " + ", ".join(life_txt)
        for jn in extra_jobs:
            cleanup.add(lambda j=jn: ctx.env.cluster.delete_job(j, ns),
                        "delete job " + jn)


def _make(i, world, seed):
    def _run(ctx, engine):
        _walk(ctx, engine, world, "w%02d" % i, seed, i)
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
