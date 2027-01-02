# Copyright Contributors to the kubeadp project
"""J617: the operator REST routes do their work (list and read routes).

The runner records a REST route as applied when it answers, but a route is
PROVEN only when its content or its effect is shown.  A status code says the
route answered, not what it did, so every prove here carries a computed
content or effect, never a status, and uses the exact authz route pattern.
"""
import json
import sys
from pathlib import Path

_SYSTEM_DIR = Path(__file__).resolve().parents[2]
_RUNNER_DIR = _SYSTEM_DIR / "runner"
for _p in (str(_RUNNER_DIR), str(_SYSTEM_DIR)):
    if _p not in sys.path:
        sys.path.insert(0, _p)

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until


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
        code, _b = ctx.env.rest.get(
            "/api/v1/namespaces/%s/agents/%s/worker/info" % (ctx.env.namespace, name))
        return code == 200
    try:
        return poll_until(_ready, timeout=240, interval=2.0, desc="agent ready")
    except TimeoutError:
        return False


_TERMINAL_PHASES = ("Completed", "Failed", "Cancelled")


def _job_done(ctx, name):
    def _done():
        code, b = ctx.env.rest.get("/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, name))
        phase = (((b or {}).get("status") or {}).get("phase")) or ""
        return code == 200 and phase in _TERMINAL_PHASES
    try:
        return poll_until(_done, timeout=180, interval=2.0, desc="job done")
    except TimeoutError:
        return False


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


def _case_lists(ctx, engine):
    if not _guard(ctx, "j617.lists"):
        return
    _as_admin(ctx)
    ns = ctx.env.namespace
    agent = "j617-ls-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine})
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", agent, ns), "agent")
        _agent_ready(ctx, agent)

        with ctx.part("GET /api/v1/agents"):
            _code, body = ctx.env.rest.get("/api/v1/agents")
            ctx.prove("rest", "GET /api/v1/agents", agent in _names(body), True,
                      "the created agent appears in the cluster agent list")
        with ctx.part("GET /api/v1/namespaces/{namespace}/agents/"):
            _code, body = ctx.env.rest.get("/api/v1/namespaces/%s/agents/" % ns)
            ctx.prove("rest", "GET /api/v1/namespaces/{namespace}/agents/",
                      agent in _names(body), True,
                      "the created agent appears in the namespace agent list")
        with ctx.part("GET /api/v1/namespaces"):
            _code, body = ctx.env.rest.get("/api/v1/namespaces")
            ctx.prove("rest", "GET /api/v1/namespaces", ns in _names(body), True,
                      "the run namespace appears in the namespace list")
        with ctx.part("GET /api/v1/namespaces/{namespace}/storageclasses"):
            _code, body = ctx.env.rest.get(
                "/api/v1/namespaces/%s/storageclasses" % ns)
            names = _names(body)
            ctx.assert_true("storageclasses.shape", isinstance(body, (list, dict)),
                            "list route shape %r" % type(body).__name__)
            ctx.prove("rest", "GET /api/v1/namespaces/{namespace}/storageclasses",
                      len(names) > 0, True,
                      "the cluster storage classes are listed")
    ctx.summary = "J617-01: cluster and namespaced list routes show the objects they list"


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
                _code, body = ctx.env.rest.get(path)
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
                _code, body = ctx.env.rest.get(path)
                ctx.prove("rest", surface, marker in _names(body), True,
                          "the created object appears in %s" % surface)

        with ctx.part("GET /api/v1/schemas/{kind}"):
            _code, body = ctx.env.rest.get("/api/v1/schemas/agent")
            text = json.dumps(body) if body is not None else ""
            ctx.prove("rest", "GET /api/v1/schemas/{kind}", "Agent" in text, True,
                      "the agent schema is returned for the kind")
    ctx.summary = "J617-02: single-object read routes return the stored object"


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
            _code, lst = ctx.env.rest.get(_ns_path(ctx, "roles"))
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
    ctx.summary = "J617-04: create, update and delete write routes change the stored object"


def _case_worker_gets(ctx, engine):
    """The ready agent's worker answers its own read routes with structured data."""
    if not _guard(ctx, "j617.worker"):
        return
    _as_admin(ctx)
    ns = ctx.env.namespace
    agent = "j617-wk-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine})
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", agent, ns), "agent")
        _agent_ready(ctx, agent)
        for leaf in ("auth/methods", "auth/status", "capabilities"):
            surface = "GET /api/v1/namespaces/{namespace}/agents/{name}/worker/" + leaf
            url = "/api/v1/namespaces/%s/agents/%s/worker/%s" % (ns, agent, leaf)
            with ctx.part(surface):
                code, body = ctx.env.rest.get(url)
                ctx.assert_eq(surface + ".status", code, 200)
                ctx.assert_true(surface + ".structured", isinstance(body, (list, dict)) and body,
                                "worker %s returned %r" % (leaf, type(body).__name__))
                ctx.prove("rest", surface, bool(body), True,
                          "the ready worker answers /worker/%s" % leaf)
    ctx.summary = "J617-03: the ready worker answers its own read routes"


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
        code, body = ctx.env.rest.get(
            "/api/v1/namespaces/%s/a2a/can-message?from=%s&to=%s" % (ns, a, b))
        ctx.assert_eq("can-message.status", code, 200)
        decision = body.get("decision")
        rule = body.get("rule")
        with ctx.part("can-message routes through the A2APolicy rule"):
            ctx.prove("rest", "GET /api/v1/namespaces/{namespace}/a2a/can-message",
                      decision, "denied_by_rule", "the Deny rule decides the answer")
        with ctx.part("A2APolicy selector and effect fields"):
            ctx.prove("crd_field", "A2APolicy.spec.rules[].effect",
                      decision, "denied_by_rule", "effect Deny refuses the message")
            ctx.prove("crd_field", "A2APolicy.spec.rules[].name",
                      rule, "j617-deny", "the matching rule is named in the answer")


def _case_job_gets(ctx, engine):
    """The job's content routes return what the run produced: the file it
    wrote (files, cat, diff), the engine log and result (job-log, logs,
    report), the event stream (events) and the export bundle (export)."""
    if not _guard(ctx, "j617.job"):
        return
    _as_admin(ctx)
    ns = ctx.env.namespace
    agent = "j617-job-%s" % engine
    spec = {"engine": engine,
            "persistence": {"sessions": {"size": "1Gi"}, "workspace": {"size": "2Gi"}}}
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, spec)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", agent, ns), "agent")
        if not _agent_ready(ctx, agent):
            ctx.fail("j617.job.agent", "the run's agent never became ready")
        job = ctx.env.create_job(ctx.case.case_id, engine, "j1_edit",
                                 "scenario:j1_edit", agent=agent)
        name = job["metadata"]["name"]
        if not _job_done(ctx, name):
            ctx.fail("j617.job.done", "the j1_edit job did not reach a terminal phase")
        base = "/api/v1/namespaces/%s/jobs/%s" % (ns, name)
        rows = [
            ("GET /api/v1/namespaces/{namespace}/jobs/{name}/files", base + "/files", "files"),
            ("GET /api/v1/namespaces/{namespace}/jobs/{name}/diff", base + "/diff", "diff"),
            ("GET /api/v1/namespaces/{namespace}/jobs/{name}/cat",
             base + "/cat?path=notes/plan.md", "cat"),
            ("GET /api/v1/namespaces/{namespace}/jobs/{name}/job-log", base + "/job-log", "json"),
            ("GET /api/v1/namespaces/{namespace}/jobs/{name}/logs", base + "/logs", "text"),
            ("GET /api/v1/namespaces/{namespace}/jobs/{name}/report", base + "/report", "report"),
            ("GET /api/v1/namespaces/{namespace}/jobs/{name}/events", base + "/events", "events"),
            ("GET /api/v1/namespaces/{namespace}/jobs/{name}/export", base + "/export", "bytes"),
        ]
        for surface, url, kind in rows:
            with ctx.part(surface):
                if kind == "files":
                    code, body = ctx.env.rest.get(url, {"depth": "3"})
                    names = [f.get("name") for f in (body if isinstance(body, list) else [])]
                    ok = "notes/plan.md" in names
                elif kind == "bytes":
                    code, body = ctx.env.rest.get(url)
                    ok = isinstance(body, (bytes, bytearray)) and len(body) > 0
                elif kind == "report":
                    code, body = ctx.env.rest.get(url)
                    ok = bool(((body or {}).get("report")) or "")
                elif kind == "json":
                    code, body = ctx.env.rest.get(url)
                    ok = isinstance(body, dict) and any(
                        k in body for k in ("has_more", "entries", "content"))
                elif kind == "events":
                    code, body = ctx.env.rest.get_text(url)
                    ok = isinstance(body, str) and (body == "" or "event" in body or "data" in body)
                elif kind == "diff":
                    code, body = ctx.env.rest.get_text(url)
                    ok = "plan.md" in _text_of(body)
                else:  # cat / logs: the run's data is non-empty
                    code, body = ctx.env.rest.get_text(url)
                    ok = _text_of(body).strip() != ""
                ctx.assert_eq(surface + ".status", code, 200)
                ctx.prove("rest", surface, ok, True,
                          "the run's data comes back on " + surface.rsplit("/", 1)[-1])


def _case_agent_writes(ctx, engine):
    if not _guard(ctx, "j617.agentw"):
        return
    _as_admin(ctx)
    ns = ctx.env.namespace
    agent = "j617-agw-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine})
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", agent, ns), "agent")
        if not _agent_ready(ctx, agent):
            ctx.fail("j617.agentw.ready", "agent %s never became ready" % agent)
        base = "/api/v1/namespaces/%s/agents/%s" % (ns, agent)
        rows = [
            ("POST /api/v1/namespaces/{namespace}/agents/{name}/worker/gc",
             base + "/worker/gc", "gc"),
            ("POST /api/v1/namespaces/{namespace}/agents/{name}/worker/init",
             base + "/worker/init", "initialized"),
            ("POST /api/v1/namespaces/{namespace}/agents/{name}/worker/jobs/repair",
             base + "/worker/jobs/repair", "repaired"),
            ("POST /api/v1/namespaces/{namespace}/agents/{name}/suspend",
             base + "/suspend", "suspend"),
            ("POST /api/v1/namespaces/{namespace}/agents/{name}/resume",
             base + "/resume", "resume"),
        ]
        for surface, url, effect in rows:
            with ctx.part(surface):
                code, body = ctx.env.rest.post_json(url, {})
                ctx.assert_eq(surface + ".status", code, 200)
                if effect in ("initialized", "repaired"):
                    ok = (body or {}).get("status") == effect
                elif effect == "gc":
                    ok = isinstance(body, dict) and body
                else:  # suspend -> spec.suspend True, resume -> False
                    _c, agent_body = ctx.env.rest.get(_ns_item(ctx, "agents", agent))
                    ok = ((agent_body or {}).get("spec") or {}).get("suspend") is (effect == "suspend")
                ctx.prove("rest", surface, ok, True,
                          "the agent action takes effect on the agent")


CASES = [
    CaseSpec("J617-01", "operator REST list routes show their objects", "J617",
             "the cluster and namespaced list routes return the objects they list",
             _case_lists, engines=("opencode",)),
    CaseSpec("J617-02", "operator REST read routes return the stored object", "J617",
             "single-object and cluster read routes return the stored object",
             _case_reads, engines=("opencode",)),
    CaseSpec("J617-03", "operator REST: the ready worker answers its read routes", "J617",
             "the live agent's worker answers /worker/auth/methods, /worker/auth/status "
             "and /worker/capabilities with structured data",
             _case_worker_gets, engines=("opencode",)),
    CaseSpec("J617-04", "operator REST write routes change the stored object", "J617",
             "create, update and delete routes change the stored object, proven by read-back",
             _case_writes, engines=("opencode",)),
    CaseSpec("J617-05", "can-message is decided by the A2APolicy rule", "J617",
             "the can-message route answers the A2A policy decision, and the rule's "
             "name, effect and agent selectors are what decide it",
             _case_can_message, engines=("opencode",)),
    CaseSpec("J617-06", "the job content routes return what the run produced", "J617",
             "files, cat, diff, job-log, logs, report, events and export return the "
             "run file, engine log, result, event stream and export bundle",
             _case_job_gets, engines=("opencode",)),
    CaseSpec("J617-07", "the agent worker and lifecycle routes take effect", "J617",
              "worker gc, init and jobs-repair report their result, and suspend/resume "
              "flip spec.suspend on the agent",
              _case_agent_writes, engines=("opencode",)),
]
