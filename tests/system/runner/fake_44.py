"""J44 organisation backends: AgentTemplate + A2APolicy REST surfaces (--fake).

Mounted into runner/fake_product.py with a couple of routing branches. These
mirror internal/server/handlers/agenttemplate_handler.go and
a2apolicy_handler.go against the shared FakeCluster object store, so the J44
journey can prove create / use / change / move / deletion-in-order / nothing
left against real CR read-backs.
"""

from __future__ import annotations

import base64
import json
import uuid
from typing import Any, Dict, Optional, Tuple


def _ok(obj: Any, status: int = 200) -> Tuple[int, Dict[str, str], bytes]:
    return status, {"Content-Type": "application/json"}, json.dumps(obj).encode("utf-8")


def _err(msg: str, status: int, error: str = "NotFound",
         message: str = "") -> Tuple[int, Dict[str, str], bytes]:
    body = {"error": msg, "message": message, "code": status}
    return status, {"Content-Type": "application/json"}, json.dumps(body).encode("utf-8")


# ---------------------------------------------------------------------------
# AgentTemplate REST surface (agenttemplate_handler.go).
# ---------------------------------------------------------------------------
def r_agenttemplates(cluster: Any, namespace: str, method: str, path: str,
                     body: Optional[Dict]) -> Tuple[int, Dict[str, str], bytes]:
    m = re_match(r"^/api/v1/namespaces/[^/]+/agenttemplates/?$", path)
    if m:
        if method == "GET":
            items = cluster.list("agenttemplate", namespace)
            return _ok({"agentTemplates": items, "total": len(items)})
        if method == "POST":
            body = body or {}
            name = ((body.get("metadata") or {}).get("name") or body.get("name", ""))
            if not name:
                return _err("metadata.name is required", 400, error="invalid_request")
            if cluster.get("agenttemplate", name, namespace) is not None:
                return _err("AgentTemplate already exists", 409, error="Conflict")
            spec = dict(body.get("spec") or {})
            for k, v in body.items():
                if k not in ("name", "namespace", "spec", "apiVersion", "kind", "metadata"):
                    spec[k] = v
            crd = {
                "apiVersion": "kubeadp.io/v1alpha1",
                "kind": "AgentTemplate",
                "metadata": {"name": name, "namespace": namespace,
                             "uid": str(uuid.uuid4()), "generation": 1},
                "spec": spec,
            }
            v = _compaction_rule_violation(spec)
            if v:
                return _err(v, 422, error="Invalid", message=v)
            try:
                cluster.apply(crd)
            except Exception as e:  # CRDValidationError (admission)
                return _err(str(e), 422, error="Invalid", message=str(e))
            return _ok(crd, 201)
        return _err("method not allowed", 405)
    m = re_match(r"^/api/v1/namespaces/[^/]+/agenttemplates/([^/]+)$", path)
    if m:
        name = m.group(1)
        crd = cluster.get("agenttemplate", name, namespace)
        if method == "GET":
            if crd is None:
                return _err("AgentTemplate not found", 404)
            return _ok(crd)
        if method == "PUT":
            if crd is None:
                return _err("AgentTemplate not found", 404)
            new_spec = dict(crd.get("spec") or {})
            new_spec.update((body or {}).get("spec") or {})
            v = _compaction_rule_violation(new_spec)
            if v:
                return _err(v, 422, error="Invalid", message=v)
            candidate = {
                "apiVersion": crd.get("apiVersion", "kubeadp.io/v1alpha1"),
                "kind": "AgentTemplate",
                "metadata": dict(crd.get("metadata") or {}),
                "spec": new_spec,
            }
            rc, msg = cluster.check(candidate)
            if rc:
                return _err(msg, 422, error="Invalid", message=msg)
            candidate["metadata"]["generation"] = int(crd["metadata"].get("generation", 1)) + 1
            cluster.objects[("agenttemplate", namespace, name)] = candidate
            # A template change re-reconciles the Agents shaped from it (the
            # controller watches AgentTemplates and re-reconciles them).
            for (kind, ns2, nm2), obj in list(cluster.objects.items()):
                if kind == "agent" and ns2 == namespace:
                    tname = ((obj.get("spec") or {}).get("templateRef") or {}).get("name")
                    if tname == name:
                        reconcile_full(cluster, nm2, namespace)
            return _ok(candidate)
        if method == "DELETE":
            if crd is None:
                return _err("AgentTemplate not found", 404)
            del cluster.objects[("agenttemplate", namespace, name)]
            return 204, {}, b""
        return _err("method not allowed", 405)
    return _err("unknown route %s %s" % (method, path), 404)


# ---------------------------------------------------------------------------
# A2APolicy REST surface + can-message oracle (a2apolicy_handler.go).
# The can-message answer mirrors the product handler: the sender and
# receiver are resolved to principals (agent by name, session/job through
# their agent), the rules are evaluated deny-wins-then-allow, and the
# response carries {from, to, action, allowed, decision, rule?, reason}.
_A2A_ACTIONS = ("send", "reply", "read-task", "list", "interrupt",
                "jobs:start", "jobs:control")


def _a2a_principal(cluster, ns, kind, name):
    obj = cluster.get(kind, name, ns)
    if not obj:
        return None
    ref = ((obj.get("spec") or {}).get("agentRef") or {}).get("name", "")
    if kind == "agent":
        team = ((obj.get("spec") or {}).get("teamRef") or {}).get("name", "")
        agent = name
    else:
        host = cluster.get("agent", ref, ns) or {}
        team = ((host.get("spec") or {}).get("teamRef") or {}).get("name", "")
        agent = ref
    return {"kind": kind, "name": name, "team": team, "agent": agent,
            "role": ((obj.get("metadata") or {}).get("role") or ""),
            "spiffe": ((obj.get("metadata") or {}).get("spiffe") or ""),
            "labels": ((obj.get("metadata") or {}).get("labels") or {})}


def _a2a_ref(ns, kind, name, p):
    ref = {"kind": kind, "name": name, "namespace": ns}
    if p:
        ref["agent"] = p["agent"]
    return ref


def spiffe_match(pattern: str, value: str) -> bool:
    """Mirror core/a2a/policy.rs spiffe_match: '*' matches a whole path
    segment, a trailing '/*' matches any deeper path, and non-wildcard
    segments must be equal, aligned on '/' boundaries."""
    if not value:
        return False
    if pattern == "*":
        return True
    if pattern.endswith("/*"):
        prefix = pattern[:-2]
        return value.startswith(prefix) and value[len(prefix):].startswith("/")
    pp = pattern.split("/")
    vp = value.split("/")
    if len(pp) != len(vp):
        return False
    return all(p == "*" or p == v for p, v in zip(pp, vp))


def _a2a_selector(sel, p):
    """PrincipalSelector.Matches for the keys the fake policies use."""
    if not isinstance(sel, dict) or not sel:
        return True
    if sel.get("principalKind") and sel["principalKind"] != p["kind"]:
        return False
    if sel.get("team") and sel["team"] != p["team"]:
        return False
    if sel.get("agent") and sel["agent"] != p["agent"]:
        return False
    if sel.get("role") and sel["role"] != (p.get("role") or ""):
        return False
    if sel.get("spiffe") and not spiffe_match(sel["spiffe"], p.get("spiffe") or ""):
        return False
    for k, v in (sel.get("labels") or {}).items():
        if p.get("labels", {}).get(k) != v:
            return False
    return True


def can_message(cluster, namespace, params):
    from_name = (params or {}).get("from") or ""
    to_name = (params or {}).get("to") or ""
    from_kind = (params or {}).get("fromKind") or "agent"
    to_kind = (params or {}).get("toKind") or "agent"
    to_ns = (params or {}).get("toNamespace") or namespace
    action = (params or {}).get("action") or "send"
    if action not in _A2A_ACTIONS:
        return _err("unknown action: %s" % action, 400)
    src = _a2a_principal(cluster, namespace, from_kind, from_name)
    dst = _a2a_principal(cluster, to_ns, to_kind, to_name)
    resp = {"from": _a2a_ref(namespace, from_kind, from_name, src),
            "to": _a2a_ref(to_ns, to_kind, to_name, dst),
            "action": action}
    if src is None:
        resp.update({"allowed": False, "decision": "unknown_sender",
                     "reason": "The sender does not exist or is not running."})
        return _ok(resp)
    if dst is None:
        resp.update({"allowed": False, "decision": "unknown_receiver",
                     "reason": "The receiver does not exist or is not running."})
        return _ok(resp)
    denying, allowing = "", ""
    for pol in cluster.list("a2apolicy", namespace):
        for r in ((pol.get("spec") or {}).get("rules") or []):
            acts = r.get("actions") or []
            if acts and action not in acts:
                continue
            if not _a2a_selector(r.get("from"), src):
                continue
            if not _a2a_selector(r.get("to"), dst):
                continue
            if (r.get("effect") or "") == "Deny":
                denying = denying or r.get("name", "")
            elif (r.get("effect") or "") == "Allow":
                allowing = allowing or r.get("name", "")
    if denying:
        resp.update({"allowed": False, "decision": "denied_by_rule",
                     "rule": denying,
                     "reason": "Refused by rule %s." % denying})
    elif allowing:
        resp.update({"allowed": True, "decision": "allowed",
                     "rule": allowing,
                     "reason": "Allowed by rule %s." % allowing})
    else:
        resp.update({"allowed": False, "decision": "denied_by_default",
                     "reason": "No rule allows this; everything that no "
                               "rule allows is refused."})
    return _ok(resp)


def r_a2apolicies(cluster: Any, namespace: str, method: str, path: str, body: Optional[Dict],
                  params: Dict) -> Tuple[int, Dict[str, str], bytes]:
    m = re_match(r"^/api/v1/namespaces/[^/]+/a2a/can-message(?:\?(.*))?$", path)
    if m:
        merged = dict(params or {})
        for part in (m.group(1) or "").split("&"):
            if part:
                k, _, v = part.partition("=")
                merged.setdefault(k, v)
        return can_message(cluster, namespace, merged)
    m = re_match(r"^/api/v1/namespaces/[^/]+/a2apolicies/?$", path)
    if m:
        if method == "GET":
            items = cluster.list("a2apolicy", namespace)
            return _ok({"a2apolicies": items, "total": len(items)})
        if method == "POST":
            body = body or {}
            name = body.get("name", "")
            if not name:
                return _err("name is required", 400, error="invalid_request")
            if cluster.get("a2apolicy", name, namespace) is not None:
                return _err("A2APolicy already exists", 409, error="Conflict")
            crd = {
                "apiVersion": "kubeadp.io/v1alpha1",
                "kind": "A2APolicy",
                "metadata": {"name": name, "namespace": namespace,
                             "uid": str(uuid.uuid4()), "generation": 1},
                "spec": dict(body.get("spec") or {}),
            }
            cluster.apply(crd)
            return _ok(crd, 201)
        return _err("method not allowed", 405)
    m = re_match(r"^/api/v1/namespaces/[^/]+/a2apolicies/([^/]+)$", path)
    if m:
        name = m.group(1)
        crd = cluster.get("a2apolicy", name, namespace)
        if method == "GET":
            if crd is None:
                return _err("A2APolicy not found", 404)
            return _ok(crd)
        if method == "PUT":
            if crd is None:
                return _err("A2APolicy not found", 404)
            body = body or {}
            offered = body.get("generation")
            cur = int(crd["metadata"].get("generation", 1))
            if offered is not None and int(offered) != cur:
                return _err("A2APolicy update conflicts: stale generation",
                            409, error="Conflict",
                            message="the update carries a stale generation")
            crd["spec"] = dict(body.get("spec") or {})
            crd["metadata"]["generation"] = cur + 1
            cluster.apply(crd)
            return _ok(crd)
        if method == "DELETE":
            if crd is None:
                return _err("A2APolicy not found", 404)
            del cluster.objects[("a2apolicy", namespace, name)]
            return 204, {}, b""
        return _err("method not allowed", 405)
    return _err("unknown route %s %s" % (method, path), 404)


def re_match(pattern: str, path: str):
    import re
    return re.match(pattern, path)


# ---------------------------------------------------------------------------
# AgentTemplate caBundle / compaction / config / configRef -> pod & worker.
#
# The offline create_agent stores the Agent spec as-is and a bare pod, so none
# of these fields have an effect in the fake until the controller reconciles
# the agent from its template. reconcile_agent_from_template mirrors the
# internal/controller behaviour the journey must prove:
#   * caBundle       -> pod volume "ca-bundle" (configMap or secret), a mount at
#                       /etc/ssl/certs/custom-ca, and the CUSTOM_CA_CERT_PATH env
#                       (pod_builder.go buildCABundleVolumeMountEnv).
#   * compaction     -> a "<agent>-compaction" ConfigMap holding a [compaction]
#                       TOML, and a pod volume "compaction" mounted as a
#                       directory at /etc/kubeadp-agent/compaction
#                       (worker_config.go renderWorkerConfig, server_builder.go).
#   * config         -> a pod "tools" volume + OPENCODE_CONFIG /
#                       OPENCODE_CONFIG_CONTENT envs (pod_builder.go,
#                       server_builder.go).
#   * configRef      -> resolved from a ConfigMap/Secret and delivered exactly
#                       like inline config; it is mutually exclusive with an
#                       inline config (config_resolver.go).
# Merging is agent-wins, as in template_merge.go / mergeCompaction.
# ---------------------------------------------------------------------------
CA_VOLUME = "ca-bundle"
CA_MOUNT = "/etc/ssl/certs/custom-ca"
CA_FILE = "tls.crt"
CA_ENV = "CUSTOM_CA_CERT_PATH"
CA_CM_DEF_KEY = "ca-bundle.crt"
CA_SEC_DEF_KEY = "ca.crt"

COMP_SUFFIX = "-compaction"
COMP_FILE = "compaction.toml"
COMP_VOLUME = "compaction"
COMP_MOUNT = "/etc/kubeadp-agent/compaction"

CFG_PATH = "/tools/opencode.json"
CFG_ENV = "OPENCODE_CONFIG"
CFG_CONTENT_ENV = "OPENCODE_CONFIG_CONTENT"
TOOLS_VOL = "tools"
TOOLS_MOUNT = "/tools"
OC_DEF_KEY = "opencode.json"

# The pod fields the reconcile owns: stripping them first keeps a re-reconcile
# idempotent and models the controller rebuilding the pod spec.
_MANAGED_VOLS = (CA_VOLUME, COMP_VOLUME, TOOLS_VOL)
_MANAGED_MOUNTS = (CA_MOUNT, COMP_MOUNT, TOOLS_MOUNT)
_MANAGED_ENVS = (CA_ENV, CFG_ENV, CFG_CONTENT_ENV)

# Agent runtime fields (credentials / hosts / image / pull secrets / ports /
# worker config) added on top of the WO#24 managed set.
CRED_VOL_PREFIX = "credential-"
HOSTS_ENV = "KUBEADP_HOSTS"
WORKER_SUFFIX = "-worker"
WORKER_FILE = "config.toml"
DEFAULT_SERVER_PORT = 4096

# Orchestrator fields (spec.orchestrator.*): a2a / instructions / preview /
# supervisor (orchestrator_types.go; merged block-by-block in
# template_merge.go MergeOrchestrator; applied in orchestrator.go).
DEFAULT_A2A_PORT = 8002
A2A_LISTEN_ENV = "AGENT_ORCHESTRATE_LISTEN"
A2A_SELF_PREFIX_ENV = "A2A_SELF_PREFIX"
A2A_URL_ENV = "KUBEADP_A2A_URL"
A2A_SELF_NAME_ENV = "A2A_SELF_NAME"
CLAUDE_SESSION_ARGS_ENV = "CLAUDE_SESSION_ARGS"
ORCH_CONFIG_ENV = "AGENT_ORCHESTRATE_CONFIG"
ORCH_CONFIG_SUFFIX = "-orchestrator-config"
ORCH_CONFIG_KEY = "config.json"
ORCH_CONFIG_MOUNT = "/etc/agent-orchestrate"
ORCH_CONFIG_VOL = "orchestrator-config"
INSTRUCTIONS_VOLUME = "instructions"
INSTRUCTIONS_MOUNT = "/etc/kubeadp-agent/instructions"
PREVIEW_SUFFIX = "-preview"

# --- persistence (reconcilePVC agent_controller.go:1583) ---
SESSION_PVC_SUFFIX = "-server-sessions"
WORKSPACE_PVC_SUFFIX = "-server-workspace"
SESSION_VOL = "session-data"
SESSION_MOUNT = "/data/sessions"
DEFAULT_SESSION_SIZE = "1Gi"
DEFAULT_WORKSPACE_SIZE = "10Gi"
RWO = "ReadWriteOnce"
DP_RETAIN = "Retain"

# --- plugins (pod_builder.go buildPluginInitContainer) ---
PLUGIN_INIT_NAME = "plugin-init"
PLUGINS_VOL = "plugins-volume"
PLUGINS_MOUNT = "/plugins"
PLUGIN_PACKAGES_ENV = "PLUGIN_PACKAGES"
PLUGIN_DIR_ENV = "PLUGIN_DIR"
TUI_CONFIG_ENV = "OPENCODE_TUI_CONFIG"
TUI_CONFIG_PATH = "/tools/tui.json"
PLUGIN_BASE = "file:///plugins/node_modules/"

# Orchestrator-managed pod envs (stripped before re-add on re-reconcile).
_ORCH_ENVS = (A2A_LISTEN_ENV, A2A_SELF_NAME_ENV, A2A_SELF_PREFIX_ENV,
              A2A_URL_ENV, CLAUDE_SESSION_ARGS_ENV, ORCH_CONFIG_ENV,
              TUI_CONFIG_ENV)


def _effective_orchestrator(a_spec, t_spec):
    """MergeOrchestrator (template_merge.go:608): block by block, the agent's
    block wins over the template's. Each block is nil or a dict."""
    out = {}
    for block in ("a2a", "preview", "instructions", "supervisor"):
        out[block] = (a_spec.get("orchestrator") or {}).get(block) \
            or (t_spec.get("orchestrator") or {}).get(block)
    return out


def _effective_persistence(a_spec, t_spec):
    """mergePersistence (template_merge.go:138): per volume, the agent's value
    wins; the deletion policy falls back agent.<vol> > agent.dp > tmpl.<vol>
    > tmpl.dp > "Delete". Sizes default 1Gi (sessions) / 10Gi (workspace)."""
    a = a_spec.get("persistence") or {}
    t = t_spec.get("persistence") or {}
    out = {}
    for vol, dflt in (("sessions", DEFAULT_SESSION_SIZE),
                      ("workspace", DEFAULT_WORKSPACE_SIZE)):
        av = a.get(vol) or {}
        tv = t.get(vol) or {}
        out[vol] = {
            "size": av.get("size") or tv.get("size") or dflt,
            "storageClassName": av.get("storageClassName") or tv.get("storageClassName"),
            "deletionPolicy": av.get("deletionPolicy") or a.get("deletionPolicy")
                              or tv.get("deletionPolicy") or t.get("deletionPolicy")
                              or "Delete",
        }
    return out


def _bare_plugin_name(name):
    # extractNpmPackageName (skill_processor.go): strip a trailing @version,
    # keeping a scoped @org/name intact.
    n = (name or "").strip()
    if not n:
        return ""
    parts = n.split("@")
    if n.startswith("@"):
        # ['', 'org/name', 'version'?]
        return "@" + parts[1] if len(parts) > 1 else n
    return parts[0]


def _plugin_packages(plugins):
    # deduped bare names (server + tui), insertion order preserved.
    seen, out = set(), []
    for p in plugins or []:
        bare = _bare_plugin_name(p.get("name"))
        if bare and bare not in seen:
            seen.add(bare)
            out.append(bare)
    return out


def _server_plugin_entries(plugins):
    # opencode.json `plugin` array: server-target plugins as file:// paths, a
    # two-element [path, options] entry when options are set (skill_processor.go).
    entries = []
    for p in plugins or []:
        if (p.get("target") or "server") != "server":
            continue
        path = PLUGIN_BASE + _bare_plugin_name(p.get("name"))
        if p.get("options") is not None:
            entries.append([path, p["options"]])
        else:
            entries.append(path)
    return entries


def _has_tui_plugin(plugins):
    return any((p.get("target") or "server") == "tui" for p in (plugins or []))


def _with_plugin_config(config_content, plugins):
    """Merge the server plugins' file:// paths into the opencode config's
    `plugin` array (skill_processor.go resolvePluginPaths)."""
    entries = _server_plugin_entries(plugins)
    if not entries:
        return config_content
    try:
        cfg = json.loads(config_content) if config_content else {}
        if not isinstance(cfg, dict):
            cfg = {}
    except (ValueError, TypeError):
        cfg = {}
    cfg["plugin"] = entries
    return json.dumps(cfg)


def _a2a_port(a2a):
    # orchestrator.go:73: the configured port, else the default.
    return (a2a or {}).get("port") or DEFAULT_A2A_PORT


def _a2a_enabled(a2a):
    # orchestrator.go:68: nil config or nil enabled means enabled.
    if a2a is None or a2a.get("enabled") is None:
        return True
    return bool(a2a["enabled"])


def _cred_artifacts(credentials):
    """Mirror buildCredentials (pod_builder.go:588). Each named credential
    becomes a single-key env var, a single-key file mount, a whole-secret
    directory mount, or a whole-secret envFrom source, chosen by its
    key/mountPath/env. The backing volume is named by list position."""
    vols, mounts, envs, envfrom = [], [], [], []
    for i, cred in enumerate(credentials or []):
        ref = cred.get("secretRef") or {}
        key = ref.get("key")
        sec = ref.get("name")
        fm = cred.get("fileMode") if cred.get("fileMode") is not None else 0o600
        mount = cred.get("mountPath")
        vname = "%s%d" % (CRED_VOL_PREFIX, i)
        if not key:
            if mount:
                vols.append({"name": vname, "secret": {"secretName": sec, "defaultMode": fm}})
                mounts.append({"name": vname, "mountPath": mount})
            else:
                envfrom.append({"secretRef": {"name": sec}})
            continue
        if cred.get("env"):
            envs.append({"name": cred["env"],
                         "valueFrom": {"secretKeyRef": {"name": sec, "key": key}}})
        if mount:
            vols.append({"name": vname, "secret": {"secretName": sec,
                        "items": [{"key": key, "path": "secret-file", "mode": fm}],
                        "defaultMode": fm}})
            mounts.append({"name": vname, "mountPath": mount, "subPath": "secret-file"})
    return vols, mounts, envs, envfrom


def _worker_config_toml(engine, engine_terms):
    """Mirror the [engine_terms] + [worker] parts of renderWorkerConfig
    (worker_config.go): data_sharing only when engine terms are set (the Agent
    wins over the template), default_engine from the resolved engine."""
    out = []
    if engine_terms:
        out.append("[engine_terms]")
        out.append("data_sharing = %s"
                   % ("true" if engine_terms.get("dataSharing") else "false"))
        out.append("")
    out.append("[worker]")
    if engine:
        out.append("default_engine = %s" % json.dumps(engine))
    out.append("")
    return "\n".join(out)


def render_worker_config(cluster, name, ns):
    """Write the <agent>-worker config.toml (engine + engine terms) the way
    renderWorkerConfig (worker_config.go) delivers it: the Agent's own engine /
    engineTerms win over the template's. Returns (code, msg)."""
    agent = cluster.get("agent", name, ns)
    if agent is None:
        return 404, "agent %r not found in namespace %r" % (name, ns)
    ref = (agent.get("spec") or {}).get("templateRef") or {}
    tmpl = cluster.get("agenttemplate", ref.get("name"), ns) if ref.get("name") else None
    a_spec = agent.get("spec") or {}
    t_spec = (tmpl or {}).get("spec") or {}
    engine = a_spec.get("engine") or t_spec.get("engine")
    engine_terms = a_spec.get("engineTerms") or t_spec.get("engineTerms")
    put_configmap(cluster, ns, name + WORKER_SUFFIX,
                  {WORKER_FILE: _worker_config_toml(engine, engine_terms)})
    return 200, "ok"


def build_agent_service(cluster, name, ns):
    """Create/update the <agent> Service the way buildServicePorts
    (server_builder.go) shapes it: the server port plus the Agent's extraPorts
    (Agent over template). Returns (code, msg)."""
    agent = cluster.get("agent", name, ns)
    if agent is None:
        return 404, "agent %r not found in namespace %r" % (name, ns)
    ref = (agent.get("spec") or {}).get("templateRef") or {}
    tmpl = cluster.get("agenttemplate", ref.get("name"), ns) if ref.get("name") else None
    a_spec = agent.get("spec") or {}
    t_spec = (tmpl or {}).get("spec") or {}
    server_port = a_spec.get("port") or t_spec.get("port") or DEFAULT_SERVER_PORT
    extra_ports = a_spec.get("extraPorts") or t_spec.get("extraPorts") or []
    ports = [{"name": "http", "port": server_port, "targetPort": server_port,
              "protocol": "TCP"}]
    for ep in extra_ports:
        ports.append({"name": ep.get("name"), "port": ep.get("port"),
                      "targetPort": ep.get("port"),
                      "protocol": ep.get("protocol") or "TCP"})
    # a2a.labels: added to the main Agent Service for peer discovery
    # (orchestrator.go orchestratorServiceExtras), on top of the base labels.
    labels = {"app.kubernetes.io/name": "kubeadp-server", "instance": name,
              "component": "server", "managed-by": "kubeadp",
              "kubeadp.io/agent": name}
    a2a = _effective_orchestrator(a_spec, t_spec).get("a2a") or {}
    labels.update(a2a.get("labels") or {})
    cluster.objects[("service", ns, name)] = {
        "apiVersion": "v1", "kind": "Service",
        "metadata": {"name": name, "namespace": ns, "labels": labels},
        "spec": {"ports": ports},
    }
    return 200, "ok"


def build_preview_service(cluster, name, ns):
    """Create/update the <agent>-preview Service the way BuildPreviewService
    (orchestrator.go:747) shapes it: one port per number in
    [portStart..portEnd] inclusive. Returns (code, msg)."""
    agent = cluster.get("agent", name, ns)
    if agent is None:
        return 404, "agent %r not found in namespace %r" % (name, ns)
    ref = (agent.get("spec") or {}).get("templateRef") or {}
    tmpl = cluster.get("agenttemplate", ref.get("name"), ns) if ref.get("name") else None
    a_spec = agent.get("spec") or {}
    t_spec = (tmpl or {}).get("spec") or {}
    preview = _effective_orchestrator(a_spec, t_spec).get("preview") or {}
    start = preview.get("portStart")
    end = preview.get("portEnd")
    ports = []
    if start and end:
        for n in range(int(start), int(end) + 1):
            ports.append({"name": "p%d" % n, "port": n, "targetPort": n,
                          "protocol": "TCP"})
    cluster.objects[("service", ns, name + PREVIEW_SUFFIX)] = {
        "apiVersion": "v1", "kind": "Service",
        "metadata": {"name": name + PREVIEW_SUFFIX, "namespace": ns},
        "spec": {"type": "ClusterIP",
                 "selector": {"kubeadp.io/agent": name},
                 "ports": ports},
    }
    return 200, "ok"


def render_orchestrator_config(cluster, name, ns):
    """Write the <agent>-orchestrator-config ConfigMap the way
    RenderOrchestratorConfig (orchestrator.go:490) shapes it: the effective
    supervisor's timing/sandbox settings as config.json (the Agent wins over
    the template). Returns (code, msg)."""
    agent = cluster.get("agent", name, ns)
    if agent is None:
        return 404, "agent %r not found in namespace %r" % (name, ns)
    ref = (agent.get("spec") or {}).get("templateRef") or {}
    tmpl = cluster.get("agenttemplate", ref.get("name"), ns) if ref.get("name") else None
    a_spec = agent.get("spec") or {}
    t_spec = (tmpl or {}).get("spec") or {}
    sv = _effective_orchestrator(a_spec, t_spec).get("supervisor") or {}
    cfg = {}
    for key, field in (("heartbeatIntervalSecs", "heartbeat_interval_secs"),
                       ("staleHeartbeatSecs", "stale_heartbeat_secs"),
                       ("shutdownGraceSecs", "shutdown_grace_secs")):
        if sv.get(key) is not None:
            cfg[field] = int(sv[key])
    if sv.get("defaultSandbox") is not None:
        cfg["default_sandbox"] = bool(sv["defaultSandbox"])
    put_configmap(cluster, ns, name + ORCH_CONFIG_SUFFIX,
                  {ORCH_CONFIG_KEY: json.dumps(cfg, sort_keys=True)})
    return 200, "ok"


def _compaction_rule_violation(spec):
    """The compaction CEL on CompactionConfig (compaction_types.go)."""
    comp = (spec or {}).get("compaction")
    if not comp:
        return None
    kt = comp.get("keepTokens")
    tt = comp.get("thresholdTokens")
    if tt is not None and tt < 1000:
        return "spec.compaction.thresholdTokens: Invalid value: must be at least 1000"
    if kt is not None and kt < 0:
        return "spec.compaction.keepTokens: Invalid value: must be at least 0"
    if kt is not None and tt is not None and not (kt < tt):
        return "spec.compaction: Invalid value: keepTokens must be smaller than thresholdTokens"
    return None


def put_configmap(cluster, ns, name, data):
    cluster.objects[("configmap", ns, name)] = {
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": name, "namespace": ns}, "data": dict(data),
    }


def put_secret(cluster, ns, name, data):
    cluster.objects[("secret", ns, name)] = {
        "apiVersion": "v1", "kind": "Secret",
        "metadata": {"name": name, "namespace": ns},
        "data": {k: (v if isinstance(v, bytes) else str(v).encode("utf-8"))
                 for k, v in dict(data).items()},
    }


def _pick(agent_val, tmpl_val, is_str):
    if is_str:
        return agent_val if agent_val else tmpl_val
    return agent_val if agent_val is not None else tmpl_val


def _merge_compaction(agent_spec, tmpl_spec):
    a = (agent_spec or {}).get("compaction") or {}
    t = (tmpl_spec or {}).get("compaction") or {}
    out = {}
    for k in ("auto", "beforeRetry"):
        v = _pick(a.get(k), t.get(k), False)
        if v is not None:
            out[k] = v
    for k in ("thresholdTokens", "keepTokens"):
        v = _pick(a.get(k), t.get(k), False)
        if v is not None:
            out[k] = v
    for k in ("model", "instructions"):
        v = _pick(a.get(k), t.get(k), True)
        if v:
            out[k] = v
    return out


def _compaction_toml(comp):
    if not comp:
        return None
    lines = []
    for k in sorted(comp):
        v = comp[k]
        if k in ("auto", "beforeRetry"):
            key = "before_retry" if k == "beforeRetry" else "auto"
            lines.append("%s = %s" % (key, "true" if v else "false"))
        elif k in ("thresholdTokens", "keepTokens"):
            key = "threshold_tokens" if k == "thresholdTokens" else "keep_tokens"
            lines.append("%s = %s" % (key, int(v)))
        else:
            key = k
            lines.append("%s = %s" % (key, json.dumps(str(v))))
    return "[compaction]\n" + "\n".join(lines) + "\n"


def _first_ref(src):
    """(kind, name, key) of the first set ref of a caBundle/configRef source."""
    if not src:
        return None
    cm = src.get("configMapRef") or {}
    if cm.get("name"):
        return ("configmap", cm["name"], cm.get("key"))
    sec = src.get("secretRef") or {}
    if sec.get("name"):
        return ("secret", sec["name"], sec.get("key"))
    return None


def _resolve_config_ref(cluster, ns, src):
    """resolveConfigMapRef/resolveSecretRef: (content, error). ConfigMap wins."""
    kind, name, key = _first_ref(src)
    if kind is None:
        return None, None
    obj = cluster.get(kind, name, ns)
    if obj is None:
        return None, "%s %r not found in namespace %r" % (kind, name, ns)
    payload = (obj.get("data") if kind == "configmap" else (obj.get("data") or obj.get("stringData"))) or {}
    key = key or OC_DEF_KEY
    if key not in payload:
        return None, "%s %r does not contain key %r" % (kind, name, key)
    raw = payload[key]
    if isinstance(raw, bytes):
        raw = raw.decode("utf-8", "replace")
    elif kind == "secret" and isinstance(raw, str):
        # resolveSecretRef (config_resolver.go): the API server decodes the
        # base64 Secret data, so a string value is base64.
        raw = base64.b64decode(raw).decode("utf-8", "replace")
    try:
        json.loads(raw)
    except (ValueError, TypeError):
        return None, "%s %r key %r contains invalid JSON" % (kind, name, key)
    return raw, None


def _rebuild_pod_spec(pod_spec, plan):
    """Rebuild the pod fields the reconcile owns (volumes, mounts, envs,
    envFrom, the container image, container ports and imagePullSecrets),
    stripping previously-managed entries first so a re-reconcile is idempotent.
    `plan` carries the merged values: ca_bundle, compaction, config_content,
    compaction_cm_name, credentials, hosts, image_pull_secrets, kubeadp_image,
    extra_ports, server_port."""
    cs = pod_spec.setdefault("containers", [])
    cont = cs[0] if cs else {"name": "kubeadp-agent"}
    if not cs:
        cs.append(cont)
    vols = pod_spec.setdefault("volumes", [])
    mounts = cont.setdefault("volumeMounts", [])
    envs = cont.setdefault("env", [])
    envfrom = cont.setdefault("envFrom", [])
    # Strip the managed set plus the credential artifacts (credential-<i>
    # volumes/mounts, secret-key env vars, whole-secret envFrom sources).
    _strip_names = (INSTRUCTIONS_VOLUME, ORCH_CONFIG_VOL, SESSION_VOL, PLUGINS_VOL)
    vols[:] = [v for v in vols if v.get("name") not in _MANAGED_VOLS
               and v.get("name") not in _strip_names
               and not str(v.get("name") or "").startswith(CRED_VOL_PREFIX)]
    mounts[:] = [m for m in mounts if m.get("mountPath") not in _MANAGED_MOUNTS
                 and m.get("name") not in _strip_names
                 and not str(m.get("name") or "").startswith(CRED_VOL_PREFIX)]
    envs[:] = [e for e in envs if e.get("name") not in _MANAGED_ENVS
               and e.get("name") not in _ORCH_ENVS
               and e.get("name") != HOSTS_ENV
               and not (e.get("valueFrom") or {}).get("secretKeyRef")]
    envfrom[:] = [e for e in envfrom if not e.get("secretRef")]
    ic = pod_spec.get("initContainers")
    if ic:
        ic[:] = [c for c in ic if c.get("name") != PLUGIN_INIT_NAME]

    if plan.get("kubeadp_image"):
        cont["image"] = plan["kubeadp_image"]
    if plan.get("image_pull_secrets"):
        pod_spec["imagePullSecrets"] = [dict(s) for s in plan["image_pull_secrets"]]

    ca_bundle = plan.get("ca_bundle")
    if ca_bundle:
        kind, name, key = _first_ref(ca_bundle)
        if kind == "secret":
            vols.append({"name": CA_VOLUME, "secret": {"secretName": name,
                            "items": [{"key": key or CA_SEC_DEF_KEY, "path": CA_FILE}]}})
        elif kind == "configmap":
            vols.append({"name": CA_VOLUME, "configMap": {"name": name,
                            "items": [{"key": key or CA_CM_DEF_KEY, "path": CA_FILE}]}})
        mounts.append({"name": CA_VOLUME, "mountPath": CA_MOUNT, "readOnly": True})
        envs.append({"name": CA_ENV, "value": CA_MOUNT + "/" + CA_FILE})

    if plan.get("compaction"):
        vols.append({"name": COMP_VOLUME,
                     "configMap": {"name": plan.get("compaction_cm_name")}})
        mounts.append({"name": COMP_VOLUME, "mountPath": COMP_MOUNT, "readOnly": True})

    config_content = plan.get("config_content")
    if config_content is not None:
        vols.append({"name": TOOLS_VOL, "emptyDir": {}})
        mounts.append({"name": TOOLS_VOL, "mountPath": TOOLS_MOUNT})
        envs.append({"name": CFG_ENV, "value": CFG_PATH})
        envs.append({"name": CFG_CONTENT_ENV, "value": config_content})

    cvols, cmounts, cenvs, cenvfrom = _cred_artifacts(plan.get("credentials"))
    vols.extend(cvols)
    mounts.extend(cmounts)
    envs.extend(cenvs)
    envfrom.extend(cenvfrom)

    if plan.get("hosts"):
        envs.append({"name": HOSTS_ENV, "value": ",".join(plan["hosts"])})

    for e in plan.get("orch_envs") or []:
        envs.append(e)

    instr = plan.get("instructions")
    if instr:
        g = instr["global"]
        vols.append({"name": INSTRUCTIONS_VOLUME, "project": {"sources": [
            {"configMap": {"name": g["name"],
                           "items": [{"key": g.get("key"), "path": "global.md"}]}}]}})
        mounts.append({"name": INSTRUCTIONS_VOLUME, "mountPath": INSTRUCTIONS_MOUNT,
                       "readOnly": True})

    if plan.get("session_pvc"):
        vols.append({"name": SESSION_VOL,
                     "persistentVolumeClaim": {"claimName": plan["session_pvc"]}})
        mounts.append({"name": SESSION_VOL, "mountPath": SESSION_MOUNT})

    plugins = plan.get("plugins") or []
    if plugins:
        vols.append({"name": PLUGINS_VOL, "emptyDir": {}})
        mounts.append({"name": PLUGINS_VOL, "mountPath": PLUGINS_MOUNT})
        pod_spec.setdefault("initContainers", []).append({
            "name": PLUGIN_INIT_NAME, "command": ["/kubeadp", "plugin-init"],
            "env": [{"name": PLUGIN_PACKAGES_ENV, "value": json.dumps(_plugin_packages(plugins))},
                    {"name": PLUGIN_DIR_ENV, "value": PLUGINS_MOUNT}],
            "volumeMounts": [{"name": PLUGINS_VOL, "mountPath": PLUGINS_MOUNT}]})
        if _has_tui_plugin(plugins):
            envs.append({"name": TUI_CONFIG_ENV, "value": TUI_CONFIG_PATH})

    ports = [{"name": "http",
              "containerPort": plan.get("server_port") or DEFAULT_SERVER_PORT,
              "protocol": "TCP"}]
    for ep in plan.get("extra_ports") or []:
        ports.append({"name": ep.get("name"), "containerPort": ep.get("port"),
                      "protocol": ep.get("protocol") or "TCP"})
    cont["ports"] = ports


def reconcile_agent_from_template(cluster, name, ns):
    """Reconcile agent `name` in `ns` from its template. Returns (code, msg):
    200 on success, or the refusal the controller would emit (4xx)."""
    agent = cluster.get("agent", name, ns)
    if agent is None:
        return 404, "agent %r not found in namespace %r" % (name, ns)
    ref = (agent.get("spec") or {}).get("templateRef") or {}
    tmpl_name = ref.get("name")
    tmpl = cluster.get("agenttemplate", tmpl_name, ns) if tmpl_name else None
    a_spec = agent.get("spec") or {}
    t_spec = (tmpl or {}).get("spec") or {}

    # config + configRef: agent's own replaces the template's, else inherit.
    config = a_spec.get("config")
    if config in (None, ""):
        config = t_spec.get("config")
    config_ref = a_spec.get("configRef")
    if not config_ref:
        config_ref = t_spec.get("configRef")
    has_ref = bool(config_ref and _first_ref(config_ref))
    if has_ref and config not in (None, ""):
        return 409, "config and configRef are mutually exclusive: both are set"
    config_content = None
    if has_ref:
        content, err = _resolve_config_ref(cluster, ns, config_ref)
        if err:
            return 400, err
        config_content = content
    elif config not in (None, ""):
        config_content = config if isinstance(config, str) else json.dumps(config)

    # compaction: field-by-field merge, agent wins.
    compaction = _merge_compaction(a_spec, t_spec)
    v = _compaction_rule_violation({"compaction": compaction} if compaction else {})
    if v:
        return 422, v

    # caBundle: agent wins over template. The merge stays transient (as in
    # template_merge.go): it shapes the pod, but the Agent CR keeps only what
    # the user set, so a later template change still reaches the agent.
    ca_bundle = a_spec.get("caBundle") or t_spec.get("caBundle") or None

    # credentials: the agent's own list, else the template's (the real
    # controller inheritNamed-merges them by name, the agent winning on a
    # shared name; an Agent shaped from a template usually sets none).
    credentials = a_spec.get("credentials") or t_spec.get("credentials") or None

    # extraPorts: the agent's own, else the template's (inheritNamed by name
    # in the real controller). The container ports are rebuilt on the pod; the
    # Service itself is built by build_agent_service.
    extra_ports = a_spec.get("extraPorts") or t_spec.get("extraPorts") or None
    server_port = a_spec.get("port") or t_spec.get("port") or DEFAULT_SERVER_PORT

    # hosts: the agent's own, else the template's, else both (resolveAgentHosts).
    hosts = a_spec.get("hosts") or t_spec.get("hosts") or ["jobs", "sessions"]
    # imagePullSecrets: the agent's own, else the template's.
    image_pull_secrets = (a_spec.get("imagePullSecrets")
                          or t_spec.get("imagePullSecrets") or None)
    # kubeadpImage: the server container image (agent over template over default).
    kubeadp_image = (a_spec.get("kubeadpImage")
                     or t_spec.get("kubeadpImage") or None)
    # maxConcurrentJobs: a controller capacity gate, not a pod artifact.
    # create_agent stores the spec as-is (no template merge), so the merged value
    # is written to the agent spec for the capacity check to see the template's.
    maxc = a_spec.get("maxConcurrentJobs") or t_spec.get("maxConcurrentJobs")
    if maxc:
        a_spec["maxConcurrentJobs"] = maxc

    # persistence: per-volume size/storageClass/deletionPolicy (mergePersistence).
    # Both PVCs exist for every Agent (reconcilePVC); the owner ref - and thus
    # GC on Agent deletion - is set only for the Delete policy.
    pers = _effective_persistence(a_spec, t_spec)
    session_pvc = name + SESSION_PVC_SUFFIX
    for vol, pvc in (("sessions", session_pvc),
                     ("workspace", name + WORKSPACE_PVC_SUFFIX)):
        pv = pers[vol]
        spec = {"accessModes": [RWO], "resources": {"requests": {"storage": pv["size"]}}}
        if pv["storageClassName"]:
            spec["storageClassName"] = pv["storageClassName"]
        if pv["deletionPolicy"] != DP_RETAIN:
            spec["ownerReferences"] = [{"apiVersion": "kubeadp.io/v1alpha1",
                                         "kind": "Agent", "name": name,
                                         "uid": "%s-uid" % name, "controller": True}]
        cluster.objects[("persistentvolumeclaim", ns, pvc)] = {
            "kind": "PersistentVolumeClaim", "metadata": {"name": pvc}, "spec": spec}

    # plugins: the agent's own, else the template's. Server plugins are folded
    # into the opencode config's `plugin` array (skill_processor.go).
    plugins = a_spec.get("plugins") or t_spec.get("plugins") or None
    if _server_plugin_entries(plugins):
        config_content = _with_plugin_config(config_content, plugins)

    # orchestrator: block-by-block merge, agent wins per block. The a2a block
    # drives the listen env (port) and, when enabled, the A2A identity envs;
    # the supervisor's claudeSessionArgs is an env var (orchestrator.go).
    orch = _effective_orchestrator(a_spec, t_spec)
    orch_envs = []
    a2a = orch.get("a2a")
    if a2a is not None:
        port = _a2a_port(a2a)
        orch_envs.append({"name": A2A_LISTEN_ENV, "value": "0.0.0.0:%d" % port})
        if _a2a_enabled(a2a):
            orch_envs.append({"name": A2A_SELF_NAME_ENV,
                              "valueFrom": {"fieldRef": {"fieldPath": "metadata.name"}}})
            orch_envs.append({"name": A2A_SELF_PREFIX_ENV, "value": name})
            orch_envs.append({"name": A2A_URL_ENV,
                              "value": "http://%s.%s.svc:%d" % (name, ns, port)})
    sv = orch.get("supervisor") or {}
    if sv.get("claudeSessionArgs"):
        orch_envs.append({"name": CLAUDE_SESSION_ARGS_ENV,
                          "value": sv["claudeSessionArgs"]})
    # instructions.global: a projected volume mounted at /etc/kubeadp-agent/...
    instructions = None
    ins = orch.get("instructions") or {}
    if ins.get("global"):
        instructions = {"global": ins["global"]}

    pod = cluster.get("pod", "%s-server-0" % name, ns)
    if pod is None:
        return 500, "no pod for agent %r" % name
    _rebuild_pod_spec(pod.setdefault("spec", {}), {
        "ca_bundle": ca_bundle,
        "compaction": compaction,
        "config_content": config_content,
        "compaction_cm_name": name + COMP_SUFFIX if compaction else None,
        "credentials": credentials,
        "hosts": hosts,
        "image_pull_secrets": image_pull_secrets,
        "kubeadp_image": kubeadp_image,
        "extra_ports": extra_ports,
        "server_port": server_port,
        "orch_envs": orch_envs,
        "instructions": instructions,
        "session_pvc": session_pvc,
        "plugins": plugins,
    })

    # The compaction ConfigMap (created/updated on every reconcile).
    if compaction:
        put_configmap(cluster, ns, name + COMP_SUFFIX,
                      {COMP_FILE: _compaction_toml(compaction)})
    else:
        cluster.objects.pop(("configmap", ns, name + COMP_SUFFIX), None)
    return 200, "ok"


def reconcile_full(cluster, name, ns):
    """Simulate the controller reconciling a template-shaped Agent (the
    agent_controller Reconcile plus its per-feature builders) so the offline
    run reaches the same objects a real cluster would. Idempotent. Repeats:
    the pod (reconcile_agent_from_template), the worker ConfigMap
    (render_worker_config), the Service (build_agent_service), the preview
    Service (build_preview_service, present only while preview is set) and
    the supervisor config (render_orchestrator_config, present only while
    supervisor is set)."""
    code, msg = reconcile_agent_from_template(cluster, name, ns)
    if code != 200:
        return code, msg
    agent = cluster.get("agent", name, ns) or {}
    a_spec = agent.get("spec") or {}
    tmpl_name = (a_spec.get("templateRef") or {}).get("name")
    tmpl = cluster.get("agenttemplate", tmpl_name, ns) if tmpl_name else None
    t_spec = (tmpl or {}).get("spec") or {}
    render_worker_config(cluster, name, ns)
    build_agent_service(cluster, name, ns)
    orch = _effective_orchestrator(a_spec, t_spec)
    if orch.get("preview") is not None:
        build_preview_service(cluster, name, ns)
    else:
        cluster.objects.pop(("service", ns, name + PREVIEW_SUFFIX), None)
    if orch.get("supervisor") is not None:
        render_orchestrator_config(cluster, name, ns)
    else:
        cluster.objects.pop(("configmap", ns, name + ORCH_CONFIG_SUFFIX), None)
    return 200, "ok"
