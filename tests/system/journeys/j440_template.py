"""Journey J440: Agent.spec.templateRef selects an AgentTemplate and inherits
its settings, and templateRef.omit leaves named-list entries of that template
out.

A user builds an Agent on an AgentTemplate (spec.templateRef.name) so the
Agent inherits the template's worker block and extra port, then a second Agent
references the same template but omits one named entry (spec.templateRef.omit).
The first Agent gets the template's default_effort (worker-config [worker]) and
the template's 'metrics' container port; the second keeps the worker block but
loses the omitted 'metrics' port. Every check reads the controller-rendered
ConfigMap/Deployment, never what the case wrote.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402

EXECUTOR = "kubeadp-agent"


def _tpl_base(ctx):
    return "/api/v1/namespaces/%s/agenttemplates" % ctx.env.namespace


def _section_val(toml, section, key):
    in_sec = False
    for line in (toml or "").splitlines():
        s = line.strip()
        if s.startswith("["):
            in_sec = s == "[%s]" % section
            continue
        if in_sec and s.startswith(key + "="):
            return s.split("=", 1)[1].strip().strip('"')
    return None


def _wait_worker_val(ctx, agent, section, key, want, timeout_s=240.0):
    """Poll the agent's worker-config until [section] key equals want (or is
    absent when want is None), returning the last seen value on timeout."""
    if getattr(ctx.env, "mode", "") == "stub":
        timeout_s = min(timeout_s, 1.0)
    last = [None]
    name = agent + "-worker-config"

    def _check():
        cm = ctx.env.cluster.get("configmap", name, ctx.env.namespace) or {}
        toml = (cm.get("data") or {}).get("config.toml", "")
        v = _section_val(toml, section, key)
        last[0] = v
        if want is None:
            return cm if v is None else None
        return cm if v == want else None

    try:
        poll_until(_check, timeout=timeout_s, interval=2.0,
                   desc="worker cfg %s" % name)
    except TimeoutError:
        return last[0]
    return last[0]


def _wait_deploy(ctx, agent, want_port, timeout_s=240.0):
    """Poll the deployment until its executor container has (want_port=True)
    or lacks (want_port=False) the template's 'metrics' extra port; return
    True once that state is reached, False on timeout."""
    if getattr(ctx.env, "mode", "") == "stub":
        timeout_s = min(timeout_s, 1.0)

    def _check():
        d = ctx.env.cluster.get("deployment", agent + "-server", ctx.env.namespace) or {}
        tpl = (d.get("spec") or {}).get("template") or {}
        cont = next((c for c in (tpl.get("spec") or {}).get("containers") or []
                     if c.get("name") == EXECUTOR), {})
        names = [p.get("name") for p in (cont.get("ports") or [])]
        present = "metrics" in names
        return d if (present == want_port) else None

    try:
        poll_until(_check, timeout=timeout_s, interval=2.0, desc="deploy %s" % agent)
    except TimeoutError:
        return False
    return True


def _create_tpl(ctx, esuf):
    name = "j440-tmpl-%s" % esuf
    code, _ = ctx.env.rest.post_json(_tpl_base(ctx) + "/", {
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "AgentTemplate",
        "metadata": {"name": name},
        "spec": {
            "engine": "opencode",
            "worker": {"defaultEffort": "medium"},
            "extraPorts": [{"name": "metrics", "port": 9090, "protocol": "TCP"}],
        },
    })
    return name, code


def run_template(ctx, engine):
    ns = ctx.env.namespace
    esuf = engine.lower().replace("-", "")
    tpl = "j440-tmpl-%s" % esuf
    agent_inherit = "j440-inh-%s" % esuf
    agent_omit = "j440-omit-%s" % esuf
    _, code = _create_tpl(ctx, esuf)
    ctx.assert_eq("POST AgentTemplate returns 201", code, 201)
    try:
        # A1: reference the template by name, inherit worker block + extra port
        # (and the extraPorts named entry, so A2's omit is comparable).
        ctx.env.cluster.create_agent(agent_inherit, ns, {
            "engine": engine,
            "workspaceDir": "/ws",
            "templateRef": {"name": tpl},
        })
        inherited = _wait_worker_val(ctx, agent_inherit, "worker",
                                     "default_effort", "medium")
        has_metrics = _wait_deploy(ctx, agent_inherit, True)
        ctx.prove("crd_field", "Agent.spec.templateRef",
                  inherited, "medium",
                  "field.templateRef.inherits_worker")
        ctx.prove("crd_field", "Agent.spec.templateRef.name",
                  inherited, "medium",
                  "field.templateRef.name.selects_worker")
        ctx.prove("crd_field", "Agent.spec.templateRef.name",
                  has_metrics, True,
                  "field.templateRef.name.inherits_port")

        # A2: same template but omit the named 'metrics' extra port: the worker
        # block is still inherited, the omitted named entry is not.
        ctx.env.cluster.create_agent(agent_omit, ns, {
            "engine": engine,
            "workspaceDir": "/ws",
            "templateRef": {"name": tpl, "omit": ["metrics"]},
        })
        still_inherited = _wait_worker_val(ctx, agent_omit, "worker",
                                           "default_effort", "medium")
        lacking = _wait_deploy(ctx, agent_omit, False)
        ctx.prove("crd_field", "Agent.spec.templateRef.omit",
                  lacking, True,
                  "field.templateRef.omit.excludes_name")
        ctx.prove("crd_field", "Agent.spec.templateRef.omit[]",
                  lacking, True,
                  "field.templateRef.omit_entry.excludes_name")
        ctx.prove("crd_field", "Agent.spec.templateRef.omit",
                  still_inherited, "medium",
                  "field.templateRef.omit.keeps_other_blocks")
    finally:
        ctx.env.cluster.delete_agent(agent_inherit, ns)
        ctx.env.cluster.delete_agent(agent_omit, ns)
        ctx.env.cluster.delete_kind("agenttemplate", tpl, ns)


CASES = [
    CaseSpec(case_id="J440-A", title="AgentTemplate reference and omit",
             journey="J440",
             description="an Agent inherited by spec.templateRef.name gets the "
                         "template's worker block and extra port on the pod, "
                         "and spec.templateRef.omit keeps the worker block but "
                         "drops the named extra port",
             run=run_template,
             replaces=["case_agent_template_ref"]),
]
