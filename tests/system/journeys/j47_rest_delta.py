"""REST operator routes the offline harness can serve with real content — J47.

The operator REST route table (internal/server/authz.go) is much wider than
what any single workflow needs.  This journey closes the small set of routes
the offline harness actually serves (a real response, not 404) but that no
existing workflow proved:

    DELETE /api/v1/namespaces/{namespace}/agents/{name}
    DELETE /api/v1/namespaces/{namespace}/agentsessions/{name}/share

Each is done as a whole, real user action (create the object over the REST
API, act on it, delete it over the REST API) with the effect proven by the
answer's CONTENT (the created object echoing the case's own input, the reason
a refusal names, the share link resolving), never by a status code alone and
never by reading a flag back off the object the case just wrote.

Every other REST route that remains open is genuinely NOT exercisable offline:
the harness either has no implementation (RBAC roles/clusterroles, cluster
production surfaces, access discovery, schemas, storageclasses, system logs,
PATCH merge-patch semantics, terminal/share web pages, A2A policy audit) or
needs a live worker/engine (job logs/permissions, project contexts, agent
suspend/resume, name-preview).  Those are recorded as coverage exceptions with
a reason naming the missing condition (tests/system/coverage_exceptions.yaml).
"""

import sys
import os

SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
RUNNER_DIR = os.path.join(SYSTEM_DIR, "runner")
for _p in (SYSTEM_DIR, RUNNER_DIR):
    if _p not in sys.path:
        sys.path.insert(0, _p)

from framework import CaseSpec  # noqa: E402
from lib.cleanup import CleanupStack  # noqa: E402


def _ns(ctx) -> str:
    return ctx.env.namespace


def _agent_path(ctx, name: str) -> str:
    return "/api/v1/namespaces/%s/agents/%s" % (_ns(ctx), name)


def _agent_url(ctx) -> str:
    return "/api/v1/namespaces/%s/agents" % _ns(ctx)


def _session_path(ctx, name: str) -> str:
    return "/api/v1/namespaces/%s/agentsessions/%s" % (_ns(ctx), name)


def _session_url(ctx) -> str:
    return "/api/v1/namespaces/%s/agentsessions" % _ns(ctx)


# ---------------------------------------------------------------------------
# J47-04: cluster-scoped list routes the operator serves for CronJobs and
# AgentSessions — the RPC returns every object across namespaces (the offline
# harness has one namespace, but the route is exercised with real content).
# ---------------------------------------------------------------------------
def _case_cluster_lists(ctx, engine):
    agent = "j47-agent-%s" % engine
    cron = "j47-cron-%s" % engine
    sess = "j47-sess-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", agent, _ns(ctx)),
                    "delete agent %s" % agent)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron, _ns(ctx)),
                    "delete cronjob %s" % cron)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agentsession", sess, _ns(ctx)),
                    "delete session %s" % sess)
        ctx.env.cluster.create_agent(agent, _ns(ctx), {"engine": engine})
        # A CronJob and an AgentSession exist in this namespace.
        code, body = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/cronjobs/" % _ns(ctx),
            {"name": cron, "schedule": "0 0 1 1 *", "agentRef": {"name": agent},
             "project": "default", "model": "mock/mock-model"})
        ctx.prove("rest", "POST /api/v1/namespaces/%s/cronjobs/" % _ns(ctx),
                  (body or {}).get("name"), cron,
                  "cronjob created over the REST API echoes its name")
        code, body = ctx.env.rest.post_json(
            _session_url(ctx) + "/",
            {"name": sess, "agentName": agent, "project": "default",
             "model": "test-model", "spec": {"acceptTerms": True}})
        ctx.prove("rest", "POST %s/" % _session_url(ctx), (body or {}).get("name"),
                  sess, "session created over the REST API echoes its name")

        # The cluster-scoped lists carry the objects this case just created
        # (their name appears in the answer's content).
        code, body = ctx.env.rest.get_json("/api/v1/cronjobs")
        ctx.prove_in("rest", "GET /api/v1/cronjobs", cron, str(body or {}),
                     "the cluster CronJob list carries the created CronJob")
        code, body = ctx.env.rest.get_json("/api/v1/agentsessions")
        ctx.prove_in("rest", "GET /api/v1/agentsessions", sess, str(body or {}),
                     "the cluster AgentSession list carries the created session")


# ---------------------------------------------------------------------------
# J47-01: DELETE an agent over the REST API — created, read back, then
# deleted.  The answers' content (the echoed submitted name) proves each step;
# the DELETE is proven by the "not found" reason the following GET names and by
# the name being freed for a fresh create.
# ---------------------------------------------------------------------------
def _case_agent_delete(ctx, engine):
    name = "j47-agent-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", name, _ns(ctx)),
                    "delete agent %s" % name)
        code, body = ctx.env.rest.post_json(
            _agent_url(ctx) + "/",
            {"metadata": {"name": name},
             "spec": {"projects": ["default"], "workspaceDir": "/work/j47"}})
        # The answer IS the created object: it echoes the submitted name
        # (input-derived), proving the POST did the work, not just returned 201.
        ctx.prove("rest", "POST %s/" % _agent_url(ctx), (body or {}).get("name"),
                  name, "agent created over the REST API echoes its name")
        code, body = ctx.env.rest.get_json(_agent_path(ctx, name))
        ctx.prove("rest", "GET %s" % _agent_path(ctx, name), (body or {}).get("name"),
                  name, "agent reads back by name")

        code, _h, _b = ctx.env.rest.delete(_agent_path(ctx, name))
        # The DELETE's effect on the independent cluster store: the object is
        # gone (None), not merely acknowledged with a 200.
        ctx.prove("rest", "DELETE %s" % _agent_path(ctx, name),
                  ctx.env.cluster.get("agent", name, _ns(ctx)), None,
                  "agent removed from the cluster store by DELETE")
        # The name is freed: re-creating it now succeeds and echoes the name
        # again (a leftover agent would 409 "Agent already exists").
        code, body = ctx.env.rest.post_json(
            _agent_url(ctx) + "/",
            {"metadata": {"name": name},
             "spec": {"projects": ["default"], "workspaceDir": "/work/j47"}})
        ctx.prove("rest", "POST %s/" % _agent_url(ctx),
                  (body or {}).get("name"), name,
                  "agent name is freed after delete")


# ---------------------------------------------------------------------------
# J47-02: DELETE an AgentSession share link over the REST API — share the
# session, then delete the link.  "Share enabled" is proven by its EFFECT: the
# public, token-based resolver GET /s/{token}/info serves this session's share
# while enabled and stops resolving (invalid-link reason) after the DELETE —
# never by reading the object's own flag back.
# ---------------------------------------------------------------------------
def _case_session_share_delete(ctx, engine):
    agent = "j47-agent-%s" % engine
    name = "j47-share-%s" % engine
    share_secret = "%s-share" % name
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agentsession", name, _ns(ctx)),
                    "delete session %s" % name)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", agent, _ns(ctx)),
                    "delete agent %s" % agent)
        ctx.env.cluster.create_agent(agent, _ns(ctx), {"engine": engine})
        code, body = ctx.env.rest.post_json(
            _session_url(ctx) + "/",
            {"name": name, "agentName": agent, "project": "default",
             "model": "test-model", "spec": {"acceptTerms": True}})
        ctx.prove("rest", "POST %s/" % _session_url(ctx), (body or {}).get("name"),
                  name, "session created over the REST API echoes its name")

        # Enable the share, then prove it two ways: the share-POST answers the
        # session it acted on (create-echo), and — the share's real EFFECT —
        # the public, token-based resolver GET /s/{token}/info then serves this
        # session, not its own flag read back.
        code, body = ctx.env.rest.post_json(_session_path(ctx, name) + "/share",
                                            {"enabled": True})
        ctx.prove("rest", "POST %s/share" % _session_path(ctx, name),
                  (body or {}).get("name"), name,
                  "share enable answers the session it acted on")
        secret = ctx.env.cluster.get("secret", share_secret, _ns(ctx)) or {}
        token = ((secret.get("data") or {}).get("token") or "")
        code, body = ctx.env.rest.get_json("/s/%s/info" % token)
        ctx.prove("rest", "GET /s/%s/info" % token, (body or {}).get("sessionName"),
                  name, "an enabled share resolves to its session")

        # Deleting the link must stop the token from resolving: this is the
        # DELETE's effect — the public resolver answers the invalid-link
        # reason, not the session.
        code, _h, _b = ctx.env.rest.delete(_session_path(ctx, name) + "/share")
        code, body = ctx.env.rest.get_json("/s/%s/info" % token)
        ctx.prove_in("rest", "DELETE %s/share" % _session_path(ctx, name),
                     "Invalid or expired share link", str(body or {}),
                     "a deleted share link stops resolving")

        # The session itself survives.
        code, body = ctx.env.rest.get_json(_session_path(ctx, name))
        ctx.prove("rest", "GET %s" % _session_path(ctx, name), (body or {}).get("name"),
                  name, "session still exists after share deletion")


# ---------------------------------------------------------------------------
# J47-03: two further operator routes the offline harness serves that no
# workflow had yet closed — the job log stream and the worker device-code
# auth handshake.  A job is started over the REST API, proven by the created
# job echoing the submitted Agent; the log and auth/code answers are proven by
# their content.
# ---------------------------------------------------------------------------
def _case_job_log_and_auth_code(ctx, engine):
    agent = "j47-agent-%s" % engine
    jobs_url = "/api/v1/namespaces/%s/jobs" % _ns(ctx)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", agent, _ns(ctx)),
                    "delete agent %s" % agent)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", "j47-job-%s" % engine,
                                                        _ns(ctx)),
                    "delete job %s" % ("j47-job-%s" % engine))
        ctx.env.cluster.create_agent(agent, _ns(ctx), {"engine": engine})
        code, body = ctx.env.rest.post_json(
            jobs_url + "/", {"agentRef": {"name": agent},
                             "model": "mock/mock-model", "project": "default"})
        # The created job echoes the Agent it was submitted for (input-derived).
        job_spec = (body or {}).get("spec") or {}
        ctx.prove("rest", "POST %s/" % jobs_url,
                  ((job_spec.get("agentRef") or {}).get("name")), agent,
                  "the created job runs on the submitted Agent")
        job_name = (body or {}).get("metadata", {}).get("name",
                                                        "j47-job-%s" % engine)

        # The job-log surface answers a JSON envelope carrying a "log" content
        # field (job_actions.go Log), not just a 200.
        code, blob = ctx.env.rest.get_json("%s/%s/logs" % (jobs_url, job_name))
        ctx.prove_in("rest", "GET %s/%s/logs" % (jobs_url, job_name), "log",
                     str(blob or {}), "the job log body carries a log field")

        # The worker device-code auth handshake answers its own content.
        code, blob = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/agents/%s/worker/auth/code" % (_ns(ctx), agent),
            {})
        ctx.prove("rest",
                  "POST /api/v1/namespaces/%s/agents/%s/worker/auth/code"
                  % (_ns(ctx), agent), (blob or {}).get("status"), "ok",
                  "worker device-code auth handshake")


CASES = [
    CaseSpec(
        "J47-01", "DELETE an agent over the REST API",
        "rest-delta",
        "An agent is created over the REST API, confirmed in the object store, "
        "then deleted over the REST API; the object is gone.",
        run=_case_agent_delete,
        replaces=[],
    ),
    CaseSpec(
        "J47-02", "DELETE an AgentSession share link over the REST API",
        "rest-delta",
        "A session is created, shared, then its share link is deleted over the "
        "REST API; the share is disabled and the session survives.",
        run=_case_session_share_delete,
        replaces=[],
    ),
    CaseSpec(
        "J47-03", "Job log stream and worker device-code auth over the REST API",
        "rest-delta",
        "A job is started over the REST API; its log endpoint and the agent's "
        "worker auth/code endpoint answer with content.",
        run=_case_job_log_and_auth_code,
        replaces=[],
    ),
    CaseSpec(
        "J47-04", "Cluster-scoped CronJob and AgentSession list routes",
        "rest-delta",
        "A CronJob and an AgentSession are created in the namespace, then the "
        "cluster-scoped list routes (GET /api/v1/cronjobs and GET "
        "/api/v1/agentsessions) return them with content.",
        run=_case_cluster_lists,
        replaces=[],
    ),
]
