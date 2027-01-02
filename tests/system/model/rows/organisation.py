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
import subprocess
import threading
import time

import contract as c
from load import (CronTrigger, Disturber, Ledger, Reader, Sampler,
                  SessionUser, Submitter, Watcher, is_terminal)
from rows.shared import (gone as _gone, mesh_token, probe_job as _run_job,
                         probe_timeout as _timeout, tag as _tag,
                         within as _within)
from rest import RestClient
from rows.support import (_ensure_configmap, _ensure_secret, _in_cluster,
                          _log_events, _make_session, _open_ws, _phase_of,
                          _session_log, _session_url, _start_session,
                          _term_ws, _wait_running, _ws_read, pod_sqlite_row)

_PREFIX = "cov-org"
_MESH_TEAM = _PREFIX + "-mesh"
_MESH_PROJECT = _PREFIX + "-mesh-proj"
_MESH_AGENTS = (_PREFIX + "-agent-a", _PREFIX + "-agent-b")


# ---------------------------------------------------------------------------
# helpers
# ---------------------------------------------------------------------------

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


# ---------------------------------------------------------------------------
# fixtures
#
# The walker calls a fixture once per row before it proves the row. A fixture
# prepares the world the row points at and RETURNS the values this world
# materializes (or None to keep row.good); it never writes the row, works
# offline (computing from world.notes only) and idempotently.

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
# Role) and the loop limit of the "messages between agents" lines. The
# console way of the object lines belongs to cov-console and the other kinds
# to other areas: for those dimensions the scenarios say NotClaimed, and
# model/areas/organisation.md records the split.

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
    # Every create route answers exactly 201; an existing object is a
    # documented 409 and there is no 200 path.
    return code == 201, code, _text(b)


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
        _gone(ctx, k, n, ctx.env.namespace)


def _loop_world(world, engine, src_kind, dst_kind):
    """The relay world of the loop line: a team, a project, two agents, and
    one LIVE run of the line's from-kind on the sender and of its to-kind on
    the receiver (a holding job, a started session). Finished or not yet
    started runs are dead targets for the resolver, so both runs must be
    live before the loop runs."""
    ctx = world.ctx
    ns, cluster, rest = ctx.env.namespace, ctx.env.cluster, ctx.env.rest
    base = rest.base + "/api/v1/namespaces/%s" % ns
    tag = _tag()
    team, proj = "org-loop-team-%s" % tag, "org-loop-proj-%s" % tag
    a, b = "org-loop-a-%s" % tag, "org-loop-b-%s" % tag
    runa, runb = "org-loop-ra-%s" % tag, "org-loop-rb-%s" % tag

    class P:
        pass
    p = P()
    p.ns, p.team, p.proj, p.a, p.b = ns, team, proj, a, b
    p.runa, p.runb, p.src_kind, p.dst_kind = runa, runb, src_kind, dst_kind
    p.extra = [("team", team), ("project", proj), ("agent", a), ("agent", b)]
    p.cleanup = lambda: _loop_cleanup(ctx, p)
    cluster.apply(_cr("Team", team, ns, {}))
    cluster.create_project(proj, ns, {})
    for agent in (a, b):
        cluster.create_agent(agent, ns, {"engine": engine,
                                         "workspaceDir": "/workspace",
                                         "projects": [{"name": proj}],
                                         "teamRef": {"name": team}})
    if not _in_cluster(world):
        ctx.fail("org.loop-limit.offline")
        return p
    if not _within(world, lambda: mesh_token(world, a) and mesh_token(world, b),
                   timeout=300.0):
        ctx.fail("org.loop-limit.mesh-token")
        return p
    for name, agent, kind in ((runa, a, src_kind), (runb, b, dst_kind)):
        if kind == "job":
            cluster.create_job(name, ns, {"agentRef": {"name": agent},
                                          "project": proj,
                                          "model": "mock-model-a"},
                               "j5_stall", engine, "org loop hold",
                               wait_terminal=False)
        else:
            code, _b = rest.post_json(base + "/agentsessions",
                                      {"name": name, "agentName": agent,
                                       "project": proj, "model": "mock-model-a",
                                       "spec": {"acceptTerms": True}})
            ctx.assert_eq("org.loop-limit.session.create.%s" % agent, code,
                          201)
            if not _within(world, lambda n=name: ((cluster.get(
                    "agentsession", n, ns) or {}).get("status") or {}).get(
                    "sessionId"), timeout=180.0):
                ctx.assert_eq("org.loop-limit.session.bound.%s" % agent,
                              True, False)
                return p
            code, _b = rest.post_json(base + "/agentsessions/%s/start" % name,
                                      {})
            ctx.assert_eq("org.loop-limit.session.start.%s" % agent, code,
                          200)
    p.token = lambda agent: mesh_token(world, agent)
    return p


def _loop_cleanup(ctx, p):
    """The runs go (a held job is stopped and deleted, a session is stopped
    and deleted), then the team, the project and the agents."""
    ns, cluster, rest = ctx.env.namespace, ctx.env.cluster, ctx.env.rest
    base = rest.base + "/api/v1/namespaces/%s" % ns
    for name, kind in ((p.runa, p.src_kind), (p.runb, p.dst_kind)):
        if kind == "job":
            if not _job_gone(cluster, ns, name):
                cluster.free_job(name, ns)
            _gone(ctx, "job", name, ns)
        else:
            rest.post_json(base + "/agentsessions/%s/stop" % name, {})
            _gone(ctx, "agentsession", name, ns)
    _cleanup(ctx, p.extra)


@c.scenario("messages between agents: the limit of messages and hops "
            "stops a loop")
def loop_limits(world, engine=None, **settings):
    """Two agents relaying each other's messages form the loop, with a live
    run of the line's from-kind on the sender and of its to-kind on the
    receiver. The product stops it three ways, in the handler's check order
    (a2a_messages_handler.go): the hop counter refuses the message that has
    hopped MaxA2AHop=4 times (the relay dies mid-loop), the message id is
    refused once handled (the same message cannot loop a second time), and
    the per-run then the per-agent message limit (30 then 300 a minute)
    refuse the flood."""
    ctx = world.ctx
    p = _loop_world(world, engine or ctx.engine, settings.get("from", "job"),
                    settings.get("to", "job"))
    try:
        if not _in_cluster(world):
            return
        url = "/api/v1/a2a/v1/messages"
        rest = ctx.env.rest
        tag = _tag()

        def m(mid, hop, src, dst):
            return {"messageId": mid, "text": "loop", "hop": hop,
                    "from": {"kind": p.src_kind, "name": src},
                    "to": {"namespace": p.ns,
                           "agent": p.b if src == p.runa else p.a,
                           "kind": p.dst_kind, "name": dst}}

        # The relay: four hops are delivered (the loop runs), the fifth
        # message of the loop has hopped MaxA2AHop times and is refused.
        steps = (("loop-1-%s" % tag, 0, p.runa, p.runb, p.a),
                 ("loop-2-%s" % tag, 1, p.runb, p.runa, p.b),
                 ("loop-3-%s" % tag, 2, p.runa, p.runb, p.a),
                 ("loop-4-%s" % tag, 3, p.runb, p.runa, p.b))
        for mid, hop, src, dst, sender in steps:
            code, b = rest.post_json(
                url, m(mid, hop, src, dst),
                headers={"Authorization": "Bearer " + p.token(sender)})
            ctx.assert_eq("org.loop-limit.hop-%d.delivered" % hop, code, 200,
                          detail="body=%r" % (b,))
            ctx.assert_eq("org.loop-limit.hop-%d.delivery" % hop,
                          (b or {}).get("delivered"), True)
        code, b = rest.post_json(url, m("loop-5-%s" % tag, 4, p.runa, p.runb),
                                 headers={"Authorization":
                                          "Bearer " + p.token(p.a)})
        ctx.assert_eq("org.loop-limit.hop-limit", code, 403)
        ctx.assert_eq("org.loop-limit.hop-limit-code", (b or {}).get("error"),
                      "hop_limit")
        # The looped message with its id is not a second message: the
        # duplicate is refused (the id is held for 10 minutes).
        code, b = rest.post_json(url, m("loop-1-%s" % tag, 0, p.runa, p.runb),
                                 headers={"Authorization":
                                          "Bearer " + p.token(p.a)})
        ctx.assert_eq("org.loop-limit.duplicate", code, 409)
        ctx.assert_eq("org.loop-limit.duplicate-code", (b or {}).get("error"),
                      "duplicate")
        # The flood: the per-run limit (30 a minute) refuses first, the
        # per-agent limit (300 a minute) refuses the rest of the burst.
        # Three run hits (two relayed hops and the duplicate) and four agent
        # hits (plus the hop-refused one) already count.
        run_at, agent_at = None, None
        for i in range(320):
            code, b = rest.post_json(
                url, m("loop-flood-%s-%d" % (tag, i), 0, p.runa, p.runb),
                headers={"Authorization": "Bearer " + p.token(p.a)})
            if code != 429:
                continue
            if (b or {}).get("error") != "rate_limited":
                continue
            text = (b or {}).get("message") or ""
            if "this run sends" in text and run_at is None:
                run_at = i
            if "this agent sends" in text and agent_at is None:
                agent_at = i
        ctx.assert_eq("org.loop-limit.run-limit", run_at is not None, True)
        ctx.assert_eq("org.loop-limit.agent-limit", agent_at is not None,
                      True)
        ctx.assert_eq("org.loop-limit.run-limit-first",
                      run_at is not None and agent_at is not None
                      and run_at < agent_at, True)
        ctx.assert_eq("org.loop-limit.run-limit-window",
                      run_at is not None and 25 <= run_at <= 40, True)
        ctx.assert_eq("org.loop-limit.agent-limit-window",
                      agent_at is not None and 285 <= agent_at <= 315, True)
    finally:
        p.cleanup()
def _object_way(kind, way):
    """The object lines claim only the kubectl and rest ways of the kinds of
    this area; every other dimension is claimed elsewhere (cov-console for
    the console way, the other areas for their kinds)."""
    if way == "console":
        raise c.NotClaimed("the console way of the object lines is cov-console's")
    if kind not in _K8S:
        raise c.NotClaimed("the %s object line is another area's" % kind)


@c.scenario("object: is created with the least and with all fields, and reads back equal")
def obj_created_readback(world, kind=None, way=None, **_):
    _object_way(kind, way)
    ctx = world.ctx
    ns = ctx.env.namespace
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
            _gone(ctx, _K8S[kind], name, ns)


@c.scenario("object: is changed, and the change is in the cluster")
def obj_changed(world, kind=None, way=None, **_):
    _object_way(kind, way)
    ctx = world.ctx
    ns = ctx.env.namespace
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
        _gone(ctx, _K8S[kind], name, ns)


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
    _object_way(kind, way)
    if kind not in _WRONG:
        raise c.NotClaimed("the %s object line is another area's" % kind)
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


@c.scenario("object: is deleted, asks before in the console, and names what depends on it",
            unproven="the question in the console needs the browser")
def obj_deleted(world, kind=None, way=None, **_):
    _object_way(kind, way)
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
        # Read the object back through the way that created it: a product
        # that stores nothing cannot carry the deletion proof.
        if way == "kubectl":
            obj = cluster.get(_K8S[kind], name, ns) or {}
            ctx.assert_eq("object %s is there before delete (%s)" % (kind, way),
                          (obj.get("metadata") or {}).get("name"), name)
        else:
            code, _b = rest.get_json("/api/v1/namespaces/%s/%s/%s" %
                                     (ns, _BASE[kind], name))
            ctx.assert_eq("object %s is there before delete (%s)" % (kind, way),
                          code, 200)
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
    _object_way(kind, way)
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


def _second_spec(kind):
    """A spec different from _change(kind)'s, for the second writer."""
    if kind == "Project":
        return {"description": "org-second"}
    if kind == "Team":
        return {"displayName": "org-second"}
    if kind == "A2APolicy":
        return {"rules": [{"name": "org-rule", "effect": "Allow", "ttl": "3h"}]}
    return {"rules": [{"apiGroups": ["kubeadp.io"], "resources": ["projects"],
                       "verbs": ["list"]}]}


def _conflict_text(kind):
    """The clear text the product answers with when the write is stale."""
    if kind == "Role":
        return "has been modified"  # the API server's conflict, passed through
    return ("was modified by another user. "
            "Reload the page and repeat the change")


@c.scenario("object: changed by two at once refuses the second with a clear text")
def obj_two_at_once(world, kind=None, way=None, **_):
    if way == "console":
        raise c.NotClaimed("the console way of the object lines is cov-console's")
    if kind not in _K8S:
        raise c.NotClaimed("the %s object line is another area's" % kind)
    if kind == "Team" and way == "rest":
        raise c.NotClaimed("the Team update route re-reads the object before "
                           "it writes, so two REST writers never conflict; "
                           "the kubectl way carries the line")
    ctx = world.ctx
    ns = ctx.env.namespace
    cluster, rest = ctx.env.cluster, ctx.env.rest
    name = "org-two-%s" % _tag()
    spec_a, want, pick = _change(kind)
    spec_b = _second_spec(kind)
    try:
        ok, _code, _out = _obj_create(ctx, kind, name, ns, way, _least_spec(kind))
        ctx.assert_eq("object %s created for the contest (%s)" % (kind, way),
                      ok, True)
        if not _in_cluster(world):
            ctx.fail("two writers offline")
        path = "/api/v1/namespaces/%s/%s/%s" % (ns, _BASE[kind], name)
        if way == "kubectl":
            rv1 = ((cluster.get(_K8S[kind], name, ns) or {}).get("metadata")
                   or {}).get("resourceVersion")
            # The second writer is a real second kubectl client, another token.
            b = _cr(kind, name, ns, spec_b)
            rc, _out = cluster.apply_as(b, cluster.role_token("admin", ns))
            ctx.assert_eq("the second writer wins (%s)" % way, rc, 0)
            # The first writer still carries the state it read: kubectl
            # replace sends its resourceVersion, so the stale write conflicts.
            a = _cr(kind, name, ns, spec_a)
            a["metadata"]["resourceVersion"] = rv1
            refused, text = False, ""
            try:
                cluster._run("kubectl", "replace", "-f", "-",
                             input_text=json.dumps(a))
            except Exception as e:
                refused, text = True, _text(e)
            ctx.assert_eq("the stale first writer is refused (%s)" % way,
                          refused, True)
            ctx.assert_eq("the refusal says it has been modified (%s)" % way,
                          "has been modified" in text, True)
            cluster.apply(_cr(kind, name, ns, spec_a))
        else:
            if kind in ("Project", "A2APolicy"):
                _code, b0 = rest.get_json(path)
                stale = (b0 or {}).get("generation")
                ctx.assert_eq("the first writer reads the state (%s)" % way,
                              isinstance(stale, int), True)
            else:
                stale = ((cluster.get("role", name, ns) or {}).get("metadata")
                         or {}).get("resourceVersion")
                ctx.assert_eq("the first writer reads the state (%s)" % way,
                              isinstance(stale, str), True)
            # The second writer is a real second client of the same API.
            other = RestClient(rest.base, rest.token)
            if kind == "Project":
                code, _raw = other.request("PATCH", path, body={"spec": spec_b})
            elif kind == "A2APolicy":
                code, _raw = other.request("PUT", path,
                                           body={"name": name, "spec": spec_b})
            else:
                code, _raw = other.request("PUT", path, body={
                    "name": name, "rules": spec_b["rules"],
                    "resourceVersion": stale})
            ctx.assert_eq("the second writer wins (%s)" % way, code, 200)
            if kind == "Project":
                code, raw = rest.request("PATCH", path, body={
                    "spec": spec_a, "generation": stale})
            elif kind == "A2APolicy":
                code, raw = rest.request("PUT", path, body={
                    "name": name, "spec": spec_a, "generation": stale})
            else:
                code, raw = rest.request("PUT", path, body={
                    "name": name, "rules": spec_a["rules"],
                    "resourceVersion": stale})
            ctx.assert_eq("the stale first writer is refused (%s)" % way,
                          code, 409)
            ctx.assert_eq("the refusal is a clear text (%s)" % way,
                          _conflict_text(kind) in _text(raw), True)
            if kind in ("Project", "A2APolicy"):
                _code, b0 = rest.get_json(path)
                fresh = (b0 or {}).get("generation")
                if kind == "Project":
                    code, _raw = rest.request("PATCH", path, body={
                        "spec": spec_a, "generation": fresh})
                else:
                    code, _raw = rest.request("PUT", path, body={
                        "name": name, "spec": spec_a, "generation": fresh})
            else:
                fresh = ((cluster.get("role", name, ns) or {}).get("metadata")
                         or {}).get("resourceVersion")
                code, _raw = rest.request("PUT", path, body={
                    "name": name, "rules": spec_a["rules"],
                    "resourceVersion": fresh})
            ctx.assert_eq("the first writer wins once it re-reads (%s)" % way,
                          code, 200)
        seen = _obj_read(ctx, kind, name, ns, way)
        ctx.assert_eq("the object carries the first writer's value (%s)" % way,
                      pick(seen), want)
    finally:
        _cleanup(ctx, [(_K8S[kind], name)])


@c.scenario("object: is listed, sorted, filtered and paged with 500 objects")
def obj_fifty(world, kind=None, way=None, **_):
    if way == "console":
        raise c.NotClaimed("the console way of the object lines is cov-console's")
    if kind != "CronJob":
        raise c.NotClaimed("the 500 objects of the line are suspended CronJobs; "
                           "500 %s objects would start runs" % kind)
    ctx = world.ctx
    ns = ctx.env.namespace
    cluster, rest = ctx.env.cluster, ctx.env.rest
    uid = _tag()
    agent = "org-500-agent-%s" % uid
    label = "org-500=%s" % uid
    in_cluster = _in_cluster(world)

    def _manifest(i):
        return {"apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob",
                "metadata": {"name": "org-500-%s-%04d" % (uid, i),
                             "namespace": ns, "labels": {"org-500": uid}},
                "spec": {"schedule": "0 0 31 2 *", "concurrencyPolicy": "Forbid",
                         "suspend": True,
                         "jobTemplate": {"spec": {"agentRef": {"name": agent},
                                                  "project": "mock-project",
                                                  "model": "mock/mock-model",
                                                  "description": "500"}}}}
    try:
        cluster.create_agent(agent, ns, {"engine": ctx.engine,
                                         "workspaceDir": "/ws"})
        # The 500 objects are created in one list; suspended, none starts.
        cluster.apply({"apiVersion": "v1", "kind": "List",
                       "items": [_manifest(i) for i in range(500)]})
        if not in_cluster:
            ctx.fail("500 offline")
        if way == "kubectl":
            body = json.loads(cluster._run(
                "kubectl", "get", "cronjobs.kubeadp.io", "-n", ns,
                "-l", label, "-o", "json") or "{}")
            items = body.get("items") or []
            ctx.assert_eq("500 are listed", len(items), 500)
            names = [i.get("metadata", {}).get("name") for i in items]
            ctx.assert_eq("the list is sorted by name", names, sorted(names))
            ctx.assert_eq("the label filter keeps only the 500",
                          len([n for n in names
                               if not n.startswith("org-500-%s-" % uid)]), 0)
            seen, cont = set(), None
            for page in range(1, 6):
                args = ("kubectl", "get", "cronjobs.kubeadp.io", "-n", ns,
                        "-l", label, "-o", "json", "--limit=100")
                if cont:
                    args = args + ("--continue=%s" % cont,)
                body = json.loads(cluster._run(*args) or "{}")
                paged = [i.get("metadata", {}).get("name")
                         for i in body.get("items") or []]
                ctx.assert_eq("500 page %d has 100" % page, len(paged), 100)
                ctx.assert_eq("500 page %d is in name order" % page,
                              paged, sorted(paged))
                ctx.assert_eq("500 page %d adds new objects" % page,
                              len(seen.intersection(paged)), 0)
                seen.update(paged)
                cont = (body.get("metadata") or {}).get("continue")
            ctx.assert_eq("500 the five pages cover all 500", len(seen), 500)
            ctx.assert_eq("500 the pages stop at the end", cont is None, True)
        else:
            base = "/api/v1/namespaces/%s/cronjobs/" % ns
            sel = "labelSelector=" + label
            code, b = rest.get_json(base + "?" + sel)
            ctx.assert_eq("500 rest listed", code, 200)
            ctx.assert_eq("500 rest total", (b or {}).get("total"), 500)
            pag = (b or {}).get("pagination") or {}
            ctx.assert_eq("500 rest pagination total", pag.get("totalCount"), 500)
            first = (b or {}).get("cronJobs") or []
            ctx.assert_eq("500 rest default page is 20", len(first), 20)
            ctx.assert_eq("500 rest default page has more",
                          pag.get("hasMore"), True)
            times = [i.get("createdAt") for i in first]
            ctx.assert_eq("500 rest default page is sorted",
                          times, sorted(times, reverse=True))
            seen = set()
            for off in (0, 100, 200, 300, 400):
                code, b = rest.get_json(base + "?%s&limit=100&offset=%d"
                                        % (sel, off))
                jobs = (b or {}).get("cronJobs") or []
                ctx.assert_eq("500 rest page %d has 100" % off, len(jobs), 100)
                page_names = {i.get("name") for i in jobs}
                ctx.assert_eq("500 rest page %d names are unique" % off,
                              len(page_names), 100)
                ctx.assert_eq("500 rest page %d adds new objects" % off,
                              len(seen.intersection(page_names)), 0)
                seen.update(page_names)
                times = [i.get("createdAt") for i in jobs]
                ctx.assert_eq("500 rest page %d is sorted" % off,
                              times, sorted(times, reverse=True))
            ctx.assert_eq("500 rest the pages cover all 500", len(seen), 500)
            code, b = rest.get_json(base + "?%s&limit=100&offset=500" % sel)
            ctx.assert_eq("500 rest past the end is empty",
                          len((b or {}).get("cronJobs") or []), 0)
            ctx.assert_eq("500 rest past the end says no more",
                          ((b or {}).get("pagination") or {}).get("hasMore"), False)
            one = "org-500-%s-0499" % uid
            code, b = rest.get_json(base + "?name=" + one)
            ctx.assert_eq("500 rest the name filter matches one",
                          (b or {}).get("total"), 1)
            ctx.assert_eq("500 rest the name filter matches it",
                          ((b or {}).get("cronJobs") or [{}])[0].get("name"), one)
    finally:
        if in_cluster:
            cluster._run("kubectl", "delete", "cronjobs.kubeadp.io",
                         "-n", ns, "-l", label, "--wait=false")
        _cleanup(ctx, [("agent", agent)])


# ---------------------------------------------------------------------------
# The "rights" lines (role x sign-in)
# ---------------------------------------------------------------------------
# The sign-in dimension: the token sign-in is driven here over REST with the
# minted ServiceAccount tokens (the J603 mechanism); the oidc sign-in runs
# through the console and Dex, so those dimensions say NotClaimed (cov-
# console). The chart's example roles (charts/kubeadp example-clusterroles)
# are the truth for "beyond its role".


def _role_token(world, role):
    """A bearer token for the named identity: a dedicated ServiceAccount
    bound to the chart's example role (nobody: unbound). Re-calling mints a
    renewed token of the same identity. The objects stay in place; the run
    teardown removes them."""
    ctx = world.ctx
    ns, cluster = ctx.env.namespace, ctx.env.cluster
    name = "org-rt-%s" % role
    _sa(ctx, name)
    if role != "nobody":
        cluster.role_token(role, ns)
        cluster.apply({"apiVersion": "rbac.authorization.k8s.io/v1",
                       "kind": "ClusterRoleBinding",
                       "metadata": {"name": "org-rt-%s" % role},
                       "roleRef": {"apiGroup": "rbac.authorization.k8s.io",
                                   "kind": "ClusterRole", "name": "j10-%s" % role},
                       "subjects": [{"kind": "ServiceAccount", "name": name,
                                     "namespace": ns}]})
    return cluster.sa_token(name, ns)


def _as(world, token):
    """Drive the REST API as the token ("" = the run's own token), the
    J603 _set_token switch."""
    world.ctx.env.rest._role_token = token


def _denied(ctx, surface, code, body, label):
    """The documented refusal: 403 with the Forbidden body naming the
    missing grant (authz.go builds the text), the same check J603 drives."""
    ctx.prove_in("rest", surface, "Forbidden", _text(body), label + ".names-the-grant")
    ctx.assert_eq(label + ".status", code, 403)


def _listed(ctx, surface, code, body, name, label):
    """An allowed read: the answer is 200 and the body carries the named
    object that exists in the cluster (the J603 check)."""
    ctx.prove_in("rest", surface, name, _text(body), label + ".carries-the-object")
    ctx.assert_eq(label + ".status", code, 200)


def _sa(ctx, name):
    """A bare ServiceAccount for a token to be minted for."""
    ctx.env.cluster.apply({"apiVersion": "v1", "kind": "ServiceAccount",
                           "metadata": {"name": name, "namespace": ctx.env.namespace}})


def _granted_sa(ctx, name):
    """The Role/RoleBinding that lets the named ServiceAccount read the
    namespace agents; the case applies them and removes them again."""
    ns = ctx.env.namespace
    role = {"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "Role",
            "metadata": {"name": name + "-role", "namespace": ns},
            "rules": [{"apiGroups": ["kubeadp.io"], "resources": ["agents"],
                       "verbs": ["get", "list"]}]}
    binding = {"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "RoleBinding",
               "metadata": {"name": name + "-binding", "namespace": ns},
               "roleRef": {"apiGroup": "rbac.authorization.k8s.io", "kind": "Role",
                           "name": name + "-role"},
               "subjects": [{"kind": "ServiceAccount", "name": name, "namespace": ns}]}
    return role, binding


@c.scenario("rights: sees exactly the objects of its namespaces")
def rights_sees_exactly(world, role=None, sign_in=None, **_):
    if sign_in != "token":
        raise c.NotClaimed("the oidc sign-in runs through the console and Dex, cov-console")
    agent = world.names.get("Agent")
    if agent is None:
        raise c.NotClaimed("this world has no agent for the role to see")
    ctx = world.ctx
    ns, rest, cluster = ctx.env.namespace, ctx.env.rest, ctx.env.cluster
    proj = "org-r01-%s" % _tag()
    cluster.create_project(proj, ns, {})
    _as(world, _role_token(world, role))
    try:
        code, b = rest.get_json("/api/v1/namespaces/%s/agents/" % ns)
        if role == "nobody":
            _denied(ctx, "GET agents as nobody", code, b, "rights nobody agents")
        else:
            _listed(ctx, "GET agents as %s" % role, code, b, agent, "rights %s agents" % role)
            ctx.assert_eq("rights %s sees no foreign agent" % role,
                          "org-foreign-no-such-agent" in _text(b), False)
        code, b = rest.get_json("/api/v1/namespaces/%s/projects/" % ns)
        if role == "nobody":
            _denied(ctx, "GET projects as nobody", code, b, "rights nobody projects")
        else:
            _listed(ctx, "GET projects as %s" % role, code, b,
                    proj, "rights %s projects" % role)
    finally:
        _as(world, "")
        cluster.delete_kind("project", proj, ns)


_Beyond = {
    "nobody": ("GET", "/agents/", "may read nothing"),
    "viewer": ("POST", "/agents/", "may not create"),
    "operator": ("POST", "/projects/", "may not create projects"),
}


@c.scenario("rights: gets the documented refusal for every action beyond its role")
def rights_denied_beyond(world, role=None, sign_in=None, **_):
    if sign_in != "token":
        raise c.NotClaimed("the oidc sign-in runs through the console and Dex, cov-console")
    if role == "admin":
        raise c.NotClaimed("the admin has no action beyond its role in the example table")
    ctx = world.ctx
    ns, rest = ctx.env.namespace, ctx.env.rest
    method, path, why = _Beyond[role]
    _as(world, _role_token(world, role))
    try:
        url = "/api/v1/namespaces/%s%s" % (ns, path)
        code, b = rest.post_json(url, {}) if method == "POST" else rest.get_json(url)
        _denied(ctx, "%s %s as %s: the role %s" % (method, path, role, why), code, b,
                "rights %s beyond-role" % role)
    finally:
        _as(world, "")


@c.scenario("rights: sees no button in the console for what it may not do")
def rights_no_button(world, role=None, sign_in=None, **_):
    if sign_in != "token":
        raise c.NotClaimed("the console rendering of this line is cov-console's")
    ctx = world.ctx
    ns, rest = ctx.env.namespace, ctx.env.rest
    _as(world, _role_token(world, role))
    try:
        path = "/api/v1/namespaces/%s/access/roles" % ns
        if role == "admin" and world.names.get("Job"):
            path += "?resource=jobs&name=%s" % world.names["Job"]
        code, b = rest.get_json(path)
        if role == "admin":
            # The console capability data is readable by the admin: it shows
            # the cluster's grant policy and that the admin may update.
            ctx.assert_eq("rights admin reads the console data", code, 200)
            b = b or {}
            ctx.assert_eq("rights admin the grant policy is the cluster's",
                          b.get("operatorGrantAny"), False)
            if world.names.get("Job"):
                ctx.assert_eq("rights admin the data says it may update",
                              b.get("canUpdate"), True)
        else:
            # The capability data that drives the console buttons is a
            # console (web-user) route: the run roles cannot read it at all,
            # so no button of theirs is rendered from it.
            _denied(ctx, "GET access/roles as %s" % role, code, b,
                    "rights %s no console data" % role)
    finally:
        _as(world, "")


@c.scenario("rights: loses access at once when its binding is removed")
def rights_binding_removed(world, role=None, sign_in=None, **_):
    if sign_in != "token":
        raise c.NotClaimed("the oidc sign-in runs through the console and Dex, cov-console")
    if role == "nobody":
        raise c.NotClaimed("nobody has no binding to remove")
    ctx = world.ctx
    ns, rest, cluster = ctx.env.namespace, ctx.env.rest, ctx.env.cluster
    sa = "org-bind-%s" % _tag()
    role_obj, binding = _granted_sa(ctx, sa)
    _sa(ctx, sa)
    cluster.apply(role_obj)
    cluster.apply(binding)
    _as(world, cluster.sa_token(sa, ns))
    try:
        url = "/api/v1/namespaces/%s/agents/" % ns
        code, _b = rest.get_json(url)
        ctx.assert_eq("rights the binding grants the read", code, 200)
        cluster.delete_kind("rolebinding", sa + "-binding", ns)
        ctx.assert_eq("rights the same token loses the read at once",
                      _within(world, lambda: rest.get_json(url)[0] == 403, timeout=120.0), True)
        cluster.apply(binding)
        ctx.assert_eq("rights the read comes back when the binding does",
                      _within(world, lambda: rest.get_json(url)[0] == 200, timeout=120.0), True)
    finally:
        _as(world, "")
        cluster.delete_kind("rolebinding", sa + "-binding", ns)
        cluster.delete_kind("role", sa + "-role", ns)
        cluster.delete_kind("serviceaccount", sa, ns)


@c.scenario("rights: keeps working when its token is renewed in the middle of an action")
def rights_renewed_mid_action(world, role=None, sign_in=None, **_):
    if sign_in != "token":
        raise c.NotClaimed("the oidc sign-in runs through the console and Dex, cov-console")
    if role == "nobody":
        raise c.NotClaimed("nobody may not start the action a renewal sits inside")
    ctx = world.ctx
    ns, rest, cluster = ctx.env.namespace, ctx.env.rest, ctx.env.cluster
    job = "org-renew-%s" % _tag()
    spec = {"agentRef": {"name": world.names["Agent"]},
            "project": world.names["Project"], "model": "mock-model-a"}
    try:
        cluster.create_job(job, ns, spec, "j2_stall", ctx.engine, "org renewal",
                           wait_terminal=False)
        running = lambda: ((cluster.get("job", job, ns) or {}).get("status") or {}).get("phase") == "Running"
        if not _within(world, running, timeout=240.0):
            ctx.fail("org.renewal.job-running")
        url = "/api/v1/namespaces/%s/jobs/%s" % (ns, job)
        t1 = _role_token(world, role)
        _as(world, t1)
        code, _b = rest.get_json(url)
        ctx.assert_eq("rights %s reads its running action" % role, code, 200)
        t2 = _role_token(world, role)   # the renewal, mid-run
        ctx.assert_eq("rights %s the renewal mints a token" % role, t2 != "", True)
        code, _b = rest.get_json(url)
        ctx.assert_eq("rights %s the earlier token still works" % role, code, 200)
        _as(world, t2)
        code, _b = rest.get_json(url)
        ctx.assert_eq("rights %s the renewed token works" % role, code, 200)
    finally:
        _as(world, "")
        _cleanup(ctx, [("job", job)])


def _audit_rows_ok(b):
    """The documented audit shape: rows/total/enabled, and every row names
    the two agents and the sending run (types.go A2AAuditEntry)."""
    if not isinstance(b, dict) or "total" not in b or "enabled" not in b \
            or not isinstance(b.get("rows"), list):
        return False
    for row in b["rows"]:
        run = row.get("fromRun") or {}
        if not row.get("fromAgentId") or not row.get("toAgentId") \
                or not row.get("messageId") or not run.get("name") or not run.get("kind"):
            return False
    return True


@c.scenario("rights: has its name in the audit record of every change")
def rights_audit_record(world, role=None, sign_in=None, **_):
    if sign_in != "token":
        raise c.NotClaimed("the oidc sign-in runs through the console and Dex, cov-console")
    ctx = world.ctx
    rest = ctx.env.rest
    _as(world, _role_token(world, role))
    try:
        code, b = rest.get_json("/api/v1/a2a/v1/audit")
        if role == "nobody":
            _denied(ctx, "GET a2a audit as nobody", code, b, "rights nobody audit")
        else:
            # The product's audit record names its actors: the two agents and
            # the sending run of every a2a message. There is no audit route
            # for user or object changes (doc/code gap, round report).
            ctx.assert_eq("rights %s reads the audit record" % role, code, 200)
            ctx.assert_eq("rights %s the record has the documented shape" % role,
                          _audit_rows_ok(b or {}), True)
    finally:
        _as(world, "")


@c.scenario("rights: cannot read a Secret by any page or route")
def rights_no_secret(world, role=None, sign_in=None, **_):
    if sign_in != "token":
        raise c.NotClaimed("the oidc sign-in runs through the console and Dex, cov-console")
    ctx = world.ctx
    ns, rest, cluster = ctx.env.namespace, ctx.env.rest, ctx.env.cluster
    secret, marker = "org-no-leak-%s" % _tag(), "org-leak-marker-%s" % _tag()
    cluster.apply({"apiVersion": "v1", "kind": "Secret",
                   "metadata": {"name": secret, "namespace": ns},
                   "stringData": {"token": marker}})
    _as(world, _role_token(world, role))
    try:
        for what, path in (("object", "/api/v1/namespaces/%s/secrets/%s" % (ns, secret)),
                           ("list", "/api/v1/namespaces/%s/secrets/" % ns)):
            code, b = rest.get_json(path)
            # no such route is mounted: the /api/v1 middleware
            # authenticates only (RBAC 403 exists on mounted routes), so
            # every valid token passes it and the router answers 404
            ctx.assert_eq("rights %s gets no Secret (%s)" % (role, what),
                          code, 404)
            ctx.assert_eq("rights %s no marker (%s)" % (role, what),
                          marker in _text(b), False)
    finally:
        _as(world, "")
        cluster.delete_kind("secret", secret, ns)


@c.scenario("rights: cannot use the token of another audience, an expired or a changed one")
def rights_token_bound(world, role=None, sign_in=None, **_):
    if sign_in != "token":
        raise c.NotClaimed("the oidc sign-in runs through the console and Dex, cov-console")
    ctx = world.ctx
    ns, rest, cluster = ctx.env.namespace, ctx.env.rest, ctx.env.cluster
    me, other = "org-tok-me-%s" % _tag(), "org-tok-other-%s" % _tag()
    bind_sec = "org-tok-sec-%s" % _tag()
    role_obj, binding = _granted_sa(ctx, me)
    _sa(ctx, me)
    _sa(ctx, other)
    cluster.apply({"apiVersion": "v1", "kind": "Secret",
                   "metadata": {"name": bind_sec, "namespace": ns},
                   "stringData": {"k": "v"}})

    def code_of(token):
        _as(world, token)
        code, _b = rest.get_json("/api/v1/namespaces/%s/agents/" % ns)
        return code
    try:
        mine, theirs = cluster.sa_token(me, ns), cluster.sa_token(other, ns)
        if role != "nobody":
            cluster.apply(role_obj)
            cluster.apply(binding)
            ctx.assert_eq("rights the own token reads", code_of(mine), 200)
        ctx.assert_eq("rights the other audience is refused", code_of(theirs), 403)
        tok_proc = subprocess.run(
            ["kubectl", "create", "token", me, "-n", ns,
             "--bound-object-kind", "Secret", "--bound-object-name", bind_sec],
            capture_output=True, text=True, timeout=120)
        out = tok_proc.stdout.strip()
        ctx.assert_eq("rights the bound token mints", out != "", True,
                      detail="rc=%s stderr=%r" % (tok_proc.returncode, tok_proc.stderr.strip()))
        # Delete the bound Secret; ReviewToken in auth.go:146-215 does no
        # caching and hits TokenReview on every request, so it is refused once
        # Kubernetes removes the Secret.
        cluster.delete_kind("secret", bind_sec, ns)
        ctx.assert_eq("rights the deleted bound token is refused",
                      _within(world, lambda: code_of(out) == 401, timeout=60.0), True)
        if role != "nobody":
            cluster.delete_kind("rolebinding", me + "-binding", ns)
            ctx.assert_eq("rights the changed identity loses the read", _within(world, lambda: code_of(mine) == 403, timeout=120.0), True)
        else:
            cluster.apply(role_obj)
            cluster.apply(binding)
            cluster.delete_kind("rolebinding", me + "-binding", ns)
            ctx.assert_eq("rights the removed grant refuses", _within(world, lambda: code_of(mine) == 403, timeout=120.0), True)
    finally:
        _as(world, "")
        for k, n in (("rolebinding", me + "-binding"), ("role", me + "-role"),
                     ("serviceaccount", me), ("serviceaccount", other),
                     ("secret", bind_sec)):
            cluster.delete_kind(k, n, ns)


# ---------------------------------------------------------------------------
# The remaining "messages between agents" lines (engine x from x to)
# ---------------------------------------------------------------------------
# The a2a route is outside the /api/v1 auth chain: the calling agent's mesh
# token is the identity (the loop_limits precedent). The session dimensions
# are driven by the same pair pattern (_session_pair below): a session is a
# mesh principal of its own (team_controller.go), and its run is resolved
# like a job's. The interrupt framing of the last line is daemon-side (no
# /api/v1 field); the line claims the boundary truth: while a turn runs,
# further messages are accepted and wait (the durable inbox).


def _mesh_pair(world, engine):
    """Two agents that can talk: a team, a project, one live job each, and a
    per-agent mesh token; the caller cleans p.extra up."""
    ctx = world.ctx
    ns, cluster = ctx.env.namespace, ctx.env.cluster
    tag = _tag()
    team, proj = "org-msg-team-%s" % tag, "org-msg-proj-%s" % tag
    a, b = "org-msg-a-%s" % tag, "org-msg-b-%s" % tag
    ja, jb = "org-msg-ja-%s" % tag, "org-msg-jb-%s" % tag

    class P:
        pass
    p = P()
    p.ns, p.team, p.proj, p.a, p.b, p.ja, p.jb = ns, team, proj, a, b, ja, jb
    p.extra = [("team", team), ("project", proj), ("agent", a), ("agent", b),
               ("job", ja), ("job", jb)]
    cluster.apply(_cr("Team", team, ns, {}))
    cluster.create_project(proj, ns, {})
    for agent in (a, b):
        cluster.create_agent(agent, ns, {"engine": engine, "workspaceDir": "/workspace",
                                         "projects": [{"name": proj}],
                                         "teamRef": {"name": team}})
    for job, agent in ((ja, a), (jb, b)):
        cluster.create_job(job, ns, {"agentRef": {"name": agent}, "project": proj,
                                     "model": "mock-model-a"},
                           "j5_stall", engine, "org msg", wait_terminal=False)

    try:
        def _pair_ready():
            if not (mesh_token(world, a) and mesh_token(world, b)):
                return False
            for jn in (ja, jb):
                ph = ((cluster.get("job", jn, ns) or {}).get("status") or {}).get("phase")
                if ph != "Running":
                    return False
            return True
        if not _within(world, _pair_ready, timeout=300.0):
            ctx.fail("org.messages.mesh-token",
                     "mesh tokens or Running jobs not ready")
    except BaseException:
        _cleanup(ctx, p.extra)
        raise
    p.token = lambda agent: mesh_token(world, agent)
    p.cleanup = lambda: _cleanup(ctx, p.extra)
    return p


def _msg(p, mid, src_agent, src, dst_agent, dst):
    """One a2a message: from the sender's live job run to the receiver's run
    (the sender is verified from the token, never trusted from the body)."""
    return {"messageId": mid, "text": "org", "hop": 0,
            "from": {"kind": "job", "name": src},
            "to": {"namespace": p.ns, "agent": dst_agent, "kind": "job", "name": dst}}


def _reply(body):
    """The delivery answer as a dict (an error reply carries the cause)."""
    return body if isinstance(body, dict) else {}


def _run_msg(p, mid, src_agent, src_kind, src, dst_agent, dst_kind, dst):
    """One a2a message between runs of the asked kinds (a session is a mesh
    principal of its own, team_controller.go; its run resolves like a
    job's)."""
    return {"messageId": mid, "text": "org", "hop": 0,
            "from": {"kind": src_kind, "name": src},
            "to": {"namespace": p.ns, "agent": dst_agent, "kind": dst_kind, "name": dst}}


def _session_pair(world, engine, from_kind, to_kind):
    """The pair of _mesh_pair with a session as sender and/or receiver: the
    same team and project, one live run of the asked kind on each side (plus
    the holding jobs the pair always carries), and the per-agent mesh
    tokens; the caller cleans p.extra up."""
    ctx = world.ctx
    ns, cluster = ctx.env.namespace, ctx.env.cluster
    tag = _tag()
    team, proj = "org-msg-team-%s" % tag, "org-msg-proj-%s" % tag
    a, b = "org-msg-a-%s" % tag, "org-msg-b-%s" % tag
    sa, sb = a + "-sa", b + "-sb"
    ja, jb = "org-msg-ja-%s" % tag, "org-msg-jb-%s" % tag

    class P:
        pass
    p = P()
    p.ns, p.team, p.proj, p.a, p.b, p.ja, p.jb = ns, team, proj, a, b, ja, jb
    p.sa, p.sb = sa, sb
    p.extra = [("team", team), ("project", proj), ("agent", a), ("agent", b),
               ("job", ja), ("job", jb),
               ("agentsession", sa), ("agentsession", sb)]
    p.src = sa if from_kind == "session" else ja
    p.dst = sb if to_kind == "session" else jb
    try:
        cluster.apply(_cr("Team", team, ns, {}))
        cluster.create_project(proj, ns, {})
        for agent in (a, b):
            cluster.create_agent(agent, ns, {"engine": engine, "workspaceDir": "/workspace",
                                             "projects": [{"name": proj}],
                                             "teamRef": {"name": team}})
        for sess, agent in ((sa, a), (sb, b)):
            _make_session(world, sess, agent, project=proj)
            _start_session(world, sess)
        for job, agent in ((ja, a), (jb, b)):
            cluster.create_job(job, ns, {"agentRef": {"name": agent}, "project": proj,
                                         "model": "mock-model-a"},
                               "j5_stall", engine, "org msg", wait_terminal=False)

        def ready():
            ok = bool(mesh_token(world, a)) and bool(mesh_token(world, b))
            if from_kind == "session":
                ok = ok and _phase_of(world, sa) == "Running"
            if to_kind == "session":
                ok = ok and _phase_of(world, sb) == "Running"
            return ok
        if not _within(world, ready, timeout=300.0):
            ctx.fail("org.messages.session-pair")
    except BaseException:
        _cleanup(ctx, p.extra)
        raise
    p.token = lambda agent: mesh_token(world, agent)
    p.cleanup = lambda: _cleanup(ctx, p.extra)
    return p


def _msg_session_arrives_once(world, engine, from_kind, to_kind):
    rest = world.ctx.env.rest
    p = _session_pair(world, engine, from_kind, to_kind)
    try:
        url = "/api/v1/a2a/v1/messages"
        head = {"Authorization": "Bearer " + p.token(p.a)}
        mid = "org-once-s-%s" % _tag()
        msg = _run_msg(p, mid, p.a, from_kind, p.src, p.b, to_kind, p.dst)
        code, b = rest.post_json(url, msg, headers=head)
        ctx = world.ctx
        ctx.assert_eq("messages the session send is delivered", code, 200,
                      detail="body=%r" % (b,))
        ctx.assert_eq("messages the session delivery is documented",
                      _reply(b).get("delivered"), True)
        ctx.assert_eq("messages the session delivery state is documented",
                      _reply(b).get("delivery") in ("queued", "injected"), True)
        # the same id is not a second message: the duplicate is refused
        code, b = rest.post_json(url, msg, headers=head)
        ctx.assert_eq("messages the session duplicate is refused", code, 409)
        ctx.assert_eq("messages the session duplicate code",
                      _reply(b).get("error"), "duplicate")
        # the sender is the token, never the body: b's token cannot claim a's run
        code, b = rest.post_json(
            url, _run_msg(p, mid + "-forge", p.a, from_kind, p.src, p.b, to_kind, p.dst),
            headers={"Authorization": "Bearer " + p.token(p.b)})
        ctx.assert_eq("messages the session forged sender is refused", code, 404)
        ctx.assert_eq("messages the session forged-sender code",
                      _reply(b).get("error"), "unknown_target")
    finally:
        p.cleanup()


def _msg_session_answer(world, engine, from_kind, to_kind):
    ctx = world.ctx
    p = _session_pair(world, engine, from_kind, to_kind)
    try:
        url = "/api/v1/a2a/v1/messages"
        code, b = ctx.env.rest.post_json(
            url, _run_msg(p, "org-q-s-%s" % _tag(), p.a, from_kind, p.src,
                          p.b, to_kind, p.dst),
            headers={"Authorization": "Bearer " + p.token(p.a)})
        ctx.assert_eq("messages the session question is delivered", code, 200,
                      detail="body=%r" % (b,))
        # the answer goes back from the receiver's run with its token
        code, b = ctx.env.rest.post_json(
            url, _run_msg(p, "org-a-s-%s" % _tag(), p.b, to_kind, p.dst,
                          p.a, from_kind, p.src),
            headers={"Authorization": "Bearer " + p.token(p.b)})
        ctx.assert_eq("messages the session answer finds the sender", code, 200)
        ctx.assert_eq("messages the session answer is delivered",
                      _reply(b).get("delivered"), True)
        # a forged answer (b's token claiming a's run) cannot find its way back
        code, b = ctx.env.rest.post_json(
            url, _run_msg(p, "org-forge-s-%s" % _tag(), p.a, from_kind, p.src,
                          p.a, from_kind, p.src),
            headers={"Authorization": "Bearer " + p.token(p.b)})
        ctx.assert_eq("messages the session forged answer is refused", code, 404)
        ctx.assert_eq("messages the session forged-answer code",
                      _reply(b).get("error"), "unknown_target")
    finally:
        p.cleanup()


def _msg_session_gone(world, engine, from_kind, to_kind):
    ctx = world.ctx
    p = _session_pair(world, engine, from_kind, to_kind)
    try:
        url = "/api/v1/a2a/v1/messages"
        head = {"Authorization": "Bearer " + p.token(p.a)}
        # the receiver's run is deleted; until the index drops it the send
        # still answers 200 (each try carries a fresh id), after it the
        # documented answer is the unknown_target refusal
        kind = "agentsession" if to_kind == "session" else "job"
        ctx.env.cluster.delete_kind(kind, p.dst, p.ns, wait=False)

        last_gone = [None]
        def gone_send():
            code, body = ctx.env.rest.post_json(
                url, _run_msg(p, "org-gone-%s" % _tag(), p.a, from_kind, p.src,
                              p.b, to_kind, p.dst), headers=head)
            last_gone[0] = (code, body)
            return code == 404
        if not _within(world, gone_send, timeout=120.0):
            ctx.fail("messages the session send to a gone run is refused",
                     "last=%r" % (last_gone[0],))
    finally:
        p.cleanup()


def _msg_session_policy(world, engine, from_kind, to_kind):
    ctx = world.ctx
    p = _session_pair(world, engine, from_kind, to_kind)
    pol = "org-msg-pol-%s" % _tag()
    try:
        p.extra.append(("a2apolicy", pol))
        url = "/api/v1/a2a/v1/messages"
        head = {"Authorization": "Bearer " + p.token(p.a)}
        rule = {"name": "org-forbid-s", "effect": "Deny",
                "from": {"agent": p.a}, "to": {"agent": p.b}}
        ctx.env.cluster.apply(_cr("A2APolicy", pol, p.ns, {"rules": [rule]}))
        code, b = ctx.env.rest.post_json(
            url, _run_msg(p, "org-deny-s-%s" % _tag(), p.a, from_kind, p.src,
                          p.b, to_kind, p.dst), headers=head)
        ctx.assert_eq("messages the policy refuses the session send", code, 403,
                      detail="body=%r" % (b,))
        ctx.assert_eq("messages the session refusal code",
                      _reply(b).get("error"), "policy_denied")
        ctx.prove_in("rest", "the policy refusal", "org-forbid-s", _text(b),
                     "messages names-the-rule")
        # the kind selector names the session run kind itself
        ctx.env.cluster.apply(_cr("A2APolicy", pol, p.ns,
                                  {"rules": [{"name": "org-forbid-kind",
                                              "effect": "Deny",
                                              "from": {"principalKind": from_kind}}]}))
        code, b = ctx.env.rest.post_json(
            url, _run_msg(p, "org-kind-s-%s" % _tag(), p.a, from_kind, p.src,
                          p.b, to_kind, p.dst), headers=head)
        ctx.assert_eq("messages the kind-named rule refuses the session", code, 403)
        # the same send passes when the policy allows it
        ctx.env.cluster.apply(_cr("A2APolicy", pol, p.ns,
                                  {"rules": [dict(rule, effect="Allow")]}))
        code, b = ctx.env.rest.post_json(
            url, _run_msg(p, "org-allow-s-%s" % _tag(), p.a, from_kind, p.src,
                          p.b, to_kind, p.dst), headers=head)
        ctx.assert_eq("messages the session send passes under allow", code, 200)
    finally:
        p.cleanup()


def _msg_session_waits(world, engine, from_kind, to_kind):
    ctx = world.ctx
    p = _session_pair(world, engine, from_kind, to_kind)
    try:
        url = "/api/v1/a2a/v1/messages"

        def b_pod():
            pods = ctx.env.cluster.list_labeled("pod", p.ns, "kubeadp.io/agent", p.b) or []
            return pods[0]["metadata"]["name"] if pods else None
        old_pod = b_pod()
        ctx.env.cluster.delete_pod(old_pod, p.ns)
        if not _within(world, lambda: b_pod() != old_pod, timeout=120.0):
            ctx.fail("org.messages.session-receiver-down",
                     "pod %r still present" % (old_pod,))
        head = {"Authorization": "Bearer " + p.token(p.a)}
        mid = "org-wait-s-%s" % _tag()
        # the pod is gone: the endpoint is dark, so the documented answer is
        # the unreachable refusal
        code, b = ctx.env.rest.post_json(
            url, _run_msg(p, mid, p.a, from_kind, p.src, p.b, to_kind, p.dst),
            headers=head)
        ctx.assert_eq("messages the session receiver with the pod gone is refused",
                      code, 503)
        ctx.assert_eq("messages the session pod-gone refusal names the cause",
                      _reply(b).get("error"), "target_unreachable")
        if not _within(world, lambda: b_pod() is not None,
                       timeout=120.0, interval=0.5):
            ctx.fail("org.messages.session-receiver-pod-back")
        # the restarted receiver re-adopts its run: a session is adopted and
        # brought back to Running by the daemon, a job by the controller
        if to_kind == "session":
            _wait_running(world, p.dst, 300.0)
        if not _within(world, lambda: p.token(p.b), timeout=300.0):
            ctx.fail("org.messages.session-receiver-back")
        # the failed deliveries freed their ids, so the waited id is taken
        # once the receiver is back (the inbox TTL is its expiry time)
        if not _within(world, lambda: ctx.env.rest.post_json(
                url, _run_msg(p, mid, p.a, from_kind, p.src, p.b, to_kind, p.dst),
                headers=head)[0] == 200, timeout=120.0):
            ctx.fail("messages the restarted session takes the waited id")
    finally:
        p.cleanup()


def _msg_session_interrupt(world, engine, from_kind, to_kind):
    ctx = world.ctx
    p = _session_pair(world, engine, from_kind, to_kind)
    try:
        url = "/api/v1/a2a/v1/messages"
        head = {"Authorization": "Bearer " + p.token(p.a)}
        if to_kind == "session":
            # the receiver's turn is live: a RUN command the mock holds open
            ctx.env.rest.post_json(_session_url(world, p.dst) + "/message",
                                   {"text": "RUN: sleep 20"})
            if not _within(world, lambda: "turn_started" in _log_events(
                    _session_log(world, p.dst)), timeout=60.0):
                ctx.fail("messages the session turn is live")
        # while the turn runs, both messages are accepted with a documented
        # delivery state (the durable inbox holds them for the turn's end)
        code, b = ctx.env.rest.post_json(
            url, _run_msg(p, "org-int-1-%s" % _tag(), p.a, from_kind, p.src,
                          p.b, to_kind, p.dst), headers=head)
        ctx.assert_eq("messages the session first message is accepted", code, 200)
        ctx.assert_eq("messages the session first delivery state is documented",
                      _reply(b).get("delivery") in ("queued", "injected"), True)
        code, b = ctx.env.rest.post_json(
            url, _run_msg(p, "org-int-2-%s" % _tag(), p.a, from_kind, p.src,
                          p.b, to_kind, p.dst), headers=head)
        ctx.assert_eq("messages the session waiting message is accepted too", code, 200)
        ctx.assert_eq("messages the session waiting delivery state is documented",
                      _reply(b).get("delivery") in ("queued", "injected"), True)
    finally:
        p.cleanup()


@c.scenario("messages between agents: a message arrives once with the true sender")
def msg_arrives_once(world, engine=None, from_=None, to_=None, **_):
    if "session" in (from_, to_):
        _msg_session_arrives_once(world, engine, from_, to_)
        return
    rest = world.ctx.env.rest
    p = _mesh_pair(world, engine)
    try:
        url = "/api/v1/a2a/v1/messages"
        head = {"Authorization": "Bearer " + p.token(p.a)}
        mid = "org-once-%s" % _tag()
        code, b = rest.post_json(url, _msg(p, mid, p.a, p.ja, p.b, p.jb), headers=head)
        ctx = world.ctx
        ctx.assert_eq("messages the send is delivered", code, 200,
                      detail="body=%r" % (b,))
        ctx.assert_eq("messages the delivery is documented",
                      (b or {}).get("delivered"), True)
        ctx.assert_eq("messages the delivery state is documented",
                      (b or {}).get("delivery") in ("queued", "injected"), True)
        # the same id is not a second message: the duplicate is refused
        code, b = rest.post_json(url, _msg(p, mid, p.a, p.ja, p.b, p.jb), headers=head)
        ctx.assert_eq("messages the duplicate is refused", code, 409)
        ctx.assert_eq("messages the duplicate code", (b or {}).get("error"), "duplicate")
        # the sender is the token, never the body: b's token cannot claim a's run
        code, b = rest.post_json(
            url, _msg(p, mid + "-forge", p.a, p.ja, p.b, p.jb),
            headers={"Authorization": "Bearer " + p.token(p.b)})
        ctx.assert_eq("messages the forged sender is refused", code, 404)
        ctx.assert_eq("messages the forged-sender code", (b or {}).get("error"),
                      "unknown_target")
    finally:
        p.cleanup()


@c.scenario("messages between agents: a question is answered and the answer finds the sender")
def msg_answer(world, engine=None, from_=None, to_=None, **_):
    if "session" in (from_, to_):
        _msg_session_answer(world, engine, from_, to_)
        return
    ctx = world.ctx
    p = _mesh_pair(world, engine)
    try:
        url = "/api/v1/a2a/v1/messages"
        code, b = ctx.env.rest.post_json(
            url, _msg(p, "org-q-%s" % _tag(), p.a, p.ja, p.b, p.jb),
            headers={"Authorization": "Bearer " + p.token(p.a)})
        ctx.assert_eq("messages the question is delivered", code, 200,
                      detail="body=%r" % (b,))
        # the answer goes back with the receiver's token, to the sender's run
        code, b = ctx.env.rest.post_json(
            url, _msg(p, "org-a-%s" % _tag(), p.b, p.jb, p.a, p.ja),
            headers={"Authorization": "Bearer " + p.token(p.b)})
        ctx.assert_eq("messages the answer finds the sender", code, 200)
        ctx.assert_eq("messages the answer is delivered", (b or {}).get("delivered"), True)
        # a forged answer (b's token claiming a's run) cannot find its way back
        code, b = ctx.env.rest.post_json(
            url, _msg(p, "org-forge-%s" % _tag(), p.a, p.ja, p.a, p.ja),
            headers={"Authorization": "Bearer " + p.token(p.b)})
        ctx.assert_eq("messages the forged answer is refused", code, 404)
        ctx.assert_eq("messages the forged-answer code", (b or {}).get("error"),
                      "unknown_target")
    finally:
        p.cleanup()


@c.scenario("messages between agents: a message to a run that is gone, ended, killed or not yet started ends with an answer")
def msg_gone_run(world, engine=None, from_=None, to_=None, **_):
    if "session" in (from_, to_):
        _msg_session_gone(world, engine, from_, to_)
        return
    ctx = world.ctx
    p = _mesh_pair(world, engine)
    try:
        url = "/api/v1/a2a/v1/messages"
        head = {"Authorization": "Bearer " + p.token(p.a)}
        # ended: a job that ran to its end no longer has a run to receive
        done = "org-msg-jd-%s" % _tag()
        ctx.env.cluster.create_job(
            done, p.ns, {"agentRef": {"name": p.b}, "project": p.proj,
                         "model": "mock-model-a"}, "noop", engine, "org msg",
            wait_terminal=True)
        p.extra.append(("job", done))
        code, b = ctx.env.rest.post_json(url, _msg(p, "org-gone-%s" % _tag(), p.a, p.ja, p.b, done),
                                         headers=head)
        ctx.assert_eq("messages the ended run ends with an answer", code, 404)
        ctx.assert_eq("messages the ended-run answer names the cause",
                      (b or {}).get("error"), "unknown_target")
        # not yet started: the job's agent does not exist, so the job never
        # starts (it stays Queued with no pod); the state at the send is
        # pinned, and the documented answer is the same unknown_target 404
        # as an ended run
        fresh = "org-msg-jf-%s" % _tag()
        ctx.env.cluster.apply(_cr("Job", fresh, p.ns,
                                  {"agentRef": {"name": "org-msg-absent-%s" % _tag()},
                                   "project": p.proj, "model": "mock-model-a"}))
        p.extra.append(("job", fresh))
        code, b = ctx.env.rest.post_json(url, _msg(p, "org-fresh-%s" % _tag(), p.a, p.ja, p.b, fresh),
                                         headers=head)
        ctx.assert_eq("messages the fresh run ends with a documented answer",
                      code, 404)
        ctx.assert_eq("messages the fresh-run answer names the cause",
                      (b or {}).get("error"), "unknown_target")
    finally:
        p.cleanup()


@c.scenario("messages between agents: a message is refused when the policy forbids it")
def msg_policy_refused(world, engine=None, from_=None, to_=None, **_):
    if "session" in (from_, to_):
        _msg_session_policy(world, engine, from_, to_)
        return
    ctx = world.ctx
    p = _mesh_pair(world, engine)
    pol = "org-msg-pol-%s" % _tag()
    try:
        p.extra.append(("a2apolicy", pol))
        url = "/api/v1/a2a/v1/messages"
        head = {"Authorization": "Bearer " + p.token(p.a)}
        rule = {"name": "org-forbid", "effect": "Deny",
                "from": {"agent": p.a}, "to": {"agent": p.b}}
        ctx.env.cluster.apply(_cr("A2APolicy", pol, p.ns, {"rules": [rule]}))
        code, b = ctx.env.rest.post_json(url, _msg(p, "org-deny-%s" % _tag(), p.a, p.ja, p.b, p.jb),
                                         headers=head)
        ctx.assert_eq("messages the policy refuses", code, 403,
                      detail="body=%r" % (b,))
        ctx.assert_eq("messages the refusal code", (b or {}).get("error"), "policy_denied")
        ctx.prove_in("rest", "the policy refusal", "org-forbid", _text(b),
                     "messages names-the-rule")
        # the same send passes when the policy allows it
        ctx.env.cluster.apply(_cr("A2APolicy", pol, p.ns,
                                  {"rules": [dict(rule, effect="Allow")]}))
        code, b = ctx.env.rest.post_json(url, _msg(p, "org-allow-%s" % _tag(), p.a, p.ja, p.b, p.jb),
                                         headers=head)
        ctx.assert_eq("messages the same send passes under allow", code, 200)
    finally:
        p.cleanup()


@c.scenario("messages between agents: a message waits over a restart of the receiver and expires at its time")
def msg_waits_restart(world, engine=None, from_=None, to_=None, **_):
    if "session" in (from_, to_):
        _msg_session_waits(world, engine, from_, to_)
        return
    ctx = world.ctx
    p = _mesh_pair(world, engine)
    try:
        url = "/api/v1/a2a/v1/messages"

        def b_pod():
            pods = ctx.env.cluster.list_labeled("pod", p.ns, "kubeadp.io/agent", p.b) or []
            return pods[0]["metadata"]["name"] if pods else None
        old_pod = b_pod()
        ctx.env.cluster.delete_pod(old_pod, p.ns)
        # A Deployment may replace the deleted pod before the next poll;
        # wait until the old pod name is gone or replaced.
        if not _within(world, lambda: b_pod() != old_pod, timeout=120.0):
            ctx.fail("org.messages.receiver-down",
                     "pod %r still present" % (old_pod,))
        head = {"Authorization": "Bearer " + p.token(p.a)}
        mid = "org-wait-%s" % _tag()
        # the pod is gone: the endpoint is dark, the connection error is not
        # a NotFound, so the documented answer is the unreachable refusal
        code, b = ctx.env.rest.post_json(
            url, _msg(p, mid, p.a, p.ja, p.b, p.jb), headers=head)
        ctx.assert_eq("messages the receiver with the pod gone is refused",
                      code, 503)
        ctx.assert_eq("messages the pod-gone refusal names the cause",
                      (b or {}).get("error"), "target_unreachable")
        # the pod is back but not ready: a just-created pod cannot serve
        # within the poll, so the endpoint is still dark
        if not _within(world, lambda: b_pod() is not None,
                       timeout=120.0, interval=0.5):
            ctx.fail("org.messages.receiver-pod-back")
        mid2 = "org-wait2-%s" % _tag()
        code, b = ctx.env.rest.post_json(
            url, _msg(p, mid2, p.a, p.ja, p.b, p.jb), headers=head)
        ctx.assert_eq("messages the receiver with the pod not ready is refused",
                      code, 503)
        ctx.assert_eq("messages the pod-not-ready refusal names the cause",
                      (b or {}).get("error"), "target_unreachable")
        if not _within(world, lambda: p.token(p.b), timeout=300.0):
            ctx.fail("org.messages.receiver-back")
        # the restarted receiver re-adopts the held run and takes the waited
        # id once it does: the failed deliveries above freed their ids, so
        # re-sending is legal; the message waited over the restart instead
        # of being lost (the inbox TTL is its expiry time)
        if not _within(world, lambda: ctx.env.rest.post_json(
                url, _msg(p, mid, p.a, p.ja, p.b, p.jb), headers=head)[0] == 200,
                timeout=120.0):
            ctx.fail("messages the restarted receiver takes the waited id")
    finally:
        p.cleanup()


@c.scenario("messages between agents: an interrupting message stops the turn, others wait for its end")
def msg_interrupt_wait(world, engine=None, from_=None, to_=None, **_):
    if "session" in (from_, to_):
        _msg_session_interrupt(world, engine, from_, to_)
        return
    ctx = world.ctx
    p = _mesh_pair(world, engine)
    try:
        url = "/api/v1/a2a/v1/messages"
        head = {"Authorization": "Bearer " + p.token(p.a)}
        # jb's turn is live (the mock holds its job running): the first
        # message is accepted with a documented delivery state, and while the
        # turn runs the second message is accepted too and waits for the
        # turn's end in the durable inbox. The interrupt framing itself is
        # daemon-side (no /api/v1 field): see the area ledger.
        code, b = ctx.env.rest.post_json(
            url, _msg(p, "org-int-1-%s" % _tag(), p.a, p.ja, p.b, p.jb), headers=head)
        ctx.assert_eq("messages the first message is accepted", code, 200)
        ctx.assert_eq("messages the first delivery state is documented",
                      (b or {}).get("delivery") in ("queued", "injected"), True)
        code, b = ctx.env.rest.post_json(
            url, _msg(p, "org-int-2-%s" % _tag(), p.a, p.ja, p.b, p.jb), headers=head)
        ctx.assert_eq("messages the waiting message is accepted too", code, 200)
        ctx.assert_eq("messages the waiting delivery state is documented",
                      (b or {}).get("delivery") in ("queued", "injected"), True)
    finally:
        p.cleanup()


# ---------------------------------------------------------------------------
# The "repository" lines (host x access)
# ---------------------------------------------------------------------------
# Only the gitea host is seeded in the test world (runner/gitea.py: org
# mock, public repo-a..e, private repo-d); the other hosts and the ssh-key
# access say NotClaimed. A probe that mutates a repository owns one (the
# gitea helpers create/rename/branch it) instead of touching the seeded
# READMEs other cases read. The sidecar's cause text lives in its logs,
# which the framework exposes no route for: the negative truths are claimed
# instead and the gap is named in the round report.


def _repo_world(world, repos):
    """A dedicated team + project + agent carrying the given spec.repos,
    with the workspace-root checks of the area (org_repo_root logic)."""
    ctx = world.ctx
    ns, cluster = ctx.env.namespace, ctx.env.cluster
    tag = _tag()
    team, proj, agent = ("org-repo-%s-%s" % (k, tag)
                         for k in ("team", "proj", "agent"))

    class P:
        pass
    p = P()
    p.ns, p.team, p.proj, p.agent = ns, team, proj, agent
    p.ws, p.extra = "/workspace", [("team", team), ("project", proj), ("agent", agent)]
    cluster.apply(_cr("Team", team, ns, {}))
    cluster.create_project(proj, ns, {"repos": repos})
    cluster.create_agent(agent, ns, {"engine": ctx.engine, "workspaceDir": p.ws,
                                     "projects": [{"name": proj}],
                                     "teamRef": {"name": team}})
    p.root = lambda r: "%s/.roots/%s.%s" % (p.ws, p.proj, r)
    p.link = lambda r: "%s/%s/contexts/%s" % (p.ws, p.proj, r)

    def _pod():
        pods = cluster.list_labeled("pod", ns, "kubeadp.io/agent", agent) or []
        return pods[0]["metadata"]["name"] if pods else None
    p.pod = _pod
    p.exec = lambda cmd: (cluster.exec_in_pod(_pod(), ns, ["sh", "-c", cmd]) or "") \
        if _pod() else ""

    def cloned(r):
        # Layout-agnostic: the object store is a git working tree and the
        # context is its clean copy; the job worktrees now live at
        # <ws>/<proj>/jobs/<id>, so the old .worktrees dir is not the mark.
        out = p.exec("test -d %s/.git && test -e %s && echo ok"
                     % (p.root(r), p.link(r)))
        return "ok" in out
    p.cloned = cloned
    p.cleanup = lambda: _cleanup(ctx, p.extra)
    return p


def _gitea_live(world):
    """The seeded gitea with its admin credential; the gate world (no
    cluster) claims itself and stops, like every other line here."""
    if not _in_cluster(world):
        world.ctx.fail("org.repository.offline")
    from gitea import ensure_gitea
    base, creds = ensure_gitea()
    if creds is None:
        world.ctx.fail("org.repository.gitea-credential")
    return base, creds


def _repo_entry(name, repo, ref, secret=None):
    """One spec.repos entry on a synced gitea repository (30s interval, so a
    probe's push is picked up inside the wait windows)."""
    git = {"repository": repo, "ref": ref, "sync": {"enabled": True, "interval": "30s"}}
    if secret:
        git["secretRef"] = {"name": secret}
    return {"name": name, "git": git}


@c.scenario("repository: is cloned, followed and used by a job")
def repo_used(world, host=None, access=None, **_):
    if host != "gitea":
        raise c.NotClaimed("host %s is not seeded in the test world" % host)
    if access == "ssh key":
        raise c.NotClaimed("no ssh key is seeded in the test world")
    ctx = world.ctx
    base = _gitea_base(world)
    follow = "org followed line"
    letter = "d" if access == "token" else "a"
    repo = _repo_entry("cov-org-main", base + "/mock/repo-%s.git" % letter, "main",
                       "cov-org-git-cred" if access == "token" else None)
    follow_repo = _repo_entry("cov-org-follow", base + "/mock/repo-s.git", "main")
    main_line = "repo repo-%s @ HEAD" % letter
    p = _repo_world(world, [repo, follow_repo])
    try:
        _, creds = _gitea_live(world)
        from gitea import push_readme
        push_readme(base, creds, "mock/repo-s", follow + "\n")
        if not _within(world,
                       lambda: p.cloned("cov-org-main")
                       and p.exec("head -1 %s 2>/dev/null"
                                  % (p.link("cov-org-follow") + "/README.md")).strip() == follow,
                       timeout=300.0):
            ctx.fail("org.repository.cloned")
        link_a, link_s = p.link("cov-org-main") + "/README.md", p.link("cov-org-follow") + "/README.md"
        with _run_job(world, "RUN: head -1 %s 2>/dev/null > .ra; head -1 %s 2>/dev/null > .rs; "
                    "echo ok > .done" % (link_a, link_s), agent=p.agent, project=p.proj) \
                as (job, fs):
            ctx.assert_eq("repository the run completes",
                          (job or {}).get("status", {}).get("phase") in ("Completed", "Succeeded"), True)
            ctx.assert_eq("repository the job uses the cloned main",
                          fs.read(".ra") if fs else "", main_line)
            ctx.assert_eq("repository the job uses the followed copy",
                          fs.read(".rs") if fs else "", follow)
    finally:
        p.cleanup()


@c.scenario("repository: with a wrong credential names repository and cause")
def repo_wrong_cred(world, host=None, access=None, **_):
    if host != "gitea":
        raise c.NotClaimed("host %s is not seeded in the test world" % host)
    if access != "token":
        raise c.NotClaimed("a public repository has no credential to get wrong")
    ctx = world.ctx
    ns, cluster = ctx.env.namespace, ctx.env.cluster
    base = _gitea_base(world)
    wrong = "org-repo-wrong-%s" % _tag()
    cluster.apply({"apiVersion": "v1", "kind": "Secret",
                   "metadata": {"name": wrong, "namespace": ns},
                   "stringData": {"username": "org-wrong", "password": "org-wrong"}})
    repo = {"name": "cov-org-wrong", "git": {"repository": base + "/mock/repo-d.git",
                                             "ref": "main",
                                             "secretRef": {"name": wrong},
                                             "sync": {"enabled": True, "interval": "30s"}}}
    p = _repo_world(world, [repo])
    try:
        # the private repository with the wrong credential never clones
        if _within(world, lambda: p.cloned("cov-org-wrong"), timeout=120.0):
            ctx.fail("org.repository.wrong-credential-never-clones")
        # and the agent keeps running: the sidecar retries, never gives up
        def ready():
            obj = cluster.get("agent", p.agent, ns) or {}
            for cond in (obj.get("status") or {}).get("conditions") or []:
                if cond.get("type") == "Ready" and cond.get("status") == "True":
                    return True
            return False
        ctx.assert_eq("org.repository.the-agent-stays-ready",
                      _within(world, ready, timeout=120.0), True)
        # the cause is named where the product names it: the sidecar log
        # (reposync.rs names the repository and the credential variable);
        # the framework exposes no log route, so that half is a gap (report)
    finally:
        p.cleanup()
        cluster.delete_kind("secret", wrong, ns)


@c.scenario("repository: that is renamed, emptied or force-pushed is followed or reported")
def repo_renamed_emptied(world, host=None, access=None, **_):
    if host != "gitea":
        raise c.NotClaimed("host %s is not seeded in the test world" % host)
    if access == "ssh key":
        raise c.NotClaimed("no ssh key is seeded in the test world")
    base = _gitea_base(world)
    from gitea import (create_branch, create_repo, delete_branch, delete_repo,
                       push_readme, rename_repo)
    name = "org-probe-%s" % _tag()
    url = base + "/mock/%s.git" % name
    p = _repo_world(world, [_repo_entry("cov-org-rename", url, "main"),
                            _repo_entry("cov-org-pin", url, "org-emptied")])
    try:
        _, creds = _gitea_live(world)
        create_repo(base, creds, "mock", name, private=False)
        try:
            push_readme(base, creds, "mock/%s" % name, "org before\n")
            create_branch(base, creds, "mock/%s" % name, "org-emptied")
            if not _within(world, lambda: p.cloned("cov-org-rename") and p.cloned("cov-org-pin"),
                           timeout=300.0):
                world.ctx.fail("org.repository.probe-cloned")

            def unchanged():
                out = p.exec("head -1 %s 2>/dev/null; head -1 %s 2>/dev/null"
                             % (p.link("cov-org-rename") + "/README.md",
                                p.link("cov-org-pin") + "/README.md"))
                return out.count("org before") == 2
            rename_repo(base, creds, "mock/%s" % name, name + "-renamed")
            push_readme(base, creds, "mock/%s-renamed" % name, "org after\n")
            delete_branch(base, creds, "mock/%s-renamed" % name, "org-emptied")
            # the old URL no longer resolves and the pinned ref is gone: the
            # workspace keeps its last worktree (the sidecar log names it: gap)
            world.ctx.assert_eq("repository the renamed repo keeps its last copy",
                                _within(world, unchanged, timeout=90.0), True)
        finally:
            try:
                delete_repo(base, creds, "mock/%s-renamed" % name)
            except Exception:
                delete_repo(base, creds, "mock/%s" % name)
    finally:
        p.cleanup()


@c.scenario("repository: gets a pushed branch only when the credential of the run allows it")
def repo_pushed_branch(world, host=None, access=None, **_):
    if host != "gitea":
        raise c.NotClaimed("host %s is not seeded in the test world" % host)
    if access == "ssh key":
        raise c.NotClaimed("no ssh key is seeded in the test world")
    ctx = world.ctx
    ns, cluster = ctx.env.namespace, ctx.env.cluster
    base = _gitea_base(world)
    from gitea import create_branch, create_repo, delete_repo, push_readme
    name = "org-branch-%s" % _tag()
    url = base + "/mock/%s.git" % name
    wrong = "org-repo-wrong-%s" % _tag()
    p = _repo_world(world, [_repo_entry("cov-org-branch", url, "org-probe",
                                        "cov-org-git-cred"),
                            _repo_entry("cov-org-bad", url, "org-probe", wrong)])
    try:
        _, creds = _gitea_live(world)
        cluster.apply({"apiVersion": "v1", "kind": "Secret",
                       "metadata": {"name": wrong, "namespace": ns},
                       "stringData": {"username": "org-wrong", "password": "org-wrong"}})
        create_repo(base, creds, "mock", name, private=True)
        try:
            push_readme(base, creds, "mock/%s" % name, "org branch main\n")
            create_branch(base, creds, "mock/%s" % name, "org-probe")
            push_readme(base, creds, "mock/%s" % name, "org branch probe\n", "org-probe")
            if not _within(world, lambda: p.cloned("cov-org-branch"), timeout=300.0):
                ctx.fail("org.repository.branch-cloned")
            if _within(world, lambda: p.cloned("cov-org-bad"), timeout=120.0):
                ctx.fail("org.repository.wrong-credential-no-branch")
            with _run_job(world, "RUN: head -1 %s 2>/dev/null > .rb; echo ok > .done"
                        % (p.link("cov-org-branch") + "/README.md"),
                        agent=p.agent, project=p.proj) as (job, fs):
                ctx.assert_eq("repository the run sees the pushed branch",
                              fs.read(".rb") if fs else "", "org branch probe")
        finally:
            delete_repo(base, creds, "mock/%s" % name)
    finally:
        p.cleanup()
        cluster.delete_kind("secret", wrong, ns)


@c.scenario("repository: over a proxy and with an own certificate authority works")
def repo_proxy(world, host=None, access=None, **_):
    if host != "gitea":
        raise c.NotClaimed("host %s is not seeded in the test world" % host)
    if access == "ssh key":
        raise c.NotClaimed("no ssh key is seeded in the test world")
    # The documented channel: the agent's proxy setting reaches the pod env
    # (buildProxyEnvVars appends .svc and .cluster.local to NO_PROXY); no
    # proxy server or own CA is seeded in the world (the end-to-end half is
    # a ledger note), so the channel is what this line claims.
    ctx = world.ctx
    ns, cluster = ctx.env.namespace, ctx.env.cluster
    tag, url = _tag(), "http://org-proxy.test:3128"
    team, proj, agent = ("org-repo-%s-%s" % (k, tag) for k in ("team", "proj", "agent"))
    extra = [("team", team), ("project", proj), ("agent", agent)]
    cluster.apply(_cr("Team", team, ns, {}))
    cluster.create_project(proj, ns, {})
    cluster.create_agent(agent, ns, {"engine": ctx.engine, "workspaceDir": "/workspace",
                                     "projects": [{"name": proj}], "teamRef": {"name": team},
                                     "proxy": {"httpProxy": url, "httpsProxy": url}})
    try:
        def envs():
            pods = cluster.list_labeled("pod", ns, "kubeadp.io/agent", agent) or []
            if not pods:
                return None
            out = cluster.exec_in_pod(pods[0]["metadata"]["name"], ns, ["sh", "-c",
                "printenv HTTP_PROXY; printenv HTTPS_PROXY; printenv NO_PROXY"]) or ""
            lines = out.splitlines()
            return lines if len(lines) >= 3 else None
        lines = _within(world, envs, timeout=300.0)
        ctx.assert_eq("repository the proxy reaches the pod env", bool(lines), True)
        if lines:
            ctx.assert_eq("repository the proxy url is the agent's", lines[0], url)
            ctx.assert_eq("repository the https proxy url is the agent's", lines[1], url)
            ctx.assert_eq("repository the cluster stays direct",
                          ".svc" in lines[2] and ".cluster.local" in lines[2], True)
    finally:
        _cleanup(ctx, extra)

# ---------------------------------------------------------------------------
# The "clean-up" lines (run job|session)
# ---------------------------------------------------------------------------
# The product's cleanup: the controller deletes finished Jobs on the rule of
# the one cluster-wide KubeadpConfig (spec.cleanup: ttlSecondsAfterFinished,
# maxRetainedJobs — job_controller.go checkTTLCleanup/checkRetentionCleanup;
# per namespace, the oldest by completion time, all excess in one reconcile),
# and the kubeadp.io/worker-job finalizer kills the worker job and cleans its
# workspace when a Job is deleted (job_lifecycle.go handleJobDeletion;
# retained/adopted worker jobs are never cleaned, an unreachable worker is
# postponed on the Agent and cleaned once reachable). Sessions have no
# automatic cleanup, so the session dimension of every line is NotClaimed.

_CLEAN_SESSION = ("the product's automatic cleanup is jobs-only "
                  "(job_controller.go checkTTLCleanup/checkRetentionCleanup, "
                  "job_lifecycle.go handleJobDeletion); the session half of "
                  "the line is not product behavior")


def _finished_jobs(cluster, ns):
    """(finished in ns, finished in every other namespace): Completed/Failed
    with a completionTime — the same eligibility the retention counts."""
    out = cluster._run("kubectl", "get", "jobs", "-A", "-o", "json")
    items = (json.loads(out) if out else {}).get("items") or []
    mine = other = 0
    for it in items:
        st = it.get("status") or {}
        if st.get("phase") in ("Completed", "Failed") and st.get("completionTime"):
            if it["metadata"]["namespace"] == ns:
                mine += 1
            else:
                other += 1
    return mine, other


def _config_get(world):
    raw = world.ctx.env.cluster._run(
        "kubectl", "get", "kubeadpconfigs.kubeadp.io", "cluster", "-o", "json")
    return json.loads(raw)


def _config_set(world, obj, label):
    """PUT /api/v1/config replaces the whole spec, so every write carries the
    full object (a fragment would wipe the rest of the config)."""
    code, _h, _b = world.ctx.env.rest.request("PUT", "/api/v1/config",
                                              body=json.dumps(obj))
    world.ctx.assert_eq(label, code, 200)


def _config_cleanup(world, cleanup, label):
    """Sets spec.cleanup of the cluster-wide config; returns the untouched
    object for the restore."""
    saved = _config_get(world)
    cur = json.loads(json.dumps(saved))
    spec = cur.setdefault("spec", {})
    if cleanup is None:
        spec.pop("cleanup", None)
    else:
        spec["cleanup"] = cleanup
    _config_set(world, cur, label)
    return saved


def _controller_logs(world):
    """The controller's log buffer: the report surface of the automatic
    deletions (no cleanup metric exists)."""
    cluster = world.ctx.env.cluster
    ns, dep = cluster.controller_ref()
    return cluster._run("kubectl", "logs", "-n", ns, "deploy/%s" % dep,
                        "--since=15m", "--all-containers=true",
                        allow_fail=True) or ""


def _job_gone(cluster, ns, name):
    try:
        return cluster.get("job", name, ns) is None
    except Exception:
        return True


def _job_id(cluster, ns, name, world):
    """The worker job id the run bound (status.jobId), or None in time."""
    def _id():
        obj = cluster.get("job", name, ns) or {}
        return (obj.get("status") or {}).get("jobId")
    return _id() if _within(world, _id, timeout=60.0) else None


# The worker state of a run lives in the agent's SERVER pod, on the session
# volume: the persisted HOME is /data/sessions/home, so the state root is
# /data/sessions/home/.agent-run (state.sqlite and logs/<job_id>.log). A job
# has no pod of its own — it runs in the server pod.
_CLEAN_STATE = "/data/sessions/home/.agent-run"


def _run_state(p, jobid):
    """(log file, jobs count) of the run's worker state in the agent's server
    pod: the log always, the count read on the runner (state.sqlite is copied
    out with node and queried with the runner's sqlite3 -- the pod has no
    python3/sqlite3, the runner does)."""
    log = "yes" in p.exec('test -f %s/logs/%s.log && echo yes'
                          % (_CLEAN_STATE, jobid))
    r = pod_sqlite_row(p, "%s/state.sqlite" % _CLEAN_STATE,
                       "select count(1) from jobs where job_id=?", (jobid,))
    return log, (int(r[0]) if r else None)


def _run_worktree(p, jobid, root):
    """(worktree dir, branch job/<id>) of the run: the worktree sits at
    <workspace>/<project>/jobs/<id> and the repo carries the job branch."""
    wt = "yes" in p.exec("test -d %s/%s/jobs/%s && echo yes"
                         % (p.ws, p.proj, jobid))
    out = p.exec("git -C %s branch --format='%%(refname:short)'" % root)
    return wt, ("job/%s" % jobid) in (out or "").splitlines()


def _run_account(cluster, ns, jobname):
    """(ServiceAccount, Secret) of the run's A2A account, both named
    kubeadp-job-<jobName>, both owned by the Job."""
    sa = (cluster.get("serviceaccount", "kubeadp-job-%s" % jobname, ns)
          or {}).get("kind")
    sec = (cluster.get("secret", "kubeadp-job-%s" % jobname, ns)
           or {}).get("kind")
    return bool(sa), bool(sec)


def _clean_session(world, run):
    """The session half of the line is not product behavior."""
    if run == "session":
        raise c.NotClaimed(_CLEAN_SESSION)


def _clean_offline(world, label):
    """The gate worlds claim and stop — after the scenario's counted acts."""
    if not _in_cluster(world):
        world.ctx.fail(label)


def _clean_job(world, agent, proj, name, hold=False):
    """One mock job on the world's agent: hold keeps it Running (a stalling
    scenario and a long runtime) so it stays active through the sweep;
    otherwise a fast noop completes."""
    scen = "j5_stall" if hold else "noop"
    runtime = 300 if hold else 30
    return world.ctx.env.cluster.create_job(
        name, world.ctx.env.namespace,
        {"agentRef": {"name": agent}, "project": proj,
         "model": "mock-model-a", "description": "scenario:%s (clean-up)" % scen},
        scen, world.ctx.engine, "clean-up run", max_runtime=runtime,
        wait_terminal=not hold)


@c.scenario("clean-up: removes only what is older than the rule says")
def clean_ttl(world, run=None, **_):
    """TTL 45 s: the older finished job goes, the newer one (10 s younger)
    stays; the controller log names the removal."""
    _clean_session(world, run)
    ctx = world.ctx
    ns, cluster = ctx.env.namespace, ctx.env.cluster
    tag = _tag()
    agent, proj = "org-clean-a-%s" % tag, "org-clean-p-%s" % tag
    cluster.create_project(proj, ns, {})
    cluster.create_agent(agent, ns, {"engine": ctx.engine, "workspaceDir": "/ws",
                                     "projects": [{"name": proj}]})
    _clean_offline(world, "clean.ttl.offline")
    a, b, saved = "org-clean-ttl-a-%s" % tag, "org-clean-ttl-b-%s" % tag, None
    try:
        mine, other = _finished_jobs(cluster, ns)
        saved = _config_cleanup(world, {"ttlSecondsAfterFinished": 45,
                                        "maxRetainedJobs": mine + other + 100},
                                "clean.ttl.config")
        _clean_job(world, agent, proj, a)
        _clean_job(world, agent, proj, b)
        ctx.assert_eq("clean.ttl the expired job is gone",
                      _within(world, lambda: _job_gone(cluster, ns, a),
                              timeout=120.0), True)
        ctx.assert_eq("clean.ttl the newer job stays", _job_gone(cluster, ns, b),
                      False)
        logs = _controller_logs(world)
        ctx.assert_in("clean.ttl the report line",
                      "deleting Job due to TTL expiration", logs)
        ctx.assert_in("clean.ttl the report names the job", a, logs)
    finally:
        for j in (a, b):
            _gone(ctx, "job", j, ns)
        if saved is not None:
            _config_set(world, saved, "clean.ttl.restore")
        _cleanup(ctx, [("agent", agent), ("project", proj)])


@c.scenario("clean-up: never touches a run that is active, kept or adopted")
def clean_untouched(world, run=None, **_):
    """The product's promise (checkTTLCleanup / checkRetentionCleanup): the
    sweep knows no markers - a finished Job older than the rule is deleted
    whether kept, adopted or plain; the finalizer honors the markers, so the
    worker state of a kept or adopted run stays while the plain run's goes.
    An active run (no CompletionTime) survives the sweep entirely."""
    _clean_session(world, run)
    ctx = world.ctx
    ns, cluster = ctx.env.namespace, ctx.env.cluster
    base = _gitea_base(world)
    entry = _repo_entry("cov-org-clean", base + "/mock/repo-a.git", "main")
    p = _repo_world(world, [entry])
    _gitea_live(world)
    tag = _tag()
    c_, d, e, f = ("org-clean-%s-%s" % (k, tag) for k in
                   ("active", "kept", "adopt", "plain"))
    saved = None
    try:
        ctx.assert_eq("clean.untouched the repo is cloned",
                      _within(world, lambda: p.cloned("cov-org-clean"),
                              timeout=300.0), True)
        mine, other = _finished_jobs(cluster, ns)
        saved = _config_cleanup(world, {"ttlSecondsAfterFinished": 45,
                                        "maxRetainedJobs": mine + other + 100},
                                "clean.untouched.config")
        _clean_job(world, p.agent, p.proj, c_, hold=True)
        _clean_job(world, p.agent, p.proj, d)
        _clean_job(world, p.agent, p.proj, e)
        _clean_job(world, p.agent, p.proj, f)
        cluster._run("kubectl", "annotate", "jobs.kubeadp.io", d, "-n", ns,
                     "kubeadp.io/retain-worker-job=true", "--overwrite")
        cluster._run("kubectl", "label", "jobs.kubeadp.io", e, "-n", ns,
                     "kubeadp.io/adopted=true", "--overwrite")
        kept = _job_id(cluster, ns, d, world)
        adopt = _job_id(cluster, ns, e, world)
        plain = _job_id(cluster, ns, f, world)
        for jobid, what in ((kept, "kept"), (adopt, "adopted"),
                            (plain, "plain")):
            ctx.assert_eq(
                "clean.untouched the %s run bound a worker job" % what,
                jobid is not None, True)
            log, row = _run_state(p, jobid)
            ctx.assert_eq("clean.untouched the %s state is there" % what,
                          log or (row or 0) > 0, True)
        # The sweep does all the deleting: the controller knows no markers,
        # so all three finished CRs older than the rule go.
        for name in (d, e, f):
            ctx.assert_eq("clean.untouched the %s job is swept" % name,
                          _within(world, lambda n=name: _job_gone(cluster, ns, n),
                                  timeout=120.0), True)
        logs = _controller_logs(world)
        for name in (d, e, f):
            ctx.assert_in("clean.untouched the sweep names %s" % name, name, logs)
        log, row = _run_state(p, kept)
        ctx.assert_eq("clean.untouched the kept state stays",
                      log or (row or 0) > 0, True)
        log, row = _run_state(p, adopt)
        ctx.assert_eq("clean.untouched the adopted state stays",
                      log or (row or 0) > 0, True)
        log, row = _run_state(p, plain)
        ctx.assert_eq("clean.untouched the plain state is gone",
                      not log and (row or 0) == 0, True)
        ctx.assert_eq("clean.untouched the active run is untouched",
                      (cluster.get("job", c_, ns) or {}).get("status", {})
                      .get("phase") in ("Running", "Queued"), True)
    finally:
        if not _job_gone(cluster, ns, c_):
            cluster.free_job(c_, ns)
        if saved is not None:
            _config_set(world, saved, "clean.untouched.restore")
        p.cleanup()


@c.scenario("clean-up: removes worktree, branch, log, database rows and "
            "account together")
def clean_together(world, run=None, **_):
    """A running job with a repo worktree is deleted: the worktree at
    <ws>/<proj>/jobs/<id>, the job/<id> branch, the run's log and (when
    observable) its sqlite row, and its A2A account (ServiceAccount and
    Secret, both owned by the Job) go with it; no new branch."""
    _clean_session(world, run)
    ctx = world.ctx
    ns, cluster = ctx.env.namespace, ctx.env.cluster
    base = _gitea_base(world)
    entry = _repo_entry("cov-org-clean", base + "/mock/repo-a.git", "main")
    p = _repo_world(world, [entry])
    _gitea_live(world)
    root = p.root("cov-org-clean")
    name = "org-clean-together-%s" % _tag()
    try:
        ctx.assert_eq("clean.together the repo is cloned",
                      _within(world, lambda: p.cloned("cov-org-clean"),
                              timeout=300.0), True)
        _clean_job(world, p.agent, p.proj, name, hold=True)
        jobid = _job_id(cluster, ns, name, world)
        ctx.assert_eq("clean.together the run bound a worker job",
                      jobid is not None, True)
        branches = (p.exec("git -C %s branch --format='%%(refname:short)'"
                           % root) or "").splitlines()
        wt, br = _run_worktree(p, jobid, root)
        ctx.assert_eq("clean.together the worktree is there", wt, True)
        ctx.assert_eq("clean.together the job branch is there", br, True)
        log, row = _run_state(p, jobid)
        ctx.assert_eq("clean.together the run log is there",
                      log or (row or 0) > 0, True)
        sa, sec = _run_account(cluster, ns, name)
        ctx.assert_eq("clean.together the account is there", sa and sec, True)
        cluster.delete_kind("job", name, ns)
        ctx.assert_eq("clean.together the job is gone",
                      _within(world, lambda: _job_gone(cluster, ns, name),
                              timeout=120.0), True)
        # The worker drains its own state once the Job is gone; poll each
        # artifact until it is: that is the 'together'.
        ctx.assert_eq("clean.together the worktree is gone",
                      _within(world, lambda: not _run_worktree(p, jobid, root)[0],
                              timeout=120.0), True)
        ctx.assert_eq("clean.together the job branch is gone",
                      _within(world, lambda: not _run_worktree(p, jobid, root)[1],
                              timeout=120.0), True)
        ctx.assert_eq("clean.together the run log is gone",
                      _within(world, lambda: not _run_state(p, jobid)[0],
                              timeout=120.0), True)
        ctx.assert_eq("clean.together the run rows are gone",
                      _within(world, lambda: (_run_state(p, jobid)[1] or 0) == 0,
                              timeout=120.0), True)

        def account_gone():
            sa, sec = _run_account(cluster, ns, name)
            return not sa and not sec
        ctx.assert_eq("clean.together the account is gone",
                      _within(world, account_gone, timeout=120.0), True)
        after = (p.exec("git -C %s branch --format='%%(refname:short)'"
                        % root) or "").splitlines()
        ctx.assert_eq("clean.together no new branch", sorted(after),
                      sorted(b for b in branches if b != "job/%s" % jobid))
    finally:
        p.cleanup()


@c.scenario("clean-up: reports what it removed and what it could not remove")
def clean_report(world, run=None, **_):
    """With the worker unreachable the Job still goes: the worker job id is
    queued on the Agent (with a WorkerJobNotCleaned event), and once the
    worker is back the queued cleanup runs (WorkerJobCleaned) and removes
    what it removed - worktree, branch, log and (when observable) the sqlite
    row. The 'could not remove' of the automatic deletions (a failing Delete)
    needs the controller's RBAC broken - untriggerable on the shared cluster,
    a gap reported to the supervisor."""
    _clean_session(world, run)
    ctx = world.ctx
    ns, cluster = ctx.env.namespace, ctx.env.cluster
    base = _gitea_base(world)
    entry = _repo_entry("cov-org-clean", base + "/mock/repo-a.git", "main")
    p = _repo_world(world, [entry])
    _gitea_live(world)
    root = p.root("cov-org-clean")
    name = "org-clean-report-%s" % _tag()
    try:
        ctx.assert_eq("clean.report the repo is cloned",
                      _within(world, lambda: p.cloned("cov-org-clean"),
                              timeout=300.0), True)
        _clean_job(world, p.agent, p.proj, name)
        jobid = _job_id(cluster, ns, name, world)
        ctx.assert_eq("clean.report the run bound a worker job",
                      jobid is not None, True)
        wt, br = _run_worktree(p, jobid, root)
        ctx.assert_eq("clean.report the worktree is there", wt, True)
        ctx.assert_eq("clean.report the job branch is there", br, True)
        log, row = _run_state(p, jobid)
        ctx.assert_eq("clean.report the run log is there",
                      log or (row or 0) > 0, True)

        def queued():
            obj = cluster.get("agent", p.agent, ns) or {}
            ann = (obj.get("metadata") or {}).get("annotations") or {}
            ids = json.loads(ann.get("kubeadp.io/pending-job-cleanups") or "[]")
            return jobid in ids
        pod = p.pod()
        ctx.assert_eq("clean.report the agent pod is up", pod is not None, True)
        cluster.delete_pod(pod, ns)
        cluster.delete_kind("job", name, ns)
        ctx.assert_eq("clean.report the job is gone",
                      _within(world, lambda: _job_gone(cluster, ns, name),
                              timeout=120.0), True)
        ctx.assert_eq("clean.report the worker job is queued on the agent",
                      _within(world, queued, timeout=90.0), True)
        ctx.assert_in("clean.report the not-cleaned event", "WorkerJobNotCleaned",
                      cluster.events_for("job", name, ns))

        def drained():
            obj = cluster.get("agent", p.agent, ns) or {}
            ann = (obj.get("metadata") or {}).get("annotations") or {}
            return jobid not in (json.loads(ann.get("kubeadp.io/pending-job-cleanups")
                                             or "[]"))
        ctx.assert_eq("clean.report the queued cleanup runs once the worker is back",
                      _within(world, drained, timeout=240.0), True)
        ctx.assert_in("clean.report the cleaned event", "WorkerJobCleaned",
                      cluster.events_for("agent", p.agent, ns))
        ctx.assert_eq("clean.report the worktree is gone",
                      _within(world, lambda: not _run_worktree(p, jobid, root)[0],
                              timeout=120.0), True)
        ctx.assert_eq("clean.report the job branch is gone",
                      _within(world, lambda: not _run_worktree(p, jobid, root)[1],
                              timeout=120.0), True)
        ctx.assert_eq("clean.report the run log is gone",
                      _within(world, lambda: not _run_state(p, jobid)[0],
                              timeout=120.0), True)
        ctx.assert_eq("clean.report the run rows are gone",
                      _within(world, lambda: (_run_state(p, jobid)[1] or 0) == 0,
                              timeout=120.0), True)
    finally:
        p.cleanup()


@c.scenario("clean-up: works after months of objects at the first start")
def clean_backlog(world, run=None, **_):
    """Eight finished jobs accumulate while the rule is off; the first
    reconcile under maxRetainedJobs=2 sheds the six oldest in one pass (the
    backlog of a long-lived cluster), the log reports it."""
    _clean_session(world, run)
    ctx = world.ctx
    ns, cluster = ctx.env.namespace, ctx.env.cluster
    tag = _tag()
    agent, proj = "org-clean-a-%s" % tag, "org-clean-p-%s" % tag
    cluster.create_project(proj, ns, {})
    cluster.create_agent(agent, ns, {"engine": ctx.engine, "workspaceDir": "/ws",
                                     "projects": [{"name": proj}]})
    _clean_offline(world, "clean.backlog.offline")
    names = ["org-clean-bk-%s-%02d" % (tag, i) for i in range(8)]
    saved = None
    try:
        mine, other = _finished_jobs(cluster, ns)
        if mine or other:
            raise c.NotClaimed(
                "the namespace holds %d finished jobs and other namespaces %d; "
                "the retention limit is global per namespace, so the backlog "
                "line needs a quiet namespace" % (mine, other))
        for batch in (names[0:4], names[4:6], names[6:8]):
            for n in batch:
                _clean_job(world, agent, proj, n, hold=True)
            ctx.assert_eq("clean.backlog the batch finished",
                          _within(world,
                                  lambda: all(
                                      (cluster.get("job", n, ns) or {})
                                      .get("status", {}).get("phase")
                                      in ("Completed", "Failed")
                                      for n in batch),
                                  timeout=180.0), True)
        saved = _config_cleanup(world, {"maxRetainedJobs": 2},
                                "clean.backlog.config")
        first_six = names[0:6]

        def gone(n):
            return _job_gone(cluster, ns, n)
        ctx.assert_eq("clean.backlog the oldest six are gone",
                      _within(world, lambda: all(gone(n) for n in first_six),
                              timeout=120.0), True)
        logs = _controller_logs(world)
        ctx.assert_in("clean.backlog the report line",
                      "deleting Jobs due to retention limit", logs)
        for n in first_six:
            ctx.assert_in("clean.backlog the report names %s" % n, n, logs)
    finally:
        for n in names:
            _gone(ctx, "job", n, ns)
        if saved is not None:
            _config_set(world, saved, "clean.backlog.restore")
        _cleanup(ctx, [("agent", agent), ("project", proj)])


# ---------------------------------------------------------------------------
# The "load" lines (no dimensions): one profile per line (how many, how
# fast, which limit) over the shared actors of runner/load.py, and one
# evaluation for all of them (no lost job, no double, the longest wait,
# the memory of the operator). The cluster is shared: the day runs
# at most 3 agents and 20 jobs at once, the artifact lines one
# agent, and the 20-agent line writes small requests against the
# namespace quota; the mock engine only.
# ---------------------------------------------------------------------------

_LOAD_SCENARIOS = ("noop", "j1_shell", "j3_subtask")
_LOAD_FAULTS = {"j5_model_error": "Failed", "j5_quota": "QuotaExhausted"}
_LOAD_MEM_FACTOR = 1.5
_LOAD_MEM_SLACK_MB = 200.0


def _load_agent_mem(cluster, ns, agent):
    """The cgroup memory in MB of the agent server pod, or None
    while unreadable."""
    pods = cluster.list_labeled("pod", ns, "kubeadp.io/agent",
                                agent) or []
    if not pods:
        return None
    pod = ((pods[0] or {}).get("metadata") or {}).get("name")
    return cluster.pod_memory_mb(pod, ns) if pod else None

def _load_world(world, label, n_agents, maxc):
    """The load world: n_agents mock agents with maxc concurrent jobs each
    (the shared-cluster cap), created as counted acts; the gate world
    claims itself and stops."""
    ctx = world.ctx
    ns, cluster = ctx.env.namespace, ctx.env.cluster
    tag = _tag()
    agents = []
    for i in range(n_agents):
        name = "org-load-%s-%d" % (tag, i)
        cluster.create_agent(name, ns, {"engine": ctx.engine,
                                        "maxConcurrentJobs": maxc})
        agents.append(name)
    if not _in_cluster(world):
        ctx.fail(label + ".offline")
    return agents, tag


def _load_open(world, label, reason, n_agents=1):
    """A load line this world cannot run: it makes the line's world (a
    counted act, so the gate sees a change and the line fails by its
    offline check instead of passing), and stays open with the name of
    what is missing."""
    agents, _ = _load_world(world, label, n_agents, 3)
    try:
        raise c.NotClaimed(reason)
    finally:
        for a in agents:
            _gone(world.ctx, "agent", a, world.ctx.env.namespace)


def _load_reason(job):
    """The terminal reason of a job (the Succeeded/Stopped condition)."""
    for cond in ((job or {}).get("status") or {}).get("conditions") or []:
        if cond.get("type") in ("Succeeded", "Stopped") \
                and cond.get("status") != "Unknown":
            return cond.get("reason") or ""
    return ""


def _load_mem(world, agents):
    """The cgroup memory in MB of the controller and the server (the
    memory of the operator); None for a plane whose pod is not found.
    Offline the operator pods do not exist, so the planes are absent,
    not failed; on the cluster a failed read is an error of the case."""
    ctx = world.ctx
    if getattr(ctx.env, "mode", "real") != "real":
        return {}
    cluster = ctx.env.cluster
    out = {}
    cns, dep = cluster.controller_ref()
    for role, deployment in (("controller", dep),
                             ("server", cluster.server_ref())):
        pod = cluster.deployment_pod(cns, deployment)
        out[role] = cluster.pod_memory_mb(pod, cns) if pod else None
    return out


def _load_deps(world, agents, tag, deadline, sessions=(), crons=(),
               grace=0, cut=0):
    ctx = world.ctx
    return {"env": ctx.env, "ns": ctx.env.namespace,
            "base": ctx.env.rest.base + "/api/v1/namespaces/%s"
                    % ctx.env.namespace,
            "engine": ctx.engine, "case_id": "org-load-%s" % tag,
            "agents": list(agents), "sessions": list(sessions),
            "crons": list(crons), "scenarios": list(_LOAD_SCENARIOS),
            "expected_for": lambda s: _LOAD_FAULTS.get(s, "Completed"),
            "reason_of": _load_reason, "grace_secs": grace, "cut_secs": cut,
            "server_ref": lambda: ctx.env.cluster.controller_ref(),
            "day_start": time.time(), "day_end": deadline,
            "busy_until": 0.0}


class _CountSubmitter(Submitter):
    """A Submitter bounded to an exact job count (the profile of the
    line): the CRs are applied without waiting, so the agents' slots are
    the pace and the Watcher tracks the jobs to their answer."""

    def __init__(self, ledger, name, seed, deadline, deps, count, prefix,
                 tag):
        Submitter.__init__(self, ledger, name, seed, deadline, deps)
        self.count, self.done, self.prefix, self.tag = count, 0, prefix, tag

    def step(self):
        if self.done >= self.count:
            time.sleep(5.0)
            return
        self.done += 1
        deps = self.deps
        agent = deps["agents"][(self.done - 1) % len(deps["agents"])]
        name = "%s-%04d" % (self.prefix, self.done)
        deps["cluster"].apply({"apiVersion": "kubeadp.io/v1alpha1",
                               "kind": "Job",
                               "metadata": {"name": name,
                                            "namespace": deps["ns"],
                                            "labels": {"org-load": self.tag}},
                               "spec": {"agentRef": {"name": agent},
                                        "project": "mock-project",
                                        "model": "mock-model-a",
                                        "description": "scenario:noop"}})
        deps["ledger"].submitted_job(name, "Completed", agent, "noop")


class _OnceCronTrigger(CronTrigger):
    """The day's schedules fire exactly once each (the line says 50
    schedules, not 50 per minute); every trigger's child is registered
    in the ledger, so the evaluation covers it like any other job."""

    def __init__(self, ledger, name, seed, deadline, deps):
        CronTrigger.__init__(self, ledger, name, seed, deadline, deps)
        self.fired = set()

    def step(self):
        crons = self.deps["crons"]
        if self.fired >= set(crons):
            time.sleep(30.0)
            return
        env = self.deps["env"]
        base = self.deps["base"]
        for cname in crons:
            if cname in self.fired:
                continue
            code, _b = env.rest.post_json(
                base + "/cronjobs/%s/trigger" % cname, {})
            self.fired.add(cname)
            # Trigger answers exactly 200, or the documented 409 'trigger
            # skipped' while a child is still active; nothing else.
            if code == 409:
                self.ledger.note(
                    "cronjob %s trigger skipped (child active)" % cname)
                continue
            if code != 200:
                if not self.ledger.in_grace():
                    self.ledger.violation(
                        self.name, "trigger-refused",
                        "%s answered %s" % (cname, code))
                continue
            self._register_child(cname)

    def _register_child(self, cname):
        env = self.deps["env"]
        ns = self.deps["ns"]
        tmpl = ((env.cluster.get("cronjob", cname, ns) or {})
                .get("spec") or {}).get("jobTemplate") or {}
        agent = ((tmpl.get("spec") or {}).get("agentRef") or {}).get(
            "name", "")
        known = set(self.ledger.jobs())
        until = time.time() + 60.0
        while time.time() < until:
            jobs = env.cluster.list_labeled("job", ns,
                                            "kubeadp.io/cronjob", cname) or []
            found = False
            for j in jobs:
                n = (j.get("metadata") or {}).get("name", "")
                if n and n not in known:
                    self.ledger.submitted_job(n, "Completed", agent, "noop")
                    known.add(n)
                    found = True
            if found:
                return
            time.sleep(3.0)


def _load_drain(world, ledger, agents, maxc=3, per_job=90.0):
    """The queue must empty by itself; the bounded final window records a
    violation for what is still open after it."""
    ctx = world.ctx
    cluster, ns = ctx.env.cluster, ctx.env.namespace
    open_jobs = [n for n in ledger.jobs()
                 if n not in ledger.report()["answers"]
                 and n not in ledger.report()["dropped"]]
    slots = max(1, maxc * len(agents))
    deadline = time.time() + 60 + (len(open_jobs) / slots) * per_job
    while time.time() < deadline:
        rep = ledger.report()
        still = [n for n in open_jobs if n not in rep["answers"]]
        if not still:
            return
        for n in still:
            job = cluster.get("job", n, ns)
            st = (job or {}).get("status") or {}
            if is_terminal(st.get("phase", "")):
                ledger.answered_job(n, st.get("phase", ""),
                                    _load_reason(job))
        time.sleep(3.0)
    rep = ledger.report()
    still = [n for n in open_jobs if n not in rep["answers"]
             and n not in rep["dropped"]]
    if still:
        ledger.violation("day", "queue-not-emptied",
                         "%d jobs still open" % len(still))


def _load_day(world, agents, tag, jobs, n_sessions, n_crons, minutes,
              sessions, crons, faults=False, submitters=2, grace=60,
              cut=90):
    """One compressed working day over the shared actors; appends the made
    sessions and crons to the given lists and returns (ledger,
    mem_before) once the queue has drained."""
    ctx = world.ctx
    ns, cluster, rest = ctx.env.namespace, ctx.env.cluster, ctx.env.rest
    base = rest.base + "/api/v1/namespaces/%s" % ns
    day = "org-load-%s" % tag
    # A warm job: provisions the mock delivery and proves the plane.
    warm = ctx.env.create_job(day + "-warm", ctx.engine, "noop",
                              "load warm-up", agent=agents[0],
                              wait_terminal=True)
    warm_name = ((warm or {}).get("metadata") or {}).get("name") or ""
    if warm_name:
        cluster.delete_kind("job", warm_name, ns, wait=False)
    mem_before = _load_mem(world, agents)
    # The sessions of the day: created, bound and started.
    for i in range(n_sessions):
        sname = "%s-s%02d" % (day, i)
        code, _b = rest.post_json(base + "/agentsessions",
                                  {"name": sname,
                                   "agentName": agents[i % len(agents)],
                                   "project": "mock-project",
                                   "model": "mock-model-a",
                                   "spec": {"acceptTerms": True}})
        ctx.assert_eq("load.session.create.%d" % i, code, 201)
        if not _within(world, lambda n=sname: ((cluster.get("agentsession",
                        n, ns) or {}).get("status") or {}).get("sessionId"),
                       timeout=180.0):
            ctx.fail("load.session.bound.%d" % i)
        code, _b = rest.post_json(base + "/agentsessions/%s/start" % sname, {})
        ctx.assert_eq("load.session.start.%d" % i, code, 200)
        sessions.append(sname)
    # The schedules of the day: created, and each fires once.
    for i in range(n_crons):
        cname = "%s-c%02d" % (day, i)
        code, _b = rest.post_json(base + "/cronjobs",
                                  {"name": cname, "schedule": "* * * * *",
                                   "agentRef": {"name": agents[i % len(agents)]},
                                   "project": "mock-project",
                                   "model": "mock-model-a"})
        ctx.assert_eq("load.cron.create.%d" % i, code, 201)
        crons.append(cname)
    ledger = Ledger()
    deadline = time.time() + minutes * 60
    deps = _load_deps(world, agents, tag, deadline, sessions=sessions,
                      crons=crons, grace=grace, cut=cut)
    deps["cluster"] = cluster
    deps["ledger"] = ledger
    share = jobs // submitters
    actors = [_CountSubmitter(
                  ledger, "sub%d" % i, 42 + i, deadline, deps,
                  share + (1 if i < jobs % submitters else 0),
                  day + ("-a" if i == 0 else "-b"), tag)
              for i in range(submitters)]
    actors += [Watcher(ledger, "watch", 7, deadline, deps),
               Sampler(ledger, "sample", 8, deadline, deps),
               Reader(ledger, "read", 9, deadline, deps),
               SessionUser(ledger, "sess0", 10, deadline, deps),
               SessionUser(ledger, "sess1", 11, deadline, deps)]
    if crons:
        actors.append(_OnceCronTrigger(ledger, "cron", 13, deadline, deps))
    if faults:
        actors.append(Disturber(ledger, "fault", 12, deadline, deps))
    for a in actors:
        a.start()
    while time.time() < deadline:
        time.sleep(2.0)
    for a in actors:
        a.stop()
    for a in actors:
        a.join(15.0)
    _load_drain(world, ledger, agents)
    return ledger, mem_before


def _load_evaluate(world, label, ledger, agents, maxc, mem_before,
                   wait_limit=1800.0):
    """The one evaluation of the load lines: no lost job, no double, the
    longest wait bounded, and the memory of the operator flat."""
    ctx = world.ctx
    rep = ledger.report()
    submitted, answers, dropped = (rep["submitted"], rep["answers"],
                                   rep["dropped"])
    ctx.assert_eq(label + ".actor.errors",
                  sorted(e["detail"][:400] for e in rep["errors"]), [])
    ctx.assert_eq(label + ".jobs.missing",
                  sorted(n for n in submitted
                         if n not in dropped and n not in answers), [])
    ctx.assert_eq(label + ".jobs.duplicated",
                  sorted(n for n, lst in answers.items() if len(lst) > 1),
                  [])
    ctx.assert_eq(label + ".violations",
                  sorted((v["rule"], v["detail"][:140])
                         for v in rep["violations"]), [])
    ctx.assert_eq(label + ".messages.lost",
                  sorted(k for k, m in rep["messages"].items()
                         if m["sent"] and m["seen"] == 0), [])
    over, unmeasured = [], []
    for a in agents:
        counts = [cnt for _t, ag, cnt in rep["conc"] if ag == a]
        if not counts:
            unmeasured.append(a)
        elif max(counts) > maxc:
            over.append("%s=%s" % (a, max(counts)))
    ctx.assert_eq(label + ".capacity.exceeded", over, [])
    ctx.assert_eq(label + ".capacity.unmeasured", unmeasured, [])
    order_bad = []
    q_seen, r_seen = rep["queued_seen"], rep["running_seen"]
    disturbs = [d["t"] for d in rep["disturbances"]]
    for a in agents:
        mine_q = {n: min(ts) for n, ts in q_seen.items()
                  if submitted.get(n, {}).get("agent") == a}
        mine_r = {n: min(ts) for n, ts in r_seen.items()
                  if submitted.get(n, {}).get("agent") == a}
        for early in sorted(mine_q):
            for late in sorted(mine_q):
                if late == early or early not in mine_r \
                        or late not in mine_r:
                    continue
                if mine_q[early] < mine_q[late] \
                        and mine_r[late] < mine_r[early]:
                    reason = (answers.get(early) or [{}])[-1].get("reason")
                    if reason not in (None, "Completed"):
                        continue
                    if any(mine_q[late] < d < mine_r[late]
                           for d in disturbs):
                        continue
                    order_bad.append("%s: %s before %s" % (a, early, late))
    ctx.assert_eq(label + ".queue.order", sorted(order_bad), [])
    waits = [min(r_seen[n]) - min(qs) for n, qs in q_seen.items() if n in r_seen]
    longest = max(waits) if waits else 0.0
    ctx.assert_eq(label + ".longest.wait.ok", longest <= wait_limit, True)
    mem_after = _load_mem(world, agents)
    for role in sorted(set(mem_before) | set(mem_after)):
        before, after = mem_before.get(role), mem_after.get(role)
        if before is None and after is None:
            continue  # unreadable on both sides: nothing to compare
        ok = (before is not None and after is not None
              and after <= before * _LOAD_MEM_FACTOR + _LOAD_MEM_SLACK_MB)
        ctx.assert_eq(label + ".memory.%s.flat" % role, ok, True)


def _load_finish(world, agents, tag, sessions, crons):
    """The leftovers of the day go: the day's jobs by their label, the
    schedule children and the schedules, the sessions, the agents."""
    if not _in_cluster(world):
        return
    ctx = world.ctx
    ns, cluster, rest = ctx.env.namespace, ctx.env.cluster, ctx.env.rest
    base = rest.base + "/api/v1/namespaces/%s" % ns
    cluster._run("kubectl", "delete", "jobs.kubeadp.io", "-n", ns,
                 "-l", "org-load=%s" % tag, "--wait=false")
    for cname in crons:
        for j in cluster.list_labeled("job", ns, "kubeadp.io/cronjob",
                                      cname) or []:
            cluster.delete_kind("job", j["metadata"]["name"], ns)
        rest.delete(base + "/cronjobs/%s" % cname)
    for sname in sessions:
        rest.post_json(base + "/agentsessions/%s/stop" % sname, {})
        _gone(ctx, "agentsession", sname, ns)
    for a in agents:
        _gone(ctx, "agent", a, ns)


def _load_job_items(day, ns, tag, agent_of, count):
    """count Job CRs of the line, one per name, all carrying the day's
    label (the list comes from the label, never from the names)."""
    items = []
    for i in range(count):
        items.append({"apiVersion": "kubeadp.io/v1alpha1", "kind": "Job",
                      "metadata": {"name": "%s-%04d" % (day, i),
                                   "namespace": ns,
                                   "labels": {"org-load": tag}},
                      "spec": {"agentRef": {"name": agent_of(i)},
                               "project": "mock-project",
                               "model": "mock-model-a",
                               "description": "scenario:noop"}})
    return items


@c.scenario("load: a day with 500 jobs, 20 sessions and 50 schedules "
            "loses nothing")
def load_day(world):
    agents, tag = _load_world(world, "load.day", 3, 3)
    made = {"sessions": [], "crons": []}
    try:
        ledger, mem_before = _load_day(world, agents, tag, jobs=500,
                                       n_sessions=20, n_crons=50,
                                       minutes=20,
                                       sessions=made["sessions"],
                                       crons=made["crons"])
        _load_evaluate(world, "load.day", ledger, agents, 3, mem_before)
    finally:
        _load_finish(world, agents, tag, made["sessions"], made["crons"])


@c.scenario("load: 50 jobs created in one second all end, in order per "
            "agent")
def load_burst(world):
    agents, tag = _load_world(world, "load.burst", 3, 3)
    ctx = world.ctx
    ns, cluster = ctx.env.namespace, ctx.env.cluster
    day = "org-load-%s" % tag
    items = _load_job_items(day, ns, tag,
                            lambda i: agents[i % len(agents)], 50)
    mem_before = _load_mem(world, agents)
    cluster.apply({"apiVersion": "v1", "kind": "List", "items": items})
    if not _in_cluster(world):
        ctx.fail("load.burst.offline")
    try:
        out = cluster._run("kubectl", "get", "jobs.kubeadp.io", "-n", ns,
                           "-l", "org-load=%s" % tag, "-o", "json")
        got = json.loads(out)["items"]
        ctx.assert_eq("load.burst.count", len(got), 50)
        stamps = sorted({(it["metadata"] or {}).get("creationTimestamp")
                         for it in got})
        ctx.assert_eq("load.burst.one.write", len(stamps) <= 2, True)
        ledger = Ledger()
        for it in got:
            ledger.submitted_job(it["metadata"]["name"], "Completed",
                                 (it["spec"] or {}).get("agentRef", {})
                                 .get("name"), "noop")
        deadline = time.time() + 10 * 60
        deps = _load_deps(world, agents, tag, deadline)
        deps["cluster"], deps["ledger"] = cluster, ledger
        actors = [Watcher(ledger, "watch", 7, deadline, deps),
                  Sampler(ledger, "sample", 8, deadline, deps)]
        for a in actors:
            a.start()
        _load_drain(world, ledger, agents)
        for a in actors:
            a.stop()
        for a in actors:
            a.join(15.0)
        _load_evaluate(world, "load.burst", ledger, agents, 3, mem_before,
                       wait_limit=900.0)
    finally:
        _load_finish(world, agents, tag, [], [])


@c.scenario("load: 20 agents start at once")
def load_agents20(world):
    """Twenty agents start at once, in ONE list write, with small
    requests (512 MiB each, where the default is 1 GiB): all of them
    reach Ready within a bounded window, each with its own server pod,
    and the memory of the operator stays flat. The quota of the run
    namespace (80 pods, 40 volumes, requests.cpu 6, requests.memory
    16 Gi) holds them."""
    ctx = world.ctx
    ns, cluster = ctx.env.namespace, ctx.env.cluster
    tag = _tag()
    names = ["org-load20-%s-%02d" % (tag, i) for i in range(20)]
    spec = {"engine": ctx.engine, "maxConcurrentJobs": 1,
            "podSpec": {"resources": {"requests": {"memory": "512Mi"},
                                       "limits": {"memory": "2Gi"}}}}
    items = [{"apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent",
              "metadata": {"name": n, "namespace": ns,
                           "labels": {"org-load": tag}},
              "spec": spec} for n in names]
    mem_before = _load_mem(world, [])
    cluster.apply({"apiVersion": "v1", "kind": "List", "items": items})
    if not _in_cluster(world):
        ctx.fail("load.agents20.offline")
    try:
        def ready(n):
            a = cluster.get("agent", n, ns) or {}
            for cond in (a.get("status") or {}).get("conditions") or []:
                if cond.get("type") == "Ready":
                    return cond.get("status") == "True"
            return False

        ctx.assert_eq("load.agents20 all twenty reach Ready",
                      _within(world, lambda: all(ready(n) for n in names),
                              timeout=900.0), True)
        for n in names:
            pods = cluster.list_labeled("pod", ns, "kubeadp.io/agent",
                                        n) or []
            ctx.assert_eq("load.agents20.pod.%s" % n, len(pods) == 1, True)
        mem_after = _load_mem(world, [])
        for role in sorted(set(mem_before) | set(mem_after)):
            before, after = mem_before.get(role), mem_after.get(role)
            if before is None or after is None:
                continue
            ctx.assert_eq("load.agents20.memory.%s.flat" % role,
                          after <= before * _LOAD_MEM_FACTOR
                          + _LOAD_MEM_SLACK_MB, True)
    finally:
        for n in names:
            _gone(ctx, "agent", n, ns)


@c.scenario("load: a log of 1 GB opens and scrolls in the console",
            unproven="the console half (opening and scrolling the UI) is "
                     "cov-console's")
def load_gb_log(world):
    """A job emits a 1 GB engine log (the mock writes it in a loop of
    64 KiB text events). The log route opens the first page and scrolls
    through the next offsets until the end: every page answers fast,
    the end sits at or beyond 1 GiB, and the memory of the agent
    server pod and of the operator stays flat. The console reads this
    same route; its half is cov-console's."""
    agents, tag = _load_world(world, "load.gb_log", 1, 1)
    ctx = world.ctx
    ns, cluster, rest = ctx.env.namespace, ctx.env.cluster, ctx.env.rest
    base = rest.base + "/api/v1/namespaces/%s" % ns
    jn = ""
    mem_before = dict(_load_mem(world, agents))
    mem_before["agent"] = _load_agent_mem(cluster, ns, agents[0])
    job = ctx.env.create_job("org-load-gblog-%s" % tag, ctx.engine,
                             "j17_gb_log", "load gb log", agent=agents[0],
                             wait_terminal=True)
    jn = ((job or {}).get("metadata") or {}).get("name") or ""
    if not _in_cluster(world):
        ctx.fail("load.gb_log.offline")
    try:
        page = 16 * 1024 * 1024
        t0 = time.monotonic()
        code, body = rest.get_json(base + "/jobs/%s/job-log" % jn,
                                   {"limit": page})
        dt = time.monotonic() - t0
        ctx.assert_eq("load.gb_log.first.code", code, 200)
        ctx.assert_eq("load.gb_log.first.not.empty",
                      len((body or {}).get("log") or "") > 0, True)
        ctx.assert_eq("load.gb_log.first.fast", dt < 10.0, True)
        ctx.assert_eq("load.gb_log.first.more",
                      (body or {}).get("has_more"), True)
        offset = (body or {}).get("next_offset") or 0
        ctx.assert_eq("load.gb_log.first.advanced", offset > 0, True)
        steps = 0
        while (body or {}).get("has_more"):
            t0 = time.monotonic()
            code, body = rest.get_json(base + "/jobs/%s/job-log" % jn,
                                       {"offset": offset, "limit": page})
            dt = time.monotonic() - t0
            ctx.assert_eq("load.gb_log.scroll.code", code, 200)
            ctx.assert_eq("load.gb_log.scroll.fast", dt < 10.0, True)
            steps += 1
            offset = (body or {}).get("next_offset") or 0
        ctx.assert_eq("load.gb_log.the.end.beyond.one.gib",
                      offset >= 1024 * 1024 * 1024, True)
        ctx.assert_eq("load.gb_log.many.pages", steps >= 50, True)
        mem_after = dict(_load_mem(world, agents))
        mem_after["agent"] = _load_agent_mem(cluster, ns, agents[0])
        for role in sorted(set(mem_before) | set(mem_after)):
            before, after = mem_before.get(role), mem_after.get(role)
            if before is None or after is None:
                continue
            ctx.assert_eq("load.gb_log.memory.%s.flat" % role,
                          after <= before * _LOAD_MEM_FACTOR
                          + _LOAD_MEM_SLACK_MB, True)
    finally:
        if jn:
            _gone(ctx, "job", jn, ns)
        for a in agents:
            _gone(ctx, "agent", a, ns)


@c.scenario("load: a diff of 10,000 files is shown or refused with a "
            "text",
            unproven="the console half (showing the diff in the UI) is "
                     "cov-console's")
def load_big_diff(world):
    """A job writes 10,000 files in its worktree (a shell loop in the
    worktree). The diff route either shows the diff with all 10,000
    files named, or refuses it with the documented 16 MiB text; either
    way it answers fast, and the memory of the agent server pod and of
    the operator stays flat. The console half is cov-console's."""
    agents, tag = _load_world(world, "load.big_diff", 1, 1)
    ctx = world.ctx
    ns, cluster, rest = ctx.env.namespace, ctx.env.cluster, ctx.env.rest
    base = rest.base + "/api/v1/namespaces/%s" % ns
    jn = ""
    mem_before = dict(_load_mem(world, agents))
    mem_before["agent"] = _load_agent_mem(cluster, ns, agents[0])
    job = ctx.env.create_job("org-load-diff10k-%s" % tag, ctx.engine,
                             "j17_diff_10k", "load diff 10k",
                             agent=agents[0], wait_terminal=True)
    jn = ((job or {}).get("metadata") or {}).get("name") or ""
    if not _in_cluster(world):
        ctx.fail("load.big_diff.offline")
    try:
        t0 = time.monotonic()
        code, text = rest.get_text(base + "/jobs/%s/diff" % jn)
        dt = time.monotonic() - t0
        ctx.assert_eq("load.big_diff.fast", dt < 10.0, True)
        if code == 200:
            missing = [i for i in range(10000)
                       if ("f%d.txt" % i) not in text]
            ctx.assert_eq("load.big_diff.all.files.named", missing, [])
        else:
            ctx.assert_eq("load.big_diff.refused.code", code, 413)
            ctx.assert_in("load.big_diff.refusal.text",
                          "larger than the 16 MiB limit", text)
        mem_after = dict(_load_mem(world, agents))
        mem_after["agent"] = _load_agent_mem(cluster, ns, agents[0])
        for role in sorted(set(mem_before) | set(mem_after)):
            before, after = mem_before.get(role), mem_after.get(role)
            if before is None or after is None:
                continue
            ctx.assert_eq("load.big_diff.memory.%s.flat" % role,
                          after <= before * _LOAD_MEM_FACTOR
                          + _LOAD_MEM_SLACK_MB, True)
    finally:
        if jn:
            _gone(ctx, "job", jn, ns)
        for a in agents:
            _gone(ctx, "agent", a, ns)


@c.scenario("load: a list of 5,000 jobs answers in under a second")
def load_list(world):
    """Five thousand jobs in ONE list write, each pointing at an agent
    that does not exist: the controller leaves them unassigned (it
    refuses them with AgentNotFound only after the five-minute grace),
    so no agent works on them and no pod is ever made. The measured
    list is the product REST route, the console own first page
    (limit 100, ascending): it answers in under a second with the
    total of 5,000. Afterwards the label delete removes all of them
    and the list answers with zero."""
    ctx = world.ctx
    ns, cluster, rest = ctx.env.namespace, ctx.env.cluster, ctx.env.rest
    base = rest.base + "/api/v1/namespaces/%s" % ns
    tag = _tag()
    day = "org-load5k-%s" % tag
    absent = "org-load-absent-%s" % tag
    items = _load_job_items(day, ns, tag, lambda i: absent, 5000)
    cluster.apply({"apiVersion": "v1", "kind": "List", "items": items})
    if not _in_cluster(world):
        ctx.fail("load.list.offline")
    try:
        pods = cluster.list_labeled("pod", ns, "org-load", tag) or []
        ctx.assert_eq("load.list.no.pod", len(pods), 0)
        t0 = time.monotonic()
        code, body = rest.get_json(base + "/jobs",
                                   {"labelSelector": "org-load=%s" % tag,
                                    "limit": 100, "sortOrder": "asc"})
        dt = time.monotonic() - t0
        ctx.assert_eq("load.list.code", code, 200)
        ctx.assert_eq("load.list.total", (body or {}).get("total"), 5000)
        ctx.assert_eq("load.list.first.page",
                      len((body or {}).get("jobs") or []), 100)
        ctx.assert_eq("load.list.under.a.second", dt < 1.0, True)
        cluster._run("kubectl", "delete", "jobs.kubeadp.io", "-n", ns,
                     "-l", "org-load=%s" % tag, "--wait=false")

        def empty():
            _code, page = rest.get_json(base + "/jobs",
                                        {"labelSelector":
                                         "org-load=%s" % tag})
            return (page or {}).get("total") == 0
        ctx.assert_eq("load.list.gone",
                      _within(world, empty, timeout=120.0), True)
    finally:
        cluster._run("kubectl", "delete", "jobs.kubeadp.io", "-n", ns,
                     "-l", "org-load=%s" % tag, "--wait=false")
@c.scenario("load: 30 viewers follow one session")
def load_viewers(world):
    agents, tag = _load_world(world, "load.viewers", 1, 3)
    ctx = world.ctx
    ns, cluster, rest = ctx.env.namespace, ctx.env.cluster, ctx.env.rest
    base = rest.base + "/api/v1/namespaces/%s" % ns
    sname = "org-load-%s-view" % tag
    code, _b = rest.post_json(base + "/agentsessions",
                              {"name": sname, "agentName": agents[0],
                               "project": "mock-project",
                               "model": "mock-model-a",
                               "spec": {"acceptTerms": True}})
    ctx.assert_eq("load.viewers.create", code, 201)
    if not _within(world, lambda: ((cluster.get("agentsession", sname, ns)
                                   or {}).get("status") or {}).get(
        "sessionId"), timeout=180.0):
        ctx.fail("load.viewers.bound")
    code, _b = rest.post_json(base + "/agentsessions/%s/start" % sname, {})
    ctx.assert_eq("load.viewers.start", code, 200)
    if not _in_cluster(world):
        ctx.fail("load.viewers.offline")
    try:
        got, errors, lock = [], [], threading.Lock()

        def _viewer():
            frames = 0
            ws = _open_ws(lambda: _term_ws(world, sname, "ro"))
            if ws is not None:
                try:
                    until = time.time() + 90.0
                    while time.time() < until and frames == 0:
                        for _op, _payload in _ws_read(ws, timeout_s=10.0):
                            frames = 1
                            break
                except Exception as e:
                    with lock:
                        errors.append("viewer read: %s" % e)
                finally:
                    try:
                        ws.close()
                    except Exception as e:
                        with lock:
                            errors.append("viewer close: %s" % e)
            with lock:
                got.append(frames)

        threads = [threading.Thread(target=_viewer) for _ in range(30)]
        for t in threads:
            t.start()
        time.sleep(5.0)  # let the viewers connect before the activity
        rw = _open_ws(lambda: _term_ws(world, sname, "rw"))
        if rw is None:
            ctx.fail("load.viewers.rw.connected")
        else:
            rw.send_text(json.dumps({"type": "resize", "cols": 120,
                                     "rows": 40}))
            rw.send_binary(b"load viewers\n")
        for t in threads:
            t.join(150.0)
        ctx.assert_eq("load.viewers.seen", len(got), 30)
        ctx.assert_eq("load.viewers.frames", sum(got), 30)
        ctx.assert_eq("load.viewers.errors", sorted(errors), [])
    finally:
        rest.post_json(base + "/agentsessions/%s/stop" % sname, {})
        _gone(ctx, "agentsession", sname, ns)
        for a in agents:
            _gone(ctx, "agent", a, ns)


@c.scenario("load: the memory of controller, server and agent is flat "
            "over 8 hours",
            unproven="the line asks for 8 hours; it belongs to the long "
                     "run (cov-platform runner/longrun.py), which takes "
                     "its samples when it is merged")
def load_mem8h(world):
    _load_open(world, "load.mem8h",
               "the line asks for 8 hours; it belongs to the long run "
               "(cov-platform runner/longrun.py), which takes its "
               "samples when it is merged")


@c.scenario("load: the number of threads, files and database rows is "
            "flat over 8 hours",
            unproven="the line asks for 8 hours; it belongs to the long "
                     "run (cov-platform runner/longrun.py), which takes "
                     "its samples when it is merged")
def load_threads8h(world):
    _load_open(world, "load.threads8h",
               "the line asks for 8 hours; it belongs to the long run "
               "(cov-platform runner/longrun.py), which takes its "
               "samples when it is merged")
@c.scenario("load: the disk is flat over 200 jobs with clean-up on")
def load_disk(world):
    agents, tag = _load_world(world, "load.disk", 3, 3)
    ctx = world.ctx
    ns, cluster, rest = ctx.env.namespace, ctx.env.cluster, ctx.env.rest
    base = rest.base + "/api/v1/namespaces/%s" % ns
    if not _in_cluster(world):
        ctx.fail("load.disk.offline")
    mine, others = _finished_jobs(cluster, ns)
    if others:
        raise c.NotClaimed("the namespace holds %d finished jobs "
                           "elsewhere; the retention limit is global, "
                           "so the disk line needs a quiet namespace"
                           % others)
    saved = _config_cleanup(world, {"ttlSecondsAfterFinished": 45,
                                    "maxRetainedJobs": mine + 300},
                            "load.disk.config")
    day = "org-load-%s" % tag
    disk_before = {}
    for a in agents:
        code, info = rest.get_json(base + "/agents/%s/worker/info" % a)
        ctx.assert_eq("load.disk.info.%s" % a, code, 200)
        d = (info or {}).get("disk") or {}
        disk_before[a] = (d.get("used") or 0, d.get("total") or 0)
    try:
        items = _load_job_items(day, ns, tag,
                                lambda i: agents[i % len(agents)], 200)
        mem_before = _load_mem(world, agents)
        cluster.apply({"apiVersion": "v1", "kind": "List", "items": items})
        ledger = Ledger()
        for i in range(200):
            ledger.submitted_job("%s-%04d" % (day, i), "Completed",
                                 agents[i % len(agents)], "noop")
        deadline = time.time() + 12 * 60
        deps = _load_deps(world, agents, tag, deadline)
        deps["cluster"], deps["ledger"] = cluster, ledger
        actors = [Watcher(ledger, "watch", 7, deadline, deps),
                  Sampler(ledger, "sample", 8, deadline, deps)]
        for a in actors:
            a.start()
        _load_drain(world, ledger, agents)
        for a in actors:
            a.stop()
        for a in actors:
            a.join(15.0)
        _load_evaluate(world, "load.disk", ledger, agents, 3, mem_before,
                       wait_limit=1200.0)
        for a in agents:
            code, info = rest.get_json(base + "/agents/%s/worker/info" % a)
            ctx.assert_eq("load.disk.after.%s" % a, code, 200)
            d = (info or {}).get("disk") or {}
            used, total = d.get("used") or 0, d.get("total") or 0
            b_used, b_total = disk_before[a]
            if total and b_total:
                ctx.assert_eq("load.disk.flat.%s" % a,
                              used <= b_used + 0.25 * b_total, True)
                ctx.assert_eq("load.disk.fraction.%s" % a,
                              used / total < 0.90, True)
    finally:
        if saved is not None:
            _config_set(world, saved, "load.disk.restore")
        _load_finish(world, agents, tag, [], [])


@c.scenario("load: one busy agent does not slow the others")
def load_busy(world):
    agents, tag = _load_world(world, "load.busy", 3, 3)
    ctx = world.ctx
    ns, cluster = ctx.env.namespace, ctx.env.cluster
    if not _in_cluster(world):
        ctx.fail("load.busy.offline")
    busy, quiet_b, quiet_c = agents
    day = "org-load-%s" % tag
    quiet_names = []
    warm_name = ""
    try:
        warm = ctx.env.create_job(day + "-warm", ctx.engine, "noop",
                                  "load warm-up", agent=busy,
                                  wait_terminal=True)
        warm_name = ((warm or {}).get("metadata") or {}).get("name") or ""
        items = _load_job_items(day, ns, tag, lambda i: busy, 24)
        cluster.apply({"apiVersion": "v1", "kind": "List", "items": items})
        ledger = Ledger()
        for i in range(24):
            ledger.submitted_job("%s-%04d" % (day, i), "Completed", busy,
                                 "noop")
        mem_before = _load_mem(world, agents)
        deadline = time.time() + 10 * 60
        deps = _load_deps(world, agents, tag, deadline)
        deps["cluster"], deps["ledger"] = cluster, ledger
        actors = [Watcher(ledger, "watch", 7, deadline, deps),
                  Sampler(ledger, "sample", 8, deadline, deps)]
        for a in actors:
            a.start()
        time.sleep(30.0)  # the busy agent is mid-stream
        t0 = time.time()
        qb = ctx.env.create_job(day + "-quiet-b", ctx.engine, "noop",
                                "load quiet b", agent=quiet_b,
                                wait_terminal=True)
        b_wait = time.time() - t0
        quiet_names.append(((qb or {}).get("metadata") or {}).get("name")
                           or "")
        t0 = time.time()
        qc = ctx.env.create_job(day + "-quiet-c", ctx.engine, "noop",
                                "load quiet c", agent=quiet_c,
                                wait_terminal=True)
        c_wait = time.time() - t0
        quiet_names.append(((qc or {}).get("metadata") or {}).get("name")
                           or "")
        _load_drain(world, ledger, agents)
        for a in actors:
            a.stop()
        for a in actors:
            a.join(15.0)
        _load_evaluate(world, "load.busy", ledger, agents, 3, mem_before,
                       wait_limit=900.0)
        ctx.assert_eq("load.busy.quiet.b.wait.ok", b_wait <= 180.0, True)
        ctx.assert_eq("load.busy.quiet.c.wait.ok", c_wait <= 180.0, True)
    finally:
        for n in [x for x in [warm_name] + quiet_names if x]:
            _gone(ctx, "job", n, ns)
        _load_finish(world, agents, tag, [], [])


@c.scenario("load: requests over the limit are refused and the next "
            "minute works again")
def load_rate(world):
    agents, tag = _load_world(world, "load.rate", 1, 1)
    ctx = world.ctx
    ns, cluster, rest = ctx.env.namespace, ctx.env.cluster, ctx.env.rest
    hold = ctx.env.create_job("org-load-rate-%s" % tag, ctx.engine,
                              "j5_stall", "load rate hold", agent=agents[0],
                              wait_terminal=False)
    job = ((hold or {}).get("metadata") or {}).get("name") or ""
    if not _in_cluster(world):
        ctx.fail("load.rate.offline")
    try:
        tok = mesh_token(world, agents[0])
        if tok is None and not _within(world,
                                       lambda: mesh_token(world, agents[0]),
                                       timeout=120.0):
            ctx.fail("load.rate.token")
        if tok is None:
            tok = mesh_token(world, agents[0])
        hdrs = {"Authorization": "Bearer " + tok}
        url = "/api/v1/a2a/v1/messages"

        def _send(i):
            return rest.post_json(url,
                                  {"messageId": "org-load-rate-%s-%02d"
                                           % (tag, i),
                                   "text": "load", "hop": 0,
                                   "from": {"kind": "job", "name": job},
                                   "to": {"namespace": ns,
                                          "agent": agents[0],
                                          "kind": "job", "name": job}},
                                  headers=hdrs)

        codes, refused = [], None
        for i in range(40):
            code, body = _send(i)
            codes.append(code)
            if code == 429 and refused is None:
                refused = body
        ctx.assert_eq("load.rate.refused.present",
                      sum(1 for x in codes if x == 429) >= 1, True)
        if refused is None:
            ctx.fail("load.rate.refused.body")
        ctx.assert_eq("load.rate.refused.code",
                      (refused or {}).get("error"), "rate_limited")
        time.sleep(65.0)  # the documented one-minute window
        code, _b = _send(99)
        ctx.assert_eq("load.rate.next.minute", code, 200)
    finally:
        if job:
            _gone(ctx, "job", job, ns)
        for a in agents:
            _gone(ctx, "agent", a, ns)


@c.scenario("load: all of it again while faults of the parts happen in "
            "between")
def load_faults(world):
    agents, tag = _load_world(world, "load.faults", 3, 3)
    made = {"sessions": [], "crons": []}
    try:
        ledger, mem_before = _load_day(world, agents, tag, jobs=200,
                                       n_sessions=4, n_crons=5,
                                       minutes=12, faults=True,
                                       sessions=made["sessions"],
                                       crons=made["crons"])
        _load_evaluate(world, "load.faults", ledger, agents, 3,
                       mem_before)
    finally:
        _load_finish(world, agents, tag, made["sessions"], made["crons"])
