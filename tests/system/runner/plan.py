# Copyright Contributors to the kubeadp project
"""The world plan: draw the still-open setting pairs and triples into worlds.

The coverage records say which dimension value pairs and triples of core
settings the passing cases already carried. The plan draws the OPEN ones
into "worlds" - a world is the settings of ONE run of the settings walker
(its project, template, agent, job, session and cron job). A run records
every pair and triple its objects carry, so the worlds are drawn to carry
as many of the still-open points as few runs allow.

One world is one candidate setting set: per world the planner draws a
handful of random candidates and keeps the one that carries the most open
points not carried by the worlds kept so far. The result is deterministic
for one seed and one coverage state; the seed is printed and written to
plan.json, so the same seed repeats the same plan.
"""
from __future__ import annotations

import glob
import json
import os
import random
import sys

_MODEL = None


def model():
    """The dimensions module (tests/system/model)."""
    global _MODEL
    if _MODEL is None:
        path = os.path.join(os.path.dirname(os.path.abspath(__file__)),
                            os.pardir, "model")
        if path not in sys.path:
            sys.path.insert(0, path)
        import dimensions
        _MODEL = dimensions
    return _MODEL


def _coverage():
    """The coverage module (tests/system): the one place the universe lives."""
    import importlib
    path = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
    if path not in sys.path:
        sys.path.insert(0, path)
    return importlib.import_module("coverage")


# A jobs-only agent takes no session object, so a world never carries a
# session dimension next to hosts=jobs (the refusals of J16/J21 prove the
# hosting rule itself).
SESSION_DIMS = {"access-of-run", "remote-control", "session-share"}

_FAULTS = None


def _faults() -> dict:
    """The fault table (model/rows/agents.py FAULTS) keyed by scenario:
    the expected outcome of a fault world."""
    global _FAULTS
    if _FAULTS is None:
        model()
        import importlib
        import contract
        # load() registers the area files in sys.modules (once); the plan
        # builds before the journeys load the contract, so it must not
        # assume the registration is there yet.
        contract.load()
        rows = importlib.import_module("model_rows_agents")
        _FAULTS = {e["scenario"]: e for e in rows.FAULTS}
    return _FAULTS


def _fits(slot, dim, val):
    """Whether a value may be placed next to the settings already drawn."""
    if dim in slot and slot[dim] != val:
        return False
    if dim == "hosts" and val == "jobs" and any(
            sd in slot for sd in SESSION_DIMS):
        return False
    if dim in SESSION_DIMS and slot.get("hosts", "both") == "jobs":
        return False
    # CEL grants-require-sandbox: path grants only run in a sandbox, so a
    # world that grants paths enables the sandbox with them.
    if dim == "sandbox-access" and val != "none" and slot.get(
            "sandbox", "off") != "on":
        return False
    if dim == "sandbox" and val == "off" and slot.get(
            "sandbox-access", "none") not in (None, "none"):
        return False
    # A deletion policy only exists on a persisted agent: with
    # persistence off the CRD carries no deletion policy at all.
    if dim == "deletion-policy" and slot.get(
            "persistence", "off") != "on":
        return False
    if dim == "persistence" and val == "off" and \
            "deletion-policy" in slot:
        return False
    # A fault scenario that only runs on one engine (its FAULTS entry
    # names it) may sit next to that engine or next to no engine.
    if dim == "fault" and val != "none":
        eng = (_faults().get(val) or {}).get("engine")
        if eng and slot.get("engine") not in (None, eng):
            return False
    if dim == "engine" and slot.get("fault", "none") != "none":
        eng = (_faults().get(slot["fault"]) or {}).get("engine")
        if eng and val != eng:
            return False
    return True


def _settle(slot):
    """Complete the settings a value needs (grants need a sandbox)."""
    if slot.get("sandbox-access", "none") != "none":
        slot.setdefault("sandbox", "on")
    if "deletion-policy" in slot:
        slot.setdefault("persistence", "on")
    # A fault scenario that only runs on one engine takes that engine
    # when the world drew none.
    fault = slot.get("fault", "none")
    if fault != "none":
        eng = (_faults().get(fault) or {}).get("engine")
        if eng:
            slot.setdefault("engine", eng)
    return slot


def covered_points(record_dirs):
    """The pair and triple points the passing runs already carried."""
    cov = {"pair": set(), "triple": set()}
    for d in record_dirs or ():
        for p in glob.glob(os.path.join(d, "*.json")):
            try:
                with open(p) as fh:
                    data = json.load(fh)
            except (OSError, ValueError):
                continue
            c = data.get("covered") or {}
            cov["pair"].update(c.get("pair") or [])
            cov["triple"].update(c.get("triple") or [])
    return cov


def open_points(record_dirs):
    """The pair and triple points no passing run carried yet.

    The runtime is not a setting of a world: the pass carries it (the
    harness injects it into every Agent it applies), so the runtime pairs
    are not drawn here; every other setting of a world is proven on both
    runtimes by the same world.
    """
    upairs, utriples = _universe()
    cov = covered_points(record_dirs)
    return {"pair": upairs - cov["pair"], "triple": utriples - cov["triple"]}


def _target(record_dirs):
    open_pts = open_points(record_dirs)
    return {("pair", p) for p in open_pts["pair"]} | \
        {("triple", t) for t in open_pts["triple"]}


_UNIVERSE = None


def _sweep_carries(p):
    """Does the sweep carry this pair point?

    The sweep drives its objects over REST in the case's own role (admin),
    and its cron child runs are recorded with caller=cronjob by the label
    override in the recorder. Every other caller and every other role is
    recorded by the caller journeys (j10, j66-j72), which set their own
    run context - so those pair points are theirs to carry, not the sweep's.
    """
    for side in p.split("+"):
        name, val = side.split("=", 1)
        if name == "caller" and val not in ("rest", "cronjob"):
            return False
        if name == "caller-role" and val != "admin":
            return False
    return True


def _universe():
    """(pair universe, triple universe) for the settings of one run.

    Pairs are the list's allowed pairs without the runtime (the runtime is
    carried by the pass, not set by a world, and runtime=default is the
    absent default, not a value of the list) and without the caller/role
    slices the sweep cannot carry (_sweep_carries). Triples are the
    catalogue's core-setting triples.
    """
    global _UNIVERSE
    if _UNIVERSE is None:
        d = model()
        _UNIVERSE = (
            set(p for p in d.allowed_pairs()
                if "runtime=" not in p and _sweep_carries(p)),
            set(_coverage().triples()),
        )
    return _UNIVERSE


def _view(workload, agent, project, model, caller="rest"):
    """The merged dimension view the recorder would record for ONE run."""
    dims = model.merge_run(workload, agent, project)
    # The run context of the sweep: the objects are driven over REST by the
    # case's own role (admin), which is what _record_pairs sets onto every
    # merged run; the cron child runs are recorded as caller=cronjob.
    dims.setdefault("caller", caller)
    dims.setdefault("caller-role", "admin")
    return {k: v for k, v in dims.items() if v}


def points_of(world):
    """The pair and triple points ONE world's run carries.

    The prediction goes through the same code the product data goes
    through: the walker's objects (spec_patch of the world's settings) are
    merged with model merge_run exactly the way the recorder merges the
    stored objects, so the plan's figure is what the run records.
    """
    d = model()
    engine = world.get("engine", "opencode")
    agent_spec = {"engine": engine, "projects": [{"name": "p"}],
                  "teamRef": {"name": "journeys"}, "workspaceDir": "/workspace"}
    agent_spec.update(d.spec_patch("Agent", world))
    project_spec = {"displayName": "w"}
    project_spec.update(d.spec_patch("Project", world))
    agent = {"kind": "Agent", "spec": agent_spec}
    project = {"kind": "Project", "spec": project_spec}

    views = []
    job_spec = {"agentRef": {"name": "a"}, "project": "p", "model": "m"}
    job_spec.update(d.spec_patch("Job", world))
    views.append(_view({"kind": "Job", "spec": job_spec}, agent, project, d))
    if world.get("hosts", "both") in ("sessions", "both"):
        sspec = {"acceptTerms": True, "agentName": "a", "project": "p",
                 "model": "m"}
        sspec.update(d.spec_patch("AgentSession", world))
        views.append(_view({"kind": "AgentSession", "spec": sspec},
                           agent, project, d))
    if "cron-concurrency" in world or "suspend" in world:
        cspec = dict(d.spec_patch("CronJob", world))
        cspec["jobTemplate"] = {"spec": d.spec_patch("Job", world)}
        # The CronJob object is created over REST (caller=rest) and the
        # child run carries the settings its job template materializes;
        # the template's values outrank the run defaults, and the child
        # run is recorded as caller=cronjob by the label override in the
        # recorder.
        views.append(_view({"kind": "CronJob", "spec": cspec},
                           agent, project, d))
        cdims = _view({"kind": "CronJob", "spec": cspec},
                      agent, project, d, caller="cronjob")
        for k, v in d.extract(
                {"kind": "Job", "spec": d.spec_patch("Job", world)}).items():
            cdims[k] = v
        views.append(cdims)

    upairs, utriples = _universe()
    pts = set()
    for dims in views:
        vals = sorted(dims.items())
        for i, (da, va) in enumerate(vals):
            for db, vb in vals[i + 1:]:
                a, b = sorted(("%s=%s" % (da, va), "%s=%s" % (db, vb)))
                p = "%s+%s" % (a, b)
                if p in upairs:
                    pts.add(("pair", p))
        for t in d.triples_of(dims):
            if t in utriples:
                pts.add(("triple", t))
    return pts


def _candidate(rng, dims):
    """One random world: a handful of settable dimensions with drawn values.

    A drawn value that is the dimension's absent default is omitted (the
    run then carries the default through ABSENT_DEFAULTS, the recorded
    pairs include it, and spec_patch has nothing to set).
    """
    names = [n for n in dims.SETTABLE if n != "runtime"]
    cand: dict = {}
    # Dense worlds: most of the settable dimensions, each with a drawn
    # value. Density is what carries pairs - a world with k dimensions
    # carries C(k, 2) of them - and the value draws keep the worlds apart.
    for n in rng.sample(names, rng.randint(8, min(20, len(names)))):
        vals = list(dims.SETTABLE[n])
        absent = getattr(dims, "ABSENT_DEFAULTS", {}).get(n)
        if absent and absent not in vals:
            vals = vals + [absent]
        v = rng.choice(vals)
        if v == absent:
            continue
        if not _fits(cand, n, v):
            continue
        cand[n] = v
    if cand and any(d in SESSION_DIMS for d in cand) and \
            cand.get("hosts", "both") == "jobs":
        del cand["hosts"]
        cand["hosts"] = "sessions"
    _settle(cand)
    return cand


def draw_worlds(seed: int, record_dirs, max_worlds: int = 96,
                candidates: int = 40):
    """Worlds carrying the open pair and triple points of the settings.

    Per world, `candidates` random setting sets are drawn and the one that
    carries the most open points not carried by the worlds kept so far is
    kept; drawing stops when no candidate carries an open point.
    Deterministic for one seed and one coverage state.
    """
    dims = model()
    target = _target(record_dirs)
    rng = random.Random(seed)
    worlds = []
    carried = set()
    for _ in range(max_worlds):
        best, best_gain = None, 0
        for _i in range(candidates):
            cand = _candidate(rng, dims)
            gain = len(points_of(cand) & (target - carried))
            if gain > best_gain:
                best, best_gain = cand, gain
        if best is None or best_gain == 0:
            break
        worlds.append(best)
        carried |= points_of(best) & target
    return worlds


def plan_stats(worlds, record_dirs):
    """(open points, points the worlds carry) - the plan's figure."""
    open_pts = open_points(record_dirs)
    total = sum(len(v) for v in open_pts.values())
    want = {("pair", p) for p in open_pts["pair"]} | \
        {("triple", t) for t in open_pts["triple"]}
    have = {pt for w in worlds for pt in points_of(w)} & want
    return total, len(have)


def _transitions():
    model()  # tests/system/model on the path
    import transitions as t

    return t


# The life's actions, by the moment they are due. The live ones disturb
# the run while it is in a non-terminal state; the end ones act on the
# finished run; the session ones on the world's session. stop, kill and
# interrupt are not in the life: they end the run with a worker state
# (stopped, killed, incomplete) that the walk's terminal check - the
# worker done - does not expect, and their transitions are the job of
# the dedicated journeys. A pause in the drawn life always gets its
# resume right after it, so the run still reaches its end.
_LIFE_LIVE = ("message", "pause")
_LIFE_END = ("retry", "fork", "review")
_LIFE_SESSION = ("start session", "stop session", "message session")


def life(seed: int, index: int, settings: dict, driver_names) -> dict:
    """The order of one world's life, drawn with the seed from the
    transition table (model/transitions.py): the table's actions that
    have a registered driver, in a deterministic order (the same seed
    and index repeat it). Returns the live actions, the end actions and
    the session actions, each in the drawn order. The walker performs
    each action when the product's state makes it due and notes the
    ones whose moment never came."""
    import random

    t = _transitions()
    have = set(driver_names)
    tab = {a["action"] for a in t.ALLOWED + t.TRANSITIONS
           if a["resource"] == "job"}
    rng = random.Random("life %d %d" % (seed, index))
    live = [a for a in _LIFE_LIVE if a in tab and a in have]
    rng.shuffle(live)
    if "pause" in live:
        if "resume" in have:
            live.insert(live.index("pause") + 1, "resume")
        else:
            live.remove("pause")  # a paused run never reaches its end
    end = [a for a in _LIFE_END if a in tab and a in have]
    rng.shuffle(end)
    sess = []
    if settings.get("hosts", "both") in ("sessions", "both"):
        stabs = {a["action"] for a in t.ALLOWED + t.TRANSITIONS
                 if a["resource"] == "session"}
        sess = [a for a in _LIFE_SESSION
                if a.split()[0] in stabs and a in have]
        rng.shuffle(sess)
    return {"live": live, "end": end, "session": sess}


def _carried_triples(worlds):
    """The triple points the given worlds carry (the prediction through
    points_of, as in the plan)."""
    out = set()
    for w in worlds:
        for p in points_of(w):
            if p[0] == "triple":
                out.add(p[1])
    return out


def _fits_reason(slot, name, val):
    """Why the sweep's construction rules refuse this value next to the
    slot already drawn (None when it fits); the same rules _fits applies,
    named, so a refused triple is listed with its refusing rule."""
    if name in SESSION_DIMS and slot.get("hosts") == "jobs":
        return "the session's settings ride on a session-hosting agent (hosts=jobs)"
    if name == "hosts" and val == "jobs" and any(n in SESSION_DIMS for n in slot):
        return "the session's settings ride on a session-hosting agent (hosts=jobs)"
    if name == "sandbox-access" and val != "none" and slot.get("sandbox") == "off":
        return "sandbox-access is proven only with a sandbox"
    if name == "sandbox" and val == "off" and slot.get("sandbox-access", "none") != "none":
        return "sandbox-access is proven only with a sandbox"
    if name == "deletion-policy" and slot.get("persistence") == "off":
        return "deletion-policy is proven only with persistence"
    if name == "persistence" and val == "off" and "deletion-policy" in slot:
        return "deletion-policy is proven only with persistence"
    if name == "fault" and val != "none":
        eng = (_faults().get(val) or {}).get("engine")
        if eng and slot.get("engine") not in (None, eng):
            return "the fault %s runs only on %s" % (val, eng)
    if name == "engine" and slot.get("fault", "none") != "none":
        eng = (_faults().get(slot["fault"]) or {}).get("engine")
        if eng and val != eng:
            return "the fault %s runs only on %s" % (slot["fault"], eng)
    return None


def _triple_world(d, t):
    """One world built backwards from a triple: the triple's own values
    are the world's settings. (world, None), or (None, reason) when no
    world can carry the triple."""
    dims = {}
    for side in t.split(" + "):
        name, val = side.split("=", 1)
        dims[name] = val
    for name, val in sorted(dims.items()):
        if name not in d.SETTABLE:
            return None, "dimension %s is not a setting of the sweep" % name
        pool = list(d.SETTABLE[name])
        absent = getattr(d, "ABSENT_DEFAULTS", {}).get(name)
        if absent and absent not in pool:
            pool = pool + [absent]
        if val not in pool:
            return None, "value %s=%s is not settable by the sweep" % (name, val)
    settings = {}
    for name in sorted(dims):
        val = dims[name]
        absent = getattr(d, "ABSENT_DEFAULTS", {}).get(name)
        if val == absent:
            continue
        why = _fits_reason(settings, name, val)
        if why:
            return None, why
        settings[name] = val
    _settle(settings)
    # The built world must actually carry the triple: a value that is
    # the absent default of its dimension is not recorded by a run that
    # leaves the setting unset, and the views must hold the triple's
    # three dimensions together.
    if ("triple", t) not in points_of(settings):
        absent = [s for s in t.split(" + ")
                  if getattr(d, "ABSENT_DEFAULTS", {}).get(s.split("=", 1)[0])
                  == s.split("=", 1)[1]]
        if absent:
            return None, ("the value %s is the absent default of its "
                          "dimension and a run that leaves the setting "
                          "unset does not record it" % absent[0])
        return None, "the world built from the triple does not carry it"
    return settings, None


def targeted_worlds(worlds, record_dirs):
    """The rare rest: one world per open triple the given worlds left
    open, built backwards from the triple's own values instead of by
    chance. Several triples that settle to one world's settings take
    that one world."""
    d = model()
    residue = sorted(open_points(record_dirs)["triple"]
                     - _carried_triples(worlds))
    by_settings = {}
    for t in residue:
        w, _why = _triple_world(d, t)
        if w is not None:
            by_settings.setdefault(tuple(sorted(w.items())), w)
    return [w for _k, w in sorted(by_settings.items())]


def refused_triples(worlds, record_dirs):
    """The open triples no world can carry, each with the rule that
    refuses it (the report lists them; when a case sees the product
    refuse such a combination, that refusal is its proof)."""
    d = model()
    residue = sorted(open_points(record_dirs)["triple"]
                     - _carried_triples(worlds))
    out = []
    for t in residue:
        _w, why = _triple_world(d, t)
        if _w is None:
            out.append([t, why])
    return out
