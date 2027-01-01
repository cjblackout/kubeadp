"""Journey J603: the organisation's users -- what a grant in the cluster means.

The product authorizes every REST call by a Kubernetes SubjectAccessReview
run as the authenticated identity (internal/server/authz.go,
RouteAuthzTable), so a user's rights are exactly what the cluster grants its
identity. The J41 journey proved the chart's roles (viewer/operator/admin,
bound cluster-wide) and the J12 journey proved the token checks themselves;
this journey proves the remaining shapes of a user on a real cluster, each by
the effect on the objects, not by a status code:

- a user whose role exists in ONE namespace only sees exactly the objects of
  that namespace and gets the documented refusal for every other namespace
  and for the cluster scope (the rights line "sees exactly the objects of its
  namespaces" -- the J41 docstring records that the namespace-scoped persona
  could not be claimed before, because the chart's example roles are
  cluster-wide);
- a user whose grant is a CUSTOM rule set -- not one of the chart's roles --
  may do exactly the granted verbs and gets the documented refusal for every
  action beyond the grant;
- access is what the binding grants: remove the RoleBinding and the same
  token is refused at once, return the binding and it works again (the rights
  line "loses access at once when its binding is removed");
- a token renewed in the middle of an action does not interrupt the work
  done with the earlier token, and the new token works as well (the rights
  line "keeps working when its token is renewed in the middle of an action");
- no route serves a Secret: the natural secret paths answer 404 to admin and
  to viewer alike, and none of their bodies carries the secret's content
  (the REST side of "cannot read a Secret by any page or route"; the console
  side is the console journey's).

Every expectation is compared with an independent source: the registered
routes of the server (internal/server/server.go -- there is no secrets
route), the chart's role model (charts/kubeadp/templates/rbac/
example-clusterroles.yaml, of which the namespaced Role here is the
one-namespace shape), and Kubernetes RBAC semantics (a SubjectAccessReview
as the token's identity; a token stays valid to its duration and is refused
at once when the grant goes away).

Real-only: minting ServiceAccount tokens and granting RBAC in the test
namespace needs a real cluster, so the offline path records one honest
marker per case. The engine is not a dimension of a right, so every case
pins opencode (the pattern of the other caller journeys, J69-J72).
"""
from __future__ import annotations

import json
import os
import sys

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _ns(ctx):
    return ctx.env.namespace


def _body_text(body) -> str:
    """A response body (parsed JSON or raw bytes) as comparable text."""
    if body is None:
        return ""
    if isinstance(body, (bytes, bytearray)):
        return body.decode("utf-8", "replace")
    return json.dumps(body)


def _set_token(ctx, token: str) -> None:
    """Drive subsequent REST calls with the given bearer token ("" = the
    run's default token)."""
    ctx.env.rest._role_token = token


def _offline(ctx, case_id: str) -> None:
    ctx.assert_eq(case_id + ".real-only", ctx.env.mode, "fake")


def _sa(name: str, ns: str):
    return {"apiVersion": "v1", "kind": "ServiceAccount",
            "metadata": {"name": name, "namespace": ns}}


def _role(name: str, ns: str, rules):
    return {"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "Role",
            "metadata": {"name": name, "namespace": ns},
            "rules": rules}


def _binding(name: str, ns: str, role: str, sa: str):
    return {"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "RoleBinding",
            "metadata": {"name": name, "namespace": ns},
            "roleRef": {"apiGroup": "rbac.authorization.k8s.io",
                        "kind": "Role", "name": role},
            "subjects": [{"kind": "ServiceAccount", "name": sa,
                          "namespace": ns}]}


def _scoped_viewer_rules():
    """The one-namespace shape of the chart's viewer role: read-only on the
    kubeadp resources (charts/kubeadp/templates/rbac/example-clusterroles.yaml).
    A namespaced Role cannot grant cluster-scoped resources, so the chart
    role's cluster-scoped entries do not appear here."""
    return [
        {"apiGroups": ["kubeadp.io"],
         "resources": ["jobs", "cronjobs", "agents", "agenttemplates",
                       "projects", "agentsessions"],
         "verbs": ["get", "list", "watch"]},
        {"apiGroups": ["kubeadp.io"],
         "resources": ["agents/teams"], "verbs": ["get", "list"]},
        {"apiGroups": [""],
         "resources": ["pods", "pods/log"], "verbs": ["get", "list"]},
    ]


def _denied(ctx, surface: str, code: int, body, label: str) -> None:
    """A refused action: the answer is 403 with its Forbidden error body
    naming the missing grant (internal/server/types/types.go) -- the refusal's
    content, not the status alone."""
    ctx.prove_in("rest", surface, "Forbidden", _body_text(body),
                 label + ".refusal-names-the-grant")
    ctx.assert_eq(label + ".status", code, 403)


def _listed(ctx, surface: str, code: int, body, name: str, label: str) -> None:
    """An allowed read: the answer is 200 AND its body carries the expected
    object that exists in the cluster."""
    ctx.prove_in("rest", surface, name, _body_text(body),
                 label + ".list-carries-the-object")
    ctx.assert_eq(label + ".status", code, 200)


def _job_count(ctx) -> int:
    """The number of Job objects in the namespace, read from the cluster
    (the independent source for 'this create added one job')."""
    return len(ctx.env.cluster.list("job", _ns(ctx)))


def _other_ns(ctx) -> str:
    """A namespace that is not the run's own: always-present kube-system, or
    the first other namespace the cluster has."""
    ns = _ns(ctx)
    if ns != "kube-system":
        return "kube-system"
    for n in ctx.env.cluster.list("namespace", ns):
        name = ((n.get("metadata") or {}).get("name")) or ""
        if name and name != ns:
            return name
    assert False, "the cluster has no namespace but the run's own"


def _granted_role_binding(ctx, name: str, rules) -> str:
    """Apply the SA + Role + RoleBinding of a custom user and mint its token."""
    c = ctx.env.cluster
    ns = _ns(ctx)
    c.apply(_sa(name, ns))
    c.apply(_role(name, ns, rules))
    c.apply(_binding(name, ns, name, name))
    return c.sa_token(name, ns)


def _remove_role_binding(ctx, name: str) -> None:
    c = ctx.env.cluster
    ns = _ns(ctx)
    c.delete_kind("rolebinding", name, ns)
    c.delete_kind("role", name, ns)
    c.delete_kind("serviceaccount", name, ns)


# ---------------------------------------------------------------------------
# J603-01  The user whose role exists in one namespace only
# ---------------------------------------------------------------------------
def _case_scoped_user(ctx, engine):
    if ctx.env.mode != "real":
        _offline(ctx, "J603-01")
        return
    c = ctx.env.cluster
    rest = ctx.env.rest
    ns = _ns(ctx)
    other = _other_ns(ctx)
    name = "j603-scoped"
    ag = "j603-scag-" + engine
    proj = "j603-scproj-" + engine
    c.create_project(proj, ns, {"displayName": "J603 scoped"})
    c.create_agent(ag, ns, {"engine": engine})
    try:
        token = _granted_role_binding(ctx, name, _scoped_viewer_rules())
        _set_token(ctx, token)
        # The user sees the objects of its namespace ...
        code, _h, body = rest.request("GET", "/api/v1/namespaces/%s/agents" % ns)
        _listed(ctx, "GET /api/v1/namespaces/%s/agents" % ns, code, body, ag,
                "scoped user lists the agents of its namespace")
        code, _h, body = rest.request("GET", "/api/v1/namespaces/%s/projects" % ns)
        _listed(ctx, "GET /api/v1/namespaces/%s/projects" % ns, code, body, proj,
                "scoped user lists the projects of its namespace")
        # ... and gets the documented refusal for every other namespace and
        # for the cluster scope.
        code, _h, body = rest.request("GET", "/api/v1/namespaces/%s/agents" % other)
        _denied(ctx, "GET /api/v1/namespaces/%s/agents" % other, code, body,
                "scoped user lists the agents of another namespace")
        code, _h, body = rest.request("GET", "/api/v1/namespaces/%s/projects" % other)
        _denied(ctx, "GET /api/v1/namespaces/%s/projects" % other, code, body,
                "scoped user lists the projects of another namespace")
        code, _h, body = rest.request("GET", "/api/v1/config")
        _denied(ctx, "GET /api/v1/config", code, body,
                "scoped user reads the cluster-scoped configuration")
    finally:
        _set_token(ctx, "")
        _remove_role_binding(ctx, name)
        c.delete_agent(ag, ns)
        c.delete_kind("project", proj, ns)


# ---------------------------------------------------------------------------
# J603-02  The user whose grant is a custom rule set
# ---------------------------------------------------------------------------
def _case_custom_rules(ctx, engine):
    if ctx.env.mode != "real":
        _offline(ctx, "J603-02")
        return
    c = ctx.env.cluster
    rest = ctx.env.rest
    ns = _ns(ctx)
    name = "j603-custom"
    ag = "j603-cag-" + engine
    proj = "j603-cproj-" + engine
    # A grant that is none of the chart's roles. Creating a job also READS
    # the agent and the project under the user's own identity (the server
    # impersonates the caller, internal/server/server.go:912; the handler
    # reads at job_handler.go:248 and common.go:162), so a grant that may
    # create jobs carries those reads; every other verb stays outside it.
    rules = [
        {"apiGroups": ["kubeadp.io"], "resources": ["jobs"], "verbs": ["create"]},
        {"apiGroups": ["kubeadp.io"], "resources": ["agents"], "verbs": ["get"]},
        {"apiGroups": ["kubeadp.io"], "resources": ["projects"], "verbs": ["get"]},
    ]
    c.create_project(proj, ns, {"displayName": "J603 custom"})
    c.create_agent(ag, ns, {"engine": engine, "projects": [{"name": proj}]})
    try:
        token = _granted_role_binding(ctx, name, rules)
        _set_token(ctx, token)
        # The granted verb works, and its effect is in the cluster.
        before = _job_count(ctx)
        code, body = rest.post_json(
            "/api/v1/namespaces/%s/jobs" % ns,
            {"agentRef": {"name": ag}, "project": proj, "model": "mock-model-a",
             "description": "RUN: echo ok > .done"})
        # The text of the answer goes into the message: a refusal here names
        # the missing grant.
        ctx.assert_eq("custom create job status", code, 201, _body_text(body))
        ctx.assert_eq("custom create job adds one job", _job_count(ctx), before + 1)
        jname = (body or {}).get("name") or ""
        assert jname, "the create answer carries the name of the job it made"
        got = c.get("job", jname, ns)
        ctx.assert_eq("custom created job exists in the cluster",
                      ((got or {}).get("metadata") or {}).get("name"), jname)
        # Every action beyond the grant is the documented refusal, and none
        # of them changes anything.
        code, _h, body = rest.request("GET", "/api/v1/namespaces/%s/jobs" % ns)
        _denied(ctx, "GET /api/v1/namespaces/%s/jobs" % ns, code, body,
                "custom user lists jobs")
        code, _h, body = rest.request(
            "GET", "/api/v1/namespaces/%s/jobs/%s" % (ns, jname))
        _denied(ctx, "GET /api/v1/namespaces/%s/jobs/%s" % (ns, jname), code, body,
                "custom user reads its own job")
        code, _h, body = rest.request(
            "DELETE", "/api/v1/namespaces/%s/jobs/%s" % (ns, jname))
        _denied(ctx, "DELETE /api/v1/namespaces/%s/jobs/%s" % (ns, jname), code, body,
                "custom user deletes its own job")
        ctx.assert_eq("custom refusals change nothing", _job_count(ctx), before + 1)
        c.delete_kind("job", jname, ns)  # the run's own token removes it
    finally:
        _set_token(ctx, "")
        _remove_role_binding(ctx, name)
        c.delete_agent(ag, ns)
        c.delete_kind("project", proj, ns)


# ---------------------------------------------------------------------------
# J603-03  The binding goes, the access goes with it
# ---------------------------------------------------------------------------
def _case_binding_removed(ctx, engine):
    if ctx.env.mode != "real":
        _offline(ctx, "J603-03")
        return
    c = ctx.env.cluster
    rest = ctx.env.rest
    ns = _ns(ctx)
    name = "j603-revoke"
    ag = "j603-rag-" + engine
    path = "/api/v1/namespaces/%s/agents" % ns
    surface = "GET " + path
    c.create_agent(ag, ns, {"engine": engine})
    try:
        token = _granted_role_binding(ctx, name, _scoped_viewer_rules())
        _set_token(ctx, token)

        def _get():
            return rest.request("GET", path)

        code, _h, body = _get()
        _listed(ctx, surface, code, body, ag,
                "the user may list while the binding exists")
        # Remove the RoleBinding: the SAME token is refused at once.
        c.delete_kind("rolebinding", name, ns)
        poll_until(lambda: _get()[0] == 403, timeout=60.0, interval=1.0,
                   desc="the same token is refused after the binding is removed")
        code, _h, body = _get()
        _denied(ctx, surface, code, body,
                "the same token is refused after the binding is removed")
        # Return the binding: the same token works again.
        c.apply(_binding(name, ns, name, name))
        poll_until(lambda: _get()[0] == 200, timeout=60.0, interval=1.0,
                   desc="the same token works again after the binding returns")
        code, _h, body = _get()
        _listed(ctx, surface, code, body, ag,
                "the same token works again after the binding returns")
    finally:
        _set_token(ctx, "")
        _remove_role_binding(ctx, name)
        c.delete_agent(ag, ns)


# ---------------------------------------------------------------------------
# J603-04  The token is renewed in the middle of an action
# ---------------------------------------------------------------------------
def _case_token_renewed(ctx, engine):
    if ctx.env.mode != "real":
        _offline(ctx, "J603-04")
        return
    c = ctx.env.cluster
    rest = ctx.env.rest
    ns = _ns(ctx)
    name = "j603-renew"
    ag = "j603-nag-" + engine
    proj = "j603-nproj-" + engine
    # Creating a job also reads the agent and the project under the user's
    # own identity (impersonation, internal/server/server.go:912), so the
    # grant carries those reads.
    rules = [
        {"apiGroups": ["kubeadp.io"], "resources": ["jobs"],
         "verbs": ["create", "get", "list"]},
        {"apiGroups": ["kubeadp.io"], "resources": ["agents"], "verbs": ["get"]},
        {"apiGroups": ["kubeadp.io"], "resources": ["projects"], "verbs": ["get"]},
    ]
    c.create_project(proj, ns, {"displayName": "J603 renew"})
    c.create_agent(ag, ns, {"engine": engine, "projects": [{"name": proj}]})
    try:
        token1 = _granted_role_binding(ctx, name, rules)
        _set_token(ctx, token1)
        code, body = rest.post_json(
            "/api/v1/namespaces/%s/jobs" % ns,
            {"agentRef": {"name": ag}, "project": proj, "model": "mock-model-a",
             "description": "RUN: echo ok > .done"})
        # The text of the answer goes into the message: a refusal here names
        # the missing grant.
        ctx.assert_eq("renewal job create status", code, 201, _body_text(body))
        jname = (body or {}).get("name") or ""
        assert jname, "the create answer carries the name of the job it made"
        get = "/api/v1/namespaces/%s/jobs/%s" % (ns, jname)

        def _phase():
            _code, b = rest.get_json(get)
            return (b or {}).get("phase") or ""

        poll_until(lambda: _phase() == "Running", timeout=240.0, interval=2.0,
                   desc="the job the user started is running (the action)")
        # The token is renewed while the action runs ...
        token2 = c.sa_token(name, ns)
        # ... and the work done with the earlier token goes on ...
        code, body = rest.get_json(get)
        ctx.prove_in("rest", "GET " + get, jname, _body_text(body),
                     "the earlier token still reads the job mid-action")
        ctx.assert_eq("earlier token mid-action status", code, 200)
        # ... and the renewed token works as well.
        _set_token(ctx, token2)
        code, body = rest.get_json(get)
        ctx.prove_in("rest", "GET " + get, jname, _body_text(body),
                     "the renewed token reads the job mid-action")
        ctx.assert_eq("renewed token mid-action status", code, 200)
        # The action ends while the earlier token is still the one working.
        _set_token(ctx, token1)
        poll_until(lambda: _phase() == "Completed", timeout=300.0, interval=2.0,
                   desc="the job ends, followed with the earlier token")
        c.delete_kind("job", jname, ns)
    finally:
        _set_token(ctx, "")
        _remove_role_binding(ctx, name)
        c.delete_agent(ag, ns)
        c.delete_kind("project", proj, ns)


# ---------------------------------------------------------------------------
# J603-05  No route serves a Secret
# ---------------------------------------------------------------------------
def _case_no_secret_routes(ctx, engine):
    if ctx.env.mode != "real":
        _offline(ctx, "J603-05")
        return
    c = ctx.env.cluster
    rest = ctx.env.rest
    ns = _ns(ctx)
    sec = "j603-sec-" + engine
    marker = "j603-no-route-leak-" + engine
    c.apply({"apiVersion": "v1", "kind": "Secret",
             "metadata": {"name": sec, "namespace": ns},
             "stringData": {"token": marker}})
    try:
        # The natural secret paths: none of them is a route of the server
        # (internal/server/server.go), so the answer is 404 -- to admin and
        # to viewer alike -- and none of the bodies carries the content.
        paths = [
            "/api/v1/namespaces/%s/secrets" % ns,
            "/api/v1/namespaces/%s/secrets/%s" % (ns, sec),
            "/api/v1/secrets",
            "/api/v1/namespaces/%s/agents/j603-nosuchagent/secrets" % ns,
        ]
        for as_ in ("admin", "viewer"):
            if as_ == "admin":
                _set_token(ctx, "")
            else:
                _set_token(ctx, c.role_token("viewer", ns))
            for p in paths:
                code, _h, body = rest.request("GET", p)
                ctx.assert_not_in(as_ + " " + p + " body has no secret content",
                                  marker, _body_text(body))
                ctx.assert_eq(as_ + " " + p + " code", code, 404)
    finally:
        _set_token(ctx, "")
        c.delete_kind("secret", sec, ns)


CASES = [
    CaseSpec(case_id="J603-01",
             title="The user whose role exists in one namespace only",
             journey="J603",
             description="a user bound by a Role in one namespace lists the agents and "
                         "projects of that namespace and gets the documented refusal for "
                         "the agents and projects of another namespace and for the "
                         "cluster-scoped configuration",
             run=_case_scoped_user, engines=("opencode",)),
    CaseSpec(case_id="J603-02",
             title="The user whose grant is a custom rule set",
             journey="J603",
             description="a user whose Role grants only create on jobs creates a job that "
                         "appears in the cluster, and gets the documented refusal for "
                         "listing, reading and deleting jobs; none of the refusals "
                         "changes anything",
             run=_case_custom_rules, engines=("opencode",)),
    CaseSpec(case_id="J603-03",
             title="The binding goes, the access goes with it",
             journey="J603",
             description="while the RoleBinding exists the user's token lists the agents; "
                         "after the RoleBinding is removed the same token is refused at "
                         "once; after the binding is applied again the same token works "
                         "again",
             run=_case_binding_removed, engines=("opencode",)),
    CaseSpec(case_id="J603-04",
             title="The token is renewed in the middle of an action",
             journey="J603",
             description="a user starts a job and follows it with its token; while the job "
                         "runs the token is renewed for the same ServiceAccount; the "
                         "earlier token keeps reading the job mid-action, the renewed "
                         "token works as well, and the job ends while the earlier token "
                         "is still the one working",
             run=_case_token_renewed, engines=("opencode",)),
    CaseSpec(case_id="J603-05",
             title="No route serves a Secret",
             journey="J603",
             description="the natural secret paths answer 404 to the admin and to the "
                         "viewer alike, and none of the response bodies carries the "
                         "content of a Secret that exists in the namespace",
             run=_case_no_secret_routes, engines=("opencode",)),
]
