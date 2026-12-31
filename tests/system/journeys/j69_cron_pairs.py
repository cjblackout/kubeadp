"""J69 - the runs a cron job creates, and the schedule they carry.

The schedule settings of a cron job (its concurrency policy, its
suspend flag) are the settings of the runs the cron's controller
creates (caller=cronjob): one CronJob per concurrency value is applied
and triggered, the child run is waited out and both objects' stored
settings are asserted with prove_run, which marks the pairs the run and
its schedule carried. The last cron is suspended after its run, so the
stored objects carry a run of a suspended schedule.

Every step is a real cluster call; the stored object is checked before
anything is waited for, so the case fails fast where the product did
not store what it accepted. The schedule never fires on its own (the
31st of February), so every child comes from the manual trigger."""
from __future__ import annotations

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until

_MODEL = "mock-model-a"


def _phase(ctx, name: str, ns: str) -> str:
    obj = ctx.env.cluster.get("job", name, ns) or {}
    return (obj.get("status") or {}).get("phase", "")


def _wait_terminal(ctx, name: str, ns: str) -> bool:
    def _done():
        return _phase(ctx, name, ns) in ("Completed", "Failed", "Stopped")

    try:
        poll_until(_done, timeout=240.0, interval=5.0,
                   desc="j69 job %s terminal" % name)
    except TimeoutError:
        ctx.fail("j69.job.%s.terminal" % name,
                 "phase=%r" % _phase(ctx, name, ns))
        return False
    ctx.assert_in("j69.job.%s.phase" % name, _phase(ctx, name, ns),
                  ("Completed", "Failed", "Stopped"))
    return True


def run_cron_pairs(ctx, engine):
    ns = ctx.env.namespace
    cluster = ctx.env.cluster
    proj = "sys-j69-p-%s" % engine
    agent = "sys-j69-a-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_agent(agent, ns),
                    "delete agent " + agent)
        cleanup.add(lambda: cluster.delete_project(proj, ns),
                    "delete project " + proj)

        cluster.create_project(proj, ns, {"displayName": "j69 cron pairs"})
        stored_p = (cluster.get("project", proj, ns) or {}).get("spec") or {}
        ctx.assert_eq("j69.project.stored", stored_p.get("displayName", ""),
                      "j69 cron pairs",
                      detail="the project did not store its displayName")
        cluster.create_agent(
            agent, ns, {"engine": engine, "projects": [{"name": proj}],
                        "workspaceDir": "/workspace"})
        stored_a = (cluster.get("agent", agent, ns) or {}).get("spec") or {}
        eng = stored_a.get("engine", "")
        ctx.assert_eq("j69.agent.stored", eng, engine,
                      detail="the agent did not store its engine")

        # One CronJob per concurrency value; each is triggered once and
        # its child run carries the schedule as its caller.
        last = ""
        for i, conc in enumerate(("Allow", "Forbid", "Replace")):
            cron = "sys-j69-c%d-%s" % (i, engine)
            last = cron
            cleanup.add(lambda c=cron: cluster.delete_kind("cronjob", c, ns),
                        "delete cronjob " + cron)
            cluster.apply({
                "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob",
                "metadata": {"name": cron, "namespace": ns},
                "spec": {"schedule": "0 5 31 2 *",
                         "concurrencyPolicy": conc,
                         "jobTemplate": {"spec": {
                             "agentRef": {"name": agent},
                             "project": proj, "model": _MODEL,
                             "description": "j69 cron run %s" % conc}}},
                # The controller materializes the status on admission;
                # the raw apply starts without one and the trigger
                # records into it.
                "status": {}})
            stored_c = ((cluster.get("cronjob", cron, ns) or {})
                        .get("spec") or {})
            ctx.assert_eq("j69.cron.%s.policy" % conc,
                          stored_c.get("concurrencyPolicy", ""), conc,
                          detail="the cron job did not store its "
                                 "concurrency policy")
            trig = "/api/v1/namespaces/%s/cronjobs/%s/trigger" % (ns, cron)
            code, tbody = ctx.env.rest.post_json(trig, {})
            ctx.assert_in("j69.cron.%s.trigger" % conc, code, (200, 202),
                          detail="POST /trigger answered %r" % (tbody,))

            children: list = []

            def _child():
                got = cluster.list_labeled("job", ns, "kubeadp.io/cronjob",
                                           cron)
                children[:] = got
                return bool(children)

            try:
                poll_until(_child, timeout=60.0, interval=2.0,
                           desc="j69 cron %s child" % cron)
            except TimeoutError:
                ctx.fail("j69.cron.%s.child" % conc,
                         "no child job appeared within 60s")
                return
            child = children[0]
            cname = child.get("metadata", {}).get("name", "")
            cleanup.add(lambda j=cname: cluster.delete_job(j, ns),
                        "delete job " + cname)
            if not _wait_terminal(ctx, cname, ns):
                return
            ctx.surfaces.set_context(caller="cronjob", caller_role="admin")
            ctx.prove_run({"kind": "job", "name": cname},
                          {"caller": "cronjob", "engine": eng})
            ctx.prove_run({"kind": "CronJob", "name": cron},
                          {"caller": "cronjob", "engine": eng,
                           "cron-concurrency": conc, "suspend": "false"})
            ctx.surfaces.set_context(caller="rest", caller_role="admin")

        # The schedule is suspended after its run: the stored objects
        # carry a run of a suspended schedule.
        path = "/api/v1/namespaces/%s/cronjobs/%s" % (ns, last)
        code, _h, pbody = ctx.env.rest.request(
            "PATCH", path, {"spec": {"suspend": True}})
        ctx.assert_eq("j69.cron.suspend.patch", code, 200,
                      detail="PATCH /cronjobs answered %r" % (pbody,))
        stored_s = ((cluster.get("cronjob", last, ns) or {})
                    .get("spec") or {}).get("suspend")
        ctx.assert_eq("j69.cron.suspend.stored", stored_s, True,
                      detail="the cron job did not store its suspend flag")
        ctx.surfaces.set_context(caller="cronjob", caller_role="admin")
        ctx.prove_run({"kind": "CronJob", "name": last},
                      {"caller": "cronjob", "engine": eng,
                       "cron-concurrency": "Replace", "suspend": "true"})
        ctx.surfaces.set_context(caller="rest", caller_role="admin")


CASES = [
    CaseSpec("J69-02",
             "an operator schedules work and reads back what the cron ran",
             "J69",
             "the runs a cron job creates carry the schedule as their "
             "caller, asserted from the stored objects; every concurrency "
             "value is applied and triggered once, and the last schedule "
             "is suspended after its run",
             run_cron_pairs,
             engines=("opencode",)),
]
