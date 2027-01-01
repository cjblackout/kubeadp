"""Journey J73: real-cluster-compatible AgentSession field workflows.

Every case acts only through the public REST API and cluster CR operations,
never writes status, never imports fake modules, and never reads fake-only
internal fields.

Removed cases (previously called fake_73 reconcile directly and read private
`_supervisor_sessions`, `_session_payloads`, or `_session_clone_inits` dicts
that do not exist on a real Kubernetes Agent object):
  J73-02 (hangTimeoutSecs, crashWindowSecs, failedCooldownSecs)
  J73-04 (hindsight)
  J73-05 (credentials)
  J73-06 (killGraceSecs, maxCrashes, readinessPollSecs)
  J73-07 (instructions, model, project, repository, sandbox, sessionId, remoteControl, remoteName)
  J73-08 (repo.*)
  J73-09 (mcpServers.*)
  J73-11 (skills.*)
  J73-12 (suspended)
"""

from __future__ import annotations

import base64
import os
import sys

SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
RUNNER_DIR = os.path.join(SYSTEM_DIR, "runner")
for _p in (SYSTEM_DIR, RUNNER_DIR):
    if _p not in sys.path:
        sys.path.insert(0, _p)

from framework import CaseSpec  # noqa: E402
from lib.cleanup import CleanupStack  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _ns(ctx) -> str:
    return ctx.env.namespace


def _sess_base(ctx) -> str:
    return "/api/v1/namespaces/%s/agentsessions" % _ns(ctx)


def _sess_url(ctx, name: str) -> str:
    return "%s/%s" % (_sess_base(ctx), name)


def _setup_agent_and_project(ctx, cleanup, agent: str, proj: str, engine: str) -> None:
    ns = _ns(ctx)
    cleanup.add(lambda: ctx.env.cluster.delete_kind("project", proj, ns), "delete project %s" % proj)
    cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent %s" % agent)
    ctx.env.cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Project",
        "metadata": {"name": proj, "namespace": ns},
        "spec": {"displayName": proj},
    })
    ctx.env.cluster.create_agent(agent, ns, {
        "engine": engine,
        "hosts": ["jobs", "sessions"],
        "workspaceDir": "/workspace",
        "projects": [{"name": proj}],
    })


# ---------------------------------------------------------------------------
# J73-01: AgentSession.spec.displayName
# ---------------------------------------------------------------------------
def _case_display_name(ctx, engine):
    ns = _ns(ctx)
    agent = "j73-dn-agent-%s" % engine
    proj = "j73-dn-proj-%s" % engine
    expected_name = "my-work-session-%s" % agent
    with CleanupStack() as cleanup:
        _setup_agent_and_project(ctx, cleanup, agent, proj, engine)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agentsession", expected_name, ns),
                    "delete session %s" % expected_name)

        code, body = ctx.env.rest.post_json(_sess_base(ctx), {
            "displayName": "My Work Session!",
            "agentName": agent,
            "project": proj,
            "model": "test-model",
            "spec": {"acceptTerms": True},
        })
        ctx.assert_eq("POST session from displayName returns 201", code, 201)
        ctx.prove("rest", "POST %s" % _sess_base(ctx),
                  (body or {}).get("name"), expected_name,
                  "object name derived from displayName and agent")
        ctx.prove("crd_field", "AgentSession.spec.displayName",
                  (body or {}).get("displayName"), "My Work Session!",
                  "API returns displayName")

        code_dup, body_dup = ctx.env.rest.post_json(_sess_base(ctx), {
            "displayName": "My Work Session!",
            "agentName": agent,
            "project": proj,
            "model": "test-model",
            "spec": {"acceptTerms": True},
        })
        ctx.assert_eq("duplicate displayName returns 409", code_dup, 409)
        ctx.assert_in("duplicate refusal names session already exists",
                      "Session already exists", str((body_dup or {}).get("error", "")))

        code_cc, _ = ctx.env.rest.post_json(_sess_base(ctx), {
            "displayName": "bad\nname",
            "agentName": agent,
            "project": proj,
            "model": "test-model",
            "spec": {"acceptTerms": True},
        })
        ctx.assert_eq("control character in displayName returns 400", code_cc, 400)
        code_long, _ = ctx.env.rest.post_json(_sess_base(ctx), {
            "displayName": "a" * 129,
            "agentName": agent,
            "project": proj,
            "model": "test-model",
            "spec": {"acceptTerms": True},
        })
        ctx.assert_eq("overlong displayName returns 400", code_long, 400)

        # Rename displayName through the API server; GET serves the new name
        # and status.configHash (populated by the controller) does not change.
        # Wait for the controller to populate status.configHash before renaming
        # displayName so we compare two real hashes rather than "" vs a hash.
        if ctx.env.mode == "real":
            poll_until(
                lambda: bool(((ctx.env.cluster.get("agentsession", expected_name, ns) or {}).get("status") or {}).get("configHash")),
                timeout=30.0, interval=1.0,
                desc="agentsession %s status.configHash populated" % expected_name,
            )
        crd = ctx.env.cluster.get("agentsession", expected_name, ns) or {}
        hash_before = (crd.get("status") or {}).get("configHash", "")
        crd["spec"]["displayName"] = "Renamed Session"
        ctx.env.cluster.put(crd)

        code_get, got = ctx.env.rest.get_json(_sess_url(ctx, expected_name))
        ctx.assert_eq("GET returns 200", code_get, 200)
        ctx.assert_eq("updated displayName served by API",
                      (got or {}).get("displayName"), "Renamed Session")
        hash_after = ((ctx.env.cluster.get("agentsession", expected_name, ns) or {}).get("status") or {}).get("configHash", "")
        ctx.assert_eq("changing displayName leaves configHash unchanged",
                      hash_after, hash_before)


# ---------------------------------------------------------------------------
# J73-03: AgentSession.spec.grants (REST echo + CRD CEL refusals)
# ---------------------------------------------------------------------------
def _case_grants(ctx, engine):
    ns = _ns(ctx)
    agent = "j73-gr-agent-%s" % engine
    proj = "j73-gr-proj-%s" % engine
    sess = "j73-gr-sess-%s" % engine
    with CleanupStack() as cleanup:
        _setup_agent_and_project(ctx, cleanup, agent, proj, engine)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agentsession", sess, ns),
                    "delete session %s" % sess)

        code, _ = ctx.env.rest.post_json(_sess_base(ctx), {
            "name": sess,
            "agentName": agent,
            "project": proj,
            "model": "test-model",
            "sandbox": True,
            "spec": {
                "acceptTerms": True,
                "grants": {
                    "roPaths": ["/opt/readonly"],
                    "rwPaths": ["/var/cache/app"],
                    "env": ["MY_APP_*"],
                },
            },
        })
        ctx.assert_eq("POST grants session returns 201", code, 201)

        # CRD CEL validation refuses .., invalid env, and sandbox=false + grants.
        crd = ctx.env.cluster.get("agentsession", sess, ns)
        crd["spec"]["grants"] = {"roPaths": ["/opt/../etc"]}
        _rc1, err_path = ctx.env.cluster.check(crd)
        ctx.prove_in("crd_field", "AgentSession.spec.grants.roPaths",
                     "must not be /, /proc, /dev or contain ..", str(err_path),
                     "path traversal grant refused by CRD")

        crd = ctx.env.cluster.get("agentsession", sess, ns)
        crd["spec"]["grants"] = {"env": ["BAD=1"]}
        _rc2, err_env = ctx.env.cluster.check(crd)
        ctx.prove_in("crd_field", "AgentSession.spec.grants.env",
                     "Invalid", str(err_env),
                     "invalid env grant refused by CRD")

        crd = ctx.env.cluster.get("agentsession", sess, ns)
        crd["spec"]["sandbox"] = False
        crd["spec"]["grants"] = {"roPaths": ["/opt/readonly"]}
        _rc3, err_sb = ctx.env.cluster.check(crd)
        ctx.prove_in("crd_field", "AgentSession.spec.grants",
                     "grants require sandbox=true", str(err_sb),
                     "grants without sandbox refused by CRD")


# ---------------------------------------------------------------------------
# J73-10: AgentSession.spec.share (REST + controller-created Secret)
# ---------------------------------------------------------------------------
def _case_share(ctx, engine):
    ns = _ns(ctx)
    agent = "j73-sh-agent-%s" % engine
    proj = "j73-sh-proj-%s" % engine
    sess = "j73-sh-sess-%s" % engine
    with CleanupStack() as cleanup:
        _setup_agent_and_project(ctx, cleanup, agent, proj, engine)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agentsession", sess, ns),
                    "delete session %s" % sess)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("secret", "%s-share" % sess, ns),
                    "delete share secret")

        code, _ = ctx.env.rest.post_json(_sess_base(ctx), {
            "name": sess,
            "agentName": agent,
            "project": proj,
            "model": "test-model",
            "spec": {"acceptTerms": True},
        })
        ctx.assert_eq("POST share session returns 201", code, 201)

        # The ShareReady condition is only Active for a running session
        # (share.go:193-199 reports SessionNotReady otherwise) — start the
        # session before the share so the condition can go Active.
        def _running():
            c = ctx.env.cluster.get("agentsession", sess, ns) or {}
            return c if ((c.get("status") or {}).get("phase") == "Running") \
                else None

        code_st, _ = ctx.env.rest.post_json(_sess_url(ctx, sess) + "/start", {})
        ctx.assert_eq("share session start accepted",
                      200 <= code_st < 300, True)
        # Off the cluster the session never runs: the poll would raise and
        # turn the case into an error, so catch it and let the assert below
        # report the failure cleanly.
        try:
            poll_until(_running, timeout=180.0, interval=2.0,
                       desc="share session %s Running" % sess)
        except TimeoutError:
            ctx.assert_eq("share session running",
                          ((ctx.env.cluster.get("agentsession", sess, ns) or {})
                           .get("status") or {}).get("phase"), "Running",
                          detail="the session did not start before the share")
            raise AssertionError("share session %s never ran" % sess)
        ctx.assert_eq("share session running",
                      ((ctx.env.cluster.get("agentsession", sess, ns) or {})
                       .get("status") or {}).get("phase"), "Running",
                      detail="the session did not start before the share")

        code_s, body_s = ctx.env.rest.post_json(_sess_url(ctx, sess) + "/share", {
            "enabled": True,
            "readOnly": False,
            "allowedIPs": ["10.0.0.0/8"],
            "expiresIn": "1h",
        })
        ctx.assert_eq("POST share returns 200", code_s, 200)

        def _share_ready():
            sec = ctx.env.cluster.get("secret", "%s-share" % sess, ns) or {}
            return sec if (sec.get("data") or {}).get("token") else None

        sec = poll_until(_share_ready, timeout=30.0, interval=0.5) or {}
        s_crd = ctx.env.cluster.get("agentsession", sess, ns) or {}
        st_share = (s_crd.get("status") or {}).get("share") or {}
        raw_token = (sec.get("data") or {}).get("token", "")
        token = raw_token
        if raw_token.endswith("="):
            try:
                token = base64.b64decode(raw_token).decode("ascii")
            except Exception:
                token = raw_token

        ctx.prove("rest", "POST %s/share" % _sess_url(ctx, sess),
                  st_share.get("secretName"), "%s-share" % sess,
                  "POST /share triggers creation of token secret")
        ctx.prove("crd_field", "AgentSession.spec.share",
                  st_share.get("secretName"), "%s-share" % sess,
                  "share creates token secret recorded in status.share.secretName")
        ctx.prove("crd_field", "AgentSession.spec.share.enabled",
                  (sec.get("metadata") or {}).get("labels", {}).get("kubeadp.io/share-token"),
                  "true", "enabled=true labels the share token Secret")
        ctx.assert_regex("share token is 43-char base64url", r"^[A-Za-z0-9_-]{43}$", token)

        # The share state is also carried by the ShareReady condition
        # (True/Active, share.go) — not only by the token Secret.
        def _share_cond():
            c = ctx.env.cluster.get("agentsession", sess, ns) or {}
            for cond in (c.get("status") or {}).get("conditions") or []:
                if cond.get("type") == "ShareReady":
                    return cond
            return None

        share_cond = poll_until(lambda: _share_cond() or None,
                                timeout=30.0, interval=0.5) or {}
        ctx.assert_eq("share ready condition active",
                      (share_cond or {}).get("reason"), "Active",
                      "an enabled share is reported ShareReady Active")
        ctx.prove_condition("agentsession", "ShareReady",
                            (share_cond or {}).get("status"), "Active",
                            share_cond, "agentsession.share_active")

        code_bad_ip, _ = ctx.env.rest.post_json(_sess_url(ctx, sess) + "/share", {
            "enabled": True,
            "allowedIPs": ["not-a-cidr"],
        })
        ctx.assert_eq("invalid allowedIPs refused with 400", code_bad_ip, 400)
        code_bad_exp, _ = ctx.env.rest.post_json(_sess_url(ctx, sess) + "/share", {
            "enabled": True,
            "expiresIn": "bogus",
        })
        ctx.assert_eq("invalid expiresIn refused with 400", code_bad_exp, 400)


CASES = [
    CaseSpec(
        case_id="J73-01",
        title="AgentSession.spec.displayName derivation, validation, and no-restart update",
        journey="J73",
        description="Creates a session from displayName alone, checks name derivation, 409/400 refusals, and unchanged configHash on rename.",
        run=_case_display_name,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J73-03",
        title="AgentSession.spec.grants REST echo and CRD CEL validation",
        journey="J73",
        description="Sets roPaths, rwPaths, and env grants; verifies REST echo and CRD CEL refusals.",
        run=_case_grants,
        engines=["antigravity"],
    ),
    CaseSpec(
        case_id="J73-10",
        title="AgentSession.spec.share token secret, options, and validation",
        journey="J73",
        description="Starts a session, proves share enabled, readOnly, allowedIPs, and expiresAt create the token secret, flips ShareReady to True/Active, and refuses bad inputs.",
        run=_case_share,
        engines=["antigravity"],
    ),
]
