"""Journey J586: deleting a Team blocked while a member references it.

A Team cannot be deleted while its members exist; the deletion-guard branch of
the controller then reports Ready=False with reason MembersExist
(team_controller.go).  The workflow is a Team with one member Agent; deleting
the Team is blocked by the finalizer, so the controller sets
Ready=False/MembersExist.  Removing the member lets the deletion complete.

Real cluster only: the Team and Agent live on the test cluster.
"""
import os
import sys

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _offline_marker(ctx) -> None:
    ctx.assert_eq("team-deletion.carryable", ctx.env.mode, "fake")


def _cond_of(obj, ctype):
    for c in (obj.get("status") or {}).get("conditions") or []:
        if (c.get("type") or "") == ctype:
            return c
    return None


def _wait_condition(ctx, kind, name, ctype, want, reason, timeout_s=150.0):
    last = [None]

    def _check():
        obj = ctx.env.cluster.get(kind, name, ctx.env.namespace) or {}
        c = _cond_of(obj, ctype)
        last[0] = c or None
        if c is not None and (c.get("status") or "") == want and \
                (c.get("reason") or "") == reason:
            return c
        return None

    try:
        return poll_until(_check, timeout=timeout_s, interval=3.0,
                          desc="%s %s condition %s=%s/%s" % (kind, name, ctype, want, reason))
    except TimeoutError:
        return last[0]


def run_team_deletion_blocked(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    ns = ctx.env.namespace
    proj = "j586-proj-%s" % engine
    team = "j586-team-%s" % engine
    ag = "j586-ag-%s" % engine
    ctx.env.cluster.create_project(proj, ns, {"displayName": "J586"})
    ctx.env.cluster.create_agent(
        ag, ns,
        {"engine": engine, "workspaceDir": "/workspace",
         "projects": [{"name": proj}],
         "teamRef": {"name": team}})
    try:
        # A member references the Team, so deleting it is blocked: the
        # controller reports Ready=False/MembersExist.  The deletion the
        # finalizer blocks must not make the call wait for it to finish
        # (wait=False sets the deletionTimestamp and returns).
        ctx.env.cluster.delete_kind("team", team, ns, wait=False)
        c = _wait_condition(ctx, "team", team, "Ready",
                            "False", "MembersExist", timeout_s=150.0)
        ctx.prove_condition("team", "Ready", "False", "MembersExist", c,
                            label="j586.membersexist")
    finally:
        # Removing the member lets the Team deletion complete.
        ctx.env.cluster.delete_agent(ag, ns)


CASES = [
    CaseSpec(
        case_id="J586-01",
        title="a Team with members cannot be deleted (Ready=False/MembersExist)",
        journey="J586",
        description=(
            "Deleting a Team whose member Agent still references it is "
            "blocked; the controller reports Ready=False/MembersExist. "
            "Removing the member completes the deletion."),
        run=run_team_deletion_blocked,
    ),
]
