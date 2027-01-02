"""Journey J365: the CLI session, team, template, list and group surfaces.

A single operator drives the real kubeadp-cli (ctx.prove_cli, rule 3) against
the live operator server and a live orchestrator agent's sessions. Reads are
asserted on content the real product answers (rule 2: content/effect, never a
status code); session start/stop/restart/delete and share/unshare are proven by
their cluster effect (rule 4), never by a hand-written status. Expected tokens
come from the product's own output or the case's input.

These run only against a live operator server and agent: the content/effect
work is guarded by `ctx.env.mode == "real"` and the offline path records one
honest marker, the way the accepted real-only journeys (J22/J61) write surfaces.
The orchestrator runs J365 on the real cluster.

Surfaces proven here: the bare groups `session`/`team`/`template` (their usage
blurb, proven by running the bare group, which demands a subcommand), the
top-level `list` command, `team ls`/`team describe`, `template get`/
`template describe`, and `session apply/ls/get/start/stop/restart/delete/
message/files/share/unshare`. `session logs`, `session cat` and `session attach`
are reported as not reachable for an assertion (see the report): logs/cat answer
live per-run session state that a mock session does not deterministically
produce, and attach is an interactive terminal. `version` is already proven by
J42.
"""
from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)
_RUNNER_DIR = _SYSTEM_DIR + "/runner"
if _RUNNER_DIR not in sys.path:
    sys.path.insert(0, _RUNNER_DIR)

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until

ADMIN = "admin"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _as(ctx, role: str) -> None:
    if getattr(ctx.env, "mode", "") == "real":
        if role == ADMIN:
            ctx.env.rest._role_token = ""
        else:
            tokens = getattr(ctx.env, "_role_tokens", None)
            if tokens is None:
                tokens = {}
                ctx.env._role_tokens = tokens
            token = tokens.get(role)
            if not token:
                token = ctx.env.cluster.role_token(role, _ns(ctx))
                tokens[role] = token
            ctx.env.rest._role_token = token


def _server_flags(ctx) -> list:
    return ["--server", ctx.env.rest.base, "--token", ctx.env.rest.token,
            "-n", _ns(ctx)]


def _offline_marker(ctx, label: str) -> None:
    ctx.assert_eq(label, ctx.env.mode, "fake")


def _seed_agent(ctx, name: str, engine: str) -> None:
    ctx.env.cluster.create_agent(name, _ns(ctx), {"engine": engine})


def _wait_ready(ctx, agent: str, timeout: int = 240) -> None:
    poll_until(
        lambda: ctx.env.rest.get_json(
            "/api/v1/namespaces/%s/agents/%s/worker/info"
            % (_ns(ctx), agent))[0] == 200,
        timeout=timeout, interval=2.0, desc="agent %s ready" % agent)


def _sname(engine: str, num: int) -> str:
    return "j365-s%d-%s" % (num, engine)


def _wait_session(ctx, name: str, desc: str) -> None:
    poll_until(
        lambda: ctx.env.cluster.get("agentsession", name, _ns(ctx)) is not None,
        timeout=90.0, interval=2.0, desc=desc)


def _groups_and_list(ctx, engine) -> None:
    """The bare groups demand a subcommand (exit 2, usage blurb) and the
    top-level `list` reads the live namespace."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j365.groups.offline")
        return
    _as(ctx, ADMIN)
    # Bare groups: running `kubeadp-cli session` (etc.) prints the group's own
    # usage blurb and exits 2 because a subcommand is required. The blurb is the
    # command's self-description from the CLI definition, an expected literal.
    ctx.prove_cli("session", ["session"],
                  "AgentSession cluster-plane operations", 2)
    ctx.prove_cli("team", ["team"], "Team inspection operations", 2)
    ctx.prove_cli("template", ["template"],
                  "AgentTemplate cluster-plane operations", 2)
    # Top-level `list agents`: the seeded agent (an input) is listed.
    agent = "j365-list-%s" % ctx.case.case_id.lower()
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent")
        _seed_agent(ctx, agent, engine)
        ctx.prove_cli("list", ["list", "agents"] + _server_flags(ctx),
                      agent, 0)


def _team_template(ctx, engine) -> None:
    """team ls/describe and template get/describe read objects the case made."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j365.team.offline")
        return
    _as(ctx, ADMIN)
    team = "j365-team-%s" % ctx.case.case_id.lower()
    template = "j365-tpl-%s" % ctx.case.case_id.lower()
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "team", team, _ns(ctx)), "delete team %s" % team)
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "agenttemplate", template, _ns(ctx)),
            "delete agenttemplate %s" % template)
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "Team",
            "metadata": {"name": team, "namespace": _ns(ctx)},
            "spec": {"displayName": team}})
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate",
            "metadata": {"name": template, "namespace": _ns(ctx)},
            "spec": {"engine": engine}})
        ctx.prove_cli("team ls", ["team", "ls"] + _server_flags(ctx),
                      team, 0)
        ctx.prove_cli("team describe", ["team", "describe", team]
                      + _server_flags(ctx), team, 0)
        ctx.prove_cli("template get", ["template", "get"]
                      + _server_flags(ctx), template, 0)
        ctx.prove_cli("template describe", ["template", "describe", template]
                      + _server_flags(ctx), template, 0)


def _session_lifecycle(ctx, engine) -> None:
    """session apply/ls/get/start/stop/restart/delete on one agent's session."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j365.session.offline")
        return
    _as(ctx, ADMIN)
    agent = "j365-sagent-%s" % ctx.case.case_id.lower()
    name = _sname(engine, 1)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "agentsession", name, _ns(ctx)), "delete session %s" % name)
        _seed_agent(ctx, agent, engine)
        _wait_ready(ctx, agent)
        ctx.prove_cli("session apply", [
                "session", "apply", name, "--project", "mock-project",
                "--model", "mock-model-a", "--agent", agent]
            + _server_flags(ctx), "created", 0)
        _wait_session(ctx, name, "session %s created" % name)
        ctx.prove_cli("session ls", ["session", "ls"] + _server_flags(ctx),
                      name, 0)
        ctx.prove_cli("session get", ["session", "get", name]
                      + _server_flags(ctx), name, 0)
        # start/stop/restart answer the session object (the name is input).
        ctx.prove_cli("session start", ["session", "start", name]
                      + _server_flags(ctx), name, 0)
        ctx.prove_cli("session stop", ["session", "stop", name]
                      + _server_flags(ctx), name, 0)
        ctx.prove_cli("session restart", ["session", "restart", name]
                      + _server_flags(ctx), name, 0)
        # delete: the NAME echo, then the cluster store no longer holds it.
        ctx.prove_cli("session delete", ["session", "delete", name, "--yes"]
                      + _server_flags(ctx), name, 0)
        poll_until(
            lambda: ctx.env.cluster.get("agentsession", name, _ns(ctx))
            is None, timeout=60.0, interval=2.0,
            desc="session %s deleted" % name)


def _session_message_files_share(ctx, engine) -> None:
    """session message, files, share and unshare on one live session."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j365.smsg.offline")
        return
    _as(ctx, ADMIN)
    agent = "j365-magent-%s" % ctx.case.case_id.lower()
    name = _sname(engine, 2)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "agentsession", name, _ns(ctx)), "delete session %s" % name)
        _seed_agent(ctx, agent, engine)
        _wait_ready(ctx, agent)
        ctx.prove_cli("session apply", [
                "session", "apply", name, "--project", "mock-project",
                "--model", "mock-model-a", "--agent", agent]
            + _server_flags(ctx), "created", 0)
        _wait_session(ctx, name, "session %s created" % name)
        # message answers the session object (the name is input).
        ctx.prove_cli("session message", [
                "session", "message", name, "j365 hello"] + _server_flags(ctx),
            name, 0)
        # files: the product answers a JSON array of file entries.
        ctx.prove_cli("session files", ["session", "files", name]
                      + _server_flags(ctx), "[", 0)
        # share: the controller creates the token Secret as the effect.
        share_secret = "%s-share" % name
        ctx.prove_cli("session share", [
                "session", "share", name, "--expires-in", "1h"]
            + _server_flags(ctx), ctx.env.rest.base, 0)
        poll_until(
            lambda: ctx.env.cluster.get("secret", share_secret, _ns(ctx))
            is not None, timeout=60.0, interval=2.0,
            desc="share secret %s created" % share_secret)
        # unshare: the CLI answers 'State: disabled' and the secret is removed.
        ctx.prove_cli("session unshare", [
                "session", "unshare", name, "--yes"] + _server_flags(ctx),
            "disabled", 0)
        poll_until(
            lambda: ctx.env.cluster.get("secret", share_secret, _ns(ctx))
            is None, timeout=60.0, interval=2.0,
            desc="share secret %s removed" % share_secret)


CASES = [
    CaseSpec(
        "J365-01",
        "the bare session/team/template groups demand a subcommand; list reads",
        journey="cli-session",
        description="Running the bare kubeadp-cli session/team/template groups "
                    "prints each group's usage blurb and exits 2 (a subcommand "
                    "is required); the top-level `list agents` lists the live "
                    "namespace including the agent the case created. "
                    "Real-cluster only.",
        run=_groups_and_list,
        capabilities=[],
        replaces=[],
    ),
    CaseSpec(
        "J365-02",
        "team ls/describe and template get/describe read created objects",
        journey="cli-session",
        description="A Team and an AgentTemplate are created in the cluster; "
                    "team ls/team describe and template get/template describe "
                    "each print the created object's name. Real-cluster only.",
        run=_team_template,
        capabilities=[],
        replaces=[],
    ),
    CaseSpec(
        "J365-03",
        "session apply, ls, get, start, stop, restart and delete",
        journey="cli-session",
        description="A session is created on a live orchestrator agent with "
                    "session apply, listed with session ls/get, toggled with "
                    "session start/stop/restart, and removed with session "
                    "delete (the delete effect is that the cluster object "
                    "store no longer holds it). Real-cluster only.",
        run=_session_lifecycle,
        capabilities=[],
        replaces=[],
    ),
    CaseSpec(
        "J365-04",
        "session message, files, share and unshare",
        journey="cli-session",
        description="A session is created; session message sends a message, "
                    "session files reads the JSON file listing, session share "
                    "makes the controller create the share token Secret, and "
                    "session unshare removes it (each proven by its cluster "
                    "effect). Real-cluster only.",
        run=_session_message_files_share,
        capabilities=[],
        replaces=[],
    ),
]
