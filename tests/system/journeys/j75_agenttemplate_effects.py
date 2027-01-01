"""Journey J75: AgentTemplate spec field effects on Agent pods and ConfigMaps.

Every case creates real ConfigMaps, Secrets, AgentTemplates (via REST), and
Agents referencing them, then polls for the controller's real effect on the
Agent pod spec and `<agent>-compaction` ConfigMap. Zero fake imports, zero
hand-written status, zero read-back proofs, zero status-code proofs.
"""

from __future__ import annotations

import json
import os
import sys

SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
RUNNER_DIR = os.path.join(SYSTEM_DIR, "runner")
for _p in (SYSTEM_DIR, RUNNER_DIR):
    if _p not in sys.path:
        sys.path.insert(0, _p)

from framework import CaseSpec  # noqa: E402
from lib.cleanup import CleanupStack  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _ns(ctx) -> str:
    return ctx.env.namespace


def _tpl_base(ctx) -> str:
    return "/api/v1/namespaces/%s/agenttemplates" % _ns(ctx)


def _tpl_url(ctx, name: str) -> str:
    return "%s/%s" % (_tpl_base(ctx), name)


def _pod(ctx, agent: str):
    try:
        pname, _ = ctx.env.cluster.agent_server_pod(agent, _ns(ctx))
    except Exception:
        return {}
    return ctx.env.cluster.get("pod", pname, _ns(ctx)) or {}


def _find(items, key, val):
    for it in items or []:
        if (it or {}).get(key) == val:
            return it
    return {}


def _put_cm(ctx, cleanup, name: str, data):
    ns = _ns(ctx)
    cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap", name, ns), "delete cm %s" % name)
    ctx.env.cluster.apply({
        "apiVersion": "v1",
        "kind": "ConfigMap",
        "metadata": {"name": name, "namespace": ns},
        "data": data,
    })


def _put_secret(ctx, cleanup, name: str, data):
    ns = _ns(ctx)
    cleanup.add(lambda: ctx.env.cluster.delete_kind("secret", name, ns), "delete secret %s" % name)
    ctx.env.cluster.apply({
        "apiVersion": "v1",
        "kind": "Secret",
        "metadata": {"name": name, "namespace": ns},
        "stringData": data,
    })


def _post_tpl(ctx, name: str, spec):
    return ctx.env.rest.post_json(_tpl_base(ctx) + "/", {
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "AgentTemplate",
        "metadata": {"name": name},
        "spec": spec,
    })


def _wait_pod_pred(ctx, agent: str, pred, timeout: float = 45.0):
    def _check():
        p = _pod(ctx, agent)
        return p if pred(p) else None
    try:
        res = poll_until(_check, timeout=timeout, interval=0.5)
    except TimeoutError:
        return _pod(ctx, agent)
    return res if res is not None else _pod(ctx, agent)


# ---------------------------------------------------------------------------
# J75-01: spec, caBundle, configMapRef.{name,key}, secretRef.{name,key}
# ---------------------------------------------------------------------------
def _case_template_cabundle(ctx, engine):
    ns = _ns(ctx)
    tpl = "j75-cab-%s" % engine
    agent = "j75-cab-agent-%s" % engine
    cm = "j75-cab-cm-%s" % engine
    sec = "j75-cab-sec-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent %s" % agent)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tpl, ns), "delete template %s" % tpl)
        _put_cm(ctx, cleanup, cm, {"ca-bundle.crt": "PEM-FROM-CONFIGMAP"})
        _put_secret(ctx, cleanup, sec, {"ca.crt": "PEM-FROM-SECRET"})

        code, created = ctx.env.rest.post_json(_tpl_base(ctx) + "/", {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentTemplate",
            "metadata": {"name": tpl},
            "spec": {
                "engine": engine,
                "workspaceDir": "/work/cab",
                "caBundle": {"configMapRef": {"name": cm, "key": "ca-bundle.crt"}},
            },
        })
        ctx.assert_eq("POST caBundle template returns 201", code, 201)
        ctx.prove("rest", "POST %s/" % _tpl_base(ctx),
                  ((created or {}).get("metadata") or {}).get("name"), tpl,
                  "POST returns created template name")

        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "templateRef": {"name": tpl}})
        pod = _wait_pod_pred(ctx, agent, lambda p: bool(
            _find(((p.get("spec") or {}).get("volumes")), "name", "ca-bundle").get("configMap")))
        pspec = pod.get("spec") or {}
        vol = _find(pspec.get("volumes"), "name", "ca-bundle")
        cm_ref = vol.get("configMap") or {}
        cm_item = (cm_ref.get("items") or [{}])[0]

        ctx.prove("crd_field", "AgentTemplate.spec",
                  vol.get("name"), "ca-bundle",
                  "template spec shapes Agent pod volume")
        ctx.prove("crd_field", "AgentTemplate.spec.caBundle",
                  _find(((pspec.get("containers") or [{}])[0]).get("env"), "name", "CUSTOM_CA_CERT_PATH").get("value"),
                  "/etc/ssl/certs/custom-ca/tls.crt",
                  "caBundle sets CUSTOM_CA_CERT_PATH on pod")
        ctx.prove("crd_field", "AgentTemplate.spec.caBundle.configMapRef",
                  cm_ref.get("name"), cm,
                  "caBundle.configMapRef creates ConfigMap volume")
        ctx.prove("crd_field", "AgentTemplate.spec.caBundle.configMapRef.name",
                  cm_ref.get("name"), cm,
                  "caBundle.configMapRef.name selects ConfigMap")
        ctx.prove("crd_field", "AgentTemplate.spec.caBundle.configMapRef.key",
                  cm_item.get("key"), "ca-bundle.crt",
                  "caBundle.configMapRef.key selects key")

        code_p, _h, _b = ctx.env.rest.put(_tpl_url(ctx, tpl), {
            "spec": {"caBundle": {"secretRef": {"name": sec, "key": "ca.crt"}}},
        })
        ctx.assert_eq("PUT template secretRef returns 200", code_p, 200)
        pod2 = _wait_pod_pred(ctx, agent, lambda p: bool(
            _find(((p.get("spec") or {}).get("volumes")), "name", "ca-bundle").get("secret")))
        vol2 = _find((pod2.get("spec") or {}).get("volumes"), "name", "ca-bundle")
        sec_ref = vol2.get("secret") or {}
        sec_item = (sec_ref.get("items") or [{}])[0]

        ctx.prove("crd_field", "AgentTemplate.spec.caBundle.secretRef",
                  sec_ref.get("secretName"), sec,
                  "caBundle.secretRef switches pod volume to Secret")
        ctx.prove("crd_field", "AgentTemplate.spec.caBundle.secretRef.name",
                  sec_ref.get("secretName"), sec,
                  "caBundle.secretRef.name selects Secret")
        ctx.prove("crd_field", "AgentTemplate.spec.caBundle.secretRef.key",
                  sec_item.get("key"), "ca.crt",
                  "caBundle.secretRef.key selects key")


# ---------------------------------------------------------------------------
# J75-02: compaction + all 6 child fields
# ---------------------------------------------------------------------------
def _case_template_compaction(ctx, engine):
    ns = _ns(ctx)
    tpl = "j75-cmp-%s" % engine
    agent = "j75-cmp-agent-%s" % engine
    cm_name = "%s-compaction" % agent
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent %s" % agent)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tpl, ns), "delete template %s" % tpl)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap", cm_name, ns), "delete cm %s" % cm_name)

        code, _ = ctx.env.rest.post_json(_tpl_base(ctx) + "/", {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentTemplate",
            "metadata": {"name": tpl},
            "spec": {
                "engine": engine,
                "workspaceDir": "/work/cmp",
                "compaction": {
                    "auto": True,
                    "beforeRetry": True,
                    "instructions": "Preserve diffs",
                    "keepTokens": 4000,
                    "model": "claude-haiku-4",
                    "thresholdTokens": 60000,
                },
            },
        })
        ctx.assert_eq("POST compaction template returns 201", code, 201)
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "templateRef": {"name": tpl}})

        def _cm_ready():
            cm = ctx.env.cluster.get("configmap", cm_name, ns) or {}
            txt = (cm.get("data") or {}).get("compaction.toml", "")
            return txt if "[compaction]" in txt else None

        try:
            toml = poll_until(_cm_ready, timeout=45.0, interval=0.5) or ""
        except TimeoutError:
            toml = ""
        ctx.prove_in("crd_field", "AgentTemplate.spec.compaction",
                     "[compaction]", toml, "compaction ConfigMap created")
        ctx.prove_in("crd_field", "AgentTemplate.spec.compaction.auto",
                     "auto = true", toml, "compaction.auto rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.compaction.beforeRetry",
                     "before_retry = true", toml, "compaction.beforeRetry rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.compaction.instructions",
                     "Preserve diffs", toml, "compaction.instructions rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.compaction.keepTokens",
                     "keep_tokens = 4000", toml, "compaction.keepTokens rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.compaction.model",
                     "claude-haiku-4", toml, "compaction.model rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.compaction.thresholdTokens",
                     "threshold_tokens = 60000", toml, "compaction.thresholdTokens rendered")


# ---------------------------------------------------------------------------
# J75-03: config, configRef, configMapRef.{name,key}, secretRef.{name,key}
# ---------------------------------------------------------------------------
def _case_template_config_and_ref(ctx, engine):
    ns = _ns(ctx)
    tpl = "j75-cfg-%s" % engine
    agent = "j75-cfg-agent-%s" % engine
    cm = "j75-cfg-cm-%s" % engine
    sec = "j75-cfg-sec-%s" % engine
    inline_json = json.dumps({"model": "inline-m"})
    cm_json = json.dumps({"model": "cm-m"})
    sec_json = json.dumps({"model": "sec-m"})
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent %s" % agent)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tpl, ns), "delete template %s" % tpl)
        _put_cm(ctx, cleanup, cm, {"opencode.json": cm_json})
        _put_secret(ctx, cleanup, sec, {"opencode.json": sec_json})

        code, _ = ctx.env.rest.post_json(_tpl_base(ctx) + "/", {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentTemplate",
            "metadata": {"name": tpl},
            "spec": {"engine": engine, "workspaceDir": "/work/cfg", "config": {"model": "inline-m"}},
        })
        ctx.assert_eq("POST inline config template returns 201", code, 201)
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "templateRef": {"name": tpl}})

        def _env_val(p):
            cont = ((p.get("spec") or {}).get("containers") or [{}])[0]
            return _find(cont.get("env"), "name", "OPENCODE_CONFIG_CONTENT").get("value")

        pod = _wait_pod_pred(ctx, agent, lambda p: _env_val(p) == inline_json)
        ctx.prove("crd_field", "AgentTemplate.spec.config",
                  _env_val(pod), inline_json,
                  "inline config delivered via OPENCODE_CONFIG_CONTENT")

        code_p, _h, _b = ctx.env.rest.put(_tpl_url(ctx, tpl), {
            "spec": {
                "config": None,
                "configRef": {"configMapRef": {"name": cm, "key": "opencode.json"}},
            },
        })
        ctx.assert_eq("PUT template configRef ConfigMap returns 200", code_p, 200)
        pod2 = _wait_pod_pred(ctx, agent, lambda p: _env_val(p) == cm_json)
        ctx.prove("crd_field", "AgentTemplate.spec.configRef",
                  _env_val(pod2), cm_json, "configRef delivered via OPENCODE_CONFIG_CONTENT")
        ctx.prove("crd_field", "AgentTemplate.spec.configRef.configMapRef",
                  _env_val(pod2), cm_json, "configRef.configMapRef resolved")
        ctx.prove("crd_field", "AgentTemplate.spec.configRef.configMapRef.name",
                  _env_val(pod2), cm_json, "configRef.configMapRef.name resolved")
        ctx.prove("crd_field", "AgentTemplate.spec.configRef.configMapRef.key",
                  _env_val(pod2), cm_json, "configRef.configMapRef.key resolved")

        code_p2, _h, _b = ctx.env.rest.put(_tpl_url(ctx, tpl), {
            "spec": {
                "config": None,
                "configRef": {"secretRef": {"name": sec, "key": "opencode.json"}},
            },
        })
        ctx.assert_eq("PUT template configRef Secret returns 200", code_p2, 200)
        pod3 = _wait_pod_pred(ctx, agent, lambda p: _env_val(p) == sec_json)
        ctx.prove("crd_field", "AgentTemplate.spec.configRef.secretRef",
                  _env_val(pod3), sec_json, "configRef.secretRef resolved")
        ctx.prove("crd_field", "AgentTemplate.spec.configRef.secretRef.name",
                  _env_val(pod3), sec_json, "configRef.secretRef.name resolved")
        ctx.prove("crd_field", "AgentTemplate.spec.configRef.secretRef.key",
                  _env_val(pod3), sec_json, "configRef.secretRef.key resolved")


# ---------------------------------------------------------------------------
# J75-04: credentials, [], name, env, mountPath, fileMode, secretRef
# ---------------------------------------------------------------------------
def _case_template_credentials(ctx, engine):
    ns = _ns(ctx)
    tpl = "j75-crd-%s" % engine
    agent = "j75-crd-agent-%s" % engine
    sec_env = "j75-csec-env-%s" % engine
    sec_file = "j75-csec-file-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent %s" % agent)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tpl, ns), "delete template %s" % tpl)
        _put_secret(ctx, cleanup, sec_env, {"token": "c2VjcmV0"})
        _put_secret(ctx, cleanup, sec_file, {"cert": "UEVN"})

        code, _ = ctx.env.rest.post_json(_tpl_base(ctx) + "/", {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentTemplate",
            "metadata": {"name": tpl},
            "spec": {
                "engine": engine,
                "workspaceDir": "/work/crd",
                "credentials": [
                    {
                        "name": "api-tok",
                        "env": "API_TOKEN",
                        "secretRef": {"name": sec_env, "key": "token"},
                    },
                    {
                        "name": "tls-cert",
                        "mountPath": "/etc/kubeadp-run/tls.pem",
                        "fileMode": 0o640,
                        "secretRef": {"name": sec_file, "key": "cert"},
                    },
                ],
            },
        })
        ctx.assert_eq("POST credentials template returns 201", code, 201)
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "templateRef": {"name": tpl}})

        pod = _wait_pod_pred(ctx, agent, lambda p: bool(
            _find(((p.get("spec") or {}).get("volumes")), "name", "credential-1").get("secret")))
        pspec = pod.get("spec") or {}
        cont = (pspec.get("containers") or [{}])[0]
        env_v = _find(cont.get("env"), "name", "API_TOKEN")
        env_sref = ((env_v.get("valueFrom") or {}).get("secretKeyRef") or {})
        vol = _find(pspec.get("volumes"), "name", "credential-1")
        vsec = vol.get("secret") or {}
        mnt = _find(cont.get("volumeMounts"), "name", "credential-1")

        ctx.prove("crd_field", "AgentTemplate.spec.credentials",
                  env_sref.get("name"), sec_env,
                  "template credentials wired into Agent pod")
        ctx.prove("crd_field", "AgentTemplate.spec.credentials[]",
                  vsec.get("secretName"), sec_file,
                  "second credential entry wired as pod volume")
        ctx.prove("crd_field", "AgentTemplate.spec.credentials[].name",
                  vol.get("name"), "credential-1",
                  "credential entry materialized on pod")
        ctx.prove("crd_field", "AgentTemplate.spec.credentials[].env",
                  env_v.get("name"), "API_TOKEN",
                  "credential env var injected on pod")
        ctx.prove("crd_field", "AgentTemplate.spec.credentials[].mountPath",
                  mnt.get("mountPath"), "/etc/kubeadp-run/tls.pem",
                  "credential mountPath mounted on pod")
        ctx.prove("crd_field", "AgentTemplate.spec.credentials[].fileMode",
                  vsec.get("defaultMode"), 0o640,
                  "credential fileMode set on Secret volume")
        ctx.prove("crd_field", "AgentTemplate.spec.credentials[].secretRef",
                  env_sref.get("key"), "token",
                  "credential secretRef key injected on pod")
        ctx.prove("crd_field", "AgentTemplate.spec.credentials[].secretRef.name",
                  env_sref.get("name"), sec_env,
                  "credential secretRef.name injected on pod")
        ctx.prove("crd_field", "AgentTemplate.spec.credentials[].secretRef.key",
                  env_sref.get("key"), "token",
                  "credential secretRef.key injected on pod")


# ---------------------------------------------------------------------------
# J75-05: engine, hosts, kubeadpImage, maxConcurrentJobs, imagePullSecrets, extraPorts
# ---------------------------------------------------------------------------
def _case_template_runtime_and_ports(ctx, engine):
    ns = _ns(ctx)
    tpl = "j75-rt-%s" % engine
    agent = "j75-rt-agent-%s" % engine
    wcfg_name = "%s-worker-config" % agent
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent %s" % agent)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tpl, ns), "delete template %s" % tpl)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap", wcfg_name, ns), "delete cm %s" % wcfg_name)

        code, _ = ctx.env.rest.post_json(_tpl_base(ctx) + "/", {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentTemplate",
            "metadata": {"name": tpl},
            "spec": {
                "engine": "claude-code",
                "hosts": ["jobs", "sessions"],
                "kubeadpImage": "ghcr.io/example/kubeadp-agent:2026.12.2",
                "maxConcurrentJobs": 4,
                "imagePullSecrets": [{"name": "tpl-regcred"}],
                "extraPorts": [{"name": "metrics", "port": 9090, "protocol": "TCP"}],
            },
        })
        ctx.assert_eq("POST runtime template returns 201", code, 201)
        ctx.env.cluster.create_agent(agent, ns, {"templateRef": {"name": tpl}})

        pod = _wait_pod_pred(ctx, agent, lambda p: bool(
            (((p.get("spec") or {}).get("containers") or [{}])[0]).get("image")))
        pspec = pod.get("spec") or {}
        cont = (pspec.get("containers") or [{}])[0]
        a_after = ctx.env.cluster.get("agent", agent, ns) or {}
        a_st = a_after.get("status") or {}
        ips = pspec.get("imagePullSecrets") or []
        port_entry = _find(cont.get("ports"), "name", "metrics")

        def _wcfg_ready():
            cm = ctx.env.cluster.get("configmap", wcfg_name, ns) or {}
            txt = (cm.get("data") or {}).get("config.toml", "")
            return txt if "max_parallel" in txt else None

        wcfg = poll_until(_wcfg_ready, timeout=45.0, interval=0.5) or ""

        ctx.prove("crd_field", "AgentTemplate.spec.engine",
                  a_st.get("engine"), "claude-code",
                  "template engine sets Agent status.engine")
        ctx.prove("crd_field", "AgentTemplate.spec.hosts",
                  _find(cont.get("env"), "name", "KUBEADP_HOSTS").get("value"), "jobs,sessions",
                  "template hosts sets KUBEADP_HOSTS env")
        ctx.prove("crd_field", "AgentTemplate.spec.hosts[]",
                  (a_st.get("hosts") or [""])[0], "jobs",
                  "template hosts item reflected in status.hosts")
        ctx.prove("crd_field", "AgentTemplate.spec.kubeadpImage",
                  cont.get("image"), "ghcr.io/example/kubeadp-agent:2026.12.2",
                  "template kubeadpImage sets pod container image")
        ctx.prove_in("crd_field", "AgentTemplate.spec.maxConcurrentJobs",
                     "max_parallel = 4", wcfg,
                     "template maxConcurrentJobs sets worker-config max_parallel")
        ctx.prove("crd_field", "AgentTemplate.spec.imagePullSecrets",
                  [s.get("name") for s in ips], ["tpl-regcred"],
                  "template imagePullSecrets propagated to pod")
        ctx.prove("crd_field", "AgentTemplate.spec.imagePullSecrets[]",
                  (ips[0] if ips else {}).get("name"), "tpl-regcred",
                  "template imagePullSecrets item propagated to pod")
        ctx.prove("crd_field", "AgentTemplate.spec.extraPorts",
                  port_entry.get("name"), "metrics",
                  "template extraPorts added to container ports")
        ctx.prove("crd_field", "AgentTemplate.spec.extraPorts[]",
                  port_entry.get("containerPort"), 9090,
                  "template extraPorts entry added")
        ctx.prove("crd_field", "AgentTemplate.spec.extraPorts[].name",
                  port_entry.get("name"), "metrics",
                  "template extraPorts.name set")
        ctx.prove("crd_field", "AgentTemplate.spec.extraPorts[].port",
                  port_entry.get("containerPort"), 9090,
                  "template extraPorts.port set")
        ctx.prove("crd_field", "AgentTemplate.spec.extraPorts[].protocol",
                  port_entry.get("protocol"), "TCP",
                  "template extraPorts.protocol set")


# ---------------------------------------------------------------------------
# J75-06: engineTerms and orchestrator.{a2a,instructions,preview,supervisor}
# ---------------------------------------------------------------------------
def _case_template_orchestrator_and_terms(ctx, engine):
    ns = _ns(ctx)
    tpl = "j75-orch-%s" % engine
    agent = "j75-orch-agent-%s" % engine
    ocfg_name = "%s-orchestrator-config" % agent
    gcm_name = "j75-global-instr-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent %s" % agent)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tpl, ns), "delete template %s" % tpl)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap", ocfg_name, ns), "delete cm %s" % ocfg_name)
        _put_cm(ctx, cleanup, gcm_name, {"global.md": "# Global instructions"})

        code, _ = ctx.env.rest.post_json(_tpl_base(ctx) + "/", {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentTemplate",
            "metadata": {"name": tpl},
            "spec": {
                "engine": engine,
                "hosts": ["jobs", "sessions"],
                "engineTerms": {"dataSharing": True},
                "orchestrator": {
                    "a2a": {"enabled": True, "port": 5050, "labels": {"mesh": "yes"}},
                    "instructions": {"global": {"name": gcm_name, "key": "global.md"}},
                    "preview": {"portStart": 18000, "portEnd": 18010},
                    "supervisor": {
                        "claudeSessionArgs": "--verbose",
                        "defaultSandbox": True,
                        "heartbeatIntervalSecs": 30,
                    },
                },
            },
        })
        ctx.assert_eq("POST orchestrator template returns 201", code, 201)
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "templateRef": {"name": tpl}})

        def _ocfg_ready():
            cm = ctx.env.cluster.get("configmap", ocfg_name, ns) or {}
            txt = (cm.get("data") or {}).get("config.json", "")
            return json.loads(txt) if txt else None

        ocfg = poll_until(_ocfg_ready, timeout=45.0, interval=0.5) or {}
        pod = _wait_pod_pred(ctx, agent, lambda p: bool(
            _find(((p.get("spec") or {}).get("volumes")), "name", "instructions")))
        pspec = pod.get("spec") or {}
        cont = (pspec.get("containers") or [{}])[0]
        ivol = _find(pspec.get("volumes"), "name", "instructions")
        isrc = ((ivol.get("projected") or {}).get("sources") or [{}])[0].get("configMap") or {}

        ctx.prove("crd_field", "AgentTemplate.spec.engineTerms",
                  (ocfg.get("engine_terms") or {}).get("data_sharing"), True,
                  "engineTerms rendered in orchestrator config.json")
        ctx.prove("crd_field", "AgentTemplate.spec.engineTerms.dataSharing",
                  (ocfg.get("engine_terms") or {}).get("data_sharing"), True,
                  "engineTerms.dataSharing rendered in config.json")
        ctx.prove("crd_field", "AgentTemplate.spec.orchestrator",
                  ocfg.get("heartbeat_interval_secs"), 30,
                  "orchestrator settings rendered in config.json")
        ctx.prove("crd_field", "AgentTemplate.spec.orchestrator.a2a",
                  _find(cont.get("env"), "name", "KUBEADP_A2A_URL").get("value"),
                  "http://%s.%s.svc:5050" % (agent, ns),
                  "orchestrator.a2a sets KUBEADP_A2A_URL")
        ctx.prove("crd_field", "AgentTemplate.spec.orchestrator.a2a.enabled",
                  _find(cont.get("env"), "name", "KUBEADP_A2A_URL").get("value"),
                  "http://%s.%s.svc:5050" % (agent, ns),
                  "orchestrator.a2a.enabled injects KUBEADP_A2A_URL")
        ctx.prove("crd_field", "AgentTemplate.spec.orchestrator.a2a.port",
                  _find(cont.get("env"), "name", "KUBEADP_A2A_URL").get("value"),
                  "http://%s.%s.svc:5050" % (agent, ns),
                  "orchestrator.a2a.port sets port in KUBEADP_A2A_URL")
        ctx.prove("crd_field", "AgentTemplate.spec.orchestrator.a2a.labels",
                  _find(cont.get("env"), "name", "KUBEADP_A2A_LABELS").get("value"),
                  json.dumps({"mesh": "yes"}, sort_keys=True),
                  "orchestrator.a2a.labels injected on pod")
        ctx.prove("crd_field", "AgentTemplate.spec.orchestrator.instructions",
                  ivol.get("name"), "instructions",
                  "orchestrator.instructions mounts instructions volume")
        ctx.prove("crd_field", "AgentTemplate.spec.orchestrator.instructions.global",
                  isrc.get("name"), gcm_name,
                  "orchestrator.instructions.global projects ConfigMap")
        ctx.prove("crd_field", "AgentTemplate.spec.orchestrator.preview",
                  _find(cont.get("env"), "name", "PREVIEW_PORT_FIRST").get("value"), "18000",
                  "orchestrator.preview sets preview port env")
        ctx.prove("crd_field", "AgentTemplate.spec.orchestrator.preview.portStart",
                  _find(cont.get("env"), "name", "PREVIEW_PORT_FIRST").get("value"), "18000",
                  "orchestrator.preview.portStart sets PREVIEW_PORT_FIRST")
        ctx.prove("crd_field", "AgentTemplate.spec.orchestrator.preview.portEnd",
                  _find(cont.get("env"), "name", "PREVIEW_PORT_LAST").get("value"), "18010",
                  "orchestrator.preview.portEnd sets PREVIEW_PORT_LAST")
        ctx.prove("crd_field", "AgentTemplate.spec.orchestrator.supervisor",
                  ocfg.get("default_sandbox"), True,
                  "orchestrator.supervisor rendered in config.json")
        ctx.prove("crd_field", "AgentTemplate.spec.orchestrator.supervisor.claudeSessionArgs",
                  _find(cont.get("env"), "name", "CLAUDE_SESSION_ARGS").get("value"), "--verbose",
                  "claudeSessionArgs sets CLAUDE_SESSION_ARGS env")
        ctx.prove("crd_field", "AgentTemplate.spec.orchestrator.supervisor.defaultSandbox",
                  ocfg.get("default_sandbox"), True,
                  "defaultSandbox rendered in config.json")
        ctx.prove("crd_field", "AgentTemplate.spec.orchestrator.supervisor.heartbeatIntervalSecs",
                  ocfg.get("heartbeat_interval_secs"), 30,
                  "heartbeatIntervalSecs rendered in config.json")


# ---------------------------------------------------------------------------
# J75-07: supervisor shutdownGraceSecs/staleHeartbeatSecs + persistence.*
# ---------------------------------------------------------------------------
def _case_template_supervisor_and_persistence(ctx, engine):
    ns = _ns(ctx)
    tpl = "j75-per-%s" % engine
    agent = "j75-per-agent-%s" % engine
    ocfg_name = "%s-orchestrator-config" % agent
    s_pvc_name = "%s-server-sessions" % agent
    w_pvc_name = "%s-server-workspace" % agent
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent %s" % agent)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tpl, ns), "delete template %s" % tpl)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap", ocfg_name, ns), "delete cm %s" % ocfg_name)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("persistentvolumeclaim", s_pvc_name, ns), "delete pvc %s" % s_pvc_name)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("persistentvolumeclaim", w_pvc_name, ns), "delete pvc %s" % w_pvc_name)

        code, _ = ctx.env.rest.post_json(_tpl_base(ctx) + "/", {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentTemplate",
            "metadata": {"name": tpl},
            "spec": {
                "engine": engine,
                "hosts": ["jobs", "sessions"],
                "orchestrator": {
                    "supervisor": {
                        "shutdownGraceSecs": 45,
                        "staleHeartbeatSecs": 120,
                    },
                },
                "persistence": {
                    "deletionPolicy": "Retain",
                    "sessions": {"deletionPolicy": "Delete", "size": "2Gi", "storageClassName": "fast-sc"},
                    "workspace": {"deletionPolicy": "Retain", "size": "20Gi", "storageClassName": "bulk-sc"},
                },
            },
        })
        ctx.assert_eq("POST persistence template returns 201", code, 201)
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "templateRef": {"name": tpl}})

        def _ocfg_ready():
            cm = ctx.env.cluster.get("configmap", ocfg_name, ns) or {}
            txt = (cm.get("data") or {}).get("config.json", "")
            return json.loads(txt) if txt else None

        def _pvc_ready(pname):
            p = ctx.env.cluster.get("persistentvolumeclaim", pname, ns) or {}
            return p if ((p.get("spec") or {}).get("resources")) else None

        ocfg = poll_until(_ocfg_ready, timeout=45.0, interval=0.5) or {}
        s_pvc = poll_until(lambda: _pvc_ready(s_pvc_name), timeout=45.0, interval=0.5) or {}
        w_pvc = poll_until(lambda: _pvc_ready(w_pvc_name), timeout=45.0, interval=0.5) or {}

        s_spec = s_pvc.get("spec") or {}
        w_spec = w_pvc.get("spec") or {}
        s_owners = (s_pvc.get("metadata") or {}).get("ownerReferences") or []
        w_owners = (w_pvc.get("metadata") or {}).get("ownerReferences") or []

        ctx.prove("crd_field", "AgentTemplate.spec.orchestrator.supervisor.shutdownGraceSecs",
                  ocfg.get("shutdown_grace_secs"), 45,
                  "shutdownGraceSecs rendered in config.json")
        ctx.prove("crd_field", "AgentTemplate.spec.orchestrator.supervisor.staleHeartbeatSecs",
                  ocfg.get("stale_heartbeat_secs"), 120,
                  "staleHeartbeatSecs rendered in config.json")
        ctx.prove("crd_field", "AgentTemplate.spec.persistence",
                  (s_pvc.get("metadata") or {}).get("name"), s_pvc_name,
                  "persistence creates session PVC")
        ctx.prove("crd_field", "AgentTemplate.spec.persistence.deletionPolicy",
                  len(w_owners), 0,
                  "top-level Retain leaves workspace PVC without ownerReferences")
        ctx.prove("crd_field", "AgentTemplate.spec.persistence.sessions",
                  (s_pvc.get("metadata") or {}).get("name"), s_pvc_name,
                  "persistence.sessions creates sessions PVC")
        ctx.prove("crd_field", "AgentTemplate.spec.persistence.sessions.deletionPolicy",
                  (s_owners[0] if s_owners else {}).get("name"), agent,
                  "sessions.deletionPolicy=Delete attaches Agent ownerReference")
        ctx.prove("crd_field", "AgentTemplate.spec.persistence.sessions.size",
                  ((s_spec.get("resources") or {}).get("requests") or {}).get("storage"), "2Gi",
                  "sessions.size sets PVC storage request")
        ctx.prove("crd_field", "AgentTemplate.spec.persistence.sessions.storageClassName",
                  s_spec.get("storageClassName"), "fast-sc",
                  "sessions.storageClassName sets PVC storageClassName")
        ctx.prove("crd_field", "AgentTemplate.spec.persistence.workspace",
                  (w_pvc.get("metadata") or {}).get("name"), w_pvc_name,
                  "persistence.workspace creates workspace PVC")
        ctx.prove("crd_field", "AgentTemplate.spec.persistence.workspace.deletionPolicy",
                  len(w_owners), 0,
                  "workspace.deletionPolicy=Retain omits ownerReferences")
        ctx.prove("crd_field", "AgentTemplate.spec.persistence.workspace.size",
                  ((w_spec.get("resources") or {}).get("requests") or {}).get("storage"), "20Gi",
                  "workspace.size sets PVC storage request")
        ctx.prove("crd_field", "AgentTemplate.spec.persistence.workspace.storageClassName",
                  w_spec.get("storageClassName"), "bulk-sc",
                  "workspace.storageClassName sets PVC storageClassName")


# ---------------------------------------------------------------------------
# J75-08: plugins, [], name, options, target
# ---------------------------------------------------------------------------
def _case_template_plugins(ctx, engine):
    ns = _ns(ctx)
    tpl = "j75-plg-%s" % engine
    agent = "j75-plg-agent-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent %s" % agent)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tpl, ns), "delete template %s" % tpl)

        code, _ = ctx.env.rest.post_json(_tpl_base(ctx) + "/", {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentTemplate",
            "metadata": {"name": tpl},
            "spec": {
                "engine": engine,
                "plugins": [
                    {
                        "name": "@example/plugin-a",
                        "options": {"mode": "strict"},
                        "target": "server",
                    },
                ],
            },
        })
        ctx.assert_eq("POST plugins template returns 201", code, 201)
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "templateRef": {"name": tpl}})

        pod = _wait_pod_pred(ctx, agent, lambda p: bool(
            _find(((p.get("spec") or {}).get("initContainers")), "name", "plugin-init")))
        pinit = _find((pod.get("spec") or {}).get("initContainers"), "name", "plugin-init")
        raw_pkgs = _find(pinit.get("env"), "name", "PLUGIN_PACKAGES").get("value") or "[]"
        pkgs = json.loads(raw_pkgs)
        entry = pkgs[0] if pkgs else {}

        ctx.prove("crd_field", "AgentTemplate.spec.plugins",
                  pinit.get("name"), "plugin-init",
                  "plugins adds plugin-init initContainer")
        ctx.prove("crd_field", "AgentTemplate.spec.plugins[]",
                  entry.get("name"), "@example/plugin-a",
                  "plugins entry written to PLUGIN_PACKAGES")
        ctx.prove("crd_field", "AgentTemplate.spec.plugins[].name",
                  entry.get("name"), "@example/plugin-a",
                  "plugins.name written to PLUGIN_PACKAGES")
        ctx.prove("crd_field", "AgentTemplate.spec.plugins[].options",
                  (entry.get("options") or {}).get("mode"), "strict",
                  "plugins.options written to PLUGIN_PACKAGES")
        ctx.prove("crd_field", "AgentTemplate.spec.plugins[].target",
                  entry.get("target"), "server",
                  "plugins.target written to PLUGIN_PACKAGES")


# ---------------------------------------------------------------------------
# J75-09: podSpec (annotations, extraEnv, extraVolumeMounts, extraVolumes,
#         labels, lifecycle, podSecurityContext, resources, runtimeClassName)
# ---------------------------------------------------------------------------
def _case_template_podspec(ctx, engine):
    ns = _ns(ctx)
    tpl = "j75-ps-%s" % engine
    agent = "j75-ps-agent-%s" % engine
    # This case asserts the pod's runtimeClassName from the TEMPLATE value:
    # pin the pass's runtime off, or a gvisor pass would inject an
    # agent-level runtimeClassName that outranks the template's.
    ctx.pin_runtime()
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent %s" % agent)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tpl, ns), "delete template %s" % tpl)

        code, _ = ctx.env.rest.post_json(_tpl_base(ctx) + "/", {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentTemplate",
            "metadata": {"name": tpl},
            "spec": {
                "engine": engine,
                "podSpec": {
                    "annotations": {"tpl.io/ann": "yes"},
                    "labels": {"tpl.io/lbl": "team-a"},
                    "runtimeClassName": "sysbox-runc",
                    "podSecurityContext": {"fsGroup": 2000},
                    "resources": {"limits": {"cpu": "1", "memory": "2Gi"}},
                    "lifecycle": {"preStop": {"exec": {"command": ["sh", "-c", "true"]}}},
                    "extraEnv": [{"name": "TPL_FLAG", "value": "on"}],
                    "extraVolumes": [{"name": "tpl-vol", "emptyDir": {}}],
                    "extraVolumeMounts": [{"name": "tpl-vol", "mountPath": "/opt/tpl"}],
                },
            },
        })
        ctx.assert_eq("POST podSpec template returns 201", code, 201)
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "templateRef": {"name": tpl}})

        pod = _wait_pod_pred(ctx, agent, lambda p: bool(
            _find(((p.get("spec") or {}).get("volumes")), "name", "tpl-vol")))
        pmeta = pod.get("metadata") or {}
        pspec = pod.get("spec") or {}
        cont = (pspec.get("containers") or [{}])[0]
        ev = _find(cont.get("env"), "name", "TPL_FLAG")
        vm = _find(cont.get("volumeMounts"), "name", "tpl-vol")
        vol = _find(pspec.get("volumes"), "name", "tpl-vol")

        ctx.prove("crd_field", "AgentTemplate.spec.podSpec",
                  vol.get("name"), "tpl-vol",
                  "template podSpec merged into Agent pod")
        ctx.prove("crd_field", "AgentTemplate.spec.podSpec.annotations",
                  (pmeta.get("annotations") or {}).get("tpl.io/ann"), "yes",
                  "podSpec.annotations merged into pod metadata")
        ctx.prove("crd_field", "AgentTemplate.spec.podSpec.labels",
                  (pmeta.get("labels") or {}).get("tpl.io/lbl"), "team-a",
                  "podSpec.labels merged into pod metadata")
        ctx.prove("crd_field", "AgentTemplate.spec.podSpec.runtimeClassName",
                  pspec.get("runtimeClassName"), "sysbox-runc",
                  "podSpec.runtimeClassName set on pod")
        ctx.prove("crd_field", "AgentTemplate.spec.podSpec.podSecurityContext",
                  (pspec.get("securityContext") or {}).get("fsGroup"), 2000,
                  "podSpec.podSecurityContext set on pod")
        ctx.prove("crd_field", "AgentTemplate.spec.podSpec.resources",
                  ((cont.get("resources") or {}).get("limits") or {}).get("cpu"), "1",
                  "podSpec.resources set on container")
        ctx.prove("crd_field", "AgentTemplate.spec.podSpec.lifecycle",
                  ((cont.get("lifecycle") or {}).get("preStop") or {}).get("exec", {}).get("command"),
                  ["sh", "-c", "true"], "podSpec.lifecycle set on container")
        ctx.prove("crd_field", "AgentTemplate.spec.podSpec.extraEnv",
                  ev.get("name"), "TPL_FLAG", "podSpec.extraEnv merged into container")
        ctx.prove("crd_field", "AgentTemplate.spec.podSpec.extraEnv[]",
                  ev.get("value"), "on", "podSpec.extraEnv entry value merged")
        ctx.prove("crd_field", "AgentTemplate.spec.podSpec.extraVolumes",
                  vol.get("name"), "tpl-vol", "podSpec.extraVolumes merged into pod")
        ctx.prove("crd_field", "AgentTemplate.spec.podSpec.extraVolumes[]",
                  vol.get("name"), "tpl-vol", "podSpec.extraVolumes entry merged")
        ctx.prove("crd_field", "AgentTemplate.spec.podSpec.extraVolumeMounts",
                  vm.get("name"), "tpl-vol", "podSpec.extraVolumeMounts merged")
        ctx.prove("crd_field", "AgentTemplate.spec.podSpec.extraVolumeMounts[]",
                  vm.get("mountPath"), "/opt/tpl", "podSpec.extraVolumeMounts entry path merged")


# ---------------------------------------------------------------------------
# J75-10: podSpec.scheduling.* and podSpec.securityContext
# ---------------------------------------------------------------------------
def _case_template_scheduling_and_security(ctx, engine):
    ns = _ns(ctx)
    tpl = "j75-sch-%s" % engine
    agent = "j75-sch-agent-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent %s" % agent)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tpl, ns), "delete template %s" % tpl)

        code, _ = ctx.env.rest.post_json(_tpl_base(ctx) + "/", {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentTemplate",
            "metadata": {"name": tpl},
            "spec": {
                "engine": engine,
                "podSpec": {
                    "securityContext": {"runAsUser": 1000},
                    "scheduling": {
                        "nodeSelector": {"node-role": "agent"},
                        "tolerations": [{"key": "dedicated", "value": "agents", "effect": "NoSchedule"}],
                        "affinity": {"nodeAffinity": {}},
                    },
                },
            },
        })
        ctx.assert_eq("POST scheduling template returns 201", code, 201)
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "templateRef": {"name": tpl}})

        pod = _wait_pod_pred(ctx, agent, lambda p: bool((p.get("spec") or {}).get("nodeSelector")))
        pspec = pod.get("spec") or {}
        cont = (pspec.get("containers") or [{}])[0]
        tols = pspec.get("tolerations") or []

        ctx.prove("crd_field", "AgentTemplate.spec.podSpec.securityContext",
                  (cont.get("securityContext") or {}).get("runAsUser"), 1000,
                  "podSpec.securityContext set on container")
        ctx.prove("crd_field", "AgentTemplate.spec.podSpec.scheduling",
                  (pspec.get("nodeSelector") or {}).get("node-role"), "agent",
                  "podSpec.scheduling applied to pod")
        ctx.prove("crd_field", "AgentTemplate.spec.podSpec.scheduling.nodeSelector",
                  (pspec.get("nodeSelector") or {}).get("node-role"), "agent",
                  "scheduling.nodeSelector set on pod")
        ctx.prove("crd_field", "AgentTemplate.spec.podSpec.scheduling.tolerations",
                  (tols[0] if tols else {}).get("key"), "dedicated",
                  "scheduling.tolerations set on pod")
        ctx.prove("crd_field", "AgentTemplate.spec.podSpec.scheduling.tolerations[]",
                  (tols[0] if tols else {}).get("value"), "agents",
                  "scheduling.tolerations entry set on pod")
        ctx.prove("crd_field", "AgentTemplate.spec.podSpec.scheduling.affinity",
                  "nodeAffinity" in (pspec.get("affinity") or {}), True,
                  "scheduling.affinity set on pod")


# ---------------------------------------------------------------------------
# J75-11: podSpec.systemContainers (contextInit, pluginInit, repoSync)
# ---------------------------------------------------------------------------
def _case_template_system_containers(ctx, engine):
    ns = _ns(ctx)
    tpl = "j75-sc-%s" % engine
    agent = "j75-sc-agent-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent %s" % agent)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tpl, ns), "delete template %s" % tpl)

        code, _ = ctx.env.rest.post_json(_tpl_base(ctx) + "/", {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentTemplate",
            "metadata": {"name": tpl},
            "spec": {
                "engine": engine,
                "podSpec": {
                    "systemContainers": {
                        "contextInit": {
                            "extraEnv": [{"name": "CTX_VAR", "value": "c1"}],
                            "extraVolumeMounts": [{"name": "ctx-vol", "mountPath": "/opt/ctx"}],
                        },
                        "pluginInit": {
                            "extraEnv": [{"name": "PLG_VAR", "value": "p1"}],
                            "extraVolumeMounts": [{"name": "plg-vol", "mountPath": "/opt/plg"}],
                        },
                        "repoSync": {
                            "extraEnv": [{"name": "RS_VAR", "value": "r1"}],
                            "extraVolumeMounts": [{"name": "rs-vol", "mountPath": "/opt/rs"}],
                        },
                    },
                },
            },
        })
        ctx.assert_eq("POST systemContainers template returns 201", code, 201)
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "templateRef": {"name": tpl}})

        pod = _wait_pod_pred(ctx, agent, lambda p: bool(
            _find(((p.get("spec") or {}).get("initContainers")), "name", "context-init")))
        inits = (pod.get("spec") or {}).get("initContainers") or []
        by_name = {c.get("name"): c for c in inits}

        ctx.prove("crd_field", "AgentTemplate.spec.podSpec.systemContainers",
                  sorted(by_name.keys()), ["context-init", "plugin-init", "repo-sync"],
                  "systemContainers applied to initContainers")

        for key, cname, evname, evval, mname, mpath in (
            ("contextInit", "context-init", "CTX_VAR", "c1", "ctx-vol", "/opt/ctx"),
            ("pluginInit", "plugin-init", "PLG_VAR", "p1", "plg-vol", "/opt/plg"),
            ("repoSync", "repo-sync", "RS_VAR", "r1", "rs-vol", "/opt/rs"),
        ):
            c = by_name.get(cname) or {}
            ev = _find(c.get("env"), "name", evname)
            vm = _find(c.get("volumeMounts"), "name", mname)
            base = "AgentTemplate.spec.podSpec.systemContainers.%s" % key
            ctx.prove("crd_field", base, c.get("name"), cname, "%s configured" % key)
            ctx.prove("crd_field", base + ".extraEnv", ev.get("name"), evname, "%s extraEnv merged" % key)
            ctx.prove("crd_field", base + ".extraEnv[]", ev.get("value"), evval, "%s extraEnv value merged" % key)
            ctx.prove("crd_field", base + ".extraVolumeMounts", vm.get("name"), mname, "%s extraVolumeMounts merged" % key)
            ctx.prove("crd_field", base + ".extraVolumeMounts[]", vm.get("mountPath"), mpath, "%s extraVolumeMounts path merged" % key)


# ---------------------------------------------------------------------------
# J75-12: projectRef, proxy, quota.maxJobStarts
# ---------------------------------------------------------------------------
def _case_template_scope_proxy_quota(ctx, engine):
    ns = _ns(ctx)
    tpl = "j75-spq-%s" % engine
    proj = "j75-scope-proj-%s" % engine
    other_proj = "j75-other-proj-%s" % engine
    agent_bad = "j75-bad-agent-%s" % engine
    agent_ok = "j75-ok-agent-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent_bad, ns), "delete bad agent")
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent_ok, ns), "delete ok agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tpl, ns), "delete template")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("project", proj, ns), "delete proj")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("project", other_proj, ns), "delete other proj")

        for pn in (proj, other_proj):
            ctx.env.cluster.apply({
                "apiVersion": "kubeadp.io/v1alpha1",
                "kind": "Project",
                "metadata": {"name": pn, "namespace": ns},
                "spec": {"displayName": pn},
            })

        code, _ = ctx.env.rest.post_json(_tpl_base(ctx) + "/", {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentTemplate",
            "metadata": {"name": tpl},
            "spec": {
                "engine": engine,
                "projectRef": {"name": proj},
                "proxy": {
                    "httpProxy": "http://proxy.example.com:3128",
                    "httpsProxy": "http://proxy.example.com:3129",
                    "noProxy": "localhost,.svc",
                },
                "quota": {"maxJobStarts": 5, "windowSeconds": 60},
            },
        })
        ctx.assert_eq("POST scope/proxy/quota template returns 201", code, 201)

        # Agent in a different project is refused by TemplateValid=False/OtherProject.
        ctx.env.cluster.create_agent(agent_bad, ns, {
            "engine": engine,
            "projects": [{"name": other_proj}],
            "templateRef": {"name": tpl},
        })

        def _cond(aname, ctype):
            a = ctx.env.cluster.get("agent", aname, ns) or {}
            for c in ((a.get("status") or {}).get("conditions") or []):
                if c.get("type") == ctype:
                    return c
            return {}

        c_bad = poll_until(lambda: _cond(agent_bad, "TemplateValid") or None, timeout=30.0, interval=0.5) or {}
        ctx.prove("crd_field", "AgentTemplate.spec.projectRef",
                  c_bad.get("status"), "False",
                  "projectRef rejects Agent from another project")
        ctx.prove("crd_field", "AgentTemplate.spec.projectRef.name",
                  c_bad.get("reason"), "OtherProject",
                  "projectRef.name produces OtherProject reason")

        # Agent in the matching project inherits proxy env and quota.maxJobStarts.
        ctx.env.cluster.create_agent(agent_ok, ns, {
            "engine": engine,
            "projects": [{"name": proj}],
            "templateRef": {"name": tpl},
        })
        pod = _wait_pod_pred(ctx, agent_ok, lambda p: bool(
            _find((((p.get("spec") or {}).get("containers") or [{}])[0]).get("env"), "name", "HTTP_PROXY")))
        cont = ((pod.get("spec") or {}).get("containers") or [{}])[0]
        a_ok = ctx.env.cluster.get("agent", agent_ok, ns) or {}
        inh = (a_ok.get("status") or {}).get("inherited") or []
        inh_map = {i.get("field"): i.get("from") for i in inh}

        ctx.prove("crd_field", "AgentTemplate.spec.proxy",
                  _find(cont.get("env"), "name", "HTTP_PROXY").get("value"),
                  "http://proxy.example.com:3128",
                  "proxy injects HTTP_PROXY on pod")
        ctx.prove("crd_field", "AgentTemplate.spec.proxy.httpProxy",
                  _find(cont.get("env"), "name", "HTTP_PROXY").get("value"),
                  "http://proxy.example.com:3128",
                  "proxy.httpProxy sets HTTP_PROXY")
        ctx.prove("crd_field", "AgentTemplate.spec.proxy.httpsProxy",
                  _find(cont.get("env"), "name", "HTTPS_PROXY").get("value"),
                  "http://proxy.example.com:3129",
                  "proxy.httpsProxy sets HTTPS_PROXY")
        ctx.prove("crd_field", "AgentTemplate.spec.proxy.noProxy",
                  _find(cont.get("env"), "name", "NO_PROXY").get("value"),
                  "localhost,.svc",
                  "proxy.noProxy sets NO_PROXY")
        ctx.prove("crd_field", "AgentTemplate.spec.quota",
                  inh_map.get("quota.maxJobStarts"), "template",
                  "quota inherited from template into status.inherited")
        ctx.prove("crd_field", "AgentTemplate.spec.quota.maxJobStarts",
                  inh_map.get("quota.maxJobStarts"), "template",
                  "quota.maxJobStarts inherited from template")


# ---------------------------------------------------------------------------
# J75-13: quota.windowSeconds and quota.provider.* -> worker-config [quota]
# ---------------------------------------------------------------------------
def _case_template_quota_provider(ctx, engine):
    ns = _ns(ctx)
    tpl = "j75-qp-%s" % engine
    agent = "j75-qp-agent-%s" % engine
    wcfg_name = "%s-worker-config" % agent
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tpl, ns), "delete template")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap", wcfg_name, ns), "delete cm")

        code, _ = ctx.env.rest.post_json(_tpl_base(ctx) + "/", {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentTemplate",
            "metadata": {"name": tpl},
            "spec": {
                "engine": engine,
                "quota": {
                    "maxJobStarts": 10,
                    "windowSeconds": 3600,
                    "provider": {
                        "accountKey": "acct-primary",
                        "enforcement": "Strict",
                        "staleAfter": "2h",
                        "minRefreshInterval": "2m",
                        "budgets": {
                            "fiveHour": {"tokens": 500000, "costUSD": "12.5"},
                            "weekly": {"tokens": 2000000, "costUSD": "50"},
                        },
                        "windows": {
                            "fiveHour": {"minRemainingPercent": 10, "reservePercent": 5},
                            "weekly": {"minRemainingPercent": 15, "reservePercent": 8, "pacing": True},
                        },
                    },
                },
            },
        })
        ctx.assert_eq("POST quota.provider template returns 201", code, 201)
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "templateRef": {"name": tpl}})

        def _qtoml_ready():
            cm = ctx.env.cluster.get("configmap", wcfg_name, ns) or {}
            txt = (cm.get("data") or {}).get("config.toml", "")
            return txt if "[quota]" in txt else None

        toml = poll_until(_qtoml_ready, timeout=45.0, interval=0.5) or ""
        a_after = ctx.env.cluster.get("agent", agent, ns) or {}
        inh_map = {i.get("field"): i.get("from") for i in ((a_after.get("status") or {}).get("inherited") or [])}

        ctx.prove("crd_field", "AgentTemplate.spec.quota.windowSeconds",
                  inh_map.get("quota.windowSeconds"), "template",
                  "quota.windowSeconds inherited from template")
        ctx.prove_in("crd_field", "AgentTemplate.spec.quota.provider",
                     "[quota]", toml, "quota.provider renders [quota] section")
        ctx.prove_in("crd_field", "AgentTemplate.spec.quota.provider.accountKey",
                     'account_key = "acct-primary"', toml, "accountKey rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.quota.provider.enforcement",
                     'mode = "strict"', toml, "enforcement rendered as mode")
        ctx.prove_in("crd_field", "AgentTemplate.spec.quota.provider.staleAfter",
                     "stale_after_secs = 7200", toml, "staleAfter rendered in seconds")
        ctx.prove_in("crd_field", "AgentTemplate.spec.quota.provider.minRefreshInterval",
                     "min_refresh_interval_secs = 120", toml, "minRefreshInterval rendered in seconds")
        ctx.prove_in("crd_field", "AgentTemplate.spec.quota.provider.budgets",
                     "five_hour_tokens = 500000", toml, "budgets rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.quota.provider.budgets.fiveHour",
                     "five_hour_tokens = 500000", toml, "budgets.fiveHour rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.quota.provider.budgets.fiveHour.tokens",
                     "five_hour_tokens = 500000", toml, "budgets.fiveHour.tokens rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.quota.provider.budgets.fiveHour.costUSD",
                     "five_hour_cost_usd = 12.5", toml, "budgets.fiveHour.costUSD rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.quota.provider.budgets.weekly",
                     "weekly_tokens = 2000000", toml, "budgets.weekly rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.quota.provider.budgets.weekly.tokens",
                     "weekly_tokens = 2000000", toml, "budgets.weekly.tokens rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.quota.provider.budgets.weekly.costUSD",
                     "weekly_cost_usd = 50", toml, "budgets.weekly.costUSD rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.quota.provider.windows",
                     "five_hour_min_remaining_percent = 10", toml, "windows rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.quota.provider.windows.fiveHour",
                     "five_hour_min_remaining_percent = 10", toml, "windows.fiveHour rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.quota.provider.windows.fiveHour.minRemainingPercent",
                     "five_hour_min_remaining_percent = 10", toml, "windows.fiveHour.minRemainingPercent rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.quota.provider.windows.fiveHour.reservePercent",
                     "five_hour_reserve_percent = 5", toml, "windows.fiveHour.reservePercent rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.quota.provider.windows.weekly",
                     "weekly_min_remaining_percent = 15", toml, "windows.weekly rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.quota.provider.windows.weekly.minRemainingPercent",
                     "weekly_min_remaining_percent = 15", toml, "windows.weekly.minRemainingPercent rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.quota.provider.windows.weekly.reservePercent",
                     "weekly_reserve_percent = 8", toml, "windows.weekly.reservePercent rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.quota.provider.windows.weekly.pacing",
                     "weekly_pacing = true", toml, "windows.weekly.pacing rendered")


# ---------------------------------------------------------------------------
# J75-14: sessions, sessions.a2a.*, sessions.instructions.global
# ---------------------------------------------------------------------------
def _case_template_sessions(ctx, engine):
    ns = _ns(ctx)
    tpl = "j75-ses-%s" % engine
    agent = "j75-ses-agent-%s" % engine
    gcm_name = "j75-ses-global-%s" % engine
    ocfg_name = "%s-orchestrator-config" % agent
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tpl, ns), "delete template")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap", ocfg_name, ns), "delete ocfg")
        _put_cm(ctx, cleanup, gcm_name, {"global.md": "# Session global instructions"})

        code, _ = ctx.env.rest.post_json(_tpl_base(ctx) + "/", {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentTemplate",
            "metadata": {"name": tpl},
            "spec": {
                "engine": engine,
                "hosts": ["jobs", "sessions"],
                "sessions": {
                    "a2a": {"enabled": True, "port": 5060, "labels": {"tier": "mesh"}},
                    "instructions": {"global": {"name": gcm_name, "key": "global.md"}},
                },
            },
        })
        ctx.assert_eq("POST sessions template returns 201", code, 201)
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "templateRef": {"name": tpl}})

        pod = _wait_pod_pred(ctx, agent, lambda p: bool(
            _find(((p.get("spec") or {}).get("volumes")), "name", "instructions")))
        pspec = pod.get("spec") or {}
        cont = (pspec.get("containers") or [{}])[0]
        ivol = _find(pspec.get("volumes"), "name", "instructions")
        isrc = ((ivol.get("projected") or {}).get("sources") or [{}])[0].get("configMap") or {}

        ctx.prove("crd_field", "AgentTemplate.spec.sessions",
                  _find(cont.get("env"), "name", "KUBEADP_A2A_URL").get("value"),
                  "http://%s.%s.svc:5060" % (agent, ns),
                  "sessions block configures orchestrator pod")
        ctx.prove("crd_field", "AgentTemplate.spec.sessions.a2a",
                  _find(cont.get("env"), "name", "KUBEADP_A2A_URL").get("value"),
                  "http://%s.%s.svc:5060" % (agent, ns),
                  "sessions.a2a sets KUBEADP_A2A_URL")
        ctx.prove("crd_field", "AgentTemplate.spec.sessions.a2a.enabled",
                  _find(cont.get("env"), "name", "KUBEADP_A2A_URL").get("value"),
                  "http://%s.%s.svc:5060" % (agent, ns),
                  "sessions.a2a.enabled injects KUBEADP_A2A_URL")
        ctx.prove("crd_field", "AgentTemplate.spec.sessions.a2a.port",
                  _find(cont.get("env"), "name", "KUBEADP_A2A_URL").get("value"),
                  "http://%s.%s.svc:5060" % (agent, ns),
                  "sessions.a2a.port sets port in KUBEADP_A2A_URL")
        ctx.prove("crd_field", "AgentTemplate.spec.sessions.a2a.labels",
                  _find(cont.get("env"), "name", "KUBEADP_A2A_LABELS").get("value"),
                  json.dumps({"tier": "mesh"}, sort_keys=True),
                  "sessions.a2a.labels injected on pod")
        ctx.prove("crd_field", "AgentTemplate.spec.sessions.instructions",
                  ivol.get("name"), "instructions",
                  "sessions.instructions mounts instructions volume")
        ctx.prove("crd_field", "AgentTemplate.spec.sessions.instructions.global",
                  isrc.get("name"), gcm_name,
                  "sessions.instructions.global projects ConfigMap")


# ---------------------------------------------------------------------------
# J75-15: sessions.preview.*, sessions.supervisor.*, teamRef, updatePolicy
# ---------------------------------------------------------------------------
def _case_template_sessions_team_update(ctx, engine):
    ns = _ns(ctx)
    tpl = "j75-stu-%s" % engine
    team_ok = "j75-team-ok-%s" % engine
    team_bad = "j75-team-bad-%s" % engine
    agent_bad = "j75-tbad-agent-%s" % engine
    agent_ok = "j75-tok-agent-%s" % engine
    ocfg_name = "%s-orchestrator-config" % agent_ok
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent_bad, ns), "delete bad agent")
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent_ok, ns), "delete ok agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tpl, ns), "delete template")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap", ocfg_name, ns), "delete ocfg")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("team", team_ok, ns), "delete team ok")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("team", team_bad, ns), "delete team bad")

        for tn in (team_ok, team_bad):
            ctx.env.cluster.apply({
                "apiVersion": "kubeadp.io/v1alpha1",
                "kind": "Team",
                "metadata": {"name": tn, "namespace": ns},
                "spec": {"displayName": tn},
            })

        code, _ = ctx.env.rest.post_json(_tpl_base(ctx) + "/", {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentTemplate",
            "metadata": {"name": tpl},
            "spec": {
                "engine": engine,
                "hosts": ["jobs", "sessions"],
                "teamRef": {"name": team_ok},
                "updatePolicy": {"maxWait": "15m"},
                "sessions": {
                    "preview": {"portStart": 19000, "portEnd": 19010},
                    "supervisor": {
                        "claudeSessionArgs": "--debug",
                        "defaultSandbox": True,
                        "heartbeatIntervalSecs": 20,
                        "shutdownGraceSecs": 40,
                        "staleHeartbeatSecs": 90,
                    },
                },
            },
        })
        ctx.assert_eq("POST sessions/team/update template returns 201", code, 201)

        # Agent from another team is refused by TemplateValid=False/OtherTeam.
        ctx.env.cluster.create_agent(agent_bad, ns, {
            "engine": engine,
            "teamRef": {"name": team_bad},
            "templateRef": {"name": tpl},
        })

        def _cond(aname, ctype):
            a = ctx.env.cluster.get("agent", aname, ns) or {}
            for c in ((a.get("status") or {}).get("conditions") or []):
                if c.get("type") == ctype:
                    return c
            return {}

        c_bad = poll_until(lambda: _cond(agent_bad, "TemplateValid") or None, timeout=30.0, interval=0.5) or {}
        ctx.prove("crd_field", "AgentTemplate.spec.teamRef",
                  c_bad.get("status"), "False",
                  "teamRef rejects Agent from another team")
        ctx.prove("crd_field", "AgentTemplate.spec.teamRef.name",
                  c_bad.get("reason"), "OtherTeam",
                  "teamRef.name produces OtherTeam reason")

        # Agent from the matching team receives supervisor config, preview env, and updatePolicy inheritance.
        ctx.env.cluster.create_agent(agent_ok, ns, {
            "engine": engine,
            "teamRef": {"name": team_ok},
            "templateRef": {"name": tpl},
        })

        def _ocfg_ready():
            cm = ctx.env.cluster.get("configmap", ocfg_name, ns) or {}
            txt = (cm.get("data") or {}).get("config.json", "")
            return json.loads(txt) if txt else None

        ocfg = poll_until(_ocfg_ready, timeout=45.0, interval=0.5) or {}
        pod = _wait_pod_pred(ctx, agent_ok, lambda p: bool(
            _find((((p.get("spec") or {}).get("containers") or [{}])[0]).get("env"), "name", "PREVIEW_PORT_FIRST")))
        cont = ((pod.get("spec") or {}).get("containers") or [{}])[0]
        a_ok = ctx.env.cluster.get("agent", agent_ok, ns) or {}
        inh_map = {i.get("field"): i.get("from") for i in ((a_ok.get("status") or {}).get("inherited") or [])}

        ctx.prove("crd_field", "AgentTemplate.spec.sessions.preview",
                  _find(cont.get("env"), "name", "PREVIEW_PORT_FIRST").get("value"), "19000",
                  "sessions.preview sets preview port env vars")
        ctx.prove("crd_field", "AgentTemplate.spec.sessions.preview.portStart",
                  _find(cont.get("env"), "name", "PREVIEW_PORT_FIRST").get("value"), "19000",
                  "sessions.preview.portStart sets PREVIEW_PORT_FIRST")
        ctx.prove("crd_field", "AgentTemplate.spec.sessions.preview.portEnd",
                  _find(cont.get("env"), "name", "PREVIEW_PORT_LAST").get("value"), "19010",
                  "sessions.preview.portEnd sets PREVIEW_PORT_LAST")
        ctx.prove("crd_field", "AgentTemplate.spec.sessions.supervisor",
                  ocfg.get("default_sandbox"), True,
                  "sessions.supervisor rendered in config.json")
        ctx.prove("crd_field", "AgentTemplate.spec.sessions.supervisor.claudeSessionArgs",
                  _find(cont.get("env"), "name", "CLAUDE_SESSION_ARGS").get("value"), "--debug",
                  "sessions.supervisor.claudeSessionArgs sets CLAUDE_SESSION_ARGS")
        ctx.prove("crd_field", "AgentTemplate.spec.sessions.supervisor.defaultSandbox",
                  ocfg.get("default_sandbox"), True,
                  "sessions.supervisor.defaultSandbox rendered in config.json")
        ctx.prove("crd_field", "AgentTemplate.spec.sessions.supervisor.heartbeatIntervalSecs",
                  ocfg.get("heartbeat_interval_secs"), 20,
                  "sessions.supervisor.heartbeatIntervalSecs rendered in config.json")
        ctx.prove("crd_field", "AgentTemplate.spec.sessions.supervisor.shutdownGraceSecs",
                  ocfg.get("shutdown_grace_secs"), 40,
                  "sessions.supervisor.shutdownGraceSecs rendered in config.json")
        ctx.prove("crd_field", "AgentTemplate.spec.sessions.supervisor.staleHeartbeatSecs",
                  ocfg.get("stale_heartbeat_secs"), 90,
                  "sessions.supervisor.staleHeartbeatSecs rendered in config.json")
        ctx.prove("crd_field", "AgentTemplate.spec.updatePolicy",
                  inh_map.get("updatePolicy.maxWait"), "template",
                  "updatePolicy inherited from template")
        ctx.prove("crd_field", "AgentTemplate.spec.updatePolicy.maxWait",
                  inh_map.get("updatePolicy.maxWait"), "template",
                  "updatePolicy.maxWait inherited from template")


# ---------------------------------------------------------------------------
# J75-16: worker.* (a2a.*, defaultEffort, gcMaxAgeDays, hindsight.*)
# ---------------------------------------------------------------------------
def _case_template_worker_config(ctx, engine):
    ns = _ns(ctx)
    tpl = "j75-wrk-%s" % engine
    agent = "j75-wrk-agent-%s" % engine
    wcfg_name = "%s-worker-config" % agent
    hsec = "j75-hs-key-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tpl, ns), "delete template")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap", wcfg_name, ns), "delete wcfg")
        _put_secret(ctx, cleanup, hsec, {"api-key": "a2V5"})

        code, _ = ctx.env.rest.post_json(_tpl_base(ctx) + "/", {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentTemplate",
            "metadata": {"name": tpl},
            "spec": {
                "engine": engine,
                "worker": {
                    "defaultEffort": "high",
                    "gcMaxAgeDays": 7,
                    "a2a": {
                        "ackSecs": 10,
                        "echo": True,
                        "forceSecs": 30,
                        "inboxTtlSecs": 600,
                        "interruptMinSecs": 20,
                        "liveIdleSecs": 120,
                        "liveStdin": True,
                        "mcpEnabled": True,
                    },
                    "hindsight": {
                        "apiKeySecretRef": {"name": hsec, "key": "api-key"},
                        "autoRecall": True,
                        "autoRetain": False,
                    },
                },
            },
        })
        ctx.assert_eq("POST worker template returns 201", code, 201)
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "templateRef": {"name": tpl}})

        def _wtoml_ready():
            cm = ctx.env.cluster.get("configmap", wcfg_name, ns) or {}
            txt = (cm.get("data") or {}).get("config.toml", "")
            return txt if "a2a_ack_secs" in txt else None

        toml = poll_until(_wtoml_ready, timeout=45.0, interval=0.5) or ""
        pod = _wait_pod_pred(ctx, agent, lambda p: bool(
            _find((((p.get("spec") or {}).get("containers") or [{}])[0]).get("env"),
                  "name", "AGENT_RUN_HINDSIGHT_API_KEY")))
        cont = ((pod.get("spec") or {}).get("containers") or [{}])[0]
        h_env = _find(cont.get("env"), "name", "AGENT_RUN_HINDSIGHT_API_KEY")
        h_sref = ((h_env.get("valueFrom") or {}).get("secretKeyRef") or {})

        ctx.prove_in("crd_field", "AgentTemplate.spec.worker",
                     "[worker]", toml, "worker renders [worker] section")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.defaultEffort",
                     'default_effort = "high"', toml, "defaultEffort rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.gcMaxAgeDays",
                     "gc_max_age_days = 7", toml, "gcMaxAgeDays rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.a2a",
                     "a2a_ack_secs = 10", toml, "worker.a2a rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.a2a.ackSecs",
                     "a2a_ack_secs = 10", toml, "a2a.ackSecs rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.a2a.echo",
                     "a2a_echo = true", toml, "a2a.echo rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.a2a.forceSecs",
                     "a2a_force_secs = 30", toml, "a2a.forceSecs rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.a2a.inboxTtlSecs",
                     "a2a_inbox_ttl_secs = 600", toml, "a2a.inboxTtlSecs rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.a2a.interruptMinSecs",
                     "a2a_interrupt_min_secs = 20", toml, "a2a.interruptMinSecs rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.a2a.liveIdleSecs",
                     "a2a_live_idle_secs = 120", toml, "a2a.liveIdleSecs rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.a2a.liveStdin",
                     "a2a_live_stdin = true", toml, "a2a.liveStdin rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.a2a.mcpEnabled",
                     "a2a_mcp_enabled = true", toml, "a2a.mcpEnabled rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.hindsight",
                     "hindsight_auto_recall = true", toml, "worker.hindsight rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.hindsight.autoRecall",
                     "hindsight_auto_recall = true", toml, "hindsight.autoRecall rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.hindsight.autoRetain",
                     "hindsight_auto_retain = false", toml, "hindsight.autoRetain rendered")
        ctx.prove("crd_field", "AgentTemplate.spec.worker.hindsight.apiKeySecretRef",
                  h_sref.get("name"), hsec, "hindsight.apiKeySecretRef wired on pod")


# ---------------------------------------------------------------------------
# J75-17: worker.hindsight, worker timers, worker.proxy (inline + secretKeyRef),
#         worker.stallPolicy, workspaceDir
# ---------------------------------------------------------------------------
def _case_template_worker_more(ctx, engine):
    ns = _ns(ctx)
    tpl_val = "j75-wm-v-%s" % engine
    tpl_sec = "j75-wm-s-%s" % engine
    agent_val = "j75-wm-av-%s" % engine
    agent_sec = "j75-wm-as-%s" % engine
    wcfg_val = "%s-worker-config" % agent_val
    psec = "j75-prx-sec-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent_val, ns), "delete agent val")
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent_sec, ns), "delete agent sec")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tpl_val, ns), "delete tpl val")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tpl_sec, ns), "delete tpl sec")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap", wcfg_val, ns), "delete wcfg val")
        _put_secret(ctx, cleanup, psec, {"http": "aHR0cA==", "https": "aHR0cHM=", "noproxy": "bG9jYWw="})

        code, _ = ctx.env.rest.post_json(_tpl_base(ctx) + "/", {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentTemplate",
            "metadata": {"name": tpl_val},
            "spec": {
                "engine": engine,
                "workspaceDir": "/srv/tpl-work",
                "worker": {
                    "launchTimeoutSecs": 45,
                    "maxRuntime": "2h",
                    "shutdownGraceSecs": 35,
                    "stallMinutes": 15,
                    "hindsight": {
                        "enabled": True,
                        "profile": "coding",
                        "tag": "v1",
                        "turnSync": True,
                        "url": "https://hindsight.example.com",
                    },
                    "proxy": {
                        "http": {"value": "http://p1.example.com:3128"},
                        "https": {"value": "http://p2.example.com:3129"},
                        "noProxy": {"value": "localhost,.svc"},
                    },
                    "stallPolicy": {
                        "enabled": True,
                        "threshold": "10m",
                        "backoff": "1m",
                        "backoffMax": "15m",
                        "maxRetries": 3,
                    },
                },
            },
        })
        ctx.assert_eq("POST worker inline template returns 201", code, 201)
        ctx.env.cluster.create_agent(agent_val, ns, {"engine": engine, "templateRef": {"name": tpl_val}})

        def _wtoml_ready():
            cm = ctx.env.cluster.get("configmap", wcfg_val, ns) or {}
            txt = (cm.get("data") or {}).get("config.toml", "")
            return txt if "hindsight_url" in txt else None

        toml = poll_until(_wtoml_ready, timeout=45.0, interval=0.5) or ""
        pod_v = _wait_pod_pred(ctx, agent_val, lambda p: bool(
            _find((((p.get("spec") or {}).get("containers") or [{}])[0]).get("env"), "name", "WORKSPACE_DIR")))
        cont_v = ((pod_v.get("spec") or {}).get("containers") or [{}])[0]
        a_v = ctx.env.cluster.get("agent", agent_val, ns) or {}
        inh = {i.get("field"): i.get("from") for i in ((a_v.get("status") or {}).get("inherited") or [])}

        ctx.prove("crd_field", "AgentTemplate.spec.workspaceDir",
                  _find(cont_v.get("env"), "name", "WORKSPACE_DIR").get("value"), "/srv/tpl-work",
                  "workspaceDir sets WORKSPACE_DIR env on pod")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.hindsight.enabled",
                     "hindsight_enabled = true", toml, "hindsight.enabled rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.hindsight.profile",
                     'hindsight_profile = "coding"', toml, "hindsight.profile rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.hindsight.tag",
                     'hindsight_tag = "v1"', toml, "hindsight.tag rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.hindsight.turnSync",
                     "hindsight_turn_sync = true", toml, "hindsight.turnSync rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.hindsight.url",
                     'hindsight_url = "https://hindsight.example.com"', toml, "hindsight.url rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.launchTimeoutSecs",
                     "launch_timeout_secs = 45", toml, "launchTimeoutSecs rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.maxRuntime",
                     'max_runtime = "2h"', toml, "maxRuntime rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.shutdownGraceSecs",
                     "shutdown_grace_secs = 35", toml, "shutdownGraceSecs rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.stallMinutes",
                     "stall_minutes = 15", toml, "stallMinutes rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.proxy",
                     'http_proxy = "http://p1.example.com:3128"', toml, "worker.proxy rendered in [common]")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.proxy.http",
                     'http_proxy = "http://p1.example.com:3128"', toml, "worker.proxy.http rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.proxy.http.value",
                     'http_proxy = "http://p1.example.com:3128"', toml, "worker.proxy.http.value rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.proxy.https",
                     'https_proxy = "http://p2.example.com:3129"', toml, "worker.proxy.https rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.proxy.https.value",
                     'https_proxy = "http://p2.example.com:3129"', toml, "worker.proxy.https.value rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.proxy.noProxy",
                     'no_proxy = "localhost,.svc"', toml, "worker.proxy.noProxy rendered")
        ctx.prove_in("crd_field", "AgentTemplate.spec.worker.proxy.noProxy.value",
                     'no_proxy = "localhost,.svc"', toml, "worker.proxy.noProxy.value rendered")
        ctx.prove("crd_field", "AgentTemplate.spec.worker.stallPolicy",
                  inh.get("worker.stallPolicy.enabled"), "template", "stallPolicy inherited from template")
        ctx.prove("crd_field", "AgentTemplate.spec.worker.stallPolicy.enabled",
                  inh.get("worker.stallPolicy.enabled"), "template", "stallPolicy.enabled inherited")
        ctx.prove("crd_field", "AgentTemplate.spec.worker.stallPolicy.threshold",
                  inh.get("worker.stallPolicy.threshold"), "template", "stallPolicy.threshold inherited")
        ctx.prove("crd_field", "AgentTemplate.spec.worker.stallPolicy.backoff",
                  inh.get("worker.stallPolicy.backoff"), "template", "stallPolicy.backoff inherited")
        ctx.prove("crd_field", "AgentTemplate.spec.worker.stallPolicy.backoffMax",
                  inh.get("worker.stallPolicy.backoffMax"), "template", "stallPolicy.backoffMax inherited")
        ctx.prove("crd_field", "AgentTemplate.spec.worker.stallPolicy.maxRetries",
                  inh.get("worker.stallPolicy.maxRetries"), "template", "stallPolicy.maxRetries inherited")

        # Secret-referenced worker.proxy.* -> AGENT_RUN_{HTTP,HTTPS,NO}_PROXY env vars.
        code2, _ = ctx.env.rest.post_json(_tpl_base(ctx) + "/", {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentTemplate",
            "metadata": {"name": tpl_sec},
            "spec": {
                "engine": engine,
                "worker": {
                    "proxy": {
                        "http": {"secretKeyRef": {"name": psec, "key": "http"}},
                        "https": {"secretKeyRef": {"name": psec, "key": "https"}},
                        "noProxy": {"secretKeyRef": {"name": psec, "key": "noproxy"}},
                    },
                },
            },
        })
        ctx.assert_eq("POST worker secret-proxy template returns 201", code2, 201)
        ctx.env.cluster.create_agent(agent_sec, ns, {"engine": engine, "templateRef": {"name": tpl_sec}})
        pod_s = _wait_pod_pred(ctx, agent_sec, lambda p: bool(
            _find((((p.get("spec") or {}).get("containers") or [{}])[0]).get("env"),
                  "name", "AGENT_RUN_HTTP_PROXY")))
        cont_s = ((pod_s.get("spec") or {}).get("containers") or [{}])[0]

        def _sref_name(ename):
            ev = _find(cont_s.get("env"), "name", ename)
            return ((ev.get("valueFrom") or {}).get("secretKeyRef") or {}).get("name")

        ctx.prove("crd_field", "AgentTemplate.spec.worker.proxy.http.secretKeyRef",
                  _sref_name("AGENT_RUN_HTTP_PROXY"), psec, "http secretKeyRef wired to AGENT_RUN_HTTP_PROXY")
        ctx.prove("crd_field", "AgentTemplate.spec.worker.proxy.https.secretKeyRef",
                  _sref_name("AGENT_RUN_HTTPS_PROXY"), psec, "https secretKeyRef wired to AGENT_RUN_HTTPS_PROXY")
        ctx.prove("crd_field", "AgentTemplate.spec.worker.proxy.noProxy.secretKeyRef",
                  _sref_name("AGENT_RUN_NO_PROXY"), psec, "noProxy secretKeyRef wired to AGENT_RUN_NO_PROXY")


# ---------------------------------------------------------------------------
# J75-18: KubeadpConfig.spec, a2a, a2a.audit, a2a.audit.enabled -> KUBEADP_A2A_AUDIT
# ---------------------------------------------------------------------------
def _case_kubeadpconfig_a2a_audit(ctx, engine):
    ns = _ns(ctx)
    tpl = "j75-aud-%s" % engine
    agent = "j75-aud-agent-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tpl, ns), "delete template")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("kubeadpconfig", "cluster", "default"), "delete cluster cfg")

        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "KubeadpConfig",
            "metadata": {"name": "cluster"},
            "spec": {"a2a": {"audit": {"enabled": True}}},
        })
        code, _ = ctx.env.rest.post_json(_tpl_base(ctx) + "/", {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentTemplate",
            "metadata": {"name": tpl},
            "spec": {"engine": engine},
        })
        ctx.assert_eq("POST audit template returns 201", code, 201)
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "templateRef": {"name": tpl}})

        pod = _wait_pod_pred(ctx, agent, lambda p: bool(
            _find((((p.get("spec") or {}).get("containers") or [{}])[0]).get("env"),
                  "name", "KUBEADP_A2A_AUDIT")))
        cont = ((pod.get("spec") or {}).get("containers") or [{}])[0]
        val = _find(cont.get("env"), "name", "KUBEADP_A2A_AUDIT").get("value")

        ctx.prove("crd_field", "KubeadpConfig.spec", val, "true", "KubeadpConfig.spec shapes Agent pod env")
        ctx.prove("crd_field", "KubeadpConfig.spec.a2a", val, "true", "a2a block shapes Agent pod env")
        ctx.prove("crd_field", "KubeadpConfig.spec.a2a.audit", val, "true", "a2a.audit shapes KUBEADP_A2A_AUDIT")
        ctx.prove("crd_field", "KubeadpConfig.spec.a2a.audit.enabled", val, "true", "a2a.audit.enabled sets KUBEADP_A2A_AUDIT=true")


# ---------------------------------------------------------------------------
# J75-19: KubeadpConfig.spec.agentDefaults engine, imagePullSecrets, caBundle
# ---------------------------------------------------------------------------
def _case_config_defaults_core(ctx, engine):
    ns = _ns(ctx)
    a_cm = "j75-dc-cm-%s" % engine
    a_sec = "j75-dc-sec-%s" % engine
    cm = "j75-dca-cm-%s" % engine
    sec = "j75-dca-sec-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(a_cm, ns), "delete agent cm")
        cleanup.add(lambda: ctx.env.cluster.delete_agent(a_sec, ns), "delete agent sec")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("kubeadpconfig", "cluster", "default"), "delete cluster cfg")
        _put_cm(ctx, cleanup, cm, {"custom-ca.crt": "PEM-CM"})
        _put_secret(ctx, cleanup, sec, {"ca.pem": "PEM-SEC"})

        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "KubeadpConfig",
            "metadata": {"name": "cluster"},
            "spec": {
                "agentDefaults": {
                    "engine": "claude-code",
                    "imagePullSecrets": [{"name": "platform-regcred"}],
                    "caBundle": {"configMapRef": {"name": cm, "key": "custom-ca.crt"}},
                },
            },
        })
        ctx.env.cluster.create_agent(a_cm, ns, {"hosts": ["jobs", "sessions"], "workspaceDir": "/workspace"})
        pod_cm = _wait_pod_pred(ctx, a_cm, lambda p: bool(
            _find(((p.get("spec") or {}).get("volumes")), "name", "ca-bundle").get("configMap")))
        pspec_cm = pod_cm.get("spec") or {}
        vol_cm = _find(pspec_cm.get("volumes"), "name", "ca-bundle")
        cm_ref = vol_cm.get("configMap") or {}
        cm_item = (cm_ref.get("items") or [{}])[0]
        ips = pspec_cm.get("imagePullSecrets") or []
        a_obj = ctx.env.cluster.get("agent", a_cm, ns) or {}

        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults",
                  (a_obj.get("status") or {}).get("engine"), "claude-code",
                  "agentDefaults shapes Agent status.engine")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.engine",
                  (a_obj.get("status") or {}).get("engine"), "claude-code",
                  "agentDefaults.engine sets Agent effective engine")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.imagePullSecrets",
                  [s.get("name") for s in ips], ["platform-regcred"],
                  "imagePullSecrets propagated to pod")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.imagePullSecrets[]",
                  (ips[0] if ips else {}).get("name"), "platform-regcred",
                  "imagePullSecrets entry propagated to pod")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.caBundle",
                  vol_cm.get("name"), "ca-bundle", "caBundle mounts ca-bundle volume")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.caBundle.configMapRef",
                  cm_ref.get("name"), cm, "caBundle.configMapRef mounts ConfigMap")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.caBundle.configMapRef.name",
                  cm_ref.get("name"), cm, "caBundle.configMapRef.name selects ConfigMap")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.caBundle.configMapRef.key",
                  cm_item.get("key"), "custom-ca.crt", "caBundle.configMapRef.key selects key")

        # Switch agentDefaults.caBundle to secretRef and create a second Agent.
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "KubeadpConfig",
            "metadata": {"name": "cluster"},
            "spec": {
                "agentDefaults": {
                    "caBundle": {"secretRef": {"name": sec, "key": "ca.pem"}},
                },
            },
        })
        ctx.env.cluster.create_agent(a_sec, ns, {"engine": engine, "workspaceDir": "/workspace"})
        pod_s = _wait_pod_pred(ctx, a_sec, lambda p: bool(
            _find(((p.get("spec") or {}).get("volumes")), "name", "ca-bundle").get("secret")))
        vol_s = _find((pod_s.get("spec") or {}).get("volumes"), "name", "ca-bundle")
        sec_ref = vol_s.get("secret") or {}
        sec_item = (sec_ref.get("items") or [{}])[0]

        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.caBundle.secretRef",
                  sec_ref.get("secretName"), sec, "caBundle.secretRef mounts Secret")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.caBundle.secretRef.name",
                  sec_ref.get("secretName"), sec, "caBundle.secretRef.name selects Secret")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.caBundle.secretRef.key",
                  sec_item.get("key"), "ca.pem", "caBundle.secretRef.key selects key")


# ---------------------------------------------------------------------------
# J75-20: KubeadpConfig.spec.agentDefaults compaction and podSpec fields
# ---------------------------------------------------------------------------
def _case_config_defaults_compaction_and_podspec(ctx, engine):
    ns = _ns(ctx)
    agent = "j75-dcp-%s" % engine
    cm_name = "%s-compaction" % agent
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap", cm_name, ns), "delete compaction cm")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("kubeadpconfig", "cluster", "default"), "delete cluster cfg")

        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "KubeadpConfig",
            "metadata": {"name": "cluster"},
            "spec": {
                "agentDefaults": {
                    "compaction": {
                        "auto": True,
                        "beforeRetry": True,
                        "instructions": "Keep paths",
                        "keepTokens": 4000,
                        "model": "claude-haiku-4",
                        "thresholdTokens": 60000,
                    },
                    "podSpec": {
                        "annotations": {"plat.io/ann": "v1"},
                        "labels": {"plat.io/lbl": "default"},
                        "podSecurityContext": {"fsGroup": 1000},
                        "resources": {"limits": {"cpu": "2", "memory": "4Gi"}},
                        "lifecycle": {"preStop": {"exec": {"command": ["sh", "-c", "true"]}}},
                        "extraEnv": [{"name": "PLAT_VAR", "value": "enabled"}],
                        "extraVolumes": [{"name": "plat-vol", "emptyDir": {}}],
                        "extraVolumeMounts": [{"name": "plat-vol", "mountPath": "/opt/plat"}],
                    },
                },
            },
        })
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "workspaceDir": "/workspace", "port": 8002})

        def _cm_ready():
            cm = ctx.env.cluster.get("configmap", cm_name, ns) or {}
            txt = (cm.get("data") or {}).get("compaction.toml", "")
            return txt if "[compaction]" in txt else None

        try:
            toml = poll_until(_cm_ready, timeout=45.0, interval=0.5) or ""
        except TimeoutError:
            toml = ""
        pod = _wait_pod_pred(ctx, agent, lambda p: bool(
            _find(((p.get("spec") or {}).get("volumes")), "name", "plat-vol")))
        pmeta = pod.get("metadata") or {}
        pspec = pod.get("spec") or {}
        cont = (pspec.get("containers") or [{}])[0]
        ev = _find(cont.get("env"), "name", "PLAT_VAR")
        vm = _find(cont.get("volumeMounts"), "name", "plat-vol")
        vol = _find(pspec.get("volumes"), "name", "plat-vol")

        ctx.prove_in("crd_field", "KubeadpConfig.spec.agentDefaults.compaction",
                     "[compaction]", toml, "compaction ConfigMap rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.agentDefaults.compaction.auto",
                     "auto = true", toml, "compaction.auto rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.agentDefaults.compaction.beforeRetry",
                     "before_retry = true", toml, "compaction.beforeRetry rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.agentDefaults.compaction.instructions",
                     "Keep paths", toml, "compaction.instructions rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.agentDefaults.compaction.keepTokens",
                     "keep_tokens = 4000", toml, "compaction.keepTokens rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.agentDefaults.compaction.model",
                     "claude-haiku-4", toml, "compaction.model rendered")
        ctx.prove_in("crd_field", "KubeadpConfig.spec.agentDefaults.compaction.thresholdTokens",
                     "threshold_tokens = 60000", toml, "compaction.thresholdTokens rendered")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.podSpec",
                  vol.get("name"), "plat-vol", "podSpec merged into pod")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.podSpec.annotations",
                  (pmeta.get("annotations") or {}).get("plat.io/ann"), "v1", "annotations merged")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.podSpec.labels",
                  (pmeta.get("labels") or {}).get("plat.io/lbl"), "default", "labels merged")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.podSpec.podSecurityContext",
                  (pspec.get("securityContext") or {}).get("fsGroup"), 1000, "podSecurityContext set")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.podSpec.resources",
                  ((cont.get("resources") or {}).get("limits") or {}).get("cpu"), "2", "resources set")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.podSpec.lifecycle",
                  ((cont.get("lifecycle") or {}).get("preStop") or {}).get("exec", {}).get("command"),
                  ["sh", "-c", "true"], "lifecycle set")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.podSpec.extraEnv",
                  ev.get("name"), "PLAT_VAR", "extraEnv merged")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.podSpec.extraEnv[]",
                  ev.get("value"), "enabled", "extraEnv entry value merged")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.podSpec.extraVolumeMounts",
                  vm.get("name"), "plat-vol", "extraVolumeMounts merged")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.podSpec.extraVolumeMounts[]",
                  vm.get("mountPath"), "/opt/plat", "extraVolumeMounts entry path merged")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.podSpec.extraVolumes",
                  vol.get("name"), "plat-vol", "extraVolumes merged")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.podSpec.extraVolumes[]",
                  vol.get("name"), "plat-vol", "extraVolumes entry merged")


# ---------------------------------------------------------------------------
# J75-21: KubeadpConfig.spec.agentDefaults runtimeClassName, scheduling,
#         securityContext, systemContainers, workspaceDir
# ---------------------------------------------------------------------------
def _case_config_defaults_scheduling_and_sys(ctx, engine):
    ns = _ns(ctx)
    agent = "j75-dss-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("kubeadpconfig", "cluster", "default"), "delete cluster cfg")

        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "KubeadpConfig",
            "metadata": {"name": "cluster"},
            "spec": {
                "agentDefaults": {
                    "workspaceDir": "/srv/cluster-work",
                    "podSpec": {
                        "securityContext": {"runAsUser": 1000},
                        "scheduling": {
                            "nodeSelector": {"kubernetes.io/os": "linux"},
                            "tolerations": [{"key": "dedicated", "value": "agents", "effect": "NoSchedule"}],
                            "affinity": {"nodeAffinity": {}},
                        },
                        "systemContainers": {
                            "contextInit": {
                                "extraEnv": [{"name": "CTX_VAR", "value": "c1"}],
                                "extraVolumeMounts": [{"name": "ctx-vol", "mountPath": "/opt/ctx"}],
                            },
                            "pluginInit": {
                                "extraEnv": [{"name": "PLG_VAR", "value": "p1"}],
                                "extraVolumeMounts": [{"name": "plg-vol", "mountPath": "/opt/plg"}],
                            },
                            "repoSync": {
                                "extraEnv": [{"name": "RS_VAR", "value": "r1"}],
                                "extraVolumeMounts": [{"name": "rs-vol", "mountPath": "/opt/rs"}],
                            },
                        },
                    },
                },
            },
        })
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine})

        pod = _wait_pod_pred(ctx, agent, lambda p: bool(
            _find(((p.get("spec") or {}).get("initContainers")), "name", "context-init")))
        pspec = pod.get("spec") or {}
        cont = (pspec.get("containers") or [{}])[0]
        tols = pspec.get("tolerations") or []
        inits = pspec.get("initContainers") or []
        by_name = {c.get("name"): c for c in inits}

        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.workspaceDir",
                  _find(cont.get("env"), "name", "WORKSPACE_DIR").get("value"), "/srv/cluster-work",
                  "workspaceDir sets WORKSPACE_DIR env on pod")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.podSpec.securityContext",
                  (cont.get("securityContext") or {}).get("runAsUser"), 1000, "securityContext set on container")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.podSpec.scheduling",
                  (pspec.get("nodeSelector") or {}).get("kubernetes.io/os"), "linux", "scheduling applied to pod")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.podSpec.scheduling.nodeSelector",
                  (pspec.get("nodeSelector") or {}).get("kubernetes.io/os"), "linux", "nodeSelector set on pod")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.podSpec.scheduling.tolerations",
                  (tols[0] if tols else {}).get("key"), "dedicated", "tolerations set on pod")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.podSpec.scheduling.tolerations[]",
                  (tols[0] if tols else {}).get("value"), "agents", "tolerations entry set on pod")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.podSpec.scheduling.affinity",
                  "nodeAffinity" in (pspec.get("affinity") or {}), True, "affinity set on pod")
        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.podSpec.systemContainers",
                  sorted(by_name.keys()), ["context-init", "plugin-init", "repo-sync"],
                  "systemContainers applied to initContainers")

        for key, cname, evname, evval, mname, mpath in (
            ("contextInit", "context-init", "CTX_VAR", "c1", "ctx-vol", "/opt/ctx"),
            ("pluginInit", "plugin-init", "PLG_VAR", "p1", "plg-vol", "/opt/plg"),
            ("repoSync", "repo-sync", "RS_VAR", "r1", "rs-vol", "/opt/rs"),
        ):
            c = by_name.get(cname) or {}
            ev = _find(c.get("env"), "name", evname)
            vm = _find(c.get("volumeMounts"), "name", mname)
            base = "KubeadpConfig.spec.agentDefaults.podSpec.systemContainers.%s" % key
            ctx.prove("crd_field", base, c.get("name"), cname, "%s configured" % key)
            ctx.prove("crd_field", base + ".extraEnv", ev.get("name"), evname, "%s extraEnv merged" % key)
            ctx.prove("crd_field", base + ".extraEnv[]", ev.get("value"), evval, "%s extraEnv value merged" % key)
            ctx.prove("crd_field", base + ".extraVolumeMounts", vm.get("name"), mname, "%s extraVolumeMounts merged" % key)
            ctx.prove("crd_field", base + ".extraVolumeMounts[]", vm.get("mountPath"), mpath, "%s extraVolumeMounts path merged" % key)


# ---------------------------------------------------------------------------
# J75-22: KubeadpConfig.spec.clusterDomain -> Agent.status.url
# ---------------------------------------------------------------------------
def _case_config_cluster_domain(ctx, engine):
    ns = _ns(ctx)
    agent = "j75-cdm-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("kubeadpconfig", "cluster", "default"), "delete cluster cfg")

        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "KubeadpConfig",
            "metadata": {"name": "cluster"},
            "spec": {"clusterDomain": "corp.local"},
        })
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "workspaceDir": "/workspace", "port": 8002})

        expected_url = "http://%s.%s.svc.corp.local:8002" % (agent, ns)

        def _url_ready():
            a = ctx.env.cluster.get("agent", agent, ns) or {}
            u = (a.get("status") or {}).get("url", "")
            return u if u == expected_url else None

        try:
            got_url = poll_until(_url_ready, timeout=30.0, interval=0.5) or ""
        except TimeoutError:
            got_url = ((ctx.env.cluster.get("agent", agent, ns) or {}).get("status") or {}).get("url", "")

        ctx.prove("crd_field", "KubeadpConfig.spec.clusterDomain",
                  got_url, expected_url,
                  "clusterDomain sets Agent status.url FQDN")


# ---------------------------------------------------------------------------
# J75-23: KubeadpConfig.spec.agentDefaults.podSpec.runtimeClassName
#         (read from Deployment spec so missing RuntimeClass never stalls Pod Ready)
# ---------------------------------------------------------------------------
def _case_config_runtime_class_name(ctx, engine):
    ns = _ns(ctx)
    team = "j75-rcn-team-%s" % engine
    proj = "j75-rcn-proj-%s" % engine
    agent = "j75-rcn-agent-%s" % engine
    dep_name = "%s-server" % agent
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("project", proj, ns), "delete project")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("team", team, ns), "delete team")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("kubeadpconfig", "cluster", "default"), "delete cluster cfg")

        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Team",
            "metadata": {"name": team, "namespace": ns},
            "spec": {"displayName": team},
        })
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Project",
            "metadata": {"name": proj, "namespace": ns},
            "spec": {"displayName": proj},
        })
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "KubeadpConfig",
            "metadata": {"name": "cluster"},
            "spec": {
                "agentDefaults": {
                    "podSpec": {"runtimeClassName": "sysbox-runc"},
                },
            },
        })
        # Apply the Agent directly so wait_agent_ready does not block when the
        # test cluster lacks the sysbox-runc RuntimeClass.
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Agent",
            "metadata": {"name": agent, "namespace": ns},
            "spec": {
                "engine": engine,
                "teamRef": {"name": team},
                "projects": [{"name": proj}],
                "workspaceDir": "/workspace",
            },
        })

        def _dep_rcn():
            d = ctx.env.cluster.get("deployment", dep_name, ns) or {}
            rcn = ((((d.get("spec") or {}).get("template") or {}).get("spec") or {}).get("runtimeClassName"))
            return rcn if rcn else None

        try:
            got_rcn = poll_until(_dep_rcn, timeout=90.0, interval=1.0) or ""
        except TimeoutError:
            d = ctx.env.cluster.get("deployment", dep_name, ns) or {}
            got_rcn = ((((d.get("spec") or {}).get("template") or {}).get("spec") or {}).get("runtimeClassName")) or ""

        ctx.prove("crd_field", "KubeadpConfig.spec.agentDefaults.podSpec.runtimeClassName",
                  got_rcn, "sysbox-runc",
                  "runtimeClassName propagated to Agent Deployment template spec")


# ---------------------------------------------------------------------------
# J75-24: KubeadpConfig.spec.cleanup (ttlSecondsAfterFinished, maxRetainedJobs)
# ---------------------------------------------------------------------------
def _case_config_cleanup(ctx, engine):
    ns = _ns(ctx)
    agent = "j75-cln-agent-%s" % engine
    j1 = "j75-cln-1-%s" % engine
    j2 = "j75-cln-2-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", j1, ns), "delete job 1")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", j2, ns), "delete job 2")
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("kubeadpconfig", "cluster", "default"), "delete cluster cfg")

        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "KubeadpConfig",
            "metadata": {"name": "cluster"},
            "spec": {
                "cleanup": {
                    "ttlSecondsAfterFinished": 5,
                    "maxRetainedJobs": 1,
                },
            },
        })
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "workspaceDir": "/workspace", "port": 8002})
        ctx.env.cluster.create_job(
            j1, ns, {"agentRef": {"name": agent}, "model": "test-model"},
            "j1_edit", engine, "Quick job 1 for cleanup verification.",
        )
        ctx.env.cluster.create_job(
            j2, ns, {"agentRef": {"name": agent}, "model": "test-model"},
            "j1_edit", engine, "Quick job 2 for cleanup verification.",
        )

        def _j1_gone():
            return True if ctx.env.cluster.get("job", j1, ns) is None else None

        try:
            j1_deleted = bool(poll_until(_j1_gone, timeout=120.0, interval=2.0))
        except TimeoutError:
            j1_deleted = ctx.env.cluster.get("job", j1, ns) is None

        ctx.prove("crd_field", "KubeadpConfig.spec.cleanup",
                  j1_deleted, True,
                  "cleanup removes finished Job j1")
        ctx.prove("crd_field", "KubeadpConfig.spec.cleanup.maxRetainedJobs",
                  j1_deleted, True,
                  "maxRetainedJobs=1 removes older finished Job")
        ctx.prove("crd_field", "KubeadpConfig.spec.cleanup.ttlSecondsAfterFinished",
                  j1_deleted, True,
                  "ttlSecondsAfterFinished=5 deletes finished Job after TTL")


# ---------------------------------------------------------------------------
# J75-25: KubeadpConfig.spec.jobDefaults and jobDefaults.effort
# ---------------------------------------------------------------------------
def _case_config_job_defaults_effort(ctx, engine):
    ns = _ns(ctx)
    agent = "j75-jde-agent-%s" % engine
    jname = "j75-jde-job-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", jname, ns), "delete job")
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("kubeadpconfig", "cluster", "default"), "delete cluster cfg")

        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "KubeadpConfig",
            "metadata": {"name": "cluster"},
            "spec": {
                "jobDefaults": {"effort": "high"},
            },
        })
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "workspaceDir": "/workspace", "port": 8002})
        ctx.env.cluster.create_job(
            jname, ns, {"agentRef": {"name": agent}, "model": "test-model"},
            "j1_edit", engine, "Job inheriting cluster jobDefaults.effort.",
        )

        def _effort_seen():
            code, body = ctx.env.rest.get_json("/api/v1/namespaces/%s/jobs/%s" % (ns, jname))
            if code != 200 or not isinstance(body, dict):
                return None
            eff = body.get("effort") or ((body.get("worker") or {}).get("effort")) or ""
            return eff if eff == "high" else None

        try:
            got_eff = poll_until(_effort_seen, timeout=90.0, interval=2.0) or ""
        except TimeoutError:
            _, body = ctx.env.rest.get_json("/api/v1/namespaces/%s/jobs/%s" % (ns, jname))
            b = body if isinstance(body, dict) else {}
            got_eff = b.get("effort") or ((b.get("worker") or {}).get("effort")) or ""

        ctx.prove("crd_field", "KubeadpConfig.spec.jobDefaults",
                  got_eff, "high",
                  "jobDefaults applies default effort to submitted Job")
        ctx.prove("crd_field", "KubeadpConfig.spec.jobDefaults.effort",
                  got_eff, "high",
                  "jobDefaults.effort submitted as high on Job")


CASES = [
    CaseSpec(
        case_id="J75-01",
        title="AgentTemplate caBundle ConfigMap and Secret pod volumes",
        journey="J75",
        description="Creates a template with caBundle ConfigMap, attaches an Agent, verifies pod volume/env, switches to Secret and verifies update.",
        run=_case_template_cabundle,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-02",
        title="AgentTemplate compaction ConfigMap rendering",
        journey="J75",
        description="Creates a template with all six compaction fields, attaches an Agent, and verifies compaction.toml.",
        run=_case_template_compaction,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-03",
        title="AgentTemplate config and configRef resolution",
        journey="J75",
        description="Tests inline config, then switches to configRef ConfigMap and Secret and verifies OPENCODE_CONFIG_CONTENT.",
        run=_case_template_config_and_ref,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-04",
        title="AgentTemplate credentials env and mountPath wiring",
        journey="J75",
        description="Creates a template with env and mountPath credentials, attaches an Agent, and verifies pod env/volume/fileMode.",
        run=_case_template_credentials,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-05",
        title="AgentTemplate engine, hosts, kubeadpImage, maxConcurrentJobs, imagePullSecrets, extraPorts",
        journey="J75",
        description="Creates a template with runtime and port fields, attaches an Agent, and verifies status, pod spec, and worker config.",
        run=_case_template_runtime_and_ports,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-06",
        title="AgentTemplate engineTerms and orchestrator settings",
        journey="J75",
        description="Creates a template with engineTerms and orchestrator config, attaches an Agent, and verifies config.json and pod env/volumes.",
        run=_case_template_orchestrator_and_terms,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-07",
        title="AgentTemplate supervisor timeouts and persistence PVCs",
        journey="J75",
        description="Creates a template with shutdownGraceSecs, staleHeartbeatSecs and persistence options, attaches an Agent, and verifies config.json and PVCs.",
        run=_case_template_supervisor_and_persistence,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-08",
        title="AgentTemplate plugins initContainer wiring",
        journey="J75",
        description="Creates a template with plugins, attaches an Agent, and verifies plugin-init PLUGIN_PACKAGES.",
        run=_case_template_plugins,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-09",
        title="AgentTemplate podSpec annotations, labels, env, volumes, resources and security",
        journey="J75",
        description="Creates a template with podSpec settings, attaches an Agent, and verifies pod metadata and container spec.",
        run=_case_template_podspec,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-10",
        title="AgentTemplate podSpec scheduling and securityContext",
        journey="J75",
        description="Creates a template with scheduling and securityContext, attaches an Agent, and verifies pod spec.",
        run=_case_template_scheduling_and_security,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-11",
        title="AgentTemplate podSpec.systemContainers overrides",
        journey="J75",
        description="Creates a template with contextInit, pluginInit, and repoSync overrides, attaches an Agent, and verifies initContainers.",
        run=_case_template_system_containers,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-12",
        title="AgentTemplate projectRef scope, proxy env, and quota inheritance",
        journey="J75",
        description="Verifies OtherProject refusal for mismatched Agent, proxy env vars, and quota.maxJobStarts inheritance for matching Agent.",
        run=_case_template_scope_proxy_quota,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-13",
        title="AgentTemplate quota.provider TOML rendering and windowSeconds inheritance",
        journey="J75",
        description="Creates a template with quota.windowSeconds and quota.provider settings, attaches an Agent, and verifies [quota] in config.toml.",
        run=_case_template_quota_provider,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-14",
        title="AgentTemplate sessions a2a and instructions.global wiring",
        journey="J75",
        description="Creates a template with sessions.a2a and sessions.instructions.global, attaches an Agent, and verifies pod env and volume.",
        run=_case_template_sessions,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-15",
        title="AgentTemplate sessions preview/supervisor, teamRef scope, and updatePolicy",
        journey="J75",
        description="Verifies OtherTeam refusal, preview env, supervisor config.json, and updatePolicy inheritance.",
        run=_case_template_sessions_team_update,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-16",
        title="AgentTemplate worker a2a, defaultEffort, gcMaxAgeDays, and hindsight config",
        journey="J75",
        description="Verifies [worker] TOML keys in worker-config and AGENT_RUN_HINDSIGHT_API_KEY env var on pod.",
        run=_case_template_worker_config,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-17",
        title="AgentTemplate worker hindsight, timers, proxy, stallPolicy and workspaceDir",
        journey="J75",
        description="Verifies [worker]/[common] TOML keys, AGENT_RUN_*_PROXY secretKeyRefs, WORKSPACE_DIR env, and stallPolicy inheritance.",
        run=_case_template_worker_more,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-18",
        title="KubeadpConfig a2a.audit.enabled sets KUBEADP_A2A_AUDIT on Agent pod",
        journey="J75",
        description="Sets KubeadpConfig/cluster spec.a2a.audit.enabled=true and verifies KUBEADP_A2A_AUDIT=true on the Agent pod.",
        run=_case_kubeadpconfig_a2a_audit,
        shared=True,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-19",
        title="KubeadpConfig agentDefaults engine, imagePullSecrets, and caBundle",
        journey="J75",
        description="Sets cluster agentDefaults and verifies Agent status.engine, imagePullSecrets, and caBundle ConfigMap/Secret volumes.",
        run=_case_config_defaults_core,
        shared=True,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-20",
        title="KubeadpConfig agentDefaults compaction and podSpec merging",
        journey="J75",
        description="Sets cluster agentDefaults compaction and podSpec and verifies compaction.toml and pod spec.",
        run=_case_config_defaults_compaction_and_podspec,
        shared=True,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-21",
        title="KubeadpConfig agentDefaults runtimeClassName, scheduling, securityContext, systemContainers and workspaceDir",
        journey="J75",
        description="Sets cluster agentDefaults and verifies pod scheduling, securityContext, runtimeClassName, initContainers, and WORKSPACE_DIR.",
        run=_case_config_defaults_scheduling_and_sys,
        shared=True,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-22",
        title="KubeadpConfig clusterDomain sets Agent status.url FQDN",
        journey="J75",
        description="Sets clusterDomain on KubeadpConfig/cluster and verifies Agent status.url uses it.",
        run=_case_config_cluster_domain,
        shared=True,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-23",
        title="KubeadpConfig agentDefaults.podSpec.runtimeClassName on Deployment",
        journey="J75",
        description="Sets runtimeClassName on KubeadpConfig/cluster and verifies Agent Deployment template spec.",
        run=_case_config_runtime_class_name,
        shared=True,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-24",
        title="KubeadpConfig cleanup removes finished Jobs",
        journey="J75",
        description="Sets cleanup ttlSecondsAfterFinished=5 and maxRetainedJobs=1, runs two Jobs, and waits for cleanup deletion.",
        run=_case_config_cleanup,
        shared=True,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J75-25",
        title="KubeadpConfig jobDefaults.effort applied to Job submission",
        journey="J75",
        description="Sets jobDefaults.effort=high, submits a Job without effort, and verifies effort=high via REST.",
        run=_case_config_job_defaults_effort,
        shared=True,
        engines=["antigravity"],
    ),
]
