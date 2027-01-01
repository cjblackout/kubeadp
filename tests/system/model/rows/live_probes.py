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

# The orchestrator's config file, mounted read-only into the agent pod.
_ORCH_CONFIG = "/etc/agent-orchestrate/config.json"


def _clu(world):
    return world.ctx.env.cluster


def _ns(world) -> str:
    return world.ctx.env.namespace


def _agent(world) -> str:
    return world.names.get("Agent", "")


def _job(world) -> str:
    return world.names.get("Job", "")


def _exec(world, sh: str) -> str:
    """Run ``sh`` in the agent's server pod; the empty answer on no pod or error."""
    try:
        pod, container = _clu(world).agent_server_pod(_agent(world) or _job(world), _ns(world))
    except Exception:  # noqa: BLE001 -- no pod is an empty answer, not a crash
        return ""
    try:
        out = _clu(world).exec_in_pod(pod, _ns(world), ["sh", "-c", sh], container=container)
    except Exception:  # noqa: BLE001
        return ""
    return (out or "").strip()


def _get(world, kind: str, name: str) -> dict:
    """A controller-made object by kind and name; ``{}`` when it is not there."""
    try:
        return _clu(world).get(kind.lower(), name, _ns(world)) or {}
    except Exception:  # noqa: BLE001
        return {}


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
    seen = _exec(world, "tr '\\0' '\\n' < /proc/1/environ 2>/dev/null "
                        "| grep '^%s=' | cut -d= -f2-; true" % var)
    return seen, _env_value(conv, value)


@c.probe("live_config_file")
def live_config_file(world, row, value):
    """A key in a config file mounted into the pod (the orchestrator's
    config.json); the file is read from inside the pod and parsed."""
    _pk, place, _conv = la.place_for(row.kind, row.path)
    key = place.split("#", 1)[1] if "#" in place else place
    raw = _exec(world, "cat %s 2>/dev/null; true" % _ORCH_CONFIG)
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
    seen = _exec(world, "test -e '%s' && echo present; true" % path)
    return seen, "present"


@c.probe("live_deployment")
def live_deployment(world, row, value):
    """A field of the agent's server Deployment the controller made; read from
    the Deployment object, not from the Agent that was written."""
    _pk, place, _conv = la.place_for(row.kind, row.path)
    name = _agent(world)
    dep = _get(world, "Deployment", "kubeadp-agent-%s" % name) or _get(world, "Deployment", name)
    seen = _walk((dep.get("spec") or {}).get("template", {}).get("spec", {}), place) \
        if place.startswith("containers") or place.startswith("initContainers") \
        or place.startswith("securityContext") or place.startswith("runtimeClassName") \
        else _walk(dep, place)
    return seen, value


@c.probe("live_configmap")
def live_configmap(world, row, value):
    """A field of a ConfigMap the controller made (the configRef of an Agent)."""
    _pk, place, _conv = la.place_for(row.kind, row.path)
    obj = world.get("Agent") if row.kind == "Agent" else {}
    ref = (obj.get("spec") or {}).get("configRef") or {}
    name = ref.get("name") if isinstance(ref, dict) else ref
    cm = _get(world, "ConfigMap", name) if name else {}
    seen = _walk(cm.get("data") or {}, str(value)) if cm else None
    return seen, value


@c.probe("live_secret")
def live_secret(world, row, value):
    """A field of a Secret the controller made (credentials, the hindsight key)."""
    _pk, place, _conv = la.place_for(row.kind, row.path)
    name = "kubeadp-creds-%s" % _agent(world)
    sec = _get(world, "Secret", name) or _get(world, "Secret", _agent(world))
    seen = (sec.get("data") or {}).get("token") if sec else None
    return seen, value


@c.probe("live_daemon_answer")
def live_daemon_answer(world, row, value):
    """A field of the agent daemon's REST answer (a Job's run model, an A2A
    policy rule): asked of the running daemon, not read from the object."""
    _pk, place, _conv = la.place_for(row.kind, row.path)
    seen = _exec(world, "command -v curl >/dev/null 2>&1 && "
                        "curl -s http://127.0.0.1:4096/healthz 2>/dev/null; true")
    return seen, value
