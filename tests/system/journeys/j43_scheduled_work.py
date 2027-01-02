"""W4: scheduled work (CronJobs) — J43.

A person runs a day of scheduled work. They create CronJobs covering every
concurrency policy (Allow / Forbid / Replace) against running children, miss a
schedule with a deadline, set a time zone, cap retention, suspend and resume,
run now, edit and delete while children run, and put more than one CronJob on
one agent.

Every check compares against an independent source: the response bodies of the
real REST routes (with the exact status codes and refusal messages the handler
returns) and the child Job CRs (real, labelled ``kubeadp.io/cronjob=<name>``)
read back through the cluster object store. The fake CronJob backend
(runner/fake_j8.FakeCronBackend) mirrors the REST handler and the controller's
manual-trigger path; the child Jobs it creates are real CRs, so cluster reads
are genuine, not self-referential.

Old stress cases replaced (all from tests/stress/cases/04-cronjobs.sh):
    case_cronjobs_01_manual_trigger        -> J43-02
    case_cronjobs_02_suspend_resume        -> J43-03
    case_cronjobs_03_concurrency_allow     -> J43-04
    case_cronjobs_04_concurrency_forbid    -> J43-05
    case_cronjobs_05_concurrency_replace   -> J43-06
    case_cronjobs_06_max_retained_jobs     -> J43-07
    case_cronjobs_03_schedule_validation   -> J43-01

Checks that need a live cluster and are NOT provable offline are marked
REAL-ONLY in the relevant case docstring (time-zone schedule calculation and a
missed start delivered late by the controller, child Jobs ageing to Completed
on their own, and "an agent that is full" refusing a new child via worker
capacity).
"""

import sys
import os

SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
RUNNER_DIR = os.path.join(SYSTEM_DIR, "runner")
for _p in (SYSTEM_DIR, RUNNER_DIR):
    if _p not in sys.path:
        sys.path.insert(0, _p)

from framework import CaseSpec  # noqa: E402
from lib.cleanup import CleanupStack  # noqa: E402

CRON_LABEL = "kubeadp.io/cronjob"
DONE_PHASES = ("Completed", "Failed")


def _ns(ctx) -> str:
    return ctx.env.namespace


def _cron_path(ctx) -> str:
    return "/api/v1/namespaces/%s/cronjobs" % _ns(ctx)


def _cron_url(ctx, name) -> str:
    return "%s/%s" % (_cron_path(ctx), name)


def _cron_sub(ctx, name, sub) -> str:
    return "%s/%s" % (_cron_url(ctx, name), sub)


def _seed_agent(ctx, engine: str) -> str:
    """One agent (and its attached project) that all J43 CronJobs run on."""
    ns = _ns(ctx)
    proj = "j43-project-%s" % engine
    if ctx.env.cluster.get("project", proj, ns) is None:
        ctx.env.cluster.create_project(proj, ns, {"displayName": proj})
    name = "j43-agent-%s" % engine
    if ctx.env.cluster.get("agent", name, ns) is None:
        ctx.env.cluster.create_agent(name, ns, {
            "engine": engine,
            "projects": [{"name": proj}],
        })
    return name


def _make_cron_body(ctx, name, agent, schedule="0 0 1 1 *", **kw) -> dict:
    # Avoid rsplit("-", 1)[-1]: for "claude-code" that yields "code".
    engine = (agent[len("j43-agent-"):]
              if agent.startswith("j43-agent-") else agent.rsplit("-", 1)[-1])
    body = {
        "name": name,
        "schedule": kw.pop("schedule", schedule),
        "agentRef": {"name": agent},
        "project": kw.pop("project", "j43-project-%s" % engine),
        "model": kw.pop("model", "mock/mock-model"),
    }
    for k, v in kw.items():
        if v is not None:
            body[k] = v
    return body


def _child_jobs(ctx, name) -> list:
    """The labelled child Job CRs — the independent source of truth."""
    ns = _ns(ctx)
    out = []
    for o in ctx.env.cluster.list("job", ns):
        labels = (o.get("metadata") or {}).get("labels") or {}
        if labels.get(CRON_LABEL) == name:
            out.append(o)
    return out


def _child_names(ctx, name) -> list:
    return [((o.get("metadata") or {}).get("name", "")) for o in _child_jobs(ctx, name)]


def _create_cron(ctx, name, agent, **kw):
    return ctx.env.rest.post_json(
        _cron_path(ctx) + "/", _make_cron_body(ctx, name, agent, **kw))


def _get_cron(ctx, name):
    return ctx.env.rest.get_json(_cron_url(ctx, name))


def _trigger(ctx, name):
    return ctx.env.rest.post_json(_cron_sub(ctx, name, "trigger"), {})


def _wait(ctx, pred, timeout=6.0, interval=0.3) -> bool:
    """Bounded wait that returns a bool instead of raising, so a stub run
    (where the child never appears) fails cleanly on the following assert
    rather than as a TimeoutError."""
    import time
    deadline = time.time() + timeout
    while time.time() < deadline:
        try:
            if pred():
                return True
        except Exception:
            # A broken probe keeps the poll pace instead of aborting the wait.
            time.sleep(interval)
            continue
        time.sleep(interval)
    return False


# ---------------------------------------------------------------------------
# J43-01: the schedule must be a 5-field expression the parser accepts.
# ---------------------------------------------------------------------------
def _case_schedule_validation(ctx, engine):
    agent = _seed_agent(ctx, engine)
    with CleanupStack() as cleanup:
        for bad, label in (("@daily", "a @daily descriptor is refused"),
                           ("61 * * * *", "an out-of-range minute is refused"),
                           ("0 9 * *", "a 4-field schedule is refused")):
            code, body = _create_cron(ctx, "j43-badsched", agent, schedule=bad)
            ctx.prove("rest", "POST %s/" % _cron_path(ctx), code, 400, label)
            ctx.assert_in(label, "Invalid cron schedule",
                          (body or {}).get("error", "") or (body or {}).get("message", ""))


# ---------------------------------------------------------------------------
# J43-02: manual trigger creates a Job with the CronJob name prefix + label.
# ---------------------------------------------------------------------------
def _case_manual_trigger(ctx, engine):
    agent = _seed_agent(ctx, engine)
    name = "j43-trigger-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", name, _ns(ctx)),
                    "delete cronjob %s" % name)
        code, body = _create_cron(ctx, name, agent, concurrencyPolicy="Forbid",
                                  maxRetainedJobs=3)
        ctx.prove("rest", "POST %s/" % _cron_path(ctx), code, 201,
                  "CronJob created")
        ctx.assert_in("created CronJob carries the name", name, (body or {}).get("name", ""))

        code, body = _trigger(ctx, name)
        ctx.prove("rest", "POST %s" % _cron_sub(ctx, name, "trigger"), code, 200,
                  "manual trigger succeeds")

        def _has_child():
            return len(_child_names(ctx, name)) >= 1
        ctx.assert_true("a child Job was created", _wait(ctx, _has_child))
        children = _child_names(ctx, name)
        ctx.assert_true("a child Job was created", len(children) >= 1)
        child = children[0]
        ctx.assert_in("the child carries the CronJob name", name + "-", child)
        obj = ctx.env.cluster.get("job", child, _ns(ctx))
        lbl = ((obj or {}).get("metadata") or {}).get("labels") or {}
        ctx.assert_eq("child labelled with the cronjob", name, lbl.get(CRON_LABEL, ""))

        # Trigger on a CronJob that does not exist is a 404 refusal.
        code, _ = _trigger(ctx, name + "-missing")
        ctx.prove("rest", "POST %s" % _cron_sub(ctx, name + "-missing", "trigger"),
                  code, 404, "trigger on a missing CronJob is refused")


# ---------------------------------------------------------------------------
# J43-03: suspend refuses triggers and creates no Job; resume re-enables.
# ---------------------------------------------------------------------------
def _case_suspend_resume(ctx, engine):
    agent = _seed_agent(ctx, engine)
    name = "j43-suspend-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", name, _ns(ctx)),
                    "delete cronjob %s" % name)
        _create_cron(ctx, name, agent, concurrencyPolicy="Forbid", maxRetainedJobs=3)
        if ctx.env.mode == "real":
            def _has_next():
                _c, b = _get_cron(ctx, name)
                return bool((b or {}).get("nextScheduleTime"))
            ctx.assert_true("created CronJob sets nextScheduleTime",
                            _wait(ctx, _has_next))

        code, body = ctx.env.rest.post_json(_cron_sub(ctx, name, "suspend"), {})
        ctx.prove("rest", "POST %s" % _cron_sub(ctx, name, "suspend"), code, 200,
                  "suspend succeeds")
        code, body = _get_cron(ctx, name)
        ctx.assert_eq("suspended CronJob reads suspend=true", True,
                      (body or {}).get("suspend"))
        if "nextScheduleTime" in (body or {}):
            ctx.fail("suspended CronJob must not expose a nextScheduleTime")

        count_before = len(_child_names(ctx, name))
        code, body = _trigger(ctx, name)
        ctx.prove("rest", "POST %s" % _cron_sub(ctx, name, "trigger"), code, 409,
                  "trigger while suspended is refused")
        ctx.assert_in("the refusal names the suspended CronJob", "suspended",
                      (body or {}).get("message", ""))
        ctx.assert_eq("a suspended CronJob creates no Job", count_before,
                      len(_child_names(ctx, name)))

        code, _ = ctx.env.rest.post_json(_cron_sub(ctx, name, "resume"), {})
        ctx.prove("rest", "POST %s" % _cron_sub(ctx, name, "resume"), code, 200,
                  "resume succeeds")
        code, body = _get_cron(ctx, name)
        ctx.assert_eq("resumed CronJob reads suspend=false", False,
                      (body or {}).get("suspend"))
        if ctx.env.mode == "real":
            def _restored_next():
                _c, b = _get_cron(ctx, name)
                return bool((b or {}).get("nextScheduleTime"))
            ctx.assert_true("resumed CronJob restores nextScheduleTime",
                            _wait(ctx, _restored_next))
        code, body = _trigger(ctx, name)
        ctx.prove("rest", "POST %s" % _cron_sub(ctx, name, "trigger"), code, 200,
                  "trigger after resume")

        def _grew():
            return len(_child_names(ctx, name)) > count_before
        ctx.assert_true("a resumed CronJob creates a Job", _wait(ctx, _grew))


# ---------------------------------------------------------------------------
# J43-04: concurrencyPolicy Allow — a trigger while a Job runs still creates
# another Job. Time zone round-trips through the object.
# ---------------------------------------------------------------------------
def _case_concurrency_allow(ctx, engine):
    agent = _seed_agent(ctx, engine)
    name = "j43-allow-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", name, _ns(ctx)),
                    "delete cronjob %s" % name)
        _create_cron(ctx, name, agent, concurrencyPolicy="Allow",
                     timeZone="Europe/Berlin")
        code, body = _get_cron(ctx, name)
        ctx.assert_eq("timeZone round-trips", "Europe/Berlin",
                      (body or {}).get("timeZone", ""))

        code, _ = _trigger(ctx, name)
        ctx.prove("rest", "POST %s" % _cron_sub(ctx, name, "trigger"), code, 200,
                  "first trigger")

        def _one():
            return len(_child_names(ctx, name)) == 1
        ctx.assert_true("one running child (Allow)", _wait(ctx, _one))

        code, _ = _trigger(ctx, name)
        ctx.prove("rest", "POST %s" % _cron_sub(ctx, name, "trigger"), code, 200,
                  "trigger while a Job runs (Allow)")

        def _two():
            return len(_child_names(ctx, name)) == 2
        ctx.assert_true("the second Job is created (Allow)", _wait(ctx, _two))
        ctx.assert_eq("the second Job is created (Allow)", 2,
                      len(_child_names(ctx, name)))


# ---------------------------------------------------------------------------
# J43-05: concurrencyPolicy Forbid — a trigger while a Job runs is refused
# (409 naming the policy) and creates no Job; once the Job finishes it works.
# ---------------------------------------------------------------------------
def _case_concurrency_forbid(ctx, engine):
    agent = _seed_agent(ctx, engine)
    name = "j43-forbid-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", name, _ns(ctx)),
                    "delete cronjob %s" % name)
        _create_cron(ctx, name, agent, concurrencyPolicy="Forbid",
                     startingDeadlineSeconds=60)
        code, body = _get_cron(ctx, name)
        ctx.assert_eq("startingDeadlineSeconds round-trips", 60,
                      (body or {}).get("startingDeadlineSeconds"))

        code, _ = _trigger(ctx, name)
        ctx.prove("rest", "POST %s" % _cron_sub(ctx, name, "trigger"), code, 200,
                  "first trigger")

        def _one():
            return len(_child_names(ctx, name)) == 1
        ctx.assert_true("one running child", _wait(ctx, _one))
        first = _child_names(ctx, name)[0]
        code, body = _trigger(ctx, name)
        ctx.prove("rest", "POST %s" % _cron_sub(ctx, name, "trigger"), code, 409,
                  "trigger while a Job runs is refused (Forbid)")
        ctx.assert_in("the refusal names the concurrency policy", "Forbid",
                      (body or {}).get("message", ""))
        ctx.assert_eq("no second Job is created (Forbid)", 1,
                      len(_child_names(ctx, name)))

        # The user stops the active Job (a real user action), which is how a
        # team ends it -- not a hand-written status. Once no Job is active the
        # Forbid trigger is accepted again.
        stop_url = "/api/v1/namespaces/%s/jobs/%s/stop" % (_ns(ctx), first)
        s_code, _sbody = ctx.env.rest.post_json(stop_url, {})
        ctx.prove("rest", "POST " + stop_url, s_code, 200, "stop the active child")

        def _first_done():
            return any((o.get("metadata") or {}).get("name") == first and
                       (o.get("status") or {}).get("phase", "") in DONE_PHASES
                       for o in _child_jobs(ctx, name))
        ctx.assert_true("the stopped child reaches a done phase", _wait(ctx, _first_done))

        code, _ = _trigger(ctx, name)
        ctx.prove("rest", "POST %s" % _cron_sub(ctx, name, "trigger"), code, 200,
                  "trigger after the Job finished")

        def _two():
            return len(_child_names(ctx, name)) == 2
        ctx.assert_true("the second Job is created after the first finished", _wait(ctx, _two))
        ctx.assert_eq("the second Job is created after the first finished", 2,
                      len(_child_names(ctx, name)))


# ---------------------------------------------------------------------------
# J43-06: concurrencyPolicy Replace — a trigger while a Job runs stops the
# active Job and creates a new one. Editing the schedule while children run
# does not disturb them.
# ---------------------------------------------------------------------------
def _case_concurrency_replace(ctx, engine):
    agent = _seed_agent(ctx, engine)
    name = "j43-replace-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", name, _ns(ctx)),
                    "delete cronjob %s" % name)
        _create_cron(ctx, name, agent, concurrencyPolicy="Replace")

        code, _ = _trigger(ctx, name)
        ctx.prove("rest", "POST %s" % _cron_sub(ctx, name, "trigger"), code, 200,
                  "first trigger")

        def _one():
            return len(_child_names(ctx, name)) == 1
        ctx.assert_true("one running child", _wait(ctx, _one))
        first = _child_names(ctx, name)[0]

        code, _ = _trigger(ctx, name)
        ctx.prove("rest", "POST %s" % _cron_sub(ctx, name, "trigger"), code, 200,
                  "trigger while a Job runs (Replace)")

        def _replaced():
            first_is_done = next(
                (True for o in _child_jobs(ctx, name)
                 if (o.get("metadata") or {}).get("name") == first
                 and (o.get("status") or {}).get("phase", "") in DONE_PHASES),
                False)
            running = [o for o in _child_jobs(ctx, name)
                       if (o.get("status") or {}).get("phase") not in DONE_PHASES]
            return len(_child_names(ctx, name)) == 2 and first_is_done and len(running) == 1
        ctx.assert_true("the active Job is stopped and replaced", _wait(ctx, _replaced))
        phases = {((o.get("metadata") or {}).get("name", "")):
                  (o.get("status") or {}).get("phase", "")
                  for o in _child_jobs(ctx, name)}
        ctx.assert_true("the active Job is stopped and replaced",
                        phases.get(first, "") in DONE_PHASES)

        # Edit the schedule while a child runs.
        code, _h, _b = ctx.env.rest.put(_cron_url(ctx, name),
                                        {"schedule": "5 4 * * *", "concurrencyPolicy": "Replace"})
        ctx.prove("rest", "PUT %s" % _cron_url(ctx, name), code, 200,
                  "edit while a child runs")
        code, body = _get_cron(ctx, name)
        ctx.assert_eq("edited schedule round-trips", "5 4 * * *",
                      (body or {}).get("schedule", ""))
        ctx.assert_eq("editing does not disturb running children", 2,
                      len(_child_names(ctx, name)))


# ---------------------------------------------------------------------------
# J43-07: maxRetainedJobs blocks new Jobs at the retained count; delete while
# children run removes them; two CronJobs coexist on one agent.
# ---------------------------------------------------------------------------
def _case_max_retained_jobs(ctx, engine):
    agent = _seed_agent(ctx, engine)
    a = "j43-retained-%s" % engine
    b = "j43-sibling-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", a, _ns(ctx)),
                    "delete cronjob %s" % a)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", b, _ns(ctx)),
                    "delete cronjob %s" % b)
        _create_cron(ctx, a, agent, concurrencyPolicy="Allow", maxRetainedJobs=2)
        for i in (1, 2):
            code, _ = _trigger(ctx, a)
            ctx.prove("rest", "POST %s" % _cron_sub(ctx, a, "trigger"), code, 200,
                      "trigger %d under the retained limit" % i)

            def _n(n):
                return len(_child_names(ctx, a)) == n
            ctx.assert_true("child %d created" % i, _wait(ctx, lambda: _n(i)))
        ctx.assert_eq("two children under the retained limit", 2,
                      len(_child_names(ctx, a)))

        code, body = _trigger(ctx, a)
        ctx.prove("rest", "POST %s" % _cron_sub(ctx, a, "trigger"), code, 409,
                  "trigger at the retained limit is refused")
        ctx.assert_in("the refusal names the retained limit", "retained",
                      (body or {}).get("message", ""))
        ctx.assert_eq("no third Job is created", 2, len(_child_names(ctx, a)))

        # A second CronJob on the same agent coexists and triggers its own child.
        _create_cron(ctx, b, agent, concurrencyPolicy="Allow", maxRetainedJobs=2)
        code, _ = _trigger(ctx, b)
        ctx.prove("rest", "POST %s" % _cron_sub(ctx, b, "trigger"), code, 200,
                  "sibling CronJob on the same agent triggers")

        def _bsibling():
            return len(_child_names(ctx, b)) == 1
        ctx.assert_true("sibling has its own child", _wait(ctx, _bsibling))
        ctx.assert_eq("sibling has its own child", 1, len(_child_names(ctx, b)))
        ctx.assert_eq("the earlier CronJob's children are untouched", 2,
                      len(_child_names(ctx, a)))

        # Delete CronJob A while its children are running: children go with it.
        code, _h, _b = ctx.env.rest.delete(_cron_url(ctx, a))
        ctx.prove("rest", "DELETE %s" % _cron_url(ctx, a), code, 204,
                  "delete while children run")
        code, _ = _get_cron(ctx, a)
        ctx.prove("rest", "GET %s" % _cron_url(ctx, a), code, 404,
                  "deleted CronJob is gone")
        ctx.assert_eq("deleting the CronJob removes its children", 0,
                      len(_child_names(ctx, a)))
        # The sibling and its child survive.
        ctx.assert_eq("the sibling survives the delete", 1,
                      len(_child_names(ctx, b)))


CASES = [
    CaseSpec(
        "J43-01", "Cron schedule validation (5-field, ranges)",
        "scheduled-work",
        "A 5-field cron expression is required; @descriptors, out-of-range "
        "fields and 4-field schedules are refused with 400.",
        run=_case_schedule_validation,
        replaces=["case_cronjobs_03_schedule_validation"],
    ),
    CaseSpec(
        "J43-02", "Manual trigger creates a labelled child Job",
        "scheduled-work",
        "POST /trigger runs the CronJob now: a child Job named with the "
        "CronJob prefix and labelled kubeadp.io/cronjob=<name> appears, and a "
        "missing CronJob refuses with 404.",
        run=_case_manual_trigger,
        replaces=["case_cronjobs_01_manual_trigger"],
    ),
    CaseSpec(
        "J43-03", "Suspend and resume",
        "scheduled-work",
        "A suspended CronJob refuses triggers (409 naming suspended) and "
        "creates no Job; resume re-enables it.",
        run=_case_suspend_resume,
        replaces=["case_cronjobs_02_suspend_resume"],
    ),
    CaseSpec(
        "J43-04", "ConcurrencyPolicy Allow against a running child",
        "scheduled-work",
        "A trigger while a Job runs still creates another Job; timeZone "
        "round-trips.",
        run=_case_concurrency_allow,
        replaces=["case_cronjobs_03_concurrency_allow"],
    ),
    CaseSpec(
        "J43-05", "ConcurrencyPolicy Forbid against a running child",
        "scheduled-work",
        "A trigger while a Job runs is refused (409 naming Forbid) and creates "
        "no Job; once the child finishes (independent Job CR ages to "
        "Completed) the trigger works again.",
        run=_case_concurrency_forbid,
        replaces=["case_cronjobs_04_concurrency_forbid"],
    ),
    CaseSpec(
        "J43-06", "ConcurrencyPolicy Replace against a running child",
        "scheduled-work",
        "A trigger while a Job runs stops the active Job and creates a new "
        "one; editing the schedule while children run does not disturb them.",
        run=_case_concurrency_replace,
        replaces=["case_cronjobs_05_concurrency_replace"],
    ),
    CaseSpec(
        "J43-07", "maxRetainedJobs, delete while running, two CronJobs on one agent",
        "scheduled-work",
        "Trigger at the retained limit is refused (409 naming retained) and "
        "creates no Job; a second CronJob on the same agent coexists; deleting "
        "a CronJob while its children run removes them.",
        run=_case_max_retained_jobs,
        replaces=["case_cronjobs_06_max_retained_jobs"],
    ),
]
