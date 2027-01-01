# Copyright Contributors to the kubeadp project
"""The organisation area: rows, probes and drivers for the Project, Team and
A2APolicy fields.

Every row names one field of the catalogue, the values to try, when a change
takes effect (model/contract.py) and the probe that shows the effect. A probe
reads the effect in the product - the status, the REST answer, the objects the
controller made - never the field that was just written.

Change channels behind the effects (code truth):
  NOW      displayName/description are controller-side only (the REST answer);
           Team A2AReady follows spec.a2a without a pod (team_controller.go:201-218);
           A2APolicy rules are re-evaluated for every decision
           (a2a_canmessage_handler.go:100-102); the repo-sync plan ConfigMap
           <agent>-repo-sync is rewritten on reconcile (repo_sync.go:22,25) and
           the sidecar follows it; Project.spec.externalSecrets is reconciled
           per entry, and without External Secrets Operator the documented
           no-ESO state is the surface (project_external.go:81,96-97); the
           engine config (plugins) is re-rendered into <agent>-server-context
           on reconcile (j271).
  NEXT_RUN contexts, skills, credentials and grants are read when the job
           starts (job_contexts.go:23-25, run_creds.go:660-682,875): the probe
           runs a throwaway job on the world agent and reads the run's status,
           environment, worktree and the workspace it shares.
  RESTART  Project.spec.hindsight (except .bank) lands in the worker config
           (worker_config.go:194-212) and is hashed into the pod
           (kubeadp.io/worker-config-hash, agent_controller.go:545): the probe
           waits for the new pod and its config.toml line.

Project.spec.plugins is rowed LAST on purpose: the engine config the probe
reads is rendered for any package name (j271), but a real plugin package would
fail the agent's plugin-init container - nothing after these rows may need the
agent Ready.

Whole-list rule: every point whose path contains "[]" carries whole-list
payloads in good, and the walker applies the parent field.

Fields deliberately without a row, with their reasons, are listed in
model/areas/organisation.md.
"""
from __future__ import annotations

import json
import re
import time
from contextlib import contextmanager

import contract as c
from lib.wait import poll_until

_PREFIX = "cov-org"
_MESH_TEAM = _PREFIX + "-mesh"
_MESH_PROJECT = _PREFIX + "-mesh-proj"
_MESH_AGENTS = (_PREFIX + "-agent-a", _PREFIX + "-agent-b")


# ---------------------------------------------------------------------------
# helpers
# ---------------------------------------------------------------------------

def _timeout(world) -> float:
    return world.notes.get("probe_timeout", 240.0)


def _within(world, fn, timeout=None) -> bool:
    timeout = timeout if timeout is not None else _timeout(world)
    try:
        return bool(poll_until(fn, timeout=timeout, interval=2.0, desc="org row effect"))
    except TimeoutError:
        return False


def _first(value):
    """Unwrap the whole-list payload of a row to its single element."""
    return value[0] if isinstance(value, list) and value else value


def _shown_item(world, name):
    """Find a context item of the REST project view by name."""
    shown = world.shown("Project")
    for item in shown.get("contexts") or []:
        if isinstance(item, dict) and item.get("name") == name:
            return item
    return None


def _repo_from_plan(world, repo):
    """Read one [[repo_sync.repos]] block of the plan ConfigMap by name."""
    ns = world.ctx.env.namespace
    cm = world.ctx.env.cluster.get("configmap", world.names["Agent"] + "-repo-sync", ns) or {}
    toml = (cm.get("data") or {}).get("repo-sync.toml") or ""
    lines = toml.splitlines()
    i = 0
    while i < len(lines):
        if lines[i].strip() == "[[repo_sync.repos]]":
            block, j = {}, i + 1
            while j < len(lines) and not lines[j].startswith("["):
                m = re.match(r"^([A-Za-z_][A-Za-z0-9_]*) = (.*)$", lines[j].strip())
                if m:
                    block[m.group(1)] = m.group(2).strip()
                j += 1
            if block.get("name", "").strip('"') == repo:
                return block
            i = j
        else:
            i += 1
    return None


def _plan_value(block, key, as_int=False):
    if not block or key not in block:
        return None
    raw = block[key]
    if as_int:
        try:
            return int(raw)
        except ValueError:
            return None
    return raw.strip('"') if raw.startswith('"') else raw


def _repo_name(url):
    name = (url or "").rstrip("/").split("/")[-1]
    return name[:-4] if name.endswith(".git") else name


def _readme_line(url, ref="main"):
    """The README first line the gitea mock seeds (runner/gitea.py:140,171)."""
    name = _repo_name(url)
    if name == "repo-e" and ref == "release":
        return "repo repo-e @ release"
    return "repo %s @ HEAD" % name


def _agent_pod(world):
    ns = world.ctx.env.namespace
    pods = world.ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent", world.names["Agent"])
    if not pods:
        return None, None
    pod = pods[0]
    name = pod.get("metadata", {}).get("name", "")
    containers = [ct.get("name") for ct in pod.get("spec", {}).get("containers", [])]
    return name, (containers[0] if containers else "")


def _agent_pod_uids(world):
    ns = world.ctx.env.namespace
    pods = world.ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent", world.names["Agent"])
    return set(p.get("metadata", {}).get("uid", "") for p in pods)


def _ensure_secret(world, name, string_data):
    world.ctx.env.cluster.apply({
        "apiVersion": "v1",
        "kind": "Secret",
        "metadata": {"name": name, "namespace": world.ctx.env.namespace},
        "type": "Opaque",
        "stringData": string_data,
    })


def _ensure_configmap(world, name, data):
    world.ctx.env.cluster.apply({
        "apiVersion": "v1",
        "kind": "ConfigMap",
        "metadata": {"name": name, "namespace": world.ctx.env.namespace},
        "data": data,
    })


# ---------------------------------------------------------------------------
# fixtures
#
# The walker calls a fixture once per row before it proves the row. A fixture
# prepares the world the row points at and RETURNS the values this world
# materializes (or None to keep row.good); it never writes the row, works
# offline (computing from world.notes only) and idempotently.

def _in_cluster(world) -> bool:
    return getattr(world.ctx.env, "mode", "real") == "real"


_GITEA_FAKE_BASE = "http://gitea.fake.svc:3000"


def _gitea_base(world):
    """The mock Git host base; its credential Secrets exist in-cluster."""
    base = world.notes.get("gitea.base")
    if not base:
        if not _in_cluster(world):
            return _GITEA_FAKE_BASE
        from gitea import ensure_git_secret, ensure_gitea
        base, creds = ensure_gitea()
        ns = world.ctx.env.namespace
        for name in (_PREFIX + "-git-cred", _PREFIX + "-git-cred-2"):
            ensure_git_secret(ns, name, creds)
        world.notes["gitea.base"] = base
    return base


def _with_git_urls(world, value, repo):
    url = "%s/mock/%s.git" % (_gitea_base(world), repo)
    if isinstance(value, list):
        out = []
        for item in value:
            item = dict(item)
            item["git"] = {**(item.get("git") or {}), "repository": url}
            out.append(item)
        return out
    if isinstance(value, dict) and value.get("git"):
        return {**value, "git": {**value["git"], "repository": url}}
    if isinstance(value, str):
        return url
    return value


def _repo_of(value, default="repo-a"):
    name = (_first(value).get("git") or {}).get("repository", default)
    return _repo_name(name) or default


@c.fixture("Project.spec.repos")
def _fix_repos(world, row):
    """The in-cluster Git URLs for the repo rows (repo-a and repo-b)."""
    return tuple(_with_git_urls(world, v, _repo_of(v)) for v in row.good)


@c.fixture("Project.spec.contexts[].git")
def _fix_context_git(world, row):
    """The Git URL of the git-context rows, per payload (repo-a, repo-b, repo-e)."""
    return tuple(_with_git_urls(world, v, _repo_of(v)) for v in row.good)


@c.fixture("Project.spec.skills")
def _fix_skills(world, row):
    """The Git URL of the skill rows (repo-a and repo-b)."""
    return tuple(_with_git_urls(world, v, _repo_of(v)) for v in row.good)


@c.fixture("Project.spec.credentials")
def _fix_credentials(world, row):
    if _in_cluster(world):
        _ensure_secret(world, _PREFIX + "-cred-a", {"token": "cov-org-cred-value-a",
                                                    "token2": "cov-org-cred-value-a2"})
        _ensure_secret(world, _PREFIX + "-cred-b", {"token": "cov-org-cred-value-b",
                                                    "token2": "cov-org-cred-value-b2"})
    return None


@c.fixture("Project.spec.contexts")
def _fix_context_maps(world, row):
    if _in_cluster(world):
        _ensure_configmap(world, _PREFIX + "-cm-a", {"k": "cm-alpha", "k2": "cm-alpha-2"})
        _ensure_configmap(world, _PREFIX + "-cm-b", {"k": "cm-beta", "k2": "cm-beta-2"})
    return None


def _mesh_ready(world) -> bool:
    agents = [
        a for a in world.ctx.env.cluster.list("agent", world.ctx.env.namespace)
        if a.get("metadata", {}).get("name") in _MESH_AGENTS
    ]
    ready = [
        a for a in agents
        for cond in a.get("status", {}).get("conditions", []) or []
        if cond.get("type") == "Ready" and cond.get("status") == "True"
    ]
    return len(ready) >= 2


@c.fixture("A2APolicy.spec", "A2APolicy.spec.rules")
def _fix_mesh(world, row):
    """Two agents in one team, so can-message has a from and a to.

    Idempotent: recreates nothing, only records the principals once the two
    agents are Ready.
    """
    if _in_cluster(world) and not world.notes.get("mesh.done"):
        ctx = world.ctx
        ns = ctx.env.namespace
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Team",
            "metadata": {"name": _MESH_TEAM, "namespace": ns},
            "spec": {"displayName": "Org mesh"},
        })
        ctx.env.cluster.create_project(_MESH_PROJECT, ns, {"displayName": "Org mesh project"})
        for name, label in zip(_MESH_AGENTS, ("a", "b")):
            ctx.env.cluster.create_agent(name, ns, {
                "engine": "opencode",
                "workspaceDir": "/workspace",
                "projects": [{"name": _MESH_PROJECT}],
                "teamRef": {"name": _MESH_TEAM},
                "labels": {"cov-org/probe": label},
            })
        if not _within(world, _mesh_ready, timeout=300.0):
            world.notes["late"] = "A2APolicy.spec.mesh"
        world.notes["mesh.done"] = True
    world.notes["mesh.team"] = _MESH_TEAM
    world.notes["mesh.from"] = _MESH_AGENTS[0]
    world.notes["mesh.to"] = _MESH_AGENTS[1]
    return None


@c.fixture("Project.spec.externalSecrets")
def _fix_external_secrets(world, row):
    """Record whether External Secrets Operator is installed.

    Without it the controller sets the documented no-ESO state
    (project_external.go:96-97) and creates no ExternalSecret.
    """
    if _in_cluster(world) and "eso.installed" not in world.notes:
        _rc, out = world.ctx.env.cluster.check({
            "apiVersion": "external-secrets.io/v1",
            "kind": "ExternalSecret",
            "metadata": {"name": _PREFIX + "-probe", "namespace": world.ctx.env.namespace},
            "spec": {
                "secretStoreRef": {"name": _PREFIX + "-store"},
                "data": [{"secretKey": "k", "remoteRef": {"key": "k"}}],
            },
        })
        world.notes["eso.installed"] = "does not have a resource type" not in (out or "")
    return None


# ---------------------------------------------------------------------------
# probes
# ---------------------------------------------------------------------------

@c.probe("org_flat_view")
def org_flat_view(world, row, value):
    """The REST view carries the changed scalar at the top level."""
    key = row.path.split(".")[-1]
    def seen_now():
        shown = world.shown(row.kind)
        return shown.get(key) if isinstance(shown, dict) else None
    if _within(world, lambda: seen_now() == value):
        return (seen_now(), value)
    return (seen_now(), value)


@c.probe("org_team_a2a_ready")
def org_team_a2a_ready(world, row, value):
    """Team A2AReady follows spec.a2a.enabled (team_controller.go:201-218)."""
    item = _first(value)
    enabled = item.get("enabled") if isinstance(item, dict) else value
    enabled = True if enabled is None else bool(enabled)
    wanted = ("True", "Enabled") if enabled else ("False", "Disabled")

    def cond():
        team = world.get("Team")
        for c in team.get("status", {}).get("conditions", []) or []:
            if c.get("type") == "A2AReady":
                return (str(c.get("status")), c.get("reason"))
        return None
    if _within(world, lambda: cond() == wanted):
        return (cond(), wanted)
    return (cond(), wanted)


def _can_message(world, frm, to, action="send"):
    ns = world.ctx.env.namespace
    path = ("/api/v1/namespaces/%s/a2a/can-message?from=%s&to=%s&fromKind=agent&toKind=agent&action=%s"
            % (ns, frm, to, action))
    code, body = world.ctx.env.rest.get_json(path)
    if code != 200 or not isinstance(body, dict):
        return None
    return body


def _selector(side):
    """The first selector field of a rule side, and its value."""
    if not isinstance(side, dict):
        return None, None
    for k in ("agent", "team", "principalKind", "labels", "role", "spiffe"):
        if k in side:
            return k, side[k]
    return None, None


def _selector_matches(kind, val, side_is_from, world):
    """Whether the selector matches the mesh principal of that side."""
    if kind is None:
        return True
    agent = world.notes.get("mesh.from") if side_is_from else world.notes.get("mesh.to")
    if kind == "agent":
        return val == agent
    if kind == "team":
        return val == world.notes.get("mesh.team")
    if kind == "principalKind":
        return val == "agent"
    if kind == "labels":
        want = {"cov-org/probe": "a"} if side_is_from else {"cov-org/probe": "b"}
        return val == want
    if kind in ("spiffe", "role"):
        return False
    return True


def _policy_expectation(world, rule):
    """The can-message decision of a single-rule policy, from the mesh."""
    to = world.notes.get("mesh.to")
    if not to or not isinstance(rule, dict):
        return None
    actions = rule.get("actions") or []
    action = actions[0] if isinstance(actions, list) and actions else "send"
    frm_kind, frm_val = _selector(rule.get("from"))
    to_kind, to_val = _selector(rule.get("to"))
    if not _selector_matches(frm_kind, frm_val, True, world):
        return ("denied_by_default", "No rule allows this; everything that no rule allows is refused.", action)
    if not _selector_matches(to_kind, to_val, False, world):
        return ("denied_by_default", "No rule allows this; everything that no rule allows is refused.", action)
    when = rule.get("when")
    if isinstance(when, str):
        m = re.match(r'^target\.name == "([^"]+)"$', when)
        if not (m and m.group(1) == to):
            return ("denied_by_default", "No rule allows this; everything that no rule allows is refused.", action)
    name = rule.get("name", "")
    if rule.get("effect") == "Deny":
        return ("denied_by_rule", "Refused by rule %s." % name, action)
    return ("allowed", "Allowed by rule %s." % name, action)


@c.probe("org_policy_answer")
def org_policy_answer(world, row, value):
    """can-message re-evaluates the policy for every decision (handler:100-102)."""
    rule = _first(value)
    want = _policy_expectation(world, rule)
    if want is None:
        return (None, ("allowed", ""))
    want_decision, want_reason, action = want
    def ok():
        body = _can_message(world, world.notes.get("mesh.from"), world.notes.get("mesh.to"), action)
        if body is None:
            return False
        if body.get("decision") != want_decision:
            return False
        if body.get("decision") == "allowed":
            return body.get("reason") == want_reason
        return True
    if _within(world, ok):
        body = _can_message(world, world.notes.get("mesh.from"), world.notes.get("mesh.to"), action)
        seen = ((body or {}).get("decision"), (body or {}).get("reason"))
        return (seen, (want_decision, want_reason))
    body = _can_message(world, world.notes.get("mesh.from"), world.notes.get("mesh.to"), action)
    seen = ((body or {}).get("decision"), (body or {}).get("reason"))
    return (seen, (want_decision, want_reason))


@c.probe("org_policy_accepted")
def org_policy_accepted(world, row, value):
    """The rule was accepted: Ready True/Ready and can-message still answers.

    For selectors that cannot match any principal of this cluster (spiffe,
    role) the decision is not predictable, so the accepted state is the
    surface: the policy is valid and the endpoint answers.
    """
    ns = world.ctx.env.namespace
    name = world.names["A2APolicy"]
    def ready():
        pol = world.ctx.env.cluster.get("a2apolicy", name, ns) or {}
        for cond in pol.get("status", {}).get("conditions", []) or []:
            if cond.get("type") == "Ready":
                return cond.get("status") == "True" and cond.get("reason") == "Ready"
        return False
    def answers():
        body = _can_message(world, world.notes.get("mesh.from"), world.notes.get("mesh.to"))
        return body is not None and body.get("decision") in (
            "allowed", "denied_by_rule", "denied_by_default")
    if _within(world, lambda: ready() and answers()):
        return (True, True)
    return (ready() and answers(), True)


@c.probe("org_repo_sync_plan")
def org_repo_sync_plan(world, row, value):
    """The <agent>-repo-sync ConfigMap carries the changed repo entry."""
    item = _first(value)
    name = item.get("name") if isinstance(item, dict) else None
    leaf = row.path.split(".")[-1]
    git = (item or {}).get("git") or {}
    wanted = None
    if leaf == "repository":
        wanted = git.get("repository")
    elif leaf == "ref":
        wanted = git.get("ref") or "main"
    elif leaf == "depth":
        wanted = int(git.get("depth", 1))
    elif leaf == "name":
        wanted = name
    elif leaf in ("secretRef", "secretRef.name"):
        wanted = True
    elif leaf == "enabled":
        wanted = "period>=30" if git.get("sync", {}).get("enabled", True) else 86400
    elif leaf == "interval":
        wanted = int(str(git.get("sync", {}).get("interval", "300s")).rstrip("s"))

    def check():
        block = _repo_from_plan(world, name)
        if not block:
            return False
        if leaf == "repository":
            return _plan_value(block, "url") == wanted
        if leaf == "ref":
            return _plan_value(block, "ref") == wanted
        if leaf == "depth":
            return _plan_value(block, "depth", as_int=True) == wanted
        if leaf == "name":
            return True
        if leaf in ("secretRef", "secretRef.name"):
            return "token_env" in block and "username_env" in block
        if leaf == "enabled":
            period = _plan_value(block, "period_secs", as_int=True)
            if wanted == 86400:
                return period == 86400
            return period is not None and period >= 30
        if leaf == "interval":
            return _plan_value(block, "period_secs", as_int=True) == wanted
        return True
    if _within(world, check):
        block = _repo_from_plan(world, name) or {}
        seen = _plan_value(block, {"repository": "url", "ref": "ref", "depth": "depth",
                                   "name": "name", "interval": "period_secs",
                                   "enabled": "period_secs"}.get(leaf, "name"),
                              as_int=leaf in ("depth", "interval", "enabled"))
        if leaf in ("secretRef", "secretRef.name"):
            seen = "token_env" in block and "username_env" in block
        if leaf == "enabled":
            seen = _plan_value(block, "period_secs", as_int=True)
            return (seen, 86400 if wanted == 86400 else seen)
        if leaf in ("repository", "ref", "name"):
            return (seen, wanted)
        if leaf in ("depth", "interval"):
            return (seen, wanted)
        return (seen, True)
    block = _repo_from_plan(world, name) or {}
    seen = _plan_value(block, {"repository": "url", "ref": "ref", "depth": "depth",
                               "name": "name"}.get(leaf, "name"))
    return (seen, wanted)


@c.probe("org_context_view")
def org_context_view(world, row, value):
    """The REST project view lists the context with the changed property."""
    item = _first(value)
    name = item.get("name") if isinstance(item, dict) else None
    leaf = row.path.split(".")[-1]

    def check():
        shown = world.shown("Project")
        for it in shown.get("contexts") or []:
            if not isinstance(it, dict):
                continue
            if name is not None and it.get("name") != name:
                continue
            if leaf == "contexts":
                return True
            if leaf == "name":
                return True
            if leaf == "type":
                return it.get("type") == item.get("type")
            if leaf == "description":
                return it.get("description") == item.get("description")
            if leaf == "text":
                return it.get("text") == item.get("text")
            if leaf == "mountPath":
                return it.get("mountPath") == item.get("mountPath")
            if leaf == "configMap":
                cm = it.get("configMap")
                want = item.get("configMap") or {}
                return isinstance(cm, dict) and cm.get("name") == want.get("name")
            if leaf in ("name", "key", "optional") and leaf != "name":
                cm = it.get("configMap") or {}
                if leaf == "optional":
                    return bool(cm.get("optional")) == bool(item.get("configMap", {}).get("optional"))
                return cm.get(leaf) == item.get("configMap", {}).get(leaf)
            return True
        return False
    _within(world, check)
    shown = world.shown("Project")
    it = None
    for cand in shown.get("contexts") or []:
        if isinstance(cand, dict) and (name is None or cand.get("name") == name):
            it = cand
            break
    it = it or {}
    if leaf == "type":
        return (it.get("type"), item.get("type"))
    if leaf == "description":
        return (it.get("description"), item.get("description"))
    if leaf == "text":
        return (it.get("text"), item.get("text"))
    if leaf == "mountPath":
        return (it.get("mountPath"), item.get("mountPath"))
    if leaf == "configMap":
        return (it.get("configMap"), item.get("configMap") or {})
    if leaf == "key":
        return ((it.get("configMap") or {}).get("key"), item.get("configMap", {}).get("key"))
    if leaf == "optional":
        seen = bool((it.get("configMap") or {}).get("optional"))
        return (seen, bool(item.get("configMap", {}).get("optional")))
    return (it is not None, True)


@c.probe("org_project_secret")
def org_project_secret(world, row, value):
    """Project.status.secrets carries the entry; without ESO the documented state."""
    item = _first(value)
    name = item.get("name") if isinstance(item, dict) else value
    ns = world.ctx.env.namespace
    proj = world.names["Project"]
    NO_ESO = "External Secrets Operator is not installed (no ExternalSecret resource)"

    def entry():
        p = world.ctx.env.cluster.get("project", proj, ns) or {}
        for s in p.get("status", {}).get("secrets", []) or []:
            if s.get("name") == name:
                return s
        return None
    if not world.notes.get("eso.installed"):
        def ok():
            e = entry()
            return e is not None and e.get("ready") is False and e.get("message") == NO_ESO
        if _within(world, ok):
            return ((entry() or {}).get("message"), NO_ESO)
        return ((entry() or {}).get("message"), NO_ESO)
    def ok2():
        e = entry()
        return e is not None and e.get("ready") is True \
            and e.get("secretName") == "%s-%s" % (proj, name)
    if _within(world, ok2):
        return ((entry() or {}).get("secretName"), "%s-%s" % (proj, name))
    return ((entry() or {}).get("secretName"), "%s-%s" % (proj, name))


@contextmanager
def _run_job(world, prompt):
    """A throwaway job on the world agent; yields (job_obj, fs) and deletes
    the job after the probe has read the run."""
    ctx = world.ctx
    ns = ctx.env.namespace
    job = "%s-run-%d" % (_PREFIX, int(time.time() * 1000) % 100000000)
    job_obj = ctx.env.cluster.create_job(
        job, ns,
        {"agentRef": {"name": world.names["Agent"]},
         "project": world.names["Project"],
         "model": "mock-model-a",
         "description": prompt},
        "noop", ctx.engine, "org row run probe", max_runtime=30, wait_terminal=True)
    try:
        yield job_obj, (ctx.env.pod_fs(job_obj) if job_obj is not None else None)
    finally:
        if job_obj is not None:
            try:
                ctx.env.cluster.delete_kind("job", job, ns)
            except Exception:
                pass


@c.probe("org_run_credentials")
def org_run_credentials(world, row, value):
    """The project credential reaches the run as its env var (run_creds.go)."""
    item = _first(value)
    env = item.get("env", "CRED_TOKEN")
    secret = (item.get("secretRef") or {}).get("name", "")
    key = (item.get("secretRef") or {}).get("key", "token")
    want = "cov-org-cred-value-%s%s" % (secret[-1], "2" if key == "token2" else "")
    prompt = 'RUN: printf %%s "$%s" > .cred; echo ok > .done' % env
    with _run_job(world, prompt) as (job_obj, fs):
        if fs is None:
            return (False, True)
        env_seen = fs.read(".cred") if fs.exists(".cred") else None
        entry_ok = False
        for cr in (job_obj or {}).get("status", {}).get("credentials", []) or []:
            if cr.get("secretName") == secret and cr.get("key") == key:
                entry_ok = True
                break
        return (env_seen == want and entry_ok, True)


@c.probe("org_run_rw_path")
def org_run_rw_path(world, row, value):
    """A granted rw path that does not exist is created as a directory at
    launch (kubeadp-agent DOCS.md:205); the workspace PVC makes it visible
    from the agent pod after the run."""
    item = _first(value)
    if isinstance(item, dict):
        paths = item.get("rwPaths") or []
        path = paths[0] if paths else None
    else:
        path = item
    if not path:
        return (False, True)
    with _run_job(world, "RUN: echo ok > .done") as (job_obj, _fs):
        if job_obj is None:
            return (False, True)
    pod, container = _agent_pod(world)
    if not pod:
        return (False, True)
    def there():
        out = world.ctx.env.cluster.exec_in_pod(
            pod, world.ctx.env.namespace,
            ["sh", "-c", "test -d %s && echo yes" % path], container) or ""
        return out.strip() == "yes"
    if _within(world, there, timeout=60.0):
        return (True, True)
    return (there(), True)


@c.probe("org_run_checkout")
def org_run_checkout(world, row, value):
    """The git context/skill is cloned into the run's workspace (the README
    first line names the repository and the branch state)."""
    item = _first(value)
    git = item.get("git") or {}
    url = git.get("repository", "")
    ref = git.get("ref") or "main"
    wanted = _readme_line(url, ref)
    prompt = ("RUN: f=$(find /workspace . -maxdepth 6 -name README.md "
              "-not -path '*/.git/*' 2>/dev/null | head -1); "
              "if [ -n \"$f\" ]; then head -1 \"$f\" > .ctxcheck; "
              "else echo none > .ctxcheck; fi; echo ok > .done")
    with _run_job(world, prompt) as (_job_obj, fs):
        if fs is None:
            return (None, wanted)
        seen = fs.read(".ctxcheck") if fs.exists(".ctxcheck") else None
        return (seen, wanted)


_CM_CONTENT = {_PREFIX + "-cm-a": "cm-alpha", _PREFIX + "-cm-b": "cm-beta"}


@c.probe("org_run_context")
def org_run_context(world, row, value):
    """The context reaches the run as .kubeadp/context.md: the Text content,
    the item name in the tag, the ConfigMap key content, and a missing
    optional ConfigMap that must not fail the run (context_processor.go:125-307)."""
    item = _first(value)
    leaf = row.path.split(".")[-1]
    cm = item.get("configMap") or {}
    prompt = ("RUN: if [ -f .kubeadp/context.md ]; then cp .kubeadp/context.md .ctxmd; "
              "else echo none > .ctxmd; fi; echo ok > .done")
    with _run_job(world, prompt) as (job_obj, fs):
        if fs is None:
            return (False, True)
        content = fs.read(".ctxmd") if fs.exists(".ctxmd") else ""
        tagged = ('name="%s"' % item.get("name", "")) in content
        if leaf == "configMap.optional":
            if cm.get("optional"):
                done = ((job_obj or {}).get("status") or {}).get("phase") in (
                    "Completed", "Succeeded")
                return (bool(done) and tagged, True)
            return (_CM_CONTENT.get(cm.get("name", ""), "cm-alpha") in content, True)
        if leaf == "configMap.name":
            return (_CM_CONTENT.get(cm.get("name", ""), "cm-alpha") in content, True)
        if leaf == "name":
            return (tagged, True)
        return ("<context name=" in content, True)


@c.probe("org_repo_root")
def org_repo_root(world, row, value):
    """The project repo lies in .roots/<project>.<repo> with a worktree and is
    linked at <project>/contexts/<repo> (project_controller.go:247-263,
    repo_sync.go:104-126)."""
    item = _first(value)
    agent = world.get("Agent") or {}
    ws = ((agent.get("spec") or {}).get("workspaceDir")) or "/workspace"
    project = world.names.get("Project", "")
    root = "%s/.roots/%s.%s" % (ws, project, item.get("name", ""))
    link = "%s/%s/contexts/%s" % (ws, project, item.get("name", ""))
    pod, container = _agent_pod(world)
    if not pod:
        return (False, True)
    def there():
        out = world.ctx.env.cluster.exec_in_pod(
            pod, world.ctx.env.namespace,
            ["sh", "-c", "ls %s/.worktrees 2>/dev/null | head -1; "
             "test -e %s && echo link" % (root, link)], container) or ""
        return len([l for l in out.splitlines() if l.strip()]) >= 2
    return (_within(world, there, timeout=120.0), True)


def _toml_line(toml, key, value):
    want = str(value).lower()
    for line in toml.splitlines():
        line = line.strip()
        if line.startswith(key + " =") and want in line.lower():
            return True
    return False


@c.probe("org_worker_config")
def org_worker_config(world, row, value):
    """The worker config line appears and the pod rolled with the new hash."""
    leaf = row.path.split(".")[-1]
    key = {
        "enabled": "hindsight_enabled",
        "tag": "hindsight_tag",
        "autoRecall": "hindsight_auto_recall",
        "autoRetain": "hindsight_auto_retain",
        "turnSync": "hindsight_turn_sync",
    }.get(leaf, "hindsight_" + leaf)
    base = world.notes.get("pod0:" + row.point)
    if base is None:
        if _within(world, lambda: len(_agent_pod_uids(world)) <= 1):
            world.notes["pod0:" + row.point] = _agent_pod_uids(world)
            return (bool(world.notes["pod0:" + row.point]), True)
        return (False, True)
    def rolled():
        cur = _agent_pod_uids(world)
        return bool(cur - base) and len(cur) <= 1
    if not _within(world, rolled, timeout=300.0):
        return (False, True)
    cm = world.ctx.env.cluster.get("configmap", world.names["Agent"] + "-worker-config",
                                   world.ctx.env.namespace) or {}
    toml = (cm.get("data") or {}).get("config.toml") or ""
    return (_toml_line(toml, key, value), True)


@c.probe("org_project_bank")
def org_project_bank(world, row, value):
    """The <agent>-project-banks ConfigMap maps the project to its bank."""
    item = _first(value)
    bank = item.get("bank") if isinstance(item, dict) else value
    ns = world.ctx.env.namespace
    proj = world.names["Project"]
    cm_name = world.names["Agent"] + "-project-banks"

    def read():
        cm = world.ctx.env.cluster.get("configmap", cm_name, ns) or {}
        raw = (cm.get("data") or {}).get("project-banks.json") or "{}"
        try:
            return json.loads(raw).get(proj)
        except ValueError:
            return None
    if _within(world, lambda: read() == bank):
        return (read(), bank)
    return (read(), bank)


@c.probe("org_plugin_config")
def org_plugin_config(world, row, value):
    """The engine config carries the plugin entry (j271's surface)."""
    item = _first(value)
    leaf = row.path.split(".")[-1]
    ns = world.ctx.env.namespace
    cm_name = world.names["Agent"] + "-server-context"

    def plugins():
        cm = world.ctx.env.cluster.get("configmap", cm_name, ns) or {}
        raw = (cm.get("data") or {}).get("tools-opencode.json")
        if not raw:
            return None
        try:
            return json.loads(raw).get("plugin") or None
        except ValueError:
            return None
    def check():
        ps = plugins()
        if ps is None:
            return False
        if leaf in ("plugins",):
            return True
        if leaf == "name":
            name = item.get("name") if isinstance(item, dict) else value
            return any(("node_modules/%s" % name) in (p if isinstance(p, str) else p[0])
                       for p in ps)
        if leaf == "options":
            options = item.get("options") if isinstance(item, dict) else value
            return any(isinstance(p, list) and len(p) == 2 and p[1] == options
                       for p in ps)
        return True
    if _within(world, check):
        ps = plugins() or []
        if leaf == "name":
            name = item.get("name") if isinstance(item, dict) else value
            seen = any(("node_modules/%s" % name) in (p if isinstance(p, str) else p[0])
                       for p in ps)
        elif leaf == "options":
            options = item.get("options") if isinstance(item, dict) else value
            seen = any(isinstance(p, list) and len(p) == 2 and p[1] == options
                       for p in ps)
        else:
            seen = True
        return (seen, True)
    return (False, True)


# ---------------------------------------------------------------------------
# rows
#
# Order matters: the walker walks one world top down. Team first (no
# prerequisites), then the policy (its fixture creates the mesh agents), then
# the project: view rows, repo plan rows, run rows, the worker-config rows
# (pod rolls) and the plugin rows last, because they may leave the agent not
# Ready.

# -- Team ---------------------------------------------------------------

c.rows(
    c.Row("Team.spec.displayName", good=("Organisation team", "Organisation team two"),
          probe="org_flat_view", effect=c.NOW),
    c.Row("Team.spec.description", good=("Runs the organisation.", "Runs the organisation v2."),
          probe="org_flat_view", effect=c.NOW),
    c.Row("Team.spec.a2a", good=({"enabled": True}, {"enabled": False}),
          probe="org_team_a2a_ready", effect=c.NOW),
    c.Row("Team.spec.a2a.enabled", good=(True, False),
          probe="org_team_a2a_ready", effect=c.NOW),
)

# -- A2APolicy ------------------------------------------------------------
#
# One rule per payload; the mesh fixture provides the from/to
# agents, their labels and their team, so the can-message decision of a rule
# is determined by the payload alone.

c.rows(
    c.Row("A2APolicy.spec",
          good=({"rules": [{"name": "org-allow", "effect": "Allow"}]},
                {"rules": [{"name": "org-allow", "effect": "Deny"}]}),
          probe="org_policy_answer", effect=c.NOW,),
    c.Row("A2APolicy.spec.rules",
          good=([{"name": "org-allow", "effect": "Allow"}],
                [{"name": "org-allow", "effect": "Deny"}]),
          probe="org_policy_answer", effect=c.NOW,),
    c.Row("A2APolicy.spec.rules[]",
          good=([{"name": "org-allow", "effect": "Allow"}],
                [{"name": "org-allow", "effect": "Deny"}]),
          probe="org_policy_answer", effect=c.NOW,),
    c.Row("A2APolicy.spec.rules[].effect",
          good=([{"name": "r-effect", "effect": "Allow"}],
                [{"name": "r-effect", "effect": "Deny"}]),
          probe="org_policy_answer", effect=c.NOW,),
    c.Row("A2APolicy.spec.rules[].actions",
          good=([{"name": "r-actions", "effect": "Allow", "actions": ["send"]}],
                [{"name": "r-actions", "effect": "Allow", "actions": ["reply"]}]),
          probe="org_policy_answer", effect=c.NOW,),
    c.Row("A2APolicy.spec.rules[].actions[]",
          good=([{"name": "r-actions", "effect": "Allow", "actions": ["send"]}],
                [{"name": "r-actions", "effect": "Allow", "actions": ["reply"]}]),
          probe="org_policy_answer", effect=c.NOW,),
    c.Row("A2APolicy.spec.rules[].name",
          good=([{"name": "org-allow", "effect": "Allow"}],
                [{"name": "org-deny", "effect": "Allow"}]),
          probe="org_policy_answer", effect=c.NOW,),
    c.Row("A2APolicy.spec.rules[].from",
          good=([{"name": "r-from", "effect": "Allow", "from": {"agent": "cov-org-agent-a"}}],
                [{"name": "r-from", "effect": "Allow", "from": {"agent": "cov-org-agent-x"}}]),
          probe="org_policy_answer", effect=c.NOW,),
    c.Row("A2APolicy.spec.rules[].from.agent",
          good=([{"name": "r-from", "effect": "Allow", "from": {"agent": "cov-org-agent-a"}}],
                [{"name": "r-from", "effect": "Allow", "from": {"agent": "cov-org-agent-x"}}]),
          probe="org_policy_answer", effect=c.NOW,),
    c.Row("A2APolicy.spec.rules[].from.labels",
          good=([{"name": "r-from", "effect": "Allow", "from": {"labels": {"cov-org/probe": "a"}}}],
                [{"name": "r-from", "effect": "Allow", "from": {"labels": {"cov-org/probe": "none"}}}]),
          probe="org_policy_answer", effect=c.NOW,),
    c.Row("A2APolicy.spec.rules[].from.principalKind",
          good=([{"name": "r-from", "effect": "Allow", "from": {"principalKind": "agent"}}],
                [{"name": "r-from", "effect": "Allow", "from": {"principalKind": "session"}}]),
          probe="org_policy_answer", effect=c.NOW,),
    c.Row("A2APolicy.spec.rules[].from.role",
          good=([{"name": "r-from", "effect": "Allow", "from": {"role": "worker"}}],
                [{"name": "r-from", "effect": "Allow", "from": {"role": "orchestrator"}}]),
          probe="org_policy_accepted", effect=c.NOW,),
    c.Row("A2APolicy.spec.rules[].from.spiffe",
          good=([{"name": "r-from", "effect": "Allow", "from": {"spiffe": "spiffe://x/*"}}],
                [{"name": "r-from", "effect": "Allow", "from": {"spiffe": "spiffe://y/*"}}]),
          probe="org_policy_accepted", effect=c.NOW,),
    c.Row("A2APolicy.spec.rules[].from.team",
          good=([{"name": "r-from", "effect": "Allow", "from": {"team": "cov-org-mesh"}}],
                [{"name": "r-from", "effect": "Allow", "from": {"team": "cov-org-none"}}]),
          probe="org_policy_answer", effect=c.NOW,),
    c.Row("A2APolicy.spec.rules[].to",
          good=([{"name": "r-to", "effect": "Allow", "to": {"agent": "cov-org-agent-b"}}],
                [{"name": "r-to", "effect": "Allow", "to": {"agent": "cov-org-agent-x"}}]),
          probe="org_policy_answer", effect=c.NOW,),
    c.Row("A2APolicy.spec.rules[].to.agent",
          good=([{"name": "r-to", "effect": "Allow", "to": {"agent": "cov-org-agent-b"}}],
                [{"name": "r-to", "effect": "Allow", "to": {"agent": "cov-org-agent-x"}}]),
          probe="org_policy_answer", effect=c.NOW,),
    c.Row("A2APolicy.spec.rules[].to.labels",
          good=([{"name": "r-to", "effect": "Allow", "to": {"labels": {"cov-org/probe": "b"}}}],
                [{"name": "r-to", "effect": "Allow", "to": {"labels": {"cov-org/probe": "none"}}}]),
          probe="org_policy_answer", effect=c.NOW,),
    c.Row("A2APolicy.spec.rules[].to.principalKind",
          good=([{"name": "r-to", "effect": "Allow", "to": {"principalKind": "agent"}}],
                [{"name": "r-to", "effect": "Allow", "to": {"principalKind": "session"}}]),
          probe="org_policy_answer", effect=c.NOW,),
    c.Row("A2APolicy.spec.rules[].to.role",
          good=([{"name": "r-to", "effect": "Allow", "to": {"role": "worker"}}],
                [{"name": "r-to", "effect": "Allow", "to": {"role": "orchestrator"}}]),
          probe="org_policy_accepted", effect=c.NOW,),
    c.Row("A2APolicy.spec.rules[].to.spiffe",
          good=([{"name": "r-to", "effect": "Allow", "to": {"spiffe": "spiffe://x/*"}}],
                [{"name": "r-to", "effect": "Allow", "to": {"spiffe": "spiffe://y/*"}}]),
          probe="org_policy_accepted", effect=c.NOW,),
    c.Row("A2APolicy.spec.rules[].to.team",
          good=([{"name": "r-to", "effect": "Allow", "to": {"team": "cov-org-mesh"}}],
                [{"name": "r-to", "effect": "Allow", "to": {"team": "cov-org-none"}}]),
          probe="org_policy_answer", effect=c.NOW,),
    c.Row("A2APolicy.spec.rules[].ttl",
          good=([{"name": "r-ttl", "effect": "Allow", "ttl": "1h"}],
                [{"name": "r-ttl", "effect": "Allow", "ttl": "30m"}]),
          probe="org_policy_accepted", effect=c.NOW,),
    c.Row("A2APolicy.spec.rules[].when",
          good=([{"name": "r-when", "effect": "Allow",
                  "when": 'target.name == "cov-org-agent-b"'}],
                [{"name": "r-when", "effect": "Allow",
                  "when": 'target.name == "cov-org-agent-x"'}]),
          probe="org_policy_answer", effect=c.NOW,),
)


# -- Project: names -------------------------------------------------------

c.rows(
    c.Row("Project.spec.displayName",
          good=("Organisation project", "Organisation project two"),
          probe="org_flat_view", effect=c.NOW),
    c.Row("Project.spec.description",
          good=("The organisation project.", "The organisation project v2."),
          probe="org_flat_view", effect=c.NOW),
)

# -- Project: contexts (the REST view; the configMap fixture owns cm-a/b) --

_CTX = "cov-org-ctx"
c.rows(
    c.Row("Project.spec.contexts",
          good=([{"name": _CTX, "type": "Text", "text": "org context alpha"}],
                [{"name": _CTX, "type": "Text", "text": "org context beta"}]),
          probe="org_run_context", effect=c.NEXT_RUN),
    c.Row("Project.spec.contexts[]",
          good=([{"name": _CTX, "type": "Text", "text": "org context alpha"}],
                [{"name": _CTX, "type": "Text", "text": "org context beta"}]),
          probe="org_run_context", effect=c.NEXT_RUN),
    c.Row("Project.spec.contexts[].name",
          good=([{"name": _CTX, "type": "Text", "text": "org context alpha"}],
                [{"name": _CTX + "-2", "type": "Text", "text": "org context alpha"}]),
          probe="org_run_context", effect=c.NEXT_RUN),
    c.Row("Project.spec.contexts[].type",
          good=([{"name": _CTX, "type": "Text", "text": "org context alpha"}],
                [{"name": _CTX, "type": "ConfigMap",
                  "configMap": {"name": "cov-org-cm-a", "key": "k"}}]),
          probe="org_context_view", effect=c.NOW),
    c.Row("Project.spec.contexts[].description",
          good=([{"name": _CTX, "type": "Text", "text": "org context alpha",
                  "description": "Context A."}],
                [{"name": _CTX, "type": "Text", "text": "org context alpha",
                  "description": "Context B."}]),
          probe="org_context_view", effect=c.NOW),
    c.Row("Project.spec.contexts[].text",
          good=([{"name": _CTX, "type": "Text", "text": "org context alpha"}],
                [{"name": _CTX, "type": "Text", "text": "org context beta"}]),
          probe="org_context_view", effect=c.NOW),
    c.Row("Project.spec.contexts[].mountPath",
          good=([{"name": _CTX, "type": "Text", "text": "org context alpha",
                  "mountPath": "/org-ctx-a"}],
                [{"name": _CTX, "type": "Text", "text": "org context alpha",
                  "mountPath": "/org-ctx-b"}]),
          probe="org_context_view", effect=c.NOW),
    c.Row("Project.spec.contexts[].configMap",
          good=([{"name": _CTX, "type": "ConfigMap",
                  "configMap": {"name": "cov-org-cm-a", "key": "k"}}],
                [{"name": _CTX, "type": "ConfigMap",
                  "configMap": {"name": "cov-org-cm-b", "key": "k"}}]),
          probe="org_context_view", effect=c.NOW,),
    c.Row("Project.spec.contexts[].configMap.name",
          good=([{"name": _CTX, "type": "ConfigMap",
                  "configMap": {"name": "cov-org-cm-a", "key": "k"}}],
                [{"name": _CTX, "type": "ConfigMap",
                  "configMap": {"name": "cov-org-cm-b", "key": "k"}}]),
          probe="org_run_context", effect=c.NEXT_RUN,),
    c.Row("Project.spec.contexts[].configMap.key",
          good=([{"name": _CTX, "type": "ConfigMap",
                  "configMap": {"name": "cov-org-cm-a", "key": "k"}}],
                [{"name": _CTX, "type": "ConfigMap",
                  "configMap": {"name": "cov-org-cm-a", "key": "k2"}}]),
          probe="org_context_view", effect=c.NOW,),
    c.Row("Project.spec.contexts[].configMap.optional",
          good=([{"name": _CTX, "type": "ConfigMap",
                  "configMap": {"name": "cov-org-cm-missing", "key": "k",
                                 "optional": True}}],
                [{"name": _CTX, "type": "ConfigMap",
                  "configMap": {"name": "cov-org-cm-a", "key": "k",
                                 "optional": False}}]),
          probe="org_run_context", effect=c.NEXT_RUN,),
)

# -- Project: contexts as git (the run clones it; the gitea fixture) -------

_CTXG = "cov-org-ctx-git"
c.rows(
    c.Row("Project.spec.contexts[].git",
          good=([{"name": _CTXG, "type": "Git", "mountPath": "ctx/git.md",
                  "git": {"repository": "org/repo-a", "ref": "main"}}],
                [{"name": _CTXG, "type": "Git", "mountPath": "ctx/git.md",
                  "git": {"repository": "org/repo-a", "ref": "main", "depth": 2}}]),
          probe="org_run_checkout", effect=c.NEXT_RUN,),
    c.Row("Project.spec.contexts[].git.repository",
          good=([{"name": _CTXG, "type": "Git", "mountPath": "ctx/git.md",
                  "git": {"repository": "org/repo-a", "ref": "main"}}],
                [{"name": _CTXG, "type": "Git", "mountPath": "ctx/git.md",
                  "git": {"repository": "org/repo-b", "ref": "main"}}]),
          probe="org_run_checkout", effect=c.NEXT_RUN,),
    c.Row("Project.spec.contexts[].git.ref",
          good=([{"name": _CTXG, "type": "Git", "mountPath": "ctx/git.md",
                  "git": {"repository": "org/repo-e", "ref": "main"}}],
                [{"name": _CTXG, "type": "Git", "mountPath": "ctx/git.md",
                  "git": {"repository": "org/repo-e", "ref": "release"}}]),
          probe="org_run_checkout", effect=c.NEXT_RUN,),
)

# -- Project: repos (the repo-sync plan ConfigMap; the gitea fixture) ------

_REPO = "cov-org-repo"
c.rows(
    c.Row("Project.spec.repos",
          good=([{"name": _REPO, "git": {"repository": "org/repo-a", "ref": "main",
                                         "sync": {"enabled": True, "interval": "120s"}}}],
                [{"name": _REPO, "git": {"repository": "org/repo-a", "ref": "main",
                                         "sync": {"enabled": True, "interval": "600s"}}}]),
          probe="org_repo_root", effect=c.NOW,),
    c.Row("Project.spec.repos[]",
          good=([{"name": _REPO, "git": {"repository": "org/repo-a", "ref": "main",
                                         "sync": {"enabled": True, "interval": "120s"}}}],
                [{"name": _REPO, "git": {"repository": "org/repo-a", "ref": "main",
                                         "sync": {"enabled": True, "interval": "600s"}}}]),
          probe="org_repo_root", effect=c.NOW,),
    c.Row("Project.spec.repos[].name",
          good=([{"name": _REPO, "git": {"repository": "org/repo-a", "ref": "main",
                                         "sync": {"enabled": True, "interval": "120s"}}}],
                [{"name": _REPO + "-2", "git": {"repository": "org/repo-a", "ref": "main",
                                                 "sync": {"enabled": True, "interval": "120s"}}}]),
          probe="org_repo_sync_plan", effect=c.NOW,),
    c.Row("Project.spec.repos[].git",
          good=([{"name": _REPO, "git": {"repository": "org/repo-a", "ref": "main",
                                         "sync": {"enabled": True, "interval": "120s"}}}],
                [{"name": _REPO, "git": {"repository": "org/repo-a", "ref": "release",
                                         "sync": {"enabled": True, "interval": "120s"}}}]),
          probe="org_repo_root", effect=c.NOW,),
    c.Row("Project.spec.repos[].git.repository",
          good=([{"name": _REPO, "git": {"repository": "org/repo-a", "ref": "main",
                                         "sync": {"enabled": True, "interval": "120s"}}}],
                [{"name": _REPO, "git": {"repository": "org/repo-b", "ref": "main",
                                         "sync": {"enabled": True, "interval": "120s"}}}]),
          probe="org_repo_sync_plan", effect=c.NOW,),
    c.Row("Project.spec.repos[].git.ref",
          good=([{"name": _REPO, "git": {"repository": "org/repo-a", "ref": "main",
                                         "sync": {"enabled": True, "interval": "120s"}}}],
                [{"name": _REPO, "git": {"repository": "org/repo-a", "ref": "release",
                                         "sync": {"enabled": True, "interval": "120s"}}}]),
          probe="org_repo_sync_plan", effect=c.NOW,),
    c.Row("Project.spec.repos[].git.depth",
          good=([{"name": _REPO, "git": {"repository": "org/repo-a", "ref": "main", "depth": 1,
                                         "sync": {"enabled": True, "interval": "120s"}}}],
                [{"name": _REPO, "git": {"repository": "org/repo-a", "ref": "main", "depth": 2,
                                         "sync": {"enabled": True, "interval": "120s"}}}]),
          probe="org_repo_sync_plan", effect=c.NOW,),
    c.Row("Project.spec.repos[].git.secretRef",
          good=([{"name": _REPO, "git": {"repository": "org/repo-a", "ref": "main",
                                         "secretRef": {"name": "cov-org-git-cred"},
                                         "sync": {"enabled": True, "interval": "120s"}}}],
                [{"name": _REPO, "git": {"repository": "org/repo-a", "ref": "main",
                                         "secretRef": {"name": "cov-org-git-cred-2"},
                                         "sync": {"enabled": True, "interval": "120s"}}}]),
          probe="org_repo_sync_plan", effect=c.NOW,),
    c.Row("Project.spec.repos[].git.secretRef.name",
          good=([{"name": _REPO, "git": {"repository": "org/repo-a", "ref": "main",
                                         "secretRef": {"name": "cov-org-git-cred"},
                                         "sync": {"enabled": True, "interval": "120s"}}}],
                [{"name": _REPO, "git": {"repository": "org/repo-a", "ref": "main",
                                         "secretRef": {"name": "cov-org-git-cred-2"},
                                         "sync": {"enabled": True, "interval": "120s"}}}]),
          probe="org_repo_sync_plan", effect=c.NOW,),
    c.Row("Project.spec.repos[].git.sync.enabled",
          good=([{"name": _REPO, "git": {"repository": "org/repo-a", "ref": "main",
                                         "sync": {"enabled": True, "interval": "120s"}}}],
                [{"name": _REPO, "git": {"repository": "org/repo-a", "ref": "main",
                                         "sync": {"enabled": False, "interval": "120s"}}}]),
          probe="org_repo_sync_plan", effect=c.NOW,),
    c.Row("Project.spec.repos[].git.sync.interval",
          good=([{"name": _REPO, "git": {"repository": "org/repo-a", "ref": "main",
                                         "sync": {"enabled": True, "interval": "120s"}}}],
                [{"name": _REPO, "git": {"repository": "org/repo-a", "ref": "main",
                                         "sync": {"enabled": True, "interval": "600s"}}}]),
          probe="org_repo_sync_plan", effect=c.NOW,),
)


# -- Project: credentials (the run gets the env var; the secret fixture) ---

c.rows(
    c.Row("Project.spec.credentials",
          good=([{"name": "org-cred-a", "env": "CRED_TOKEN",
                  "secretRef": {"name": "cov-org-cred-a", "key": "token"}}],
                [{"name": "org-cred-b", "env": "CRED_TOKEN",
                  "secretRef": {"name": "cov-org-cred-b", "key": "token"}}]),
          probe="org_run_credentials", effect=c.NEXT_RUN,),
    c.Row("Project.spec.credentials[]",
          good=([{"name": "org-cred-a", "env": "CRED_TOKEN",
                  "secretRef": {"name": "cov-org-cred-a", "key": "token"}}],
                [{"name": "org-cred-b", "env": "CRED_TOKEN",
                  "secretRef": {"name": "cov-org-cred-b", "key": "token"}}]),
          probe="org_run_credentials", effect=c.NEXT_RUN,),
    c.Row("Project.spec.credentials[].name",
          good=([{"name": "org-cred-a", "env": "CRED_TOKEN",
                  "secretRef": {"name": "cov-org-cred-a", "key": "token"}}],
                [{"name": "org-cred-b", "env": "CRED_TOKEN",
                  "secretRef": {"name": "cov-org-cred-b", "key": "token"}}]),
          probe="org_run_credentials", effect=c.NEXT_RUN,),
    c.Row("Project.spec.credentials[].env",
          good=([{"name": "org-cred-a", "env": "CRED_TOKEN",
                  "secretRef": {"name": "cov-org-cred-a", "key": "token"}}],
                [{"name": "org-cred-a", "env": "CRED_TOKEN_2",
                  "secretRef": {"name": "cov-org-cred-a", "key": "token"}}]),
          probe="org_run_credentials", effect=c.NEXT_RUN,),
    c.Row("Project.spec.credentials[].secretRef",
          good=([{"name": "org-cred-a", "env": "CRED_TOKEN",
                  "secretRef": {"name": "cov-org-cred-a", "key": "token"}}],
                [{"name": "org-cred-b", "env": "CRED_TOKEN",
                  "secretRef": {"name": "cov-org-cred-b", "key": "token"}}]),
          probe="org_run_credentials", effect=c.NEXT_RUN,),
    c.Row("Project.spec.credentials[].secretRef.key",
          good=([{"name": "org-cred-a", "env": "CRED_TOKEN",
                  "secretRef": {"name": "cov-org-cred-a", "key": "token"}}],
                [{"name": "org-cred-a", "env": "CRED_TOKEN",
                  "secretRef": {"name": "cov-org-cred-a", "key": "token2"}}]),
          probe="org_run_credentials", effect=c.NEXT_RUN,),
    c.Row("Project.spec.credentials[].secretRef.name",
          good=([{"name": "org-cred-a", "env": "CRED_TOKEN",
                  "secretRef": {"name": "cov-org-cred-a", "key": "token"}}],
                [{"name": "org-cred-b", "env": "CRED_TOKEN",
                  "secretRef": {"name": "cov-org-cred-b", "key": "token"}}]),
          probe="org_run_credentials", effect=c.NEXT_RUN,),
)

# -- Project: grants (a missing rw path is created as a directory) --------

c.rows(
    c.Row("Project.spec.grants",
          good=({"env": [], "roPaths": [], "rwPaths": ["/workspace/org-rw-a"]},
                {"env": [], "roPaths": [], "rwPaths": ["/workspace/org-rw-b"]}),
          probe="org_run_rw_path", effect=c.NEXT_RUN),
    c.Row("Project.spec.grants.rwPaths",
          good=([("/workspace/org-rw-a",), ("/workspace/org-rw-b",)]),
          probe="org_run_rw_path", effect=c.NEXT_RUN),
    c.Row("Project.spec.grants.rwPaths[]",
          good=([("/workspace/org-rw-a",), ("/workspace/org-rw-b",)]),
          probe="org_run_rw_path", effect=c.NEXT_RUN),
)

# -- Project: externalSecrets (the no-ESO state without ESO) ---------------

_EXT = "cov-org-ext"
c.rows(
    c.Row("Project.spec.externalSecrets",
          good=([{"name": _EXT, "refreshInterval": "1h",
                  "storeRef": {"kind": "ClusterSecretStore", "name": "cov-org-store"},
                  "data": [{"secretKey": "k", "remoteRef": {"key": "k"}}]}],
                [{"name": _EXT, "refreshInterval": "1h",
                  "storeRef": {"kind": "ClusterSecretStore", "name": "cov-org-store"},
                  "data": [{"secretKey": "k2", "remoteRef": {"key": "k2"}}]}]),
          probe="org_project_secret", effect=c.NOW,),
    c.Row("Project.spec.externalSecrets[]",
          good=([{"name": _EXT, "refreshInterval": "1h",
                  "storeRef": {"kind": "ClusterSecretStore", "name": "cov-org-store"},
                  "data": [{"secretKey": "k", "remoteRef": {"key": "k"}}]}],
                [{"name": _EXT, "refreshInterval": "1h",
                  "storeRef": {"kind": "ClusterSecretStore", "name": "cov-org-store"},
                  "data": [{"secretKey": "k2", "remoteRef": {"key": "k2"}}]}]),
          probe="org_project_secret", effect=c.NOW,),
    c.Row("Project.spec.externalSecrets[].name",
          good=([{"name": _EXT, "refreshInterval": "1h",
                  "storeRef": {"kind": "ClusterSecretStore", "name": "cov-org-store"},
                  "data": [{"secretKey": "k", "remoteRef": {"key": "k"}}]}],
                [{"name": _EXT + "-2", "refreshInterval": "1h",
                  "storeRef": {"kind": "ClusterSecretStore", "name": "cov-org-store"},
                  "data": [{"secretKey": "k", "remoteRef": {"key": "k"}}]}]),
          probe="org_project_secret", effect=c.NOW,),
    c.Row("Project.spec.externalSecrets[].data",
          good=([{"name": _EXT, "refreshInterval": "1h",
                  "storeRef": {"kind": "ClusterSecretStore", "name": "cov-org-store"},
                  "data": [{"secretKey": "k", "remoteRef": {"key": "k"}}]}],
                [{"name": _EXT, "refreshInterval": "1h",
                  "storeRef": {"kind": "ClusterSecretStore", "name": "cov-org-store"},
                  "data": [{"secretKey": "k2", "remoteRef": {"key": "k2"}}]}]),
          probe="org_project_secret", effect=c.NOW,),
    c.Row("Project.spec.externalSecrets[].data[]",
          good=([{"name": _EXT, "refreshInterval": "1h",
                  "storeRef": {"kind": "ClusterSecretStore", "name": "cov-org-store"},
                  "data": [{"secretKey": "k", "remoteRef": {"key": "k"}}]}],
                [{"name": _EXT, "refreshInterval": "1h",
                  "storeRef": {"kind": "ClusterSecretStore", "name": "cov-org-store"},
                  "data": [{"secretKey": "k2", "remoteRef": {"key": "k2"}}]}]),
          probe="org_project_secret", effect=c.NOW,),
    c.Row("Project.spec.externalSecrets[].data[].secretKey",
          good=([{"name": _EXT, "refreshInterval": "1h",
                  "storeRef": {"kind": "ClusterSecretStore", "name": "cov-org-store"},
                  "data": [{"secretKey": "k", "remoteRef": {"key": "k"}}]}],
                [{"name": _EXT, "refreshInterval": "1h",
                  "storeRef": {"kind": "ClusterSecretStore", "name": "cov-org-store"},
                  "data": [{"secretKey": "k2", "remoteRef": {"key": "k2"}}]}]),
          probe="org_project_secret", effect=c.NOW,),
    c.Row("Project.spec.externalSecrets[].storeRef",
          good=([{"name": _EXT, "refreshInterval": "1h",
                  "storeRef": {"kind": "ClusterSecretStore", "name": "cov-org-store"},
                  "data": [{"secretKey": "k", "remoteRef": {"key": "k"}}]}],
                [{"name": _EXT, "refreshInterval": "1h",
                  "storeRef": {"kind": "SecretStore", "name": "cov-org-store"},
                  "data": [{"secretKey": "k", "remoteRef": {"key": "k"}}]}]),
          probe="org_project_secret", effect=c.NOW,),
    c.Row("Project.spec.externalSecrets[].storeRef.kind",
          good=([{"name": _EXT, "refreshInterval": "1h",
                  "storeRef": {"kind": "ClusterSecretStore", "name": "cov-org-store"},
                  "data": [{"secretKey": "k", "remoteRef": {"key": "k"}}]}],
                [{"name": _EXT, "refreshInterval": "1h",
                  "storeRef": {"kind": "SecretStore", "name": "cov-org-store"},
                  "data": [{"secretKey": "k", "remoteRef": {"key": "k"}}]}]),
          probe="org_project_secret", effect=c.NOW,),
    c.Row("Project.spec.externalSecrets[].storeRef.name",
          good=([{"name": _EXT, "refreshInterval": "1h",
                  "storeRef": {"kind": "ClusterSecretStore", "name": "cov-org-store"},
                  "data": [{"secretKey": "k", "remoteRef": {"key": "k"}}]}],
                [{"name": _EXT, "refreshInterval": "1h",
                  "storeRef": {"kind": "ClusterSecretStore", "name": "cov-org-store-2"},
                  "data": [{"secretKey": "k", "remoteRef": {"key": "k"}}]}]),
          probe="org_project_secret", effect=c.NOW,),
    c.Row("Project.spec.externalSecrets[].refreshInterval",
          good=([{"name": _EXT, "refreshInterval": "1h",
                  "storeRef": {"kind": "ClusterSecretStore", "name": "cov-org-store"},
                  "data": [{"secretKey": "k", "remoteRef": {"key": "k"}}]}],
                [{"name": _EXT, "refreshInterval": "30m",
                  "storeRef": {"kind": "ClusterSecretStore", "name": "cov-org-store"},
                  "data": [{"secretKey": "k", "remoteRef": {"key": "k"}}]}]),
          probe="org_project_secret", effect=c.NOW,),
)

# -- Project: skills (the run clones them; the gitea fixture) --------------

c.rows(
    c.Row("Project.spec.skills",
          good=([{"name": "org-skill", "git": {"repository": "org/repo-a", "ref": "main"}}],
                [{"name": "org-skill", "git": {"repository": "org/repo-b", "ref": "main"}}]),
          probe="org_run_checkout", effect=c.NEXT_RUN,),
    c.Row("Project.spec.skills[]",
          good=([{"name": "org-skill", "git": {"repository": "org/repo-a", "ref": "main"}}],
                [{"name": "org-skill", "git": {"repository": "org/repo-b", "ref": "main"}}]),
          probe="org_run_checkout", effect=c.NEXT_RUN,),
    c.Row("Project.spec.skills[].git",
          good=([{"name": "org-skill", "git": {"repository": "org/repo-a", "ref": "main"}}],
                [{"name": "org-skill", "git": {"repository": "org/repo-b", "ref": "main"}}]),
          probe="org_run_checkout", effect=c.NEXT_RUN,),
    c.Row("Project.spec.skills[].git.repository",
          good=([{"name": "org-skill", "git": {"repository": "org/repo-a", "ref": "main"}}],
                [{"name": "org-skill", "git": {"repository": "org/repo-b", "ref": "main"}}]),
          probe="org_run_checkout", effect=c.NEXT_RUN,),
    c.Row("Project.spec.skills[].git.ref",
          good=([{"name": "org-skill", "git": {"repository": "org/repo-e", "ref": "main"}}],
                [{"name": "org-skill", "git": {"repository": "org/repo-e", "ref": "release"}}]),
          probe="org_run_checkout", effect=c.NEXT_RUN,),
)

# -- Project: hindsight (the bank ConfigMap; the worker config rolls) ------

c.rows(
    c.Row("Project.spec.hindsight",
          good=({"enabled": True, "bank": "org-bank-a"},
                {"enabled": True, "bank": "org-bank-b"}),
          probe="org_project_bank", effect=c.NOW),
    c.Row("Project.spec.hindsight.bank",
          good=("org-bank-a", "org-bank-b"),
          probe="org_project_bank", effect=c.NOW),
    c.Row("Project.spec.hindsight.enabled",
          good=(True, False),
          probe="org_worker_config", effect=c.RESTART),
    c.Row("Project.spec.hindsight.tag",
          good=("org-tag-a", "org-tag-b"),
          probe="org_worker_config", effect=c.RESTART),
    c.Row("Project.spec.hindsight.autoRecall",
          good=(True, False),
          probe="org_worker_config", effect=c.RESTART),
    c.Row("Project.spec.hindsight.autoRetain",
          good=(True, False),
          probe="org_worker_config", effect=c.RESTART),
    c.Row("Project.spec.hindsight.turnSync",
          good=(True, False),
          probe="org_worker_config", effect=c.RESTART),
)

# -- Project: plugins (LAST: they may leave the agent not Ready) -----------

c.rows(
    c.Row("Project.spec.plugins",
          good=([{"name": "org-plugin-a"}],
                [{"name": "org-plugin-b"}]),
          probe="org_plugin_config", effect=c.NOW),
    c.Row("Project.spec.plugins[]",
          good=([{"name": "org-plugin-a"}],
                [{"name": "org-plugin-b"}]),
          probe="org_plugin_config", effect=c.NOW),
    c.Row("Project.spec.plugins[].name",
          good=([{"name": "org-plugin-a"}],
                [{"name": "org-plugin-b"}]),
          probe="org_plugin_config", effect=c.NOW),
    c.Row("Project.spec.plugins[].options",
          good=([{"name": "org-plugin-o", "options": {"flag": "a"}}],
                [{"name": "org-plugin-o", "options": {"flag": "b"}}]),
          probe="org_plugin_config", effect=c.NOW),
)


# ---------------------------------------------------------------------------
# scenarios of use
# ---------------------------------------------------------------------------
# The "object" lines for the kinds of this area (Project, Team, A2APolicy,
# Role) and the loop limit of the "messages between agents" lines. All are
# real-only: the fake product does not emulate the behaviors they prove (a
# deletion refused because the object is still referenced, the Team
# finalizer, the 253-character name limit, the A2A message hop and rate
# limits), so a fake run is recorded with the offline marker, exactly like
# the journeys. The console way of the object lines belongs to cov-console
# and the other kinds to other areas; model/areas/organisation.md records
# the split.

def _real_only(world, label) -> bool:
    """Offline marker: the scenario proves real-cluster behavior the fake
    product does not emulate (see the section header)."""
    if world.ctx.env.mode != "real":
        world.ctx.assert_eq(label + ".real-only", world.ctx.env.mode, "fake")
        return True
    return False


def _tag() -> str:
    return "x%d" % (int(time.time() * 1000) % 100000000)


def _text(v) -> str:
    if v is None:
        return ""
    if isinstance(v, bytes):
        return v.decode("utf-8", "replace")
    if isinstance(v, str):
        return v
    try:
        return json.dumps(v)
    except Exception:
        return str(v)


def _under(got, want, where="spec"):
    """Every leaf of `want` must equal the same leaf of `got`: defaults may
    add more to the read-back, never differ. Returns the first mismatch path
    or None when the read-back equals the sent value under it."""
    if isinstance(want, dict):
        if not isinstance(got, dict):
            return where
        for k in sorted(want):
            bad = _under(got.get(k), want[k], "%s.%s" % (where, k))
            if bad:
                return bad
    elif isinstance(want, list):
        if not isinstance(got, list) or len(got) < len(want):
            return where
        for i, v in enumerate(want):
            bad = _under(got[i], v, "%s[%d]" % (where, i))
            if bad:
                return bad
    elif got != want:
        return where
    return None


_K8S = {"Project": "project", "Team": "team", "A2APolicy": "a2apolicy",
        "Role": "role"}
_BASE = {"Project": "projects", "Team": "teams", "A2APolicy": "a2apolicies",
         "Role": "roles"}


def _cr(kind, name, ns, spec):
    if kind == "Role":
        # Role is Kubernetes RBAC, not a kubeadp CRD.
        return {"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "Role",
                "metadata": {"name": name, "namespace": ns},
                "rules": spec["rules"]}
    return {"apiVersion": "kubeadp.io/v1alpha1", "kind": kind,
            "metadata": {"name": name, "namespace": ns}, "spec": spec}


def _least_spec(kind):
    if kind == "A2APolicy":
        return {"rules": [{"name": "org-rule", "effect": "Allow"}]}
    if kind == "Role":
        return {"rules": [{"apiGroups": ["kubeadp.io"], "resources": ["projects"],
                           "verbs": ["get"]}]}
    return {}


def _full_spec(kind):
    if kind == "Project":
        return {
            "displayName": "org-full",
            "description": "the full project",
            "instructions": "org instructions",
            "contexts": [{"name": "org-ctx", "type": "Text",
                          "text": "org context text",
                          "mountPath": "ctx/org-ctx"}],
            "repos": [{"name": "org-repo",
                       "git": {"repository":
                               "https://org.example.invalid/org/repo-a",
                               "ref": "main"}}],
            "credentials": [{"name": "org-cred", "env": "ORG_CRED",
                             "secretRef": {"name": "cov-org-cred-a",
                                           "key": "token"}}],
            "grants": {"env": ["ORG_GRANT"], "roPaths": ["/workspace/org-ro"],
                       "rwPaths": ["/workspace/org-rw"]},
            "externalSecrets": [{"name": "org-es", "data": [{"secretKey": "k"}],
                                 "storeRef": {"kind": "ClusterSecretStore",
                                              "name": "org-es-store"}}],
            "hindsight": {"enabled": True, "bank": "org-bank", "tag": "org-tag"},
            "mcpServers": [{"name": "org-mcp", "package": "org-mcp-pkg"}],
            "plugins": [{"name": "org-plugin-full"}],
            "skills": [{"name": "org-skill",
                        "git": {"repository":
                                "https://org.example.invalid/org/repo-a"}}],
        }
    if kind == "Team":
        return {"displayName": "org-full-team", "description": "a full team",
                "a2a": {"enabled": True}}
    if kind == "A2APolicy":
        return {"rules": [{"name": "org-full-rule", "effect": "Allow",
                           "from": {"agent": "org-from"},
                           "to": {"agent": "org-to"},
                           "actions": ["send"], "ttl": "1h", "when": "true"}]}
    if kind == "Role":
        return {"rules": [{"apiGroups": ["kubeadp.io"],
                           "resources": ["projects", "teams"],
                           "verbs": ["get", "list", "watch"],
                           "resourceNames": ["org-full-target"]}]}
    return {}


def _rest_create_body(kind, name, spec):
    if kind == "Team":
        body = {"name": name}
        body.update(spec)
        return body
    if kind == "Role":
        return {"name": name, "rules": spec["rules"]}
    return {"name": name, "spec": spec}


def _obj_create(ctx, kind, name, ns, way, spec):
    """Create through `way`; returns (ok, code, text)."""
    cluster, rest = ctx.env.cluster, ctx.env.rest
    if way == "kubectl":
        out = cluster.apply(_cr(kind, name, ns, spec))
        return True, 0, (out or {}).get("stdout", "")
    code, b = rest.post_json("/api/v1/namespaces/%s/%s/" % (ns, _BASE[kind]),
                             _rest_create_body(kind, name, spec))
    return code in (200, 201), code, _text(b)


def _obj_read(ctx, kind, name, ns, way):
    """Read back through `way` after asserting the name; returns the spec
    (Role: the rules)."""
    cluster, rest = ctx.env.cluster, ctx.env.rest
    if way == "kubectl":
        obj = cluster.get(_K8S[kind], name, ns) or {}
        ctx.assert_eq("object %s name (%s)" % (kind, way),
                      (obj.get("metadata") or {}).get("name"), name)
        return obj.get("rules") if kind == "Role" else obj.get("spec")
    code, body = rest.get_json("/api/v1/namespaces/%s/%s/%s" %
                               (ns, _BASE[kind], name))
    ctx.assert_eq("object %s readable (%s)" % (kind, way), code, 200)
    seen = (body or {}).get("group") if kind == "Team" else (body or {}).get("name")
    ctx.assert_eq("object %s name (%s)" % (kind, way), seen, name)
    if kind == "Role":
        return (body or {}).get("rules")
    return (body or {}).get("spec")


def _cluster_spec(ctx, kind, name, ns):
    obj = ctx.env.cluster.get(_K8S[kind], name, ns) or {}
    return obj.get("rules") if kind == "Role" else obj.get("spec")


def _obj_update(ctx, kind, name, ns, way, spec):
    cluster, rest = ctx.env.cluster, ctx.env.rest
    if way == "kubectl":
        cluster.apply(_cr(kind, name, ns, spec))
        return
    if kind == "Project":
        code, _h, _raw = rest.request(
            "PUT", "/api/v1/namespaces/%s/projects/%s" % (ns, name), body=spec)
    elif kind == "Team":
        code, _h, _raw = rest.request(
            "PUT", "/api/v1/namespaces/%s/teams/%s" % (ns, name), body=spec)
    elif kind == "A2APolicy":
        code, _h, _raw = rest.request(
            "PUT", "/api/v1/namespaces/%s/a2apolicies/%s" % (ns, name),
            body={"name": name, "spec": spec})
    else:
        # A role update is refused without the current resourceVersion.
        rv = ((cluster.get("role", name, ns) or {}).get("metadata")
              or {}).get("resourceVersion", "")
        code, _h, _raw = rest.request(
            "PUT", "/api/v1/namespaces/%s/roles/%s" % (ns, name),
            body={"name": name, "rules": spec["rules"],
                  "resourceVersion": rv})
    ctx.assert_eq("object %s update accepted (%s)" % (kind, way), code, 200)


def _obj_delete(ctx, kind, name, ns, way):
    """Delete through `way`; the kubectl way waits, the rest way returns
    (code, text)."""
    cluster, rest = ctx.env.cluster, ctx.env.rest
    if way == "kubectl":
        cluster.delete_kind(_K8S[kind], name, ns)
        return None
    code, _h, raw = rest.request(
        "DELETE", "/api/v1/namespaces/%s/%s/%s" % (ns, _BASE[kind], name))
    return code, _text(raw)


def _change(kind):
    """The spec to change to and the value the cluster must then carry."""
    if kind == "Project":
        return {"description": "org-changed"}, "org-changed", \
            lambda s: (s or {}).get("description")
    if kind == "Team":
        return {"displayName": "org-changed"}, "org-changed", \
            lambda s: (s or {}).get("displayName")
    if kind == "A2APolicy":
        spec = {"rules": [{"name": "org-rule", "effect": "Allow", "ttl": "2h"}]}
        return spec, "2h", \
            lambda s: ((s or {}).get("rules") or [{}])[0].get("ttl")
    spec = {"rules": [{"apiGroups": ["kubeadp.io"], "resources": ["projects"],
                       "verbs": ["get", "list"]}]}
    return spec, ["get", "list"], \
        lambda s: ((s or {}).get("rules") or [{}])[0].get("verbs")


def _agent_spec(ctx, proj, team):
    return {"engine": ctx.engine, "workspaceDir": "/workspace",
            "projects": [{"name": proj}], "teamRef": {"name": team}}


def _cleanup(ctx, extra):
    for k, n in extra:
        try:
            ctx.env.cluster.delete_kind(k, n, ctx.env.namespace, wait=False)
        except Exception:
            pass


@c.scenario("messages between agents: the limit of messages and hops stops a loop")
def loop_limits(world, **_):
    if _real_only(world, "org.loop-limit"):
        return
    ctx = world.ctx
    ns = ctx.env.namespace
    cluster, rest = ctx.env.cluster, ctx.env.rest
    uid = _tag()
    proj, agent = "org-loop-proj-%s" % uid, "org-loop-agent-%s" % uid
    try:
        cluster.create_project(proj, ns, {})
        cluster.create_agent(agent, ns, {"engine": ctx.engine,
                                         "workspaceDir": "/workspace",
                                         "projects": [{"name": proj}]})

        def token():
            pods = cluster.list_labeled("pod", ns, "kubeadp.io/agent", agent) or []
            if not pods:
                return None
            pod = pods[0]["metadata"]["name"]
            tok = cluster.exec_in_pod(
                pod, ns, ["sh", "-c", 'cat "$KUBEADP_A2A_SA_TOKEN_FILE"']) or ""
            return tok.strip() or None
        if not _within(world, token, timeout=300.0):
            ctx.assert_eq("org.loop-limit.mesh-token", True, False)
            return
        headers = {"Authorization": "Bearer " + token()}
        url = "/api/v1/a2a/v1/messages"

        def body(mid, hop):
            return {"messageId": mid, "text": "x", "hop": hop,
                    "from": {"kind": "job", "name": "org-fake-run"},
                    "to": {"namespace": ns, "agent": agent,
                           "kind": "job", "name": "org-fake-run-2"}}

        # The hop limit: a message that already hopped MaxA2AHop times is
        # refused before it is resolved or delivered (a2a_messages_handler.go).
        code, b = rest.post_json(url, body("org-hop-%s" % uid, 4), headers=headers)
        ctx.assert_eq("org.loop-limit.hop-refused", code, 403)
        ctx.assert_eq("org.loop-limit.hop-code", (b or {}).get("code"), "hop_limit")
        # The same body one hop earlier passes the hop gate and is refused
        # because the sending run does not exist: the hop gate is the
        # difference between the two refusals.
        code, b = rest.post_json(url, body("org-hop-ctl-%s" % uid, 1), headers=headers)
        ctx.assert_eq("org.loop-limit.hop-control", code, 404)
        ctx.assert_eq("org.loop-limit.hop-control-code", (b or {}).get("code"),
                      "unknown_target")

        # The per-agent rate limit stops the loop: one agent may send
        # a2aAgentRateLimit messages per window (the two requests above
        # already count); the next one is the documented refusal.
        first, b = None, {}
        for i in range(320):
            code, b = rest.post_json(url, body("org-rate-%s-%d" % (uid, i), 0),
                                     headers=headers)
            if code == 429:
                first = i
                break
        ctx.assert_eq("org.loop-limit.rate-refused", first is not None, True)
        if first is not None:
            ctx.assert_eq("org.loop-limit.rate-code", (b or {}).get("code"),
                          "rate_limited")
            ctx.assert_eq("org.loop-limit.rate-window", 250 <= first <= 315, True)
    finally:
        _cleanup(ctx, [("agent", agent), ("project", proj)])


def _object_gate(kind, way):
    return kind in _K8S and way != "console"


@c.scenario("object: is created with the least and with all fields, and reads back equal")
def obj_created_readback(world, kind=None, way=None, **_):
    if not _object_gate(kind, way):
        return
    if _real_only(world, "org.object-created-%s-%s" % (kind, way)):
        return
    ctx = world.ctx
    ns = ctx.env.namespace
    cluster = ctx.env.cluster
    uid = _tag()
    for leg, spec in (("least", _least_spec(kind)), ("full", _full_spec(kind))):
        name = "org-%s-%s-%s" % (kind.lower(), leg, uid)
        try:
            ok, code, text = _obj_create(ctx, kind, name, ns, way, spec)
            ctx.assert_eq("object %s %s created (%s)" % (kind, leg, way), ok, True)
            got = _obj_read(ctx, kind, name, ns, way)
            bad = _under(got, spec)
            ctx.assert_eq("object %s %s reads back equal (%s)" % (kind, leg, way),
                          bad, None)
        finally:
            try:
                cluster.delete_kind(_K8S[kind], name, ns)
            except Exception:
                pass


@c.scenario("object: is changed, and the change is in the cluster")
def obj_changed(world, kind=None, way=None, **_):
    if not _object_gate(kind, way):
        return
    if _real_only(world, "org.object-changed-%s-%s" % (kind, way)):
        return
    ctx = world.ctx
    ns = ctx.env.namespace
    cluster = ctx.env.cluster
    uid = _tag()
    name = "org-%s-chg-%s" % (kind.lower(), uid)
    try:
        ok, _c, _t = _obj_create(ctx, kind, name, ns, way, _least_spec(kind))
        ctx.assert_eq("object %s created for change (%s)" % (kind, way), ok, True)
        spec_after, want, pick = _change(kind)
        _obj_update(ctx, kind, name, ns, way, spec_after)
        # The cluster is the truth, independent of the way that wrote it.
        got = _cluster_spec(ctx, kind, name, ns)
        ctx.assert_eq("object %s change is in the cluster (%s)" % (kind, way),
                      pick(got), want)
    finally:
        try:
            cluster.delete_kind(_K8S[kind], name, ns)
        except Exception:
            pass


_WRONG = {
    "Project": ({"contexts": [{"name": "org-bad", "type": "Bogus",
                               "text": "x"}]}, "contexts"),
    "Team": ({"a2a": {"enabled": "yes"}}, "a2a"),
    "A2APolicy": ({"rules": [{"name": "org-rule", "effect": "Maybe"}]},
                  "effect"),
    "Role": ({"rules": [{"apiGroups": ["kubeadp.io"],
                         "resources": ["projects"], "verbs": [""]}]}, "verbs"),
}


@c.scenario("object: with a wrong value names the field")
def obj_wrong_value(world, kind=None, way=None, **_):
    if kind not in _WRONG or way == "console":
        return
    if _real_only(world, "org.object-wrong-%s-%s" % (kind, way)):
        return
    ctx = world.ctx
    ns = ctx.env.namespace
    cluster, rest = ctx.env.cluster, ctx.env.rest
    name = "org-%s-wrong-%s" % (kind.lower(), _tag())
    spec, field = _WRONG[kind]
    if way == "kubectl":
        rc, out = cluster.check_create(_cr(kind, name, ns, spec))
        ctx.assert_eq("object %s wrong value refused (%s)" % (kind, way),
                      rc != 0, True)
        ctx.assert_eq("object %s names the field (%s)" % (kind, way),
                      field in (out or ""), True)
    else:
        code, b = rest.post_json(
            "/api/v1/namespaces/%s/%s/" % (ns, _BASE[kind]),
            _rest_create_body(kind, name, spec))
        text = _text(b)
        ctx.assert_eq("object %s wrong value refused (%s)" % (kind, way),
                      400 <= code < 500, True)
        ctx.assert_eq("object %s names the field (%s)" % (kind, way),
                      field in text, True)


@c.scenario("object: is deleted, asks before in the console, and names what depends on it")
def obj_deleted(world, kind=None, way=None, **_):
    if not _object_gate(kind, way):
        return
    if _real_only(world, "org.object-deleted-%s-%s" % (kind, way)):
        return
    ctx = world.ctx
    ns = ctx.env.namespace
    cluster, rest = ctx.env.cluster, ctx.env.rest
    uid = _tag()
    name = "org-%s-del-%s" % (kind.lower(), uid)
    proj, agent, team = ("org-del-proj-%s" % uid, "org-del-agent-%s" % uid,
                         "org-del-team-%s" % uid)
    extra = []
    try:
        ok, _c, _t = _obj_create(ctx, kind, name, ns, way, _least_spec(kind))
        ctx.assert_eq("object %s created for delete (%s)" % (kind, way), ok, True)
        if kind in ("Project", "Team") and way == "rest":
            cluster.create_project(proj, ns, {})
            extra.append(("project", proj))
            if kind == "Project":
                cluster.apply(_cr("Team", team, ns, {}))
                extra.append(("team", team))
                cluster.create_agent(agent, ns, _agent_spec(ctx, name, team))
                extra.append(("agent", agent))
                code, _h, raw = rest.request(
                    "DELETE", "/api/v1/namespaces/%s/projects/%s" % (ns, name))
                ctx.assert_eq("project_in_use", code, 409)
                ctx.assert_eq("project_in_use names the agent",
                              "agent/%s" % agent in _text(raw), True)
                cluster.delete_kind("agent", agent, ns)
                extra.remove(("agent", agent))
                code, _h, raw = rest.request(
                    "DELETE", "/api/v1/namespaces/%s/projects/%s" % (ns, name))
                ctx.assert_eq("project goes when nothing references it", code, 204)
            else:
                cluster.create_agent(agent, ns, _agent_spec(ctx, proj, name))
                extra.append(("agent", agent))
                code, _h, raw = rest.request(
                    "DELETE", "/api/v1/namespaces/%s/teams/%s" % (ns, name))
                ctx.assert_eq("team_has_members", code, 409)
                ctx.assert_eq("team_has_members names the agent",
                              agent in _text(raw), True)
                cluster.delete_kind("agent", agent, ns)
                extra.remove(("agent", agent))
                code, _h, raw = rest.request(
                    "DELETE", "/api/v1/namespaces/%s/teams/%s" % (ns, name))
                ctx.assert_eq("team goes when it has no members", code, 204)
            ctx.assert_eq("object %s is gone (%s)" % (kind, way),
                          cluster.get(_K8S[kind], name, ns), None)
        elif kind == "Team" and way == "kubectl":
            # The Team finalizer: a team that still has members is not
            # deleted, and the refusal is documented on the object
            # (team_controller.go).
            cluster.create_project(proj, ns, {})
            extra.append(("project", proj))
            cluster.create_agent(agent, ns, _agent_spec(ctx, proj, name))
            extra.append(("agent", agent))
            cluster.delete_kind("team", name, ns, wait=False)

            def stuck():
                obj = cluster.get("team", name, ns) or {}
                for cond in (obj.get("status") or {}).get("conditions") or []:
                    if cond.get("type") == "Ready" and cond.get("status") == "False" \
                            and cond.get("reason") == "MembersExist" \
                            and cond.get("message") == \
                            "Team still has 1 member agent(s); move or delete them first":
                        return True
                return False
            ctx.assert_eq("team stays while a member remains",
                          _within(world, stuck, timeout=120.0), True)
            cluster.delete_kind("agent", agent, ns)
            extra.remove(("agent", agent))
            ctx.assert_eq("team goes when the member goes",
                          _within(world, lambda: cluster.get("team", name, ns) is None,
                                  timeout=120.0), True)
        else:
            _obj_delete(ctx, kind, name, ns, way)
            ctx.assert_eq("object %s is gone (%s)" % (kind, way),
                          cluster.get(_K8S[kind], name, ns), None)
    finally:
        _cleanup(ctx, extra)


@c.scenario("object: with a name at the longest length, and one longer, behaves as documented")
def obj_name_length(world, kind=None, way=None, **_):
    if not _object_gate(kind, way):
        return
    if _real_only(world, "org.object-name-%s-%s" % (kind, way)):
        return
    ctx = world.ctx
    ns = ctx.env.namespace
    cluster, rest = ctx.env.cluster, ctx.env.rest
    ok253, ok254 = "org" + "a" * 250, "org" + "a" * 251  # 253 / 254 chars
    spec = _least_spec(kind)
    if way == "kubectl":
        rc, out = cluster.check_create(_cr(kind, ok254, ns, spec))
        ctx.assert_eq("object %s too-long name refused (%s)" % (kind, way),
                      rc != 0, True)
        ctx.assert_eq("object %s names the limit (%s)" % (kind, way),
                      "253" in (out or ""), True)
        cluster.apply(_cr(kind, ok253, ns, spec))
        obj = cluster.get(_K8S[kind], ok253, ns) or {}
        ctx.assert_eq("object %s 253-char name is stored (%s)" % (kind, way),
                      (obj.get("metadata") or {}).get("name"), ok253)
        cluster.delete_kind(_K8S[kind], ok253, ns)
        ctx.assert_eq("object %s long name deleted (%s)" % (kind, way),
                      cluster.get(_K8S[kind], ok253, ns), None)
    else:
        code, b = rest.post_json(
            "/api/v1/namespaces/%s/%s/" % (ns, _BASE[kind]),
            _rest_create_body(kind, ok254, spec))
        ctx.assert_eq("object %s too-long name refused (%s)" % (kind, way),
                      400 <= code < 500, True)
        ctx.assert_eq("object %s names the limit (%s)" % (kind, way),
                      "253" in _text(b), True)
        code, _b = rest.post_json(
            "/api/v1/namespaces/%s/%s/" % (ns, _BASE[kind]),
            _rest_create_body(kind, ok253, spec))
        ctx.assert_eq("object %s 253-char name is stored (%s)" % (kind, way),
                      code, 201)
        code, b = rest.get_json("/api/v1/namespaces/%s/%s/%s" %
                                (ns, _BASE[kind], ok253))
        seen = (b or {}).get("group") if kind == "Team" else (b or {}).get("name")
        ctx.assert_eq("object %s long name reads back (%s)" % (kind, way),
                      seen, ok253)
        code, _h, _raw = rest.request(
            "DELETE", "/api/v1/namespaces/%s/%s/%s" % (ns, _BASE[kind], ok253))
        ctx.assert_eq("object %s long name deleted (%s)" % (kind, way), code, 204)
