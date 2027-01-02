"""Journey J362: the CLI A2A and CronJob surface (kubeadp-cli a2a / cronjob).

A single operator drives kubeadp-cli against the real operator server and the
real cluster resources those commands manage. The real kubeadp-cli binary is
run with ctx.prove_cli (rule 3); every expected token is a literal the CLI or
the product prints, or input the case itself supplies (rule 6). Effects are
read back from the live cluster object store (suspend flag, created child Job,
deleted policy), never written by hand.

Commands proven here: a2a directory, a2a policies list/get/delete, a2a audit,
cronjob suspend, cronjob resume, cronjob trigger. The bare groups (a2a,
cronjob, agent, auth, config) have no surface id of their own and are covered
by these subcommands.

Like J60/J61 these are real-cluster surfaces: the content/effect work is
guarded by `ctx.env.mode == "real"` and the offline path records one honest
marker, the way the accepted model journey J22 writes real-only surfaces. The
orchestrator runs J362 on the real cluster.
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
    """Switch the caller authority to `role` on the REAL server (offline modes
    never reach here). Empty token = the runner's admin caller."""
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
    """The cluster-plane flags a real kubeadp-cli needs to reach the operator
    server the runner drives."""
    return ["--server", ctx.env.rest.base, "--token", ctx.env.rest.token,
            "-n", _ns(ctx)]


def _offline_marker(ctx, label: str) -> None:
    """Honest marker for a real-only surface (see module docstring)."""
    ctx.assert_eq(label, ctx.env.mode, "fake")


def _seed_agent(ctx, name: str, engine) -> None:
    ctx.env.cluster.create_agent(name, _ns(ctx), {"engine": engine})


def _delete_if_present(ctx, kind: str, name: str, ns: str) -> None:
    try:
        if ctx.env.cluster.get(kind, name, ns):
            ctx.env.cluster.delete_kind(kind, name, ns)
    except Exception:  # noqa: BLE001 - cleanup is best-effort
        return None


def run_a2a(ctx, engine) -> None:
    """a2a policies list/get/delete, a2a directory and a2a audit as one
    workflow: a policy the case creates is listed, read, deleted."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j362.a2a.offline")
        return
    _as(ctx, ADMIN)
    ns = _ns(ctx)
    pol = "j362-a2a-pol-%s-%s" % (engine, ctx.case.case_id.lower())
    manifest = {
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "A2APolicy",
        "metadata": {"name": pol, "namespace": ns},
        "spec": {"rules": [
            {"name": "no-anon", "effect": "Deny", "actions": ["send"],
             "from": {"principalKind": "agent"}, "to": {"principalKind": "agent"}},
        ]},
    }
    with CleanupStack() as cleanup:
        cleanup.add(lambda: _delete_if_present(ctx, "a2apolicy", pol, ns),
                    "remove a2a policy")
        ctx.env.cluster.apply(manifest)
        # The created policy (input) is listed, read back and deleted by the CLI.
        ctx.prove_cli("a2a policies",
                      ["a2a", "policies", "list", "-o", "json"] + _server_flags(ctx),
                      pol, 0)
        ctx.prove_cli("a2a policies",
                      ["a2a", "policies", "get", pol] + _server_flags(ctx),
                      pol, 0)
        ctx.prove_cli("a2a policies",
                      ["a2a", "policies", "delete", pol] + _server_flags(ctx),
                      "a2apolicy/%s deleted" % pol, 0)
        # The delete effect is the policy's absence from the cluster store
        # (the controller removes it after the request, so poll for it).
        poll_until(lambda: ctx.env.cluster.get("a2apolicy", pol, ns) is None,
                   timeout=60.0, interval=2.0, desc="a2apolicy deleted")
        ctx.assert_eq("j362.a2a.delete.effect",
                      ctx.env.cluster.get("a2apolicy", pol, ns), None)
        # Directory and audit answer real product objects (their JSON envelopes).
        ctx.prove_cli("a2a directory",
                      ["a2a", "directory", "-o", "json"] + _server_flags(ctx),
                      '"entries"', 0)
        ctx.prove_cli("a2a audit",
                      ["a2a", "audit", "--limit", "5", "-o", "json"] + _server_flags(ctx),
                      '"total"', 0)


def run_cronjob(ctx, engine) -> None:
    """cronjob suspend, resume and trigger as one workflow: the suspend flag
    flips on and off in the cluster object, and trigger creates a child Job."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j362.cronjob.offline")
        return
    _as(ctx, ADMIN)
    ns = _ns(ctx)
    agent = "j362-cron-agent-%s-%s" % (engine, ctx.case.case_id.lower())
    cron = "j362-cron-%s-%s" % (engine, ctx.case.case_id.lower())
    proj = "j362-cron-proj-%s-%s" % (engine, ctx.case.case_id.lower())
    manifest = {
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "CronJob",
        "metadata": {"name": cron, "namespace": ns},
        "spec": {
            "schedule": "0 0 * * *",
            "concurrencyPolicy": "Forbid",
            "suspend": False,
            "jobTemplate": {"spec": {
                "agentRef": {"name": agent},
                "project": proj,
                "model": "mock-model-a",
            }},
        },
    }
    with CleanupStack() as cleanup:
        cleanup.add(lambda: _delete_if_present(ctx, "cronjob", cron, ns),
                    "remove cronjob")
        cleanup.add(lambda: _delete_if_present(ctx, "agent", agent, ns),
                    "remove agent")
        # Lesson 2: no 'default' project - create the named project the agent
        # attaches to and the CronJob references.
        ctx.env.cluster.create_project(proj, ns, {"repos": []})
        # Agent must be attached to the very project the CronJob jobTemplate
        # names (an unknown project never passes ConfigValid).
        ctx.env.cluster.create_agent(agent, ns,
                                     {"engine": engine,
                                      "projects": [{"name": proj}]})
        ctx.env.cluster.apply(manifest)
        # suspend: the CLI echoes the CronJob, and spec.suspend flips to True
        # (the controller persists it after the request - poll for the effect).
        ctx.prove_cli("cronjob suspend",
                      ["cronjob", "suspend", cron] + _server_flags(ctx), cron, 0)

        def _suspended() -> bool:
            return bool(((ctx.env.cluster.get("cronjob", cron, ns).get("spec")
                          or {}).get("suspend")))

        poll_until(_suspended, timeout=60.0, interval=2.0, desc="cronjob suspended")
        ctx.assert_eq("j362.cron.suspend.effect", _suspended(), True)
        # resume: spec.suspend flips back to False (poll for the effect).
        ctx.prove_cli("cronjob resume",
                      ["cronjob", "resume", cron] + _server_flags(ctx), cron, 0)
        poll_until(lambda: not _suspended(), timeout=60.0, interval=2.0,
                   desc="cronjob resumed")
        ctx.assert_eq("j362.cron.resume.effect", _suspended(), False)
        # trigger: the CLI reports the trigger, and the controller creates a Job
        # carrying the cronjob label.
        ctx.prove_cli("cronjob trigger",
                      ["cronjob", "trigger", cron] + _server_flags(ctx), cron, 0)

        def _child() -> bool:
            code, body = ctx.env.rest.get_json(
                "/api/v1/namespaces/%s/jobs" % ns)
            if code != 200:
                return False
            for item in (body or {}).get("items") or []:
                labels = ((item.get("metadata") or {}).get("labels") or {})
                if labels.get("kubeadp.io/cronjob") == cron:
                    return True
            return False

        poll_until(_child, timeout=120.0, interval=2.0, desc="cronchild job")
        ctx.assert_true("j362.cron.trigger.effect", _child(),
                        "a Job labelled kubeadp.io/cronjob=%s exists" % cron)


CASES = [
    CaseSpec(
        "J362-01",
        "a2a directory, policies list/get/delete and audit as one workflow",
        journey="cli-ops",
        description="The real kubeadp-cli lists the A2A directory, manages one "
                    "A2APolicy the case creates (list, get, delete - the delete "
                    "effect is the policy's absence), and reads the audit log. "
                    "Real only: needs a live operator server with A2A and the "
                    "operator token.",
        run=run_a2a,
        capabilities=[],
        replaces=["case_cli_080_a2a_directory",
                  "case_cli_081_a2a_policies",
                  "case_cli_082_a2a_audit"],
    ),
    CaseSpec(
        "J362-02",
        "cronjob suspend, resume and trigger as one workflow",
        journey="cli-ops",
        description="The real kubeadp-cli suspends a CronJob (spec.suspend "
                    "flips True), resumes it (flips False) and triggers it "
                    "(the controller creates a Job labelled with the cronjob). "
                    "Real only: needs a live operator server and a seeded "
                    "agent for the CronJob's jobTemplate.",
        run=run_cronjob,
        capabilities=[],
        replaces=["case_cli_070_cronjob_trigger",
                  "case_cli_071_cronjob_suspend",
                  "case_cli_072_cronjob_resume"],
    ),
]
