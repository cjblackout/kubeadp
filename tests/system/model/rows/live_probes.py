# Copyright Contributors to the kubeadp project
"""The probes of the live area: one per place the operator delivers a field to.

Each probe is registered with :func:`contract.probe` and is called by the
walker as ``probe(world, row, value)``.  It reads the value back from the
**delivered place** -- the running agent pod (an environment variable, a
mounted file, a directory) or an object the controller made (a Deployment, a
Secret, a ConfigMap, the agent daemon's answer) -- and returns ``(seen,
wanted)``: what the place shows and what the row expects it to show.  It never
reads the object that was written or :meth:`World.shown`; the API server stores
every valid value, so the stored value is not the proof.  The proof is the
effect: the new value arriving at the place the product carries it to.

Every probe **fails on ``runner/idle_product.py``** (a product that stores and
shows every value but delivers nothing): the delivered place is absent there, so
``seen`` is the empty answer and differs from ``wanted``.  That idle failure is
the planted-fault demonstration -- the operator wrote the field but dropped it
on the way, and the probe sees the drop.

The places come from :mod:`live_arrivals` (``place_for`` names the place and the
conversion of each field).  The exact object names and sub-paths are a first
pass derived from the arrival table and the operator's naming; the life-walker
confirms them as it first runs the rows against a cluster.
"""
from __future__ import annotations

import json
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))  # the model dir
sys.path.insert(0, str(Path(__file__).resolve().parent))  # this dir (live_arrivals)

import contract as c  # noqa: E402
import live_arrivals as la  # noqa: E402
import support  # noqa: E402

# The orchestrator's config file, mounted read-only into the agent pod.
_ORCH_CONFIG = "/etc/agent-orchestrate/config.json"

# The CA certificate the reference objects carry and the caBundle probe
# expects in the pod is support.CA_CERT: one shared, openssl-readable constant
# (not read from the ConfigMap), so a stub that delivers nothing cannot make
# the read-back match.


def _clu(world):
    return world.ctx.env.cluster


def _ns(world) -> str:
    return world.ctx.env.namespace


def _agent(world) -> str:
    return world.names.get("Agent", "")


def _job(world) -> str:
    return world.names.get("Job", "")


def _resolve_agent(world) -> str:
    ag = _agent(world)
    if ag:
        return ag
    jname = _job(world)
    if jname:
        job = _get(world, "Job", jname)
        ref = ((job.get("spec") or {}).get("agentRef") or {}).get("name") or ""
        if ref:
            return ref
    sname = world.names.get("AgentSession", "")
    if sname:
        sess = _get(world, "AgentSession", sname)
        ref = ((sess.get("spec") or {}).get("agentRef") or {}).get("name") or ""
        if ref:
            return ref
    return ""


def _exec(world, sh: str) -> str:
    """Run ``sh`` in the agent's server pod; the empty answer on no pod."""
    ag = _resolve_agent(world)
    if not ag:
        return ""
    pod, container = _clu(world).agent_server_pod(ag, _ns(world))
    if not pod:
        return ""
    return (_clu(world).exec_in_pod(pod, _ns(world), ["sh", "-c", sh], container=container) or "").strip()


def _get(world, kind: str, name: str) -> dict:
    """A controller-made object by kind and name; ``{}`` when it is not there."""
    return _clu(world).get(kind.lower(), name, _ns(world)) or {}


def _env_value(conv, value):
    """The value as the operator converts it into the environment variable.

    A first pass over the conversions :mod:`live_arrivals` names; the rest keep
    the raw value until the life-walker confirms them on a cluster.
    """
    if conv == "0.0.0.0:<port>":
        return "0.0.0.0:%s" % value
    if conv in ("comma-joined", "csv", "roPaths"):
        if isinstance(value, (list, tuple)):
            return ",".join(str(x) for x in value)
        return str(value)
    if conv in ("strconv(bool)", "true/false"):
        return "true" if value else "false"
    return value


def _walk(node, path: str):
    """Follow ``path`` (``a.b`` and ``a[0].b``) into ``node``; None when absent."""
    for part in path.replace("[", ".").replace("]", "").split("."):
        if not part:
            continue
        if isinstance(node, list):
            try:
                node = node[int(part)]
            except (ValueError, IndexError):
                return None
        elif isinstance(node, dict):
            node = node.get(part)
        else:
            return None
        if node is None:
            return None
    return node


# --- the probes, one per place kind ----------------------------------------

@c.probe("live_env")
def live_env(world, row, value):
    """An environment variable of the running agent pod (the effective value the
    process starts with), read from inside its pod -- not from the object."""
    _pk, var, conv = la.place_for(row.kind, row.path)
    var = var or row.path.split(".")[-1]
    raw = _exec(world, "tr '\\0' '\\n' < /proc/1/environ")
    seen = ""
    for line in raw.splitlines():
        if line.startswith(var + "="):
            seen = line.split("=", 1)[1]
            break
    return seen, _env_value(conv, value)


@c.probe("live_config_file")
def live_config_file(world, row, value):
    """A key in a config file mounted into the pod (the orchestrator's
    config.json), or for Job.spec.compaction the worker daemon's job record
    (job_direct_submit.go:248-249 -> jobs.go:140 compact_before_retry)."""
    if row.kind == "Job" and "compaction" in row.path:
        job = _get(world, "Job", _job(world))
        jid = ((job.get("status") or {}).get("jobId")) or ""
        if jid:
            raw = _exec(
                world,
                'TOK=""; [ -r "$KUBEADP_API_TOKEN_FILE" ] && TOK="$(cat "$KUBEADP_API_TOKEN_FILE")"; '
                'curl -sf -H "Authorization: Bearer $TOK" '
                '"http://127.0.0.1:${AGENT_RUN_API_LISTEN##*:}/api/v1/jobs/%s"' % jid,
            )
            if raw:
                try:
                    data = json.loads(raw)
                except (ValueError, TypeError):
                    data = {}
                jobj = (data.get("data") or {}).get("job") or data.get("job") or data
                got = jobj.get("compact_before_retry")
                if got is not None:
                    if row.path.endswith("beforeRetry"):
                        return bool(got), bool(value)
                    return {"beforeRetry": bool(got)}, value
        return None, value
    _pk, place, _conv = la.place_for(row.kind, row.path)
    key = place.split("#", 1)[1] if "#" in place else place
    raw = _exec(world, "test -r %s && cat %s || echo not-present" % (_ORCH_CONFIG, _ORCH_CONFIG))
    seen = None
    if raw:
        try:
            seen = _walk(json.loads(raw), key)
        except (ValueError, TypeError):
            seen = None
    return seen, value


@c.probe("live_mount")
def live_mount(world, row, value):
    """A file or directory present in the pod (a delivered context, repo, skill
    or plugin): its presence is checked inside the pod."""
    _pk, place, _conv = la.place_for(row.kind, row.path)
    # a first pass: the delivered path is the place name where it is an absolute
    # path, else its first absolute component; the life-walker pins the rest.
    path = place if place.startswith("/") else ("/" + str(value).lstrip("/"))
    seen = _exec(world, "test -e '%s' && echo present || echo absent" % path)
    return seen, "present"


def _server_deployment(world):
    """Return the Agent's server Deployment (<agent>-server,
    internal/controller/server_builder.go:29,379-381,1292)."""
    name = _resolve_agent(world)
    if not name:
        return {}
    return _get(world, "Deployment", "%s-server" % name) or _get(world, "Deployment", name)


@c.probe("live_deployment")
def live_deployment(world, row, value):
    """A field of the agent's server Deployment the controller made; read from
    the Deployment object (<agent>-server, server_builder.go:380), not from
    the Agent that was written."""
    _pk, place, _conv = la.place_for(row.kind, row.path)
    dep = _server_deployment(world)
    if place.startswith("metadata."):
        seen = _walk((dep.get("spec") or {}).get("template", {}).get("metadata", {}),
                     place[len("metadata."):])
    elif (place.startswith("containers") or place.startswith("initContainers")
          or place.startswith("securityContext") or place.startswith("runtimeClassName")
          or place.startswith("affinity") or place.startswith("tolerations")
          or place.startswith("nodeSelector") or place.startswith("volumes")
          or place.startswith("imagePullSecrets") or place.startswith("serviceAccountName")):
        seen = _walk((dep.get("spec") or {}).get("template", {}).get("spec", {}), place)
    else:
        seen = _walk(dep, place)
    return seen, value


@c.probe("live_configmap")
def live_configmap(world, row, value):
    """A field of a ConfigMap the controller reads/creates (configRef of an
    Agent or instructions of a Project/Agent/Job/Session)."""
    _pk, place, _conv = la.place_for(row.kind, row.path)
    obj = _get(world, row.kind, world.names.get(row.kind, "")) if world.names.get(row.kind) else {}
    spec = obj.get("spec") or {}
    if "instructions" in row.path:
        ref = spec.get("instructions") or {}
        if isinstance(ref, dict) and isinstance(ref.get("global"), dict):
            ref = ref.get("global") or {}
    else:
        ref = spec.get("configRef") or {}
        if isinstance(ref, dict) and isinstance(ref.get("configMapRef"), dict):
            ref = ref.get("configMapRef") or {}
    name = ref.get("name") if isinstance(ref, dict) else ref
    cm = _get(world, "ConfigMap", name) if name else {}
    key = ref.get("key") if isinstance(ref, dict) else ""
    seen = (cm.get("data") or {}).get(key) if (cm and key) else (_walk(cm.get("data") or {}, str(value)) if cm else None)
    return seen, value


@c.probe("live_secret")
def live_secret(world, row, value):
    """A field of a Secret the controller made (credentials, the hindsight key)."""
    _pk, place, _conv = la.place_for(row.kind, row.path)
    name = "kubeadp-creds-%s" % _agent(world)
    sec = _get(world, "Secret", name) or _get(world, "Secret", _agent(world))
    seen = (sec.get("data") or {}).get("token") if sec else None
    return seen, value


def _invocations_models(world, modes) -> list:
    """Read the models the mock engine actually launched with from
    $HOME/.kubeadp-mock/invocations.jsonl (never from REST spec read-back)."""
    raw = _exec(world, 'tail -n 120 "$HOME/.kubeadp-mock/invocations.jsonl" 2>&-')
    out = []
    for line in (raw or "").splitlines():
        line = line.strip()
        if not line:
            continue
        try:
            rec = json.loads(line)
        except (ValueError, TypeError):
            continue
        if rec.get("mode") not in modes:
            continue
        m = rec.get("model")
        if not m:
            argv = rec.get("argv") or []
            for i, a in enumerate(argv):
                if a in ("--model", "-m") and i + 1 < len(argv):
                    m = argv[i + 1]
                    break
        if m:
            out.append(str(m))
    return out


@c.probe("live_daemon_answer")
def live_daemon_answer(world, row, value):
    """Read a field where it actually acts (engine invocations, compiled A2A
    policy bundle, or Team A2AReady status condition) -- never from a REST
    response that merely repeats spec."""
    _pk, place, _conv = la.place_for(row.kind, row.path)
    rest = world.ctx.env.rest
    ns = _ns(world)
    if row.kind == "AgentSession" and row.path.endswith("model"):
        models = _invocations_models(world, ("session", "serve"))
        want = str(value)
        return (want if want in models else (models[-1] if models else "")), want
    if row.kind in ("Job", "CronJob") and row.path.endswith("model"):
        models = _invocations_models(world, ("job", "resume"))
        want = str(value)
        return (want if want in models else (models[-1] if models else "")), want
    if row.kind == "Team" and row.path.endswith("a2a.enabled"):
        obj = _get(world, "Team", world.names.get("Team", ""))
        for cond in ((obj.get("status") or {}).get("conditions") or []):
            if cond.get("type") == "A2AReady":
                return (cond.get("status") == "True"), bool(value)
        return None, bool(value)
    if row.kind == "A2APolicy":
        pol = world.names.get("A2APolicy", "")
        code, body = rest.get_json("/api/v1/a2a/v1/policy")
        if code != 200 or not isinstance(body, dict):
            return None, value
        rules = body.get("rules") or []
        names = [r.get("name", "") for r in rules if isinstance(r, dict)]
        want = list(value) if isinstance(value, (list, tuple)) else [value]
        want_names = [str(x.get("name", "")) for x in want if isinstance(x, dict) and x.get("name")]
        if want_names and pol:
            found = [w for w in want_names if any(n == "%s/%s/%s" % (ns, pol, w) or n == w for n in names)]
            return found, want_names
        return rules, value
    if row.kind == "Job" and "actionRequests" in row.path:
        job = _get(world, "Job", _job(world))
        actions = (job.get("status") or {}).get("actions") or []
        req = value[0] if isinstance(value, list) and value and isinstance(value[0], dict) else {}
        req_id = req.get("id")
        if req_id and actions:
            hit = next((a for a in actions if isinstance(a, dict) and a.get("id") == req_id), None)
            if hit is not None:
                leaf = row.path.split(".")[-1]
                if leaf in ("id", "type", "by"):
                    return hit.get(leaf), req.get(leaf)
                return {k: hit.get(k) for k in ("id", "type", "by") if k in req}, {k: req.get(k) for k in ("id", "type", "by") if k in req}
        return actions, value
    seen = _exec(world, 'TOK=""; [ -r "$KUBEADP_API_TOKEN_FILE" ] && TOK="$(cat "$KUBEADP_API_TOKEN_FILE")"; '
                        'curl -sf -H "Authorization: Bearer $TOK" '
                        '"http://127.0.0.1:${AGENT_RUN_API_LISTEN##*:}/healthz"')
    return seen, value


def _container_env(dep: dict, container_name: str, env_name: str) -> str:
    """The value of an environment variable of a named init container of a
    Deployment; the empty answer when either is absent."""
    spec = ((dep.get("spec") or {}).get("template", {}).get("spec")) or {}
    for c in spec.get("initContainers", []) or []:
        if c.get("name") == container_name:
            for e in c.get("env", []) or []:
                if e.get("name") == env_name:
                    return e.get("value", "")
    return ""


@c.probe("live_ca_bundle")
def live_ca_bundle(world, row, value):
    """The caBundle: the operator projects the referenced certificate into the
    pod and points CUSTOM_CA_CERT_PATH at it. The file is read from inside the
    pod and compared to the known certificate the reference object carries --
    never to the ConfigMap (empty on a product that delivers nothing)."""
    seen = _exec(world, "test -r \"${CUSTOM_CA_CERT_PATH}\" && cat \"${CUSTOM_CA_CERT_PATH}\" "
                        "|| echo not-present")
    return seen, support.CA_CERT


@c.probe("live_add_dir")
def live_add_dir(world, row, value):
    """The addDirs of a run: each is granted to the sandbox and passed to the
    engine as --add-dir. Read from the persisted mock invocation log argv
    (never from ps, since the engine exits before the probe runs after
    _wait_job_terminal)."""
    dirs = list(value) if isinstance(value, (list, tuple)) else [str(value)]
    raw = _exec(world, 'tail -n 120 "$HOME/.kubeadp-mock/invocations.jsonl" 2>&-')
    present = []
    for line in (raw or "").splitlines():
        try:
            rec = json.loads(line)
        except (ValueError, TypeError):
            continue
        argv = rec.get("argv") or []
        for i, a in enumerate(argv):
            if a == "--add-dir" and i + 1 < len(argv):
                d = argv[i + 1]
                if d in dirs and d not in present:
                    present.append(d)
    return (",".join(present) if present else ""), (",".join(str(d) for d in dirs))


@c.probe("live_binding")
def live_binding(world, row, value):
    """A RoleBinding the controller created for spec.access.roles; read from
    the RoleBinding object itself, never from the Agent/Job/Session CR.
    Compares matching (kind, name) shapes when value is a list of role refs."""
    name = _agent(world) or _job(world) or world.names.get("AgentSession", "")
    rb = _get(world, "RoleBinding", name) or _get(world, "RoleBinding", "kubeadp-agent-%s" % name)
    if not rb:
        return None, value
    ref = rb.get("roleRef") or {}
    if isinstance(value, list) and value and isinstance(value[0], dict):
        want = [(r.get("kind"), r.get("name")) for r in value if isinstance(r, dict)]
        got = [(ref.get("kind"), ref.get("name"))] if ref else []
        return got, want
    return ref, value


@c.probe("live_externalsecret")
def live_externalsecret(world, row, value):
    """An ExternalSecret the controller created for spec.externalSecrets
    (project_external.go:34); read from the ExternalSecret object itself.
    Compares matching rendered spec fields when value is a list of entries."""
    proj = world.names.get("Project", "")
    entry = value[0] if isinstance(value, list) and value and isinstance(value[0], dict) else {}
    ename = entry.get("name", "")
    es = _get(world, "ExternalSecret", "%s-%s" % (proj, ename)) if (proj and ename) else {}
    if not es and proj:
        es = _get(world, "ExternalSecret", proj)
    if not es:
        return None, value
    spec = es.get("spec") or {}
    if entry:
        leaf = row.path.split(".")[-1]
        if leaf in ("key", "property", "version") and ".data[]." in row.path:
            d0 = ((spec.get("data") or [{}])[0]).get("remoteRef") or {}
            w0 = ((entry.get("data") or [{}])[0])
            return d0.get(leaf), w0.get(leaf)
        if ".dataFrom" in row.path:
            got_keys = [((d.get("extract") or {}).get("key")) for d in (spec.get("dataFrom") or []) if isinstance(d, dict)]
            want_keys = [d.get("key") for d in (entry.get("dataFrom") or []) if isinstance(d, dict)]
            return got_keys, want_keys
        sref = spec.get("secretStoreRef") or {}
        wref = entry.get("storeRef") or {}
        return sref.get("name"), wref.get("name")
    return spec, value


@c.probe("live_mcp")
def live_mcp(world, row, value):
    """The mcpServers of a project/run: their packages reach the agent as the
    PLUGIN_PACKAGES variable of the plugin-init container
    (internal/controller/pod_builder.go:608)."""
    items = list(value) if isinstance(value, (list, tuple)) else [value]
    pkgs = [str(it.get("package")) for it in items
            if isinstance(it, dict) and it.get("package")]
    dep = _server_deployment(world)
    raw = _container_env(dep, "plugin-init", "PLUGIN_PACKAGES")
    try:
        seen_pkgs = json.loads(raw) if raw else []
    except (ValueError, TypeError):
        seen_pkgs = []
    seen = [p for p in pkgs if p in seen_pkgs]
    return (",".join(seen) if seen else ""), (",".join(pkgs))
