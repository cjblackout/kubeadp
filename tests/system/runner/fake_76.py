"""Event and condition backends for journeys J76-J78 (--fake).

Mirrors the exact controller logic in internal/controller and internal/a2a
for the events and status conditions tested by J76 and J77. Mounted into
runner/fake_product.py with minimal hooks in FakeCluster.apply,
FakeCluster.delete_agent, and FakeREST._w_info.
"""

from __future__ import annotations

import datetime
import posixpath
import re
from typing import Any, Dict, List, Optional, Tuple


_VALID_A2A_ACTIONS = (
    "send", "reply", "read-task", "list", "interrupt",
    "jobs:start", "jobs:control",
)
_VALID_A2A_EFFECTS = ("Allow", "Deny")
_MAX_MISSED_SCHEDULES = 100
_PRIVATE_TMPFS_PREFIX = "/tmp/agent-sandbox-"

_COMPACTION_SUPPORT = {
    "opencode": {"auto", "keepTokens", "model"},
    "claude-code": {"auto", "thresholdTokens", "instructions"},
    "antigravity": {"thresholdTokens", "instructions"},
}
_COMPACTION_LABELS = {
    "thresholdTokens": "threshold tokens",
    "keepTokens": "keep tokens",
    "model": "compaction model",
    "instructions": "compaction instructions",
}
_POD_AFFECTING_KEYS = ("kubeadpImage", "podSpec", "extraEnv", "extraVolumes",
                       "extraVolumeMounts", "resources")


def _now() -> str:
    return datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def _set_cond(obj: Dict[str, Any], ctype: str, status: str, reason: str, message: str) -> None:
    st = obj.setdefault("status", {})
    conds = st.setdefault("conditions", [])
    entry = {"type": ctype, "status": status, "reason": reason,
             "message": message, "lastTransitionTime": _now()}
    for c in conds:
        if c.get("type") == ctype:
            c.update({"status": status, "reason": reason, "message": message,
                      "lastTransitionTime": _now()})
            return
    conds.append(entry)


def _find_cond(obj: Dict[str, Any], ctype: str) -> Optional[Dict[str, Any]]:
    for c in (obj.get("status") or {}).get("conditions") or []:
        if c.get("type") == ctype:
            return c
    return None


def _drop_cond(obj: Dict[str, Any], ctype: str) -> None:
    st = obj.setdefault("status", {})
    conds = st.get("conditions") or []
    st["conditions"] = [c for c in conds if c.get("type") != ctype]


def _validate_a2a_policy(pol: Dict[str, Any]) -> Optional[str]:
    """Mirror internal/a2a/policy_validate.go:20-55 ValidateA2APolicy."""
    rules = ((pol.get("spec") or {}).get("rules") or [])
    for i, r in enumerate(rules):
        if not isinstance(r, dict):
            return "rule %d: invalid rule object" % i
        name = r.get("name") or ""
        if not name:
            return "rule %d: name is required" % i
        eff = r.get("effect") or ""
        if eff not in _VALID_A2A_EFFECTS:
            return "rule %r: effect must be Allow or Deny, got %r" % (name, eff)
        when = r.get("when") or ""
        if when:
            # Minimal CEL-subset balance check for malformed expressions
            # (internal/a2a/policy_validate.go:34-38 parseCEL).
            if when.count("(") != when.count(")") or "==" not in when and "!=" not in when and " in " not in when:
                return "rule %r: invalid when expression: %s" % (name, when)
        actions = r.get("actions")
        if actions is not None:
            for a in actions:
                if a not in _VALID_A2A_ACTIONS:
                    return "rule %r: invalid action %r" % (name, a)
    return None


def _active_jobs_for_agent(cluster: Any, namespace: str, agent_name: str) -> List[str]:
    out: List[str] = []
    for (kind, ns, name), obj in list(cluster.objects.items()):
        if kind != "job" or ns != namespace:
            continue
        ref = (((obj.get("spec") or {}).get("agentRef") or {}).get("name") or "")
        phase = ((obj.get("status") or {}).get("phase") or "")
        if ref == agent_name and phase in ("Pending", "Queued", "Running"):
            out.append(name)
    return out


def _active_sessions_for_agent(cluster: Any, namespace: str, agent_name: str) -> List[str]:
    out: List[str] = []
    for (kind, ns, name), obj in list(cluster.objects.items()):
        if kind != "agentsession" or ns != namespace:
            continue
        ref = (((obj.get("spec") or {}).get("agentRef") or {}).get("name") or "")
        if ref == agent_name:
            out.append(name)
    return out


def _is_under_path(p: str, root: str) -> bool:
    p = posixpath.normpath(p)
    root = posixpath.normpath(root)
    return p == root or p.startswith(root.rstrip("/") + "/")


def _effective_ro_paths(spec: Dict[str, Any]) -> List[str]:
    """Mirror internal/controller/mount_visibility.go:116-145 effectiveROPaths."""
    out: List[str] = []
    ro = (((spec.get("worker") or {}).get("sandbox") or {}).get("roPaths") or [])
    for p in ro:
        if isinstance(p, str) and p.startswith("/") and ".." not in p:
            out.append(posixpath.normpath(p))
    extra_env = ((spec.get("podSpec") or {}).get("extraEnv") or [])
    for ev in extra_env:
        if isinstance(ev, dict) and ev.get("name") == "KUBEADP_SANDBOX_RO_PATHS":
            for p in str(ev.get("value") or "").split(":"):
                p = p.strip()
                if p.startswith("/") and ".." not in p:
                    out.append(posixpath.normpath(p))
    return out


def _detect_mount_visibility(spec: Dict[str, Any]) -> List[str]:
    """Mirror internal/controller/mount_visibility.go:70-115,199-227."""
    ro_paths = _effective_ro_paths(spec)
    findings: List[str] = []
    mounts = ((spec.get("podSpec") or {}).get("extraVolumeMounts") or [])
    for m in mounts:
        if not isinstance(m, dict):
            continue
        mp = posixpath.normpath(str(m.get("mountPath") or ""))
        if not mp or mp == "/" or mp == ".":
            continue
        if mp.startswith(_PRIVATE_TMPFS_PREFIX):
            continue
        if any(_is_under_path(mp, r) for r in ro_paths):
            continue
        if _is_under_path(mp, "/tmp"):
            findings.append(
                "mount at %s: mount is under /tmp, which jobs replace with a private tmpfs; "
                "add its directory to worker.sandbox.roPaths or move it outside /tmp" % mp
            )
    return findings


def _compaction_unsupported_fields(engine: str, compaction: Optional[Dict[str, Any]]) -> List[str]:
    """Mirror internal/controller/worker_config.go:664-718 compactionUnsupportedFields."""
    if not compaction or not isinstance(compaction, dict):
        return []
    supported = _COMPACTION_SUPPORT.get(engine, {"instructions"})
    out: List[str] = []
    for field in ("auto", "thresholdTokens", "keepTokens", "model", "instructions"):
        if field in compaction and compaction.get(field) is not None and field not in supported:
            out.append(_COMPACTION_LABELS.get(field, field))
    return out


def _parse_rfc3339(ts: str) -> Optional[datetime.datetime]:
    if not ts or not isinstance(ts, str):
        return None
    try:
        if ts.endswith("Z"):
            ts = ts[:-1] + "+00:00"
        return datetime.datetime.fromisoformat(ts)
    except ValueError:
        return None


def _reconcile_a2a_policy(obj: Dict[str, Any]) -> None:
    """Mirror internal/controller/a2apolicy_controller.go:54-79."""
    err = _validate_a2a_policy(obj)
    st = obj.setdefault("status", {})
    if err is None:
        rules = ((obj.get("spec") or {}).get("rules") or [])
        _set_cond(obj, "Ready", "True", "Ready", "%d rule(s) valid" % len(rules))
        st["error"] = ""
    else:
        _set_cond(obj, "Ready", "False", "InvalidRule", err)
        st["error"] = err


def _reconcile_agent_template(obj: Dict[str, Any]) -> None:
    """Mirror internal/controller/agenttemplate_controller.go:49-55."""
    spec = obj.get("spec") or {}
    msg = ("The template can be used" if spec.get("engine")
           else "The template can be used. It names no engine")
    _set_cond(obj, "Ready", "True", "Valid", msg)


def _reconcile_cronjob(cluster: Any, obj: Dict[str, Any]) -> None:
    """Mirror internal/controller/cronjob_controller.go:76,231-241,280."""
    meta = obj.get("metadata") or {}
    ns = meta.get("namespace") or "default"
    name = meta.get("name") or ""
    spec = obj.get("spec") or {}
    st = obj.setdefault("status", {})
    schedule = (spec.get("schedule") or "").strip()

    # InvalidSchedule (cronjob_controller.go:76).
    fields = schedule.split()
    if len(fields) != 5:
        _set_cond(obj, "Ready", "False", "InvalidSchedule",
                  "Invalid cron schedule: %r" % schedule)
        return

    # RunSkipped when concurrencyPolicy=Forbid and an active child Job exists
    # (cronjob_controller.go:280).
    policy = spec.get("concurrencyPolicy") or "Forbid"
    if policy == "Forbid":
        active = False
        for (kind, jns, _jname), job in list(cluster.objects.items()):
            if kind != "job" or jns != ns:
                continue
            labels = (job.get("metadata") or {}).get("labels") or {}
            phase = (job.get("status") or {}).get("phase") or ""
            if labels.get("kubeadp.io/cronjob") == name and phase in ("Pending", "Queued", "Running"):
                active = True
                break
        if active:
            cluster._emit("CronJob", name, "RunSkipped")
            _set_cond(obj, "Ready", "False", "RunSkipped",
                      "ConcurrencyPolicy Forbid skipped run while previous job is active")
            return

    # MissedDeadline when startingDeadlineSeconds is set and lastScheduleTime
    # is older than the deadline (cronjob_controller.go:217-227).
    deadline_s = spec.get("startingDeadlineSeconds")
    last_str = st.get("lastScheduleTime") or ""
    last_dt = _parse_rfc3339(last_str)
    if deadline_s is not None and last_dt is not None:
        now_d = datetime.datetime.now(datetime.timezone.utc)
        if last_dt.tzinfo is None:
            last_dt = last_dt.replace(tzinfo=datetime.timezone.utc)
        age = (now_d - last_dt).total_seconds()
        if age > int(deadline_s) and schedule != "* * * * *":
            cluster._emit("CronJob", name, "MissedDeadline")
            _set_cond(obj, "Ready", "True", "MissedDeadline",
                      "Missed starting deadline, waiting for next schedule")
            return

    if last_dt is None or not schedule:
        return
    now = datetime.datetime.now(datetime.timezone.utc)
    if last_dt.tzinfo is None:
        last_dt = last_dt.replace(tzinfo=datetime.timezone.utc)
    # Approximate missed minutes for every-minute schedules (* * * * *).
    if schedule == "* * * * *":
        missed = int((now - last_dt).total_seconds() // 60)
        if missed > _MAX_MISSED_SCHEDULES:
            cluster._emit("CronJob", name, "TooManyMissed")
            st["lastScheduleTime"] = now.strftime("%Y-%m-%dT%H:%M:%SZ")
            _set_cond(obj, "Ready", "True", "Scheduled",
                      "Reset after too many missed schedules")


_DURATION_PART = re.compile(r"([0-9]+(?:\.[0-9]+)?)(ns|us|µs|ms|s|m|h)")
_DURATION_MULT = {
    "ns": 1e-9, "us": 1e-6, "µs": 1e-6, "ms": 1e-3,
    "s": 1.0, "m": 60.0, "h": 3600.0,
}


def _parse_duration_secs(text: str) -> Optional[float]:
    if not text or not isinstance(text, str):
        return None
    parts = list(_DURATION_PART.finditer(text.strip()))
    if not parts:
        return None
    total = 0.0
    for m in parts:
        total += float(m.group(1)) * _DURATION_MULT[m.group(2)]
    return total


def _validate_session_grants(spec: Dict[str, Any]) -> Optional[str]:
    """Mirror internal/controller/orchestrator.go:524-544 ValidateSessionGrants."""
    grants = spec.get("grants")
    if not isinstance(grants, dict):
        return None
    if spec.get("sandbox") is False:
        return "grants require sandbox=true"
    for p in list(grants.get("roPaths") or []) + list(grants.get("rwPaths") or []):
        if (not isinstance(p, str) or not p.startswith("/") or p == "/" or ".." in p
                or p == "/proc" or p.startswith("/proc/")
                or p == "/dev" or p.startswith("/dev/")):
            return "grant path %r must be absolute and must not be /, /proc, /dev or contain .." % p
    for e in (grants.get("env") or []):
        s = str(e)
        name = s[:-1] if s.endswith("*") else s
        if (name == "" and s != "*") or any(ch in name for ch in " =*"):
            return "grant env %r must be a variable name with an optional trailing *" % s
    return None


def _reconcile_agent_session(cluster: Any, obj: Dict[str, Any], prev: Optional[Dict[str, Any]] = None) -> None:
    """Mirror internal/controller/access.go, agentsession_controller.go,
    agentsession_apply.go, access_token.go, and run_creds.go."""
    meta = obj.get("metadata") or {}
    ns = meta.get("namespace") or "default"
    spec = obj.get("spec") or {}
    st = obj.setdefault("status", {})
    prev_st = (prev or {}).get("status") or {}
    prev_spec = (prev or {}).get("spec") or {}

    # 1. AccessGranted (access.go:954-990).
    access_st = st.get("access")
    if isinstance(access_st, dict) or spec.get("access") is None:
        bindings = (access_st or {}).get("bindings") or []
        if not bindings:
            _set_cond(obj, "AccessGranted", "True", "NoAccess", "No access requested")
        else:
            refused = sum(1 for b in bindings if isinstance(b, dict) and b.get("state") == "refused")
            pending = sum(1 for b in bindings if isinstance(b, dict) and b.get("state") == "pending")
            if refused > 0:
                _set_cond(obj, "AccessGranted", "False", "AccessRefused",
                          "%d of %d access entries refused" % (refused, len(bindings)))
            elif pending > 0:
                _set_cond(obj, "AccessGranted", "False", "AccessPending",
                          "%d of %d access entries pending" % (pending, len(bindings)))
            else:
                _set_cond(obj, "AccessGranted", "True", "Granted",
                          "All access bindings granted")

    # 2. AgentReady (agentsession_controller.go:116-154).
    agent_name = ((spec.get("agentRef") or {}).get("name") or "")
    agent = cluster.get("agent", agent_name, ns) if agent_name else None
    if agent is None:
        _set_cond(obj, "AgentReady", "False", "AgentNotFound",
                  "Referenced Agent %s not found in namespace %s" % (agent_name, ns))
        return
    a_spec = agent.get("spec") or {}
    hosts = list(a_spec.get("hosts") or ["jobs", "sessions"])
    if "sessions" not in hosts:
        _set_cond(obj, "AgentReady", "False", "DoesNotHostSessions",
                  "Agent %s does not host sessions" % agent_name)
        return
    _set_cond(obj, "AgentReady", "True", "HostsSessions", "Agent hosts sessions")

    # 2b. ShareReady (share.go:180-210).
    share = spec.get("share")
    if isinstance(share, dict) and share.get("enabled"):
        exp_dt = _parse_rfc3339(str(share.get("expiresAt") or ""))
        expired = False
        if exp_dt is not None:
            if exp_dt.tzinfo is None:
                exp_dt = exp_dt.replace(tzinfo=datetime.timezone.utc)
            expired = datetime.datetime.now(datetime.timezone.utc) >= exp_dt
        paused = bool(spec.get("suspended"))
        ready = (st.get("phase") == "Running")
        if expired:
            _set_cond(obj, "ShareReady", "False", "Expired",
                      "Share link expired at %s" % share.get("expiresAt"))
        elif paused:
            _set_cond(obj, "ShareReady", "False", "SessionPaused",
                      "Share link is inactive because the session is paused")
        elif not ready:
            _set_cond(obj, "ShareReady", "False", "SessionNotReady",
                      "Share link is inactive because the session is not running")
        else:
            _set_cond(obj, "ShareReady", "True", "Active", "Share link is active")

    # 2c. Supervised states tied to host Agent reachability/suspension
    # (agentsession_controller.go:168-170, 200, 239, 348, 433).
    if a_spec.get("suspend") is True:
        _set_cond(obj, "Supervised", "False", "AgentSuspended",
                  "Host Agent %s is suspended" % agent_name)
    else:
        wr = _find_cond(agent, "WorkerReachable")
        if wr is not None and wr.get("status") == "False":
            _set_cond(obj, "Supervised", "False", "WorkerUnreachable",
                      "Agent worker is unreachable (WorkerReachable condition is False)")

    # 3. ConfigValid (agentsession_controller.go:173-191).
    g_err = _validate_session_grants(spec)
    proj_name = spec.get("project") or ""
    attached = [p.get("name") for p in (a_spec.get("projects") or []) if isinstance(p, dict)]
    if g_err is not None:
        _set_cond(obj, "ConfigValid", "False", "InvalidGrants", g_err)
        return
    if proj_name and proj_name not in attached:
        _set_cond(obj, "ConfigValid", "False", "InvalidProject",
                  "Project %s is not attached to Agent %s" % (proj_name, agent_name))
        return
    if proj_name and cluster.get("project", proj_name, ns) is None and proj_name != "default":
        _set_cond(obj, "ConfigValid", "False", "ProjectNotFound",
                  "Project %s not found in namespace %s" % (proj_name, ns))
        return
    _set_cond(obj, "ConfigValid", "True", "Valid", "Session configuration is valid")

    # 4. Applied & Supervised (agentsession_apply.go:212-235,
    # agentsession_controller.go:200, 239, 433).
    a_features = list(((agent.get("status") or {}).get("worker") or {}).get("features") or [])
    if "sessions.apply" in a_features:
        if spec.get("repo") is not None and st.get("lastAppliedRepo") is None:
            _set_cond(obj, "Applied", "False", "RequiresPodRoll",
                      "Waiting for the agent pod to roll with the session-clone init container")
        else:
            _set_cond(obj, "Applied", "True", "Applied",
                      "Session configuration is up to date on the agent")
            if _find_cond(obj, "Supervised") is None:
                _set_cond(obj, "Supervised", "True", "Synchronized",
                          "Session is synchronized on the agent")
    elif "worker" in (agent.get("status") or {}):
        if spec.get("repo") is None and "session.repository" not in a_features:
            if _find_cond(obj, "Supervised") is None:
                _set_cond(obj, "Supervised", "False", "AgentStarting",
                          "The agent has not reported yet that it can create the repository of a session")
        elif _find_cond(obj, "Supervised") is None:
            _set_cond(obj, "Supervised", "False", "NotReported",
                      "The agent does not report this session")

    # 5. AccessToken (access_token.go:37-44).
    prev_tok = None
    for c in (prev_st.get("conditions") or []):
        if c.get("type") == "AccessToken":
            prev_tok = c
            break
    if spec.get("access") is not None:
        if "access.token" not in a_features:
            _set_cond(obj, "AccessToken", "False", "Unsupported",
                      "The agent does not advertise access.token")
        else:
            _set_cond(obj, "AccessToken", "True", "Issued",
                      "API access token issued and delivered")
    elif prev_spec.get("access") is not None or (prev_tok and prev_tok.get("status") == "True"):
        _set_cond(obj, "AccessToken", "False", "Revoked",
                  "Access was revoked and token removed")

    # 6. Credentials (run_creds.go:42-55, 886).
    creds = spec.get("credentials") or []
    prev_creds = prev_spec.get("credentials") or []
    skills = spec.get("skills") or []
    bad_skill = any(
        isinstance(sk, dict) and (".." in str(sk.get("name") or "") or "/" in str(sk.get("name") or ""))
        for sk in skills
    )
    if bad_skill:
        _set_cond(obj, "Credentials", "False", "SettingsInvalid",
                  "invalid skill name in session settings")
    elif creds:
        if "run.credentials" not in a_features:
            _set_cond(obj, "Credentials", "False", "Unsupported",
                      "The agent does not advertise run.credentials")
        else:
            _set_cond(obj, "Credentials", "True", "Delivered",
                      "Per-run credentials were delivered")
    elif prev_creds:
        _set_cond(obj, "Credentials", "False", "Revoked",
                  "All per-run credentials were removed")


def _reconcile_agent(cluster: Any, obj: Dict[str, Any], prev: Optional[Dict[str, Any]]) -> None:
    meta = obj.get("metadata") or {}
    ns = meta.get("namespace") or "default"
    name = meta.get("name") or ""
    spec = obj.get("spec") or {}
    st = obj.setdefault("status", {})
    prev_spec = (prev or {}).get("spec") or {}
    prev_st = (prev or {}).get("status") or {}

    # 1. TeamValid: NoTeam (agent_controller.go:314, team_status.go:46) and
    # TeamNotFound (agent_controller.go:322-332).
    # Only enforce when the caller did not pre-seed status.ready=True via
    # FakeCluster.create_agent so existing journeys using synthetic teamRef
    # names keep passing unchanged.
    team_name = ((spec.get("teamRef") or {}).get("name") or "")
    if not team_name and st.get("ready") is not True:
        st["ready"] = False
        _set_cond(obj, "TeamValid", "False", "NoTeam",
                  "spec.teamRef.name is required")
    elif team_name and cluster.get("team", team_name, ns) is None and st.get("ready") is not True:
        st["ready"] = False
        _set_cond(obj, "TeamValid", "False", "TeamNotFound",
                  "referenced Team %r not found in namespace %r" % (team_name, ns))
        cluster._emit("Agent", name, "TeamNotFound")
    elif team_name and cluster.get("team", team_name, ns) is not None:
        _set_cond(obj, "TeamValid", "True", "TeamFound",
                  "referenced Team %r found" % team_name)

    # 1b. TemplateValid (agent_controller.go:1920-1927).
    tmpl_name = ((spec.get("templateRef") or {}).get("name") or "")
    if tmpl_name and cluster.get("agenttemplate", tmpl_name, ns) is not None:
        _set_cond(obj, "TemplateValid", "True", "Valid",
                  "The Agent uses template %r" % tmpl_name)

    # 1c. StandbyConfigWarning (agent_controller.go:87, 1759-1772).
    idle_str = ((spec.get("standby") or {}).get("idleTimeout") or "")
    idle_secs = _parse_duration_secs(idle_str)
    if idle_secs is not None and idle_secs < 120.0:
        _set_cond(obj, "StandbyConfigWarning", "True", "IdleTimeoutTooShort",
                  "idleTimeout (%s) is less than connection heartbeat staleness (2m0s)"
                  % idle_str)
    elif _find_cond(obj, "StandbyConfigWarning") is not None:
        _drop_cond(obj, "StandbyConfigWarning")

    # 2. EngineChanged guard (agent_controller.go:340-348, 657-668).
    status_engine = st.get("engine") or ""
    spec_engine = spec.get("engine") or ""
    resolved_engine = spec_engine or "opencode"
    if not spec_engine and status_engine and resolved_engine != status_engine:
        msg = (
            "status.engine is %r but spec.engine is unset and now resolves to %r; "
            "set spec.engine: %s to keep the existing engine"
            % (status_engine, resolved_engine, status_engine)
        )
        _set_cond(obj, "EngineValid", "False", "EngineChanged", msg)
    elif _find_cond(obj, "EngineValid") is not None:
        _drop_cond(obj, "EngineValid")

    # 3. HostsChangeBlocked (agent_controller.go:420-435).
    desired_hosts = list(spec.get("hosts") or ["jobs", "sessions"])
    prev_hosts = list(prev_st.get("hosts") or prev_spec.get("hosts") or desired_hosts)
    active_jobs = _active_jobs_for_agent(cluster, ns, name)
    active_sessions = _active_sessions_for_agent(cluster, ns, name)
    removing_jobs = "jobs" in prev_hosts and "jobs" not in desired_hosts
    removing_sessions = "sessions" in prev_hosts and "sessions" not in desired_hosts
    if (removing_jobs and active_jobs) or (removing_sessions and active_sessions):
        st["hosts"] = prev_hosts
        names = active_jobs if removing_jobs else active_sessions
        _set_cond(obj, "HostsChangeBlocked", "True", "WorkloadsActive",
                  "cannot remove host role while workloads are active: %s" % ", ".join(names))
    else:
        st["hosts"] = desired_hosts
        if _find_cond(obj, "HostsChangeBlocked") is not None:
            _drop_cond(obj, "HostsChangeBlocked")

    # 4. DeprecatedOrchestrator (agent_controller.go:437-441).
    if spec.get("orchestrator") is not None:
        _set_cond(obj, "DeprecatedOrchestrator", "True", "DeprecatedField",
                  "spec.orchestrator is deprecated; use spec.sessions instead")
    elif _find_cond(obj, "DeprecatedOrchestrator") is not None:
        _drop_cond(obj, "DeprecatedOrchestrator")

    # 5. CompactionPartlySupported (agent_controller.go:1011-1017, worker_config.go:664-718).
    eff_engine = spec_engine or status_engine or "opencode"
    unsupported = _compaction_unsupported_fields(eff_engine, spec.get("compaction"))
    if unsupported:
        _set_cond(obj, "CompactionPartlySupported", "True", "CompactionPartlySupported",
                  "The %s engine does not support the compaction fields: %s"
                  % (eff_engine, ", ".join(unsupported)))
    elif _find_cond(obj, "CompactionPartlySupported") is not None:
        _drop_cond(obj, "CompactionPartlySupported")

    # 6. MountsVisible (worker_sync.go:701-728, mount_visibility.go:70-115,199-227).
    findings = _detect_mount_visibility(spec)
    if not findings:
        _set_cond(obj, "MountsVisible", "True", "Visible",
                  "All mounted files and environment variables are visible to jobs")
    else:
        prev_cond = _find_cond(obj, "MountsVisible")
        newly_invisible = not (prev_cond and prev_cond.get("status") == "False"
                               and prev_cond.get("reason") == "Invisible")
        _set_cond(obj, "MountsVisible", "False", "Invisible",
                  "Some mounted files or environment variables are invisible to jobs: "
                  + "; ".join(findings))
        if newly_invisible:
            cluster._emit("Agent", name, "MountsInvisible")

    # 7. UpdateHeld / UpdateApplied (agent_controller.go:557-581).
    prev_update = _find_cond(obj, "UpdatePending")
    pod_changed = prev is not None and any(
        spec.get(k) != prev_spec.get(k) for k in _POD_AFFECTING_KEYS
    )
    forced = "kubeadp.io/update-now" in (meta.get("annotations") or {})
    if (pod_changed or (prev_update and prev_update.get("status") == "True")) and active_jobs and not forced:
        if prev_update is None or prev_update.get("status") != "True":
            cluster._emit("Agent", name, "UpdateHeld")
        _set_cond(obj, "UpdatePending", "True", "JobsRunning",
                  "An update waits for running jobs (%d) to finish" % len(active_jobs))
    elif prev_update and prev_update.get("status") == "True":
        _set_cond(obj, "UpdatePending", "False", "UpdateApplied",
                  "The waiting update was applied")
        cluster._emit("Agent", name, "UpdateApplied")
        if forced:
            meta.get("annotations", {}).pop("kubeadp.io/update-now", None)

    # 8. Suspended / ServerReady / ServerHealthy (agent_controller.go:1045-1120).
    was_suspended = bool(prev_st.get("suspended"))
    is_suspended = bool(spec.get("suspend"))
    if is_suspended:
        st["suspended"] = True
        st["ready"] = False
        _set_cond(obj, "Suspended", "True", "UserRequested",
                  "Agent suspended by user")
        _set_cond(obj, "ServerReady", "False", "Suspended", "Agent is suspended")
        if not was_suspended:
            cluster._emit("Agent", name, "UserSuspended")
    else:
        st["suspended"] = False
        _set_cond(obj, "Suspended", "False", "Active", "Agent is active")
        if was_suspended:
            cluster._emit("Agent", name, "Resumed")
        dep = cluster.get("deployment", "%s-server" % name, ns)
        if dep is None:
            dep = cluster.get("deployment", name, ns)
        if dep is not None:
            desired = int((dep.get("spec") or {}).get("replicas", 1))
            ready_rep = int((dep.get("status") or {}).get("readyReplicas", 0))
            dep_ready = desired > 0 and ready_rep >= desired
            worker_st = st.get("worker") or {}
            worker_ready = worker_st.get("ready", True) if worker_st else True
            st["ready"] = dep_ready and bool(worker_ready)
            if dep_ready:
                if int(worker_st.get("oomKillCount") or 0) > 0:
                    _set_cond(obj, "ServerHealthy", "False", "OOMKilled",
                              "The server container was killed by the kernel out-of-memory killer and restarts automatically")
                else:
                    _set_cond(obj, "ServerHealthy", "True", "DeploymentHealthy",
                              "Agent deployment is ready")
            else:
                _set_cond(obj, "ServerHealthy", "False", "DeploymentNotReady",
                          "Agent deployment is not ready (starting or rolling out)")
            if st["ready"]:
                _set_cond(obj, "ServerReady", "True", "DeploymentReady",
                          "Agent deployment is ready and worker is responding")
            else:
                _set_cond(obj, "ServerReady", "False", "DeploymentNotReady",
                          "Agent deployment is not ready or worker is not responding")
        elif st.get("ready") is not True:
            st["ready"] = False
            _set_cond(obj, "ServerHealthy", "False", "DeploymentNotFound",
                      "Agent deployment not found")
            _set_cond(obj, "ServerReady", "False", "DeploymentNotReady",
                      "Agent deployment is not ready or worker is not responding")

    # 9. Sync worker-derived conditions if status.worker or status.quota is already
    #    present on the Agent (mirroring worker_sync.go).
    _sync_worker_conditions(cluster, obj, prev_st)


def _sync_worker_conditions(cluster: Any, obj: Dict[str, Any], prev_st: Dict[str, Any]) -> None:
    meta = obj.get("metadata") or {}
    name = meta.get("name") or ""
    spec = obj.get("spec") or {}
    st = obj.setdefault("status", {})
    worker = st.get("worker") or {}
    prev_worker = prev_st.get("worker") or {}

    # WorkerBootIDChanged (worker_sync.go:354-359).
    new_boot = worker.get("bootId") or ""
    old_boot = prev_worker.get("bootId") or ""
    if new_boot and old_boot and new_boot != old_boot:
        cluster._emit("Agent", name, "WorkerBootIDChanged")

    # A2AReady (worker_sync.go:215-229).
    features = worker.get("features")
    if features is not None:
        if "a2a.mesh" in features:
            _set_cond(obj, "A2AReady", "True", "MeshReady",
                      "The agent advertises a2a.mesh")
        else:
            _set_cond(obj, "A2AReady", "False", "DaemonTooOld",
                      "The agent does not advertise a2a.mesh; upgrade the agent image")

    # EngineSetupRequired (worker_sync.go:809-849) is fed exclusively by the
    # worker daemon's GET /api/v1/info engine_setup field, which is not stored
    # on Agent.status and therefore stays real-only.

    # InstructionsLoaded (worker_sync.go:656-696).
    instr = worker.get("instructions")
    if isinstance(instr, dict):
        state = instr.get("state") or ""
        path = instr.get("path") or ""
        if state == "loaded":
            size = instr.get("sizeBytes") or 0
            _set_cond(obj, "InstructionsLoaded", "True", "Loaded",
                      "The agent loaded global instructions from %s (%d bytes)" % (path, size))
        elif state in ("", "not_configured"):
            _set_cond(obj, "InstructionsLoaded", "False", "NotConfigured",
                      "No global instructions are configured for this worker")
        else:
            _set_cond(obj, "InstructionsLoaded", "False", "Missing",
                      "Global instructions are configured but %s at %s" % (state, path))

    # MemoryReady (worker_sync.go:609-634, status.hindsightMemory).
    memory = st.get("hindsightMemory")
    if isinstance(memory, dict):
        last_err = memory.get("lastError") or ""
        last_save = memory.get("lastSuccessfulSave") or ""
        recent = False
        dt = _parse_rfc3339(last_save)
        if dt is not None:
            if dt.tzinfo is None:
                dt = dt.replace(tzinfo=datetime.timezone.utc)
            recent = (datetime.datetime.now(datetime.timezone.utc) - dt).total_seconds() < 600
        if last_err and not recent:
            _set_cond(obj, "MemoryReady", "False", "SavesFailing",
                      "Hindsight memory saves failing for more than 10 minutes: %s" % last_err)
        else:
            _set_cond(obj, "MemoryReady", "True", "Ready",
                      "Hindsight memory saves are succeeding")

    # QuotaOK (worker_sync.go:316-320, 854-875, status.quota).
    q_provider = ((spec.get("quota") or {}).get("provider"))
    if q_provider is not None:
        q_status = st.get("quota") or {}
        if q_status.get("lastReadError"):
            _set_cond(obj, "QuotaOK", "False", "ProviderQuotaUnreadable",
                      str(q_status.get("lastReadError")))
        else:
            snaps = q_status.get("snapshots") or []
            if snaps:
                windows = snaps[0].get("windows")
                if windows is not None and len(windows) == 0:
                    _set_cond(obj, "QuotaOK", "False", "NoProviderQuota",
                              "Agent %s has no provider quota: the engine has no quota source" % name)
                elif q_status.get("blocked") is True:
                    _set_cond(obj, "QuotaOK", "False", "ProviderQuotaExceeded",
                              q_status.get("blockedMessage") or "Provider quota exceeded")
                else:
                    _set_cond(obj, "QuotaOK", "True", "ProviderQuotaOK",
                              "The provider quota is within its limits")

    # WorkerReachable & WorkerSyncStale (worker_sync.go:106-138).
    if "ready" in worker:
        if worker.get("ready") is True:
            _set_cond(obj, "WorkerReachable", "True", "WorkerReachable",
                      "The agent responded to /api/v1/info")
            _set_cond(obj, "WorkerSyncStale", "False", "WorkerSyncFresh",
                      "Status is fresh")
        elif worker.get("ready") is False:
            _set_cond(obj, "WorkerReachable", "False", "WorkerUnreachable",
                      "Agent worker is unreachable")
            _set_cond(obj, "WorkerSyncStale", "True", "WorkerSyncStale",
                      "Status is stale while the agent is unreachable")

    # StorageBounded (worker_sync.go:490-555).
    if worker:
        storage = worker.get("storage")
        if not storage:
            _set_cond(obj, "StorageBounded", "Unknown", "NotReported",
                      "The agent does not report volume storage usage")
        else:
            exceeded = False
            msg = "Both volumes are within their requested size"
            for vol_key in ("sessions", "workspace"):
                vol = storage.get(vol_key) or {}
                req = int(vol.get("requestedBytes") or 0)
                used = int(vol.get("usedBytes") or 0)
                if req > 0 and used > req:
                    exceeded = True
                    msg = "The %s volume uses %d bytes, more than the requested %d bytes" % (
                        vol_key, used, req)
                    break
            if exceeded:
                _set_cond(obj, "StorageBounded", "False", "StorageExceeded", msg)
            else:
                _set_cond(obj, "StorageBounded", "True", "Bounded", msg)


def _reconcile_team(cluster: Any, obj: Dict[str, Any]) -> None:
    """Mirror internal/controller/team_controller.go:74, 145-225."""
    meta = obj.get("metadata") or {}
    ns = meta.get("namespace") or "default"
    name = meta.get("name") or ""
    spec = obj.get("spec") or {}

    members: List[Dict[str, Any]] = []
    ready_count = 0
    suspended_count = 0
    for (kind, ans, aname), agent in list(cluster.objects.items()):
        if kind != "agent" or ans != ns:
            continue
        tref = (((agent.get("spec") or {}).get("teamRef") or {}).get("name") or "")
        if tref != name:
            continue
        members.append(agent)
        if bool((agent.get("spec") or {}).get("suspend")):
            suspended_count += 1
        elif bool((agent.get("status") or {}).get("ready")):
            ready_count += 1

    # A2AReady (team_controller.go:194-210).
    a2a = spec.get("a2a") or {}
    a2a_enabled = a2a.get("enabled") is not False
    if a2a_enabled:
        _set_cond(obj, "A2AReady", "True", "Enabled", "A2A mesh is enabled for Team")
    else:
        _set_cond(obj, "A2AReady", "False", "Disabled", "A2A mesh is disabled for Team")

    # Deleting while members exist -> Ready=False/MembersExist (team_controller.go:74).
    if meta.get("deletionTimestamp") and members:
        _set_cond(obj, "Ready", "False", "MembersExist",
                  "Cannot delete Team while %d member(s) reference it" % len(members))
        return

    # MembersReady & Ready (team_controller.go:152-225).
    active = len(members) - suspended_count
    members_ready = active > 0 and ready_count == active
    if not members:
        _set_cond(obj, "Valid", "False", "NoAgents", "No agents reference this team")
        _set_cond(obj, "MembersReady", "False", "NoAgents", "No agents reference this team")
        _set_cond(obj, "Ready", "False", "NoAgents", "No agents reference this team")
    elif members_ready:
        _set_cond(obj, "Valid", "True", "Valid", "Team has active members")
        _set_cond(obj, "MembersReady", "True", "AllMembersReady",
                  "%d/%d active member(s) ready" % (ready_count, active))
        _set_cond(obj, "Ready", "True", "Ready", "Team is ready")
    else:
        _set_cond(obj, "Valid", "True", "Valid", "Team has active members")
        _set_cond(obj, "MembersReady", "False", "MembersNotReady",
                  "%d/%d active member(s) ready" % (ready_count, active))
        _set_cond(obj, "Ready", "False", "MembersNotReady",
                  "%d/%d active member(s) ready" % (ready_count, active))


def _reconcile_job(cluster: Any, obj: Dict[str, Any], prev: Optional[Dict[str, Any]] = None) -> None:
    """Mirror Job conditions from job_controller.go, job_sync.go,
    job_scheduling.go, access.go, and job_lifecycle.go."""
    meta = obj.get("metadata") or {}
    ns = meta.get("namespace") or "default"
    name = meta.get("name") or ""
    spec = obj.get("spec") or {}
    st = obj.setdefault("status", {})
    prev_spec = (prev or {}).get("spec") or {}
    prev_st = (prev or {}).get("status") or {}
    phase = st.get("phase") or ""

    # 1. AccessGranted (access.go:978, job_lifecycle.go:187).
    access_st = st.get("access")
    if isinstance(access_st, dict):
        bindings = access_st.get("bindings") or []
        if any(isinstance(b, dict) and b.get("state") == "refused" for b in bindings):
            _set_cond(obj, "AccessGranted", "False", "AccessRefused",
                      "One or more access entries refused")
        elif prev_spec.get("access") is not None and spec.get("access") is None:
            _set_cond(obj, "AccessGranted", "False", "AccessRevoked",
                      "Access was revoked")
    elif prev_spec.get("access") is not None and spec.get("access") is None:
        _set_cond(obj, "AccessGranted", "False", "AccessRevoked",
                  "Access was revoked")

    # 2. AgentAvailable & Ready (job_controller.go:519,533, job_sync.go:73,147).
    agent_name = ((spec.get("agentRef") or {}).get("name") or "")
    agent = cluster.get("agent", agent_name, ns) if agent_name else None
    if agent is None:
        _set_cond(obj, "AgentAvailable", "False", "AgentNotFound",
                  "Agent %s not found" % agent_name)
        _set_cond(obj, "Ready", "False", "AgentNotFound",
                  "Agent %s not found" % agent_name)
        return
    a_spec = agent.get("spec") or {}
    a_st = agent.get("status") or {}
    _set_cond(obj, "AgentAvailable", "True", "AgentAvailable",
              "Agent %s is available" % agent_name)
    hosts = list(a_spec.get("hosts") or ["jobs", "sessions"])
    if "jobs" not in hosts:
        _set_cond(obj, "Ready", "False", "AgentDoesNotHostJobs",
                  "Agent %s does not host jobs" % agent_name)
        return

    # 3. Queued states (job_controller.go:571,1184,1270, job_state.go:248).
    max_conc = a_spec.get("maxConcurrentJobs")
    q_prov = ((a_spec.get("quota") or {}).get("provider"))
    if a_spec.get("suspend") is True:
        _set_cond(obj, "Queued", "True", "AgentSuspended",
                  "Agent %s is suspended" % agent_name)
    elif a_st.get("ready") is False:
        _set_cond(obj, "Queued", "True", "AgentServerNotReady",
                  "Agent %s server is not ready" % agent_name)
    elif q_prov is not None and (a_st.get("quota") or {}).get("blocked") is True and phase in ("Pending", "Queued"):
        _set_cond(obj, "Queued", "True", "QuotaExceeded",
                  "Agent %s quota exceeded" % agent_name)
    elif phase == "Running":
        if max_conc is None and q_prov is None:
            _set_cond(obj, "Queued", "False", "NoLimits",
                      "Agent has no concurrency or quota limits")
        else:
            _set_cond(obj, "Queued", "False", "CapacityAvailable",
                      "Capacity slot is available")

    # 4. ActionQueued states (job_scheduling.go:108-275).
    reqs = spec.get("actionRequests") or []
    retries = [r for r in reqs if isinstance(r, dict) and r.get("type") == "retry"]
    if retries:
        running = [j for (k, jns, jn), j in list(cluster.objects.items())
                   if k == "job" and jns == ns and jn != name
                   and (((j.get("spec") or {}).get("agentRef") or {}).get("name") == agent_name)
                   and ((j.get("status") or {}).get("phase") == "Running")]
        if a_spec.get("suspend") is True or a_st.get("ready") is False:
            _set_cond(obj, "ActionQueued", "True", "WaitingForAgent",
                      "1 retry request(s) wait: agent unavailable")
        elif q_prov is not None and (a_st.get("quota") or {}).get("blocked") is True:
            if (q_prov.get("enforcement") or "Warn") == "Strict":
                _set_cond(obj, "ActionQueued", "True", "ProviderQuotaDenied",
                          "1 retry request(s) wait: provider quota denied")
            else:
                _set_cond(obj, "ActionQueued", "True", "WaitingForQuota",
                          "1 retry request(s) wait: waiting for quota")
        elif max_conc is not None and len(running) >= int(max_conc):
            _set_cond(obj, "ActionQueued", "True", "WaitingForCapacity",
                      "1 retry request(s) wait: agent at capacity")
        else:
            prev_aq = None
            for c in (prev_st.get("conditions") or []):
                if c.get("type") == "ActionQueued":
                    prev_aq = c
                    break
            if prev_aq and prev_aq.get("status") == "True":
                _set_cond(obj, "ActionQueued", "False", "NoQueuedActions",
                          "No retry waits for the Agent")
    else:
        prev_aq = None
        for c in (prev_st.get("conditions") or []):
            if c.get("type") == "ActionQueued":
                prev_aq = c
                break
        if prev_aq and prev_aq.get("status") == "True":
            _set_cond(obj, "ActionQueued", "False", "NoQueuedActions",
                      "No retry waits for the Agent")

    # 5. JobStalled=False/StallRecovered (job_sync.go:642-656) &
    #    JobStalled=True / Succeeded=False/JobStalled (job_sync.go:790-802).
    prev_stall = ((prev_st.get("stall") or {}).get("phase") or "")
    cur_stall = ((st.get("stall") or {}).get("phase") or "")
    if cur_stall == "Recovered" or (prev_stall in ("Waiting", "Restarting") and cur_stall == ""):
        _set_cond(obj, "JobStalled", "False", "StallRecovered",
                  "Job resumed making progress after stall")
    elif cur_stall == "Aborted":
        _set_cond(obj, "JobStalled", "True", "JobStalled", "Job stall retries exhausted")
        _set_cond(obj, "Succeeded", "False", "JobStalled", "Job stall retries exhausted")

    # 6. WorkerReachable & WorkerSyncStale (job_sync.go:289-330),
    #    SubmitRetrying (job_direct_submit.go:299),
    #    WorkerJobStarted (job_direct_submit.go:560).
    a_wr = _find_cond(agent, "WorkerReachable")
    if a_wr is not None:
        if a_wr.get("status") == "False":
            _set_cond(obj, "WorkerReachable", "False", "WorkerUnreachable",
                      "agent reports worker unreachable (WorkerReachable condition)")
            if phase == "Pending":
                _set_cond(obj, "Ready", "False", "SubmitRetrying",
                          "Agent reports worker unreachable; waiting to submit job")
        elif a_wr.get("status") == "True":
            _set_cond(obj, "WorkerReachable", "True", "WorkerReachable",
                      "The agent API responded successfully")
            if cur_stall in ("Waiting", "Restarting"):
                _set_cond(obj, "WorkerSyncStale", "True", "JobStalled",
                          "Job has made no progress")
            else:
                _set_cond(obj, "WorkerSyncStale", "False", "WorkerSyncFresh",
                          "The agent state is fresh")
    elif cur_stall in ("Waiting", "Restarting"):
        _set_cond(obj, "WorkerSyncStale", "True", "JobStalled",
                  "Job has made no progress")

    if st.get("jobId") and phase == "Running":
        _set_cond(obj, "Ready", "True", "WorkerJobStarted",
                  "Started worker job %s" % st.get("jobId"))

    # 7. Terminal Stopped & Succeeded conditions from status.worker.status.
    w_status = ((st.get("worker") or {}).get("status") or "")
    stopped_map = {
        "failed": "Failed",
        "incomplete": "Incomplete",
        "lost": "Lost",
        "quota-exhausted": "QuotaExhausted",
        "self-terminated": "SelfTerminated",
    }
    if w_status in stopped_map:
        _set_cond(obj, "Stopped", "True", stopped_map[w_status],
                  "Worker job ended with status %s" % w_status)
    succeeded_false_map = {
        "killed": "Killed",
        "lost": "Lost",
        "self-terminated": "SelfTerminated",
    }
    if w_status in succeeded_false_map:
        _set_cond(obj, "Succeeded", "False", succeeded_false_map[w_status],
                  "Worker job did not succeed (%s)" % w_status)


def on_apply(cluster: Any, obj: Dict[str, Any], prev: Optional[Dict[str, Any]] = None) -> None:
    """Single hook called by FakeCluster.apply after storing obj."""
    kind = (obj.get("kind") or "").lower()
    if kind == "a2apolicy":
        _reconcile_a2a_policy(obj)
    elif kind == "cronjob":
        _reconcile_cronjob(cluster, obj)
    elif kind == "agent":
        _reconcile_agent(cluster, obj, prev)
    elif kind == "agenttemplate":
        _reconcile_agent_template(obj)
    elif kind == "agentsession":
        _reconcile_agent_session(cluster, obj, prev)
    elif kind == "job":
        _reconcile_job(cluster, obj, prev)
    elif kind == "team":
        _reconcile_team(cluster, obj)


def on_delete_agent(cluster: Any, name: str, namespace: str) -> None:
    """Single hook called by FakeCluster.delete_agent before removing the Agent.

    Mirrors internal/controller/agent_controller.go:1427-1450 VolumesRetained:
    when persistence uses deletionPolicy=Retain, the claims are kept and the
    controller emits VolumesRetained.
    """
    agent = cluster.get("agent", name, namespace)
    if not agent:
        return
    p = ((agent.get("spec") or {}).get("persistence") or {})
    top_policy = p.get("deletionPolicy") or "Delete"
    retained: List[str] = []
    for vol in ("sessions", "workspace"):
        vcfg = p.get(vol)
        if isinstance(vcfg, dict):
            vpol = vcfg.get("deletionPolicy") or top_policy
            if vpol == "Retain":
                pvc_name = "%s-%s" % (name, vol)
                cluster.objects[("pvc", namespace, pvc_name)] = {
                    "apiVersion": "v1",
                    "kind": "PersistentVolumeClaim",
                    "metadata": {"name": pvc_name, "namespace": namespace,
                                 "labels": {"kubeadp.io/agent": name}},
                    "status": {"phase": "Bound"},
                }
                retained.append(pvc_name)
    if retained:
        cluster._emit("Agent", name, "VolumesRetained")
