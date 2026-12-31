"""Fake AgentSession field semantics for journey J73.

Mirrors the real product behaviour read directly from:
- internal/server/handlers/naming.go:27-68
- internal/server/handlers/agentsession_handler.go:168-265, 667-776
- internal/controller/orchestrator.go:191-336, 523-544
- internal/controller/agentsession_controller.go:173-221
- internal/controller/agentsession_apply.go:151-158, 300-345
- internal/controller/hindsight.go:100-204
- internal/controller/run_creds.go:55-100, 147-220, 255-415, 639-755

Does NOT invent behaviour for AgentSession.spec.hindsight.tag or
AgentSession.spec.hindsight.autoRetain because the controller never reads them
in ResolveSessionHindsight (internal/controller/hindsight.go:150-204) or
renderSupervisorSessionWithHindsight (internal/controller/orchestrator.go:248-321).
"""

from __future__ import annotations

import base64
import hashlib
import json
import posixpath
import re
import unicodedata
from typing import Any, Dict, List, Optional, Tuple

import fake_j7

# internal/controller/run_creds.go:59-98
DEFAULT_CRED_FILE_MODE = 0o600
ENV_NAME_PATTERN = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*$")
DENIED_CRED_ENV_EXACT = frozenset({
    "PATH", "HOME", "SHELL", "USER", "LOGNAME",
    "TMPDIR", "TERM", "IFS", "ENV", "BASH_ENV",
    "CDPATH", "NODE_OPTIONS", "NODE_PATH",
    "PYTHONPATH", "PYTHONHOME", "PYTHONSTARTUP",
    "RUBYOPT", "PERL5OPT", "KUBECONFIG",
    "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY",
    "https_proxy", "http_proxy", "no_proxy",
    "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN",
    "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX",
    "OPENAI_API_KEY", "GOOGLE_API_KEY", "GEMINI_API_KEY",
    "OPENROUTER_API_KEY", "OPENCODE_API_KEY", "ANTIGRAVITY_API_KEY",
})
DENIED_CRED_ENV_PREFIXES = ("LD_", "KUBEADP_", "AGENT_RUN_", "GIT_CONFIG_")
ALLOWED_CRED_MOUNT_ROOTS = (
    "/etc/ssl/certs",
    "/etc/kubeadp-run",
    "/run/secrets",
    "/home/agent/.ssh",
    "/home/agent/.config",
    "/home/agent/.docker",
    "/home/agent/.kube",
    "/home/agent/.aws",
    "/home/agent/.gnupg",
)

# internal/server/handlers/naming.go:19-20
_NON_DNS_LABEL = re.compile(r"[^a-z0-9-]+")
_MULTI_HYPHEN = re.compile(r"-+")
SESSION_NAME_LABEL = "kubeadp.io/session-name"


# ---------------------------------------------------------------------------
# Display name helpers (internal/server/handlers/naming.go:27-68)
# ---------------------------------------------------------------------------
def display_name_to_dns_label(display_name: str) -> str:
    """internal/server/handlers/naming.go:27-32."""
    s = display_name.strip().lower()
    s = _NON_DNS_LABEL.sub("-", s)
    s = _MULTI_HYPHEN.sub("-", s)
    return s.strip("-")


def compute_resource_name(display_name: str, agent_name: str) -> Tuple[Optional[str], Optional[str]]:
    """internal/server/handlers/naming.go:44-50 (63-char DNS label bound)."""
    label = display_name_to_dns_label(display_name)
    if not label:
        return None, 'display name %r has no character that is usable in an object name' % display_name
    full = "%s-%s" % (label, agent_name)
    if len(full) <= 63:
        return full, None
    digest = hashlib.sha256(full.encode("utf-8")).hexdigest()[:8]
    return "%s-%s" % (full[:54].rstrip("-"), digest), None


def validate_display_name(display_name: str) -> Optional[str]:
    """internal/server/handlers/naming.go:60-68."""
    if len(display_name) > 128:
        return "displayName must be at most 128 characters (got %d)" % len(display_name)
    for ch in display_name:
        if unicodedata.category(ch) == "Cc":
            return "displayName must not contain control characters"
    return None


def to_response(crd: Dict[str, Any]) -> Dict[str, Any]:
    """Extended AgentSessionResponse (internal/server/handlers/agentsession_handler.go:667-776).

    Adds displayName, timing fields, grants fields, credentials and
    credentialsStatus, and hindsightBank/configHash.
    """
    resp = fake_j7.to_response(crd)
    spec = crd.get("spec") or {}
    st = crd.get("status") or {}
    meta = crd.get("metadata") or {}

    # agentsession_handler.go:667-673
    dn = spec.get("displayName") or ""
    if not dn:
        dn = (meta.get("labels") or {}).get(SESSION_NAME_LABEL, "")
    if not dn:
        dn = meta.get("name", "")
    resp["displayName"] = dn
    resp["hindsightBank"] = st.get("hindsightBank", "")
    resp["credentials"] = spec.get("credentials") or []
    resp["credentialsStatus"] = st.get("credentials") or []

    resp["remoteControl"] = st.get("remoteControl")

    sresp = resp["spec"]
    # agentsession_handler.go:748-771
    for jkey, rkey in (
        ("project", "project"),
        ("repository", "repository"),
        ("model", "model"),
        ("sessionId", "sessionID"),
        ("remoteName", "remoteName"),
        ("sandbox", "sandbox"),
    ):
        if jkey in spec and spec[jkey] is not None:
            sresp[rkey] = spec[jkey]
    instr = spec.get("instructions")
    if isinstance(instr, dict):
        sresp["instructionsName"] = instr.get("name", "")
        sresp["instructionsKey"] = instr.get("key", "")
    # agentsession_handler.go:757-761
    for jkey in ("readinessPollSecs", "hangTimeoutSecs", "killGraceSecs",
                 "maxCrashes", "crashWindowSecs", "failedCooldownSecs"):
        if jkey in spec and spec[jkey] is not None:
            sresp[jkey] = spec[jkey]
    # agentsession_handler.go:772-776
    g = spec.get("grants")
    if isinstance(g, dict):
        if g.get("roPaths") is not None:
            sresp["grantsROPaths"] = list(g["roPaths"])
        if g.get("rwPaths") is not None:
            sresp["grantsRWPaths"] = list(g["rwPaths"])
        if g.get("env") is not None:
            sresp["grantsEnv"] = list(g["env"])
    if spec.get("hindsight") is not None:
        sresp["hindsight"] = dict(spec["hindsight"])
    return resp


# ---------------------------------------------------------------------------
# Grants validation (internal/controller/orchestrator.go:523-544)
# ---------------------------------------------------------------------------
def validate_session_grants(spec: Dict[str, Any]) -> Optional[str]:
    """internal/controller/orchestrator.go:524-544."""
    g = spec.get("grants")
    if g is None:
        return None
    if spec.get("sandbox") is False:
        return "grants require sandbox=true"
    for p in list(g.get("roPaths") or []) + list(g.get("rwPaths") or []):
        if (not isinstance(p, str) or not p.startswith("/") or p == "/" or ".." in p
                or p == "/proc" or p.startswith("/proc/")
                or p == "/dev" or p.startswith("/dev/")):
            return 'grant path %r must be absolute and must not be /, /proc, /dev or contain ..' % p
    for e in (g.get("env") or []):
        if not isinstance(e, str):
            return 'grant env %r must be a variable name with an optional trailing *' % (e,)
        name = e[:-1] if e.endswith("*") else e
        if (name == "" and e != "*") or any(ch in name for ch in " =*"):
            return 'grant env %r must be a variable name with an optional trailing *' % e
    return None


# ---------------------------------------------------------------------------
# Hindsight resolution (internal/controller/hindsight.go:100-204)
# ---------------------------------------------------------------------------
def _normalize_bank_name(name: str) -> str:
    return re.sub(r"[^a-z0-9-]+", "-", name.strip().lower()).strip("-")


def resolve_session_hindsight_turn_sync(
    session_hindsight: Optional[Dict[str, Any]],
    project_hindsight: Optional[Dict[str, Any]],
    worker_hindsight: Optional[Dict[str, Any]],
) -> bool:
    """internal/controller/hindsight.go:100-143."""
    enabled: Optional[bool] = None
    turn_sync: Optional[bool] = None
    for layer in (worker_hindsight, project_hindsight, session_hindsight):
        if not isinstance(layer, dict):
            continue
        if layer.get("enabled") is not None:
            enabled = bool(layer["enabled"])
        if layer.get("turnSync") is not None:
            turn_sync = bool(layer["turnSync"])
    if enabled is not None and not enabled:
        return False
    if turn_sync is not None:
        return turn_sync
    return enabled is not None and enabled


def resolve_session_hindsight(
    cluster: Any,
    namespace: str,
    agent: Optional[Dict[str, Any]],
    session: Dict[str, Any],
) -> Tuple[Optional[Dict[str, Any]], Optional[str]]:
    """internal/controller/hindsight.go:150-204.

    NOTE: session.spec.hindsight.tag and session.spec.hindsight.autoRetain are
    deliberately NOT read here, matching the real controller.
    """
    spec = session.get("spec") or {}
    proj_name = spec.get("project") or ""
    proj_hindsight: Optional[Dict[str, Any]] = None
    bank = ""
    if proj_name:
        proj = cluster.get("project", proj_name, namespace)
        if proj is None:
            return None, "Project %r not found" % proj_name
        proj_hindsight = (proj.get("spec") or {}).get("hindsight")
        if isinstance(proj_hindsight, dict) and proj_hindsight.get("bank"):
            bank = proj_hindsight["bank"]
        else:
            bank = _normalize_bank_name(proj_name)

    worker_hindsight = (((agent or {}).get("spec") or {}).get("worker") or {}).get("hindsight")
    sess_hindsight = spec.get("hindsight")
    turn_sync = resolve_session_hindsight_turn_sync(sess_hindsight, proj_hindsight, worker_hindsight)

    if isinstance(sess_hindsight, dict) and sess_hindsight.get("enabled") is not None:
        if not sess_hindsight["enabled"]:
            bank = ""
    elif isinstance(proj_hindsight, dict) and proj_hindsight.get("enabled") is False:
        bank = ""

    return {"bank": bank, "turn_sync": turn_sync}, None


# ---------------------------------------------------------------------------
# Credentials validation & resolution (internal/controller/run_creds.go)
# ---------------------------------------------------------------------------
def validate_run_credential_name(name: str) -> Optional[str]:
    """internal/controller/run_creds.go:147-152."""
    if not name or name in (".", "..") or "/" in name or "\\" in name or "\x00" in name:
        return "invalid credential name %r" % name
    return None


def validate_run_credential_env(name: str) -> Optional[str]:
    """internal/controller/run_creds.go:154-167."""
    if not ENV_NAME_PATTERN.match(name):
        return "env name %r is not a valid environment variable name" % name
    if name in DENIED_CRED_ENV_EXACT:
        return "env name %r is reserved and cannot be set by a run credential" % name
    for prefix in DENIED_CRED_ENV_PREFIXES:
        if name.startswith(prefix):
            return "env name %r uses reserved prefix %r" % (name, prefix)
    return None


def validate_run_credential_mount_path(raw: str) -> Optional[str]:
    """internal/controller/run_creds.go:169-185."""
    if not raw or "\x00" in raw or not raw.startswith("/"):
        return "mountPath %r must be an absolute path" % raw
    if ".." in raw.split("/"):
        return "mountPath %r must not contain '..'" % raw
    cleaned = posixpath.normpath(raw)
    for root in ALLOWED_CRED_MOUNT_ROOTS:
        if cleaned.startswith(root + "/"):
            return None
    return "mountPath %r is outside the allowed credential roots" % raw


def effective_cred_file_mode(mode: Any) -> int:
    """internal/controller/run_creds.go:197-206."""
    if mode is None:
        return DEFAULT_CRED_FILE_MODE
    m = int(mode) & 0o700
    if m == 0:
        return DEFAULT_CRED_FILE_MODE
    return m


def _secret_bytes(secret: Dict[str, Any], key: str) -> Optional[bytes]:
    data = secret.get("data") or {}
    if key in data:
        val = data[key]
        if isinstance(val, (bytes, bytearray)):
            return bytes(val)
        if isinstance(val, str):
            try:
                return base64.b64decode(val, validate=True)
            except Exception:
                return val.encode("utf-8")
    sdata = secret.get("stringData") or {}
    if key in sdata:
        return str(sdata[key]).encode("utf-8")
    return None


def _secret_all_bytes(secret: Dict[str, Any]) -> Dict[str, bytes]:
    out: Dict[str, bytes] = {}
    for k in (secret.get("data") or {}):
        b = _secret_bytes(secret, k)
        if b is not None:
            out[k] = b
    for k, v in (secret.get("stringData") or {}).items():
        if k not in out:
            out[k] = str(v).encode("utf-8")
    return out


def resolve_run_credentials(
    cluster: Any,
    namespace: str,
    creds: List[Dict[str, Any]],
    sandbox: Optional[bool],
) -> Tuple[List[Dict[str, Any]], List[Dict[str, Any]], str, Optional[str], Optional[str]]:
    """internal/controller/run_creds.go:255-415, 702-705.

    Returns (items, statuses, creds_hash, reason, error).
    """
    if sandbox is False and any((c.get("mountPath") or "") for c in creds):
        return [], [], "", "MountPathUnsupported", "this sandbox mode does not support mountPath credentials"

    seen_env: Dict[str, str] = {}
    seen_mount: Dict[str, str] = {}
    items: List[Dict[str, Any]] = []
    statuses: List[Dict[str, Any]] = []
    meta_list: List[Dict[str, Any]] = []
    first_reason: Optional[str] = None
    first_err: Optional[str] = None

    def fail(st: Dict[str, Any], reason: str, msg: str) -> None:
        nonlocal first_reason, first_err
        st["message"] = msg
        statuses.append(st)
        if first_err is None:
            first_reason = reason
            first_err = msg

    for cred in creds:
        name = cred.get("name") or ""
        sref = cred.get("secretRef") or {}
        sname = sref.get("name") or ""
        skey = sref.get("key") or ""
        env = cred.get("env") or ""
        mpath = cred.get("mountPath") or ""
        st: Dict[str, Any] = {
            "name": name,
            "origin": "session",
            "secretName": sname,
            "key": skey,
            "env": env,
            "mountPath": mpath,
            "state": "Pending",
        }
        err = validate_run_credential_name(name)
        if err:
            st["state"] = "Invalid"
            fail(st, "InvalidCredential", err)
            continue
        if not sname:
            st["state"] = "Invalid"
            fail(st, "InvalidCredential", "credential %r has no secretRef.name" % name)
            continue
        if env:
            if not skey:
                st["state"] = "Invalid"
                fail(st, "InvalidCredential", "credential %r sets env without secretRef.key" % name)
                continue
            err = validate_run_credential_env(env)
            if err:
                st["state"] = "Invalid"
                fail(st, "InvalidCredential", "credential %r: %s" % (name, err))
                continue
            if env in seen_env:
                st["state"] = "Invalid"
                fail(st, "InvalidCredential",
                     "credential %r duplicates env %r already used by %r" % (name, env, seen_env[env]))
                continue
            seen_env[env] = name
        if mpath:
            err = validate_run_credential_mount_path(mpath)
            if err:
                st["state"] = "Invalid"
                fail(st, "InvalidCredential", "credential %r: %s" % (name, err))
                continue
            cleaned = posixpath.normpath(mpath)
            if cleaned in seen_mount:
                st["state"] = "Invalid"
                fail(st, "InvalidCredential",
                     "credential %r duplicates mountPath %r already used by %r" % (name, cleaned, seen_mount[cleaned]))
                continue
            seen_mount[cleaned] = name

        secret = cluster.get("secret", sname, namespace)
        if secret is None:
            st["state"] = "Missing"
            fail(st, "SecretNotFound", "credential %r: Secret %r not found" % (name, sname))
            continue

        entry: Dict[str, Any] = {
            "name": name,
            "env": env,
            "mount_path": mpath,
            "file_mode": effective_cred_file_mode(cred.get("fileMode")),
        }
        if skey:
            raw = _secret_bytes(secret, skey)
            if raw is None:
                st["state"] = "Missing"
                fail(st, "KeyMissing", "credential %r: key %r not found in Secret %r" % (name, skey, sname))
                continue
            if env and b"\x00" in raw:
                st["state"] = "Invalid"
                fail(st, "InvalidCredential", "credential %r: NUL byte in env value" % name)
                continue
            entry["value_b64"] = base64.b64encode(raw).decode("ascii")
        else:
            all_kv = _secret_all_bytes(secret)
            files_b64: Dict[str, str] = {}
            bad = False
            for k, v in sorted(all_kv.items()):
                if not mpath:
                    err = validate_run_credential_env(k)
                    if err:
                        st["state"] = "Invalid"
                        fail(st, "InvalidCredential", "credential %r key %r: %s" % (name, k, err))
                        bad = True
                        break
                    if k in seen_env:
                        st["state"] = "Invalid"
                        fail(st, "InvalidCredential",
                             "credential %r duplicates env %r already used by %r" % (name, k, seen_env[k]))
                        bad = True
                        break
                    seen_env[k] = name
                else:
                    err = validate_run_credential_name(k)
                    if err:
                        st["state"] = "Invalid"
                        fail(st, "InvalidCredential", "credential %r key %r is not a valid filename" % (name, k))
                        bad = True
                        break
                files_b64[k] = base64.b64encode(v).decode("ascii")
            if bad:
                continue
            entry["files_b64"] = files_b64

        st["state"] = "Delivered"
        statuses.append(st)
        items.append(entry)
        meta_list.append({
            "name": name,
            "env": env,
            "mount_path": mpath,
            "file_mode": entry["file_mode"],
            "secret_name": sname,
            "secret_key": skey,
        })

    h = hashlib.sha256(json.dumps(meta_list, sort_keys=True).encode("utf-8")).hexdigest()
    return items, statuses, h, first_reason, first_err


# ---------------------------------------------------------------------------
# Supervisor session rendering & reconcile
# (internal/controller/orchestrator.go:248-336, agentsession_controller.go:173-221)
# ---------------------------------------------------------------------------
def session_remote_name(session: Dict[str, Any]) -> str:
    """internal/controller/orchestrator.go:111-116."""
    spec = session.get("spec") or {}
    rn = spec.get("remoteName") or ""
    if rn:
        return rn
    agent_name = (spec.get("agentRef") or {}).get("name") or ""
    name = (session.get("metadata") or {}).get("name") or ""
    return "%s-%s" % (agent_name, name)


def session_engine(agent: Optional[Dict[str, Any]]) -> str:
    """internal/controller/orchestrator.go:123-134."""
    if not agent:
        return ""
    return ((agent.get("status") or {}).get("engine")
            or (agent.get("spec") or {}).get("engine")
            or "")


def session_remote_control_enabled(agent: Optional[Dict[str, Any]], session: Dict[str, Any]) -> bool:
    """internal/controller/orchestrator.go:139-147."""
    if session_engine(agent) == "opencode":
        return False
    rc = (session.get("spec") or {}).get("remoteControl")
    if rc is not None:
        return bool(rc)
    return True


def session_remote_control_status(agent: Optional[Dict[str, Any]], session: Dict[str, Any]) -> Dict[str, str]:
    """internal/controller/orchestrator.go:154-169."""
    if session_engine(agent) == "opencode":
        return {"state": "NotSupported", "message": "Remote control is not supported by OpenCode"}
    rc = (session.get("spec") or {}).get("remoteControl")
    if rc is False:
        return {"state": "Off"}
    return {"state": "Pending"}


def build_session_clone_init(session: Dict[str, Any], workspace_dir: str = "/workspace") -> Dict[str, Any]:
    """internal/controller/orchestrator.go:569-606."""
    spec = session.get("spec") or {}
    name = (session.get("metadata") or {}).get("name") or ""
    repo = spec.get("repo") or {}
    sid = (session.get("status") or {}).get("id") or name
    project = spec.get("project") or ""
    session_dir = ("%s/%s/sessions/%s" % (workspace_dir.rstrip("/"), project, sid)
                   if project else "%s/sessions/%s" % (workspace_dir.rstrip("/"), name))
    env: List[Dict[str, Any]] = [
        {"name": "HOME", "value": "/home/agent"},
        {"name": "GIT_TERMINAL_PROMPT", "value": "0"},
        {"name": "SESSION_DIR", "value": session_dir},
        {"name": "REPO_URL", "value": repo.get("url", "")},
        {"name": "REPO_REF", "value": repo.get("ref", "")},
    ]
    sref = repo.get("secretRef")
    if isinstance(sref, dict) and sref.get("name"):
        sname = sref["name"]
        env.extend([
            {"name": "GIT_USERNAME", "valueFrom": {"secretKeyRef": {"name": sname, "key": "username", "optional": True}}},
            {"name": "GIT_PASSWORD", "valueFrom": {"secretKeyRef": {"name": sname, "key": "password", "optional": True}}},
            {"name": "GIT_CONFIG_COUNT", "value": "1"},
            {"name": "GIT_CONFIG_KEY_0", "value": "credential.helper"},
        ])
    init_name = "session-clone-%s" % name
    if len(init_name) > 63:
        digest = hashlib.sha256(init_name.encode("utf-8")).hexdigest()[:8]
        init_name = "%s-%s" % (init_name[:54].rstrip("-"), digest)
    return {"name": init_name, "env": env}


def build_skills_payload(spec: Dict[str, Any]) -> List[Dict[str, Any]]:
    """internal/controller/skill_processor.go:35-84 + run_creds.go:880-905.

    NOTE: git.secretRef is intentionally dropped here to match the real
    controller (internal/kubeadp/run_creds.go:37-44 has no secret field).
    """
    out: List[Dict[str, Any]] = []
    for s in (spec.get("skills") or []):
        git = s.get("git")
        if not isinstance(git, dict):
            continue
        depth = 1
        if git.get("depth") is not None and int(git["depth"]) >= 0:
            depth = int(git["depth"])
        ref = git.get("ref") or "main"
        out.append({
            "name": s.get("name", ""),
            "git": {
                "repository": git.get("repository", ""),
                "ref": ref,
                "path": git.get("path", ""),
                "depth": depth,
                "recurse_submodules": bool(git.get("recurseSubmodules", False)),
                "names": list(git.get("names") or []),
            },
        })
    return out


def build_mcp_servers_payload(spec: Dict[str, Any]) -> List[Dict[str, Any]]:
    """internal/controller/run_creds.go:906-914."""
    out: List[Dict[str, Any]] = []
    for m in (spec.get("mcpServers") or []):
        out.append({
            "name": m.get("name", ""),
            "package": m.get("package", ""),
            "args": list(m.get("args") or []),
            "env": dict(m.get("env") or {}),
        })
    return out


def render_supervisor_session(
    session: Dict[str, Any],
    workspace_dir: str = "/workspace",
    hindsight_bank: str = "",
    turn_sync: bool = False,
    agent: Optional[Dict[str, Any]] = None,
) -> Dict[str, Any]:
    """internal/controller/orchestrator.go:248-321.

    displayName is intentionally omitted (orchestrator.go:197-218).
    hindsight.tag and hindsight.autoRetain are intentionally omitted.
    """
    spec = session.get("spec") or {}
    st = session.get("status") or {}
    name = (session.get("metadata") or {}).get("name") or ""
    sid = st.get("id") or ""
    # orchestrator.go:92-108
    if spec.get("sessionId"):
        session_id = spec["sessionId"].lower()
    else:
        session_id = fake_j7.session_uuid5(sid or name)
    project = spec.get("project") or ""
    if project and sid:
        workdir = "%s/%s/sessions/%s" % (workspace_dir.rstrip("/"), project, sid)
    else:
        workdir = "%s/sessions/%s" % (workspace_dir.rstrip("/"), name)
    out: Dict[str, Any] = {
        "name": name,
        "workdir": workdir,
        "session_id": session_id,
        "claude_args": list(spec.get("claudeArgs") or ["--dangerously-skip-permissions"]),
    }
    # session_place.go:79-87
    if project and st.get("repository"):
        out["repository"] = {
            "key": "%s/%s" % (project, st["repository"]),
            "branch": st.get("branch") or ("session/" + (sid or name)),
            "base_branch": st.get("baseBranch") or "",
        }
    for jkey, skey in (
        ("readinessPollSecs", "readiness_poll_secs"),
        ("hangTimeoutSecs", "hang_timeout_secs"),
        ("killGraceSecs", "kill_grace_secs"),
        ("maxCrashes", "max_crashes"),
        ("crashWindowSecs", "crash_window_secs"),
        ("failedCooldownSecs", "failed_cooldown_secs"),
    ):
        if spec.get(jkey) is not None:
            out[skey] = spec[jkey]
    if spec.get("sandbox") is not None:
        out["sandbox"] = spec["sandbox"]
    # orchestrator.go:258-265
    if agent is not None:
        out["remote_control"] = session_remote_control_enabled(agent, session)
        out["remote_name"] = session_remote_name(session)
    # orchestrator.go:292-294
    if spec.get("model"):
        out["model"] = spec["model"]
    # orchestrator.go:301-303
    if isinstance(spec.get("instructions"), dict):
        out["instructions_file"] = "/etc/kubeadp-agent/instructions/sessions/%s.md" % name
    g = spec.get("grants")
    if isinstance(g, dict):
        # orchestrator.go:304-308
        sg: Dict[str, Any] = {}
        if g.get("roPaths") is not None:
            sg["ro_paths"] = list(g["roPaths"])
        if g.get("rwPaths") is not None:
            sg["rw_paths"] = list(g["rwPaths"])
        if g.get("env") is not None:
            sg["env"] = list(g["env"])
        out["grants"] = sg
    env: Dict[str, str] = {}
    if hindsight_bank:
        env["AGENT_RUN_HINDSIGHT_BANK"] = hindsight_bank
    if turn_sync:
        env["AGENT_RUN_HINDSIGHT_TURN_SYNC"] = "true"
    if env:
        out["env"] = env
    return out


def session_config_hash(rendered: Dict[str, Any]) -> str:
    """internal/controller/orchestrator.go:323-331."""
    canonical = json.dumps(rendered, sort_keys=True, separators=(",", ":"))
    return hashlib.sha256(canonical.encode("utf-8")).hexdigest()


def _set_condition(status: Dict[str, Any], ctype: str, cstatus: str, reason: str, msg: str) -> None:
    conds = [c for c in (status.get("conditions") or []) if c.get("type") != ctype]
    conds.append({
        "type": ctype,
        "status": cstatus,
        "reason": reason,
        "message": msg,
        "lastTransitionTime": "2026-01-01T00:00:00Z",
    })
    status["conditions"] = conds


def reconcile_session_config(cluster: Any, namespace: str, name: str) -> Tuple[int, str]:
    """Model AgentSessionReconciler.reconcileSessionLiveApply + agentsession_controller.go."""
    session = cluster.get("agentsession", name, namespace)
    if session is None:
        return 404, "AgentSession %s not found" % name
    spec = session.get("spec") or {}
    st = session.setdefault("status", {})
    agent_name = (spec.get("agentRef") or {}).get("name") or ""
    agent = cluster.get("agent", agent_name, namespace)
    if agent is None:
        return 404, "Agent %s not found" % agent_name

    # Validate grants (agentsession_controller.go:173-174).
    g_err = validate_session_grants(spec)
    if g_err is not None:
        _set_condition(st, "ConfigValid", "False", "InvalidGrants", g_err)
        st["phase"] = "Pending"
        cluster.apply(session)
        return 422, g_err

    # Resolve hindsight (agentsession_controller.go:186-197).
    hs, hs_err = resolve_session_hindsight(cluster, namespace, agent, session)
    if hs_err is not None:
        return 422, hs_err
    st["hindsightBank"] = hs["bank"]

    # Resolve credentials (run_creds.go:639-755).
    creds = spec.get("credentials") or []
    cred_items: List[Dict[str, Any]] = []
    cred_statuses: List[Dict[str, Any]] = []
    creds_hash = ""
    if creds:
        cred_items, cred_statuses, creds_hash, reason, c_err = resolve_run_credentials(
            cluster, namespace, creds, spec.get("sandbox")
        )
        st["credentials"] = cred_statuses
        if c_err is not None:
            _set_condition(st, "CredentialsReady", "False", reason or "InvalidCredential", c_err)
            cluster.apply(session)
            return 422, c_err
        _set_condition(st, "CredentialsReady", "True", "CredentialsDelivered", "Per-run credentials were delivered")
    else:
        st["credentials"] = []

    workspace_dir = (agent.get("spec") or {}).get("workspaceDir") or "/workspace"
    # Resolve repository placement (session_place.go:68-75).
    sid = st.get("id") or name
    project = spec.get("project") or ""
    if project:
        repo_name = spec.get("repository") or ""
        if not repo_name:
            proj = cluster.get("project", project, namespace)
            repos = ((proj or {}).get("spec") or {}).get("repos") or []
            repo_name = repos[0].get("name", project) if len(repos) == 1 else project
        st["repository"] = repo_name
        st["branch"] = "session/" + sid
    st["remoteControl"] = session_remote_control_status(agent, session)

    rendered = render_supervisor_session(session, workspace_dir, hs["bank"], hs["turn_sync"], agent=agent)
    cfg_hash = session_config_hash(rendered)
    st["configHash"] = cfg_hash
    st["workDir"] = rendered["workdir"]
    _set_condition(st, "ConfigValid", "True", "Valid", "Session configuration is valid")
    _set_condition(st, "Applied", "True", "Applied", "Session configuration applied live to the agent")

    # Record what the controller sent to the daemon on the agent object.
    agent.setdefault("_supervisor_sessions", {})[name] = rendered
    agent.setdefault("_session_payloads", {})[name] = {
        "credentials": cred_items,
        "credsHash": creds_hash,
        "mcp_servers": build_mcp_servers_payload(spec),
        "skills": build_skills_payload(spec),
    }
    # Model spec.suspended (internal/controller/agentsession_controller.go:246-255).
    if spec.get("suspended") and not st.get("paused") and st.get("phase") != "Stopped":
        st["phase"] = "Stopped"
        st["paused"] = True
        st["lastExitReason"] = "UserStopped"
    elif not spec.get("suspended") and (st.get("paused") or st.get("phase") == "Stopped"):
        st["phase"] = "Running"
        st["paused"] = False
    if isinstance(spec.get("repo"), dict):
        agent.setdefault("_session_clone_inits", {})[name] = build_session_clone_init(session, workspace_dir)
    else:
        (agent.get("_session_clone_inits") or {}).pop(name, None)
    cluster.apply(agent)
    cluster.apply(session)
    return 200, "applied"


# ---------------------------------------------------------------------------
# REST hook for POST /agentsessions (internal/server/handlers/agentsession_handler.go:168-265)
# ---------------------------------------------------------------------------
def _as_http(res: Dict[str, Any]) -> Tuple[int, Dict[str, str], bytes]:
    code = int(res.get("code", 200))
    obj = res.get("obj")
    if obj is None:
        return code, {}, b""
    return code, {"content-type": "application/json"}, json.dumps(obj).encode("utf-8")


def maybe_handle_session_rest(
    cluster: Any,
    namespace: str,
    method: str,
    path: str,
    body: Any,
) -> Optional[Tuple[int, Dict[str, str], bytes]]:
    """Handle AgentSession create/get when displayName or J73 fields are involved.

    Returns None to fall through to fake_j7 for all other requests.
    """
    base = "/api/v1/namespaces/%s/agentsessions" % namespace
    if method == "POST" and path.rstrip("/") == base:
        if not isinstance(body, dict):
            return None
        has_dn = "displayName" in body and body.get("displayName") != ""
        has_no_name = not body.get("name")
        if not has_dn and not has_no_name:
            return None
        display_name = body.get("displayName") or ""
        name = body.get("name") or ""
        agent_name = body.get("agentName") or ""
        if not name and not display_name:
            return _as_http({"code": 400, "obj": {"error": "Name or displayName is required", "message": "", "code": 400}})
        if not agent_name:
            return _as_http({"code": 400, "obj": {"error": "Missing agentName", "message": "agentName is required", "code": 400}})
        if display_name:
            dn_err = validate_display_name(display_name)
            if dn_err:
                return _as_http({"code": 400, "obj": {"error": "Invalid displayName", "message": dn_err, "code": 400}})
        if not name:
            derived, d_err = compute_resource_name(display_name, agent_name)
            if d_err:
                return _as_http({"code": 400, "obj": {"error": "Invalid displayName", "message": d_err, "code": 400}})
            name = derived
        # Duplicate displayName on same agent when name is omitted (agentsession_handler.go:239-250).
        if not body.get("name"):
            for existing in cluster.list("agentsession", namespace):
                espec = existing.get("spec") or {}
                if (espec.get("agentRef") or {}).get("name") != agent_name:
                    continue
                emeta = existing.get("metadata") or {}
                edn = espec.get("displayName") or (emeta.get("labels") or {}).get(SESSION_NAME_LABEL) or emeta.get("name")
                if edn == display_name:
                    return _as_http({"code": 409, "obj": {
                        "error": "Session already exists",
                        "message": "Session %r already exists on agent %r" % (display_name, agent_name),
                        "code": 409,
                    }})
        req_copy = dict(body)
        req_copy["name"] = name
        res = fake_j7.FakeSessionBackend(cluster, namespace).create(req_copy)
        if res.get("code") == 201:
            crd = cluster.get("agentsession", name, namespace)
            if crd is not None:
                crd.setdefault("spec", {})["displayName"] = display_name
                cluster.apply(crd)
                res["obj"] = to_response(crd)
        return _as_http(res)

    m = re.match(r"^%s/([^/]+)$" % re.escape(base), path)
    if method == "GET" and m:
        crd = cluster.get("agentsession", m.group(1), namespace)
        if crd is None:
            return None
        spec = crd.get("spec") or {}
        if any(spec.get(k) is not None for k in (
            "displayName", "hangTimeoutSecs", "crashWindowSecs", "failedCooldownSecs",
            "grants", "hindsight", "credentials",
            "killGraceSecs", "maxCrashes", "readinessPollSecs", "instructions",
            "model", "project", "repository", "sandbox", "sessionId",
            "remoteControl", "remoteName", "repo", "mcpServers",
        )):
            return _as_http({"code": 200, "obj": to_response(crd)})
    return None


# ---------------------------------------------------------------------------
# A2APolicy compiler & evaluator (internal/a2a/bundle.go:326-385,
# internal/a2a/policy.go:130-235)
# ---------------------------------------------------------------------------
def _spiffe_match(pattern: str, value: str) -> bool:
    """internal/a2a/policy.go:186-205."""
    if pattern == "*":
        return value != ""
    pp = pattern.split("/")
    vp = value.split("/")
    if len(pp) != len(vp):
        return False
    for pseg, vseg in zip(pp, vp):
        if pseg == "*":
            continue
        if "*" in pseg:
            rx = "^" + re.escape(pseg).replace(r"\*", "[^/]*") + "$"
            if not re.match(rx, vseg):
                return False
        elif pseg != vseg:
            return False
    return True


def _role_selector_matches(selector_role: str, principal: Dict[str, Any]) -> bool:
    """internal/a2a/policy.go:163-184."""
    want = selector_role
    if want == "worker":
        want = "jobs"
    elif want == "orchestrator":
        want = "sessions"
    kind = principal.get("kind", "")
    if kind == "session":
        return want == "sessions"
    if kind == "job":
        return want == "jobs"
    return want in (principal.get("hosts") or [])


def _selector_matches(sel: Optional[Dict[str, Any]], principal: Dict[str, Any]) -> bool:
    """internal/a2a/policy.go:132-157."""
    if not sel:
        return True
    if sel.get("team") and sel["team"] != principal.get("team", ""):
        return False
    if sel.get("agent") and sel["agent"] != principal.get("agent", ""):
        return False
    if sel.get("role") and not _role_selector_matches(sel["role"], principal):
        return False
    if sel.get("principalKind") and sel["principalKind"] != principal.get("kind", ""):
        return False
    if sel.get("spiffe") and not _spiffe_match(sel["spiffe"], principal.get("spiffe", "")):
        return False
    plabels = principal.get("labels") or {}
    for k, v in (sel.get("labels") or {}).items():
        if plabels.get(k) != v:
            return False
    return True


def _parse_duration_secs(raw: str) -> Optional[float]:
    m = re.match(r"^(\d+(?:\.\d+)?)(s|m|h)$", str(raw or ""))
    if not m:
        return None
    factor = {"s": 1.0, "m": 60.0, "h": 3600.0}[m.group(2)]
    return float(m.group(1)) * factor


def _eval_when(expr: str, sender: Dict[str, Any], target: Dict[str, Any], req: Dict[str, Any]) -> bool:
    """Minimal CEL-subset check matching internal/a2a/policy.go:28-30 (`a.b == "val"` / `request.hop <= N`)."""
    m = re.match(r"^\s*([a-z]+\.[a-z]+)\s*(==|!=|<=|<|>=|>)\s*(.+?)\s*$", expr)
    if not m:
        return False
    lhs_path, op, rhs_raw = m.group(1), m.group(2), m.group(3)
    root_name, field_name = lhs_path.split(".", 1)
    roots = {"sender": sender, "target": target, "request": req}
    lhs = (roots.get(root_name) or {}).get(field_name)
    if rhs_raw.startswith('"') and rhs_raw.endswith('"'):
        rhs: Any = rhs_raw[1:-1]
    elif rhs_raw.startswith("'") and rhs_raw.endswith("'"):
        rhs = rhs_raw[1:-1]
    elif re.match(r"^-?\d+$", rhs_raw):
        rhs = int(rhs_raw)
    else:
        return False
    if lhs is None:
        return False
    return {
        "==": lhs == rhs,
        "!=": lhs != rhs,
        "<": lhs < rhs,
        "<=": lhs <= rhs,
        ">": lhs > rhs,
        ">=": lhs >= rhs,
    }[op]


def eval_a2a_policies(
    cluster: Any,
    namespace: str,
    sender: Dict[str, Any],
    target: Dict[str, Any],
    action: str,
    req: Optional[Dict[str, Any]] = None,
    elapsed_secs: float = 0.0,
) -> Dict[str, Any]:
    """Evaluate all A2APolicy CRs in namespace (Deny wins, default deny)."""
    req = req or {}
    allowing = ""
    denying = ""
    for pol in cluster.list("a2apolicy", namespace):
        for r in ((pol.get("spec") or {}).get("rules") or []):
            eff = r.get("effect", "")
            if eff not in ("Allow", "Deny"):
                continue
            ttl = r.get("ttl")
            if ttl is not None:
                ttl_s = _parse_duration_secs(ttl)
                if ttl_s is None or ttl_s <= 0 or elapsed_secs >= ttl_s:
                    continue
            actions = r.get("actions") or []
            if actions and action not in actions:
                continue
            if not _selector_matches(r.get("from"), sender):
                continue
            if not _selector_matches(r.get("to"), target):
                continue
            when = r.get("when") or ""
            if when and not _eval_when(when, sender, target, req):
                continue
            if eff == "Deny" and not denying:
                denying = r.get("name", "")
            elif eff == "Allow" and not allowing:
                allowing = r.get("name", "")
    if denying:
        return {"allow": False, "matchedRule": denying, "denyingRule": denying, "allowingRule": allowing}
    if allowing:
        return {"allow": True, "matchedRule": allowing, "denyingRule": "", "allowingRule": allowing}
    return {"allow": False, "matchedRule": "", "denyingRule": "", "allowingRule": ""}


# ---------------------------------------------------------------------------
# /api/v1/config handler (internal/server/handlers/config_handler.go:84-129)
# ---------------------------------------------------------------------------
def _deep_merge(dst: Dict[str, Any], src: Dict[str, Any]) -> Dict[str, Any]:
    out = dict(dst)
    for k, v in (src or {}).items():
        if isinstance(v, dict) and isinstance(out.get(k), dict):
            out[k] = _deep_merge(out[k], v)
        else:
            out[k] = v
    return out


def _config_to_response(cfg: Dict[str, Any]) -> Dict[str, Any]:
    """internal/server/handlers/config_handler.go:94-129."""
    spec = cfg.get("spec") or {}
    meta = cfg.get("metadata") or {}
    resp: Dict[str, Any] = {
        "name": meta.get("name", "cluster"),
        "labels": meta.get("labels") or {},
        "generation": int(meta.get("generation", 1)),
        "rawSpec": spec,
    }
    if isinstance(spec.get("systemImage"), dict):
        resp["systemImage"] = {
            "image": spec["systemImage"].get("image", ""),
            "imagePullPolicy": spec["systemImage"].get("imagePullPolicy", ""),
        }
    if isinstance(spec.get("cleanup"), dict):
        resp["cleanup"] = dict(spec["cleanup"])
    if isinstance(spec.get("proxy"), dict):
        resp["proxy"] = {
            "httpProxy": spec["proxy"].get("httpProxy", ""),
            "httpsProxy": spec["proxy"].get("httpsProxy", ""),
            "noProxy": spec["proxy"].get("noProxy", ""),
        }
    if spec.get("jobDefaults") is not None:
        resp["jobDefaults"] = dict(spec["jobDefaults"])
    if spec.get("workerDefaults") is not None:
        resp["workerDefaults"] = dict(spec["workerDefaults"])
    return resp


def maybe_handle_config_rest(
    cluster: Any,
    method: str,
    path: str,
    body: Any,
) -> Optional[Tuple[int, Dict[str, str], bytes]]:
    """Handle GET/PATCH /api/v1/config for real KubeadpConfig CRs (yields to J49 fake seeds)."""
    if path != "/api/v1/config":
        return None
    cfg = cluster.get("kubeadpconfig", "cluster", "default")
    if cfg is None:
        return None
    if "response" in cfg:
        return None
    if method == "GET":
        return _as_http({"code": 200, "obj": _config_to_response(cfg)})
    if method == "PATCH":
        patch = (body or {}).get("spec") if isinstance(body, dict) and "spec" in body else (body or {})
        if not isinstance(patch, dict):
            return _as_http({"code": 400, "obj": {"error": "Invalid request body", "code": 400}})
        cfg["spec"] = _deep_merge(cfg.get("spec") or {}, patch)
        meta = cfg.setdefault("metadata", {})
        meta["generation"] = int(meta.get("generation", 1)) + 1
        cluster.apply(cfg)
        return _as_http({"code": 200, "obj": _config_to_response(cfg)})
    return None


# ---------------------------------------------------------------------------
# KubeadpConfig.spec.agentDefaults reconcile
# (internal/controller/template_merge.go:40-45, template_rules.go:64-75,
#  pod_builder.go:71-90, worker_config.go:611)
# ---------------------------------------------------------------------------
def reconcile_agent_with_cluster_defaults(cluster: Any, agent_name: str, namespace: str) -> Tuple[int, str]:
    """Apply cluster-scoped KubeadpConfig/cluster spec.agentDefaults to an Agent and its pod."""
    if not hasattr(cluster, "objects"):
        return 500, "cluster stub has no object store"
    import fake_44

    agent = cluster.get("agent", agent_name, namespace)
    if agent is None:
        return 404, "agent %r not found" % agent_name
    cfg = cluster.get("kubeadpconfig", "cluster", "default") or cluster.get("kubeadpconfig", "cluster", "")
    defaults = ((cfg or {}).get("spec") or {}).get("agentDefaults") or {}
    a_spec = agent.get("spec") or {}
    st = agent.setdefault("status", {})

    # Engine precedence: agent > template > cluster agentDefaults > "opencode" (pod_builder.go:71-90).
    eng = a_spec.get("engine") or defaults.get("engine") or "opencode"
    st["engine"] = eng

    # clusterDomain -> status.url (server_builder.go:391-392)
    cdom = ((cfg or {}).get("spec") or {}).get("clusterDomain") or ""
    if cdom:
        port = int(a_spec.get("port") or 8002)
        st["url"] = "http://%s.%s.svc.%s:%d" % (agent_name, namespace, cdom, port)

    # caBundle: agent wins over agentDefaults (template_rules.go:68).
    ca_bundle = a_spec.get("caBundle") or defaults.get("caBundle") or None

    # compaction: agent wins field-by-field over agentDefaults (worker_config.go:611).
    d_comp = defaults.get("compaction") or {}
    a_comp = a_spec.get("compaction") or {}
    compaction = {**d_comp, **a_comp} if (d_comp or a_comp) else None

    pod = cluster.get("pod", "%s-server-0" % agent_name, namespace)
    if pod is None:
        return 500, "no pod for agent %r" % agent_name
    pmeta = pod.setdefault("metadata", {})
    pspec = pod.setdefault("spec", {})

    # imagePullSecrets: inheritNamed (template_rules.go:69).
    ips_seen: Dict[str, Dict[str, Any]] = {}
    for src_list in (defaults.get("imagePullSecrets") or [], a_spec.get("imagePullSecrets") or []):
        for entry in src_list:
            if isinstance(entry, dict) and entry.get("name"):
                ips_seen[entry["name"]] = dict(entry)
    pspec["imagePullSecrets"] = list(ips_seen.values())

    # workspaceDir: agent wins over agentDefaults (template_rules.go:66).
    if a_spec.get("workspaceDir"):
        ws_dir = a_spec["workspaceDir"]
    elif defaults.get("workspaceDir"):
        ws_dir = defaults["workspaceDir"]
    else:
        ws_dir = "/workspace"

    # podSpec merge: annotations, labels, scalars, scheduling, extraEnv, extraVolumeMounts, extraVolumes, systemContainers (template_merge.go:452-605).
    d_ps = defaults.get("podSpec") or {}
    a_ps = a_spec.get("podSpec") or {}
    if d_ps.get("annotations") or a_ps.get("annotations"):
        pmeta.setdefault("annotations", {}).update(d_ps.get("annotations") or {})
        pmeta.setdefault("annotations", {}).update(a_ps.get("annotations") or {})
    if d_ps.get("labels") or a_ps.get("labels"):
        pmeta.setdefault("labels", {}).update(d_ps.get("labels") or {})
        pmeta.setdefault("labels", {}).update(a_ps.get("labels") or {})

    rcn = a_ps.get("runtimeClassName") or d_ps.get("runtimeClassName")
    if rcn:
        pspec["runtimeClassName"] = rcn
    psc = a_ps.get("podSecurityContext") or d_ps.get("podSecurityContext")
    if psc:
        pspec["securityContext"] = dict(psc)
    d_sched = d_ps.get("scheduling") or {}
    a_sched = a_ps.get("scheduling") or {}
    if d_sched or a_sched:
        ns_map = {**(d_sched.get("nodeSelector") or {}), **(a_sched.get("nodeSelector") or {})}
        if ns_map:
            pspec["nodeSelector"] = ns_map
        tols = a_sched.get("tolerations") or d_sched.get("tolerations")
        if tols:
            pspec["tolerations"] = [dict(t) for t in tols]
        aff = a_sched.get("affinity") or d_sched.get("affinity")
        if aff:
            pspec["affinity"] = dict(aff)

    fake_44._rebuild_pod_spec(
        pspec, ca_bundle, compaction, None,
        agent_name + fake_44.COMP_SUFFIX if compaction else None,
    )
    cs = pspec.setdefault("containers", [{"name": "kubeadp-agent"}])
    cont = cs[0]
    if a_ps.get("resources") or d_ps.get("resources"):
        cont["resources"] = dict(a_ps.get("resources") or d_ps.get("resources"))
    if a_ps.get("securityContext") or d_ps.get("securityContext"):
        cont["securityContext"] = dict(a_ps.get("securityContext") or d_ps.get("securityContext"))
    if a_ps.get("lifecycle") or d_ps.get("lifecycle"):
        cont["lifecycle"] = dict(a_ps.get("lifecycle") or d_ps.get("lifecycle"))
    envs = cont.setdefault("env", [])
    env_by_name = {e.get("name"): e for e in envs}
    for src_list in (d_ps.get("extraEnv") or [], a_ps.get("extraEnv") or []):
        for e in src_list:
            if isinstance(e, dict) and e.get("name"):
                env_by_name[e["name"]] = dict(e)
    env_by_name.setdefault("WORKSPACE_DIR", {"name": "WORKSPACE_DIR", "value": ws_dir})
    cont["env"] = list(env_by_name.values())

    mounts = cont.setdefault("volumeMounts", [])
    m_by_path = {m.get("mountPath"): m for m in mounts}
    for src_list in (d_ps.get("extraVolumeMounts") or [], a_ps.get("extraVolumeMounts") or []):
        for m in src_list:
            if isinstance(m, dict) and m.get("mountPath"):
                m_by_path[m["mountPath"]] = dict(m)
    cont["volumeMounts"] = list(m_by_path.values())

    vols = pspec.setdefault("volumes", [])
    v_by_name = {v.get("name"): v for v in vols}
    for src_list in (d_ps.get("extraVolumes") or [], a_ps.get("extraVolumes") or []):
        for v in src_list:
            if isinstance(v, dict) and v.get("name"):
                v_by_name[v["name"]] = dict(v)
    pspec["volumes"] = list(v_by_name.values())

    # systemContainers: contextInit, pluginInit, repoSync (template_merge.go:577-605).
    d_sc = d_ps.get("systemContainers") or {}
    a_sc = a_ps.get("systemContainers") or {}
    if d_sc or a_sc:
        init_cs = pspec.setdefault("initContainers", [])
        init_by_name = {c.get("name"): c for c in init_cs}
        for key, cname in (("contextInit", "context-init"), ("pluginInit", "plugin-init"), ("repoSync", "repo-sync")):
            dc = d_sc.get(key) or {}
            ac = a_sc.get(key) or {}
            if not dc and not ac:
                continue
            target_c = init_by_name.setdefault(cname, {"name": cname, "env": [], "volumeMounts": []})
            c_env = {e.get("name"): e for e in (target_c.get("env") or [])}
            for src_list in (dc.get("extraEnv") or [], ac.get("extraEnv") or []):
                for e in src_list:
                    if isinstance(e, dict) and e.get("name"):
                        c_env[e["name"]] = dict(e)
            target_c["env"] = list(c_env.values())
            c_mnt = {m.get("name"): m for m in (target_c.get("volumeMounts") or [])}
            for src_list in (dc.get("extraVolumeMounts") or [], ac.get("extraVolumeMounts") or []):
                for m in src_list:
                    if isinstance(m, dict) and m.get("name"):
                        c_mnt[m["name"]] = dict(m)
            target_c["volumeMounts"] = list(c_mnt.values())
        pspec["initContainers"] = list(init_by_name.values())

    if compaction:
        fake_44.put_configmap(cluster, namespace, agent_name + fake_44.COMP_SUFFIX,
                              {fake_44.COMP_FILE: fake_44._compaction_toml(compaction)})
    else:
        cluster.objects.pop(("configmap", namespace, agent_name + fake_44.COMP_SUFFIX), None)

    cluster.apply(pod)
    cluster.apply(agent)
    return 200, "ok"


# ---------------------------------------------------------------------------
# Automatic AgentTemplate -> Agent pod reconcile (internal/controller/
# pod_builder.go:589-740, config_resolver.go:104-133, template_merge.go:18-60)
# ---------------------------------------------------------------------------
def reconcile_agent_template_with_creds(cluster: Any, agent_name: str, namespace: str) -> Tuple[int, str]:
    """Reconcile Agent from its AgentTemplate, including buildCredentials (pod_builder.go:589-687)."""
    import fake_44

    agent = cluster.get("agent", agent_name, namespace)
    if agent is None:
        return 404, "agent not found"
    tmpl_name = ((agent.get("spec") or {}).get("templateRef") or {}).get("name") or ""
    if not tmpl_name:
        return 200, "no template"
    code, msg = fake_44.reconcile_agent_from_template(cluster, agent_name, namespace)
    if code != 200:
        return code, msg
    tmpl = cluster.get("agenttemplate", tmpl_name, namespace) or {}
    a_spec = agent.get("spec") or {}
    t_spec = tmpl.get("spec") or {}

    # teamRef scope check (internal/controller/template_rules.go:39-42)
    a_st = agent.setdefault("status", {})
    t_team = ((t_spec.get("teamRef") or {}).get("name")) or ""
    a_team = ((a_spec.get("teamRef") or {}).get("name")) or ""
    if t_team and a_team != t_team:
        _set_condition(
            a_st, "TemplateValid", "False", "OtherTeam",
            "template %r is only for Agents of the team %r" % (tmpl_name, t_team),
        )
        cluster.apply(agent)
        return 422, "OtherTeam"
    # projectRef scope check (internal/controller/template_rules.go:43-46)
    t_proj = ((t_spec.get("projectRef") or {}).get("name")) or ""
    a_projs = [p.get("name") for p in (a_spec.get("projects") or []) if isinstance(p, dict)]
    if t_proj and t_proj not in a_projs:
        _set_condition(
            a_st, "TemplateValid", "False", "OtherProject",
            "template %r is only for Agents of the project %r" % (tmpl_name, t_proj),
        )
        cluster.apply(agent)
        return 422, "OtherProject"
    _set_condition(a_st, "TemplateValid", "True", "TemplateValid", "template is valid")

    # Inherit quota into status.inherited & render [quota] TOML (template_merge.go:319, worker_config.go:400-485)
    t_quota = t_spec.get("quota") or {}
    a_quota = a_spec.get("quota") or {}
    if t_quota.get("maxJobStarts") is not None and a_quota.get("maxJobStarts") is None:
        inh = [i for i in (a_st.get("inherited") or []) if i.get("field") != "quota.maxJobStarts"]
        inh.append({"field": "quota.maxJobStarts", "from": "template"})
        a_st["inherited"] = inh
    if t_quota.get("windowSeconds") is not None and a_quota.get("windowSeconds") is None:
        inh = [i for i in (a_st.get("inherited") or []) if i.get("field") != "quota.windowSeconds"]
        inh.append({"field": "quota.windowSeconds", "from": "template"})
        a_st["inherited"] = inh
    # Inherit updatePolicy.maxWait into status.inherited (template_rules.go:78-112)
    t_up = t_spec.get("updatePolicy") or {}
    a_up = a_spec.get("updatePolicy") or {}
    if t_up.get("maxWait") is not None and a_up.get("maxWait") is None:
        inh = [i for i in (a_st.get("inherited") or []) if i.get("field") != "updatePolicy.maxWait"]
        inh.append({"field": "updatePolicy.maxWait", "from": "template"})
        a_st["inherited"] = inh
    # Inherit worker.stallPolicy.* into status.inherited (template_rules.go:78-112)
    t_sp = ((t_spec.get("worker") or {}).get("stallPolicy")) or {}
    a_sp = ((a_spec.get("worker") or {}).get("stallPolicy")) or {}
    for sk in ("enabled", "threshold", "backoff", "backoffMax", "maxRetries"):
        if t_sp.get(sk) is not None and a_sp.get(sk) is None:
            fname = "worker.stallPolicy.%s" % sk
            inh = [i for i in (a_st.get("inherited") or []) if i.get("field") != fname]
            inh.append({"field": fname, "from": "template"})
            a_st["inherited"] = inh

    # Inherit credentials by name; agent wins (template_merge.go:281).
    cred_by_name: Dict[str, Dict[str, Any]] = {}
    for src in (t_spec.get("credentials") or [], a_spec.get("credentials") or []):
        for c in src:
            if isinstance(c, dict) and c.get("name"):
                cred_by_name[c["name"]] = dict(c)
    creds = list(cred_by_name.values())
    pod = cluster.get("pod", "%s-server-0" % agent_name, namespace)
    if pod is None:
        return 500, "no pod"
    pspec = pod.setdefault("spec", {})
    cont = (pspec.setdefault("containers", [{"name": "kubeadp-agent"}]))[0]
    envs = [e for e in (cont.get("env") or [])]

    def _set_env(name: str, val: str) -> None:
        nonlocal envs
        envs = [e for e in envs if e.get("name") != name]
        envs.append({"name": name, "value": val})

    # engine -> status.engine (pod_builder.go:71-90)
    eng = a_spec.get("engine") or t_spec.get("engine") or "opencode"
    agent.setdefault("status", {})["engine"] = eng

    # kubeadpImage -> container image (template_merge.go:90)
    img = a_spec.get("kubeadpImage") or t_spec.get("kubeadpImage") or ""
    if img:
        cont["image"] = img

    # workspaceDir -> WORKSPACE_DIR env (template_merge.go:90)
    ws_dir = a_spec.get("workspaceDir") or t_spec.get("workspaceDir") or ""
    if ws_dir:
        _set_env("WORKSPACE_DIR", ws_dir)

    # KubeadpConfig.spec.a2a.audit.enabled -> KUBEADP_A2A_AUDIT (server_builder.go:214, 248-255, 811-812)
    kcfg = cluster.get("kubeadpconfig", "cluster", "default") or cluster.get("kubeadpconfig", "cluster", "")
    k_audit = ((((kcfg or {}).get("spec") or {}).get("a2a") or {}).get("audit") or {}).get("enabled", False)
    _set_env("KUBEADP_A2A_AUDIT", "true" if k_audit else "false")

    # hosts -> status.hosts + KUBEADP_HOSTS env (agent_hosts.go)
    hosts = a_spec.get("hosts") or t_spec.get("hosts") or ["jobs", "sessions"]
    agent["status"]["hosts"] = list(hosts)
    _set_env("KUBEADP_HOSTS", ",".join(hosts))

    # imagePullSecrets (template_merge.go:108)
    ips_seen: Dict[str, Dict[str, Any]] = {}
    for src in (t_spec.get("imagePullSecrets") or [], a_spec.get("imagePullSecrets") or []):
        for entry in src:
            if isinstance(entry, dict) and entry.get("name"):
                ips_seen[entry["name"]] = dict(entry)
    if ips_seen:
        pspec["imagePullSecrets"] = list(ips_seen.values())

    # extraPorts (template_merge.go:107, server_builder.go:1324)
    ports_by_name: Dict[str, Dict[str, Any]] = {}
    for src in (t_spec.get("extraPorts") or [], a_spec.get("extraPorts") or []):
        for p in src:
            if isinstance(p, dict) and p.get("name"):
                ports_by_name[p["name"]] = {
                    "name": p["name"],
                    "containerPort": p.get("port"),
                    "protocol": p.get("protocol") or "TCP",
                }
    if ports_by_name:
        cont["ports"] = list(ports_by_name.values())

    # maxConcurrentJobs + worker.* + quota.provider -> <agent>-worker-config config.toml
    # (worker_config.go:92-93, 164-249, 400-485)
    mcj = a_spec.get("maxConcurrentJobs")
    if mcj is None:
        mcj = t_spec.get("maxConcurrentJobs")
    t_w = t_spec.get("worker") or {}
    a_w = a_spec.get("worker") or {}
    q_prov = a_quota.get("provider") or t_quota.get("provider")
    wcfg_sections: List[str] = []
    clines: List[str] = []
    t_wp = t_w.get("proxy") or {}
    a_wp = a_w.get("proxy") or {}
    for jkey, tkey, ename in (
        ("http", "http_proxy", "AGENT_RUN_HTTP_PROXY"),
        ("https", "https_proxy", "AGENT_RUN_HTTPS_PROXY"),
        ("noProxy", "no_proxy", "AGENT_RUN_NO_PROXY"),
    ):
        vos = a_wp.get(jkey) if a_wp.get(jkey) is not None else t_wp.get(jkey)
        if not isinstance(vos, dict):
            continue
        if vos.get("value"):
            clines.append('%s = "%s"' % (tkey, vos["value"]))
        elif isinstance(vos.get("secretKeyRef"), dict) and vos["secretKeyRef"].get("name"):
            envs = [e for e in envs if e.get("name") != ename]
            envs.append({"name": ename, "valueFrom": {"secretKeyRef": dict(vos["secretKeyRef"])}})
    if clines:
        wcfg_sections.append("[common]\n" + "\n".join(clines) + "\n")
    wlines: List[str] = []
    if mcj is not None:
        wlines.append("max_parallel = %d" % int(mcj))
    gc_days = a_w.get("gcMaxAgeDays") if a_w.get("gcMaxAgeDays") is not None else t_w.get("gcMaxAgeDays")
    if gc_days is not None:
        wlines.append("gc_max_age_days = %d" % int(gc_days))
    for jkey, tkey in (
        ("launchTimeoutSecs", "launch_timeout_secs"),
        ("shutdownGraceSecs", "shutdown_grace_secs"),
        ("stallMinutes", "stall_minutes"),
    ):
        val = a_w.get(jkey) if a_w.get(jkey) is not None else t_w.get(jkey)
        if val is not None:
            wlines.append("%s = %d" % (tkey, int(val)))
    max_rt = a_w.get("maxRuntime") or t_w.get("maxRuntime") or ""
    if max_rt:
        wlines.append('max_runtime = "%s"' % max_rt)
    def_eff = a_w.get("defaultEffort") or t_w.get("defaultEffort") or ""
    if def_eff:
        wlines.append('default_effort = "%s"' % def_eff)
    t_wh = t_w.get("hindsight") or {}
    a_wh = a_w.get("hindsight") or {}
    for jkey, tkey in (("tag", "hindsight_tag"), ("url", "hindsight_url"), ("profile", "hindsight_profile")):
        val = a_wh.get(jkey) or t_wh.get(jkey) or ""
        if val:
            wlines.append('%s = "%s"' % (tkey, val))
    for jkey, tkey in (
        ("enabled", "hindsight_enabled"),
        ("autoRecall", "hindsight_auto_recall"),
        ("autoRetain", "hindsight_auto_retain"),
        ("turnSync", "hindsight_turn_sync"),
    ):
        val = a_wh.get(jkey) if a_wh.get(jkey) is not None else t_wh.get(jkey)
        if val is not None:
            wlines.append("%s = %s" % (tkey, "true" if val else "false"))
    api_sref = a_wh.get("apiKeySecretRef") or t_wh.get("apiKeySecretRef")
    if isinstance(api_sref, dict) and api_sref.get("name"):
        envs = [e for e in envs if e.get("name") != "AGENT_RUN_HINDSIGHT_API_KEY"]
        envs.append({"name": "AGENT_RUN_HINDSIGHT_API_KEY", "valueFrom": {"secretKeyRef": dict(api_sref)}})
    # worker.a2a.* (NOTE: worker.a2a.enabled is NOT rendered in worker_config.go:223-249)
    t_wa = t_w.get("a2a") or {}
    a_wa = a_w.get("a2a") or {}
    for jkey, tkey in (
        ("ackSecs", "a2a_ack_secs"),
        ("forceSecs", "a2a_force_secs"),
        ("inboxTtlSecs", "a2a_inbox_ttl_secs"),
        ("interruptMinSecs", "a2a_interrupt_min_secs"),
        ("liveIdleSecs", "a2a_live_idle_secs"),
    ):
        val = a_wa.get(jkey) if a_wa.get(jkey) is not None else t_wa.get(jkey)
        if val is not None:
            wlines.append("%s = %d" % (tkey, int(val)))
    for jkey, tkey in (
        ("echo", "a2a_echo"),
        ("liveStdin", "a2a_live_stdin"),
        ("mcpEnabled", "a2a_mcp_enabled"),
    ):
        val = a_wa.get(jkey) if a_wa.get(jkey) is not None else t_wa.get(jkey)
        if val is not None:
            wlines.append("%s = %s" % (tkey, "true" if val else "false"))
    if wlines:
        wcfg_sections.append("[worker]\n" + "\n".join(wlines) + "\n")
    if isinstance(q_prov, dict):
        qlines: List[str] = []
        if q_prov.get("enforcement"):
            qlines.append('mode = "%s"' % str(q_prov["enforcement"]).lower())
        if q_prov.get("accountKey"):
            qlines.append('account_key = "%s"' % q_prov["accountKey"])
        wins = q_prov.get("windows") or {}
        fh = wins.get("fiveHour") or {}
        if fh.get("minRemainingPercent") is not None:
            qlines.append("five_hour_min_remaining_percent = %s" % fh["minRemainingPercent"])
        if fh.get("reservePercent"):
            qlines.append("five_hour_reserve_percent = %s" % fh["reservePercent"])
        wk = wins.get("weekly") or {}
        if wk.get("minRemainingPercent") is not None:
            qlines.append("weekly_min_remaining_percent = %s" % wk["minRemainingPercent"])
        if wk.get("reservePercent"):
            qlines.append("weekly_reserve_percent = %s" % wk["reservePercent"])
        if wk.get("pacing"):
            qlines.append("weekly_pacing = true")
        bds = q_prov.get("budgets") or {}
        bfh = bds.get("fiveHour") or {}
        if bfh.get("tokens"):
            qlines.append("five_hour_tokens = %d" % int(bfh["tokens"]))
        if bfh.get("costUSD"):
            qlines.append("five_hour_cost_usd = %s" % float(bfh["costUSD"]))
        bwk = bds.get("weekly") or {}
        if bwk.get("tokens"):
            qlines.append("weekly_tokens = %d" % int(bwk["tokens"]))
        if bwk.get("costUSD"):
            qlines.append("weekly_cost_usd = %s" % float(bwk["costUSD"]))
        if q_prov.get("staleAfter"):
            ss = _parse_duration_secs(q_prov["staleAfter"])
            if ss and ss > 0:
                qlines.append("stale_after_secs = %d" % int(ss))
        if q_prov.get("minRefreshInterval"):
            ms = _parse_duration_secs(q_prov["minRefreshInterval"])
            if ms and ms > 0:
                qlines.append("min_refresh_interval_secs = %d" % int(ms))
        if qlines:
            wcfg_sections.append("[quota]\n" + "\n".join(qlines) + "\n")
    if wcfg_sections:
        cluster.objects[("configmap", namespace, "%s-worker-config" % agent_name)] = {
            "apiVersion": "v1",
            "kind": "ConfigMap",
            "metadata": {"name": "%s-worker-config" % agent_name, "namespace": namespace},
            "data": {"config.toml": "\n".join(wcfg_sections)},
        }

    # sessions/orchestrator & engineTerms -> <agent>-orchestrator-config config.json + pod env/volumes (orchestrator.go:64-66, 488-755)
    t_orch = t_spec.get("sessions") if t_spec.get("sessions") is not None else (t_spec.get("orchestrator") or {})
    a_orch = a_spec.get("sessions") if a_spec.get("sessions") is not None else (a_spec.get("orchestrator") or {})
    orch = {
        "a2a": a_orch.get("a2a") if a_orch.get("a2a") is not None else t_orch.get("a2a"),
        "preview": a_orch.get("preview") if a_orch.get("preview") is not None else t_orch.get("preview"),
        "instructions": a_orch.get("instructions") if a_orch.get("instructions") is not None else t_orch.get("instructions"),
        "supervisor": a_orch.get("supervisor") if a_orch.get("supervisor") is not None else t_orch.get("supervisor"),
    }
    terms = a_spec.get("engineTerms") if a_spec.get("engineTerms") is not None else t_spec.get("engineTerms")
    if any(v is not None for v in orch.values()) or terms is not None:
        ocfg: Dict[str, Any] = {"sessions": []}
        sv = orch.get("supervisor")
        if isinstance(sv, dict):
            if sv.get("heartbeatIntervalSecs") is not None:
                ocfg["heartbeat_interval_secs"] = sv["heartbeatIntervalSecs"]
            if sv.get("staleHeartbeatSecs") is not None:
                ocfg["stale_heartbeat_secs"] = sv["staleHeartbeatSecs"]
            if sv.get("shutdownGraceSecs") is not None:
                ocfg["shutdown_grace_secs"] = sv["shutdownGraceSecs"]
            if sv.get("defaultSandbox") is not None:
                ocfg["default_sandbox"] = sv["defaultSandbox"]
            if sv.get("claudeSessionArgs"):
                _set_env("CLAUDE_SESSION_ARGS", sv["claudeSessionArgs"])
        if isinstance(terms, dict):
            ocfg["engine_terms"] = {"data_sharing": bool(terms.get("dataSharing", False))}
        cluster.objects[("configmap", namespace, "%s-orchestrator-config" % agent_name)] = {
            "apiVersion": "v1",
            "kind": "ConfigMap",
            "metadata": {"name": "%s-orchestrator-config" % agent_name, "namespace": namespace},
            "data": {"config.json": json.dumps(ocfg)},
        }
        a2a = orch.get("a2a")
        if isinstance(a2a, dict) and a2a.get("enabled", True):
            aport = int(a2a.get("port") or 4096)
            _set_env("KUBEADP_A2A_URL", "http://%s.%s.svc:%d" % (agent_name, namespace, aport))
            if isinstance(a2a.get("labels"), dict) and a2a["labels"]:
                _set_env("KUBEADP_A2A_LABELS", json.dumps(a2a["labels"], sort_keys=True))
        prev = orch.get("preview")
        if isinstance(prev, dict) and prev.get("portStart") and prev.get("portEnd"):
            _set_env("PREVIEW_PORT_FIRST", str(prev["portStart"]))
            _set_env("PREVIEW_PORT_LAST", str(prev["portEnd"]))
        instr = orch.get("instructions")
        if isinstance(instr, dict) and isinstance(instr.get("global"), dict):
            gref = instr["global"]
            vols = [v for v in (pspec.get("volumes") or []) if v.get("name") != "instructions"]
            vols.append({
                "name": "instructions",
                "projected": {"sources": [{"configMap": {
                    "name": gref.get("name", ""),
                    "items": [{"key": gref.get("key", ""), "path": "global.md"}],
                }}]},
            })
            pspec["volumes"] = vols

    if creds:
        vols = [v for v in (pspec.get("volumes") or []) if not str(v.get("name", "")).startswith("credential-")]
        mounts = [m for m in (cont.get("volumeMounts") or []) if not str(m.get("name", "")).startswith("credential-")]
        # buildCredentials (pod_builder.go:589-687)
        for i, cred in enumerate(creds):
            sref = cred.get("secretRef") or {}
            sname = sref.get("name") or ""
            skey = sref.get("key") or ""
            if not sname:
                continue
            fmode = int(cred["fileMode"]) if cred.get("fileMode") is not None else 0o600
            mpath = cred.get("mountPath") or ""
            ename = cred.get("env") or ""
            if skey and ename:
                envs = [e for e in envs if e.get("name") != ename]
                envs.append({"name": ename, "valueFrom": {"secretKeyRef": {"name": sname, "key": skey}}})
            if mpath:
                vname = "credential-%d" % i
                sec_src: Dict[str, Any] = {"secretName": sname, "defaultMode": fmode}
                vm: Dict[str, Any] = {"name": vname, "mountPath": mpath}
                if skey:
                    sec_src["items"] = [{"key": skey, "path": "secret-file", "mode": fmode}]
                    vm["subPath"] = "secret-file"
                vols.append({"name": vname, "secret": sec_src})
                mounts.append(vm)
        pspec["volumes"] = vols
        cont["volumeMounts"] = mounts

    # persistence -> PVCs <agent>-server-sessions & <agent>-server-workspace
    # (agent_controller.go:1502-1695, server_builder.go:408-425)
    t_per = t_spec.get("persistence") or {}
    a_per = a_spec.get("persistence") or {}
    if t_per or a_per:
        top_dp = a_per.get("deletionPolicy") or t_per.get("deletionPolicy") or "Delete"
        for label, suffix, def_size in (
            ("sessions", "-server-sessions", "1Gi"),
            ("workspace", "-server-workspace", "10Gi"),
        ):
            tv = t_per.get(label) or {}
            av = a_per.get(label) or {}
            size = av.get("size") or tv.get("size") or def_size
            sc = av.get("storageClassName") or tv.get("storageClassName")
            dp = av.get("deletionPolicy") or tv.get("deletionPolicy") or top_dp
            pvc_name = agent_name + suffix
            pvc_meta: Dict[str, Any] = {
                "name": pvc_name,
                "namespace": namespace,
                "labels": {"kubeadp.io/agent": agent_name},
            }
            if dp != "Retain":
                pvc_meta["ownerReferences"] = [{
                    "apiVersion": "kubeadp.io/v1alpha1",
                    "kind": "Agent",
                    "name": agent_name,
                }]
            pvc_spec: Dict[str, Any] = {
                "accessModes": ["ReadWriteOnce"],
                "resources": {"requests": {"storage": size}},
            }
            if sc:
                pvc_spec["storageClassName"] = sc
            cluster.objects[("persistentvolumeclaim", namespace, pvc_name)] = {
                "apiVersion": "v1",
                "kind": "PersistentVolumeClaim",
                "metadata": pvc_meta,
                "spec": pvc_spec,
            }

    # plugins -> plugin-init initContainer PLUGIN_PACKAGES env (pod_builder.go:567-576)
    plug_by_name: Dict[str, Dict[str, Any]] = {}
    for src in (t_spec.get("plugins") or [], a_spec.get("plugins") or []):
        for pl in src:
            if isinstance(pl, dict) and pl.get("name"):
                plug_by_name[pl["name"]] = dict(pl)
    if plug_by_name:
        init_cs = [c for c in (pspec.get("initContainers") or []) if c.get("name") != "plugin-init"]
        init_cs.append({
            "name": "plugin-init",
            "command": ["/kubeadp", "plugin-init"],
            "env": [
                {"name": "PLUGIN_PACKAGES", "value": json.dumps(list(plug_by_name.values()))},
                {"name": "PLUGIN_DIR", "value": "/plugins"},
            ],
        })
        pspec["initContainers"] = init_cs

    # proxy -> HTTP_PROXY, HTTPS_PROXY, NO_PROXY (pod_builder.go:756-775)
    prx = a_spec.get("proxy") or t_spec.get("proxy") or {}
    if prx.get("httpProxy"):
        _set_env("HTTP_PROXY", prx["httpProxy"])
    if prx.get("httpsProxy"):
        _set_env("HTTPS_PROXY", prx["httpsProxy"])
    if prx.get("noProxy"):
        _set_env("NO_PROXY", prx["noProxy"])

    # podSpec merge (template_merge.go:452-472)
    t_ps = t_spec.get("podSpec") or {}
    a_ps = a_spec.get("podSpec") or {}
    if t_ps or a_ps:
        pmeta = pod.setdefault("metadata", {})
        if t_ps.get("annotations") or a_ps.get("annotations"):
            pmeta.setdefault("annotations", {}).update(t_ps.get("annotations") or {})
            pmeta.setdefault("annotations", {}).update(a_ps.get("annotations") or {})
        if t_ps.get("labels") or a_ps.get("labels"):
            pmeta.setdefault("labels", {}).update(t_ps.get("labels") or {})
            pmeta.setdefault("labels", {}).update(a_ps.get("labels") or {})
        rcn = a_ps.get("runtimeClassName") or t_ps.get("runtimeClassName")
        if rcn:
            pspec["runtimeClassName"] = rcn
        psc = a_ps.get("podSecurityContext") or t_ps.get("podSecurityContext")
        if psc:
            pspec["securityContext"] = dict(psc)
        if a_ps.get("securityContext") or t_ps.get("securityContext"):
            cont["securityContext"] = dict(a_ps.get("securityContext") or t_ps.get("securityContext"))
        t_sched = t_ps.get("scheduling") or {}
        a_sched = a_ps.get("scheduling") or {}
        if t_sched or a_sched:
            ns_map = {**(t_sched.get("nodeSelector") or {}), **(a_sched.get("nodeSelector") or {})}
            if ns_map:
                pspec["nodeSelector"] = ns_map
            tols = a_sched.get("tolerations") or t_sched.get("tolerations")
            if tols:
                pspec["tolerations"] = [dict(t) for t in tols]
            aff = a_sched.get("affinity") or t_sched.get("affinity")
            if aff:
                pspec["affinity"] = dict(aff)
        t_sc = t_ps.get("systemContainers") or {}
        a_sc = a_ps.get("systemContainers") or {}
        if t_sc or a_sc:
            init_cs = pspec.setdefault("initContainers", [])
            init_by_name = {c.get("name"): c for c in init_cs}
            for key, cname in (("contextInit", "context-init"), ("pluginInit", "plugin-init"), ("repoSync", "repo-sync")):
                dc = t_sc.get(key) or {}
                ac = a_sc.get(key) or {}
                if not dc and not ac:
                    continue
                target_c = init_by_name.setdefault(cname, {"name": cname, "env": [], "volumeMounts": []})
                c_env = {e.get("name"): e for e in (target_c.get("env") or [])}
                for src_list in (dc.get("extraEnv") or [], ac.get("extraEnv") or []):
                    for e in src_list:
                        if isinstance(e, dict) and e.get("name"):
                            c_env[e["name"]] = dict(e)
                target_c["env"] = list(c_env.values())
                c_mnt = {m.get("name"): m for m in (target_c.get("volumeMounts") or [])}
                for src_list in (dc.get("extraVolumeMounts") or [], ac.get("extraVolumeMounts") or []):
                    for m in src_list:
                        if isinstance(m, dict) and m.get("name"):
                            c_mnt[m["name"]] = dict(m)
                target_c["volumeMounts"] = list(c_mnt.values())
            pspec["initContainers"] = list(init_by_name.values())
        if a_ps.get("resources") or t_ps.get("resources"):
            cont["resources"] = dict(a_ps.get("resources") or t_ps.get("resources"))
        if a_ps.get("lifecycle") or t_ps.get("lifecycle"):
            cont["lifecycle"] = dict(a_ps.get("lifecycle") or t_ps.get("lifecycle"))
        for src in (t_ps.get("extraEnv") or [], a_ps.get("extraEnv") or []):
            for e in src:
                if isinstance(e, dict) and e.get("name"):
                    envs = [x for x in envs if x.get("name") != e["name"]]
                    envs.append(dict(e))
        mounts = [m for m in (cont.get("volumeMounts") or [])]
        for src in (t_ps.get("extraVolumeMounts") or [], a_ps.get("extraVolumeMounts") or []):
            for m in src:
                if isinstance(m, dict) and m.get("mountPath"):
                    mounts = [x for x in mounts if x.get("mountPath") != m["mountPath"]]
                    mounts.append(dict(m))
        cont["volumeMounts"] = mounts
        vols = [v for v in (pspec.get("volumes") or [])]
        for src in (t_ps.get("extraVolumes") or [], a_ps.get("extraVolumes") or []):
            for v in src:
                if isinstance(v, dict) and v.get("name"):
                    vols = [x for x in vols if x.get("name") != v["name"]]
                    vols.append(dict(v))
        pspec["volumes"] = vols

    cont["env"] = envs
    cluster.apply(pod)
    cluster.apply(agent)
    return 200, "ok"


def reconcile_agents_for_template(cluster: Any, tmpl_name: str, namespace: str) -> None:
    """Re-reconcile all Agents referencing tmpl_name after template PUT."""
    for a in cluster.list("agent", namespace):
        tref = ((a.get("spec") or {}).get("templateRef") or {}).get("name") or ""
        if tref == tmpl_name:
            reconcile_agent_template_with_creds(cluster, a["metadata"]["name"], namespace)
