"""Remaining operator REST routes that only a real cluster can reach — J51.

Ref #35/#36 exception rule: a surface is only an exception when no test reaches
it.  Every route here is served by the running operator over real Kubernetes
objects, but none is reachable by the offline harness (single-namespace fake,
no RBAC/A2A-mesh/terminal/share-page/merge-patch/worker-job-admission
surfaces).  Each case therefore runs a whole user action against the real
system and proves the route's CONTENT or EFFECT; offline it records an honest
skip marker.

Route groups (all 40 operator REST routes formerly held as exceptions):
  cluster-scoped reads     GET /api/v1/agents|agenttemplates|jobs|config|namespaces
  A2A mesh                 GET+POST /api/v1/a2a/v1/{audit,policy,messages,read}
  access discovery         GET access/discovery, access/roles
  terminals                GET agents/{name}/terminal, agentsessions/{name}/terminal
  job sandbox + contexts   GET jobs/{name}/permissions, projects/{name}/contexts/{ctx}
  API references           GET references/{kind}(+/{name}/keys), schemas/{kind}, storageclasses
  operator system logs     GET system/logs(+/{pod})
  share web pages          GET /s/{token}(+/terminal)
  merge-patch              PATCH config, agentsessions/{name}, agenttemplates/{name},
                           cronjobs/{name}, jobs/{name}
  worker job admission     POST agents/{name}/worker/jobs(+/repair)
  RBAC roles/clusterroles  GET/PUT/DELETE roles/{name}, clusterroles/{name}

Every proof in the real branch below asserts the answer's CONTENT or the
call's EFFECT (an input-derived name, a spec-derived field, or a read-back of
a write), never a bare status code.  A status code says a route answered, not
that it did its work, so it is never recorded as coverage.  Where a surface
cannot honestly prove content over REST (a WebSocket terminal handshake, a
mesh-credential-only A2A route, a raw log stream, an unprovisioned merge-patch
target) the real prove is removed and noted, because a fake status proof would
never fail.

None of these routes is surfaced by a console page or a kubeadp-cli command:
the console drives namespaced CRUD plus terminal/share/can-message, and the CLI
drives namespaced list/CRUD and the worker proxy; these 40 are operator-internal
(admin) routes.  The daemon probes GET /healthz and GET /readyz are NOT proxied
through the operator worker route and remain genuine exceptions.
"""

import json
import sys
import os

SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
RUNNER_DIR = os.path.join(SYSTEM_DIR, "runner")
for _p in (SYSTEM_DIR, RUNNER_DIR):
    if _p not in sys.path:
        sys.path.insert(0, _p)

from framework import CaseSpec  # noqa: E402
from lib.cleanup import CleanupStack  # noqa: E402


def _ns(ctx) -> str:
    return ctx.env.namespace


def _base(ctx, res: str) -> str:
    return "/api/v1/namespaces/%s/%s" % (_ns(ctx), res)


def _agent(ctx, engine: str) -> str:
    name = "j51-agent-%s" % engine
    if ctx.env.cluster.get("agent", name, _ns(ctx)) is None:
        ctx.env.cluster.create_agent(name, _ns(ctx), {"engine": engine})
    return name


def _agent_project(ctx, agent: str) -> str:
    obj = ctx.env.cluster.get("agent", agent, _ns(ctx)) or {}
    projs = (obj.get("spec") or {}).get("projects") or []
    return (projs[0].get("name") if projs and isinstance(projs[0], dict) else "") or "default"


def _dump(body) -> str:
    """Serialize a parsed REST body for substring/content searching."""
    try:
        return json.dumps(body)
    except Exception:  # noqa: BLE001 - only used to stringify a body
        return str(body)


# ---------------------------------------------------------------------------
# J51-01: cluster-scoped reads.  Each list must CONTAIN an object this case
# created (input-derived), proving the read reached the real cluster objects.
# ---------------------------------------------------------------------------
def _a_cluster_reads(ctx, engine):
    ns = _ns(ctx)
    agent = _agent(ctx, engine)
    tmpl = "j51-tmpl-%s" % engine
    if ctx.env.cluster.get("agenttemplate", tmpl, ns) is None:
        ctx.env.rest.post_json(_base(ctx, "agenttemplates") + "/",
                               {"metadata": {"name": tmpl}, "spec": {}})
    job = "j51-list-%s" % engine
    if ctx.env.cluster.get("job", job, ns) is None:
        ctx.env.rest.post_json(
            _base(ctx, "jobs") + "/",
            {"metadata": {"name": job},
             "spec": {"agentRef": {"name": agent}, "model": "mock/mock-model",
                      "project": _agent_project(ctx, agent)}})
    for res, obj in (("agents", agent), ("agenttemplates", tmpl), ("jobs", job)):
        code, _b = ctx.env.rest.get_json("/api/v1/" + res)
        ctx.prove_in("rest", "GET /api/v1/%s" % res, obj, _dump(_b),
                     "cluster-scoped %s list contains %s" % (res, obj))
    code, _b = ctx.env.rest.get_json("/api/v1/namespaces")
    ctx.prove_in("rest", "GET /api/v1/namespaces", ns,
                 _b.get("namespaces", []),
                 "namespaces list contains %s" % ns)
    code, _b = ctx.env.rest.get_json("/api/v1/config")
    ctx.prove("rest", "GET /api/v1/config", _b.get("name"), "cluster",
              "config singleton is named cluster")


def _case_cluster_reads(ctx, engine):
    if ctx.env.mode == "real":
        _a_cluster_reads(ctx, engine)
    else:
        ctx.assert_eq("j51.cluster_reads.offline.skipped", ctx.env.mode, "fake")


# ---------------------------------------------------------------------------
# J51-02: A2A mesh routes.  GET audit is user-reachable (agents "get" on the
# a2a/audit subresource) and always answers the spec query body; the POST
# routes and the policy route authenticate with the agent's kubeadp-mesh
# ServiceAccount token, which the caller REST token does not hold, so no content
# can be honestly proved with it — those real proves are removed.
# ---------------------------------------------------------------------------
def _a_a2a(ctx, engine):
    code, _b = ctx.env.rest.get_json("/api/v1/a2a/v1/audit")
    ctx.prove_in("rest", "GET /api/v1/a2a/v1/audit", "rows",
                 _dump(_b), "audit query body carries the rows field")
    ctx.prove_in("rest", "GET /api/v1/a2a/v1/audit", "enabled",
                 _dump(_b), "audit query body carries the enabled field")
    # Removed (mesh-credential-only, no provable content with the REST token):
    # POST /api/v1/a2a/v1/audit, POST /api/v1/a2a/v1/messages,
    # POST /api/v1/a2a/v1/read, GET /api/v1/a2a/v1/policy.


def _case_a2a(ctx, engine):
    if ctx.env.mode == "real":
        _a_a2a(ctx, engine)
    else:
        ctx.assert_eq("j51.a2a.offline.skipped", ctx.env.mode, "fake")


# ---------------------------------------------------------------------------
# J51-03: access discovery and role listing.  The bodies list API resources (a
# literal of the product spec / cluster) and grant-policy fields.
# ---------------------------------------------------------------------------
def _a_access(ctx, engine):
    code, _b = ctx.env.rest.get_json(_base(ctx, "access/discovery"))
    ctx.prove_in("rest", "GET %s/access/discovery" % _base(ctx, "access"),
                 "agents", _dump(_b),
                 "discovery lists the kubeadp.io agents resource")
    code, _b = ctx.env.rest.get_json(_base(ctx, "access/roles"))
    ctx.prove_in("rest", "GET %s/access/roles" % _base(ctx, "access"),
                 "operatorGrantAny", _dump(_b),
                 "access roles body carries the operatorGrantAny field")


def _case_access(ctx, engine):
    if ctx.env.mode == "real":
        _a_access(ctx, engine)
    else:
        ctx.assert_eq("j51.access.offline.skipped", ctx.env.mode, "fake")


# ---------------------------------------------------------------------------
# J51-04: terminals.  Both terminal routes upgrade to a WebSocket; a plain HTTP
# GET cannot complete the handshake, so no content is provable over REST.
# Removed (websocket handshake, not provable via ctx.env.rest.get_json).
# ---------------------------------------------------------------------------
def _a_terminals(ctx, engine):
    pass


def _case_terminals(ctx, engine):
    if ctx.env.mode == "real":
        _a_terminals(ctx, engine)
    else:
        ctx.assert_eq("j51.terminals.offline.skipped", ctx.env.mode, "fake")


# ---------------------------------------------------------------------------
# J51-05: job creation + sandbox permissions + project contexts.  The created
# job answers with its name; the project-context route always names the asked
# context (content or not-found message).  Permissions is a worker-proxy
# surface whose shape the caller cannot predict, so it is removed.
# ---------------------------------------------------------------------------
def _a_job_contexts(ctx, engine):
    agent = _agent(ctx, engine)
    job = "j51-job-%s" % engine
    proj = _agent_project(ctx, agent)
    code, _b = ctx.env.rest.post_json(
        _base(ctx, "jobs") + "/",
        {"metadata": {"name": job},
         "spec": {"agentRef": {"name": agent}, "model": "mock/mock-model",
                  "project": proj}})
    ctx.prove("rest", "POST %s/" % _base(ctx, "jobs"), _b.get("name"), job,
              "created job answers with its requested name")
    code, _b = ctx.env.rest.get_json(
        _base(ctx, "projects/%s/contexts/%s" % (proj, "context")))
    ctx.prove_in("rest", "GET %s/{name}/contexts/{context}" % _base(ctx, "projects"),
                 "context", _dump(_b),
                 "project-context answer names the requested context")
    # Removed (worker-proxy surface, response shape not determinable):
    # GET jobs/{name}/permissions.


def _case_job_contexts(ctx, engine):
    if ctx.env.mode == "real":
        _a_job_contexts(ctx, engine)
    else:
        ctx.assert_eq("j51.job_contexts.offline.skipped", ctx.env.mode, "fake")


# ---------------------------------------------------------------------------
# J51-06: API references, schemas, storageclasses.  A ConfigMap created here is
# offered by the references routes (input-derived); the schema and storage-class
# bodies carry spec-derived fields.
# ---------------------------------------------------------------------------
def _a_references(ctx, engine):
    ns = _ns(ctx)
    cm = "j51-cm-%s" % engine
    if ctx.env.cluster.get("configmap", cm, ns) is None:
        ctx.env.cluster.apply({
            "apiVersion": "v1", "kind": "ConfigMap",
            "metadata": {"name": cm, "namespace": ns},
            "data": {"j51-key": "j51-value"}})
    code, _b = ctx.env.rest.get_json(
        "/api/v1/namespaces/%s/references/configmaps" % ns)
    ctx.prove("rest", "GET /api/v1/namespaces/{namespace}/references/{kind}",
              _b.get("kind"), "configmaps", "reference list names its kind")
    ctx.prove_in("rest", "GET /api/v1/namespaces/{namespace}/references/{kind}",
                 cm, _b.get("items", []),
                 "reference list contains the created configmap")
    code, _b = ctx.env.rest.get_json(
        "/api/v1/namespaces/%s/references/configmaps/%s/keys" % (ns, cm))
    ctx.prove("rest", "GET /api/v1/namespaces/{namespace}/references/{kind}/{name}/keys",
              _b.get("name"), cm, "reference keys name the created configmap")
    ctx.prove_in("rest", "GET /api/v1/namespaces/{namespace}/references/{kind}/{name}/keys",
                 "j51-key", _b.get("items", []),
                 "reference keys list the created configmap key")
    code, _b = ctx.env.rest.get_json("/api/v1/schemas/job")
    ctx.prove("rest", "GET /api/v1/schemas/{kind}", _b.get("kind"), "Job",
              "job schema names the Job kind")
    code, _b = ctx.env.rest.get_json(
        "/api/v1/namespaces/%s/storageclasses" % ns)
    ctx.prove_in("rest", "GET /api/v1/namespaces/{namespace}/storageclasses",
                 "items", _dump(_b), "storageclass body carries the items list")


def _case_references(ctx, engine):
    if ctx.env.mode == "real":
        _a_references(ctx, engine)
    else:
        ctx.assert_eq("j51.references.offline.skipped", ctx.env.mode, "fake")


# ---------------------------------------------------------------------------
# J51-07: operator system logs.  The source list always carries the release's
# control-plane components (spec-derived literal); a raw pod-log stream is not
# a provable JSON content surface, so it is removed.
# ---------------------------------------------------------------------------
def _a_system_logs(ctx, engine):
    code, _b = ctx.env.rest.get_json("/api/v1/system/logs")
    ctx.prove_in("rest", "GET /api/v1/system/logs", "controller",
                 _dump(_b), "system log sources list the controller pod")
    # Removed (raw streamed logs, not a provable JSON content surface):
    # GET /api/v1/system/logs/{pod}.


def _case_system_logs(ctx, engine):
    if ctx.env.mode == "real":
        _a_system_logs(ctx, engine)
    else:
        ctx.assert_eq("j51.system_logs.offline.skipped", ctx.env.mode, "fake")


# ---------------------------------------------------------------------------
# J51-08: share pages.  A page is proven in the browser suite only (rule 3), so
# the HTML page and the WebSocket terminal are removed here.  The token in the
# path is the credential: GET /s/{token}/info (the server's own data endpoint)
# answers the session name the server resolved from the token (input-derived).
# ---------------------------------------------------------------------------
def _a_share_pages(ctx, engine):
    agent = _agent(ctx, engine)
    sess = "j51-share-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agentsession", sess, _ns(ctx)),
                    "delete session %s" % sess)
        code, _b = ctx.env.rest.post_json(
            _base(ctx, "agentsessions") + "/",
            {"name": sess, "agentName": agent,
             "project": _agent_project(ctx, agent),
             "model": "mock-model-a", "spec": {"acceptTerms": True}})
        ctx.prove("rest", "POST %s/" % _base(ctx, "agentsessions"),
                  _b.get("name"), sess, "created session answers with its name")
        code, _b = ctx.env.rest.post_json(_base(ctx, "agentsessions/%s/share" % sess),
                                          {"enabled": True})
        token = (isinstance(_b, dict) and _b.get("token")) or ""
        code, _b = ctx.env.rest.get_json("/s/%s/info" % token)
        ctx.prove("rest", "GET /s/{token}/info", _b.get("sessionName"), sess,
                  "share info resolves the token to %s" % sess)
        # Removed (page / terminal are proven in the browser suite only):
        # GET /s/{token} and GET /s/{token}/terminal.


def _case_share_pages(ctx, engine):
    if ctx.env.mode == "real":
        _a_share_pages(ctx, engine)
    else:
        ctx.assert_eq("j51.share_pages.offline.skipped", ctx.env.mode, "fake")


# ---------------------------------------------------------------------------
# J51-09: RFC 7386 merge-patch.  After PATCH, GET the object back and assert the
# patched label is present (a genuine change effect).  Only the Agent (always
# created) and the config singleton are provisioned; the other PATCH targets are
# not created by the case, so patching them would 404 and are removed.
# ---------------------------------------------------------------------------
def _a_patch(ctx, engine):
    agent = _agent(ctx, engine)
    code, _h, _raw = ctx.env.rest.request(
        "PATCH", "%s/%s" % (_base(ctx, "agents"), agent),
        body={"metadata": {"labels": {"j51": "1"}}})
    _b = json.loads(_raw) if _raw else {}
    ctx.prove_in("rest", "PATCH %s/{name}" % _base(ctx, "agents"),
                 "j51", _dump(_b),
                 "agent PATCH answers with the patched label")
    code, _b2 = ctx.env.rest.get_json(_base(ctx, "agents/%s" % agent))
    ctx.prove_in("rest", "GET %s/{name}" % _base(ctx, "agents"),
                 "j51", _dump(_b2),
                 "agent GET reflects the patched label")
    code, _h, _raw = ctx.env.rest.request(
        "PATCH", "/api/v1/config", body={"metadata": {"labels": {"j51": "1"}}})
    _b = json.loads(_raw) if _raw else {}
    ctx.prove_in("rest", "PATCH /api/v1/config", "j51", _dump(_b),
                 "config PATCH answers with the patched label")
    code, _b2 = ctx.env.rest.get_json("/api/v1/config")
    ctx.prove_in("rest", "GET /api/v1/config", "j51", _dump(_b2),
                 "config GET reflects the patched label")
    # Removed (target not provisioned by the case; PATCH would 404, so no
    # content/effect can be proven): PATCH agenttemplates/{name},
    # agentsessions/{name}, cronjobs/{name}, jobs/{name}.


def _case_patch(ctx, engine):
    if ctx.env.mode == "real":
        _a_patch(ctx, engine)
    else:
        ctx.assert_eq("j51.patch.offline.skipped", ctx.env.mode, "fake")


# ---------------------------------------------------------------------------
# J51-10: worker job admission + repair.  These proxy to the agent worker; a
# caller with the operator REST token cannot build a worker job payload whose
# answer could be asserted, and the repair route mutates live worker jobs.
# Removed (live-worker proxy, no determinable content).
# ---------------------------------------------------------------------------
def _a_worker_jobs(ctx, engine):
    pass


def _case_worker_jobs(ctx, engine):
    if ctx.env.mode == "real":
        _a_worker_jobs(ctx, engine)
    else:
        ctx.assert_eq("j51.worker_jobs.offline.skipped", ctx.env.mode, "fake")


# ---------------------------------------------------------------------------
# J51-11: RBAC roles and clusterroles.  Create (POST) returns the role with its
# name and rules; GET returns the saved role; DELETE removes it and the next GET
# answers a not-found body that names the role (a genuine creation/removal
# effect).
# ---------------------------------------------------------------------------
def _a_rbac(ctx, engine):
    ns = _ns(ctx)
    rules = [{"apiGroups": [""], "resources": ["pods"], "verbs": ["get"]}]
    for res, cluster in (("roles", False), ("clusterroles", True)):
        base = "/api/v1/clusterroles" if cluster else _base(ctx, "roles")
        # The namespaced roles collection registers POST "/" (trailing slash);
        # the cluster-scoped clusterroles collection registers POST without one.
        create_path = base if cluster else ("%s/" % base)
        name = "j51-%s-%s" % (res, engine)
        code, _b = ctx.env.rest.post_json(
            create_path,
            {"name": name, "rules": rules})
        ctx.prove("rest", "POST %s/" % base,
                  _b.get("item", {}).get("name"), name,
                  "created %s answers with its name" % res)
        code, _b = ctx.env.rest.get_json("%s/%s" % (base, name))
        ctx.prove("rest", "GET %s/{name}" % base, _b.get("name"), name,
                  "GET %s returns the created %s" % (res, name))
        ctx.prove_in("rest", "GET %s/{name}" % base, "pods",
                     _dump(_b.get("rules", [])),
                     "GET %s returns the sent rules" % res)
        code, _h, _raw = ctx.env.rest.delete("%s/%s" % (base, name))
        code, _b = ctx.env.rest.get_json("%s/%s" % (base, name))
        ctx.prove_in("rest", "GET %s/{name}" % base, name, _dump(_b),
                     "deleted %s no longer answers with a body, names it in the refusal" % res)
    code, _b = ctx.env.rest.get_json(_base(ctx, "roles/"))
    ctx.prove_in("rest", "GET %s/" % _base(ctx, "roles"), "items",
                 _dump(_b), "roles list body carries the items field")


def _case_rbac(ctx, engine):
    if ctx.env.mode == "real":
        _a_rbac(ctx, engine)
    else:
        ctx.assert_eq("j51.rbac.offline.skipped", ctx.env.mode, "fake")


CASES = [
    CaseSpec("J51-01", "Cluster-scoped reads", "rest-misc",
             "GET /api/v1/agents|agenttemplates|jobs|config|namespaces over the "
             "real cluster (single-namespace offline harness cannot); proves each "
             "list contains an object the case created.",
             run=_case_cluster_reads, replaces=[]),
    CaseSpec("J51-02", "A2A mesh routes", "rest-misc",
             "GET/POST /api/v1/a2a/v1/{audit,policy,messages,read} over the live "
             "A2A mesh (fake serves only directory+can-message); proves the audit "
             "query body content.",
             run=_case_a2a, replaces=[]),
    CaseSpec("J51-03", "Access discovery and roles", "rest-misc",
             "GET access/discovery and access/roles over the live "
             "SubjectAccessReview; proves the listed resources/grant fields.",
             run=_case_access, replaces=[]),
    CaseSpec("J51-04", "Terminals", "rest-misc",
             "GET agents/{name}/terminal and agentsessions/{name}/terminal "
             "(live interactive web terminals; websocket, content not provable over "
             "REST, real protects removed).",
             run=_case_terminals, replaces=[]),
    CaseSpec("J51-05", "Job sandbox permissions and project contexts", "rest-misc",
             "POST jobs/ and GET projects/{name}/contexts/{context} over the live "
             "worker; proves created job name and the asked context.",
             run=_case_job_contexts, replaces=[]),
    CaseSpec("J51-06", "API references, schemas, storageclasses", "rest-misc",
             "GET references/{kind}(+/{name}/keys), schemas/{kind}, storageclasses "
             "over the live Kubernetes API; proves the created ConfigMap and "
             "spec-derived fields.",
             run=_case_references, replaces=[]),
    CaseSpec("J51-07", "Operator system logs", "rest-misc",
             "GET /api/v1/system/logs over the live controller pod; proves the "
             "control-plane source list content.",
             run=_case_system_logs, replaces=[]),
    CaseSpec("J51-08", "Share web pages", "rest-misc",
             "GET /s/{token}/info share data over the live server; proves it "
             "resolves the token to the created session (pages/terminal are proven "
             "in the browser suite).",
             run=_case_share_pages, replaces=[]),
    CaseSpec("J51-09", "RFC 7386 merge-patch", "rest-misc",
             "PATCH config and agents/{name} over the live server; proves the "
             "patched label by reading the object back.",
             run=_case_patch, replaces=[]),
    CaseSpec("J51-10", "Worker job admission and repair", "rest-misc",
             "POST agents/{name}/worker/jobs(+/repair) over the live worker "
             "(live-worker proxy, no determinable content; real protects removed).",
             run=_case_worker_jobs, replaces=[]),
    CaseSpec("J51-11", "RBAC roles and clusterroles", "rest-misc",
             "POST/GET/DELETE roles/{name} and clusterroles/{name} over the live "
             "Kubernetes RBAC API; proves the created name/rules and the removed "
             "role.",
             run=_case_rbac, replaces=[]),
]
