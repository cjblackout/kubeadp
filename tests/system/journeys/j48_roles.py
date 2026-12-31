"""Journey J48: the access roles of the Roles console page.

A user manages the Kubernetes roles that jobs, sessions and cron jobs can
take on: they create, read, edit and delete namespace roles and cluster
roles, and the role form reads the access discovery that backs its rule
editor. Each case proves the content of the page it renders through the
REST route that page reads (the page itself is covered by the browser suite).
"""
from __future__ import annotations

import json
import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from truth import DEFAULT_MODEL, DEFAULT_PROJECT  # noqa: E402


def _put_json(ctx, path, body):
    """PUT with a parsed JSON body (the REST client has post_json but no
    put_json, so the body is parsed here the same way rest.parse_response does)."""
    status, _h, data = ctx.env.rest.put(path, body)
    if not data:
        return status, None
    try:
        return status, json.loads(data.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError):
        return status, data.decode("utf-8", "replace")


def _ns(ctx):
    return ctx.env.namespace


def _roles(ctx):
    return "/api/v1/namespaces/%s/roles" % _ns(ctx)


def _role(ctx, name):
    return "/api/v1/namespaces/%s/roles/%s" % (_ns(ctx), name)


def _discovery(ctx):
    return "/api/v1/namespaces/%s/access/discovery" % _ns(ctx)


def _clusterroles():
    return "/api/v1/clusterroles"


def _clusterrole(name):
    return "/api/v1/clusterroles/%s" % name


def run_j48_01(ctx, engine) -> None:
    c = ctx
    code, body = c.env.rest.post_json(
        _roles(c),
        {"name": "j48-reader", "rules": [{"apiGroups": [""], "resources": ["pods"], "verbs": ["get", "list"]}]})
    c.assert_eq("j48-01 create role 201", code, 201)
    c.prove("rest", "POST %s" % _roles(c), code, 201, "create a namespace role")
    c.assert_eq("j48-01 created item kind", body["item"]["kind"], "Role")
    c.assert_eq("j48-01 created item scope", body["item"]["scope"], "namespace")
    c.assert_eq("j48-01 created item namespace", body["item"]["namespace"], _ns(c))
    code, body = c.env.rest.get_json(_roles(c))
    c.assert_eq("j48-01 list roles 200", code, 200)
    c.prove("rest", "GET %s" % _roles(c), code, 200, "list the namespace roles")
    names = [i["name"] for i in body["items"]]
    c.assert_in("j48-01 created role is listed", "j48-reader", names)
    c.prove_in("rest", "GET %s" % _roles(c), "j48-reader", names, "the Roles list shows the created role")


def run_j48_02(ctx, engine) -> None:
    c = ctx
    code, disc = c.env.rest.get_json(_discovery(c))
    c.assert_eq("j48-02 discovery 200", code, 200)
    c.prove("rest", "GET %s" % _discovery(c), code, 200, "read the access discovery")
    group_names = [g["name"] for g in (disc or {}).get("groups", [])]
    c.assert_in("j48-02 discovery names the kubeadp.io group", "kubeadp.io", group_names)
    code, body = c.env.rest.post_json(
        _roles(c),
        {"name": "j48-detail", "rules": [{"apiGroups": ["kubeadp.io"], "resources": ["jobs"], "verbs": ["get", "list"]}]})
    c.assert_eq("j48-02 create 201", code, 201)
    c.prove_in("rest", "GET %s" % _discovery(c), "jobs",
               [r["name"] for g in (disc or {}).get("groups", []) for r in g["resources"]],
               "the role form's rule editor reads the access discovery")
    code, item = c.env.rest.get_json(_role(c, "j48-detail"))
    c.assert_eq("j48-02 get role 200", code, 200)
    c.prove("rest", "GET %s" % _role(c, "j48-detail"), code, 200, "read a namespace role")
    c.assert_eq("j48-02 role name", item["name"], "j48-detail")
    c.assert_eq("j48-02 role namespace", item["namespace"], _ns(c))
    c.assert_eq("j48-02 role rules", item["rules"],
                [{"apiGroups": ["kubeadp.io"], "resources": ["jobs"], "verbs": ["get", "list"]}])
    c.prove("rest", "GET %s" % _role(c, "j48-detail"), item["name"], "j48-detail",
            "the role detail reads the role it shows")


def run_j48_03(ctx, engine) -> None:
    c = ctx
    code, _ = c.env.rest.post_json(
        _roles(c),
        {"name": "j48-editor", "rules": [{"apiGroups": ["kubeadp.io"], "resources": ["jobs"], "verbs": ["get", "list"]}]})
    c.assert_eq("j48-03 create 201", code, 201)
    code, item = c.env.rest.get_json(_role(c, "j48-editor"))
    c.assert_eq("j48-03 get 200", code, 200)
    c.prove("rest", "GET %s" % _role(c, "j48-editor"), code, 200, "read a namespace role")
    rv = item["resourceVersion"]
    c.assert_true("j48-03 has a resourceVersion", rv, "no resourceVersion returned")
    code, _ = c.env.rest.get_json(_discovery(c))
    c.assert_eq("j48-03 discovery 200 (edit form rule editor)", code, 200)
    code, upd = _put_json(c, _role(c, "j48-editor"), {
        "rules": [{"apiGroups": ["kubeadp.io"], "resources": ["jobs", "agentsessions"], "verbs": ["get", "list", "watch"]}],
        "resourceVersion": rv})
    c.assert_eq("j48-03 update 200", code, 200)
    c.prove("rest", "PUT %s" % _role(c, "j48-editor"), code, 200, "update a namespace role")
    c.assert_eq("j48-03 updated rules", upd["item"]["rules"],
                [{"apiGroups": ["kubeadp.io"], "resources": ["jobs", "agentsessions"], "verbs": ["get", "list", "watch"]}])
    c.assert_true("j48-03 resourceVersion bumped", upd["item"]["resourceVersion"] != rv,
                  "resourceVersion did not change on update")
    code2, _ = _put_json(c, _role(c, "j48-editor"), {"rules": []})
    c.assert_eq("j48-03 update without resourceVersion is refused 400", code2, 400)
    c.prove("rest", "PUT %s" % _role(c, "j48-editor"), upd["item"]["name"], "j48-editor",
            "the role edit saves the role it edits")


def run_j48_04(ctx, engine) -> None:
    c = ctx
    code, created = c.env.rest.post_json(
        _clusterroles(),
        {"name": "j48-cluster-reader", "rules": [{"apiGroups": [""], "resources": ["pods"], "verbs": ["get", "list"]}]})
    c.assert_eq("j48-04 create cluster role 201", code, 201)
    c.prove("rest", "POST %s" % _clusterroles(), code, 201, "create a cluster role")
    c.assert_eq("j48-04 cluster kind", created["item"]["kind"], "ClusterRole")
    c.assert_eq("j48-04 cluster scope", created["item"]["scope"], "cluster")
    c.assert_true("j48-04 cluster role has no namespace", "namespace" not in created["item"],
                  "cluster role carried a namespace")
    code, item = c.env.rest.get_json(_clusterrole("j48-cluster-reader"))
    c.assert_eq("j48-04 get cluster role 200", code, 200)
    c.prove("rest", "GET %s" % _clusterrole("j48-cluster-reader"), code, 200, "read a cluster role")
    c.assert_eq("j48-04 cluster name", item["name"], "j48-cluster-reader")
    c.prove("rest", "GET %s" % _clusterrole("j48-cluster-reader"), item["name"], "j48-cluster-reader",
            "the cluster role detail reads the role it shows")
    code, _ = c.env.rest.get_json(_discovery(c))
    c.assert_eq("j48-04 discovery 200 (edit form rule editor)", code, 200)
    code, upd = _put_json(c, _clusterrole("j48-cluster-reader"), {
        "rules": [{"apiGroups": [""], "resources": ["pods", "services"], "verbs": ["get", "list"]}],
        "resourceVersion": item["resourceVersion"]})
    c.assert_eq("j48-04 update cluster role 200", code, 200)
    c.prove("rest", "PUT %s" % _clusterrole("j48-cluster-reader"), code, 200, "update a cluster role")
    c.prove("rest", "PUT %s" % _clusterrole("j48-cluster-reader"), upd["item"]["name"], "j48-cluster-reader",
            "the cluster role edit saves the role it edits")


def run_j48_05(ctx, engine) -> None:
    c = ctx
    code, _ = c.env.rest.post_json(_roles(c), {"name": "j48-temp", "rules": []})
    c.assert_eq("j48-05 create 201", code, 201)
    status = c.env.rest.delete(_role(c, "j48-temp"))[0]
    c.assert_eq("j48-05 delete 204", status, 204)
    c.prove("rest", "DELETE %s" % _role(c, "j48-temp"), status, 204, "delete a namespace role")
    code, body = c.env.rest.get_json(_roles(c))
    names = [i["name"] for i in body["items"]]
    c.assert_true("j48-05 deleted role is gone", "j48-temp" not in names, names)
    code, body = c.env.rest.post_json(_roles(c), {"name": "system:jobs", "rules": []})
    c.assert_eq("j48-05 creating a system: role is refused 403", code, 403)


def run_j48_06(ctx, engine) -> None:
    c = ctx
    ns = _ns(c)
    code, _ = c.env.rest.post_json(_roles(c), {"name": "j48-used", "rules": []})
    c.assert_eq("j48-06 create 201", code, 201)
    agent = "j48-role-agent"
    c.env.cluster.create_agent(agent, ns, {"hosts": ["jobs"], "engine": engine})
    # A user creates a job bound to the role through spec.access.roles; the
    # job reaches its state through the product (no hand-written status).
    c.env.cluster.create_job("j48-bound-job", ns, {
        "agentRef": {"name": agent},
        "project": DEFAULT_PROJECT,
        "model": DEFAULT_MODEL,
        "description": "bound to the role",
        "access": {"roles": [{"kind": "Role", "name": "j48-used", "namespace": ns}]},
    }, "noop", engine, "bound to the role", wait_terminal=False)
    code, item = c.env.rest.get_json(_role(c, "j48-used"))
    c.assert_eq("j48-06 get 200", code, 200)
    user_names = [u["name"] for u in item.get("usedBy", [])]
    c.assert_in("j48-06 usedBy names the bound job", "j48-bound-job", user_names)
    c.prove_in("rest", "GET %s" % _role(c, "j48-used"), "j48-bound-job", user_names,
               "the role's Used By names the job bound to the role")


CASES = [
    CaseSpec(case_id="J48-01", journey="J48",
             title="The roles list shows the roles of the namespace",
             description="A user creates a role in the namespace and sees it in the Roles list.",
             run=run_j48_01),
    CaseSpec(case_id="J48-02", journey="J48",
             title="The role form and detail page read their data",
             description="The create form reads the access discovery; the detail page reads the role it shows.",
             run=run_j48_02),
    CaseSpec(case_id="J48-03", journey="J48",
             title="The role edit page reads and saves the role",
             description="The edit form reads the role and the access discovery, then saves it with its resourceVersion.",
             run=run_j48_03),
    CaseSpec(case_id="J48-04", journey="J48",
             title="The cluster role pages read and save the role",
             description="The cluster role detail and edit pages read and save a cluster role.",
             run=run_j48_04),
    CaseSpec(case_id="J48-05", journey="J48",
             title="Roles can be deleted and system roles are read-only",
             description="Deleting a role removes it from the list; a system: role cannot be created.",
             run=run_j48_05),
    CaseSpec(case_id="J48-06", journey="J48",
             title="The Used By column names the jobs bound to a role",
             description="A job that references a role appears in that role's Used By list.",
             run=run_j48_06),
]
