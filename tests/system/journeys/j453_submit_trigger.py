"""Journey J453: the controller's submit retry and the cron trigger path.

When the agent's worker does not answer, the direct submit retries with
backoff and stamps kubeadp.io/submit-attempts and kubeadp.io/submit-next-retry
on the Job (internal/controller/job_direct_submit.go:33-34,492-493); once the
worker answers both annotations are removed (:516-521). The cron controller
consumes a kubeadp.io/trigger annotation on the CronJob and creates the child
run through the same gate as the schedule
(internal/controller/cronjob_controller.go:89-99).

The worker is cut off from the network (the pod stays up,
the HTTP server stops answering, the submit times out and retries), then
reconnected.
"""

from __future__ import annotations

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until

ENGINES = ["opencode"]
_BASE = "kubeadp.io/"
_WAIT = 60.0


def _cond(obj, ctype):
    for c in ((obj.get("status") or {}).get("conditions") or []):
        if c.get("type") == ctype:
            return c
    return {}


def _annotations(ctx, kind, name, ns):
    obj = ctx.env.cluster.get(kind, name, ns) or {}
    return (obj.get("metadata") or {}).get("annotations") or {}


def _wait_agent_ready(ctx, cluster, agent, ns, timeout=240.0):
    last = [{}]

    def _ready():
        obj = cluster.get("agent", agent, ns) or {}
        last[0] = obj
        return obj if (obj.get("status") or {}).get("ready") is True else None

    try:
        return poll_until(_ready, timeout=timeout, interval=5.0,
                          desc="agent %s ready" % agent)
    except TimeoutError:
        return last[0]


def run_submit_retry(ctx, engine):
    """The submit retries while the worker is frozen, then succeeds."""
    ns = ctx.env.namespace
    proj = "sys-j453-p-%s" % engine
    agent = "sys-j453-a-%s" % engine
    job = "sys-j453-j-%s" % engine
    cluster = ctx.env.cluster

    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_job(job, ns), "delete job " + job)
        cleanup.add(lambda: cluster.delete_agent(agent, ns),
                    "delete agent " + agent)
        cleanup.add(lambda: cluster.delete_project(proj, ns),
                    "delete project " + proj)

        cluster.create_project(proj, ns, {"displayName": "j453 submit"})
        stored_p = ((cluster.get("project", proj, ns) or {}).get("spec") or {})
        ctx.assert_eq("j453.project.stored", stored_p.get("displayName", ""),
                      "j453 submit",
                      detail="the project did not store its displayName")
        cluster.create_agent(agent, ns, {"engine": engine,
                                         "projects": [{"name": proj}],
                                         "workspaceDir": "/workspace"})
        stored_a = ((cluster.get("agent", agent, ns) or {}).get("spec") or {})
        ctx.assert_eq("j453.agent.stored", stored_a.get("engine", ""), engine,
                      detail="the agent did not store its engine")
        obj = _wait_agent_ready(ctx, cluster, agent, ns)
        ctx.assert_eq("j453.agent.ready", (obj.get("status") or {}).get("ready"),
                      True, detail="the agent never became ready")
        pods = cluster.list_labeled("pod", ns, "kubeadp.io/agent", agent)
        pod = ((pods[0].get("metadata") or {}).get("name", "") if pods else "")
        ctx.assert_eq("j453.pod.found", pod != "", True,
                      detail="no server pod for %s" % agent)

        # Freeze the daemon: the submit has no answer to reach.
        cluster.cut_off(pod, ns)

        # The operator's job: admitted by the API server, submitted to a
        # worker that cannot answer.
        cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Job",
            "metadata": {"name": job, "namespace": ns},
            "spec": {
                "agentRef": {"name": agent},
                "project": proj,
                "model": "mock-model-a",
                "description": "j453 submit retry",
            },
        })
        stored_j = ((cluster.get("job", job, ns) or {}).get("spec") or {})
        ctx.assert_eq("j453.job.stored",
                      ((stored_j.get("agentRef") or {}).get("name", "")), agent,
                      detail="the job did not store its agentRef")

        attempts = ""
        nxt = ""
        try:
            def _retrying():
                nonlocal attempts, nxt
                anns = _annotations(ctx, "job", job, ns)
                attempts = anns.get(_BASE + "submit-attempts", "")
                nxt = anns.get(_BASE + "submit-next-retry", "")
                return attempts if attempts not in ("", "0") else None
            poll_until(_retrying, timeout=120.0, interval=3.0,
                       desc="submit-attempts annotation")
        except TimeoutError:
            attempts = _annotations(ctx, "job", job, ns).get(
                _BASE + "submit-attempts", "")

        # The frozen worker is thawed before any assert so the case never
        # leaves a stopped daemon behind.
        cluster.reconnect(pod, ns)

        jobj = cluster.get("job", job, ns) or {}
        ctx.assert_eq("j453.submit.attempts", attempts != "", True,
                      detail="the submit never retried: annotations=%s phase=%r conds=%s"
                             % (str(_annotations(ctx, "job", job, ns))[-300:],
                                (jobj.get("status") or {}).get("phase"),
                                str((jobj.get("status") or {}).get("conditions") or [])[-300:]))
        ctx.prove('kubeadp_io', _BASE + "submit-attempts",
                  attempts.isdigit() and int(attempts) >= 1, True,
                  label="j453.submit-attempts.effect")
        shape = len(nxt) == 20 and nxt[4] == "-" and nxt[10] == "T"
        ctx.assert_eq("j453.submit.next.shape", shape, True,
                      detail="submit-next-retry=%r" % nxt)
        ctx.prove('kubeadp_io', _BASE + "submit-next-retry", shape, True,
                  label="j453.submit-next-retry.effect")

        # Recovery: the submit succeeds and both annotations are removed.
        cleared = {}
        try:
            def _cleared():
                nonlocal cleared
                cleared = _annotations(ctx, "job", job, ns)
                return cleared if (_BASE + "submit-attempts") not in cleared else None
            poll_until(_cleared, timeout=180.0, interval=3.0,
                       desc="submit annotations removed")
        except TimeoutError:
            cleared = _annotations(ctx, "job", job, ns)
        ctx.assert_eq("j453.submit.cleared",
                      (_BASE + "submit-attempts") in cleared, False,
                      detail="annotations=%s" % str(cleared)[-300:])
        obj = _wait_agent_ready(ctx, cluster, agent, ns)
        ctx.assert_eq("j453.agent.recovered",
                      (obj.get("status") or {}).get("ready"), True,
                      detail="the agent never recovered")


def run_cron_trigger_annotation(ctx, engine):
    """The kubeadp.io/trigger annotation creates the child run."""
    ns = ctx.env.namespace
    proj = "sys-j453-c-%s" % engine
    agent = "sys-j453-c-agent-%s" % engine
    cron = "sys-j453-cron-%s" % engine
    cluster = ctx.env.cluster

    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_agent(agent, ns),
                    "delete agent " + agent)
        cleanup.add(lambda: cluster.delete_project(proj, ns),
                    "delete project " + proj)

        cluster.create_project(proj, ns, {"displayName": "j453 trigger"})
        stored_p = ((cluster.get("project", proj, ns) or {}).get("spec") or {})
        ctx.assert_eq("j453.cron.project", stored_p.get("displayName", ""),
                      "j453 trigger",
                      detail="the project did not store its displayName")
        cluster.create_agent(agent, ns, {"engine": engine,
                                         "projects": [{"name": proj}],
                                         "workspaceDir": "/workspace"})
        stored_a = ((cluster.get("agent", agent, ns) or {}).get("spec") or {})
        ctx.assert_eq("j453.cron.agent", stored_a.get("engine", ""), engine,
                      detail="the agent did not store its engine")
        cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "CronJob",
            "metadata": {"name": cron, "namespace": ns},
            "spec": {
                "schedule": "0 5 31 2 *",
                "jobTemplate": {"spec": {
                    "agentRef": {"name": agent},
                    "project": proj,
                    "model": "mock-model-a",
                    "description": "j453 triggered child",
                }},
            },
        })
        stored_c = ((cluster.get("cronjob", cron, ns) or {}).get("spec") or {})
        ctx.assert_eq("j453.cron.schedule", stored_c.get("schedule", ""),
                      "0 5 31 2 *",
                      detail="the cron did not store its schedule")

        code, raw = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/cronjobs/%s/trigger" % (ns, cron), {})
        ctx.assert_eq("j453.trigger.patch", code, 200,
                      detail="the trigger request failed: %s" % str(raw)[-200:])

        children = []
        try:
            def _child():
                nonlocal children
                children = cluster.list_labeled("job", ns,
                                                _BASE + "cronjob", cron)
                return children if children else None
            poll_until(_child, timeout=120.0, interval=3.0,
                       desc="triggered child job")
        except TimeoutError:
            children = cluster.list_labeled("job", ns, _BASE + "cronjob", cron)
        ctx.assert_eq("j453.trigger.child", children != [], True,
                      detail="no child run appeared under the cron")
        ctx.prove('kubeadp_io', _BASE + "trigger", children != [], True,
                  label="j453.trigger.effect")

        for child in children:
            name = (child.get("metadata") or {}).get("name", "")
            if name:
                cleanup.add(lambda n=name: cluster.delete_job(n, ns),
                            "delete child " + name)


CASES = [
    CaseSpec("J453-01", "the submit retries while the worker is frozen",
             "annotations", "submit-attempts and submit-next-retry come and go",
             run=run_submit_retry),
    CaseSpec("J453-02", "a cron trigger by annotation",
             "annotations", "kubeadp.io/trigger creates the child run",
             run=run_cron_trigger_annotation),
]
