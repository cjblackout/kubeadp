"""Journey J56: agent credentials and compaction.

A user hands the agent secret material and a compaction policy.

``spec.credentials`` (``pod_builder.go`` ``buildCredentials``, Credential in
``agent_types.go`` 1196-1237) exposes each referenced Secret to the executor
container: with a ``secretRef.key`` + ``env`` the value becomes an environment
variable (``env`` is the variable name, ``valueFrom.secretKeyRef`` -> the
Secret name and key); with a ``secretRef.key`` + ``mountPath`` the single key is
mounted as a file; without a key a whole-Secret directory mount is used; both
set ``fileMode`` (``SecretVolumeSource.defaultMode`` / item ``mode``) on the
volume.  ``Credential.name`` (agent_types.go:1207) is only a descriptive name
with no effect on the produced pod.

``spec.compaction`` (``worker_config.go`` render 290-312) is rendered into a
``[compaction]`` TOML section and stored by the controller in the hot-reloaded
ConfigMap ``<agent>-compaction`` under the key ``compaction.toml``
(``server_builder.go`` 87-99, ``agent_controller.go`` 1309). Field effects:
``auto``, ``before_retry``, ``threshold_tokens``, ``keep_tokens``,
``model`` and ``instructions`` each appear as a TOML line.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _pspec(ctx, agent):
    dep = ctx.env.cluster.get("deployment", "%s-server" % agent, ctx.env.namespace)
    if dep is None:
        return {}
    return ((dep.get("spec") or {}).get("template") or {}).get("spec") or {}


def _wait_ready(ctx, agent, timeout_s=150.0):
    """Wait until the agent server Deployment exists."""
    def _check():
        return ctx.env.cluster.get("deployment", "%s-server" % agent,
                                   ctx.env.namespace)

    try:
        poll_until(_check, timeout=timeout_s, interval=2.0,
                   desc="deployment %s-server" % agent)
    except TimeoutError:
        return


def _executor_env(ctx, agent, envname):
    ctrs = _pspec(ctx, agent).get("containers") or []
    for c in ctrs:
        if (c or {}).get("name") != "kubeadp-agent":
            continue
        for e in (c or {}).get("env") or []:
            if (e or {}).get("name") == envname:
                return e or {}
    return {}


def _executor_mounts(ctx, agent):
    ctrs = _pspec(ctx, agent).get("containers") or []
    for c in ctrs:
        if (c or {}).get("name") == "kubeadp-agent":
            return (c or {}).get("volumeMounts") or []
    return []


def _volumes(ctx, agent):
    return _pspec(ctx, agent).get("volumes") or []


def _vol(ctx, agent, volname):
    for v in _volumes(ctx, agent):
        if (v or {}).get("name") == volname:
            return v or {}
    return {}


def _mount(ctx, agent, volname):
    for m in _executor_mounts(ctx, agent):
        if (m or {}).get("name") == volname:
            return m or {}
    return {}


# ---------------------------------------------------------------------------
# J56-01 credentials: an env credential and a whole-secret directory mount.
# ---------------------------------------------------------------------------
def run_credentials(ctx, engine):
    ns = ctx.env.namespace
    sec = "j56-cred-secret"
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "Secret",
        "metadata": {"name": sec, "namespace": ns}, "type": "Opaque",
        "stringData": {"a-key": "token-a", "b-key": "token-b"}})
    agent = "j56-cred"
    ctx.env.cluster.create_agent(agent, ns, {
        "engine": engine,
        "credentials": [
            # key + env + mountPath + fileMode: single-key env var AND file
            {"name": "j56-token", "secretRef": {"name": sec, "key": "a-key"},
             "env": "J56_TOKEN", "mountPath": "/etc/j56-token", "fileMode": 256},
            # no key + mountPath: whole secret as a directory, own fileMode
            {"name": "j56-dir", "secretRef": {"name": sec},
             "mountPath": "/etc/j56-dir", "fileMode": 384},
        ]})
    _wait_ready(ctx, agent)

    # key + env: the variable is the env name, the value comes from the Secret.
    env = _executor_env(ctx, agent, "J56_TOKEN")
    skr = (env.get("valueFrom") or {}).get("secretKeyRef") or {}
    ctx.prove("crd_field", "Agent.spec.credentials[].env",
              skr.get("key"), "a-key", "cred env selects the Secret key")
    ctx.prove("crd_field", "Agent.spec.credentials[].secretRef.key",
              skr.get("key"), "a-key", "cred secretRef.key")
    ctx.prove("crd_field", "Agent.spec.credentials[].secretRef.name",
              skr.get("name"), sec, "cred secretRef.name")

    # key + mountPath: the single key projected to secret-file under the path.
    vol0 = _vol(ctx, agent, "credential-0")
    ctx.prove("crd_field", "Agent.spec.credentials[].fileMode",
              (vol0.get("secret") or {}).get("defaultMode"), 256,
              "cred defaultMode is the fileMode")
    items = (vol0.get("secret") or {}).get("items") or []
    ctx.assert_eq("j56.cred.item.key", (items[0] or {}).get("key") if items else None,
                  "a-key")
    m0 = _mount(ctx, agent, "credential-0")
    ctx.prove("crd_field", "Agent.spec.credentials[].mountPath",
              (m0 or {}).get("mountPath"), "/etc/j56-token", "cred mountPath")

    # no key + mountPath: the whole secret becomes a directory.
    vol1 = _vol(ctx, agent, "credential-1")
    ctx.assert_eq("j56.cred.whole.secretName",
                  (vol1.get("secret") or {}).get("secretName"), sec)
    ctx.assert_eq("j56.cred.whole.noitems",
                  (vol1.get("secret") or {}).get("items"), None)
    ctx.assert_eq("j56.cred.whole.filemode",
                  (vol1.get("secret") or {}).get("defaultMode"), 384)
    m1 = _mount(ctx, agent, "credential-1")
    ctx.assert_eq("j56.cred.whole.mount",
                  (m1 or {}).get("mountPath"), "/etc/j56-dir")
    ctx.env.cluster.delete_agent(agent, ns)


# ---------------------------------------------------------------------------
# J56-02 compaction: every field lands in the rendered compaction.toml.
# ---------------------------------------------------------------------------
def run_compaction(ctx, engine):
    agent = "j56-compact"
    cfg = {"auto": True, "beforeRetry": True, "instructions": "compact the logs",
           "keepTokens": 64, "model": "compaction-model-42", "thresholdTokens": 2048}
    ctx.env.cluster.create_agent(agent, ctx.env.namespace,
                                 {"engine": engine, "compaction": cfg})

    def _check():
        cm = ctx.env.cluster.get("configmap", "%s-compaction" % agent,
                                 ctx.env.namespace)
        if cm is None:
            return None
        data = (cm.get("data") or {})
        return data.get("compaction.toml")

    toml = ""
    try:
        poll_until(lambda: _check() is not None, timeout=150.0, interval=2.0,
                   desc="configmap %s-compaction" % agent)
        toml = _check() or ""
    except TimeoutError:
        toml = ""

    ctx.prove("crd_field", "Agent.spec.compaction.auto",
              "auto = true" in toml, True, "compaction.auto")
    ctx.prove("crd_field", "Agent.spec.compaction.beforeRetry",
              "before_retry = true" in toml, True, "compaction.before_retry")
    ctx.prove("crd_field", "Agent.spec.compaction.keepTokens",
              "keep_tokens = 64" in toml, True, "compaction.keep_tokens")
    ctx.prove("crd_field", "Agent.spec.compaction.thresholdTokens",
              "threshold_tokens = 2048" in toml, True, "compaction.threshold_tokens")
    ctx.prove("crd_field", "Agent.spec.compaction.model",
              'model = "compaction-model-42"' in toml, True, "compaction.model")
    ctx.prove("crd_field", "Agent.spec.compaction.instructions",
              'instructions = "compact the logs"' in toml, True, "compaction.instructions")
    ctx.env.cluster.delete_agent(agent, ctx.env.namespace)


CASES = [
    CaseSpec(case_id="J56-01", title="credentials into the executor pod",
             journey="J56",
             description="a keyed credential becomes an env var from the Secret and "
                         "a single-key file mount with fileMode; a keyless credential "
                         "becomes a whole-Secret directory mount",
             run=run_credentials,
             replaces=["case_agent_credentials_env",
                       "case_agent_credentials_file"]),
    CaseSpec(case_id="J56-02", title="compaction rendered into compaction.toml",
             journey="J56",
             description="spec.compaction auto/beforeRetry/keepTokens/thresholdTokens/"
                         "model/instructions all appear in the <agent>-compaction "
                         "ConfigMap's compaction.toml",
             run=run_compaction,
             replaces=["case_agent_compaction_all"]),
]
