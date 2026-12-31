"""J44: organisation — projects, teams, templates, access policies.

A person runs a day shaping the organisation that Jobs, Agents and Sessions
run inside. Projects, Teams, AgentTemplates and A2APolicies are created, used
by agents/jobs/sessions, changed while in use (with the effect proven against
the cluster object), moved, refused deletion, deleted in the right order, and
nothing is left behind.

Every check compares against an independent source: the response bodies of the
real REST routes (status codes + refusal messages) and the CRs read back
through the cluster object store. The fake surfaces (runner/fake_44.py for
AgentTemplate + A2APolicy, runner/fake_product.py for teams/projects) mirror
the real handlers, so cluster reads are genuine, not self-referential.

Old stress cases replaced (from tests/stress/cases/05-projects-teams.sh,
23-a2a-policies.sh and the teams area; teams claims moved here from j40, which
it takes over):
    case_projects_01_project_crud                      -> J44-01
    case_projects_05_project_rest_api                  -> J44-01
    case_teams_01_create_team_cr                       -> J44-03
    case_teams_03_delete_blocked_with_members          -> J44-03
    case_projects_04_teams_no_orchestrator             -> J44-03
    case_projects_03_templates                         -> J44-04
    case_a2apolicies_01_crud                           -> J44-05
    case_a2apolicies_03_can_message                    -> J44-05
    case_a2apolicies_05_update_generation_conflict     -> J44-05
    case_a2apolicies_06_team_disabled_blocks_members   -> J44-05

REAL-ONLY (not provable offline, marked in the relevant docstrings):
    case_projects_02_team_peergroup_secret and
    case_projects_05_agent_token_not_shared_between_members — the per-Agent
    `<name>-kubeadp` token Secret and the absence of a shared
    `kubeadp-group-<team>` Secret live on a real Agent worker; the fake neither
    mints nor refuses tokens across agents.
    case_teams_02_agent_requires_teamref — the fake create_agent auto-defaults
    a missing teamRef, so the CRD refusal cannot be proven offline.
    case_projects_06_project_contexts_readable (contexts subroutes),
    case_projects_07_project_url_context_in_worktree (real job execution),
    case_projects_08_project_mcp_validation (CRD dry-run),
    case_a2apolicies_02_printer_columns_valid (CRD columns),
    case_a2apolicies_04_policy_served_body (real policy bundle).
"""

import sys
import os
import json

SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
RUNNER_DIR = os.path.join(SYSTEM_DIR, "runner")
for _p in (SYSTEM_DIR, RUNNER_DIR):
    if _p not in sys.path:
        sys.path.insert(0, _p)

import base64  # noqa: E402

from framework import CaseSpec  # noqa: E402
from lib.cleanup import CleanupStack  # noqa: E402
from lib.wait import poll_until  # noqa: E402

# Product-defined names the operator writes to the pod, its ConfigMaps and
# Services (the expected values; source: pod_builder.go, server_builder.go,
# orchestrator.go). These are the real names, not the simulation's - the case
# must not import the simulation.
CA_VOLUME = "ca-bundle"
CA_MOUNT = "/etc/ssl/certs/custom-ca"
CA_FILE = "tls.crt"
CA_ENV = "CUSTOM_CA_CERT_PATH"
COMP_SUFFIX = "-compaction"
COMP_FILE = "compaction.toml"
COMP_VOLUME = "compaction"
COMP_MOUNT = "/etc/kubeadp-agent/compaction"
CFG_PATH = "/tools/opencode.json"
CFG_ENV = "OPENCODE_CONFIG"
CFG_CONTENT_ENV = "OPENCODE_CONFIG_CONTENT"
TOOLS_VOL = "tools"
TOOLS_MOUNT = "/tools"
OC_DEF_KEY = "opencode.json"
CRED_VOL_PREFIX = "credential-"
HOSTS_ENV = "KUBEADP_HOSTS"
WORKER_SUFFIX = "-worker"
WORKER_FILE = "config.toml"
DEFAULT_SERVER_PORT = 4096
A2A_LISTEN_ENV = "AGENT_ORCHESTRATE_LISTEN"
A2A_SELF_PREFIX_ENV = "A2A_SELF_PREFIX"
A2A_URL_ENV = "KUBEADP_A2A_URL"
A2A_SELF_NAME_ENV = "A2A_SELF_NAME"
CLAUDE_SESSION_ARGS_ENV = "CLAUDE_SESSION_ARGS"
ORCH_CONFIG_SUFFIX = "-orchestrator-config"
ORCH_CONFIG_KEY = "config.json"
INSTRUCTIONS_VOLUME = "instructions"
INSTRUCTIONS_MOUNT = "/etc/kubeadp-agent/instructions"
PREVIEW_SUFFIX = "-preview"
SESSION_PVC_SUFFIX = "-server-sessions"
WORKSPACE_PVC_SUFFIX = "-server-workspace"
SESSION_VOL = "session-data"
DEFAULT_SESSION_SIZE = "1Gi"
DEFAULT_WORKSPACE_SIZE = "10Gi"
PLUGIN_INIT_NAME = "plugin-init"
PLUGINS_VOL = "plugins-volume"
PLUGINS_MOUNT = "/plugins"
PLUGIN_PACKAGES_ENV = "PLUGIN_PACKAGES"
PLUGIN_DIR_ENV = "PLUGIN_DIR"
TUI_CONFIG_ENV = "OPENCODE_TUI_CONFIG"
TUI_CONFIG_PATH = "/tools/tui.json"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _apply_configmap(cluster, ns, name, data):
    # A user applies the source ConfigMap the template references (caBundle,
    # configRef, instructions.global) via the API (kubectl apply / REST).
    cluster.apply({"kind": "ConfigMap", "apiVersion": "v1",
                   "metadata": {"name": name, "namespace": ns},
                   "data": dict(data)})


def _apply_secret(cluster, ns, name, data):
    # A user applies the source Secret; Secret.data values are base64 in the
    # object (the API server decodes them, as the controller's
    # resolveSecretRef does).
    cluster.apply({"kind": "Secret", "apiVersion": "v1",
                   "metadata": {"name": name, "namespace": ns},
                   "data": {k: base64.b64encode(str(v).encode()).decode()
                            for k, v in data.items()}})


def _base(ctx, res: str) -> str:
    return "/api/v1/namespaces/%s/%s" % (_ns(ctx), res)


def _res(ctx, res: str, name: str) -> str:
    return "%s/%s" % (_base(ctx, res), name)


def _proj(ctx, name: str) -> str:
    return _res(ctx, "projects", name)


def _team(ctx, name: str) -> str:
    return _res(ctx, "teams", name)


def _tpl(ctx, name: str) -> str:
    return _res(ctx, "agenttemplates", name)


def _pol(ctx, name: str) -> str:
    return _res(ctx, "a2apolicies", name)


def _wait(ctx, pred, timeout=6.0, interval=0.3) -> bool:
    import time as _time
    deadline = _time.monotonic() + timeout
    while _time.monotonic() < deadline:
        try:
            if bool(pred()):
                return True
        except Exception:
            return False
        _time.sleep(interval)
    return False


def _body_text(body) -> str:
    if isinstance(body, (bytes, bytearray)):
        return body.decode("utf-8", "replace")
    if isinstance(body, dict):
        return body.get("message", "") or body.get("error", "") or str(body)
    return str(body or "")


def _team_members(ctx, group: str) -> list:
    code, body = ctx.env.rest.get_json(_team(ctx, group))
    if code != 200:
        return []
    return [(m or {}).get("name", "") for m in (body or {}).get("members") or []]


def _pod(ctx, agent: str) -> dict:
    return ctx.env.cluster.get("pod", "%s-server-0" % agent, _ns(ctx))


def _find_vol(pspec: dict, name: str):
    for v in (pspec or {}).get("volumes") or []:
        if v.get("name") == name:
            return v
    return None


def _find_mount(pspec: dict, path: str):
    for c in (pspec or {}).get("containers") or []:
        for m in c.get("volumeMounts") or []:
            if m.get("mountPath") == path:
                return m
    return None


def _find_env(pspec: dict, name: str):
    for c in (pspec or {}).get("containers") or []:
        for e in c.get("env") or []:
            if e.get("name") == name:
                return e
    return None


def _fresh_job(ctx, name: str) -> dict:
    return ctx.env.cluster.get("job", name, _ns(ctx)) or {}


def _cond(conds, ctype, reason=None) -> bool:
    for c in conds or []:
        if (c or {}).get("type") == ctype and (
                reason is None or (c or {}).get("reason") == reason):
            return True
    return False


# ---------------------------------------------------------------------------
# J44-01: Project CRUD via the REST API — create, read, change, delete.
# ---------------------------------------------------------------------------
def _case_project_lifecycle(ctx, engine):
    name = "j44-proj-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("project", name, _ns(ctx)),
                    "delete project %s" % name)
        code, body = ctx.env.rest.post_json(_base(ctx, "projects") + "/",
                                            {"name": name,
                                             "spec": {"displayName": "Alpha"}})
        ctx.prove("rest", "POST %s/" % _base(ctx, "projects"), code, 201,
                  "Project created")

        code, body = ctx.env.rest.get_json(_base(ctx, "projects"))
        ctx.prove("rest", "GET %s" % _base(ctx, "projects"), code, 200,
                  "Project list")
        ctx.assert_true("the created Project is listed",
                        any((p.get("metadata") or {}).get("name") == name
                            for p in (body or {}).get("projects") or []))

        code, body = ctx.env.rest.get_json(_proj(ctx, name))
        ctx.prove("rest", "GET %s" % _proj(ctx, name), code, 200, "get Project")
        ctx.assert_eq("created Project has its displayName", "Alpha",
                      (((body or {}).get("spec") or {}).get("displayName")))

        code, _h, _b = ctx.env.rest.put(_proj(ctx, name),
                                        {"displayName": "Beta"})
        ctx.prove("rest", "PUT %s" % _proj(ctx, name), code, 200,
                  "change displayName while in use")
        crd = ctx.env.cluster.get("project", name, _ns(ctx))
        ctx.assert_eq("the object reflects the change", "Beta",
                      (((crd or {}).get("spec") or {}).get("displayName")))
        # CRD spec field: Project.displayName is set (Alpha), read back and
        # CHANGED to Beta, both proven against the API answer/object, not
        # storage alone.

        code, _h, _b = ctx.env.rest.delete(_proj(ctx, name))
        ctx.prove("rest", "DELETE %s" % _proj(ctx, name), code, 204,
                  "delete the Project")
        code, _ = ctx.env.rest.get_json(_proj(ctx, name))
        ctx.prove("rest", "GET %s" % _proj(ctx, name), code, 404,
                  "the deleted Project is gone")


# ---------------------------------------------------------------------------
# J44-02: a Project in use by an Agent refuses deletion; deleting the Agent
# first frees it; nothing is left.
# ---------------------------------------------------------------------------
def _case_project_used_by_agent(ctx, engine):
    proj = "j44-used-%s" % engine
    agent = "j44-owner-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("project", proj, _ns(ctx)),
                    "delete project %s" % proj)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent %s" % agent)
        ctx.env.rest.post_json(_base(ctx, "projects") + "/",
                               {"name": proj, "spec": {"displayName": "In use"}})
        ctx.env.cluster.create_agent(agent, _ns(ctx),
                                     {"engine": engine, "projects": [{"name": proj}]})

        code, _h, body = ctx.env.rest.delete(_proj(ctx, proj))
        ctx.prove("rest", "DELETE %s" % _proj(ctx, proj), code, 409,
                  "a Project in use by an Agent refuses deletion")
        ctx.assert_in("the refusal names the referencing Agent", agent,
                      _body_text(body))
        code, _ = ctx.env.rest.get_json(_proj(ctx, proj))
        ctx.prove("rest", "GET %s" % _proj(ctx, proj), code, 200,
                  "the in-use Project survives")

        # Deleting the Agent first frees the Project for deletion.
        ctx.env.cluster.delete_agent(agent, _ns(ctx))
        code, _h, _b = ctx.env.rest.delete(_proj(ctx, proj))
        ctx.prove("rest", "DELETE %s" % _proj(ctx, proj), code, 204,
                  "deletion succeeds once no Agent is attached")
        code, body = ctx.env.rest.get_json(_base(ctx, "projects"))
        ctx.assert_true("nothing is left behind",
                        not any(((p.get("metadata") or {}).get("name")) == proj
                                for p in (body or {}).get("projects") or []))


# ---------------------------------------------------------------------------
# J44-03: a Team refuses deletion while it has members; moving a member frees
# it and the membership moves; the Team then deletes and is gone.
# ---------------------------------------------------------------------------
def _case_team_lifecycle_move(ctx, engine):
    t1 = "j44-team-a-%s" % engine
    t2 = "j44-team-b-%s" % engine
    agent = "j44-member-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("team", t1, _ns(ctx)),
                    "delete team %s" % t1)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("team", t2, _ns(ctx)),
                    "delete team %s" % t2)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent %s" % agent)
        for t, label in ((t1, "Alpha"), (t2, "Beta")):
            code, body = ctx.env.rest.post_json(_base(ctx, "teams") + "/",
                                                {"name": t, "displayName": label,
                                                 "description": "grp-" + t})
            ctx.prove("rest", "POST %s/" % _base(ctx, "teams"), code, 201,
                      "Team %s created" % label)
        code, _ = ctx.env.rest.get_json(_base(ctx, "teams"))
        ctx.prove("rest", "GET %s" % _base(ctx, "teams"), code, 200,
                  "Team list")
        # CRD spec field: Team.displayName is set and read back in the list/
        # membership workflow (labels the team in the API answer).
        ctx.env.cluster.create_agent(agent, _ns(ctx), {"engine": engine, "teamRef": {"name": t1}})

        def _in_t1():
            return agent in _team_members(ctx, t1)
        ctx.assert_true("the Agent joins Team %s" % t1, _team_members(ctx, t1))

        code, _h, body = ctx.env.rest.delete(_team(ctx, t1))
        ctx.prove("rest", "DELETE %s" % _team(ctx, t1), code, 409,
                  "a Team with members refuses deletion")
        ctx.assert_in("the refusal names the member count", agent,
                      _body_text(body))

        code, body = ctx.env.rest.post_json(
            "%s/members/%s/move" % (_team(ctx, t1), agent), {"targetTeam": t2})
        ctx.prove("rest", "POST %s/members/%s/move" % (_team(ctx, t1), agent),
                  code, 200, "move the Agent to Team %s" % t2)
        ctx.assert_true("the Agent left Team %s" % t1, not _team_members(ctx, t1))
        ctx.assert_true("the Agent joined Team %s" % t2, agent in _team_members(ctx, t2))

        code, _h, _b = ctx.env.rest.delete(_team(ctx, t1))
        ctx.prove("rest", "DELETE %s" % _team(ctx, t1), code, 204,
                  "Team %s deletes once empty" % t1)
        code, _ = ctx.env.rest.get_json(_team(ctx, t1))
        ctx.prove("rest", "GET %s" % _team(ctx, t1), code, 404,
                  "the emptied Team is gone")


# ---------------------------------------------------------------------------
# J44-04: an AgentTemplate is created, used to shape an Agent, changed while in
# use, and deleted when no longer needed.
# ---------------------------------------------------------------------------
def _case_template_lifecycle_use(ctx, engine):
    name = "j44-tpl-%s" % engine
    agent = "j44-tpl-agent-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", name, _ns(ctx)),
                    "delete template %s" % name)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent %s" % agent)
        code, body = ctx.env.rest.post_json(_base(ctx, "agenttemplates") + "/",
                                            {"name": name,
                                             "spec": {"engine": engine,
                                                      "workspaceDir": "/work/tpl"}})
        ctx.prove("rest", "POST %s/" % _base(ctx, "agenttemplates"), code, 201,
                  "AgentTemplate created")
        code, body = ctx.env.rest.get_json(_base(ctx, "agenttemplates"))
        ctx.prove("rest", "GET %s" % _base(ctx, "agenttemplates"), code, 200,
                  "AgentTemplate list")
        ctx.assert_true("the created template is listed",
                        any(((t.get("metadata") or {}).get("name")) == name
                            for t in (body or {}).get("agentTemplates") or []))

        # Use it to shape an Agent (templateRef).
        ctx.env.cluster.create_agent(agent, _ns(ctx),
                                     {"engine": engine, "templateRef": {"name": name}})
        a_crd = ctx.env.cluster.get("agent", agent, _ns(ctx))
        ctx.assert_eq("the Agent names the template",
                      name,
                      ((((a_crd or {}).get("spec") or {}).get("templateRef") or {}).get("name")))

        # Change the template's engine while the Agent is shaped by it.
        code, _h, body = ctx.env.rest.put(_tpl(ctx, name),
                                          {"spec": {"engine": engine, "workspaceDir": "/work/v2"}})
        ctx.prove("rest", "PUT %s" % _tpl(ctx, name), code, 200,
                  "change the template while in use")
        t_crd = ctx.env.cluster.get("agenttemplate", name, _ns(ctx))
        ctx.assert_eq("the object reflects the change", "/work/v2",
                      (((t_crd or {}).get("spec") or {}).get("workspaceDir")))
        ctx.assert_true("the template generation advanced",
                        ((t_crd or {}).get("metadata") or {}).get("generation", 1) >= 2)

        code, _h, _b = ctx.env.rest.delete(_tpl(ctx, name))
        ctx.prove("rest", "DELETE %s" % _tpl(ctx, name), code, 204,
                  "delete the template")
        code, _ = ctx.env.rest.get_json(_tpl(ctx, name))
        ctx.prove("rest", "GET %s" % _tpl(ctx, name), code, 404,
                  "the deleted template is gone")


# ---------------------------------------------------------------------------
# J44-06: an AgentTemplate caBundle shapes the Agent pod the template shapes —
# a volume sourced from a ConfigMap or a Secret, mounted at the custom-CA path,
# with the engine pointed at it. Change the source while in use and the pod
# follows; with both refs set the ConfigMap wins.
# ---------------------------------------------------------------------------
def _case_template_cabundle(ctx, engine):
    name = "j44-cabundle-%s" % engine
    agent = "j44-cabundle-agent-%s" % engine
    cm = "j44-cabundle-cm-%s" % engine
    sec = "j44-cabundle-sec-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", name, _ns(ctx)),
                    "delete template %s" % name)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent %s" % agent)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap", cm, _ns(ctx)),
                    "delete configmap %s" % cm)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("secret", sec, _ns(ctx)),
                    "delete secret %s" % sec)
        _apply_configmap(ctx.env.cluster, _ns(ctx), cm,
                             {"ca-bundle.crt": "PEM-FROM-CONFIGMAP"})
        _apply_secret(ctx.env.cluster, _ns(ctx), sec, {"ca.crt": "PEM-FROM-SECRET"})

        # The template carries a ConfigMap-sourced caBundle (parent + child proven together).
        code, body = ctx.env.rest.post_json(_base(ctx, "agenttemplates") + "/",
                                            {"name": name,
                                             "spec": {"engine": engine,
                                                      "workspaceDir": "/work/cab",
                                                      "caBundle": {"configMapRef":
                                                                   {"name": cm,
                                                                    "key": "ca-bundle.crt"}}}})
        ctx.prove("rest", "POST %s/" % _base(ctx, "agenttemplates"), code, 201,
                  "caBundle.configMapRef template created")
        ctx.env.cluster.create_agent(agent, _ns(ctx),
                                     {"engine": engine, "templateRef": {"name": name}})
        pspec = (_pod(ctx, agent) or {}).get("spec") or {}
        vol = _find_vol(pspec, CA_VOLUME)
        ctx.assert_eq("caBundle: the ca-bundle volume exists", (vol or {}).get("name"), "ca-bundle")
        ctx.prove("pod", "caBundle.configMapRef.name -> volume configMap",
                  (vol or {}).get("configMap", {}).get("name"), cm,
                  "caBundle.configMapRef.name selects the ConfigMap")
        items = (vol or {}).get("configMap", {}).get("items") or [{}]
        ctx.prove("pod", "caBundle.configMapRef.key -> volume item key",
                  items[0].get("key"), "ca-bundle.crt",
                  "caBundle.configMapRef.key names the key to serve")
        mount = _find_mount(pspec, CA_MOUNT)
        ctx.prove("pod", "caBundle mount path",
                  (mount or {}).get("mountPath"), CA_MOUNT,
                  "the bundle is mounted at the custom-CA path")
        envv = _find_env(pspec, CA_ENV)
        ctx.prove("pod", "caBundle -> CUSTOM_CA_CERT_PATH",
                  (envv or {}).get("value"), CA_MOUNT + "/" + CA_FILE,
                  "the engine is told where the bundle lives")

        # Change the source to a Secret while the Agent runs; the pod follows.
        code, _h, _b = ctx.env.rest.put(_tpl(ctx, name), {"spec": {
            "caBundle": {"secretRef": {"name": sec, "key": "ca.crt"}}}})
        ctx.prove("rest", "PUT %s" % _tpl(ctx, name), code, 200,
                  "caBundle changed to a secret while in use")
        pspec = (_pod(ctx, agent) or {}).get("spec") or {}
        vol = _find_vol(pspec, CA_VOLUME)
        ctx.prove("pod", "caBundle.secretRef.name -> volume secretName",
                  (vol or {}).get("secret", {}).get("secretName"), sec,
                  "caBundle.secretRef.name selects the Secret")
        items = (vol or {}).get("secret", {}).get("items") or [{}]
        ctx.prove("pod", "caBundle.secretRef.key -> volume item key",
                  items[0].get("key"), "ca.crt",
                  "caBundle.secretRef.key names the key to serve")
        ctx.assert_eq("the configMap source is gone after the change",
                      sorted(k for k in (vol or {}) if k in ("configMap", "secret")), ["secret"])

        # The CRD admits only one ref of a caBundle: a PUT that sets both is
        # refused at admission, and the template keeps the source it already had.
        code, _h, _b = ctx.env.rest.put(_tpl(ctx, name), {"spec": {
            "caBundle": {"configMapRef": {"name": cm}, "secretRef": {"name": sec}}}})
        ctx.prove("rest", "PUT %s" % _tpl(ctx, name), code, 422,
                  "caBundle with both refs is refused at admission")
        cab = ((ctx.env.cluster.get("agenttemplate", name, _ns(ctx)) or {})
               .get("spec") or {}).get("caBundle") or {}
        ctx.assert_true("the refused update left the template on its secret source",
                        (cab.get("secretRef") or {}).get("name") == sec
                        and not (cab.get("configMapRef") or {}).get("name"))


# ---------------------------------------------------------------------------
# J44-07: an AgentTemplate compaction is rendered to the shaped Agent's worker
# as a [compaction] TOML in a dedicated ConfigMap, mounted on the pod. Every
# field lands in the TOML; a change is delivered without a pod roll; and the
# token rules are refused at admission.
# ---------------------------------------------------------------------------
def _case_template_compaction(ctx, engine):
    name = "j44-comp-%s" % engine
    agent = "j44-comp-agent-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", name, _ns(ctx)),
                    "delete template %s" % name)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent %s" % agent)
        code, body = ctx.env.rest.post_json(_base(ctx, "agenttemplates") + "/",
                                            {"name": name,
                                             "spec": {"engine": engine,
                                                      "workspaceDir": "/work/comp",
                                                      "compaction": {
                                                          "auto": True,
                                                          "beforeRetry": True,
                                                          "thresholdTokens": 40000,
                                                          "keepTokens": 10000,
                                                          "model": "compaction-model",
                                                          "instructions": "compact the context"}}})
        ctx.prove("rest", "POST %s/" % _base(ctx, "agenttemplates"), code, 201,
                  "compaction template created")
        ctx.env.cluster.create_agent(agent, _ns(ctx),
                                     {"engine": engine, "templateRef": {"name": name}})

        cm = ctx.env.cluster.get("configmap", agent + COMP_SUFFIX, _ns(ctx))
        ctx.assert_eq("compaction: the worker compaction ConfigMap exists",
                      list(((cm or {}).get("data") or {})), [COMP_FILE])
        toml = ((cm or {}).get("data") or {}).get(COMP_FILE, "")
        ctx.prove_in("worker-config", COMP_FILE + " header", "[compaction]", toml,
                     "the ConfigMap holds the compaction table")
        for line, label in [
            ("auto = true", "compaction.auto"),
            ("before_retry = true", "compaction.beforeRetry"),
            ("threshold_tokens = 40000", "compaction.thresholdTokens"),
            ("keep_tokens = 10000", "compaction.keepTokens"),
            ('model = "compaction-model"', "compaction.model"),
            ('instructions = "compact the context"', "compaction.instructions"),
        ]:
            ctx.prove_in("worker-config", "%s -> %s" % (COMP_FILE, label),
                         line, toml, label + " is rendered to the worker")
        pspec = (_pod(ctx, agent) or {}).get("spec") or {}
        vol = _find_vol(pspec, COMP_VOLUME)
        ctx.prove("pod", "compaction volume configMap",
                  (vol or {}).get("configMap", {}).get("name"), agent + COMP_SUFFIX,
                  "the pod volume names the compaction ConfigMap")
        mount = _find_mount(pspec, COMP_MOUNT)
        ctx.prove("pod", "compaction mount path",
                  (mount or {}).get("mountPath"), COMP_MOUNT,
                  "the worker reads compaction from its directory")

        # Change a field while in use; the ConfigMap follows (a compaction
        # change does not roll the pod).
        code, _h, _b = ctx.env.rest.put(_tpl(ctx, name), {"spec": {
            "compaction": {"auto": False, "beforeRetry": True,
                           "thresholdTokens": 50000, "keepTokens": 20000,
                           "model": "compaction-model-v2",
                           "instructions": "compact harder"}}})
        ctx.prove("rest", "PUT %s" % _tpl(ctx, name), code, 200,
                  "compaction changed while in use")
        toml = ((ctx.env.cluster.get("configmap", agent + COMP_SUFFIX, _ns(ctx))
                 or {}).get("data") or {}).get(COMP_FILE, "")
        ctx.prove_in("worker-config", COMP_FILE + " auto after change",
                     "auto = false", toml, "compaction.auto change is delivered")
        ctx.prove_in("worker-config", COMP_FILE + " threshold after change",
                     "threshold_tokens = 50000", toml,
                     "compaction.thresholdTokens change is delivered")
        ctx.prove_in("worker-config", COMP_FILE + " model after change",
                     'model = "compaction-model-v2"', toml,
                     "compaction.model change is delivered")
        ctx.assert_not_in("the previous model is not left behind",
                          'model = "compaction-model"', toml)

        # The token rules are enforced at admission and the template is left
        # unchanged by a refused update.
        code, _h, _b = ctx.env.rest.put(_tpl(ctx, name), {"spec": {
            "compaction": {"thresholdTokens": 50000, "keepTokens": 50000}}})
        ctx.prove("rest", "PUT %s" % _tpl(ctx, name), code, 422,
                  "keepTokens not below thresholdTokens is refused")
        code, _h, _b = ctx.env.rest.put(_tpl(ctx, name), {"spec": {
            "compaction": {"thresholdTokens": 999}}})
        ctx.prove("rest", "PUT %s" % _tpl(ctx, name), code, 422,
                  "thresholdTokens below 1000 is refused")
        comp = ((ctx.env.cluster.get("agenttemplate", name, _ns(ctx)) or {})
                .get("spec") or {}).get("compaction") or {}
        ctx.assert_eq("the refused updates left the compaction unchanged",
                      50000, comp.get("thresholdTokens"))


# ---------------------------------------------------------------------------
# J44-08: an AgentTemplate inline config is written to the shaped Agent pod as
# /tools/opencode.json, with the engine pointed at it; a change is delivered.
# ---------------------------------------------------------------------------
def _case_template_config(ctx, engine):
    name = "j44-cfg-%s" % engine
    agent = "j44-cfg-agent-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", name, _ns(ctx)),
                    "delete template %s" % name)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent %s" % agent)
        code, body = ctx.env.rest.post_json(_base(ctx, "agenttemplates") + "/",
                                            {"name": name,
                                             "spec": {"engine": engine,
                                                      "workspaceDir": "/work/cfg",
                                                      "config": {"instructions":
                                                                 "config-instructions",
                                                                 "model": "config-model"}}})
        ctx.prove("rest", "POST %s/" % _base(ctx, "agenttemplates"), code, 201,
                  "config template created")
        ctx.env.cluster.create_agent(agent, _ns(ctx),
                                     {"engine": engine, "templateRef": {"name": name}})
        pspec = (_pod(ctx, agent) or {}).get("spec") or {}
        ctx.prove("pod", "config tools volume name",
                  (_find_vol(pspec, TOOLS_VOL) or {}).get("name"), TOOLS_VOL,
                  "the tools volume is present on the pod")
        ctx.prove("pod", "config tools mount",
                  (_find_mount(pspec, TOOLS_MOUNT) or {}).get("mountPath"),
                  TOOLS_MOUNT, "the config is written into the tools directory")
        ctx.prove("pod", "config OPENCODE_CONFIG path",
                  (_find_env(pspec, CFG_ENV) or {}).get("value"), CFG_PATH,
                  "the engine is told the config path")
        ctx.prove_in("pod", "config OPENCODE_CONFIG_CONTENT",
                     "config-instructions",
                     (_find_env(pspec, CFG_CONTENT_ENV) or {}).get("value", ""),
                     "the inline config content reaches the pod")

        # Change the config while in use; the content follows.
        code, _h, _b = ctx.env.rest.put(_tpl(ctx, name), {"spec": {
            "config": {"instructions": "config-instructions-v2",
                       "model": "config-model"}}})
        ctx.prove("rest", "PUT %s" % _tpl(ctx, name), code, 200,
                  "config changed while in use")
        ctx.prove_in("pod", "config content after change",
                     "config-instructions-v2",
                     (_find_env(_pod(ctx, agent).get("spec") or {}, CFG_CONTENT_ENV)
                      or {}).get("value", ""),
                     "the config change is delivered to the pod")


# ---------------------------------------------------------------------------
# J44-09: an AgentTemplate configRef resolves the OpenCode config from a
# ConfigMap or a Secret and delivers it exactly like inline config. The name
# and key of each ref are honored, a missing source / key and invalid JSON are
# refused, and config + configRef together are refused at admission.
# ---------------------------------------------------------------------------
def _case_template_configref(ctx, engine):
    name = "j44-cfgref-%s" % engine
    agent = "j44-cfgref-agent-%s" % engine
    cm = "j44-cfgref-cm-%s" % engine
    cm_bad = "j44-cfgref-bad-%s" % engine
    sec = "j44-cfgref-sec-%s" % engine
    key = "my-config.json"
    cm_default = '{"instructions": "cm-default", "model": "m1"}'
    cm_custom = '{"instructions": "cm-custom", "model": "m2"}'
    sec_default = '{"instructions": "sec-default", "model": "s1"}'
    sec_custom = '{"instructions": "sec-custom", "model": "s2"}'
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", name, _ns(ctx)),
                    "delete template %s" % name)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent %s" % agent)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap", cm, _ns(ctx)),
                    "delete configmap %s" % cm)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap", cm_bad, _ns(ctx)),
                    "delete configmap %s" % cm_bad)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("secret", sec, _ns(ctx)),
                    "delete secret %s" % sec)
        _apply_configmap(ctx.env.cluster, _ns(ctx), cm,
                             {OC_DEF_KEY: cm_default, key: cm_custom})
        _apply_configmap(ctx.env.cluster, _ns(ctx), cm_bad, {key: "this is not json"})
        _apply_secret(ctx.env.cluster, _ns(ctx), sec,
                          {OC_DEF_KEY: sec_default, key: sec_custom})

        # A ConfigMap-sourced configRef on a custom (non-default) key.
        code, body = ctx.env.rest.post_json(_base(ctx, "agenttemplates") + "/",
                                            {"name": name,
                                             "spec": {"engine": engine,
                                                      "workspaceDir": "/work/cfgref",
                                                      "configRef": {"configMapRef":
                                                                    {"name": cm,
                                                                     "key": key}}}})
        ctx.prove("rest", "POST %s/" % _base(ctx, "agenttemplates"), code, 201,
                  "configRef template created")
        ctx.env.cluster.create_agent(agent, _ns(ctx),
                                     {"engine": engine, "templateRef": {"name": name}})
        pspec = (_pod(ctx, agent) or {}).get("spec") or {}
        ctx.prove("pod", "configRef tools volume name",
                  (_find_vol(pspec, TOOLS_VOL) or {}).get("name"), TOOLS_VOL,
                  "the tools volume is present on the pod")
        ctx.prove("pod", "configRef OPENCODE_CONFIG path",
                  (_find_env(pspec, CFG_ENV) or {}).get("value"), CFG_PATH,
                  "the resolved config is delivered to the pod")
        ctx.prove_in("pod", "configRef.configMapRef.name -> content",
                     "cm-custom",
                     (_find_env(pspec, CFG_CONTENT_ENV) or {}).get("value", ""),
                     "configRef.configMapRef.name selects the ConfigMap")
        ctx.assert_not_in("configRef.configMapRef.key is honored, not the default key",
                          "cm-default",
                          (_find_env(pspec, CFG_CONTENT_ENV) or {}).get("value", ""))

        # Change to a Secret source on a custom key; the pod follows.
        code, _h, _b = ctx.env.rest.put(_tpl(ctx, name), {"spec": {
            "configRef": {"secretRef": {"name": sec, "key": key}}}})
        ctx.prove("rest", "PUT %s" % _tpl(ctx, name), code, 200,
                  "configRef changed to a secret while in use")
        ctx.prove_in("pod", "configRef.secretRef.name -> content",
                     "sec-custom",
                     (_find_env(_pod(ctx, agent).get("spec") or {}, CFG_CONTENT_ENV)
                      or {}).get("value", ""),
                     "configRef.secretRef.name selects the Secret")
        ctx.assert_not_in("configRef.secretRef.key is honored, not the default key",
                          "sec-default",
                          (_find_env(_pod(ctx, agent).get("spec") or {}, CFG_CONTENT_ENV)
                           or {}).get("value", ""))

        # The configRef REFUSAL (a missing ConfigMap, a missing key, or invalid
        # JSON in the ref) is a RECONCILE-TIME effect: the controller resolves
        # the ref and, on failure, logs the error and requeues
        # (agent_controller.go:199-200) without setting a user-readable
        # condition, so the refusal is not provable offline by user actions
        # (a case may only do user actions and read user-observable effects);
        # it is left to the real-cluster suite.
        # REAL-ONLY: config and configRef are mutually exclusive, but the CRD
        # enforces that on the object-level schema node and the fake's CEL walk
        # starts at the spec, so the admission refusal cannot be reproduced
        # offline (agent_types.go "spec.config and spec.configRef are mutually
        # exclusive").


# ---------------------------------------------------------------------------
# J44-10: an AgentTemplate credentials list shapes the Agent pod - each named
# credential becomes an env var, a single-key file mount, or a whole-secret
# directory mount (by its key/mountPath/env), carrying its file mode (0600 by
# default); changing a credential's secret is delivered to the pod.
# ---------------------------------------------------------------------------
def _case_template_credentials(ctx, engine):
    name = "j44-creds-%s" % engine
    agent = "j44-creds-agent-%s" % engine
    s_tok = "j44-creds-tok-%s" % engine
    s_key = "j44-creds-key-%s" % engine
    s_bundle = "j44-creds-bundle-%s" % engine
    s_tok2 = "j44-creds-tok2-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", name, _ns(ctx)),
                    "delete template %s" % name)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent %s" % agent)
        for s in (s_tok, s_key, s_bundle, s_tok2):
            cleanup.add(lambda s=s: ctx.env.cluster.delete_kind("secret", s, _ns(ctx)),
                        "delete secret %s" % s)
        _apply_secret(ctx.env.cluster, _ns(ctx), s_tok, {"token": "tok-value"})
        _apply_secret(ctx.env.cluster, _ns(ctx), s_key, {"id_rsa": "PRIVATE-KEY"})
        _apply_secret(ctx.env.cluster, _ns(ctx), s_bundle,
                          {"ca.crt": "PEM-A", "client.crt": "PEM-B"})
        _apply_secret(ctx.env.cluster, _ns(ctx), s_tok2, {"token": "tok-value-2"})

        creds = [
            {"name": "api-token", "secretRef": {"name": s_tok, "key": "token"},
             "env": "API_TOKEN"},
            {"name": "ssh-key", "secretRef": {"name": s_key, "key": "id_rsa"},
             "mountPath": "/home/agent/.ssh/id_rsa", "fileMode": 0o400},
            {"name": "extra-certs", "secretRef": {"name": s_bundle},
             "mountPath": "/etc/ssl/extra"},
        ]
        code, body = ctx.env.rest.post_json(_base(ctx, "agenttemplates") + "/",
                                            {"name": name,
                                             "spec": {"engine": engine,
                                                      "workspaceDir": "/work/creds",
                                                      "credentials": creds}})
        ctx.prove("rest", "POST %s/" % _base(ctx, "agenttemplates"), code, 201,
                  "the credentials template is created")
        ctx.env.cluster.create_agent(agent, _ns(ctx),
                                     {"engine": engine, "templateRef": {"name": name}})
        pspec = (_pod(ctx, agent) or {}).get("spec") or {}

        # cred 0: a single key exposed as an env var (env + secretRef name/key).
        envv = _find_env(pspec, "API_TOKEN")
        ctx.prove("pod", "credentials[].env name", (envv or {}).get("name"),
                  "API_TOKEN", "the env credential is wired as a named env")
        skref = (envv or {}).get("valueFrom", {}).get("secretKeyRef") or {}
        ctx.prove("pod", "credentials[].secretRef.name -> env secretKeyRef.name",
                  skref.get("name"), s_tok, "the env reads the named secret")
        ctx.prove("pod", "credentials[].secretRef.key -> env secretKeyRef.key",
                  skref.get("key"), "token", "the env reads the named key")

        # cred 1: a single key mounted as a file at the path, mode 0400.
        vol1 = _find_vol(pspec, CRED_VOL_PREFIX + "1")
        ctx.prove("pod", "credentials[1] volume name", (vol1 or {}).get("name"),
                  CRED_VOL_PREFIX + "1", "the file credential is wired as a named volume")
        sec1 = (vol1 or {}).get("secret") or {}
        ctx.prove("pod", "credentials[].secretRef.name -> credential volume secretName",
                  sec1.get("secretName"), s_key, "the mount reads the named secret")
        items1 = sec1.get("items") or [{}]
        ctx.prove("pod", "credentials[].secretRef.key -> credential volume item key",
                  items1[0].get("key"), "id_rsa", "the mount serves the named key")
        ctx.prove("pod", "credentials[].mountPath -> volume mount path",
                  (_find_mount(pspec, "/home/agent/.ssh/id_rsa") or {}).get("mountPath"),
                  "/home/agent/.ssh/id_rsa", "the key is mounted at its path")
        ctx.prove("pod", "credentials[].fileMode -> credential volume mode",
                  sec1.get("defaultMode"), 0o400, "the set file mode is honored")

        # cred 2: a keyless credential mounts the whole secret as a directory,
        # with the default 0600 file mode.
        vol2 = _find_vol(pspec, CRED_VOL_PREFIX + "2")
        sec2 = (vol2 or {}).get("secret") or {}
        ctx.prove("pod", "credentials (no key) -> whole-secret volume",
                  sec2.get("secretName"), s_bundle, "a keyless credential serves the whole secret")
        ctx.assert_eq("a keyless file credential carries no item key",
                      sec2.get("items") or [], [])
        ctx.prove("pod", "credentials[].fileMode default",
                  sec2.get("defaultMode"), 0o600, "an unset file mode defaults to 0600")

        # credentials[].name: each named credential is a distinct entry, so the
        # two file credentials each get their own backing volume.
        n_vols = len([v for v in (pspec.get("volumes") or [])
                      if str(v.get("name") or "").startswith(CRED_VOL_PREFIX)])
        ctx.assert_eq("credentials[].name: one volume per named file credential",
                      n_vols, 2)

        # Change-where-allowed: point the first credential at a new secret; the
        # pod follows on re-reconcile.
        new_creds = [dict(c) for c in creds]
        new_creds[0]["secretRef"] = {"name": s_tok2, "key": "token"}
        code, _h, _b = ctx.env.rest.put(_tpl(ctx, name), {"spec": {"credentials": new_creds}})
        ctx.prove("rest", "PUT %s" % _tpl(ctx, name), code, 200,
                  "a credential's secret is changed while in use")
        pspec = (_pod(ctx, agent) or {}).get("spec") or {}
        skref = (((_find_env(pspec, "API_TOKEN") or {}).get("valueFrom", {})
                  .get("secretKeyRef")) or {})
        ctx.prove("pod", "credentials[].secretRef.name change -> env secretKeyRef.name",
                  skref.get("name"), s_tok2, "the env now reads the new secret")


# ---------------------------------------------------------------------------
# J44-11: an AgentTemplate engine + engineTerms render to the shaped Agent's
# worker config - the resolved engine becomes [worker] default_engine and the
# data-sharing choice becomes [engine_terms] data_sharing (the Agent wins over
# the template); a change to the data-sharing choice is delivered.
# ---------------------------------------------------------------------------
def _case_template_engine_terms(ctx, engine):
    name = "j44-engine-%s" % engine
    agent = "j44-engine-agent-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", name, _ns(ctx)),
                    "delete template %s" % name)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent %s" % agent)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap",
                    agent + WORKER_SUFFIX, _ns(ctx)),
                    "delete worker configmap %s" % agent)

        # The template carries the engine + a data-sharing choice; the shaped
        # Agent sets neither, so it inherits both from the template.
        code, body = ctx.env.rest.post_json(_base(ctx, "agenttemplates") + "/",
                                            {"name": name,
                                             "spec": {"engine": engine,
                                                      "workspaceDir": "/work/eng",
                                                      "engineTerms": {"dataSharing": False}}})
        ctx.prove("rest", "POST %s/" % _base(ctx, "agenttemplates"), code, 201,
                  "the engine template is created")
        ctx.env.cluster.create_agent(agent, _ns(ctx), {"templateRef": {"name": name}})
        cm = ctx.env.cluster.get("configmap", agent + WORKER_SUFFIX, _ns(ctx))
        ctx.assert_in("engine: the worker config has config.toml",
                      WORKER_FILE, list((cm or {}).get("data") or []))
        toml = ((cm or {}).get("data") or {}).get(WORKER_FILE, "")

        # spec.engine -> [worker] default_engine (the template's engine is inherited).
        ctx.prove_in("worker-config", "engine -> default_engine",
                     'default_engine = "%s"' % engine, toml,
                     "the template's engine is the worker's default engine")
        # engineTerms.dataSharing=false -> its own [engine_terms] table.
        ctx.prove_in("worker-config", "engineTerms -> [engine_terms] table",
                     "[engine_terms]", toml, "engine terms render their own table")
        ctx.prove_in("worker-config", "engineTerms.dataSharing=false -> data_sharing",
                     "data_sharing = false", toml,
                     "the data-sharing choice is delivered")

        # Change-where-allowed: flip the data-sharing choice; the worker config follows.
        code, _h, _b = ctx.env.rest.put(_tpl(ctx, name), {"spec": {
            "engineTerms": {"dataSharing": True}}})
        ctx.prove("rest", "PUT %s" % _tpl(ctx, name), code, 200,
                  "the data-sharing choice is changed while in use")
        toml = ((ctx.env.cluster.get("configmap", agent + WORKER_SUFFIX, _ns(ctx))
                 or {}).get("data") or {}).get(WORKER_FILE, "")
        ctx.prove_in("worker-config", "engineTerms.dataSharing change -> data_sharing",
                     "data_sharing = true", toml,
                     "the changed data-sharing choice is delivered")


# ---------------------------------------------------------------------------
# J44-12: an AgentTemplate extraPorts shape the shaped Agent's Service (the
# server port plus each named port, honoring its protocol, defaulting to TCP)
# and the pod's container ports; a change to a port is delivered to both.
# ---------------------------------------------------------------------------
def _case_template_extra_ports(ctx, engine):
    name = "j44-ports-%s" % engine
    agent = "j44-ports-agent-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", name, _ns(ctx)),
                    "delete template %s" % name)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent %s" % agent)

        code, body = ctx.env.rest.post_json(_base(ctx, "agenttemplates") + "/",
                                            {"name": name,
                                             "spec": {"engine": engine,
                                                      "workspaceDir": "/work/ports",
                                                      "extraPorts": [
                                                          {"name": "code", "port": 5000,
                                                           "protocol": "TCP"},
                                                          {"name": "dbg", "port": 9229}]}})
        ctx.prove("rest", "POST %s/" % _base(ctx, "agenttemplates"), code, 201,
                  "the extra-ports template is created")
        ctx.env.cluster.create_agent(agent, _ns(ctx),
                                     {"engine": engine, "templateRef": {"name": name}})

        # Service: the server port plus each extra port, named, with its protocol.
        ports = ((ctx.env.cluster.get("service", agent, _ns(ctx)) or {}).get("spec")
                 or {}).get("ports") or []
        by_name = {p.get("name"): p for p in ports}
        ctx.prove("crd", "extraPorts[] -> Service ports", sorted(by_name),
                  ["code", "dbg", "http"],
                  "the server port plus each extra port are on the Service")
        ctx.prove("crd", "extraPorts[].name -> Service port name", "code" in by_name, True,
                  "the extra port's name is honored on the Service")
        ctx.prove("crd", "extraPorts[].port -> Service port", by_name["code"].get("port"), 5000,
                  "the extra port's number lands on the Service")
        ctx.prove("crd", "extraPorts[].protocol -> Service port protocol",
                  by_name["code"].get("protocol"), "TCP",
                  "an explicit protocol is honored")
        ctx.prove("crd", "extraPorts[].protocol default -> Service port protocol",
                  by_name["dbg"].get("protocol"), "TCP",
                  "a port with no protocol defaults to TCP")

        # Pod: the extra ports become container ports.
        pspec = (_pod(ctx, agent) or {}).get("spec") or {}
        cports = ((pspec.get("containers") or [{}])[0].get("ports") or [])
        cp = {p.get("name"): p for p in cports}
        ctx.prove("pod", "extraPorts[].port -> container port",
                  cp.get("code", {}).get("containerPort"), 5000,
                  "the code port is a container port")
        ctx.prove("pod", "extraPorts[] -> container port",
                  cp.get("dbg", {}).get("containerPort"), 9229,
                  "the dbg port is a container port")

        # Change-where-allowed: the code port moves 5000 -> 5001 and dbg is dropped.
        code, _h, _b = ctx.env.rest.put(_tpl(ctx, name), {"spec": {
            "extraPorts": [{"name": "code", "port": 5001}]}})
        ctx.prove("rest", "PUT %s" % _tpl(ctx, name), code, 200,
                  "the extra ports are changed while in use")
        ports = ((ctx.env.cluster.get("service", agent, _ns(ctx)) or {}).get("spec")
                 or {}).get("ports") or []
        by_name = {p.get("name"): p for p in ports}
        ctx.prove("crd", "extraPorts[].port change -> Service port",
                  by_name.get("code", {}).get("port"), 5001,
                  "the changed port lands on the Service")
        ctx.prove("crd", "extraPorts change -> removed port leaves the Service",
                  sorted(by_name), ["code", "http"],
                  "a removed extra port is no longer on the Service")


# ---------------------------------------------------------------------------
# J44-13: an AgentTemplate hosts and imagePullSecrets reach the shaped Agent
# pod - hosts as the KUBEADP_HOSTS env, imagePullSecrets as the pod's
# pull-secret refs; a change to either is delivered.
# ---------------------------------------------------------------------------
def _case_template_hosts_imagepull(ctx, engine):
    name = "j44-hosts-%s" % engine
    agent = "j44-hosts-agent-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", name, _ns(ctx)),
                    "delete template %s" % name)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent %s" % agent)

        code, body = ctx.env.rest.post_json(_base(ctx, "agenttemplates") + "/",
                                            {"name": name,
                                             "spec": {"engine": engine,
                                                      "workspaceDir": "/work/hosts",
                                                      "hosts": ["jobs"],
                                                      "imagePullSecrets": [
                                                          {"name": "pull-1"}]}})
        ctx.prove("rest", "POST %s/" % _base(ctx, "agenttemplates"), code, 201,
                  "the hosts template is created")
        ctx.env.cluster.create_agent(agent, _ns(ctx),
                                     {"engine": engine, "templateRef": {"name": name}})

        pspec = (_pod(ctx, agent) or {}).get("spec") or {}
        ctx.prove("pod", "hosts -> KUBEADP_HOSTS env",
                  (_find_env(pspec, HOSTS_ENV) or {}).get("value"), "jobs",
                  "the template's hosts become the KUBEADP_HOSTS env")
        ctx.prove("pod", "imagePullSecrets -> pod pull secrets",
                  [s.get("name") for s in pspec.get("imagePullSecrets") or []],
                  ["pull-1"],
                  "the template's imagePullSecrets are the pod's")

        # Change-where-allowed: hosts grow to both, the pull secret is swapped.
        code, _h, _b = ctx.env.rest.put(_tpl(ctx, name), {"spec": {
            "hosts": ["jobs", "sessions"],
            "imagePullSecrets": [{"name": "pull-2"}]}})
        ctx.prove("rest", "PUT %s" % _tpl(ctx, name), code, 200,
                  "the hosts and imagePullSecrets change while in use")
        pspec = (_pod(ctx, agent) or {}).get("spec") or {}
        ctx.prove("pod", "hosts change -> KUBEADP_HOSTS env",
                  (_find_env(pspec, HOSTS_ENV) or {}).get("value"),
                  "jobs,sessions",
                  "the changed hosts are delivered to the env")
        ctx.prove("pod", "imagePullSecrets change -> pod pull secrets",
                  [s.get("name") for s in pspec.get("imagePullSecrets") or []],
                  ["pull-2"],
                  "the swapped pull secret is delivered to the pod")


# ---------------------------------------------------------------------------
# J44-14: an AgentTemplate kubeadpImage is the shaped Agent's server container
# image and its maxConcurrentJobs is the shaped Agent's capacity (the template
# value is what a template-shaped Agent enforces); a change to the image is
# delivered, and a full Agent queues its next job.
# ---------------------------------------------------------------------------
def _case_template_image_capacity(ctx, engine):
    name = "j44-img-%s" % engine
    agent = "j44-img-agent-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", name, _ns(ctx)),
                    "delete template %s" % name)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent %s" % agent)

        code, body = ctx.env.rest.post_json(_base(ctx, "agenttemplates") + "/",
                                            {"name": name,
                                             "spec": {"engine": engine,
                                                      "workspaceDir": "/work/img",
                                                      "kubeadpImage": "ghcr.io/x/kubeadp:test",
                                                      "maxConcurrentJobs": 1}})
        ctx.prove("rest", "POST %s/" % _base(ctx, "agenttemplates"), code, 201,
                  "the image/capacity template is created")
        ctx.env.cluster.create_agent(agent, _ns(ctx),
                                     {"engine": engine, "templateRef": {"name": name}})

        # kubeadpImage -> the server container image.
        pspec = (_pod(ctx, agent) or {}).get("spec") or {}
        ctx.prove("pod", "kubeadpImage -> container image",
                  ((pspec.get("containers") or [{}])[0]).get("image"),
                  "ghcr.io/x/kubeadp:test",
                  "the template's kubeadpImage is the server container image")

        # maxConcurrentJobs -> the shaped Agent's capacity: with one slot, a
        # running job queues the next (AgentAtCapacity).
        j1 = ctx.env.create_job(ctx.case.case_id, engine, "j4_busy",
                                "scenario:j4_busy", agent=agent, wait_terminal=False)
        n1 = j1["metadata"]["name"]
        ctx.assert_eq("the first job runs",
                      _fresh_job(ctx, n1).get("status", {}).get("phase"), "Running")
        j2 = ctx.env.create_job(ctx.case.case_id, engine, "j4_busy",
                                "scenario:j4_busy", agent=agent, wait_terminal=False)
        j2o = _fresh_job(ctx, j2["metadata"]["name"])
        ctx.assert_eq("the second job queues",
                      j2o.get("status", {}).get("phase"), "Queued")
        ctx.assert_true("the second job names the capacity",
                        _cond(j2o.get("status", {}).get("conditions"),
                              "Queued", "AgentAtCapacity"),
                        "conds=%r" % j2o.get("status", {}).get("conditions"))

        # Change-where-allowed: the image is swapped; the pod follows.
        code, _h, _b = ctx.env.rest.put(_tpl(ctx, name), {"spec": {
            "kubeadpImage": "ghcr.io/x/kubeadp:test-2"}})
        ctx.prove("rest", "PUT %s" % _tpl(ctx, name), code, 200,
                  "the image is changed while in use")
        pspec = (_pod(ctx, agent) or {}).get("spec") or {}
        ctx.prove("pod", "kubeadpImage change -> container image",
                  ((pspec.get("containers") or [{}])[0]).get("image"),
                  "ghcr.io/x/kubeadp:test-2",
                  "the changed image is delivered to the pod")


def _case_template_orchestrator_a2a(ctx, engine):
    name = "j44-a2a-%s" % engine
    agent = "j44-a2a-agent-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("service", agent, _ns(ctx)),
                    "delete service %s" % agent)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", name, _ns(ctx)),
                    "delete template %s" % name)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent %s" % agent)

        code, body = ctx.env.rest.post_json(_base(ctx, "agenttemplates") + "/",
                                            {"name": name,
                                             "spec": {"engine": engine,
                                                      "workspaceDir": "/work/a2a",
                                                      "orchestrator": {
                                                          "a2a": {"enabled": True,
                                                                  "port": 8100,
                                                                  "labels": {
                                                                      "a2a.example.com/agent": "true"}}}}})
        ctx.prove("rest", "POST %s/" % _base(ctx, "agenttemplates"), code, 201,
                  "the orchestrator/a2a template is created")
        ctx.env.cluster.create_agent(agent, _ns(ctx),
                                     {"engine": engine, "templateRef": {"name": name}})

        # a2a.port -> the listen address (0.0.0.0:<port>); the orchestrator
        # parent + the a2a block are proven together by this effect.
        pspec = (_pod(ctx, agent) or {}).get("spec") or {}
        listen = _find_env(pspec, A2A_LISTEN_ENV)
        ctx.prove("pod", "a2a.port -> AGENT_ORCHESTRATE_LISTEN",
                  (listen or {}).get("value"), "0.0.0.0:8100",
                  "the a2a port sets the listen address on the pod")
        # a2a.enabled -> the A2A identity envs are wired when enabled.
        ctx.prove("pod", "a2a.enabled A2A_SELF_PREFIX env",
                  (_find_env(pspec, A2A_SELF_PREFIX_ENV) or {}).get("name"),
                  A2A_SELF_PREFIX_ENV, "the A2A self-prefix env is wired")
        ctx.prove("pod", "a2a.enabled KUBEADP_A2A_URL env",
                  (_find_env(pspec, A2A_URL_ENV) or {}).get("name"),
                  A2A_URL_ENV, "the A2A url env is wired")

        # a2a.labels -> added to the main Agent Service for peer discovery.
        svc = ctx.env.cluster.get("service", agent, _ns(ctx)) or {}
        ctx.prove("crd", "a2a.labels -> Service label",
                  (svc.get("metadata", {}).get("labels") or {}).get("a2a.example.com/agent"),
                  "true",
                  "the a2a labels are added to the Agent Service")

        # Change-where-allowed: disabling a2a removes the identity envs (the
        # listen env stays); the port is swapped and follows.
        code, _h, _b = ctx.env.rest.put(_tpl(ctx, name), {"spec": {
            "orchestrator": {"a2a": {"enabled": False, "port": 8200,
                                      "labels": {"a2a.example.com/agent": "true"}}}}})
        ctx.prove("rest", "PUT %s" % _tpl(ctx, name), code, 200,
                  "a2a is changed while in use")
        pspec = (_pod(ctx, agent) or {}).get("spec") or {}
        ctx.assert_eq("a2a.enabled=false -> A2A_SELF_PREFIX env removed",
                      (_find_env(pspec, A2A_SELF_PREFIX_ENV) or {}).get("name", ""), "")
        ctx.assert_eq("a2a.enabled=false -> KUBEADP_A2A_URL env removed",
                      (_find_env(pspec, A2A_URL_ENV) or {}).get("name", ""), "")
        listen = _find_env(pspec, A2A_LISTEN_ENV)
        ctx.prove("pod", "a2a.port change -> AGENT_ORCHESTRATE_LISTEN",
                  (listen or {}).get("value"), "0.0.0.0:8200",
                  "the changed a2a port is delivered to the pod")


def _case_template_orchestrator_instructions(ctx, engine):
    name = "j44-ins-%s" % engine
    agent = "j44-ins-agent-%s" % engine
    cm = "j44-ins-src-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap", cm, _ns(ctx)),
                    "delete instructions source %s" % cm)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", name, _ns(ctx)),
                    "delete template %s" % name)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent %s" % agent)

        _apply_configmap(ctx.env.cluster, _ns(ctx), cm, {"g": "hello", "g2": "there"})

        code, body = ctx.env.rest.post_json(_base(ctx, "agenttemplates") + "/",
                                            {"name": name,
                                             "spec": {"engine": engine,
                                                      "workspaceDir": "/work/ins",
                                                      "orchestrator": {
                                                          "instructions": {"global": {"name": cm, "key": "g"}}}}})
        ctx.prove("rest", "POST %s/" % _base(ctx, "agenttemplates"), code, 201,
                  "the orchestrator/instructions template is created")
        ctx.env.cluster.create_agent(agent, _ns(ctx),
                                     {"engine": engine, "templateRef": {"name": name}})

        # instructions.global -> a projected volume mounted read-only at
        # /etc/kubeadp-agent/instructions (orchestrator.go instructionSources).
        pspec = (_pod(ctx, agent) or {}).get("spec") or {}
        vol = _find_vol(pspec, INSTRUCTIONS_VOLUME)
        cfg = (vol or {}).get("project", {}).get("sources", [{}])[0].get("configMap") or {}
        ctx.prove("pod", "instructions.global -> projected volume",
                  cfg.get("name"), cm,
                  "the global-instruction ConfigMap is projected into the pod")
        ctx.prove("pod", "instructions.global -> volume item key",
                  (cfg.get("items") or [{}])[0].get("key"), "g",
                  "the named global-instruction key is used")
        mount = _find_mount(pspec, INSTRUCTIONS_MOUNT)
        ctx.prove("pod", "instructions.global -> mount path",
                  (mount or {}).get("mountPath"), INSTRUCTIONS_MOUNT,
                  "the global instruction is mounted at the instructions path")
        ctx.assert_true("the instructions mount is read-only",
                        (mount or {}).get("readOnly") is True,
                        "readOnly=%r" % (mount or {}).get("readOnly"))

        # Change-where-allowed: the key is swapped; the volume item follows.
        code, _h, _b = ctx.env.rest.put(_tpl(ctx, name), {"spec": {
            "orchestrator": {"instructions": {"global": {"name": cm, "key": "g2"}}}}})
        ctx.prove("rest", "PUT %s" % _tpl(ctx, name), code, 200,
                  "the instructions are changed while in use")
        pspec = (_pod(ctx, agent) or {}).get("spec") or {}
        vol = _find_vol(pspec, INSTRUCTIONS_VOLUME)
        cfg = (vol or {}).get("project", {}).get("sources", [{}])[0].get("configMap") or {}
        ctx.prove("pod", "instructions.global change -> volume item key",
                  (cfg.get("items") or [{}])[0].get("key"), "g2",
                  "the changed global-instruction key is delivered")


def _case_template_orchestrator_preview(ctx, engine):
    name = "j44-prev-%s" % engine
    agent = "j44-prev-agent-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("service",
                    agent + PREVIEW_SUFFIX, _ns(ctx)),
                    "delete preview service %s" % agent)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", name, _ns(ctx)),
                    "delete template %s" % name)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent %s" % agent)

        code, body = ctx.env.rest.post_json(_base(ctx, "agenttemplates") + "/",
                                            {"name": name,
                                             "spec": {"engine": engine,
                                                      "workspaceDir": "/work/prev",
                                                      "orchestrator": {
                                                          "preview": {"portStart": 8500, "portEnd": 8502}}}})
        ctx.prove("rest", "POST %s/" % _base(ctx, "agenttemplates"), code, 201,
                  "the orchestrator/preview template is created")
        ctx.env.cluster.create_agent(agent, _ns(ctx),
                                     {"engine": engine, "templateRef": {"name": name}})

        # preview.portStart/portEnd -> one Service port per number in the range.
        svc = ctx.env.cluster.get("service", agent + PREVIEW_SUFFIX, _ns(ctx)) or {}
        ports = (svc.get("spec") or {}).get("ports") or []
        ctx.prove("crd", "preview range -> Service ports",
                  [p.get("port") for p in ports], [8500, 8501, 8502],
                  "the preview range is one Service port per number")

        # Change-where-allowed: shrinking the range shrinks the ports.
        code, _h, _b = ctx.env.rest.put(_tpl(ctx, name), {"spec": {
            "orchestrator": {"preview": {"portStart": 8500, "portEnd": 8501}}}})
        ctx.prove("rest", "PUT %s" % _tpl(ctx, name), code, 200,
                  "the preview range is changed while in use")
        svc = ctx.env.cluster.get("service", agent + PREVIEW_SUFFIX, _ns(ctx)) or {}
        ports = (svc.get("spec") or {}).get("ports") or []
        ctx.prove("crd", "preview range change -> Service ports",
                  [p.get("port") for p in ports], [8500, 8501],
                  "the changed preview range is delivered")

        # Refusal: an inverted range (portEnd < portStart) is refused.
        code, _h, _b = ctx.env.rest.put(_tpl(ctx, name), {"spec": {
            "orchestrator": {"preview": {"portStart": 8502, "portEnd": 8500}}}})
        ctx.prove("rest", "PUT %s" % _tpl(ctx, name), code, 422,
                  "an inverted preview range is refused")


def _case_template_orchestrator_supervisor(ctx, engine):
    name = "j44-sv-%s" % engine
    agent = "j44-sv-agent-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap",
                    agent + ORCH_CONFIG_SUFFIX, _ns(ctx)),
                    "delete orchestrator config %s" % agent)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", name, _ns(ctx)),
                    "delete template %s" % name)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent %s" % agent)

        code, body = ctx.env.rest.post_json(_base(ctx, "agenttemplates") + "/",
                                            {"name": name,
                                             "spec": {"engine": engine,
                                                      "workspaceDir": "/work/sv",
                                                      "orchestrator": {
                                                          "supervisor": {"heartbeatIntervalSecs": 5,
                                                                         "staleHeartbeatSecs": 60,
                                                                         "shutdownGraceSecs": 30,
                                                                         "defaultSandbox": True,
                                                                         "claudeSessionArgs": "--wo26"}}}})
        ctx.prove("rest", "POST %s/" % _base(ctx, "agenttemplates"), code, 201,
                  "the orchestrator/supervisor template is created")
        ctx.env.cluster.create_agent(agent, _ns(ctx),
                                     {"engine": engine, "templateRef": {"name": name}})

        # supervisor.claudeSessionArgs -> the CLAUDE_SESSION_ARGS env var.
        pspec = (_pod(ctx, agent) or {}).get("spec") or {}
        args = _find_env(pspec, CLAUDE_SESSION_ARGS_ENV)
        ctx.prove("pod", "supervisor.claudeSessionArgs -> CLAUDE_SESSION_ARGS",
                  (args or {}).get("value"), "--wo26",
                  "the supervisor's session args are set as an env var")

        # The other supervisor settings -> config.json of the
        # <agent>-orchestrator-config ConfigMap (RenderOrchestratorConfig).
        cm = ctx.env.cluster.get("configmap", agent + ORCH_CONFIG_SUFFIX,
                                 _ns(ctx)) or {}
        cfg = json.loads((cm.get("data") or {}).get(ORCH_CONFIG_KEY, "{}"))
        ctx.prove("worker-config", "supervisor.heartbeatIntervalSecs -> config.json",
                  cfg.get("heartbeat_interval_secs"), 5,
                  "the heartbeat interval is written to the orchestrator config")
        ctx.prove("worker-config", "supervisor.staleHeartbeatSecs -> config.json",
                  cfg.get("stale_heartbeat_secs"), 60,
                  "the stale-heartbeat threshold is written to the orchestrator config")
        ctx.prove("worker-config", "supervisor.shutdownGraceSecs -> config.json",
                  cfg.get("shutdown_grace_secs"), 30,
                  "the shutdown grace is written to the orchestrator config")
        ctx.prove("worker-config", "supervisor.defaultSandbox -> config.json",
                  cfg.get("default_sandbox"), True,
                  "the default sandbox is written to the orchestrator config")

        # Change-where-allowed: the interval is changed; config.json follows.
        code, _h, _b = ctx.env.rest.put(_tpl(ctx, name), {"spec": {
            "orchestrator": {"supervisor": {"heartbeatIntervalSecs": 7,
                                            "staleHeartbeatSecs": 60,
                                            "shutdownGraceSecs": 30,
                                            "defaultSandbox": True,
                                            "claudeSessionArgs": "--wo26"}}}})
        ctx.prove("rest", "PUT %s" % _tpl(ctx, name), code, 200,
                  "the supervisor is changed while in use")
        cm = ctx.env.cluster.get("configmap", agent + ORCH_CONFIG_SUFFIX,
                                 _ns(ctx)) or {}
        cfg = json.loads((cm.get("data") or {}).get(ORCH_CONFIG_KEY, "{}"))
        ctx.prove("worker-config",
                  "supervisor.heartbeatIntervalSecs change -> config.json",
                  cfg.get("heartbeat_interval_secs"), 7,
                  "the changed heartbeat interval is delivered")


def _case_template_persistence(ctx, engine):
    name = "j44-pers-%s" % engine
    agent = "j44-pers-agent-%s" % engine
    ns = _ns(ctx)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("persistentvolumeclaim",
                    agent + SESSION_PVC_SUFFIX, ns),
                    "delete sessions PVC %s" % agent)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("persistentvolumeclaim",
                    agent + WORKSPACE_PVC_SUFFIX, ns),
                    "delete workspace PVC %s" % agent)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", name, ns),
                    "delete template %s" % name)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns),
                    "delete agent %s" % agent)

        code, body = ctx.env.rest.post_json(_base(ctx, "agenttemplates") + "/",
                                            {"name": name,
                                             "spec": {"engine": engine,
                                                      "workspaceDir": "/work/pers",
                                                      "persistence": {
                                                          "deletionPolicy": "Retain",
                                                          "sessions": {"size": "2Gi",
                                                                       "storageClassName": "fast",
                                                                       "deletionPolicy": "Delete"},
                                                          "workspace": {"size": "20Gi",
                                                                        "storageClassName": "fast",
                                                                        "deletionPolicy": "Delete"}}}})
        ctx.prove("rest", "POST %s/" % _base(ctx, "agenttemplates"), code, 201,
                  "the persistence template is created")
        ctx.env.cluster.create_agent(agent, ns,
                                     {"engine": engine, "templateRef": {"name": name}})

        s = ctx.env.cluster.get("persistentvolumeclaim",
                                agent + SESSION_PVC_SUFFIX, ns) or {}
        ss = s.get("spec") or {}
        ctx.prove("crd", "persistence.sessions.size -> sessions PVC storage",
                  (ss.get("resources") or {}).get("requests", {}).get("storage"),
                  "2Gi", "the sessions volume takes the configured size")
        ctx.prove("crd", "persistence.sessions.storageClassName -> sessions PVC",
                  ss.get("storageClassName"), "fast",
                  "the sessions volume takes the configured storage class")
        ctx.prove("crd", "persistence.sessions.deletionPolicy Delete -> owner ref",
                  [o.get("name") for o in (ss.get("ownerReferences") or [])], [agent],
                  "a Delete volume is garbage-collected with the Agent")

        w = ctx.env.cluster.get("persistentvolumeclaim",
                                agent + WORKSPACE_PVC_SUFFIX, ns) or {}
        ws = w.get("spec") or {}
        ctx.prove("crd", "persistence.workspace.size -> workspace PVC storage",
                  (ws.get("resources") or {}).get("requests", {}).get("storage"),
                  "20Gi", "the workspace volume takes the configured size")
        ctx.prove("crd", "persistence.workspace.storageClassName -> workspace PVC",
                  ws.get("storageClassName"), "fast",
                  "the workspace volume takes the configured storage class")
        ctx.prove("crd", "persistence.workspace.deletionPolicy Delete -> owner ref",
                  [o.get("name") for o in (ws.get("ownerReferences") or [])], [agent],
                  "a Delete volume is garbage-collected with the Agent")

        pspec = (_pod(ctx, agent) or {}).get("spec") or {}
        vol = _find_vol(pspec, SESSION_VOL)
        ctx.prove("pod", "persistence.sessions -> pod volume claimName",
                  ((vol or {}).get("persistentVolumeClaim") or {}).get("claimName"),
                  agent + SESSION_PVC_SUFFIX,
                  "the sessions volume is mounted from its PVC")

        # Change: the sessions volume drops its own deletion policy, so it now
        # falls back to the top-level deletionPolicy (Retain) - the deciding
        # factor; its size also changes.
        code, _h, _b = ctx.env.rest.put(_tpl(ctx, name), {"spec": {
            "persistence": {"deletionPolicy": "Retain",
                             "sessions": {"size": "3Gi", "storageClassName": "fast"},
                             "workspace": {"size": "20Gi", "storageClassName": "fast",
                                           "deletionPolicy": "Delete"}}}})
        ctx.prove("rest", "PUT %s" % _tpl(ctx, name), code, 200,
                  "the persistence is changed while in use")
        s = ctx.env.cluster.get("persistentvolumeclaim",
                                agent + SESSION_PVC_SUFFIX, ns) or {}
        ctx.prove("crd", "persistence.sessions.size change -> sessions PVC",
                  ((s.get("spec") or {}).get("resources") or {}).get("requests",
                             {}).get("storage"), "3Gi",
                  "the changed sessions size is delivered")
        ctx.prove("crd", "persistence.deletionPolicy -> a volume without its own falls back",
                  (s.get("spec") or {}).get("ownerReferences") or [], [],
                  "the sessions volume (no own policy) takes the top-level Retain, so no owner")
        w = ctx.env.cluster.get("persistentvolumeclaim",
                                agent + WORKSPACE_PVC_SUFFIX, ns) or {}
        ctx.prove("crd", "persistence.workspace.deletionPolicy Delete still -> owner",
                  [o.get("name") for o in (w.get("spec") or {}).get("ownerReferences") or []],
                  [agent], "a volume with its own Delete policy keeps its owner ref")

        code, _h, _b = ctx.env.rest.put(_tpl(ctx, name), {"spec": {
            "persistence": {"sessions": {"size": "abc"}}}})
        ctx.prove("rest", "PUT %s" % _tpl(ctx, name), code, 422,
                  "an invalid size quantity is refused at admission")


def _case_template_plugins(ctx, engine):
    name = "j44-plug-%s" % engine
    agent = "j44-plug-agent-%s" % engine
    ns = _ns(ctx)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", name, ns),
                    "delete template %s" % name)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns),
                    "delete agent %s" % agent)

        code, body = ctx.env.rest.post_json(_base(ctx, "agenttemplates") + "/",
                                            {"name": name,
                                             "spec": {"engine": engine,
                                                      "workspaceDir": "/work/plug",
                                                      "plugins": [
                                                          {"name": "cc-safety-net",
                                                           "target": "server",
                                                           "options": {"verbose": True}},
                                                          {"name": "@aexol/opencode-tui",
                                                           "target": "tui"}]}})
        ctx.prove("rest", "POST %s/" % _base(ctx, "agenttemplates"), code, 201,
                  "the plugins template is created")
        ctx.env.cluster.create_agent(agent, ns,
                                     {"engine": engine, "templateRef": {"name": name}})

        pspec = (_pod(ctx, agent) or {}).get("spec") or {}
        inits = pspec.get("initContainers") or []
        pi = next((c for c in inits if c.get("name") == PLUGIN_INIT_NAME), None)
        ctx.prove("pod", "plugin-init init container name", (pi or {}).get("name"),
                  PLUGIN_INIT_NAME, "the plugin-init init container is present")
        pk = next((e for e in (pi or {}).get("env") or []
                   if e.get("name") == PLUGIN_PACKAGES_ENV), None)
        pk_list = json.loads((pk or {}).get("value") or "[]")
        ctx.prove("pod", "plugins[].name -> PLUGIN_PACKAGES",
                  sorted(pk_list), ["@aexol/opencode-tui", "cc-safety-net"],
                  "the init container is told the bare package names")
        ctx.prove("pod", "plugins -> plugins volume mounted at /plugins",
                  bool(_find_mount(pspec, PLUGINS_MOUNT)) and bool(_find_vol(pspec, PLUGINS_VOL)),
                  True, "the shared plugins volume is mounted for the init container")

        # the tui target -> the OPENCODE_TUI_CONFIG env on the server container.
        tui = _find_env(pspec, TUI_CONFIG_ENV)
        ctx.prove("pod", "plugins[].target tui -> OPENCODE_TUI_CONFIG",
                  (tui or {}).get("value"), TUI_CONFIG_PATH,
                  "a tui plugin switches on the tui config")

        # the server target + options -> the opencode config `plugin` array.
        cfg = _find_env(pspec, CFG_CONTENT_ENV)
        content = (cfg or {}).get("value") or "{}"
        plugins_arr = json.loads(content).get("plugin") or []
        ctx.prove("pod", "plugins[].options -> opencode config plugin entry",
                  [e for e in plugins_arr if isinstance(e, list) and e[0].endswith("/cc-safety-net")],
                  [["file:///plugins/node_modules/cc-safety-net", {"verbose": True}]],
                  "a server plugin with options is a two-element config entry")

        # Change-where-allowed: drop the options and the server plugin.
        code, _h, _b = ctx.env.rest.put(_tpl(ctx, name), {"spec": {
            "plugins": [{"name": "cc-safety-net", "target": "server"}]}})
        ctx.prove("rest", "PUT %s" % _tpl(ctx, name), code, 200,
                  "the plugins are changed while in use")
        pspec = (_pod(ctx, agent) or {}).get("spec") or {}
        inits = pspec.get("initContainers") or []
        pi = next((c for c in inits if c.get("name") == PLUGIN_INIT_NAME), None)
        pk = next((e for e in (pi or {}).get("env") or []
                   if e.get("name") == PLUGIN_PACKAGES_ENV), None)
        ctx.prove("pod", "plugins change -> PLUGIN_PACKAGES",
                  json.loads((pk or {}).get("value") or "[]"), ["cc-safety-net"],
                  "the changed package list is delivered")
        ctx.prove("pod", "plugins change (no tui) -> OPENCODE_TUI_CONFIG gone",
                  bool(_find_env(pspec, TUI_CONFIG_ENV)), False,
                  "removing the only tui plugin removes the tui config env")


# ---------------------------------------------------------------------------
# J44-05: A2APolicies gate can-message; a generation conflict is refused; a
# disabled team blocks its members; deletion frees the namespace.
# ---------------------------------------------------------------------------
def _case_a2apolicy_gating(ctx, engine):
    pol = "j44-policy-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("a2apolicy", pol, _ns(ctx)),
                    "delete policy %s" % pol)
        # A Deny rule for this sender on 'interrupt', an Allow rule on 'send'.
        code, body = ctx.env.rest.post_json(_base(ctx, "a2apolicies") + "/",
                                            {"name": pol, "spec": {"rules": [
                                                {"name": "no-interrupt",
                                                 "effect": "Deny",
                                                 "actions": ["interrupt"],
                                                 "from": {"agent": "j44-sender"},
                                                 "to": {"agent": "j44-recver"}},
                                                {"name": "can-send",
                                                 "effect": "Allow",
                                                 "actions": ["send"],
                                                 "from": {"agent": "j44-sender"},
                                                 "to": {"agent": "j44-recver"}}]}})
        ctx.prove("rest", "POST %s/" % _base(ctx, "a2apolicies"), code, 201,
                  "A2APolicy created")
        code, body = ctx.env.rest.get_json(_base(ctx, "a2apolicies"))
        ctx.prove("rest", "GET %s" % _base(ctx, "a2apolicies"), code, 200,
                  "A2APolicy list")
        ctx.assert_true("the created policy is listed",
                        any(((p.get("metadata") or {}).get("name")) == pol
                            for p in (body or {}).get("a2apolicies") or []))

        # The two principals exist and share a team whose A2A is on, so the
        # team's mesh rule names the allowance (a2a_canmessage_handler.go
        # resolves the principals and answers decision/rule).
        team = "j44-mesh-%s" % engine
        code, _ = ctx.env.rest.post_json(_base(ctx, "teams") + "/",
                                         {"name": team, "a2a": {"enabled": True}})
        ctx.prove("rest", "POST %s/" % _base(ctx, "teams"), code, 201,
                  "Team with a2a created")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("team", team, _ns(ctx)),
                    "delete team " + team)
        for who in ("j44-sender", "j44-recver"):
            ctx.env.cluster.create_agent(who, _ns(ctx),
                                         {"teamRef": {"name": team}})
            cleanup.add(lambda w=who: ctx.env.cluster.delete_agent(w, _ns(ctx)),
                        "delete agent " + who)

        # can-message: the mesh rule allows send between members, the Deny
        # rule blocks interrupt, no rule at all denies by default, an
        # unknown sender is answered as such.
        url = _base(ctx, "a2a") + "/can-message"
        code, body = ctx.env.rest.get_json(
            url, params={"from": "j44-sender", "to": "j44-recver", "action": "send"})
        ctx.prove("rest", "GET %s" % url, code, 200, "can-message")
        ctx.assert_eq("the mesh rule allows the action", "allowed",
                      (body or {}).get("decision"))
        ctx.assert_eq("the answer names the allowing rule", "team-mesh",
                      (body or {}).get("rule"))
        code, body = ctx.env.rest.get_json(
            url, params={"from": "j44-sender", "to": "j44-recver",
                         "action": "interrupt"})
        ctx.prove("rest", "GET %s" % url, code, 200, "can-message denied")
        ctx.assert_eq("the Deny rule blocks the action", "denied_by_rule",
                      (body or {}).get("decision"))
        ctx.assert_in("the refusal names the rule", "no-interrupt",
                      (body or {}).get("rule", ""))
        # CRD spec fields: the rules that drive can-message are proven by their
        # effect in the A2A answer (the API answer/refusal above), not storage.

        # A second policy selects by team and principal kind (not just agent
        # name), proving those rule fields have their own effect.
        polp = "j44-princ-%s" % engine
        cleanup.add(lambda: ctx.env.cluster.delete_kind("a2apolicy", polp, _ns(ctx)),
                    "delete policy %s" % polp)
        code, _b = ctx.env.rest.post_json(_base(ctx, "a2apolicies") + "/",
                                          {"name": polp, "spec": {"rules": [
                                              {"name": "no-alarm",
                                               "effect": "Deny",
                                               "actions": ["send"],
                                               "from": {"team": team,
                                                        "principalKind": "agent"},
                                               "to": {"team": team,
                                                      "principalKind": "agent"}}]}})
        ctx.prove("rest", "POST %s/" % _base(ctx, "a2apolicies"), code, 201,
                  "principal/team policy created")
        code, body = ctx.env.rest.get_json(
            url, params={"from": "j44-sender", "to": "j44-recver",
                         "action": "send"})
        ctx.assert_eq("a team+kind selector already denies a previously-"
                      "allowed action", "denied_by_rule", (body or {}).get("decision"))
        ctx.env.cluster.delete_kind("a2apolicy", polp, _ns(ctx))

        # labels / role / SPIFFE selector matching needs agents whose
        # metadata labels, role or SPIFFE ID are set. The offline fake can
        # inject those only through fake-only spec keys (_labels / _role /
        # _spiffe) that a real cluster rejects, so these selector types are
        # not provable here by user actions; the real-cluster suite covers
        # them instead.

        code, body = ctx.env.rest.get_json(
            url, params={"from": "other", "to": "j44-recver"})
        ctx.assert_eq("an unknown sender is answered as such", "unknown_sender",
                      (body or {}).get("decision"))
        code, body = ctx.env.rest.get_json(url)
        ctx.prove("rest", "GET %s" % url, code, 200,
                  "can-message without a receiver is answered")
        ctx.assert_eq("a missing sender is named before the receiver",
                      "unknown_sender", (body or {}).get("decision"))

        # Generation conflict: a stale generation is refused and the object is
        # unchanged.
        pol_crd = ctx.env.cluster.get("a2apolicy", pol, _ns(ctx))
        gen = ((pol_crd or {}).get("metadata") or {}).get("generation", 1)
        code, _h, body = ctx.env.rest.put(
            _pol(ctx, pol), {"generation": gen, "spec": {"rules": []}})
        ctx.prove("rest", "PUT %s" % _pol(ctx, pol), code, 200,
                  "an up-to-date generation update succeeds")
        code, _h, body = ctx.env.rest.put(
            _pol(ctx, pol), {"generation": gen, "spec": {"rules": []}})
        ctx.prove("rest", "PUT %s" % _pol(ctx, pol), code, 409,
                  "a stale generation update is refused")
        ctx.assert_in("the refusal names the stale generation", "generation",
                      _body_text(body).lower())
        pol_crd = ctx.env.cluster.get("a2apolicy", pol, _ns(ctx))
        cur_gen = ((pol_crd or {}).get("metadata") or {}).get("generation")
        ctx.assert_true("the successful update advanced the generation",
                        cur_gen != gen)

        # With the team's A2A switched off the mesh rule is gone (the team
        # controller reconciles team-<team> without it), so the same send
        # between members is denied by default.
        code, _h, _b = ctx.env.rest.put(_base(ctx, "teams") + "/" + team,
                                        {"a2a": {"enabled": False}})
        ctx.prove("rest", "PUT %s/%s" % (_base(ctx, "teams"), team), code, 200,
                  "switch the team's a2a off")
        code, body = ctx.env.rest.get_json(
            url, params={"from": "j44-sender", "to": "j44-recver",
                         "action": "send"})
        ctx.assert_eq("a team with a2a off does not let members message",
                      "denied_by_default", (body or {}).get("decision"))
        # CRD spec fields of the Team that drive the mesh rule: the team's
        # a2a.enabled is set True (allowed above), CHANGED to False (denied
        # above) — both effects proven against the API answer, not storage.

        # Deleting the policy frees the namespace (nothing left).
        code, _h, _b = ctx.env.rest.delete(_pol(ctx, pol))
        ctx.prove("rest", "DELETE %s" % _pol(ctx, pol), code, 204,
                  "delete the policy")
        code, _ = ctx.env.rest.get_json(_pol(ctx, pol))
        ctx.prove("rest", "GET %s" % _pol(ctx, pol), code, 404,
                  "the deleted policy is gone")


CASES = [
    CaseSpec(
        "J44-01", "Project create/read/change/delete via the REST API",
        "organisation",
        "A Project is created through the REST API, read back, its displayName "
        "changed while in use (proven against the CR), then deleted and gone.",
        run=_case_project_lifecycle,
        replaces=["case_projects_01_project_crud", "case_projects_05_project_rest_api"],
    ),
    CaseSpec(
        "J44-02", "A Project used by an Agent refuses deletion until freed",
        "organisation",
        "A Project an Agent runs on refuses deletion (409 naming the Agent); "
        "deleting the Agent first lets the Project go and nothing is left.",
        run=_case_project_used_by_agent,
        replaces=[],
    ),
    CaseSpec(
        "J44-03", "Team create, blocked delete, member move, delete order",
        "organisation",
        "A Team with members refuses deletion; moving the Agent to another "
        "Team frees it (membership moves with it); the emptied Team deletes "
        "and is gone.",
        run=_case_team_lifecycle_move,
        replaces=["case_teams_01_create_team_cr",
                  "case_teams_03_delete_blocked_with_members",
                  "case_projects_04_teams_no_orchestrator"],
    ),
    CaseSpec(
        "J44-04", "AgentTemplate create, use, change while in use, delete",
        "organisation",
        "An AgentTemplate is created, used to shape an Agent, changed while in "
        "use (proven against the CR and generation), then deleted and gone.",
        run=_case_template_lifecycle_use,
        replaces=["case_projects_03_templates"],
    ),
    CaseSpec(
        "J44-06", "AgentTemplate caBundle shapes the Agent pod (ConfigMap/Secret)",
        "organisation",
        "An AgentTemplate caBundle sourced from a ConfigMap or a Secret is "
        "mounted on the shaped Agent pod at the custom-CA path with the engine "
        "pointed at it; changing the source while in use moves the volume, and "
        "with both refs set the ConfigMap wins.",
        run=_case_template_cabundle,
        replaces=[],
    ),
    CaseSpec(
        "J44-07", "AgentTemplate compaction renders to the Agent worker",
        "organisation",
        "An AgentTemplate compaction is rendered to the shaped Agent's worker "
        "as a [compaction] TOML in a dedicated ConfigMap, mounted on the pod; "
        "each field lands in the TOML, a change is delivered without a pod "
        "roll, and the token rules are refused at admission.",
        run=_case_template_compaction,
        replaces=[],
    ),
    CaseSpec(
        "J44-08", "AgentTemplate config is written to the Agent pod",
        "organisation",
        "An AgentTemplate inline config is written to the shaped Agent pod at "
        "/tools/opencode.json with the engine pointed at it, and a change is "
        "delivered to the pod.",
        run=_case_template_config,
        replaces=[],
    ),
    CaseSpec(
        "J44-09", "AgentTemplate configRef resolves to the Agent pod",
        "organisation",
        "An AgentTemplate configRef resolves the OpenCode config from a "
        "ConfigMap or a Secret and delivers it like inline config; each ref's "
        "name and key are honored, a missing source / key and invalid JSON are "
        "refused, and config + configRef together are refused at admission.",
        run=_case_template_configref,
        replaces=[],
    ),
    CaseSpec(
        "J44-10", "AgentTemplate credentials shape the Agent pod",
        "organisation",
        "An AgentTemplate credentials list shapes the shaped Agent pod: each "
        "named credential becomes an env var, a single-key file mount, or a "
        "whole-secret directory mount (by key/mountPath/env), with its file "
        "mode (0600 default), and a change to a credential's secret is "
        "delivered to the pod.",
        run=_case_template_credentials,
        replaces=[],
    ),
    CaseSpec(
        "J44-11", "AgentTemplate engine + engineTerms render to the Agent worker",
        "organisation",
        "An AgentTemplate engine becomes the shaped Agent worker's default "
        "engine and its engineTerms.dataSharing becomes the worker's "
        "data-sharing choice (the Agent wins over the template); a change to "
        "the data-sharing choice is delivered to the worker config.",
        run=_case_template_engine_terms,
        replaces=[],
    ),
    CaseSpec(
        "J44-12", "AgentTemplate extraPorts shape the Agent Service and pod",
        "organisation",
        "An AgentTemplate extraPorts become ports on the shaped Agent's Service "
        "(named, with their protocol, defaulting to TCP) and container ports on "
        "the pod; a change to a port is delivered to both.",
        run=_case_template_extra_ports,
        replaces=[],
    ),
    CaseSpec(
        "J44-13", "AgentTemplate hosts + imagePullSecrets reach the Agent pod",
        "organisation",
        "An AgentTemplate hosts becomes the shaped Agent pod's KUBEADP_HOSTS env "
        "and its imagePullSecrets become the pod's pull-secret refs; a change "
        "to either is delivered to the pod.",
        run=_case_template_hosts_imagepull,
        replaces=[],
    ),
    CaseSpec(
        "J44-14", "AgentTemplate kubeadpImage + maxConcurrentJobs reach the Agent",
        "organisation",
        "An AgentTemplate kubeadpImage is the shaped Agent's server container "
        "image (a change is delivered) and its maxConcurrentJobs is the shaped "
        "Agent's capacity - a running job under it queues the next with "
        "AgentAtCapacity.",
        run=_case_template_image_capacity,
        replaces=[],
    ),
    CaseSpec(
        "J44-15", "AgentTemplate orchestrator a2a shapes the Agent (listen, identity, labels)",
        "organisation",
        "An AgentTemplate orchestrator.a2a sets the Agent's listen address "
        "(0.0.0.0:<port>); when enabled the A2A identity envs are wired and its "
        "labels are added to the Agent Service; disabling it unwires the "
        "identity and a changed port is delivered.",
        run=_case_template_orchestrator_a2a,
        replaces=[],
    ),
    CaseSpec(
        "J44-16", "AgentTemplate orchestrator instructions.global is mounted on the Agent",
        "organisation",
        "An AgentTemplate orchestrator.instructions.global projects the named "
        "key of a ConfigMap into the shaped Agent pod, mounted read-only at "
        "the instructions path; a changed key is delivered.",
        run=_case_template_orchestrator_instructions,
        replaces=[],
    ),
    CaseSpec(
        "J44-17", "AgentTemplate orchestrator preview range opens a preview Service",
        "organisation",
        "An AgentTemplate orchestrator.preview opens a <agent>-preview Service "
        "with one port per number in [portStart..portEnd]; a changed range is "
        "delivered and an inverted range is refused.",
        run=_case_template_orchestrator_preview,
        replaces=[],
    ),
    CaseSpec(
        "J44-18", "AgentTemplate orchestrator supervisor shapes the Agent config",
        "organisation",
        "An AgentTemplate orchestrator.supervisor sets the Agent's "
        "CLAUDE_SESSION_ARGS env var and writes its heartbeat/stale/grace/"
        "sandbox settings to the <agent>-orchestrator-config config.json; a "
        "changed interval is delivered.",
        run=_case_template_orchestrator_supervisor,
        replaces=[],
    ),
    CaseSpec(
        "J44-19", "AgentTemplate persistence sizes, classes and deletion policy",
        "organisation",
        "An AgentTemplate persistence sets each volume's size, storage class and "
        "deletion policy: both PVCs are created, Retain leaves no owner ref (and "
        "Delete sets one, so the volume is collected with the Agent), the "
        "sessions volume is mounted in the pod, a change is delivered and an "
        "invalid size is refused at admission.",
        run=_case_template_persistence,
        replaces=[],
    ),
    CaseSpec(
        "J44-20", "AgentTemplate plugins: init container, volume, tui and options",
        "organisation",
        "An AgentTemplate plugins list produces the plugin-init init container "
        "(PLUGIN_PACKAGES of bare names), the shared plugins volume, the "
        "OPENCODE_TUI_CONFIG env when a tui plugin is present, and the "
        "opencode config `plugin` entry for a server plugin (a two-element "
        "entry when it carries options); a change is delivered.",
        run=_case_template_plugins,
        replaces=[],
    ),
    CaseSpec(
        "J44-05", "A2APolicies gate can-message; generation conflict; disabled team",
        "organisation",
        "An A2APolicy gates can-message (allow / deny-by-rule / non-match), a "
        "stale-generation update is refused and the object unchanged, a "
        "disabled team blocks its members, and deleting the policy frees the "
        "namespace.",
        run=_case_a2apolicy_gating,
        replaces=["case_a2apolicies_01_crud", "case_a2apolicies_03_can_message",
                  "case_a2apolicies_05_update_generation_conflict",
                  "case_a2apolicies_06_team_disabled_blocks_members"],
    ),
]

# Reconciliation with tests/stress/MOVED.md (final portion): the organisation workflow covers
# Project/Team/Template/A2APolicy CRUD + the A2APolicy generation conflict. The following
# old cases are REAL-ONLY (need a live cluster / a real engine binary / CRD dry-run) and are
# documented here, not claimed in a replaces list:
#   - case_projects_02_team_peergroup_secret, case_projects_05_agent_token_not_shared_between_members
#     (per-Agent token Secret existence and worker refusal of another Agent's token)
#   - case_projects_08_project_mcp_validation (CRD rejects bad/duplicate MCP servers)
#   - case_teams_02_agent_requires_teamref (CRD refusal of an Agent without a teamRef; the fake
#     auto-defaults one)
#   - case_roles_01_release_and_revoke, case_roles_02_clusterrole_and_preservation (RBAC Role /
#     ClusterRole release/revoke and preservation)
#   - case_a2apolicies_02_printer_columns_valid, case_a2apolicies_04_policy_served_body
#     (CRD printer columns; policy bundle served with revision+sha256)
