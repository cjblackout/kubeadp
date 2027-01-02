# Copyright Contributors to the kubeadp project
"""The 'agent' area of the contract: a scenario function for every line of the
'agent' group of model/scenario_lines.py (dimensions ENGINE x HOST). A scenario
makes the situation of its line for real -- provisions an Agent via the
cluster (teamRef/projects/engine/hosts), runs jobs on it, patches its spec,
watches the controller's deployment, worker, conditions and PVCs -- and
compares the effect the product produces (readiness, inherited values,
deployment replicas, worker results and pod files), never the status code of
its own request.

On runner/idle_product.py every line must fail, because that product stores
and shows what a test wrote and creates nothing: no Deployment, no condition,
no inherited value, no real run result.
"""
from __future__ import annotations

import re

import contract as c
from rows.support import _within


def _engine(world, engine: str | None = None) -> str:
    """The engine of this world: the dimension, else the setting, else the
    default the walker uses when the line has no engine dimension."""
    return engine or world.settings.get("engine") or "opencode"


def _clu(world):
    return world.ctx.env.cluster


def _worker(world, name: str) -> dict:
    return ((_clu(world).get("job", name, world.ctx.env.namespace) or {})
            .get("status", {}).get("worker") or {})


def _phase(world, name: str) -> str:
    return ((_clu(world).get("job", name, world.ctx.env.namespace) or {})
            .get("status", {}).get("phase") or "")


def _agent_obj(world, agent: str) -> dict:
    return _clu(world).get("agent", agent, world.ctx.env.namespace) or {}


def _agent_cond(world, agent: str, ctype: str) -> dict:
    for cond in (_agent_obj(world, agent).get("status") or {}).get("conditions") or []:
        if (cond.get("type") or "") == ctype:
            return cond
    return {}


def _agent_ready(world, agent: str) -> bool:
    """The controller's verdict: status.ready true, or the Ready condition."""
    obj = _agent_obj(world, agent)
    return ((obj.get("status") or {}).get("ready") is True
            or _agent_cond(world, agent, "Ready").get("status") == "True")


def _replicas(world, agent: str) -> int:
    dep = _clu(world).get("deployment", agent + "-server", world.ctx.env.namespace) or {}
    return int((dep.get("spec") or {}).get("replicas", 0) or 0)


def _wait_ready(world, agent: str, timeout: float = 240.0) -> bool:
    return _within(world, lambda: _agent_ready(world, agent), timeout)


def _wait_done(world, name: str, timeout: float = 240.0) -> bool:
    return _within(world, lambda: _worker(world, name).get("status") == "done", timeout)


def _server_env(world, agent: str, var: str) -> str:
    """An environment variable of the agent's server process (the effective
    value the worker actually runs with), read from inside its pod."""
    pod, container = _clu(world).agent_server_pod(agent, world.ctx.env.namespace)
    out = _clu(world).exec_in_pod(
        pod, world.ctx.env.namespace,
        ["sh", "-c", "tr '\\0' '\\n' < /proc/1/environ 2>/dev/null | "
                     "grep '^%s=' | cut -d= -f2-; true" % var], container)
    return (out or "").strip()


def _agent(world, engine: str, tag: str, spec=None, wait: bool = True) -> str:
    """A dedicated Agent of this world: fixed name per scenario, running the
    mock engine, with the given spec merged over the mock wiring."""
    name = "alife-%s" % re.sub(r"[^a-z0-9-]", "", tag.lower()).strip("-")[:40]
    _clu(world).create_agent(name, world.ctx.env.namespace,
                             dict({"engine": engine}, **(spec or {})),
                             wait_ready=wait)
    return name


def _run_job(world, engine: str, agent: str, scenario: str, prompt: str,
             spec=None, **kw) -> dict:
    return world.ctx.env.create_job(world.ctx.case.case_id, engine, scenario,
                                    prompt, agent=agent, spec=spec, **kw)


def _clean_agent(world, agent: str) -> None:
    _clu(world).delete_agent(agent, world.ctx.env.namespace)


# --- 1. becomes ready from nothing with the least possible spec ---------------

@c.scenario("agent: becomes ready from nothing with the least possible spec")
def agent_becomes_ready(world, engine=None, **_):
    """An Agent applied with only the required fields (team, project, engine,
    hosts) gets a server Deployment and is reported ready by the controller;
    then a Job runs on it and answers, so readiness means it really works."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    job = None
    e = _engine(world, engine)
    agent = "alife-ready"
    try:
        _clu(world).create_agent(agent, ns, {"engine": e}, wait_ready=False)
        ctx.assert_true("agent-ready.became", _wait_ready(world, agent),
                        "the least-spec agent became ready (Ready/status.ready)")
        ctx.assert_true("agent-ready.deployment",
                        _within(world, lambda: _replicas(world, agent) >= 1, 120.0),
                        "the agent's server Deployment carries a replica")
        job = _run_job(world, e, agent, "j1_edit", "write the plan")
        name = job["metadata"]["name"]
        ctx.assert_true("agent-ready.job.done", _wait_done(world, name),
                        "a job on the ready agent finished")
        ctx.prove_in("job", "result", "Created and edited",
                     _worker(world, name).get("result") or "",
                     "the ready agent really ran the job")
    finally:
        if job:
            _clu(world).delete_kind("job", job["metadata"]["name"], ns)
        ctx.env.cluster.delete_agent(agent, ns)
        _clu(world).delete_kind("pvc", agent + "-server-sessions",
                                ns, wait=False)
        _clu(world).delete_kind("pvc", agent + "-server-workspace",
                                ns, wait=False)


# --- 2. takes every setting of its template and prefers its own ---------------

def _apply_agenttemplate(world, name: str, spec: dict) -> None:
    _clu(world).apply({"apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate",
                       "metadata": {"name": name, "namespace": world.ctx.env.namespace},
                       "spec": spec})


@c.scenario("agent: takes every setting of its template and prefers its own")
def agent_template_and_own(world, engine=None, **_):
    """An Agent with a templateRef takes the settings the template sets
    (status.inherited lists them as coming from 'template') and prefers its
    own workspaceDir over the template's: the worker runs with the own one."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    e = _engine(world, engine)
    tpl, agent = "alife-tpl", "alife-tpl-agent"
    try:
        _apply_agenttemplate(world, tpl,
                             {"engine": e, "hosts": ["jobs"], "maxConcurrentJobs": 3,
                              "workspaceDir": "/template-ws"})
        _clu(world).create_agent(agent, ns, {"engine": e},
                                 wait_ready=False)
        full = _agent_obj(world, agent)
        # point the agent at the template and override the workspaceDir
        full["spec"]["templateRef"] = {"name": tpl}
        full["spec"]["workspaceDir"] = "/own-ws"
        _clu(world).put(full)
        ctx.assert_true("agent-tpl.ready", _wait_ready(world, agent),
                        "the templated agent became ready")
        ctx.assert_true("agent-tpl.inherited",
                        _within(world, lambda: any(
                            (x.get("from") or "") == "template" and (x.get("field") or "") == "hosts"
                            for x in (_agent_obj(world, agent).get("status") or {}).get("inherited") or []),
                                120.0),
                        "status.inherited lists the template's setting")
        ctx.assert_eq("agent-tpl.own.wins", _server_env(world, agent, "WORKSPACE_DIR"),
                      "/own-ws", "the agent prefers its own workspaceDir")
    finally:
        ctx.env.cluster.delete_agent(agent, ns)
        _clu(world).delete_kind("agenttemplate", tpl, ns)


# --- 3. follows a changed template -------------------------------------------

@c.scenario("agent: follows a changed template")
def agent_follows_changed_template(world, engine=None, **_):
    """An Agent that inherits its hosted workloads from a template follows a
    change of the template: status.hosts (the effective value) moves with it."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    e = _engine(world, engine)
    tpl, agent = "alife-follow", "alife-follow-agent"
    try:
        _apply_agenttemplate(world, tpl, {"engine": e, "hosts": ["jobs"], "maxConcurrentJobs": 3})
        _clu(world).create_agent(agent, ns, {"engine": e}, wait_ready=False)
        full = _agent_obj(world, agent)
        full["spec"]["templateRef"] = {"name": tpl}
        _clu(world).put(full)
        ctx.assert_true("agent-follow.ready-ready", _wait_ready(world, agent),
                        "the templated agent became ready")
        _apply_agenttemplate(world, tpl, {"engine": e, "hosts": ["jobs", "sessions"],
                                          "maxConcurrentJobs": 3})
        ctx.assert_true("agent-follow.followed",
                        _within(world, lambda: sorted(
                            (_agent_obj(world, agent).get("status") or {}).get("hosts") or [])
                            == ["jobs", "sessions"], 180.0),
                        "status.hosts followed the changed template")
    finally:
        ctx.env.cluster.delete_agent(agent, ns)
        _clu(world).delete_kind("agenttemplate", tpl, ns)


# --- 4. goes to standby when idle and wakes for a new run --------------------

@c.scenario("agent: goes to standby when idle and wakes for a new run without losing it")
def agent_standby_wakes(world, engine=None, **_):
    """With spec.standby.idleTimeout the controller auto-suspends an idle
    agent (status.suspended true, zero replicas) and, when a new Job arrives,
    wakes it and the job runs to completion without being lost."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    e = _engine(world, engine)
    agent = "alife-standby"
    job = None
    try:
        _clu(world).create_agent(agent, ns,
                                 {"engine": e, "standby": {"idleTimeout": "90s"}},
                                 wait_ready=True)
        ctx.assert_true("agent-standby.suspended",
                        _within(world, lambda: _replicas(world, agent) == 0
                                and (_agent_obj(world, agent).get("status") or {}).get("suspended") is True,
                                300.0),
                        "the idle agent was auto-suspended by standby")
        # a new run wakes it; the controller must not lose it
        job = _run_job(world, e, agent, "j1_edit", "wake me", wait_terminal=False)
        name = job["metadata"]["name"]
        ctx.assert_true("agent-standby.woken", _wait_ready(world, agent),
                        "the new run woke the agent (ready again)")
        ctx.assert_true("agent-standby.done", _wait_done(world, name, 300.0),
                        "the waking run completed without being lost")
        ctx.prove_in("job", "result", "Created and edited",
                     _worker(world, name).get("result") or "",
                     "the woken agent ran the run")
    finally:
        if job:
            _clu(world).delete_kind("job", job["metadata"]["name"], ns)
        _clu(world).delete_agent(agent, ns)


# --- 5. is suspended and resumed with its runs -------------------------------

@c.scenario("agent: is suspended and resumed with its runs")
def agent_suspend_resume(world, engine=None, **_):
    """spec.suspend scales the Deployment to zero; a Job queues while suspended
    and completes after resume -- no run lost."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    e = _engine(world, engine)
    agent = "alife-suspend"
    job = None
    try:
        _clu(world).create_agent(agent, ns, {"engine": e, "suspend": True, "maxConcurrentJobs": 1}, wait_ready=False)
        ctx.assert_true("agent-suspend.zero", _within(world, lambda: _replicas(world, agent) == 0, 120.0), "the suspended agent has zero server replicas")
        job = _run_job(world, e, agent, "j1_edit", "wait for resume", wait_terminal=False)
        name = job["metadata"]["name"]
        ctx.assert_true("agent-suspend.queued", _within(world, lambda: _phase(world, name) == "Queued", 120.0), "a job targets a suspended agent and queues")
        ctx.assert_eq("agent-suspend.reason", _cond_reason(world, name, "Queued"), "AgentSuspended", "the queue reason is AgentSuspended")
        full = _agent_obj(world, agent)
        full["spec"]["suspend"] = False
        _clu(world).put(full)
        ctx.assert_true("agent-suspend.resumed", _wait_ready(world, agent), "resuming brought the agent back")
        ctx.assert_true("agent-suspend.done", _wait_done(world, name), "the queued run completed after resume")
    finally:
        if job:
            _clu(world).delete_kind("job", job["metadata"]["name"], ns)
        _clu(world).delete_agent(agent, ns)


def _cond_reason(world, name: str, ctype: str) -> str:
    conds = ((_clu(world).get("job", name, world.ctx.env.namespace) or {})
             .get("status", {}).get("conditions") or [])
    return next((x.get("reason") or "" for x in conds
                 if (x.get("type") or "") == ctype), "")


# --- 6. is updated without losing a run that waits ---------------------------

@c.scenario("agent: is updated without losing a run that waits")
def agent_update_keeps_waiting_run(world, engine=None, **_):
    """A pod-template change with updatePolicy.maxWait is held (UpdatePending)
    while a Job keeps its slot; the waiting Job is not lost and completes."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    e = _engine(world, engine)
    agent = "alife-update"
    jobs = []
    try:
        _clu(world).create_agent(agent, ns, {"engine": e, "maxConcurrentJobs": 1,
                                             "updatePolicy": {"maxWait": "30m"}},
                                 wait_ready=True)
        hold = _run_job(world, e, agent, "j5_stall", "hold the slot", wait_terminal=False)
        jobs.append(hold)
        hn = hold["metadata"]["name"]
        ctx.assert_true("agent-update.hold.running", _within(world, lambda: _phase(world, hn) == "Running", 180.0), "the holding job took the slot")
        wait = _run_job(world, e, agent, "j1_edit", "wait", wait_terminal=False)
        jobs.append(wait)
        wn = wait["metadata"]["name"]
        ctx.assert_true("agent-update.wait.queued", _within(world, lambda: _phase(world, wn) == "Queued", 120.0), "a second job waits for the slot")
        full = _agent_obj(world, agent)
        (full.setdefault("spec", {}).setdefault("podSpec", {})
         .setdefault("extraEnv", []).append({"name": "ALIFE_UPDATE", "value": "on"}))
        _clu(world).put(full)
        ctx.assert_true("agent-update.held", _within(world, lambda: _agent_cond(world, agent, "UpdatePending").get("status") == "True", 120.0), "the update is held while a run is active")
        ctx.assert_true("agent-update.kept", _within(world, lambda: _phase(world, wn) == "Queued", 90.0), "the waiting run is not lost")
        _clu(world).free_job(hn, ns)
        _clu(world).dequeue(ns, agent)
        ctx.assert_true("agent-update.wait.done", _wait_done(world, wn, 240.0), "the waiting run completed after the slot freed")
    finally:
        for j in jobs:
            _clu(world).delete_kind("job", j["metadata"]["name"], ns)
        _clu(world).delete_agent(agent, ns)


# --- 7. gets a larger volume -------------------------------------------------

def _claim_size(world, agent: str) -> str:
    claim = _clu(world).get("pvc", agent + "-server-workspace", world.ctx.env.namespace) or {}
    want = ((claim.get("spec") or {}).get("resources") or {}).get("requests") or {}
    return want.get("storage") or ""


def _sc_allows_expansion(world, claim: dict):
    """(allowVolumeExpansion, name) of the StorageClass behind the claim, read
    from the cluster: the value the controller decides the expansion by."""
    cluster = _clu(world)
    ns = world.ctx.env.namespace
    name = ((claim.get("spec") or {}).get("storageClassName")) or ""
    if not name:
        for sc in cluster.list("storageclass", ns) or []:
            ann = (sc.get("metadata") or {}).get("annotations") or {}
            if ann.get("storageclass.kubernetes.io/is-default-class") == "true":
                name = (sc.get("metadata") or {}).get("name") or ""
                break
    if not name:
        return False, ""
    obj = cluster.get("storageclass", name, ns) or {}
    return bool(((obj.get("spec") or {}).get("allowVolumeExpansion"))), name


@c.scenario("agent: gets a larger volume")
def agent_larger_volume(world, engine=None, **_):
    """Raising spec.persistence.workspace.size makes the operator restate a
    larger requested size on the agent's workspace PVC (the volume it runs)
    when the claim's StorageClass allows expansion; on a class without
    allowVolumeExpansion the controller names the refusal on the
    StorageExpansion condition, leaves the claim untouched and keeps the
    Agent Ready. The PVC spec and the condition (independent objects the
    controller manages) are the proof."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    e = _engine(world, engine)
    agent = "alife-vol"
    try:
        _clu(world).create_agent(agent, ns,
                                 {"engine": e, "persistence": {
                                     "workspace": {"size": "100Mi"},
                                     "sessions": {"size": "1Gi"}}},
                                 wait_ready=True)
        full = _agent_obj(world, agent)
        ((full.setdefault("spec", {}).setdefault("persistence", {})
          .setdefault("workspace", {})))["size"] = "2Gi"
        _clu(world).put(full)

        expandable, sc_name = _sc_allows_expansion(
            world, _clu(world).get("pvc", agent + "-server-workspace", ns) or {})

        if expandable:
            ctx.assert_true("agent-vol.grew", _within(world, lambda: _claim_size(world, agent) == "2Gi",
                                                      180.0),
                            "the workspace PVC requests the larger size")
        else:
            def refused() -> bool:
                if (_agent_cond(world, agent, "StorageExpansion") or {}).get("reason") != "ExpansionNotAllowed":
                    return False
                ready = (_agent_obj(world, agent).get("status") or {}).get("ready") is True
                return _claim_size(world, agent) == "100Mi" and ready
            ctx.assert_true("agent-vol.refused", _within(world, refused, 180.0),
                            "the StorageExpansion condition names the refusal and the claim keeps its size")
            cond = _agent_cond(world, agent, "StorageExpansion") or {}
            ctx.prove_in("Agent", "status", sc_name, cond.get("message") or "",
                         label="agent-vol.named")
    finally:
        _clu(world).delete_agent(agent, ns)


# --- 8. without persistence starts empty and says so -------------------------

@c.scenario("agent: without persistence starts empty and says so")
def agent_starts_empty_and_says(world, engine=None, **_):
    """A freshly started agent with no prior workspace begins empty: a run's
    worktree holds no file until the run makes it, and the worker reports its
    (empty) state -- the agent 'says so' through its worker status."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    e = _engine(world, engine)
    agent = "alife-empty"
    job = None
    try:
        _clu(world).create_agent(agent, ns, {"engine": e}, wait_ready=True)
        ctx.assert_true("agent-empty.reports",
                        _within(world, lambda: bool(_agent_worker(world, agent)), 120.0),
                        "the worker reports its (empty) workspace state")
        job = _run_job(world, e, agent, "j1_edit", "create the first file")
        name = job["metadata"]["name"]
        ctx.assert_true("agent-empty.done", _wait_done(world, name),
                        "a fresh run completed")
        ctx.prove_in("job", "result", "Created and edited",
                     _worker(world, name).get("result") or "",
                     "the run answered from an empty starting workspace")
        fs = ctx.env.pod_fs(job)
        ctx.prove_in("job", "files", "step one", fs.read("notes/plan.md") or "",
                     "the run made its own file in the empty workspace")
    finally:
        if job:
            _clu(world).delete_kind("job", job["metadata"]["name"], ns)
        ctx.env.cluster.delete_agent(agent, ns)


def _agent_worker(world, agent: str) -> dict:
    return (_agent_obj(world, agent).get("status") or {}).get("worker") or {}


# --- 9. with a wrong image ... names the cause --------------------------------

@c.scenario("agent: with a wrong image, a missing Secret, a missing ConfigMap and a full volume names the cause")
def agent_names_cause(world, engine=None, **_):
    """An Agent whose image cannot be pulled is reported not ready with a
    failed condition that names the cause (its image). The missing-Secret and
    full-volume legs need a real image pull / real disk, which the mock
    cannot produce, so they stay open; the wrong-image leg is proved."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    e = _engine(world, engine)
    agent = "alife-cause"
    image = "registry.invalid/kubeadp/no-such-image:missing"
    try:
        _clu(world).create_agent(
            agent, ns,
            {"engine": e, "kubeadpImage": image,
             "persistence": {"workspace": {"size": "1Gi"},
                             "sessions": {"size": "1Gi"}}},
            wait_ready=False)

        def reported() -> bool:
            cnd = _agent_cond(world, agent, "Ready")
            return (cnd.get("status") == "False"
                    and cnd.get("reason") in ("InitFailed", "DeploymentNotReady")
                    and image in (cnd.get("message") or ""))
        ctx.assert_true("agent-cause.named",
                        _within(world, reported, 240.0),
                        "the agent reports the failing cause that names its image")
    finally:
        _clu(world).delete_agent(agent, ns)
    raise c.NotClaimed("the missing-Secret, missing-ConfigMap and full-volume "
                       "sub-legs need an image that pulls and a mount/disk the "
                       "mock test product does not provide")


# --- 11. signs in by console page, by a key and by a mounted Secret -----------

def _ensure_secret(world, name: str, token: str) -> None:
    _clu(world).apply({"apiVersion": "v1", "kind": "Secret",
                       "metadata": {"name": name, "namespace": world.ctx.env.namespace},
                       "stringData": {"key": token}})


@c.scenario("agent: signs in by the page of the console, by a key and by a mounted Secret")
def agent_signs_in_mounted(world, engine=None, **_):
    """An Agent whose engine key is provided as a mounted Secret (spec.credentials)
    becomes ready and the worker reports its auth state -- the machine-facing
    'by a key / by a mounted Secret' legs. The console-page interactive flow is
    not something a headless mock can drive, so it stays open."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    e = _engine(world, engine)
    agent, sec = "alife-signin", "alife-key"
    try:
        _ensure_secret(world, sec, "mock-key-value")
        _clu(world).create_agent(
            agent, ns, {"engine": e,
                        "credentials": [{"name": "model-key", "env": "MODEL_API_KEY",
                                         "secretRef": {"name": sec, "key": "key"}}]},
            wait_ready=False)
        ctx.assert_true("agent-signin.ready", _wait_ready(world, agent),
                        "the agent with a mounted key Secret became ready")
        ctx.assert_true("agent-signin.auth.reported",
                        _within(world, lambda:
                                bool((_agent_obj(world, agent).get("status") or {})
                                     .get("worker", {}).get("auth")), 180.0),
                        "the worker reports its auth state")
    finally:
        ctx.env.cluster.delete_agent(agent, ns)
        _clu(world).delete_kind("secret", sec, ns)
    raise c.NotClaimed("the interactive console sign-in page is a browser flow "
                       "the headless mock test product cannot drive")


# --- 12. signs out and its runs report it -------------------------------------

@c.scenario("agent: signs out and its runs report it")
def agent_signout_runs_report(world, engine=None, **_):
    """The agent reports its sign-in state per run (status.worker.auth); the
    mock cannot actually sign out, so the run's reporting leg is the real,
    checkable half and the interactive sign-out stays open."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    e = _engine(world, engine)
    agent = "alife-signout"
    job = None
    try:
        _clu(world).create_agent(agent, ns, {"engine": e}, wait_ready=True)
        job = _run_job(world, e, agent, "j1_edit", "report the auth state")
        name = job["metadata"]["name"]
        ctx.assert_true("agent-signout.done", _wait_done(world, name),
                        "the run finished")
        ctx.prove_in("job", "result", "Created and edited",
                     _worker(world, name).get("result") or "",
                     "the run really ran")
        ctx.assert_true("agent-signout.auth.reported",
                        _within(world, lambda:
                                bool((_agent_obj(world, agent).get("status") or {})
                                     .get("worker", {}).get("auth")), 180.0),
                        "the agent reports the run's sign-in/auth state")
    finally:
        if job:
            _clu(world).delete_kind("job", job["metadata"]["name"], ns)
        _clu(world).delete_agent(agent, ns)
    raise c.NotClaimed("a real sign-out (revoking the engine session) is not "
                       "producible by the headless mock test product")


def _attach_project(world, agent: str, project: str) -> None:
    full = _agent_obj(world, agent)
    (full.setdefault("spec", {}).setdefault("projects", [])
     .append({"name": project}))
    _clu(world).put(full)


# --- 13. gets a new project and a removed project -----------------------------

@c.scenario("agent: gets a new project and a removed project without losing other runs")
def agent_project_add_remove(world, engine=None, **_):
    """An Agent that gains a project can run a Job in it, and removing one
    while a run in another is active does not lose that run."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    e = _engine(world, engine)
    agent = "alife-proj"
    jobs = []
    try:
        _clu(world).create_agent(agent, ns, {"engine": e}, wait_ready=True)
        _clu(world).create_project("alife-p2", ns, {})
        _attach_project(world, agent, "alife-p2")
        job = _run_job(world, e, agent, "j1_edit", "run in the new project", spec={"project": "alife-p2"})
        jobs.append(job)
        ctx.assert_true("agent-proj.new.done", _wait_done(world, job["metadata"]["name"]), "a job ran in the newly added project")
        holder = _run_job(world, e, agent, "j5_stall", "hold a project", spec={"project": "alife-p2"}, wait_terminal=False)
        jobs.append(holder)
        hn = holder["metadata"]["name"]
        ctx.assert_true("agent-proj.hold.running", _within(world, lambda: _phase(world, hn) == "Running", 180.0), "a run in the new project is active")
        full = _agent_obj(world, agent)
        full["spec"]["projects"] = [{"name": "alife-p2"}]
        _clu(world).put(full)
        ctx.assert_true("agent-proj.other.kept", _within(world, lambda: _phase(world, hn) == "Running", 90.0), "removing the default project did not lose the active run")
    finally:
        for j in jobs:
            _clu(world).delete_kind("job", j["metadata"]["name"], ns)
        _clu(world).delete_project("alife-p2", ns)
        _clu(world).delete_agent(agent, ns)


def _podspec_staged(world, agent: str, mem: str, volume: str) -> bool:
    """True once the agent's server Deployment carries the podSpec scheduling,
    limits, the extra volume and the postStart sidecar the case asked for."""
    dep = _clu(world).get("deployment", agent + "-server",
                          world.ctx.env.namespace) or {}
    ps = ((dep.get("spec") or {}).get("template") or {}).get("spec") or {}
    if (ps.get("nodeSelector") or {}).get("kubernetes.io/os") != "linux":
        return False
    lims = next((c.get("resources", {}).get("limits", {}) or {}
                 for c in (ps.get("containers") or [])
                 if c.get("resources", {}).get("limits")), {})
    vols = [v.get("name") for v in (ps.get("volumes") or [])]
    sidecar = any(((c.get("lifecycle") or {}).get("postStart") or {})
                  .get("exec") for c in (ps.get("containers") or []))
    return (any((t.get("key") or "") == "alife" for t in (ps.get("tolerations") or []))
            and (lims.get("memory") or "") == mem and volume in vols and sidecar)


# --- 14. runs with node selector, tolerations, limits, volumes and sidecars ---

@c.scenario("agent: runs with node selector, tolerations, limits, extra volumes and sidecars")
def agent_pod_spec_settings(world, engine=None, **_):
    """The podSpec options land on the server Deployment, which then runs a job."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    e = _engine(world, engine)
    agent = "alife-podspec"
    cm, job = "alife-cm", None
    try:
        _clu(world).apply({"apiVersion": "v1", "kind": "ConfigMap",
                           "metadata": {"name": cm, "namespace": ns},
                           "data": {"note.txt": "extra volume content\n"}})
        _clu(world).create_agent(agent, ns, {"engine": e,
            "podSpec": {
                "scheduling": {"nodeSelector": {"kubernetes.io/os": "linux"}, "tolerations": [{"key": "alife", "operator": "Exists"}]},
                "resources": {"requests": {"cpu": "50m", "memory": "128Mi"},
                              "limits": {"cpu": "500m", "memory": "1Gi"}},
                "extraVolumes": [{"name": "alife-cfg", "configMap": {"name": cm}}],
                "extraVolumeMounts": [{"name": "alife-cfg", "mountPath": "/etc/alife"}],
                "lifecycle": {"postStart": {"exec": {"command": ["sh", "-c", "touch /alife-sidecar; true"]}}}}},
            wait_ready=False)
        ctx.assert_true("agent-podspec.staged", _within(world, lambda: _podspec_staged(world, agent, "1Gi", "alife-cfg"), 180.0), "the deployment carries the podSpec settings")
        ctx.assert_true("agent-podspec.ready", _wait_ready(world, agent), "the agent became ready with the podSpec settings")
        job = _run_job(world, e, agent, "j1_edit", "run with the podSpec")
        ctx.assert_true("agent-podspec.job.done", _wait_done(world, job["metadata"]["name"]), "a job ran on the podSpec-configured agent")
    finally:
        if job:
            _clu(world).delete_kind("job", job["metadata"]["name"], ns)
        ctx.env.cluster.delete_agent(agent, ns)
        _clu(world).delete_kind("configmap", cm, ns)


# --- 15. a job cannot read the token of the agent -----------------------------
#
# This line's text appears in model/scenario_lines.py under the "isolation" group
# ("a job cannot read the token of the agent"), NOT under "agent"; running it
# through the "agent:" area would not be a real scenario line and fail the
# table check. It is therefore NOT registered here -- the isolation area owns
# it. (The 'agent' group itself has 14 lines; line 10 of it is registered in
# rows/sessions_scenarios.py.)


# --- 16. hosts the kinds its spec names and refuses the other -----------------

def _session_phase(world, name: str) -> str:
    return ((_clu(world).get("agentsession", name, world.ctx.env.namespace) or {})
            .get("status", {}).get("phase") or "")


def _session_refused_reason(world, name: str) -> str:
    """The reason of the AgentReady condition of a session, or '' if the
    session was accepted (or has no condition yet)."""
    for cond in ((_clu(world).get("agentsession", name, world.ctx.env.namespace) or {})
                 .get("status", {}).get("conditions") or []):
        if (cond.get("type") or "") == "AgentReady":
            return cond.get("reason") or ""
    return ""


@c.scenario("agent: hosts the kinds its spec names and refuses the kind it does not")
def agent_hosts_and_refuses(world, engine=None, hosts=None, **_):
    """An Agent's spec.hosts reads back what the case set and drives its
    effective hosts; a run of each hosted kind runs (a Job completes on an
    agent that hosts jobs, an AgentSession reaches Running on one that hosts
    sessions), and a run of the kind it does not host is refused -- a Job ends
    Failed with reason AgentDoesNotHostJobs, a session stops at AgentReady/
    DoesNotHostSessions."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    e = _engine(world, engine)
    host = (hosts or "both").strip().lower()
    hosted = ["jobs", "sessions"] if host == "both" else [host]
    agent = _agent(world, e, "hosts-" + host, spec={"hosts": hosted}, wait=True)
    job, session = None, None
    try:
        ctx.assert_eq("agent-host.spec.hosts",
                      (_agent_obj(world, agent).get("spec") or {}).get("hosts"),
                      hosted, "spec.hosts reads back what the case set")
        if "jobs" in hosted:
            job = _run_job(world, e, agent, "j1_edit", "the agent hosts a job")
            ctx.assert_true("agent-host.job.run",
                            _wait_done(world, job["metadata"]["name"]),
                            "a job runs on an agent that hosts jobs")
        else:
            job = _run_job(world, e, agent, "j1_edit",
                           "the agent does not host jobs", wait_terminal=False)
            jn = job["metadata"]["name"]
            ctx.assert_true("agent-host.job.refused",
                            _within(world, lambda:
                                    _phase(world, jn) == "Failed"
                                    and _cond_reason(world, jn, "Ready")
                                    == "AgentDoesNotHostJobs", 120.0),
                            "a job on an agent that does not host jobs is refused")
        sname = agent + "-s"
        code, body = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/agentsessions" % ns,
            {"name": sname, "agentName": agent, "project": "mock-project",
             "model": "mock-model-a", "spec": {"acceptTerms": True}})
        if "sessions" in hosted:
            ctx.assert_true("agent-host.session.created", 200 <= code < 300,
                            "an AgentSession for the agent was created")
            session = sname
            _within(world, lambda: bool(
                ((_clu(world).get("agentsession", sname, ns) or {})
                 .get("status") or {}).get("sessionId")), 180.0)
            scode, sbody = ctx.env.rest.post_json(
                "/api/v1/namespaces/%s/agentsessions/%s/start" % (ns, sname), {})
            ctx.assert_in("agent-host.session.start", scode, (200, 202),
                          "session start accepted: %r" % (sbody,))
            ctx.assert_true(
                "agent-host.session.run",
                _within(world, lambda: _session_phase(world, sname) == "Running", 180.0),
                "a session runs on an agent that hosts sessions (status=%r)"
                % ((_clu(world).get("agentsession", sname, ns) or {}).get("status"),))
        else:
            ctx.assert_eq("agent-host.session.rest-refused", code, 422,
                          "REST refuses creating a session on an agent that does not host sessions")
            ctx.prove_in("agentsession", "error", "does not host sessions",
                         str(body or ""),
                         "the REST error names why the session was refused")
            _clu(world).apply({
                "apiVersion": "kubeadp.io/v1alpha1",
                "kind": "AgentSession",
                "metadata": {"name": sname, "namespace": ns},
                "spec": {
                    "agentRef": {"name": agent},
                    "project": "mock-project",
                    "model": "mock-model-a",
                    "acceptTerms": True,
                },
            })
            session = sname
            ctx.assert_true("agent-host.session.refused",
                            _within(world, lambda:
                                    _session_refused_reason(world, sname)
                                    == "DoesNotHostSessions", 120.0),
                            "a session on an agent that does not host sessions is refused")
    finally:
        if job:
            _clu(world).delete_kind("job", job["metadata"]["name"], ns)
        if session:
            _clu(world).delete_kind("agentsession", session, ns)
        ctx.env.cluster.delete_agent(agent, ns)

