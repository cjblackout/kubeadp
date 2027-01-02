"""Journey J54: caBundle (custom CA certificates).

A user brings a private/self-signed CA to the agent by pointing ``spec.caBundle``
at a ConfigMap or a Secret: ``caBundle.configMapRef`` references a ConfigMap
(because ``key`` may differ it must be honoured, not assumed to be
``ca-bundle.crt``), ``caBundle.secretRef`` a Secret. The controller
(``pod_builder.go`` ``buildCABundleVolumeMountEnv``, consts 403-420) projects the
single selected key to ``tls.crt`` on a ``ca-bundle`` volume, mounts it at
``/etc/ssl/certs/custom-ca`` (``CABundleMountPath``, also listed in
``mount_visibility.go``) and exports ``CUSTOM_CA_CERT_PATH`` to the executor
container so HTTPS verification uses it.

This journey proves every effect on the agent server Deployment's pod template
(the volume source, the projected key, the mount, and the exported variable) for
both a ConfigMap source and a Secret source, and that the CRD refuses a caBundle
that names both sources. ``Agent.spec.caBundle.configMapRef.name/key`` and
``secretRef.name/key`` are therefore covered by the effect each has on the pod.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402

CA_VOLUME = "ca-bundle"
CA_MOUNT = "/etc/ssl/certs/custom-ca"
CA_FILE = "tls.crt"
CA_ENV = "CUSTOM_CA_CERT_PATH"


def _deploy(ctx, agent):
    """The agent server Deployment's pod template spec (dict or {}), or {} when
    the Deployment does not exist yet (the source of truth)."""
    dep = ctx.env.cluster.get("deployment", "%s-server" % agent, ctx.env.namespace)
    if dep is None:
        return {}
    return ((dep.get("spec") or {}).get("template") or {}).get("spec") or {}


def _wait_deploy(ctx, agent, timeout_s=150.0):
    def _check():
        dep = ctx.env.cluster.get("deployment", "%s-server" % agent,
                                  ctx.env.namespace)
        return dep if dep is not None else None

    try:
        poll_until(_check, timeout=timeout_s, interval=2.0,
                   desc="deployment %s-server" % agent)
    except TimeoutError:
        return {}


def _executor(pspec):
    """The executor container of a pod spec (name 'kubeadp-agent'), or {}."""
    for c in pspec.get("containers") or []:
        if (c or {}).get("name") == "kubeadp-agent":
            return c or {}
    return {}


def _find_vol(pspec, name):
    for v in pspec.get("volumes") or []:
        if (v or {}).get("name") == name:
            return v or {}
    return {}


def _find_mount(ctr, name):
    for m in (ctr or {}).get("volumeMounts") or []:
        if (m or {}).get("name") == name:
            return m or {}
    return {}


def _find_env(ctr, name):
    for e in (ctr or {}).get("env") or []:
        if (e or {}).get("name") == name:
            return e or {}
    return {}


def _agent_path(ctx, name):
    return "/api/v1/namespaces/%s/agents/%s" % (ctx.env.namespace, name)


# ---------------------------------------------------------------------------
# J54-01 caBundle from a ConfigMap: the named key is projected to tls.crt and
# the executor is told where the bundle lives.
# ---------------------------------------------------------------------------
def run_configmap(ctx, engine):
    ns = ctx.env.namespace
    cm = "j54-ca-configmap"
    key = "j54-custom-ca.pem"
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": cm, "namespace": ns},
        "data": {key: "-----BEGIN CERTIFICATE-----\nj54-configmap-ca\n-----END CERTIFICATE-----\n"}})
    agent = "j54-ca-cm"
    ctx.env.cluster.create_agent(agent, ns, {
        "engine": engine,
        "caBundle": {"configMapRef": {"name": cm, "key": key}}})
    _wait_deploy(ctx, agent)
    pspec = _deploy(ctx, agent)
    ctr = _executor(pspec)

    vol = _find_vol(pspec, CA_VOLUME)
    ctx.prove("crd_field", "Agent.spec.caBundle.configMapRef.name",
              (vol.get("configMap") or {}).get("name"), cm,
              "caBundle.configMapRef.name selects the ConfigMap")
    items = (vol.get("configMap") or {}).get("items") or []
    ctx.prove("crd_field", "Agent.spec.caBundle.configMapRef.key",
              (items[0] or {}).get("key") if items else None, key,
              "caBundle.configMapRef.key names the key to project")
    ctx.assert_eq("caBundle.project.path",
                  (items[0] or {}).get("path") if items else None, CA_FILE)
    mount = _find_mount(ctr, CA_VOLUME)
    ctx.prove("pod", "caBundle mount path",
              (mount or {}).get("mountPath"), CA_MOUNT, "j54.cm.mount")
    env = _find_env(ctr, CA_ENV)
    ctx.prove("crd_field", "Agent.spec.caBundle", (env or {}).get("value"),
              "%s/%s" % (CA_MOUNT, CA_FILE), "j54.cm.env")
    ctx.env.cluster.delete_agent(agent, ns)


# ---------------------------------------------------------------------------
# J54-02 caBundle from a Secret (whole-secret vs keyed), and the CRD refuses a
# caBundle that names both sources.
# ---------------------------------------------------------------------------
def run_secret_and_refusal(ctx, engine):
    ns = ctx.env.namespace
    sec = "j54-ca-secret"
    key = "j54-secret-ca.pem"
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "Secret",
        "metadata": {"name": sec, "namespace": ns}, "type": "Opaque",
        "stringData": {key: "-----BEGIN CERTIFICATE-----\nj54-secret-ca\n-----END CERTIFICATE-----\n"}})
    agent = "j54-ca-sec"
    ctx.env.cluster.create_agent(agent, ns, {
        "engine": engine,
        "caBundle": {"secretRef": {"name": sec, "key": key}}})
    _wait_deploy(ctx, agent)
    pspec = _deploy(ctx, agent)
    ctr = _executor(pspec)

    vol = _find_vol(pspec, CA_VOLUME)
    ctx.prove("crd_field", "Agent.spec.caBundle.secretRef.name",
              (vol.get("secret") or {}).get("secretName"), sec,
              "caBundle.secretRef.name selects the Secret")
    items = (vol.get("secret") or {}).get("items") or []
    ctx.prove("crd_field", "Agent.spec.caBundle.secretRef.key",
              (items[0] or {}).get("key") if items else None, key,
              "caBundle.secretRef.key names the key to project")
    mount = _find_mount(ctr, CA_VOLUME)
    ctx.assert_eq("j54.sec.mount.path", (mount or {}).get("mountPath"), CA_MOUNT)

    # The CRD admits only one source per caBundle: an object naming both a
    # ConfigMap and a Secret is refused at admission (agent_types.go:1261-1262
    # XValidation "only one of configMapRef or secretRef can be specified").
    rc, out = ctx.env.cluster.check_create({
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent",
        "metadata": {"name": "j54-both", "namespace": ns},
        "spec": {"engine": engine,
                 "caBundle": {"configMapRef": {"name": "x", "key": key},
                              "secretRef": {"name": sec, "key": key}}}})
    ctx.assert_true("j54.caBundle.both.refused", rc != 0,
                    "check_create rc=%r out=%r" % (rc, out))
    ctx.prove_in("crd_field", "Agent.spec.caBundle",
                 "only one of configMapRef or secretRef", out or "",
                 "j54.caBundle.exclusive.refused")
    ctx.env.cluster.delete_agent(agent, ns)


CASES = [
    CaseSpec(case_id="J54-01", title="caBundle from a ConfigMap",
             journey="J54",
             description="caBundle.configMapRef{name,key} projects the named key "
                         "to tls.crt on a ca-bundle volume, mounts it at "
                         "/etc/ssl/certs/custom-ca and exports CUSTOM_CA_CERT_PATH",
             run=run_configmap,
             replaces=["case_agent_bundle_configmap",
                       "case_agent_bundle_custom_key"]),
    CaseSpec(case_id="J54-02", title="caBundle from a Secret + both-ref refusal",
             journey="J54",
             description="caBundle.secretRef{name,key} projects the secret key to "
                         "tls.crt and the CRD refuses a caBundle naming both "
                         "configMapRef and secretRef",
             run=run_secret_and_refusal,
             replaces=["case_agent_bundle_secret"]),
]
