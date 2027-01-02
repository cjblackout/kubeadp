# Copyright Contributors to the kubeadp project
"""Shared helpers of the sessions rows: the status/pod/daemon readers,
the in-pod source snippets and the fixture accessors. Used by the rows,
probes, fixtures and scenarios files of the area; registers nothing.
"""

from __future__ import annotations

import base64
import json
import re
import shlex
import time
from datetime import datetime, timedelta, timezone

import contract as c
from lib.wait import poll_until
from rows.shared import snapshot as _snapshot, within as _within  # the shared poll helper

_TUNING = (
    ("readinessPollSecs", (30, 45)),
    ("hangTimeoutSecs", (300, 420)),
    ("killGraceSecs", (10, 20)),
    ("maxCrashes", (3, 5)),
    ("crashWindowSecs", (300, 420)),
    ("failedCooldownSecs", (60, 120)),
)


# The one fixed self-signed CA the caBundle references carry: the value the
# reference ConfigMap holds and the live_ca_bundle probe expects in the pod.
# A fixed constant (not read from the ConfigMap), openssl-readable, so a stub
# that delivers nothing cannot make the read-back match. Shared by the live
# probes and the live sweep instead of each carrying its own copy.
CA_CERT = """-----BEGIN CERTIFICATE-----
MIIDRTCCAi2gAwIBAgIUA4+XzpidaNuX6+YtX5OU6MMjkp8wDQYJKoZIhvcNAQEL
BQAwMjEYMBYGA1UEAwwPa3ViZWFkcC10ZXN0LWNhMRYwFAYDVQQKDA1rdWJlYWRw
LXRlc3RzMB4XDTI3MDEwMTEyNDUxMVoXDTM2MTIyOTEyNDUxMVowMjEYMBYGA1UE
AwwPa3ViZWFkcC10ZXN0LWNhMRYwFAYDVQQKDA1rdWJlYWRwLXRlc3RzMIIBIjAN
BgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAwF4Xl7/j1ApvuWHbZOiI3njjr7TH
7frSxtCaV+8G2qAW/UfYSwWZLuTWMdq7Z5QKDGQUqV1EEM13nPU10GERZuBIU22C
lSjj8LNhvkf9zMuV69nqePpCo3P0a0HzXyLa+xkNK/A2vJ8r8q68rQ3Z901tKLth
GjYyvT7UDM3S+/dfNR4rK0bNkBTlAUuDj2mP9xtF+VDSGiSc4BAuZLg0fr2+op99
DGNPHFMPLeYXZKmcIvndRbJDkZyn/sfZdNTZ/VxNMsxBCy6qIWEKlfTfvCFcO2hX
YE9DTiR6enjwMJiNCfUQCN+Nx/aDkhBj/jHh5/tn8m1gHMs8A1ZiFAogFQIDAQAB
o1MwUTAdBgNVHQ4EFgQUQQA181ickSrSblECWnq5BENXdAgwHwYDVR0jBBgwFoAU
QQA181ickSrSblECWnq5BENXdAgwDwYDVR0TAQH/BAUwAwEB/zANBgkqhkiG9w0B
AQsFAAOCAQEAfo22yUnaBeKUfc9Ff9199h2PH7I76yGfm5DzgQL5AxEjLRdRK1cn
whbk0zryQ0sT/VyeeGsAMYLB1tbGnBdMvpOiayrC9na5zw8/OIXoioVZ2i8/q1zH
xXgHwlb3NmJIPVIkbG2j+0fbX+1AObo2e2d8DW24liwx2AhwK5KbrB/6SWinFpd2
yihesXr8XIBLXUmpLDKNqed9shrdl4rzqmMj0nae/fLaYUCb2RwhVMzZvghRvgoy
xqRJFFkJ38E5rXDd4wOiuqp/w9pveEnW+ibXfmRmEpYe7iCedT27Fw2SFvpZUUpo
DYU5W/cJyP7Y0TKO6os7VyJsYtog7xdUWA==
-----END CERTIFICATE-----"""


# Read one daemon session (its applied configuration among the fields) from
# inside the agent's server container: the bearer token never leaves the pod.
# The container has sh and node but no python3 (longrun.py hits the same
# wall), so the in-pod readers are sh -c lines around node -e scripts. The
# session name is filled with a token replace (the source carries % signs).

_SESSION_GET_SRC = (
    "node -e '"
    "const http=require(\"http\"),fs=require(\"fs\");"
    "const port=(process.env.AGENT_RUN_API_LISTEN||\"\").split(\":\").pop();"
    "const req=http.get({host:\"127.0.0.1\",port:port,"
    "path:\"/api/v1/sessions/@NAME@\","
    "headers:{Authorization:\"Bearer \"+fs.readFileSync("
    "\"/etc/kubeadp/api-token\",\"utf8\").trim()},timeout:1e4},"
    "r=>{let d=\"\";r.on(\"data\",c=>d+=c);"
    "r.on(\"end\",()=>process.stdout.write(d))});"
    "req.on(\"error\",()=>process.exit(1));"
    "req.on(\"timeout\",()=>{req.destroy();process.exit(1)});'")

def _status(world) -> dict:
    return world.get("AgentSession").get("status") or {}

def _cond(world, ctype: str) -> dict:
    for cond in _status(world).get("conditions") or []:
        if cond.get("type") == ctype:
            return cond
    return {}

def _agent_pod(world) -> tuple:
    return world.ctx.env.cluster.agent_server_pod(world.names["Agent"],
                                                  world.ctx.env.namespace)

def _daemon_session(world) -> dict:
    """The session entry the daemon reports over its own API: the
    configuration it actually runs the session with (config_hash) and the
    live session fields beside it."""
    pod, container = _agent_pod(world)
    name = world.names["AgentSession"]
    out = world.ctx.env.cluster.exec_in_pod(
        pod, world.ctx.env.namespace,
        ["sh", "-c",
         _SESSION_GET_SRC.replace("@NAME@", world.names["AgentSession"])],
        container)
    try:
        return json.loads(out or "{}") or {}
    except ValueError:
        return {}

def _daemon_config_hash(world) -> str:
    return _daemon_session(world).get("config_hash") or ""

def _engine_model_seen(world, want) -> bool:
    """The mock engine's invocation log carries a session/serve launch with
    the wanted model ($HOME/.kubeadp-mock/invocations.jsonl in the agent's
    server container; the mock logs argv per launch, and the opencode serve
    logs the model it read from OPENCODE_CONFIG_CONTENT)."""
    pod, container = _agent_pod(world)
    out = world.ctx.env.cluster.exec_in_pod(
        pod, world.ctx.env.namespace,
        ["sh", "-c",
         'tail -n 40 "$HOME/.kubeadp-mock/invocations.jsonl" 2>/dev/null;'
         " true"], container)
    for line in reversed([l for l in (out or "").splitlines() if l.strip()]):
        try:
            rec = json.loads(line)
        except ValueError:
            continue
        if rec.get("mode") not in ("session", "serve"):
            continue
        if (world.settings or {}).get("engine") == "opencode":
            return rec.get("model") == want
        return want in (rec.get("argv") or [])
    return False


def _session_procs(world):
    """The /proc entries in the agent's server container whose cwd sits in
    the session workdir (an engine process of this session); None when the
    workdir is unknown -- an empty list must not read as 'no process left',
    an unknown workdir fails the proof."""
    workdir = world.notes.get("workdir")
    if not workdir:
        return None
    pod, container = _agent_pod(world)
    out = world.ctx.env.cluster.exec_in_pod(
        pod, world.ctx.env.namespace,
        ["sh", "-c",
         'for p in /proc/[0-9]*/cwd; do readlink "$p" 2>/dev/null; done;'
         " true"], container)
    return [l for l in (out or "").splitlines() if workdir in l]

def _ensure_secret(world, name, string_data):
    world.ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "Secret",
        "metadata": {"name": name, "namespace": world.ctx.env.namespace},
        "stringData": string_data})

def _ensure_configmap(world, name, data):
    world.ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": name, "namespace": world.ctx.env.namespace},
        "data": data})

def _in_cluster(world) -> bool:
    """True when the fixture may touch the cluster (a real walk); offline the
    fixture only computes values from world.notes."""
    return getattr(world.ctx.env, "mode", "real") == "real"

def _repo_leaf(url) -> str:
    """The bare repository name of any URL or 'org/name' marker value."""
    return str(url).rstrip("/").rsplit("/", 1)[-1].removesuffix(".git")

def _repo_url(world, value):
    """One repo value of this world: the URL at the in-cluster Git server
    (the seeded org is 'mock', gitea.py _ORG; j557 clones
    <base>/mock/<repo>.git)."""
    base = world.notes["gitea.base"]
    if isinstance(value, str):
        return "%s/mock/%s.git" % (base, _repo_leaf(value))
    out = dict(value)
    if "url" in out:
        out["url"] = "%s/mock/%s.git" % (base, _repo_leaf(out["url"]))
    return out

def _use_gitea(world):
    """The Git server of this world: ensures it and its credential Secrets on
    the cluster, seeds the offline base into world.notes, and returns None
    either way (the base lands in world.notes["gitea.base"])."""
    if _in_cluster(world):
        from gitea import ensure_git_secret, ensure_gitea

        base, creds = ensure_gitea()
        ensure_git_secret(world.ctx.env.namespace, "cov-git-cred-a", creds)
        ensure_git_secret(world.ctx.env.namespace, "cov-git-cred-b", creds)
        world.notes["gitea.base"] = base
        world.notes["gitea.creds"] = creds
    else:
        world.notes.setdefault("gitea.base", "http://gitea.fake.svc:3000")



# --- in-pod readers for the batch-3 probes --------------------------------------

def _workdir(world) -> str:
    return world.notes.get("workdir") or (_status(world).get("workDir") or "")

def _pod_read(world, expr) -> str:
    pod, container = _agent_pod(world)
    return world.ctx.env.cluster.exec_in_pod(
        pod, world.ctx.env.namespace, ["sh", "-c", expr], container) or ""

def _creds_dirs_expr(session) -> str:
    """Shell snippet resolving the daemon's per-session credential directory
    (the access root is /run/kubeadp-agent, with a documented override)."""
    return ("d=$(find /run/kubeadp-agent /tmp -maxdepth 6 -type d "
            "-path '*sessions/%s/creds' 2>/dev/null | head -1)" % session)

def _engine_pid(world) -> str:
    return str(_daemon_session(world).get("pid") or "")

def _single_value_seen(world, row, value):
    """The single value where the product shows it beside the moving hash;
    None when this engine shows it nowhere (the hash is the whole proof):
    - sessionId: the operator derives status.sessionId from the spec value,
      lowercased (SessionID, orchestrator.go);
    - remoteName: the daemon session answer carries remote_control.name,
      which starts as the configured name (ClaudeRemoteControlObserver) --
      Claude Code honours the configured name, Antigravity makes its own,
      OpenCode has no remote control;
    - sandbox: the antigravity launcher takes --sandbox in its argv
      (runner.rs); the other engines wrap the process, their recorded argv
      is the one behind the wrapper."""
    leaf = row.path.split(".")[-1]
    engine = (world.settings or {}).get("engine")
    if leaf == "sessionId":
        want = (value or "").lower()
        try:
            poll_until(lambda: _status(world).get("sessionId") == want,
                       timeout=120, interval=2, desc="status.sessionId")
        except TimeoutError:
            pass
        return _status(world).get("sessionId") == want
    if leaf == "remoteName":
        if engine != "claude-code":
            return None
        try:
            poll_until(lambda: (_daemon_session(world)
                                .get("remote_control") or {}).get("name") == value,
                       timeout=120, interval=2, desc="the remote control name")
        except TimeoutError:
            pass
        return ((_daemon_session(world).get("remote_control") or {})
                .get("name")) == value
    if leaf == "sandbox":
        if engine != "antigravity":
            return None
        return _launch_flag_seen(world, "--sandbox") == bool(value)
    return None

def _launch_flag_seen(world, flag) -> bool:
    """The latest session/serve launch in the mock engine's invocation log
    carries the flag in its argv."""
    pod, container = _agent_pod(world)
    out = world.ctx.env.cluster.exec_in_pod(
        pod, world.ctx.env.namespace,
        ["sh", "-c",
         'tail -n 40 "$HOME/.kubeadp-mock/invocations.jsonl" 2>/dev/null;'
         " true"], container)
    for line in reversed([l for l in (out or "").splitlines() if l.strip()]):
        try:
            rec = json.loads(line)
        except ValueError:
            continue
        if rec.get("mode") not in ("session", "serve"):
            continue
        return flag in (rec.get("argv") or [])
    return False

def _agent_pod_uids(world) -> list:
    pods = world.ctx.env.cluster.list_labeled(
        "pod", world.ctx.env.namespace, "kubeadp.io/agent", world.names["Agent"])
    return sorted(((p.get("metadata") or {}).get("uid") or "") for p in pods)



# --- probes (batch 3) -----------------------------------------------------------

def _entry_for(status_entries, name):
    for entry in status_entries or []:
        if entry.get("name") == name:
            return entry
    return {}

def _mcp_entries(world):
    """The MCP server entries in the engine's own configuration format:
    opencode reads them from OPENCODE_CONFIG_CONTENT of the engine process,
    claude-code from the --mcp-config file of the launch, antigravity from
    its session HOME's .gemini/config/mcp_config.json. {} when this engine
    shows none of it yet."""
    engine = (world.settings or {}).get("engine")
    if engine == "opencode":
        pid = _engine_pid(world)
        if not pid:
            return {}
        raw = _pod_read(world, "tr '\\0' '\\n' < /proc/%s/environ "
                              "2>/dev/null | grep '^OPENCODE_CONFIG_CONTENT=' "
                              "| cut -d= -f2-; true" % pid)
        try:
            doc = json.loads(raw)
        except ValueError:
            return {}
        out = {}
        for name, entry in (doc.get("mcp") or {}).items():
            out[name] = {"command": entry.get("command") or [],
                         "environment": entry.get("environment") or {}}
        return out
    if engine == "claude-code":
        path = ""
        pod, container = _agent_pod(world)
        out = world.ctx.env.cluster.exec_in_pod(
            pod, world.ctx.env.namespace,
            ["sh", "-c",
             'tail -n 40 "$HOME/.kubeadp-mock/invocations.jsonl" 2>/dev/null;'
             " true"], container)
        for line in reversed([l for l in (out or "").splitlines() if l.strip()]):
            try:
                rec = json.loads(line)
            except ValueError:
                continue
            if rec.get("mode") not in ("session", "serve"):
                continue
            argv = rec.get("argv") or []
            if "--mcp-config" in argv:
                path = argv[argv.index("--mcp-config") + 1]
            break
        if not path:
            return {}
        raw = _pod_read(world, "cat %s 2>/dev/null; true" % path)
        try:
            doc = json.loads(raw)
        except ValueError:
            return {}
        return {name: {"command": (entry or {}).get("command") or [],
                       "environment": (entry or {}).get("environment") or {}}
                for name, entry in (doc.get("mcpServers") or {}).items()}
    return {}


def _mcp_entries_for(world, agent, name) -> dict:
    """The MCP servers of ONE named session, as the engine of this session
    itself shows its configuration (the daemon entry carries none):
    - opencode: the OPENCODE_CONFIG_CONTENT of the engine process, whose
      'mcp' map holds {name: {command, environment}};
    - claude-code: the --mcp-config file of the launch, whose 'mcpServers'
      holds {name: {command, args, env}};
    - antigravity: the .gemini/config/mcp_config.json of the engine home,
      whose 'mcpServers' holds {name: {command, args, env}}.
    {} when the engine shows none of it yet."""
    engine = (world.settings or {}).get("engine")
    if engine == "opencode":
        pid = _daemon_named(world, agent, name).get("pid")
        if not pid:
            return {}
        raw = _exec_in(world, agent,
                       ["sh", "-c",
                        "tr '\\0' '\\n' < /proc/%s/environ 2>&- |"
                        " grep '^OPENCODE_CONFIG_CONTENT=' | cut -d= -f2-" % pid])
        try:
            doc = json.loads(raw)
        except ValueError:
            return {}
        return {n: {"command": (e or {}).get("command") or []}
                for n, e in (doc.get("mcp") or {}).items()}
    if engine == "claude-code":
        path = ""
        pod, container = _pod_of(world, agent)
        out = world.ctx.env.cluster.exec_in_pod(
            pod, world.ctx.env.namespace,
            ["sh", "-c",
             'tail -n 40 "$HOME/.kubeadp-mock/invocations.jsonl" 2>&-'],
            container)
        for line in reversed([l for l in (out or "").splitlines() if l.strip()]):
            try:
                rec = json.loads(line)
            except ValueError:
                continue
            if rec.get("mode") not in ("session", "serve"):
                continue
            argv = rec.get("argv") or []
            if "--mcp-config" in argv:
                path = argv[argv.index("--mcp-config") + 1]
            break
        if not path:
            return {}
        raw = _exec_in(world, agent, ["sh", "-c", "cat '%s' 2>&-" % path])
        try:
            doc = json.loads(raw)
        except ValueError:
            return {}
        return {n: {"command": (e or {}).get("command") or []}
                for n, e in (doc.get("mcpServers") or {}).items()}
    if engine == "antigravity":
        home = _engine_home(world, agent, name)
        if not home:
            return {}
        raw = _exec_in(world, agent,
                       ["sh", "-c",
                        "cat '%s/.gemini/config/mcp_config.json' 2>&-" % home])
        try:
            doc = json.loads(raw)
        except ValueError:
            return {}
        return {n: {"command": (e or {}).get("command") or []}
                for n, e in (doc.get("mcpServers") or {}).items()}
    return {}

def _access_binding(world, kind=None, name_has=None, reason_has=None):
    for b in ((_status(world).get("access") or {}).get("bindings") or []):
        if kind and b.get("kind") != kind:
            continue
        if name_has and name_has not in (b.get("name") or ""):
            continue
        if reason_has and reason_has not in (b.get("reason") or ""):
            continue
        return b
    return {}



# --- scenarios -----------------------------------------------------------------

# The session list of a daemon, read from inside its server container (the
# bearer token never leaves the pod).

_SESSION_LIST_SRC = (
    "node -e '"
    "const http=require(\"http\"),fs=require(\"fs\");"
    "const port=(process.env.AGENT_RUN_API_LISTEN||\"\").split(\":\").pop();"
    "const req=http.get({host:\"127.0.0.1\",port:port,"
    "path:\"/api/v1/sessions\","
    "headers:{Authorization:\"Bearer \"+fs.readFileSync("
    "\"/etc/kubeadp/api-token\",\"utf8\").trim()},timeout:1e4},"
    "r=>{let d=\"\";r.on(\"data\",c=>d+=c);r.on(\"end\",()=>{"
    "try{const x=JSON.parse(d);"
    "const items=Array.isArray(x)?x:(x.sessions||[]);"
    "process.stdout.write(JSON.stringify("
    "items.filter(e=>e&&e.name).map(e=>e.name)))}"
    "catch(e){process.exit(1)}})});"
    "req.on(\"error\",()=>process.exit(1));"
    "req.on(\"timeout\",()=>{req.destroy();process.exit(1)});'")

def _stays(fn, timeout, interval=2.0, world=None) -> bool:
    """True while fn() holds for the WHOLE window (a quiet leg: the first
    poll that violates it ends the proof as False)."""
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if not fn():
            if world is not None:
                world.ctx.wait_diag = _snapshot(world)
            return False
        time.sleep(min(interval, max(0.0, deadline - time.monotonic())))
    return True

def _open_ws(connect_fn):
    """The websocket, or None when the upgrade is refused - the caller
    asserts, so a missing transport is a failed proof, not an error."""
    try:
        return connect_fn()
    except Exception:
        return None


def _ws_connect_retry(connect_fn, timeout_s=120.0):
    """A websocket handshake retried while the server answers its
    documented, retryable 503 (the agent not ready yet, or the daemon's
    engine still warming up: share_handler.go errShareWaiting, sessions.rs
    not_ready); any other refused handshake is raised at once. The one
    helper for every terminal and share connection of the rows."""
    from ws import WsError
    deadline = time.monotonic() + timeout_s
    while True:
        try:
            return connect_fn()
        except WsError as e:
            if "503" not in str(e) or time.monotonic() >= deadline:
                raise
            time.sleep(2.0)


def _rest_get_retry(rest, path, timeout_s=120.0):
    """A REST GET retried while the server answers the documented
    retryable 503 (errShareWaiting); returns (code, body) for every other
    answer, a 503 after the deadline included."""
    deadline = time.monotonic() + timeout_s
    code, body = rest.get_json(path)
    while code == 503 and time.monotonic() < deadline:
        time.sleep(2.0)
        code, body = rest.get_json(path)
    return code, body



# --- session scenario helpers --------------------------------------------------
#
# The scenario functions below prove the session lines of model/scenario_lines.py
# that the journeys do not carry. Each is self-contained like the cascade
# above: it provisions its own agent (the engine is a dimension), runs its
# sessions over REST and sweeps everything it created.

def _log_events(text) -> list:
    out = []
    for line in (text or "").splitlines():
        if not line.strip():
            continue
        try:
            out.append(json.loads(line).get("event"))
        except (ValueError, AttributeError):
            out.append(None)
    return out

def _pod_of(world, agent) -> tuple:
    return world.ctx.env.cluster.agent_server_pod(agent, world.ctx.env.namespace)

def _exec_in(world, agent, cmd) -> str:
    pod, container = _pod_of(world, agent)
    return world.ctx.env.cluster.exec_in_pod(
        pod, world.ctx.env.namespace, cmd, container) or ""

def _daemon_named(world, agent, name) -> dict:
    """The daemon entry of any session of the given agent (the bearer token
    never leaves the pod)."""
    out = _exec_in(world, agent,
                   ["sh", "-c",
                    _SESSION_GET_SRC.replace("@NAME@", name)])
    try:
        return json.loads(out or "{}") or {}
    except ValueError:
        return {}

def _obj_named(world, name) -> dict:
    return world.ctx.env.cluster.get(
        "agentsession", name, world.ctx.env.namespace) or {}

def _cond_named(world, name, ctype) -> dict:
    for cond in ((_obj_named(world, name).get("status") or {}).get("conditions")
                 or []):
        if cond.get("type") == ctype:
            return cond
    return {}

def _session_url(world, name) -> str:
    return ("/api/v1/namespaces/%s/agentsessions/%s"
            % (world.ctx.env.namespace, name))

def _make_session(world, name, agent=None, spec=None,
                  project="mock-project") -> None:
    spec_d = dict({"acceptTerms": True}, **(spec or {}))
    proj = spec_d.pop("project", project)
    code, body = world.ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/agentsessions" % world.ctx.env.namespace,
        {"name": name, "agentName": agent or world.names["Agent"],
         "project": proj, "model": "mock-model-a",
         "spec": spec_d})
    world.ctx.assert_eq("scenario.create.%s" % name, 200 <= code < 300, True,
                        detail=json.dumps(body or {})[:200])

def _start_session(world, name) -> None:
    world.ctx.env.rest.post_json(_session_url(world, name) + "/start", {})

def _phase_of(world, name) -> str:
    return (_obj_named(world, name).get("status") or {}).get("phase") or ""

def _wait_running(world, name, timeout=240.0) -> None:
    world.ctx.assert_eq(
        "scenario.running.%s" % name,
        _within(world, lambda: _phase_of(world, name) == "Running", timeout), True)

def _patch_spec(world, name, patch) -> None:
    status, _h, data = world.ctx.env.rest.request(
        "PATCH", _session_url(world, name), body={"spec": patch})
    world.ctx.assert_eq("scenario.patch.%s" % name, 200 <= status < 300, True,
                        detail=(data or b"").decode("utf-8", "replace")[:200])

def _session_log(world, name) -> str:
    code, text = world.ctx.env.rest.get_text(_session_url(world, name) + "/log")
    world.ctx.assert_eq("scenario.log.%s" % name, code, 200)
    return text

def _share_token(world, name) -> str:
    sec = world.ctx.env.cluster.get(
        "secret", "%s-share" % name, world.ctx.env.namespace) or {}
    return base64.b64decode((sec.get("data") or {}).get("token") or "").decode()

def _term_ws(world, name, mode="rw"):
    from ws import connect as ws_connect
    return ws_connect(_session_url(world, name) + "/terminal?mode=%s" % mode,
                      base=world.ctx.env.rest.base, token=world.ctx.env.rest.token)

def _share_ws(world, token, mode="ro"):
    from ws import connect as ws_connect
    return ws_connect("/s/%s/terminal?mode=%s" % (token, mode),
                      base=world.ctx.env.rest.base)

def _ws_read(ws, timeout_s=5.0) -> list:
    """Every frame inside the window as (opcode, payload); a link that is
    closed or stays silent just ends the read."""
    frames, deadline = [], time.monotonic() + timeout_s
    while time.monotonic() < deadline:
        try:
            op, payload = ws.recv(min(2.0, deadline - time.monotonic()))
        except Exception:
            break
        frames.append((op, payload))
    return frames

def _ws_answer(ws, keys, timeout_s=8.0) -> bytes:
    """Paste keys and collect the binary the engine sends back."""
    ws.send_binary(keys)
    return b"".join(p for op, p in _ws_read(ws, timeout_s) if op == 0x2)

def _ws_closed(ws, timeout_s=25.0) -> bool:
    """True once the peer closes the link inside the window."""
    deadline = time.monotonic() + timeout_s
    while time.monotonic() < deadline:
        try:
            ws.recv(min(2.0, deadline - time.monotonic()))
        except Exception:
            return True
    return False

def _procs_named(world, agent, name) -> list:
    out = _exec_in(world, agent,
                   ["sh", "-c",
                    'for p in /proc/[0-9]*/cwd; do readlink "$p" 2>/dev/null;'
                    " done; true"])
    return [l for l in out.splitlines()
            if ("/sessions/%s" % name) in l]

def _scen_agent(world, engine, tag, spec=None) -> str:
    stem = re.sub(r"[^a-z0-9-]", "-", world.names["Agent"].lower()).strip("-")
    agent = ("%s-sc%s-%s" % (stem, tag, (engine or "opencode")[:2]))[:50].rstrip("-")
    world.ctx.env.cluster.create_agent(
        agent, world.ctx.env.namespace,
        dict({"engine": engine}, **(spec or {})))
    return agent

def _scen_sweep(world, agent, *names) -> None:
    ns = world.ctx.env.namespace
    for n in names:
        world.ctx.env.cluster.delete_kind("agentsession", n, ns, wait=False)
    world.ctx.env.cluster.delete_kind("agent", agent, ns, wait=False)

def _pod_uids(world, agent) -> list:
    return sorted((p.get("metadata") or {}).get("uid") or ""
                  for p in world.ctx.env.cluster.list_labeled(
                      "pod", world.ctx.env.namespace, "kubeadp.io/agent", agent))

_BRIDGE_SRC = (
    "bridge=%s node -e '"
    "const fs=require(\"fs\"),path=require(\"path\");"
    "const mode=process.env.bridge||\"off\";let n=0;"
    "const handle=f=>{let d;try{d=JSON.parse(fs.readFileSync(f,\"utf8\"))}"
    "catch(e){return}"
    "if(!d||!d.sessionId)return;n++;"
    "if(mode===\"off\"){delete d.bridgeSessionId}"
    "else{d.bridgeSessionId=mode}"
    "try{fs.writeFileSync(f,JSON.stringify(d))}catch(e){}};"
    "const walk=base=>{let ents;"
    "try{ents=fs.readdirSync(base,{withFileTypes:true})}catch(e){return}"
    "if(base.endsWith(\"/.claude/sessions\")){"
    "for(const e of ents){"
    "if(e.isFile()&&e.name.endsWith(\".json\"))handle(path.join(base,e.name))}"
    "return}"
    "for(const e of ents){if(e.isDirectory())walk(path.join(base,e.name))}};"
    "for(const root of [\"/home\",\"/tmp\",\"/root\",\"/workspace\"])walk(root);"
    "process.stdout.write(n>0?\"ok\":\"none\");'")

def _touch_bridge(world, agent, bridge) -> str:
    return _exec_in(world, agent,
                    ["sh", "-c", _BRIDGE_SRC % shlex.quote(bridge or "off")])

_CREDS_SRC = (
    "credshome=%s node -e '"
    "const fs=require(\"fs\"),path=require(\"path\");"
    "const home=process.env.credshome||\"\";"
    "if(!home)process.exit(1);"
    "const dir=path.join(home,\".claude\");"
    "fs.mkdirSync(dir,{recursive:true});"
    "fs.writeFileSync(path.join(dir,\".credentials.json\"),"
    "JSON.stringify({claudeAiOauth:{accessToken:\"cov-at\","
    "refreshToken:\"cov-rt\",expiresAt:4102444800000}}));"
    "process.stdout.write(\"written\");'")

def _engine_home(world, agent, name) -> str:
    pid = _daemon_named(world, agent, name).get("pid")
    if not pid:
        return ""
    out = _exec_in(world, agent,
                   ["sh", "-c",
                    "tr '\\0' '\\n' < /proc/%s/environ 2>/dev/null |"
                    " grep '^HOME=' | cut -d= -f2-" % pid])
    return (out or "").strip()

def _write_creds(world, agent, name) -> bool:
    home = _engine_home(world, agent, name)
    if not home:
        return False
    return "written" in _exec_in(
        world, agent, ["sh", "-c", _CREDS_SRC % shlex.quote(home)])

def _write_creds_at(world, agent, home) -> bool:
    """The mock engine's sign-in file, placed in an explicit home. A session
    that never started (signed out) has no engine pid, so _engine_home
    cannot resolve the home; the readiness probe of the daemon runs with
    the supervisor's own HOME (/home/agent, the CRD session env does not
    set one), so that is where the sign-in must appear."""
    if not home:
        return False
    return "written" in _exec_in(
        world, agent, ["sh", "-c", _CREDS_SRC % shlex.quote(home)])


def read_pod_file(p, path, container=None):
    """Copy a pod file out to the runner: node base64-encodes it in the pod
    (the image has node, not base64/python3/sqlite3) and the runner decodes.
    Returns b'' when the file is absent (the stub answers nothing)."""
    out = p.exec(["node", "-e",
                  "try{process.stdout.write(require('fs').readFileSync('%s').toString('base64'))}"
                  "catch(e){}" % path],
                 container=container) or ""
    return base64.b64decode(out) if out else b""


def pod_sqlite_row(p, db_path, sql, params=(), container=None):
    """Read one row from a pod's sqlite database on the RUNNER side: the .db
    (plus its -wal/-shm journals, when present) is copied out with node, then
    opened with the runner's sqlite3 -- the pod has no python3/sqlite3, the
    runner does. Returns None when the db is absent (the stub) or the query
    matches nothing."""
    import os
    import shutil
    import sqlite3
    import tempfile
    data = read_pod_file(p, db_path, container=container)
    if not data:
        return None
    d = tempfile.mkdtemp()
    try:
        dst = os.path.join(d, os.path.basename(db_path))
        with open(dst, "wb") as f:
            f.write(data)
        for suf in ("-wal", "-shm"):
            extra = read_pod_file(p, db_path + suf, container=container)
            if extra:
                with open(dst + suf, "wb") as f:
                    f.write(extra)
        con = sqlite3.connect(dst)
        try:
            return con.execute(sql, params).fetchone()
        finally:
            con.close()
    finally:
        shutil.rmtree(d, ignore_errors=True)
