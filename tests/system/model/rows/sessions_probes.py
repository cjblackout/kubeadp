# Copyright Contributors to the kubeadp project
"""The probes of the sessions area: each reads the effect of a row value
in the product (the status, the REST answer, the objects the controller
made, the pod and the daemon) - never the field that was just written.
"""

from __future__ import annotations

import base64
import json
import re
import time
from datetime import datetime, timedelta, timezone

import contract as c
from lib.wait import poll_until

from rows.support import (
    _access_binding,
    _agent_pod_uids,
    _cond,
    _creds_dirs_expr,
    _daemon_config_hash,
    _engine_model_seen,
    _entry_for,
    _mcp_entries,
    _pod_read,
    _repo_leaf,
    _session_procs,
    _single_value_seen,
    _status,
    _workdir,
)



# --- probes -------------------------------------------------------------------

@c.probe("rest_flat_view")
def rest_flat_view(world, row, value):
    """What the console shows: the flat REST answer carries the name."""
    answer = world.shown("AgentSession")
    return answer.get(row.path.split(".")[-1]), value

@c.probe("engine_child_restarted")
def engine_child_restarted(world, row, value):
    """A model change restarts the engine child in place: another pid in
    the status, the restartCount quiet (it counts crashes, a planned
    restart resets it), and the new model in the launch the mock engine
    recorded."""
    if value == row.good[0]:
        status = _status(world)
        world.notes.setdefault("engine.pid0", status.get("pid"))
        world.notes.setdefault("engine.rc0", status.get("restartCount") or 0)
        return (status.get("phase"), "Running")
    pid0 = world.notes.get("engine.pid0")
    rc0 = world.notes.get("engine.rc0")
    try:
        poll_until(lambda: (_status(world).get("pid")
                            and _status(world).get("pid") != pid0),
                   timeout=240, interval=2, desc="the engine child to restart")
    except TimeoutError:
        pass
    status = _status(world)
    pid_moved = bool(status.get("pid")) and status.get("pid") != pid0
    rc_quiet = (status.get("restartCount") or 0) == rc0
    model_there = _engine_model_seen(world, row.good[1])
    return ((pid_moved, rc_quiet, model_there), (True, True, True))

@c.probe("remote_control_state")
def remote_control_state(world, row, value):
    """The reported state follows the spec; opencode cannot do it at all."""
    engine = world.settings.get("engine")
    if engine == "opencode":
        try:
            poll_until(lambda: (_status(world).get("remoteControl") or {}).get("state") == "NotSupported",
                       timeout=120, interval=2, desc="remote control NotSupported")
        except TimeoutError:
            pass
        return ((_status(world).get("remoteControl") or {}).get("state"), "NotSupported")
    want = ("Pending", "On") if value else ("Off",)
    try:
        poll_until(lambda: ((_status(world).get("remoteControl") or {}).get("state") in want),
                   timeout=120, interval=2, desc="remote control state %s" % (want,))
    except TimeoutError:
        pass
    return (((_status(world).get("remoteControl") or {}).get("state") in want), True)

@c.probe("session_pause_state")
def session_pause_state(world, row, value):
    """A suspended session is paused (or stopped) with no engine process
    left in the agent pod; resuming runs it again."""
    if value:
        workdir = _status(world).get("workDir") or ""
        if workdir:
            world.notes["workdir"] = workdir
        try:
            poll_until(lambda: (bool(_status(world).get("paused"))
                                or _status(world).get("phase") == "Stopped"),
                       timeout=120, interval=2, desc="the session to pause")
        except TimeoutError:
            pass
        status = _status(world)
        paused = (bool(status.get("paused"))
                  or status.get("phase") == "Stopped")
        procs = _session_procs(world)
        return ((paused, procs is not None and procs == []), (True, True))
    try:
        poll_until(lambda: (_status(world).get("phase") == "Running"
                            and not _status(world).get("paused")),
                   timeout=120, interval=2, desc="the session to run again")
    except TimeoutError:
        pass
    return (_status(world).get("phase"), "Running")

@c.probe("status_base_branch")
def status_base_branch(world, row, value):
    """The place resolves the override into the status, not the spec."""
    try:
        poll_until(lambda: (_status(world).get("baseBranch") == value),
                   timeout=120, interval=2, desc="the resolved base branch")
    except TimeoutError:
        pass
    return (_status(world).get("baseBranch"), value)

@c.probe("memory_condition")
def memory_condition(world, row, value):
    """Off, the Memory condition reads NotEnabled; on, the memory is wired."""
    if not value:
        try:
            poll_until(lambda: _cond(world, "Memory").get("reason") == "NotEnabled",
                       timeout=120, interval=2, desc="the Memory condition")
        except TimeoutError:
            pass
        return (_cond(world, "Memory").get("reason"), "NotEnabled")
    try:
        poll_until(lambda: _cond(world, "Memory").get("reason") in ("NothingSavedYet", "Configured"),
                   timeout=120, interval=2, desc="the memory to be wired")
    except TimeoutError:
        pass
    return ((_cond(world, "Memory").get("reason") in ("NothingSavedYet", "Configured")), True)

@c.probe("settings_effective")
def settings_effective(world, row, value):
    """The run payload re-delivered: the names show in status.effective."""
    leaf = {"mcpServers": "mcpServers", "contexts": "contexts"}[row.path.split(".")[-1]]
    want = sorted(entry.get("name") for entry in value)
    eff = (_status(world).get("effective") or {}).get(leaf) or []
    try:
        poll_until(lambda: sorted(e.get("name") for e in
                                  ((_status(world).get("effective") or {}).get(leaf) or [])) == want,
                   timeout=180, interval=2, desc="the effective %s" % leaf)
        eff = (_status(world).get("effective") or {}).get(leaf) or []
    except TimeoutError:
        pass
    return (sorted(e.get("name") for e in eff), want)

@c.probe("share_secret_lifecycle")
def share_secret_lifecycle(world, row, value):
    """The controller owns the token Secret for an enabled share only."""
    cluster = world.ctx.env.cluster

    def _secret():
        return cluster.get("secret", "%s-share" % world.names["AgentSession"],
                           world.ctx.env.namespace)

    if value:
        try:
            poll_until(lambda: bool(_secret()), timeout=120, interval=2,
                       desc="the share token Secret")
        except TimeoutError:
            pass
        secret = _secret() or {}
        owned = any((ref.get("kind") == "AgentSession"
                     and ref.get("name") == world.names["AgentSession"])
                    for ref in ((secret.get("metadata") or {})
                                .get("ownerReferences") or []))
        return (owned, True)
    # Share off: absence is the normal state -- check it first and wait
    # only when the Secret of the enabled share is still around.
    if not _secret():
        return (True, True)
    try:
        poll_until(lambda: not _secret(), timeout=120, interval=2,
                   desc="the share Secret to go")
    except TimeoutError:
        pass
    return (not _secret(), True)

@c.probe("config_reapplied")
def config_reapplied(world, row, value):
    """A live field change reaches the daemon: the config_hash of the
    session it runs moves (read over the daemon's session API), the Applied
    condition reads True/Applied, and where the product shows the single
    value itself, the value matches too."""
    if value == row.good[0]:
        try:
            poll_until(lambda: (_cond(world, "Applied").get("status"),
                                _cond(world, "Applied").get("reason")) == ("True", "Applied"),
                       timeout=90, interval=2, desc="the configuration to apply")
        except TimeoutError:
            pass
        cond = _cond(world, "Applied")
        return ((cond.get("status"), cond.get("reason")), ("True", "Applied"))
    base = world.notes.setdefault("hash0:" + row.point,
                                  _daemon_config_hash(world))
    try:
        poll_until(lambda: _daemon_config_hash(world) not in ("", base),
                   timeout=180, interval=2, desc="the daemon configuration")
    except TimeoutError:
        pass
    hash_now = _daemon_config_hash(world)
    cond = _cond(world, "Applied")
    seen = _single_value_seen(world, row, value)
    if seen is None:
        return ((hash_now not in ("", base),
                 (cond.get("status"), cond.get("reason")) == ("True", "Applied")),
                (True, True))
    return ((hash_now not in ("", base),
             (cond.get("status"), cond.get("reason")) == ("True", "Applied"),
             seen),
            (True, True, True))

@c.probe("refused_stays")
def refused_stays(world, row, value):
    """An immutable field is refused: the REST answer carries the refusal
    (the CRD rule names it immutable) and the object generation stays put
    -- the probe performs the write itself so it sees the refusal."""
    leaf = row.path.split(".")[-1]
    gen0 = (world.get("AgentSession").get("metadata") or {}).get("generation")
    status, _h, data = world.ctx.env.rest.request(
        "PATCH", world.url("AgentSession"), body={"spec": {leaf: value}})
    text = (data or b"").decode("utf-8", "replace")
    refused = 400 <= status < 500
    named = "immutable" in text or "forbidden" in text.lower()
    gen1 = (world.get("AgentSession").get("metadata") or {}).get("generation")
    return ((refused, named, gen1 == gen0), (True, True, True))

@c.probe("pod_rolled")
def pod_rolled(world, row, value):
    """A pod-roll field brings a new agent pod: the uid set changes while
    the world stays the same (ClassifySessionChange sends repo and
    instructions to a roll, orchestrator.go:366-369). The first visit
    waits for the pod to settle so the base uid is a quiet one."""
    if value == row.good[0]:
        try:
            poll_until(lambda: len(_agent_pod_uids(world)) <= 1,
                       timeout=120, interval=2, desc="the pod roll to settle")
        except TimeoutError:
            pass
        uids = _agent_pod_uids(world)
        world.notes["pod0:" + row.point] = set(uids)
        return (bool(uids), True)
    base = world.notes.get("pod0:" + row.point) or set()
    try:
        poll_until(lambda: bool(set(_agent_pod_uids(world)) - base),
                   timeout=300, interval=3, desc="the agent pod to roll")
    except TimeoutError:
        pass
    return (bool(set(_agent_pod_uids(world)) - base), True)

@c.probe("share_answer")
def share_answer(world, row, value):
    """The share posture the server reports for the session: its answer on
    the share route carries readOnly and allowedIPs (GetShare,
    agentsession_share_handler.go)."""
    leaf = row.path.split(".")[-1]
    answer = world.shown("AgentSession", "/share")
    if leaf == "allowedIPs":
        return (sorted(answer.get("allowedIPs") or []), sorted(value))
    return (answer.get("readOnly"), value)

@c.probe("share_expiry")
def share_expiry(world, row, value):
    """An expiry in the past reports ShareReady False/Expired (checked
    first, share.go:180-183); a future one reads True/Active while the
    session runs."""
    at = datetime.fromisoformat(value.replace("Z", "+00:00"))
    want = (False, "Expired") if at <= datetime.now(timezone.utc) else (True, "Active")
    try:
        poll_until(lambda: (_cond(world, "ShareReady").get("status"),
                            _cond(world, "ShareReady").get("reason")) == want,
                   timeout=120, interval=2, desc="the ShareReady condition")
    except TimeoutError:
        pass
    cond = _cond(world, "ShareReady")
    return ((cond.get("status"), cond.get("reason")), want)

@c.probe("grants_effective")
def grants_effective(world, row, value):
    """The sandbox grants of the session land in status.effective with the
    session as their origin (run_settings_types.go RunEffectiveSettings)."""
    leaf = row.path.split(".")[-1]
    want = sorted(value)

    def _seen():
        eff = _status(world).get("effective") or {}
        return sorted((eff.get("grants") or {}).get(leaf) or [])

    try:
        poll_until(lambda: _seen() == want, timeout=180, interval=2,
                   desc="the effective grants")
    except TimeoutError:
        pass
    origin = (_status(world).get("effective") or {}).get("grantsOrigin")
    return ((_seen(), origin), (want, "session"))

@c.probe("engine_args_seen")
def engine_args_seen(world, row, value):
    """The engine args reach the engine launch: the claude-code mock logs
    them in its argv (claude_code.rs parses session.claude_args into the
    launch); the other engines do not take them, there the daemon's
    config_hash moves."""
    if (world.settings or {}).get("engine") == "claude-code":
        try:
            poll_until(lambda: all(_engine_model_seen(world, flag) for flag in value),
                       timeout=240, interval=3, desc="the engine args in the launch")
        except TimeoutError:
            pass
        return (all(_engine_model_seen(world, flag) for flag in value), True)
    base = world.notes.setdefault("hash0:" + row.point, _daemon_config_hash(world))
    try:
        poll_until(lambda: _daemon_config_hash(world) not in ("", base),
                   timeout=180, interval=2, desc="the daemon configuration")
    except TimeoutError:
        pass
    return (_daemon_config_hash(world) not in ("", base), True)

@c.probe("repo_effect")
def repo_effect(world, row, value):
    """The session repository: the agent pod carries the session-clone init
    container with the repo env (REPO_URL/REPO_REF, the credential helper
    envs for a secretRef), a repo change rolls the pod, and the workdir
    holds the clone of the CURRENT address ("a clone of this address at
    /workspace/sessions/<name>", agentsession.md:272) -- today the clone
    script exits when a .git already exists (orchestrator.go:582), so a
    changed url or ref keeps the OLD clone: that leg is a deliberate
    expected fail (product defect)."""
    leaf = row.path.split(".")[-1]
    session = world.names["AgentSession"]
    url_want = (value or {}).get("url") if isinstance(value, dict) else value
    ref_want = (value or {}).get("ref") if isinstance(value, dict) else None
    secret_want = (((value or {}).get("secretRef") or {}).get("name")
                   if isinstance(value, dict) else None)

    def init_env():
        pods = world.ctx.env.cluster.list_labeled(
            "pod", world.ctx.env.namespace, "kubeadp.io/agent",
            world.names["Agent"])
        for pod in pods:
            for init in ((pod.get("spec") or {}).get("initContainers") or []):
                if not init.get("name", "").startswith("session-clone-"):
                    continue
                env = {e.get("name"): e for e in init.get("env") or []}
                refs = {k: ((env.get(k) or {}).get("valueFrom") or {})
                        .get("secretKeyRef", {}).get("name")
                        for k in ("GIT_USERNAME", "GIT_PASSWORD")}
                return pod, {"REPO_URL": env.get("REPO_URL", {}).get("value"),
                             "REPO_REF": env.get("REPO_REF", {}).get("value"),
                             "secret": refs.get("GIT_USERNAME")}
        return None, {}

    def pod_env():
        _pod, env = init_env()
        return env

    def readme_want():
        url = url_want or pod_env().get("REPO_URL") or ""
        repo = _repo_leaf(url)
        return "repo %s @ %s" % (repo, ref_want or "HEAD")

    def readme_now():
        return _pod_read(world, "cat %s/README.md 2>/dev/null; true"
                         % _workdir(world))

    if leaf in ("repo", "url", "ref"):
        if value is not row.good[0]:
            # A later change: the env moves with the pod roll; the clone of
            # the new address is the documented effect (see the docstring).
            base = world.notes.get("pod0:repo") or set()

            def rolled():
                pods = world.ctx.env.cluster.list_labeled(
                    "pod", world.ctx.env.namespace, "kubeadp.io/agent",
                    world.names["Agent"])
                return bool({(p.get("metadata") or {}).get("uid") for p in pods} - base)
            try:
                poll_until(rolled, timeout=300, interval=3, desc="the pod to roll")
            except TimeoutError:
                pass
            world.notes["pod0:repo"] = {
                (p.get("metadata") or {}).get("uid")
                for p in world.ctx.env.cluster.list_labeled(
                    "pod", world.ctx.env.namespace, "kubeadp.io/agent",
                    world.names["Agent"])}
        env_key = "REPO_URL" if leaf in ("repo", "url") else "REPO_REF"
        env_want = url_want if leaf in ("repo", "url") else (ref_want or "")
        try:
            poll_until(lambda: pod_env().get(env_key) == env_want,
                       timeout=300, interval=3, desc="the clone init env")
        except TimeoutError:
            pass
        try:
            poll_until(lambda: readme_want() in readme_now(),
                       timeout=240, interval=3, desc="the cloned workdir")
        except TimeoutError:
            pass
        return ((pod_env().get(env_key) == env_want,
                 readme_want() in readme_now()), (True, True))
    # secretRef rows: the credential helper envs carry the Secret name.
    try:
        poll_until(lambda: pod_env().get("secret") == secret_want,
                   timeout=300, interval=3, desc="the clone credential env")
    except TimeoutError:
        pass
    return (pod_env().get("secret"), secret_want)

@c.probe("context_mount")
def context_mount(world, row, value):
    """A mounted context is written into the session workdir (no commit):
    the file at mountPath carries the context content -- the text itself,
    the ConfigMap key's data, or the cloned repository's README."""
    item = value[0]
    target = "%s/%s" % (_workdir(world), item["mountPath"].rstrip("/"))
    git = item.get("git") or {}
    if git:
        want = "repo %s @ %s\n" % (
            _repo_leaf(git["repository"]),
            git.get("ref") or "HEAD")
        expr = "cat %s/README.md 2>/dev/null; true" % target
    else:
        want = item.get("text") or ""
        if not want:
            want = {"cov-ctx-cm-a": {"one.md": "cov-configmap-marker-a\n",
                                     "two.md": "cov-configmap-marker-b\n"},
                    "cov-ctx-cm-b": {"one.md": "cov-configmap-marker-c\n",
                                     "two.md": "cov-configmap-marker-d\n"},
                    }[item["configMap"]["name"]][item["configMap"]["key"]]
        expr = "cat %s 2>/dev/null; true" % target
    try:
        poll_until(lambda: _pod_read(world, expr) == want,
                   timeout=240, interval=3, desc="the mounted context file")
    except TimeoutError:
        pass
    return (_pod_read(world, expr), want)

@c.probe("context_optional")
def context_optional(world, row, value):
    """A required context mounts its ConfigMap content; an optional one
    that names a missing ConfigMap is skipped without blocking the run."""
    item = value[0]
    target = "%s/%s" % (_workdir(world), item["mountPath"])
    if not ((item.get("configMap") or {}).get("optional")):
        want = "cov-configmap-marker-a\n"
        try:
            poll_until(lambda: _pod_read(world, "cat %s 2>/dev/null; true" % target) == want,
                       timeout=240, interval=3, desc="the mounted context file")
        except TimeoutError:
            pass
        return (_pod_read(world, "cat %s 2>/dev/null; true" % target), want)
    try:
        poll_until(lambda: _status(world).get("phase") == "Running",
                   timeout=240, interval=3, desc="the session to stay healthy")
    except TimeoutError:
        pass
    present = _pod_read(world, "test -e %s && echo yes || echo no" % target).strip()
    return ((present, _status(world).get("phase")), ("no", "Running"))

@c.probe("context_file_mode")
def context_file_mode(world, row, value):
    """The context file carries the requested permission mode."""
    item = value[0]
    target = "%s/%s" % (_workdir(world), item["mountPath"])
    want = "%o" % item["fileMode"]
    try:
        poll_until(lambda: _pod_read(world, "stat -c %%a %s 2>/dev/null; true"
                                     % target).strip() == want,
                   timeout=240, interval=3, desc="the context file mode")
    except TimeoutError:
        pass
    return (_pod_read(world, "stat -c %%a %s 2>/dev/null; true" % target).strip(),
            want)

@c.probe("context_delivered")
def context_delivered(world, row, value):
    """The named context is delivered: its name shows in
    status.effective.contexts and the mounted content stays the same -- a
    description change documents, it does not alter the delivery."""
    item = value[0]

    def names():
        return sorted(e.get("name") for e in
                      (_status(world).get("effective") or {}).get("contexts") or [])
    try:
        poll_until(lambda: item["name"] in names(), timeout=180, interval=2,
                   desc="the effective contexts")
    except TimeoutError:
        pass
    target = "%s/%s" % (_workdir(world), item["mountPath"])
    want = item["text"]
    try:
        poll_until(lambda: _pod_read(world, "cat %s 2>/dev/null; true" % target) == want,
                   timeout=240, interval=3, desc="the mounted context file")
    except TimeoutError:
        pass
    return ((item["name"] in names(),
             _pod_read(world, "cat %s 2>/dev/null; true" % target)),
            (True, want))

@c.probe("context_git")
def context_git(world, row, value):
    """A Git context is cloned into the session workdir at its mountPath;
    the ref selects the branch (repo-e's release README differs)."""
    item = value[0]
    git = item["git"]
    target = "%s/%s" % (_workdir(world), item["mountPath"].rstrip("/"))
    want = "repo %s @ %s\n" % (_repo_leaf(git["repository"]),
                               git.get("ref") or "HEAD")
    try:
        poll_until(lambda: _pod_read(world, "cat %s/README.md 2>/dev/null; true"
                                     % target) == want,
                   timeout=300, interval=3, desc="the cloned context")
    except TimeoutError:
        pass
    return (_pod_read(world, "cat %s/README.md 2>/dev/null; true" % target),
            want)

@c.probe("context_git_sync")
def context_git_sync(world, row, value):
    """sync.enabled True: a commit pushed after the session runs arrives at
    the mount within the interval; sync.enabled False: the pushed commit does
    not arrive (the doc promises at most the once-a-day idle refresh,
    agentsession.md:161)."""
    item = value[0]
    git = item["git"]
    enabled = bool((git.get("sync") or {}).get("enabled"))
    org_repo = "mock/%s" % _repo_leaf(git["repository"])
    target = "%s/%s/README.md" % (_workdir(world), item["mountPath"].rstrip("/"))
    world.notes["sync-push"] = n = world.notes.get("sync-push", 0) + 1
    marker = "sync %s @ %d\n" % (org_repo.split("/")[-1], n)
    from gitea import push_readme

    push_readme(world.notes["gitea.base"], world.notes["gitea.creds"],
                org_repo, marker)

    def read():
        return _pod_read(world, "cat %s 2>/dev/null; true" % target)

    if enabled:
        try:
            poll_until(lambda: read() == marker, timeout=300, interval=3,
                       desc="the pushed commit at the mount")
        except TimeoutError:
            pass
        return (read(), marker)
    arrived = False
    try:
        poll_until(lambda: read() == marker, timeout=90, interval=3,
                   desc="the commit that must not arrive")
        arrived = True
    except TimeoutError:
        pass
    return (arrived, False)

@c.probe("context_git_shallow")
def context_git_shallow(world, row, value):
    """depth 1 clones shallow (a .git/shallow file), depth 0 clones the
    whole history (no shallow file)."""
    item = value[0]
    target = "%s/%s" % (_workdir(world), item["mountPath"].rstrip("/"))
    shallow = "test -f %s/.git/shallow && echo yes || echo no" % target
    want = "yes" if (item["git"].get("depth") or 0) <= 1 else "no"
    try:
        poll_until(lambda: _pod_read(world, shallow).strip() == want,
                   timeout=300, interval=3, desc="the clone depth")
    except TimeoutError:
        pass
    return (_pod_read(world, shallow).strip(), want)

@c.probe("mcp_effect")
def mcp_effect(world, row, value):
    """An MCP server reaches status.effective with its name and, where the
    engine configuration is readable, as the engine's own entry: the
    command carries the package bin path and the args, the environment the
    env names (the values are the daemon's, never printed)."""
    want_names = sorted(item["name"] for item in value)

    def eff_names():
        return sorted(e.get("name") for e in
                      (_status(world).get("effective") or {}).get("mcpServers") or [])
    try:
        poll_until(lambda: eff_names() == want_names, timeout=180, interval=2,
                   desc="the effective mcpServers")
    except TimeoutError:
        pass
    leaf = row.path.split(".")[-1]
    item = value[0]
    entries = _mcp_entries(world)
    entry = entries.get(item["name"])
    if leaf == "mcpServers" or leaf == "name":
        return (eff_names(), want_names)
    if entry is None:
        # The engine shows no entry (not resolved yet or not its format);
        # the hash moving is the delivery proof, the effective name the rest.
        base = world.notes.setdefault("hash0:" + row.point,
                                      _daemon_config_hash(world))
        return ((eff_names() == want_names,
                 _daemon_config_hash(world) not in ("", base)),
                (True, True))
    if leaf == "package":
        return (any("node_modules" in str(part) and item["package"] in str(part)
                    for part in entry.get("command") or []), True)
    if leaf == "args":
        want = sorted(item.get("args") or [])
        return (sorted(a for a in entry.get("command") or []
                       if a.startswith("--cov-flag")), want)
    if leaf == "env":
        want = sorted((item.get("env") or {}).keys())
        return (sorted((entry.get("environment") or {}).keys()), want)
    return (eff_names(), want_names)

@c.probe("creds_effect")
def creds_effect(world, row, value):
    """The credential is resolved and delivered: the status entry carries
    name, origin session, secretName (and key), state Delivered, and the
    Credentials condition reads True/Delivered (run_creds.go)."""
    item = value[0]
    want_secret = (item.get("secretRef") or {}).get("name")
    want_key = (item.get("secretRef") or {}).get("key") or ""
    leaf = row.path.split(".")[-1]

    def entry():
        return _entry_for(_status(world).get("credentials"), item["name"])

    def delivered():
        e = entry()
        ok = (e.get("state") == "Delivered"
              and e.get("origin") == "session"
              and e.get("secretName") == want_secret)
        if want_key:
            ok = ok and e.get("key") == want_key
        cond = _cond(world, "Credentials")
        return ok and (cond.get("status"), cond.get("reason")) == ("True", "Delivered")
    try:
        poll_until(delivered, timeout=240, interval=3, desc="the credential delivery")
    except TimeoutError:
        pass
    e = entry()
    cond = _cond(world, "Credentials")
    if leaf == "credentials" or leaf == "name":
        return ((e.get("name"), e.get("origin"), e.get("state")),
                (item["name"], "session", "Delivered"))
    if leaf == "secretRef" or leaf == "secretRef.name":
        return ((e.get("secretName"), e.get("state")),
                (want_secret, "Delivered"))
    return ((e.get("key"), e.get("state")), (want_key, "Delivered"))

@c.probe("creds_env_effect")
def creds_env_effect(world, row, value):
    """An env credential materializes as the env file creds/env/<ENV> inside
    the daemon's per-session credential directory; the value is never read."""
    item = value[0]
    env_name = item["env"]
    expr = ("%s; test -f \"$d/env/%s\" && echo yes || echo no"
            % (_creds_dirs_expr(world.names["AgentSession"]), env_name))

    def entry():
        return _entry_for(_status(world).get("credentials"), item["name"])

    def delivered():
        return (entry().get("state") == "Delivered"
                and _pod_read(world, expr).strip() == "yes")
    try:
        poll_until(delivered, timeout=240, interval=3, desc="the env credential")
    except TimeoutError:
        pass
    return ((_pod_read(world, expr).strip(), entry().get("env"),
             entry().get("state")), ("yes", env_name, "Delivered"))

@c.probe("creds_file_effect")
def creds_file_effect(world, row, value):
    """A mounted credential materializes as creds/files/<name> with the
    requested mode (0600 default); the bind target is the mountPath."""
    item = value[0]
    name = item["name"]
    mode = item.get("fileMode")
    want_mode = ("%o" % int(mode)) if mode is not None else "600"
    expr = ("%s; test -f \"$d/files/%s\" && stat -c %%a \"$d/files/%s\" "
            "2>/dev/null || echo missing"
            % (_creds_dirs_expr(world.names["AgentSession"]), name, name))

    def entry():
        return _entry_for(_status(world).get("credentials"), item["name"])

    def delivered():
        e = entry()
        return (e.get("state") == "Delivered"
                and e.get("mountPath") == item["mountPath"]
                and _pod_read(world, expr).strip() == want_mode)
    try:
        poll_until(delivered, timeout=240, interval=3, desc="the file credential")
    except TimeoutError:
        pass
    e = entry()
    return ((_pod_read(world, expr).strip(), e.get("mountPath"),
             e.get("state")),
            (want_mode, item["mountPath"], "Delivered"))

@c.probe("access_effect")
def access_effect(world, row, value):
    """The access bindings of the session ServiceAccount: the grantable
    ClusterRole "view" is granted, a non-grantable role is refused with the
    availability reason (access.go)."""
    whole = value if isinstance(value, dict) else {"roles": value}
    roles = whole.get("roles") or []
    want_role = roles[0]
    granted = want_role.get("name") == "view" and want_role.get("kind") == "ClusterRole"
    leaf = row.path.split(".")[-1]

    def role_binding():
        for b in ((_status(world).get("access") or {}).get("bindings") or []):
            if b.get("kind") == want_role.get("kind") and \
                    b.get("name") == want_role.get("name"):
                return b
        return {}
    want_state = "granted" if granted else "refused"
    want_reason = "" if granted else "Role is not available for access"
    try:
        poll_until(lambda: (role_binding().get("state") == want_state
                            and (want_reason in (role_binding().get("reason") or "")
                                 if want_reason else True)),
                   timeout=180, interval=3, desc="the access binding")
    except TimeoutError:
        pass
    b = role_binding()
    if leaf == "access" and whole.get("rules"):
        rule_b = _access_binding(world, reason_has="own access rule (get configmaps")
        return ((b.get("state"), bool(rule_b)), (want_state, True))
    return ((b.get("state"), b.get("reason") or ""),
            (want_state, want_reason))

@c.probe("access_rule_effect")
def access_rule_effect(world, row, value):
    """An own rule is refused in this posture (grantAny=false): the binding
    is refused and the reason names the rule content -- verbs, resources
    and, when set, the namespace (refusedOwnRuleReason, access.go)."""
    rule = value[0]
    what = " ".join(rule.get("verbs") or []) + " " + \
        " ".join(rule.get("resources") or [])
    if rule.get("namespace"):
        what += " in namespace " + rule["namespace"]
    else:
        what += " cluster-wide"

    def binding():
        return _access_binding(world, reason_has="own access rule (%s)" % what)
    try:
        poll_until(lambda: binding().get("state") == "refused",
                   timeout=180, interval=3, desc="the refused rule binding")
    except TimeoutError:
        pass
    b = binding()
    return ((b.get("state"), what in (b.get("reason") or "")),
            ("refused", True))
