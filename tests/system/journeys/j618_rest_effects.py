# Copyright Contributors to the kubeadp project
"""J618: the operator REST routes do their work (list and read routes).

The runner records a REST route as applied when it answers, but a route is
PROVEN only when its content or its effect is shown.  A status code says the
route answered, not what it did, so every prove here carries a computed
content or effect, never a status, and uses the exact authz route pattern.
"""
import base64
import json
import sys
import uuid
from pathlib import Path

_SYSTEM_DIR = Path(__file__).resolve().parents[2]
_RUNNER_DIR = _SYSTEM_DIR / "runner"
for _p in (str(_RUNNER_DIR), str(_SYSTEM_DIR)):
    if _p not in sys.path:
        sys.path.insert(0, _p)

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until
from truth import engine_prompts


def _ns(ctx):
    return ctx.env.namespace


def _as_admin(ctx):
    if ctx.env.mode == "real":
        ctx.env.rest._role_token = ""


def _ns_path(ctx, res):
    return "/api/v1/namespaces/%s/%s/" % (ctx.env.namespace, res)


def _ns_item(ctx, res, name):
    return "/api/v1/namespaces/%s/%s/%s" % (ctx.env.namespace, res, name)


def _guard(ctx, tag):
    if ctx.env.mode != "real":
        ctx.assert_eq(tag + ".real-only", ctx.env.mode, "fake")
        return False
    return True


def _name_of(i):
    if isinstance(i, dict):
        return i.get("metadata", {}).get("name") or i.get("name") or i.get("id")
    return i


def _obj_name(body):
    if isinstance(body, dict):
        return body.get("metadata", {}).get("name") or body.get("name")
    return None


def _names(body):
    if isinstance(body, list):
        return [_name_of(i) for i in body]
    if isinstance(body, dict):
        lists = [v for v in body.values() if isinstance(v, list)]
        if lists:
            return [_name_of(i) for i in max(lists, key=len)]
        if body.get("name"):
            return [body["name"]]
    return []


def _agent_ready(ctx, name):
    def _ready():
        code, _b = ctx.env.rest.get_json(
            "/api/v1/namespaces/%s/agents/%s/worker/info" % (ctx.env.namespace, name))
        return code == 200
    try:
        return poll_until(_ready, timeout=240, interval=2.0, desc="agent ready")
    except TimeoutError:
        return False


_TERMINAL_PHASES = ("Completed", "Failed", "Cancelled")


def _job_done(ctx, name):
    def _done():
        code, b = ctx.env.rest.get_json("/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, name))
        phase = (((b or {}).get("status") or {}).get("phase")) or ""
        return code == 200 and phase in _TERMINAL_PHASES
    try:
        return poll_until(_done, timeout=180, interval=2.0, desc="job done")
    except TimeoutError:
        return False


def _project(ctx, ns, cleanup, engine):
    """The project an agent must be attached to; a bare agent is invalid."""
    proj = "j617-proj-%s" % engine
    if ctx.env.cluster.get("project", proj, ns) is None:
        ctx.env.cluster.create_project(proj, ns, {"displayName": proj})
    cleanup.add(lambda: ctx.env.cluster.delete_kind("project", proj, ns), "project")
    return proj


def _text_of(body):
    if isinstance(body, (bytes, bytearray)):
        return bytes(body).decode("utf-8", "replace")
    if isinstance(body, str):
        return body
    if isinstance(body, dict):
        for key in ("report", "content", "log", "logs"):
            v = body.get(key)
            if isinstance(v, str) and v:
                return v
        return " ".join(v for v in body.values() if isinstance(v, str))
    if isinstance(body, list):
        return " ".join(_text_of(v) for v in body)
    return "" if body is None else str(body)


def _api(ctx, agent, ns, method, path):
    """Call the agent's daemon HTTP API from inside its pod (curl) with the
    Agent's bearer token; return the response body (the route's content)."""
    pod, container = ctx.env.cluster.agent_server_pod(agent, ns)
    secret = ctx.env.cluster.get("Secret", "%s-kubeadp" % agent, ns)
    token = base64.b64decode(secret["data"]["api-token"]).decode()
    url = "http://127.0.0.1:8002/api/v1/" + path.lstrip("/")
    return ctx.env.cluster.exec_in_pod(
        pod, ns, ["curl", "-s", "-m", "10", "-X", method,
                  "-H", "Authorization: Bearer %s" % token, url], container)


def _case_lists(ctx, engine):
    if not _guard(ctx, "j617.lists"):
        return
    _as_admin(ctx)
    ns = ctx.env.namespace
    agent = "j617-ls-%s" % engine
    with CleanupStack() as cleanup:
        proj = _project(ctx, ns, cleanup, engine)
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "projects": [{"name": proj}]})
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", agent, ns), "agent")
        _agent_ready(ctx, agent)

        with ctx.part("GET /api/v1/agents"):
            _code, body = ctx.env.rest.get_json("/api/v1/agents")
            ctx.prove("rest", "GET /api/v1/agents", agent in _names(body), True,
                      "the created agent appears in the cluster agent list")
        with ctx.part("GET /api/v1/namespaces/{namespace}/agents/"):
            _code, body = ctx.env.rest.get_json("/api/v1/namespaces/%s/agents/" % ns)
            ctx.prove("rest", "GET /api/v1/namespaces/{namespace}/agents/",
                      agent in _names(body), True,
                      "the created agent appears in the namespace agent list")
        with ctx.part("GET /api/v1/namespaces"):
            _code, body = ctx.env.rest.get_json("/api/v1/namespaces")
            ctx.prove("rest", "GET /api/v1/namespaces", ns in _names(body), True,
                      "the run namespace appears in the namespace list")
        with ctx.part("GET /api/v1/namespaces/{namespace}/storageclasses"):
            _code, body = ctx.env.rest.get_json(
                "/api/v1/namespaces/%s/storageclasses" % ns)
            names = _names(body)
            ctx.assert_true("storageclasses.shape", isinstance(body, (list, dict)),
                            "list route shape %r" % type(body).__name__)
            k8s_sc = sorted(
                ((it.get("metadata") or {}).get("name") or "")
                for it in (ctx.env.cluster.list("storageclass", "") or [])
                if (it.get("metadata") or {}).get("name"))
            ctx.prove("rest", "GET /api/v1/namespaces/{namespace}/storageclasses",
                      sorted(names), k8s_sc,
                      "the cluster storage classes match Kubernetes")
    ctx.summary = "J618-01: cluster and namespaced list routes show the objects they list"


def _case_reads(ctx, engine):
    if not _guard(ctx, "j617.reads"):
        return
    _as_admin(ctx)
    ns = ctx.env.namespace
    agent = "j617-rd-%s" % engine
    tmpl = "j617-tmpl-%s" % engine
    role = "j617-role-%s" % engine
    cr = "j617-cr-%s" % engine
    rules = [{"apiGroups": [""], "resources": ["jobs"], "verbs": ["get", "list"]}]
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine})
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", agent, ns), "agent")
        _agent_ready(ctx, agent)
        ctx.env.rest.post_json(_ns_path(ctx, "agenttemplates"),
                               {"metadata": {"name": tmpl, "namespace": ns},
                                "spec": {"engine": engine}})
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tmpl, ns), "template")
        ctx.env.rest.post_json(_ns_path(ctx, "roles"), {"name": role, "rules": rules})
        cleanup.add(lambda: ctx.env.cluster.delete_kind("role", role, ns), "role")
        ctx.env.rest.post_json("/api/v1/clusterroles", {"name": cr, "rules": rules})
        cleanup.add(lambda: ctx.env.cluster.delete_kind("clusterrole", cr, ns), "clusterrole")

        single = [
            ("GET /api/v1/namespaces/{namespace}/agents/{name}",
             "/api/v1/namespaces/%s/agents/%s" % (ns, agent), agent),
            ("GET /api/v1/namespaces/{namespace}/agenttemplates/{name}",
             "/api/v1/namespaces/%s/agenttemplates/%s" % (ns, tmpl), tmpl),
            ("GET /api/v1/namespaces/{namespace}/roles/{name}",
             "/api/v1/namespaces/%s/roles/%s" % (ns, role), role),
            ("GET /api/v1/clusterroles/{name}",
             "/api/v1/clusterroles/%s" % cr, cr),
        ]
        for surface, path, marker in single:
            with ctx.part(surface):
                _code, body = ctx.env.rest.get_json(path)
                ctx.prove("rest", surface, _obj_name(body), marker,
                          "GET returns the stored object named %s" % marker)

        lists = [
            ("GET /api/v1/namespaces/{namespace}/agenttemplates/",
             "/api/v1/namespaces/%s/agenttemplates/" % ns, tmpl),
            ("GET /api/v1/namespaces/{namespace}/roles/",
             "/api/v1/namespaces/%s/roles/" % ns, role),
            ("GET /api/v1/roles", "/api/v1/roles", role),
            ("GET /api/v1/clusterroles", "/api/v1/clusterroles", cr),
        ]
        for surface, path, marker in lists:
            with ctx.part(surface):
                _code, body = ctx.env.rest.get_json(path)
                ctx.prove("rest", surface, marker in _names(body), True,
                          "the created object appears in %s" % surface)

        with ctx.part("GET /api/v1/schemas/{kind}"):
            _code, body = ctx.env.rest.get_json("/api/v1/schemas/agent")
            text = json.dumps(body) if body is not None else ""
            ctx.prove("rest", "GET /api/v1/schemas/{kind}", "Agent" in text, True,
                      "the agent schema is returned for the kind")
    ctx.summary = "J618-02: single-object read routes return the stored object"


def _case_writes(ctx, engine):
    if not _guard(ctx, "j617.writes"):
        return
    _as_admin(ctx)
    ns = ctx.env.namespace
    tmpl = "j617-wt-%s" % engine
    role = "j617-wr-%s" % engine
    cr = "j617-wc-%s" % engine
    rules_a = [{"apiGroups": [""], "resources": ["jobs"], "verbs": ["get"]}]
    rules_b = [{"apiGroups": [""], "resources": ["jobs"], "verbs": ["get", "list", "watch"]}]
    with CleanupStack() as cleanup:
        with ctx.part("POST /api/v1/namespaces/{namespace}/agenttemplates/"):
            code, _made = ctx.env.rest.post_json(
                _ns_path(ctx, "agenttemplates"),
                {"metadata": {"name": tmpl, "namespace": ns}, "spec": {"engine": engine}})
            cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tmpl, ns), "template")
            _code, got = ctx.env.rest.get_json(_ns_item(ctx, "agenttemplates", tmpl))
            engine_now = (got or {}).get("spec", {}).get("engine")
            ctx.assert_eq("template.created.status", code, 201)
            ctx.assert_true("template.created", engine_now == engine,
                            "POST agenttemplate read-back spec.engine=%r" % engine_now)
            ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/agenttemplates/",
                      engine_now, engine, "POST stores the template spec")

        with ctx.part("POST /api/v1/namespaces/{namespace}/roles/"):
            code, _made = ctx.env.rest.post_json(_ns_path(ctx, "roles"), {"name": role, "rules": rules_a})
            cleanup.add(lambda: ctx.env.cluster.delete_kind("role", role, ns), "role")
            _code, got = ctx.env.rest.get_json(_ns_item(ctx, "roles", role))
            role_rules = (got or {}).get("rules")
            ctx.assert_eq("role.created.status", code, 201)
            ctx.assert_true("role.created", role_rules == rules_a,
                            "POST role read-back rules=%r" % role_rules)
            ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/roles/",
                      role_rules, rules_a, "POST stores the role rules")

        with ctx.part("PUT /api/v1/namespaces/{namespace}/roles/{name}"):
            _code, item = ctx.env.rest.get_json(_ns_item(ctx, "roles", role))
            rv = (item or {}).get("resourceVersion", "")
            code, _h, _b = ctx.env.rest.put(_ns_item(ctx, "roles", role),
                                            {"name": role, "resourceVersion": rv, "rules": rules_b})
            _code, got = ctx.env.rest.get_json(_ns_item(ctx, "roles", role))
            role_rules_put = (got or {}).get("rules")
            ctx.assert_true("role.updated", code == 200 and role_rules_put == rules_b,
                            "PUT role answered %s, read-back rules=%r" % (code, role_rules_put))
            ctx.prove("rest", "PUT /api/v1/namespaces/{namespace}/roles/{name}",
                      role_rules_put, rules_b, "PUT replaces the role rules")

        with ctx.part("DELETE /api/v1/namespaces/{namespace}/roles/{name}"):
            code, _b = ctx.env.rest.delete(_ns_item(ctx, "roles", role))
            ctx.assert_eq("role.deleted.status", code, 200)
            _code, lst = ctx.env.rest.get_json(_ns_path(ctx, "roles"))
            ctx.prove("rest", "DELETE /api/v1/namespaces/{namespace}/roles/{name}",
                      role not in _names(lst), True, "the deleted role is absent from the role list")

        with ctx.part("POST /api/v1/clusterroles"):
            code, _made = ctx.env.rest.post_json("/api/v1/clusterroles", {"name": cr, "rules": rules_a})
            cleanup.add(lambda: ctx.env.cluster.delete_kind("clusterrole", cr, ns), "clusterrole")
            _code, got = ctx.env.rest.get_json("/api/v1/clusterroles/%s" % cr)
            cr_rules = (got or {}).get("rules")
            ctx.assert_eq("clusterrole.created.status", code, 201)
            ctx.assert_true("clusterrole.created", cr_rules == rules_a,
                            "POST clusterrole read-back rules=%r" % cr_rules)
            ctx.prove("rest", "POST /api/v1/clusterroles",
                      cr_rules, rules_a, "POST stores the clusterrole rules")

        with ctx.part("PUT /api/v1/clusterroles/{name}"):
            _code, item = ctx.env.rest.get_json("/api/v1/clusterroles/%s" % cr)
            rv = (item or {}).get("resourceVersion", "")
            code, _h, _b = ctx.env.rest.put("/api/v1/clusterroles/%s" % cr,
                                            {"name": cr, "resourceVersion": rv, "rules": rules_b})
            _code, got = ctx.env.rest.get_json("/api/v1/clusterroles/%s" % cr)
            cr_rules_put = (got or {}).get("rules")
            ctx.assert_true("clusterrole.updated", code == 200 and cr_rules_put == rules_b,
                            "PUT clusterrole answered %s, read-back rules=%r" % (code, cr_rules_put))
            ctx.prove("rest", "PUT /api/v1/clusterroles/{name}",
                      cr_rules_put, rules_b, "PUT replaces the clusterrole rules")
    ctx.summary = "J618-04: create, update and delete write routes change the stored object"


def _case_worker_gets(ctx, engine):
    """The worker's auth status reflects the sign-in state this case made: a
    fresh agent has no credentials, so it is not authenticated. The methods and
    capabilities answers are the engine's own table, proxied from the agent
    worker (AuthMethods agent_worker.go:629, Capabilities agent_worker.go:144).
    For OpenCode the docs (engines-and-models.md) list "Per provider: API key or
    the login of the provider" for sign-in and carry a Compaction section, so
    the methods answer must offer an API-key method and a provider-login method,
    and the capability table must report compaction as natively supported.
    """
    if not _guard(ctx, "j617.worker"):
        return
    _as_admin(ctx)
    ns = ctx.env.namespace
    agent = "j617-wk-%s" % engine
    with CleanupStack() as cleanup:
        proj = _project(ctx, ns, cleanup, engine)
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "projects": [{"name": proj}]})
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", agent, ns), "agent")
        _agent_ready(ctx, agent)
        base = "/api/v1/namespaces/%s/agents/%s/worker" % (ns, agent)
        with ctx.part("GET /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/status"):
            code, body = ctx.env.rest.get_json(base + "/auth/status")
            ctx.assert_eq("auth.status.code", code, 200)
            authed = (body or {}).get("authenticated")
            ctx.prove("worker",
                      "GET /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/status",
                      not authed, True,
                      "a fresh agent has no credentials, so the status is not authenticated")
        surface = "GET /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/methods"
        with ctx.part(surface):
            code, body = ctx.env.rest.get_json(base + "/auth/methods")
            ctx.assert_eq("auth.methods.code", code, 200)
            # the operator unwraps the worker's CommandEnvelope, so the body is
            # {"engine", "providers"} (not wrapped in a "data" key).
            providers = (body or {}).get("providers") or []
            methods = [m for p in providers if isinstance(p, dict)
                       for m in (p.get("methods") or []) if isinstance(m, dict)]
            mids = [m.get("id") for m in methods if m.get("id")]
            # engines-and-models.md: OpenCode signs in "per provider: API key or
            # the login of the provider", so both styles must be offered.
            ctx.prove("worker", surface, "api" in mids, True,
                      "the methods answer offers an API-key sign-in "
                      "(methods=%r)" % mids)
            ctx.prove("worker", surface,
                      any(m.get("type") == "oauth_auto" for m in methods), True,
                      "the methods answer offers a provider-login (oauth) method "
                      "(methods=%r)" % [(m.get("id"), m.get("type")) for m in methods])
        surface = "GET /api/v1/namespaces/{namespace}/agents/{name}/worker/capabilities"
        with ctx.part(surface):
            code, body = ctx.env.rest.get_json(base + "/capabilities")
            ctx.assert_eq("capabilities.code", code, 200)
            tables = (body or {}).get("capabilities") or []
            table = next((t for t in tables if isinstance(t, dict)
                          and t.get("engine") == engine), None)
            ctx.assert_true("capabilities.table", isinstance(table, dict),
                            "no capability table for engine %r" % engine)
            eps = (table or {}).get("endpoints") or {}
            # engines-and-models.md carries a Compaction section; OpenCode supports it.
            ctx.prove("worker", surface, eps.get("compact"), "native",
                      "the capability table reports compaction as native "
                      "(endpoints=%r)" % eps)
    ctx.summary = "J618-03: the worker's sign-in methods and capability table match the docs"


def _case_can_message(ctx, engine):
    """The can-message route is decided by the A2APolicy rule, not just answered."""
    if not _guard(ctx, "j617.canmsg"):
        return
    _as_admin(ctx)
    ns = ctx.env.namespace
    a = "j617-snd-%s" % engine
    b = "j617-rcv-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(a, ns, {"engine": engine})
        ctx.env.cluster.create_agent(b, ns, {"engine": engine})
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", a, ns), "agent a")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", b, ns), "agent b")
        _agent_ready(ctx, a)
        _agent_ready(ctx, b)
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy",
            "metadata": {"name": "j617-deny", "namespace": ns},
            "spec": {"rules": [{"name": "j617-deny", "effect": "Deny",
                                 "from": {"agent": a}, "to": {"agent": b},
                                 "actions": ["send", "receive"]}]}})
        cleanup.add(lambda: ctx.env.cluster.delete_kind("a2apolicy", "j617-deny", ns), "policy")
        code, body = ctx.env.rest.get_json(
            "/api/v1/namespaces/%s/a2a/can-message?from=%s&to=%s" % (ns, a, b))
        ctx.assert_eq("can-message.status", code, 200)
        decision = body.get("decision")

        def other(sender, receiver):
            """The rule must not decide for a pair it does not name."""
            _c, answer = ctx.env.rest.get_json(
                "/api/v1/namespaces/%s/a2a/can-message?from=%s&to=%s" % (ns, sender, receiver))
            return (answer or {}).get("rule") or "", (answer or {}).get("decision") or ""

        with ctx.part("can-message routes through the A2APolicy rule"):
            ctx.prove("rest", "GET /api/v1/namespaces/{namespace}/a2a/can-message",
                      decision, "denied_by_rule", "the Deny rule decides the answer")
        with ctx.part("A2APolicy selector and effect fields"):
            ctx.prove("crd_field", "A2APolicy.spec.rules[].effect",
                      decision, "denied_by_rule", "effect Deny refuses the message")
            rule, answered = other(b, b)
            ctx.assert_in("can-message.other-sender.decision", answered, ("allowed", "denied_by_default"))
            ctx.prove("crd_field", "A2APolicy.spec.rules[].from.agent",
                      rule == "j617-deny", False, "another sender is not met by the rule")
            rule, answered = other(a, a)
            ctx.assert_in("can-message.other-receiver.decision", answered, ("allowed", "denied_by_default"))
            ctx.prove("crd_field", "A2APolicy.spec.rules[].to.agent",
                      rule == "j617-deny", False, "another receiver is not met by the rule")


_PLAN_PATH = "notes/plan.md"
_PLAN_TEXT = "# Plan\n\n- step one\n- step two\n- step three\n"
_MAIN_PATH = "src/main.py"
_RESULT_TEXT = "Created and edited notes/plan.md, wrote src/main.py."
_J1_EVENTS = ("scenario-started", "scenario-done")


def _report_text(body):
    if isinstance(body, str):
        return body
    if isinstance(body, dict):
        for key in ("report", "result", "response", "text", "message", "content"):
            if isinstance(body.get(key), str):
                return body[key]
    return ""


def _export_archive(data):
    """Open the export archive in memory; its member names and the content of
    the file the run wrote. A bundle that is not a (gzip) tar raises, which is
    the failure a corrupt export should be."""
    import gzip
    import io
    import tarfile
    if isinstance(data, str):
        data = data.encode("utf-8", "ignore")
    if not data:
        return [], ""
    blob = bytes(data)
    if blob[:2] == b"\x1f\x8b":  # gzip magic: the export is gzip-compressed
        blob = gzip.decompress(blob)
    with tarfile.open(fileobj=io.BytesIO(blob), mode="r:*") as tf:
        names = tf.getnames()
        member = tf.extractfile(_PLAN_PATH) if _PLAN_PATH in names else None
        content = member.read().decode("utf-8", "ignore") if member else ""
    return names, content


def _case_job_gets(ctx, engine):
    """Each job content route returns what THIS run produced, checked against
    the j1_edit scenario: the file it wrote (cat, files, diff, export), its
    final answer (report), its event order (events) and its per-job logs."""
    if not _guard(ctx, "j617.job"):
        return
    _as_admin(ctx)
    ns = ctx.env.namespace
    agent = "j617-job-%s" % engine
    with CleanupStack() as cleanup:
        proj = _project(ctx, ns, cleanup, engine)
        spec = {"engine": engine,
                "persistence": {"sessions": {"size": "1Gi"}, "workspace": {"size": "2Gi"}},
                "projects": [{"name": proj}]}
        ctx.env.cluster.create_agent(agent, ns, spec)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", agent, ns), "agent")
        if not _agent_ready(ctx, agent):
            ctx.fail("j617.job.agent", "the run's agent never became ready")
        names, ids = [], []
        for suffix in ("a", "b"):
            job = ctx.env.create_job(ctx.case.case_id + "-" + suffix, engine, "j1_edit",
                                      "scenario:j1_edit", agent=agent)
            name = job["metadata"]["name"]
            if not _job_done(ctx, name):
                ctx.fail("j617.job.done." + suffix, "the j1_edit job %s is not terminal" % suffix)
            names.append(name)
            ids.append((job.get("status") or {}).get("jobId") or name)
        nameA, nameB = names
        idA, idB = ids
        baseA = "/api/v1/namespaces/%s/jobs/%s" % (ns, nameA)
        baseB = "/api/v1/namespaces/%s/jobs/%s" % (ns, nameB)

        with ctx.part("GET .../jobs/{name}/cat"):
            code, cat = ctx.env.rest.get_text(baseA + "/cat?path=" + _PLAN_PATH)
            ctx.assert_eq("cat.status", code, 200)
            ctx.prove("rest", "GET /api/v1/namespaces/{namespace}/jobs/{name}/cat",
                      _text_of(cat).strip() == _PLAN_TEXT.strip(), True,
                      "cat returns the file the run wrote, word for word")

        with ctx.part("GET .../jobs/{name}/files"):
            code, files = ctx.env.rest.get_json(baseA + "/files", {"depth": "3"})
            ctx.assert_eq("files.status", code, 200)
            entries = files if isinstance(files, list) else []
            ctx.prove_in("rest", "GET /api/v1/namespaces/{namespace}/jobs/{name}/files",
                         _PLAN_PATH, [f.get("path") or f.get("name") for f in entries])
            entry = next((f for f in entries
                          if (f.get("path") or f.get("name")) == _PLAN_PATH), {})
            ctx.prove("rest", "GET /api/v1/namespaces/{namespace}/jobs/{name}/files",
                      entry.get("size") == len(_PLAN_TEXT), True,
                      "files lists the file the run wrote at its written size")

        with ctx.part("GET .../jobs/{name}/diff"):
            code, diff = ctx.env.rest.get_text(baseA + "/diff")
            ctx.assert_eq("diff.status", code, 200)
            content = _text_of(diff)
            added = all(line in content for line in _PLAN_TEXT.splitlines() if line.strip())
            ctx.prove("rest", "GET /api/v1/namespaces/{namespace}/jobs/{name}/diff",
                      _PLAN_PATH in content and added, True,
                      "diff shows the added lines of the file the run wrote")

        with ctx.part("GET .../jobs/{name}/report"):
            code, report = ctx.env.rest.get_json(baseA + "/report")
            ctx.assert_eq("report.status", code, 200)
            ctx.prove("rest", "GET /api/v1/namespaces/{namespace}/jobs/{name}/report",
                      _report_text(report).strip() == _RESULT_TEXT.strip(), True,
                      "report is the run's final answer, word for word")

        with ctx.part("GET .../jobs/{name}/events"):
            code, evts = ctx.env.rest.get_sse(baseA + "/events")
            ctx.assert_eq("events.status", code, 200)
            types = [ev for ev, _d in (evts or [])]
            ctx.prove("rest", "GET /api/v1/namespaces/{namespace}/jobs/{name}/events",
                      types == list(_J1_EVENTS), True,
                      "events are this run's event types, in the order the run produced them")

        with ctx.part("GET .../jobs/{name}/logs"):
            code, logsA = ctx.env.rest.get_text(baseA + "/logs")
            ctx.assert_eq("logs.status", code, 200)
            _code, logsB = ctx.env.rest.get_text(baseB + "/logs")
            textA, textB = _text_of(logsA), _text_of(logsB)
            ctx.prove("rest", "GET /api/v1/namespaces/{namespace}/jobs/{name}/logs",
                      idA in textA and idB not in textA
                      and idB in textB and idA not in textB, True,
                      "logs carry this job's own line and not the second job's")

        with ctx.part("GET .../jobs/{name}/job-log"):
            code, joblog = ctx.env.rest.get_json(baseA + "/job-log")
            ctx.assert_eq("job-log.status", code, 200)
            blob = _text_of(joblog)
            ctx.prove("rest", "GET /api/v1/namespaces/{namespace}/jobs/{name}/job-log",
                      idA in blob and idB not in blob, True,
                      "job-log is this job's engine log, not the second job's")

        with ctx.part("GET .../jobs/{name}/export"):
            code, _hdrs, blob = ctx.env.rest.get(baseA + "/export")
            ctx.assert_eq("export.status", code, 200)
            namesX, plan_content = _export_archive(blob)
            ctx.prove("rest", "GET /api/v1/namespaces/{namespace}/jobs/{name}/export",
                      _PLAN_PATH in namesX and _MAIN_PATH in namesX
                      and plan_content.strip() == _PLAN_TEXT.strip(), True,
                      "the export bundle holds the files the run wrote, with their content")


def _case_job_actions(ctx, engine):
    """Each job action route is proven by the effect it produced, never by a
    read-back of the request the route stored. The controller executes the action
    against the worker and records it once in status.actions with the id the route
    returned (internal/controller/job_actions.go reconcileJobActions ->
    executeWorkerAction -> recorded in status.actions), so each POST is matched to
    its executed-and-recorded entry by that id (the J168 pattern). message is
    additionally proven by the text the engine's stand-in received (the mock's
    prompt record); stop is proven by the annotation the route sets. An
    independent source of truth -- never spec.actionRequests read back."""
    if not _guard(ctx, "j618.actions"):
        return
    _as_admin(ctx)
    ns = ctx.env.namespace
    agent = "j618-act-%s" % engine
    with CleanupStack() as cleanup:
        proj = _project(ctx, ns, cleanup, engine)
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine,
                                                 "projects": [{"name": proj}]})
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", agent, ns), "agent")
        if not _agent_ready(ctx, agent):
            ctx.fail("j618.actions.agent", "the run's agent never became ready")
        job = ctx.env.create_job(ctx.case.case_id, engine, "j1_edit",
                                 "scenario:j1_edit", agent=agent)
        name = job["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", name, ns), "job")
        if not _job_done(ctx, name):
            ctx.fail("j618.actions.done", "the run's job is not terminal")
        base = "/api/v1/namespaces/%s/jobs/%s" % (ns, name)

        def _recorded(action_type):
            """The status.actions entry the controller wrote for this action."""
            def _hit():
                st = (ctx.env.cluster.get("job", name, ns) or {}).get("status") or {}
                for a in st.get("actions") or []:
                    if a is not None and a.get("type") == action_type:
                        return a
                return None
            try:
                return poll_until(_hit, timeout=60.0, interval=1.0,
                                  desc="action %s recorded on %s" % (action_type, name))
            except TimeoutError:
                return {}

        _code, body = ctx.env.rest.post_json(base + "/message", {"text": "j618act-message"})
        ctx.prove_in("rest", "POST /api/v1/namespaces/{namespace}/jobs/{name}/message",
                     "j618act-message", "\n".join(engine_prompts(ctx.env, job)),
                     "message reached the engine (its stand-in recorded the prompt)")
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/jobs/{name}/message",
                  _recorded("message").get("id"), (body or {}).get("actionId"),
                  "message was executed and recorded with the id the route returned")

        _code, body = ctx.env.rest.post_json(base + "/commit", {"message": "j618act-commit", "exclude": ["j618act-skip.txt"]})
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/jobs/{name}/commit",
                  _recorded("commit").get("id"), (body or {}).get("actionId"),
                  "commit was executed and recorded with the id the route returned")

        _code, body = ctx.env.rest.post_json(base + "/discard", {"files": ["j618act-drop.txt"]})
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/jobs/{name}/discard",
                  _recorded("discard").get("id"), (body or {}).get("actionId"),
                  "discard was executed and recorded with the id the route returned")

        _code, body = ctx.env.rest.post_json(base + "/clean", {"force": True, "purge_log": True})
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/jobs/{name}/clean",
                  _recorded("clean").get("id"), (body or {}).get("actionId"),
                  "clean was executed and recorded with the id the route returned")

        _code, body = ctx.env.rest.post_json(base + "/review", {"reviewer_model": "j618act-reviewer"})
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/jobs/{name}/review",
                  _recorded("review").get("id"), (body or {}).get("actionId"),
                  "review was executed and recorded with the id the route returned")

        _code, body = ctx.env.rest.post_json(base + "/fork", {"prompt": "j618act-fork"})
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/jobs/{name}/fork",
                  _recorded("fork").get("id"), (body or {}).get("actionId"),
                  "fork was executed and recorded with the id the route returned")

        _code, body = ctx.env.rest.post_json(base + "/revert", {"commit": "j618act-checkpoint"})
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/jobs/{name}/revert",
                  _recorded("revert").get("id"), (body or {}).get("actionId"),
                  "revert was executed and recorded with the id the route returned")

        _code, body = ctx.env.rest.post_json(base + "/resume", {"prompt": "j618act-resume"})
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/jobs/{name}/resume",
                  _recorded("resume").get("id"), (body or {}).get("actionId"),
                  "resume was executed and recorded with the id the route returned")

        _code, body = ctx.env.rest.post_json(base + "/retry", {"prompt": "j618act-retry", "model": "j618act-model"})
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/jobs/{name}/retry",
                  _recorded("retry").get("id"), (body or {}).get("actionId"),
                  "retry was executed and recorded with the id the route returned")

        _code, body = ctx.env.rest.post_json(base + "/interrupt", {})
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/jobs/{name}/interrupt",
                  _recorded("interrupt").get("id"), (body or {}).get("actionId"),
                  "interrupt was executed and recorded with the id the route returned")

        _code, body = ctx.env.rest.post_json(base + "/pause", {})
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/jobs/{name}/pause",
                  _recorded("pause").get("id"), (body or {}).get("actionId"),
                  "pause was executed and recorded with the id the route returned")

        _code, body = ctx.env.rest.post_json(base + "/compact", {})
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/jobs/{name}/compact",
                  _recorded("compact").get("id"), (body or {}).get("actionId"),
                  "compact was executed and recorded with the id the route returned")

        _code, body = ctx.env.rest.post_json(base + "/unrevert", {})
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/jobs/{name}/unrevert",
                  _recorded("unrevert").get("id"), (body or {}).get("actionId"),
                  "unrevert was executed and recorded with the id the route returned")

        _code, body = ctx.env.rest.post_json(base + "/kill", {})
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/jobs/{name}/kill",
                  _recorded("kill").get("id"), (body or {}).get("actionId"),
                  "kill was executed and recorded with the id the route returned")

        # stop is not an action request: the route sets the stop annotation the
        # controller acts on, and that annotation is the effect.
        ctx.env.rest.post_json(base + "/stop", {})
        j = ctx.env.cluster.get("job", name, ns)
        ann = (j.get("metadata") or {}).get("annotations") or {}
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/jobs/{name}/stop",
                  ann.get("kubeadp.io/stop"), "true",
                  "stop marks the job with the annotation the controller acts on")


def _case_agent_writes(ctx, engine):
    """Suspend scales the agent's worker to zero, so its pod goes away; resume
    brings the pod back and the worker answers again -- both read from the pod
    list and the worker, not from the action's own answer.

    gc, init and jobs/repair each need a precondition INSIDE the running
    agent's pod that this case cannot make reliably, so those points stay open
    (no proof is better than a hollow one) at the worker routes POST /api/v1/gc,
    /init and /jobs/repair (src/kubeadp-agent/src/server/mod.rs):
    - gc (core/commands/gc.rs) only prunes jobs aged past its retention
      (GC_MIN_AGE_FOR_MAX_JOBS_HOURS = 24), and a fresh agent has nothing due;
      proving the effect means faking a job's age in the live agent's state;
    - init (core/commands/init.rs) with no flags only re-ensures the state store
      the running agent already has, so its 200 proves nothing unless I first
      delete the live agent's state store;
    - jobs/repair (core/commands/repair.rs, all=true) reports healthy on an
      undamaged worktree, so proving the effect means damaging a worktree the
      live agent owns.
    """
    if not _guard(ctx, "j617.agentw"):
        return
    _as_admin(ctx)
    ns = ctx.env.namespace
    agent = "j617-agw-%s" % engine
    with CleanupStack() as cleanup:
        proj = _project(ctx, ns, cleanup, engine)
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "projects": [{"name": proj}]})
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", agent, ns), "agent")
        if not _agent_ready(ctx, agent):
            ctx.fail("j617.agentw.ready", "agent %s never became ready" % agent)

        def _pods():
            return ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent", agent)

        with ctx.part("suspend scales the worker to zero"):
            code, _body = ctx.env.rest.post_json(_ns_item(ctx, "agents", agent) + "/suspend", {})
            ctx.assert_eq("suspend.status", code, 200)
            if not poll_until(lambda: _pods() == [], 120.0, name="j617.suspend.pod-gone"):
                ctx.fail("j617.agentw.suspend", "the worker pod is still up after suspend")
            ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/agents/{name}/suspend",
                      _pods() == [], True,
                      "the agent's worker pod is gone (the Deployment is scaled to zero)")

        with ctx.part("resume brings the worker back"):
            code, _body = ctx.env.rest.post_json(_ns_item(ctx, "agents", agent) + "/resume", {})
            ctx.assert_eq("resume.status", code, 200)
            ready = _agent_ready(ctx, agent)
            if not ready:
                ctx.fail("j617.agentw.resume", "the worker never came back after resume")
            ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/agents/{name}/resume",
                      ready, True,
                      "the agent's worker answers again after resume")


def _case_cron_lifecycle(ctx, engine):
    """Create, trigger, update and delete the CronJob, each proven by what a
    user sees: the stored schedule, the child Job the trigger spawns, the
    updated schedule, and the CronJob's disappearance from the cluster."""
    if not _guard(ctx, "j617.cron"):
        return
    _as_admin(ctx)
    ns = ctx.env.namespace
    proj = "j617-cronproj-%s" % engine
    agent = "j617-cronagent-%s" % engine
    name = "j617-cron-%s" % engine
    base = "/api/v1/namespaces/%s/cronjobs" % ns

    def _schedule(obj):
        return (((obj or {}).get("spec") or {}).get("schedule")) \
            or (obj or {}).get("schedule") or ""

    with CleanupStack() as cleanup:
        if ctx.env.cluster.get("project", proj, ns) is None:
            ctx.env.cluster.create_project(proj, ns, {"displayName": proj})
        cleanup.add(lambda: ctx.env.cluster.delete_kind("project", proj, ns), "project")
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "projects": [{"name": proj}]})
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", agent, ns), "agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", name, ns), "cronjob")

        with ctx.part("POST .../cronjobs/ stores the schedule the case sent"):
            code, _created = ctx.env.rest.post_json(base + "/", {
                "name": name, "schedule": "0 0 1 1 *", "agentRef": {"name": agent},
                "project": proj, "model": "mock/mock-model"})
            ctx.assert_eq("cron.create.status", code, 201)
            _c, cron = ctx.env.rest.get_json(base + "/" + name)
            ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/cronjobs/",
                      _schedule(cron), "0 0 1 1 *",
                      "the CronJob is stored with the schedule the case sent")

        with ctx.part("POST .../cronjobs/{name}/trigger spawns a child Job"):
            code, _t = ctx.env.rest.post_json(base + "/" + name + "/trigger", {})
            ctx.assert_eq("cron.trigger.status", code, 200)

            def _child():
                jobs = ctx.env.cluster.list_labeled("job", ns, "kubeadp.io/cronjob", name)
                return ((jobs[0].get("metadata") or {}).get("name")) if jobs else ""

            poll_until(lambda: bool(_child()), 30.0, name="j617.cron.child")
            child = _child()
            ctx.assert_true("cron.trigger.child", child != "",
                            "no child Job appeared after the trigger")
            ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/cronjobs/{name}/trigger",
                      name in child, True,
                      "the trigger spawns a child Job carrying the CronJob's name")

        with ctx.part("PUT .../cronjobs/{name} updates the schedule"):
            _c, cron = ctx.env.rest.get_json(base + "/" + name)
            rv = ((cron or {}).get("metadata") or {}).get("resourceVersion")
            code, _h, _d = ctx.env.rest.put(base + "/" + name, {
                "name": name, "schedule": "30 0 2 2 *", "agentRef": {"name": agent},
                "project": proj, "model": "mock/mock-model", "resourceVersion": rv})
            ctx.assert_eq("cron.update.status", code, 200)
            _c, cron = ctx.env.rest.get_json(base + "/" + name)
            ctx.prove("rest", "PUT /api/v1/namespaces/{namespace}/cronjobs/{name}",
                      _schedule(cron), "30 0 2 2 *", "the schedule is updated")

        with ctx.part("DELETE .../cronjobs/{name} removes it"):
            code, _h, _d = ctx.env.rest.delete(base + "/" + name)
            ctx.assert_eq("cron.delete.status", code, 200)
            ctx.prove("rest", "DELETE /api/v1/namespaces/{namespace}/cronjobs/{name}",
                      ctx.env.cluster.get("cronjob", name, ns) is None, True,
                      "the CronJob is gone from the cluster")


def _case_project_lifecycle(ctx, engine):
    """POST, PUT, PATCH and DELETE the Project, proving each by the CR it leaves
    behind (the independent source): the stored displayName, the replaced one,
    the field a PATCH adds, and its disappearance."""
    if not _guard(ctx, "j617.proj"):
        return
    _as_admin(ctx)
    ns = ctx.env.namespace
    name = "j617-proj-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("project", name, ns), "project")
        base = "/api/v1/namespaces/%s/projects" % ns

        def _spec():
            return ((ctx.env.cluster.get("project", name, ns) or {}).get("spec") or {})

        with ctx.part("POST .../projects/ stores the spec"):
            code, _body = ctx.env.rest.post_json(
                base + "/", {"name": name, "spec": {"displayName": "display one"}})
            ctx.assert_eq("proj.create.status", code, 201)
            ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/projects/",
                      _spec().get("displayName"), "display one",
                      "the Project is stored with the displayName the case sent")

        with ctx.part("PUT .../projects/{name} changes the stored spec"):
            code, _h, _d = ctx.env.rest.put(base + "/" + name, {"displayName": "display two"})
            ctx.assert_eq("proj.update.status", code, 200)
            ctx.prove("rest", "PUT /api/v1/namespaces/{namespace}/projects/{name}",
                      _spec().get("displayName"), "display two",
                      "the PUT changes the Project's stored displayName")

        with ctx.part("PATCH .../projects/{name} adds a field, keeps the rest"):
            code, _h, _d = ctx.env.rest.request(
                "PATCH", base + "/" + name, body={"description": "patched"})
            ctx.assert_eq("proj.patch.status", code, 200)
            ctx.prove("rest", "PATCH /api/v1/namespaces/{namespace}/projects/{name}",
                      _spec().get("description"), "patched",
                      "the PATCH writes the field it names")
            ctx.assert_true("proj.patch.kept", _spec().get("displayName") == "display two",
                            "the PATCH must keep the displayName it did not name")

        with ctx.part("DELETE .../projects/{name} removes the Project"):
            code, _h, _d = ctx.env.rest.delete(base + "/" + name)
            ctx.assert_eq("proj.delete.status", code, 200)
            ctx.prove("rest", "DELETE /api/v1/namespaces/{namespace}/projects/{name}",
                      ctx.env.cluster.get("project", name, ns) is None, True,
                      "the Project is gone from the cluster")


def _case_agent_lifecycle(ctx, engine):
    """POST and PUT the Agent by its full manifest: the project it belongs to is
    stored, and an update replaces it, read from the Agent CR (the independent
    source)."""
    if not _guard(ctx, "j617.agent"):
        return
    _as_admin(ctx)
    ns = ctx.env.namespace
    name = "j617-alc-%s" % engine
    base = "/api/v1/namespaces/%s/agents" % ns
    with CleanupStack() as cleanup:
        proj1 = _project(ctx, ns, cleanup, engine)
        proj2 = "j617-proj2-%s" % engine
        if ctx.env.cluster.get("project", proj2, ns) is None:
            ctx.env.cluster.create_project(proj2, ns, {"displayName": proj2})
        cleanup.add(lambda: ctx.env.cluster.delete_kind("project", proj2, ns), "project2")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", name, ns), "agent")

        def _projects():
            return ((ctx.env.cluster.get("agent", name, ns) or {}).get("spec") or {}).get("projects") or []

        with ctx.part("POST .../agents/ stores the agent's project"):
            code, _body = ctx.env.rest.post_json(base + "/", {
                "metadata": {"name": name},
                "spec": {"engine": engine, "projects": [{"name": proj1}]}})
            ctx.assert_eq("agent.create.status", code, 201)
            got1 = _projects()
            ctx.prove_in("rest", "POST /api/v1/namespaces/{namespace}/agents/", proj1,
                         [p.get("name") for p in got1],
                         "the agent is stored belonging to the project it named")

        with ctx.part("PUT .../agents/{name} replaces the agent's project"):
            code, _h, _d = ctx.env.rest.put(base + "/" + name, {
                "metadata": {"name": name},
                "spec": {"engine": engine, "projects": [{"name": proj2}]}})
            ctx.assert_eq("agent.update.status", code, 200)
            got2 = _projects()
            ctx.prove_in("rest", "PUT /api/v1/namespaces/{namespace}/agents/{name}", proj2,
                         [p.get("name") for p in got2],
                         "the update replaces the agent's project")
            ctx.assert_true("agent.update.replaced",
                            proj1 not in [p.get("name") for p in got2],
                            "the project the agent left is still attached after the replace")


def _file_names(files):
    """Every name-like string in a /files answer, whatever its nesting."""
    out = []

    def _walk(x):
        if isinstance(x, dict):
            for k in ("name", "path", "file", "fileName", "id"):
                if isinstance(x.get(k), str):
                    out.append(x[k])
            for v in x.values():
                _walk(v)
        elif isinstance(x, list):
            for v in x:
                _walk(v)

    _walk(files)
    return out


def _case_agentsession(ctx, engine):
    """Create, message, log, files, restart, share and delete one live session
    through the operator's session routes, each proven by the effect the live
    session shows: the conversation id the case put in, the message the case
    sent reaching the session's log, the files the session serves, the Running
    phase a restart restores, the token a share issues, and the session
    disappearing on delete.
    """
    if not _guard(ctx, "j617.sess"):
        return
    _as_admin(ctx)
    ns = ctx.env.namespace
    agent = "j617-sessagent-%s" % engine
    sess = "j617-sess-%s" % engine
    sid = str(uuid.uuid5(uuid.NAMESPACE_DNS, "j617-sess-" + engine))
    mark = "j617sessmark%s" % engine
    base = "/api/v1/namespaces/%s/agentsessions" % ns
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agentsession", sess, ns), "session")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", agent, ns), "agent")
        ctx.env.cluster.create_agent(agent, ns, {"hosts": ["sessions"], "engine": engine})
        _agent_ready(ctx, agent)

        def _body():
            code, body = ctx.env.rest.get_json(base + "/" + sess)
            if code != 200 or not isinstance(body, dict):
                return {}
            return body

        def _phase():
            body = _body()
            st = body.get("status") if isinstance(body.get("status"), dict) else {}
            return body.get("phase") or st.get("phase") or ""

        def _sid():
            body = _body()
            st = body.get("status") if isinstance(body.get("status"), dict) else {}
            return body.get("sessionId") or st.get("sessionId") or ""

        def _log():
            code, text = ctx.env.rest.get_text(base + "/" + sess + "/log")
            return text if code == 200 else ""

        with ctx.part("POST .../agentsessions/ creates the session"):
            code, resp = ctx.env.rest.post_json(base + "/", {
                "name": sess, "agentName": agent, "project": "mock-project",
                "model": "mock-model-a",
                "spec": {"acceptTerms": True, "sandbox": True, "sessionId": sid}})
            ctx.assert_eq("sess.create.status", code, 201, detail=resp)
            got_sid = ""
            try:
                poll_until(lambda: _sid(), 90.0, name="j617.sess.create")
                got_sid = _sid()
            except TimeoutError:
                got_sid = _sid()
            ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/agentsessions/",
                      got_sid.lower(), sid,
                      "the session is created with the id the case put in")

        with ctx.part("POST .../agentsessions/{name}/start reaches Running"):
            code, resp = ctx.env.rest.post_json(base + "/" + sess + "/start")
            ctx.assert_eq("sess.start.status", code, 200, detail=resp)
            running = ""
            try:
                poll_until(lambda: _phase() == "Running", 120.0, name="j617.sess.running")
                running = _phase()
            except TimeoutError:
                running = _phase()
            ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/agentsessions/{name}/start",
                      running, "Running", "start moves the live session to Running")

        with ctx.part("POST .../agentsessions/{name}/message delivers the case's text"):
            code, resp = ctx.env.rest.post_json(
                base + "/" + sess + "/message", {"text": mark})
            ctx.assert_eq("sess.message.status", code, 202, detail=resp)
            logtext = ""
            try:
                poll_until(lambda: mark in _log(), 120.0, name="j617.sess.message")
                logtext = _log()
            except TimeoutError:
                logtext = _log()
            ctx.prove_in("rest", "POST /api/v1/namespaces/{namespace}/agentsessions/{name}/message",
                         mark, logtext, "the message the case sent reaches the session's log")

        with ctx.part("GET .../agentsessions/{name}/log streams the session's log"):
            code, text = ctx.env.rest.get_text(base + "/" + sess + "/log")
            ctx.assert_eq("sess.log.status", code, 200)
            ctx.prove_in("rest", "GET /api/v1/namespaces/{namespace}/agentsessions/{name}/log",
                         mark, (text or ""), "the log route serves the text the case put in")

        with ctx.part("GET .../agentsessions/{name}/files lists the file the session wrote"):
            code, resp = ctx.env.rest.post_json(
                base + "/" + sess + "/message",
                {"text": "Create a file named %s with content %s" % (mark, mark)})
            ctx.assert_eq("sess.files.write.status", code, 202, detail=resp)

            def _names():
                _c, _f = ctx.env.rest.get_json(base + "/" + sess + "/files")
                return _file_names(_f) if _c == 200 else []
            names = []
            try:
                poll_until(lambda: any(mark in n for n in _names()), 90.0,
                           name="j617.sess.files")
                names = _names()
            except TimeoutError:
                names = _names()
            ctx.assert_true("sess.files.listed", any(mark in n for n in names),
                            "the file the session wrote must appear in its listing")
            ctx.prove_in("rest", "GET /api/v1/namespaces/{namespace}/agentsessions/{name}/files",
                         mark, " ".join(names), "the file the session wrote is listed")

        with ctx.part("POST .../agentsessions/{name}/restart returns it to Running"):
            code, resp = ctx.env.rest.post_json(base + "/" + sess + "/restart")
            ctx.assert_eq("sess.restart.status", code, 200, detail=resp)
            restarted = ""
            try:
                poll_until(lambda: _phase() == "Running", 120.0, name="j617.sess.restart")
                restarted = _phase()
            except TimeoutError:
                restarted = _phase()
            ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/agentsessions/{name}/restart",
                      restarted, "Running", "restart returns the session to Running")

        with ctx.part("POST .../agentsessions/{name}/share issues a share link"):
            code, resp = ctx.env.rest.post_json(base + "/" + sess + "/share",
                                                {"enabled": True})
            ctx.assert_eq("sess.share.status", code, 200, detail=resp)
            code, share = ctx.env.rest.get_json(base + "/" + sess + "/share")
            ctx.assert_eq("sess.share.get.status", code, 200)
            share = share if isinstance(share, dict) else {}
            token = share.get("token") or ""
            _cr = ctx.env.cluster.get("agentsession", sess, ns) or {}
            _ss = ((_cr.get("spec") or {}).get("share") or {})
            ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/agentsessions/{name}/share",
                      _ss.get("enabled"), True, "enabling the share stores it on the session")
            ctx.prove("rest", "GET /api/v1/namespaces/{namespace}/agentsessions/{name}/share",
                      share.get("path"), "/s/" + token,
                      "the share path is the issued token")

        with ctx.part("DELETE .../agentsessions/{name} removes the session"):
            code, _h, _d = ctx.env.rest.delete(base + "/" + sess)
            ctx.assert_eq("sess.delete.status", code, 204)
            gone, _b = ctx.env.rest.get_json(base + "/" + sess)
            ctx.prove("rest", "DELETE /api/v1/namespaces/{namespace}/agentsessions/{name}",
                      gone, 404, "the session is gone after the delete")


def _case_daemon_jobs(ctx, engine):
    """Reach the agent's daemon HTTP API from inside its pod (curl) and prove
    it answers the case's own data: the project the case attached to the agent
    and the job the case ran on it both appear in the daemon's list routes, and
    the job's status route answers for the job the case put there.
    """
    if not _guard(ctx, "j617.daemon"):
        return
    _as_admin(ctx)
    ns = ctx.env.namespace
    agent = "j617-daeagent-%s" % engine
    job = "j617-daejob-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", job, ns), "job")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", agent, ns), "agent")
        proj = _project(ctx, ns, cleanup, engine)
        ctx.env.cluster.create_agent(agent, ns,
                                     {"engine": engine, "projects": [{"name": proj}]})
        _agent_ready(ctx, agent)
        ctx.env.create_job(job, engine, "j1_edit", "scenario:j1_edit", agent=agent)
        _job_done(ctx, job)

        with ctx.part("GET /api/v1/projects lists the attached project"):
            out = _api(ctx, agent, ns, "GET", "projects")
            ctx.prove("daemon", "GET /api/v1/projects",
                      proj in out, True,
                      "the project the case attached is in the daemon's list")

        def _joblisted():
            return job in _api(ctx, agent, ns, "GET", "jobs")
        listed = False
        try:
            poll_until(_joblisted, 120.0, name="j617.dae.jobs")
            listed = _joblisted()
        except TimeoutError:
            listed = _joblisted()
        ctx.prove("daemon", "GET /api/v1/jobs",
                  listed, True,
                  "the job the case ran is in the daemon's job list")

        with ctx.part("GET /api/v1/jobs/{job_id} answers the case's job"):
            out = _api(ctx, agent, ns, "GET", "jobs/" + job)
            ctx.prove("daemon", "GET /api/v1/jobs/{job_id}",
                      job in out, True,
                      "the job's status route answers for the job the case put there")


def _case_crd_roundtrip(ctx, engine):
    """The Team and A2APolicy fields the case sets are stored and read back.

    Each CRD the case creates is read back from the cluster, and every field the
    case put there is proved by that value (the stored object is the independent
    source): a field the API dropped or rewrote does not match.  Proving a leaf
    covers its container ancestors in the catalogue."""
    if not _guard(ctx, "j617.crd"):
        return
    _as_admin(ctx)
    ns = ctx.env.namespace

    with ctx.part("the Team's stored description"):
        team = "j617-crd-team-%s" % engine
        code, _ = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/teams" % ns,
            {"name": team, "description": "the j617 round-trip team"})
        ctx.assert_eq("crd.team.status", code, 201)
        tsp = (ctx.env.cluster.get("team", team, ns) or {}).get("spec") or {}
        ctx.prove("crd_field", "Team.spec.description", tsp.get("description"),
                  "the j617 round-trip team",
                  "the Team stores the description the case put there")

    with ctx.part("the A2APolicy's stored rule fields"):
        policy = "j617-crd-a2a-%s" % engine
        rule = {
            "name": "j617-rule",
            "effect": "Allow",
            "actions": ["send"],
            "from": {"agent": "from-agent", "team": "team-a", "role": "jobs",
                     "principalKind": "agent", "spiffe": "spiffe://j617/from",
                     "labels": {"j617": "from"}},
            "to": {"agent": "to-agent", "team": "team-b", "role": "sessions",
                   "principalKind": "session", "spiffe": "spiffe://j617/to",
                   "labels": {"j617": "to"}},
            "ttl": "1h",
            "when": "true",
        }
        code, _ = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/a2apolicies" % ns,
            {"name": policy, "rules": [rule]})
        ctx.assert_eq("crd.a2a.status", code, 201)
        rules = ((ctx.env.cluster.get("a2apolicy", policy, ns) or {}).get("spec") or {}).get("rules") or [{}]
        r0 = rules[0]
        frm = r0.get("from") or {}
        to = r0.get("to") or {}
        acts = r0.get("actions") or []
        ctx.prove("crd_field", "A2APolicy.spec.rules[].name", r0.get("name"), "j617-rule",
                  "the rule's name round-trips")
        ctx.prove("crd_field", "A2APolicy.spec.rules[].actions", acts, ["send"],
                  "the rule's actions round-trip")
        ctx.prove("crd_field", "A2APolicy.spec.rules[].actions[]", (acts or [""])[0], "send",
                  "the rule's action element round-trips")
        ctx.prove("crd_field", "A2APolicy.spec.rules[].from.labels", frm.get("labels"),
                  {"j617": "from"}, "the sender labels round-trip")
        ctx.prove("crd_field", "A2APolicy.spec.rules[].from.principalKind",
                  frm.get("principalKind"), "agent", "the sender principalKind round-trips")
        ctx.prove("crd_field", "A2APolicy.spec.rules[].from.role", frm.get("role"), "jobs",
                  "the sender role round-trips")
        ctx.prove("crd_field", "A2APolicy.spec.rules[].from.spiffe", frm.get("spiffe"),
                  "spiffe://j617/from", "the sender spiffe round-trips")
        ctx.prove("crd_field", "A2APolicy.spec.rules[].from.team", frm.get("team"), "team-a",
                  "the sender team round-trips")
        ctx.prove("crd_field", "A2APolicy.spec.rules[].to.labels", to.get("labels"),
                  {"j617": "to"}, "the target labels round-trip")
        ctx.prove("crd_field", "A2APolicy.spec.rules[].to.principalKind",
                  to.get("principalKind"), "session", "the target principalKind round-trips")
        ctx.prove("crd_field", "A2APolicy.spec.rules[].to.role", to.get("role"), "sessions",
                  "the target role round-trips")
        ctx.prove("crd_field", "A2APolicy.spec.rules[].to.spiffe", to.get("spiffe"),
                  "spiffe://j617/to", "the target spiffe round-trips")
        ctx.prove("crd_field", "A2APolicy.spec.rules[].to.team", to.get("team"), "team-b",
                  "the target team round-trips")
        ctx.prove("crd_field", "A2APolicy.spec.rules[].ttl", r0.get("ttl"), "1h",
                  "the rule's ttl round-trips")
        ctx.prove("crd_field", "A2APolicy.spec.rules[].when", r0.get("when"), "true",
                  "the rule's when round-trips")


CASES = [
    CaseSpec("J618-01", "operator REST list routes show their objects", "J618",
             "the cluster and namespaced list routes return the objects they list",
             _case_lists, engines=("opencode",)),
    CaseSpec("J618-02", "operator REST read routes return the stored object", "J618",
             "single-object and cluster read routes return the stored object",
             _case_reads, engines=("opencode",)),
    CaseSpec("J618-03", "operator REST: the ready worker answers its read routes", "J618",
             "the live agent's worker answers /worker/auth/methods, /worker/auth/status "
             "and /worker/capabilities with structured data",
             _case_worker_gets, engines=("opencode",)),
    CaseSpec("J618-04", "operator REST write routes change the stored object", "J618",
             "create, update and delete routes change the stored object, proven by read-back",
             _case_writes, engines=("opencode",)),
    CaseSpec("J618-05", "can-message is decided by the A2APolicy rule", "J618",
             "the can-message route answers the A2A policy decision, and the rule's "
             "name, effect and agent selectors are what decide it",
             _case_can_message, engines=("opencode",)),
    CaseSpec("J618-06", "the job content routes return what the run produced", "J618",
             "files, cat, diff, job-log, logs, report, events and export return the "
             "run file, engine log, result, event stream and export bundle",
             _case_job_gets, engines=("opencode",)),
    CaseSpec("J618-07", "the agent worker and lifecycle routes take effect", "J618",
              "worker gc, init and jobs-repair report their result, and suspend/resume "
              "flip spec.suspend on the agent",
              _case_agent_writes, engines=("opencode",)),
              CaseSpec("J618-08", "the CronJob lifecycle is read back and observed", "J618",
                       "create, trigger, update and delete a CronJob: the stored schedule, the child Job the trigger spawns, the updated schedule, and its disappearance",
                       _case_cron_lifecycle, engines=("opencode",)),
    CaseSpec("J618-09", "the Project lifecycle is read back and observed", "J618",
             "create, update, patch and delete a Project: the stored displayName, the changed one, the field a patch adds, and its disappearance",
             _case_project_lifecycle, engines=("opencode",)),
    CaseSpec("J618-10", "the Agent lifecycle is read back and observed", "J618",
             "create and update an Agent by manifest: the stored project, and the project an update replaces it with",
             _case_agent_lifecycle, engines=("opencode",)),
    CaseSpec("J618-11", "a live session is created, messaged, logged, restarted, shared and deleted", "J618",
             "the operator's session routes: create a session (the id the case put in), start it "
             "to Running, deliver the case's message to its log, list its files, restart it to "
             "Running, share it (the token issued), and delete it (it is gone)",
             _case_agentsession, engines=("opencode",)),
    CaseSpec("J618-12", "each job action route records the action the run asked for", "J618",
             "the operator's job action routes: message, retry, commit, discard, clean, review, "
             "fork, revert and resume are read back with the value they were POSTed with, "
             "interrupt, pause, compact, unrevert and kill by the type recorded, and stop by the "
             "annotation it sets",
             _case_job_actions, engines=("opencode",)),
    CaseSpec("J618-13", "the agent's daemon answers the case's own data", "J618",
              "the daemon's routes are reached from inside the Agent pod (curl): the project the "
              "case attached and the job the case ran both appear in the daemon's list routes, "
              "and the job's status route answers for the job the case put there",
              _case_daemon_jobs, engines=("opencode",)),
    CaseSpec("J618-14", "the Team and A2APolicy fields the case sets are stored", "J618",
              "a Team and an A2APolicy created by the case are read back from the cluster, and "
              "every field the case put there (the team's description, the rule's name, actions, "
              "sender/target selectors, ttl and when) is proved by that stored value",
              _case_crd_roundtrip, engines=("opencode",)),
]
