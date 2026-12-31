# Copyright Contributors to the kubeadp project
"""J522 - an Agent's quota settings take effect (provider budget + start-rate window).

One Agent configures a quota with a provider budget (spec.quota.provider with
accountKey and budgets.fiveHour.costUSD) and a start-rate pair
(spec.quota.maxJobStarts + spec.quota.windowSeconds). The provider fields are
rendered into the worker's [quota] config (account_key, five_hour_cost_usd),
and the start-rate window is enforced by the gate: with maxJobStarts=1 the
second job start within windowSeconds is held Queued.

Note: spec.quota.provider.windows.fiveHour.pacing has no effect (the worker
config renders pacing only for the weekly window) - reported, not proven.
"""

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until

JOURNEY = "J522"
J522_01_TITLE = "an Agent's quota provider budget and start-rate window take effect"
J522_01_DESC = (
    "One Agent sets a quota provider budget (provider.accountKey, "
    "provider.budgets.costUSD) and a start-rate pair (maxJobStarts, "
    "windowSeconds); the provider fields render into the worker's [quota] "
    "config and the start-rate window holds the second start within it."
)


def _ns(ctx):
    return ctx.run_config.namespace or ctx.run_config.namespace_hint


def _qtoml(ctx, agent, ns):
    cm = ctx.env.cluster.get("configmap", "%s-worker-config" % agent, ns) or {}
    txt = (cm.get("data") or {}).get("config.toml", "")
    return txt if "[quota]" in txt else None


def _job_phase(ctx, name, ns):
    j = ctx.env.cluster.get("job", name, ns) or {}
    return ((j.get("status") or {}).get("phase")) or ""


def run_j522_01(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("%s.carryable" % JOURNEY, ctx.env.mode, "fake")
        return
    c = ctx
    ns = _ns(c)
    agent = "j522-agent-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: c.env.cluster.delete_agent(agent, ns),
                    "delete agent %s" % agent)
        c.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            "quota": {
                "maxJobStarts": 1,
                "windowSeconds": 30,
                "provider": {
                    "accountKey": "j522-acct",
                    "enforcement": "Strict",
                    "budgets": {"fiveHour": {"costUSD": "12.5"}},
                },
            },
        })

        # provider fields -> the worker's [quota] config
        toml = poll_until(lambda: _qtoml(c, agent, ns), timeout=45, interval=0.5,
                          desc="worker-config [quota]") or ""
        c.prove_in("crd_field", "Agent.spec.quota.provider.accountKey",
                   'account_key = "j522-acct"', toml,
                   "accountKey renders into the worker's [quota] config")
        c.prove_in("crd_field", "Agent.spec.quota.provider.budgets.costUSD",
                   "five_hour_cost_usd = 12.5", toml,
                   "budgets.fiveHour.costUSD renders into the worker's [quota] config")

        # windowSeconds -> the start-rate gate holds the second start in the window
        job1 = c.env.create_job(c.case.case_id, engine, "noop", "scenario:noop",
                                agent=agent)
        job1_name = (job1.get("metadata") or {}).get("name")
        poll_until(lambda: _job_phase(c, job1_name, ns)
                   in ("Running", "Completed", "Failed"),
                   timeout=90, interval=1,
                   desc="job1 starts (a start is recorded in the window)")
        job2 = c.env.create_job(c.case.case_id, engine, "noop", "scenario:noop",
                                agent=agent)
        job2_name = (job2.get("metadata") or {}).get("name")
        held = poll_until(lambda: _job_phase(c, job2_name, ns) == "Queued",
                          timeout=40, interval=1,
                          desc="job2 held Queued within the start-rate window") or ""
        if held == "Queued":
            c.prove("crd_field", "Agent.spec.quota.windowSeconds", held, "Queued",
                    "with maxJobStarts=1 the second start is held Queued within "
                    "the windowSeconds start-rate window")
        else:
            c.assert_eq("Agent.spec.quota.windowSeconds", held, "Queued",
                        "the second start must be held Queued within the "
                        "start-rate window (job1 already consumed the start)")


CASES = [
    CaseSpec(case_id="%s-01" % JOURNEY, title=J522_01_TITLE,
             journey=JOURNEY, description=J522_01_DESC,
             run=run_j522_01),
]
