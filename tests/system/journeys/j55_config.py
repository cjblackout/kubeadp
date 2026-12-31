"""Journey J55: agent config (spec.config / spec.configRef).

A user configures the OpenCode engine two ways: inline (``spec.config``, a
schemaless JSON object) or from an external source (``spec.configRef``, a
ConfigMap or Secret that must hold valid JSON). The two are mutually exclusive.
The controller (``config_resolver.go`` ``resolveAgentConfigRef``) resolves a
configRef into the config before the pod is built, and
``server_builder.go`` (633-638) exports it to the executor as
``OPENCODE_CONFIG=/tools/opencode.json`` only when the resolved config is
non-empty. So the presence of that variable on the executor container is the
observable, distinguishing effect of a config being in effect.

This journey proves it for an inline config and for a configRef that names a
ConfigMap with a non-default key (so the ``key`` must be honoured, not assumed)
and for a configRef that names a Secret, and that the CRD refuses an Agent that
sets both ``spec.config`` and ``spec.configRef``.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402

OPENCODE_CONFIG = "OPENCODE_CONFIG"
CONFIG_PATH = "/tools/opencode.json"


def _pspec(ctx, agent):
    dep = ctx.env.cluster.get("deployment", "%s-server" % agent, ctx.env.namespace)
    if dep is None:
        return {}
    return ((dep.get("spec") or {}).get("template") or {}).get("spec") or {}


def _wait_deploy(ctx, agent, timeout_s=150.0):
    def _check():
        return ctx.env.cluster.get("deployment", "%s-server" % agent,
                                   ctx.env.namespace)

    try:
        poll_until(_check, timeout=timeout_s, interval=2.0,
                   desc="deployment %s-server" % agent)
    except TimeoutError:
        return


def _executor_env_value(ctx, agent, envname):
    """The value of `envname` on the executor container of the deployment's pod
    template, or None (absent or no pod yet)."""
    ctrs = _pspec(ctx, agent).get("containers") or []
    for c in ctrs:
        if (c or {}).get("name") != "kubeadp-agent":
            continue
        for e in (c or {}).get("env") or []:
            if (e or {}).get("name") == envname:
                return (e or {}).get("value")
    return None


# ---------------------------------------------------------------------------
# J55-01 inline spec.config exports OPENCODE_CONFIG; the CRD refuses an Agent
# that sets both an inline config and a configRef.
# ---------------------------------------------------------------------------
def run_inline_and_exclusive(ctx, engine):
    ns = ctx.env.namespace
    agent = "j55-inline"
    ctx.env.cluster.create_agent(agent, ns, {
        "engine": engine,
        "config": {"j55": "inline-marker", "model": "fast"}})
    _wait_deploy(ctx, agent)
    ctx.prove("crd_field", "Agent.spec.config",
              _executor_env_value(ctx, agent, OPENCODE_CONFIG), CONFIG_PATH,
              "inline config exports OPENCODE_CONFIG")

    # spec.config and spec.configRef are mutually exclusive
    # (agent_types.go:27 XValidation).
    rc, _out = ctx.env.cluster.check_create({
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent",
        "metadata": {"name": "j55-both", "namespace": ns},
        "spec": {"engine": engine, "config": {"a": 1},
                 "configRef": {"configMapRef": {"name": "x"}}}})
    ctx.assert_true("j55.config.configref.exclusive", rc != 0,
                    "check_create rc=%r" % rc)
    ctx.env.cluster.delete_agent(agent, ns)


def run_configmap_ref(ctx, engine):
    ns = ctx.env.namespace
    cm = "j55-cfg-cm"
    key = "j55-custom.json"  # non-default key: must be honoured, not assumed
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": cm, "namespace": ns},
        "data": {key: '{"j55": "from-configmap", "model": "fast"}'}})
    agent = "j55-cfgref-cm"
    ctx.env.cluster.create_agent(agent, ns, {
        "engine": engine,
        "configRef": {"configMapRef": {"name": cm, "key": key}}})
    _wait_deploy(ctx, agent)
    present = _executor_env_value(ctx, agent, OPENCODE_CONFIG)
    # The resolve honours the named ConfigMap and the given key: the custom key
    # is the only valid-JSON key in the ConfigMap (the default key is absent),
    # so a resolved non-empty config — and therefore the variable — exists only
    # if both name and key were honoured.
    ctx.prove("crd_field", "Agent.spec.configRef.configMapRef.name",
              present, CONFIG_PATH, "configRef names the right ConfigMap")
    ctx.prove("crd_field", "Agent.spec.configRef.configMapRef.key",
              present, CONFIG_PATH, "configRef honours the key")
    ctx.env.cluster.delete_agent(agent, ns)


def run_secret_ref(ctx, engine):
    ns = ctx.env.namespace
    sec = "j55-cfg-secret"
    key = "j55-config.json"
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "Secret",
        "metadata": {"name": sec, "namespace": ns}, "type": "Opaque",
        "stringData": {key: '{"j55": "from-secret", "model": "fast"}'}})
    agent = "j55-cfgref-sec"
    ctx.env.cluster.create_agent(agent, ns, {
        "engine": engine,
        "configRef": {"secretRef": {"name": sec, "key": key}}})
    _wait_deploy(ctx, agent)
    present = _executor_env_value(ctx, agent, OPENCODE_CONFIG)
    ctx.prove("crd_field", "Agent.spec.configRef.secretRef.name",
              present, CONFIG_PATH, "configRef names the right Secret")
    ctx.prove("crd_field", "Agent.spec.configRef.secretRef.key",
              present, CONFIG_PATH, "configRef honours the secret key")
    ctx.env.cluster.delete_agent(agent, ns)


CASES = [
    CaseSpec(case_id="J55-01", title="inline config + mutual-exclusion refusal",
             journey="J55",
             description="spec.config exports OPENCODE_CONFIG=/tools/opencode.json "
                         "on the executor, and an Agent setting both spec.config "
                         "and spec.configRef is refused",
             run=run_inline_and_exclusive,
             replaces=["case_agent_config_inline"]),
    CaseSpec(case_id="J55-02", title="configRef from a ConfigMap",
             journey="J55",
             description="configRef.configMapRef{name,key} with a non-default key "
                         "resolves into an executor OPENCODE_CONFIG (name and key "
                         "are both honoured)",
             run=run_configmap_ref,
             replaces=["case_agent_configref_configmap"]),
    CaseSpec(case_id="J55-03", title="configRef from a Secret",
             journey="J55",
             description="configRef.secretRef{name,key} resolves into an executor "
                         "OPENCODE_CONFIG",
             run=run_secret_ref,
             replaces=["case_agent_configref_secret"]),
]
