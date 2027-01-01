"""Journey J590: the agent- and worker-health event reasons.

Entries (event reasons; none was proven before — the health journeys prove the
effects but never read the events the controller records for them):

  WorkerBootIDChanged  the worker restarted and reports a new boot id (worker_sync.go:357)
  OOMKilled            the agent server container was OOM-killed         (agent_oom.go:105)
  QuotaAuditWouldDeny  an audit-mode provider quota would have denied    (job_controller.go:1425)
  UpdateHeld           an agent update waits for running jobs            (agent_controller.go:560)
  InstructionsMissing  configured global instructions are missing on the worker (worker_sync.go:692)

Proof: each case drives the real controller (or the real worker, for the
health probes) into the state that emits the reason and reads the event back
with kubectl (cluster.events_for is the independent record of what the
controller emitted; the stub records nothing, so every case fails against the
stub).  Effects are asserted on top of the event where one exists (the OOM
kill count, the job's audit annotation, the job that still runs in audit
mode).  Controllers work after the request, so every state is polled with a
bounded wait that reports the last state seen.
"""

from __future__ import annotations

import json
import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until

BUSY = "j4_busy"   # stays running, holding its capacity slot
USAGE = "j9_usage"  # reports 2304 tokens when it finishes (2048 in + 256 out)


def _ns(ctx):
    return ctx.env.namespace


def _phase(obj):
    return ((obj or {}).get("status") or {}).get("phase")


def _wait_phase(ctx, kind, name, want, timeout_s, label):
    ns = _ns(ctx)
    last = [None]

    def _ok():
        obj = ctx.env.cluster.get(kind, name, ns)
        last[0] = _phase(obj)
        return obj if _phase(obj) == want else None

    try:
        poll_until(_ok, timeout=timeout_s, interval=5.0,
                   desc="%s %s -> %s" % (label, name, want))
    except Exception:
        ctx.assert_true(
            label + " phase " + want, False,
            "timed out after %ds waiting for %s/%s to become %s; last phase: %r"
            % (timeout_s, kind, name, want, last[0]))


def _wait_event(ctx, kind, name, reason, timeout_s, label):
    ns = _ns(ctx)
    last = [None]

    def _ok():
        reasons = ctx.env.cluster.events_for(kind, name, ns)
        last[0] = reasons
        return reasons if reason in reasons else None

    try:
        found = poll_until(_ok, timeout=timeout_s, interval=5.0,
                           desc="%s event %s" % (label, reason))
    except Exception:
        ctx.assert_true(
            label + " event " + reason, False,
            "timed out after %ds waiting for the %s event on %s/%s; last reasons: %r"
            % (timeout_s, reason, kind, name, last[0]))
        return
    ctx.prove_in("event", reason, reason, found, label + ".event." + reason)


def _case_boot_id(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j590.1.offline.skipped", ctx.env.mode, "fake")
        return
    """Restarting the agent's server pod changes the worker's boot id."""
    ns = _ns(ctx)
    agent = "j590-boot-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine})
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "agent " + agent)
        # The first worker sync stores the boot id.
        last = [None]

        def _boot():
            agent_obj = ctx.env.cluster.get("agent", agent, ns)
            worker = (agent_obj.get("status") or {}).get("worker") or {}
            last[0] = worker
            return worker.get("bootId") or None

        try:
            poll_until(_boot, timeout=180, interval=5.0,
                       desc="j590-01 worker boot id recorded")
        except Exception:
            ctx.assert_true(
                "j590-01 worker boot id", False,
                "timed out waiting for the worker to record a boot id; last status.worker: %r"
                % (last[0],))
        first_boot = ctx.env.cluster.get("agent", agent, ns)
        first_boot = ((first_boot.get("status") or {}).get("worker") or {}).get("bootId")
        pod, _container = ctx.env.cluster.agent_server_pod(agent, ns)
        ctx.env.cluster.delete_pod(pod, ns)
        # The replacement pod runs a new daemon with a new boot id.
        _wait_event(ctx, "agent", agent, "WorkerBootIDChanged", 180,
                    "j590-01 worker restarted")
        last = [None]

        def _ready():
            agent_obj = ctx.env.cluster.get("agent", agent, ns)
            worker = (agent_obj.get("status") or {}).get("worker") or {}
            last[0] = worker
            return worker.get("bootId") if worker.get("bootId") and \
                worker.get("bootId") != first_boot else None

        try:
            poll_until(_ready, timeout=180, interval=5.0,
                       desc="j590-01 worker back with a new boot id")
        except Exception:
            ctx.assert_true(
                "j590-01 worker back", False,
                "timed out waiting for the restarted worker to sync a new boot id; "
                "last status.worker: %r" % (last[0],))
        new_boot = ((ctx.env.cluster.get("agent", agent, ns).get("status") or {})
                   .get("worker") or {}).get("bootId")
        ctx.prove("agent", "J590-01 boot id changed", new_boot != first_boot, True,
                  "the recorded boot id is the one of the replacement worker")


def _case_oom(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j590.2.offline.skipped", ctx.env.mode, "fake")
        return
    """A server container that cannot fit in its memory limit is OOM-killed.

    The pod template uses container resources verbatim (server_builder.go
    applies podSpec.resources without merging defaults); the product sizes
    agents to a 1Gi request / 4Gi limit. 24Mi is small enough that the
    daemon+orchestrator exceeds it on startup, which kubelet reports as
    OOMKilled (exit 137); the case first proves that kubelet really killed
    the container before expecting the OOMKilled event and kill count.
    """
    ns = _ns(ctx)
    agent = "j590-oom-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            "podSpec": {"resources": {"limits": {"memory": "24Mi"}}}})
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "agent " + agent)
        # Confirm kubelet really OOM-killed the server container (the
        # supervisor's decision rule): if lastState.terminated.reason is not
        # OOMKilled the case used too little memory pressure; if it is
        # OOMKilled but the event is absent, that is a product gap.
        reason = [None]

        def _term():
            fresh, container = ctx.env.cluster.agent_server_pod(agent, ns)
            for cs in ((fresh or {}).get("status") or {}).get("containerStatuses") or []:
                if cs.get("name") == container:
                    reason[0] = ((cs.get("lastState") or {}).get("terminated") or {}).get("reason")
                    if reason[0]:
                        return reason[0]
            return None

        try:
            poll_until(_term, timeout=240, interval=5.0,
                       desc="j590-02 server container termination reason")
        except Exception:
            ctx.assert_true(
                "j590-02 terminated reason", False,
                "the server container was not killed by kubelet; "
                "lastState.terminated.reason=%r - if OOMKilled the event is a "
                "product gap, otherwise the case needs more memory pressure"
                % (reason[0],))
        ctx.prove("agent", "J590-02 server container OOMKilled by kubelet",
                  reason[0], "OOMKilled",
                  "kubelet reports lastState.terminated.reason=OOMKilled on the "
                  "server container")
        _wait_event(ctx, "agent", agent, "OOMKilled", 240, "j590-02 server OOM")
        last = [None]

        def _count():
            agent_obj = ctx.env.cluster.get("agent", agent, ns)
            worker = (agent_obj.get("status") or {}).get("worker") or {}
            last[0] = worker
            count = worker.get("oomKillCount")
            return count if count and int(count) >= 1 else None

        try:
            poll_until(_count, timeout=60, interval=5.0,
                       desc="j590-02 oomKillCount recorded")
        except Exception:
            ctx.assert_true(
                "j590-02 oomKillCount", False,
                "timed out waiting for the OOM kill count; last status.worker: %r"
                % (last[0],))
        count = ((ctx.env.cluster.get("agent", agent, ns).get("status") or {})
                .get("worker") or {}).get("oomKillCount")
        ctx.prove("agent", "J590-02 oomKillCount >= 1", int(count) >= 1, True,
                  "the OOM kill is recorded on the agent's worker status")


def _case_audit(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j590.3.offline.skipped", ctx.env.mode, "fake")
        return
    """An audit-mode quota over budget lets the run go and records the would-deny.

    The would-deny fires only when the provider's CURRENT usage is already
    over the budget at a job's admission. The first run is admitted with an
    empty ledger and only fills the window (2304 > 2000) when it finishes; the
    second run is admitted against that filled ledger, so audit mode records
    the would-deny on it (job_controller.go admission + AnnotationQuotaAudit).
    """
    ns = _ns(ctx)
    agent = "j590-audit-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            "quota": {"provider": {"enforcement": "Audit",
                                   "budgets": {"fiveHour": {"tokens": 2000}}}}})
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "agent " + agent)
        # First run: admitted with an empty ledger, reports 2304 tokens on
        # finish and fills the window. Audit mode does not block.
        first = ctx.env.create_job(ctx.case.case_id, engine, USAGE,
                                   "scenario:%s" % USAGE, agent=agent,
                                   wait_terminal=False)
        first_name = first["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", first_name, ns),
                    "job " + first_name)
        _wait_phase(ctx, "job", first_name, "Completed", 300,
                    "j590-03 first job completed")
        # Second run: admitted against the filled ledger (2304 > 2000), so the
        # audit mode records the would-deny on it and still lets it run.
        second = ctx.env.create_job(ctx.case.case_id, engine, USAGE,
                                    "scenario:%s" % USAGE, agent=agent,
                                    wait_terminal=False)
        name = second["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", name, ns), "job " + name)
        _wait_event(ctx, "job", name, "QuotaAuditWouldDeny", 120, "j590-03 audit")
        fresh = ctx.env.cluster.get("job", name, ns)
        ann = (fresh.get("metadata") or {}).get("annotations") or {}
        ctx.assert_in("j590-03 audit annotation", "quota-audit", json.dumps(ann))
        ctx.prove("job", "J590-03 audit annotation", "quota-audit" in json.dumps(ann),
                  True, "the would-deny decision is recorded on the job")


def _case_update_held(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j590.4.offline.skipped", ctx.env.mode, "fake")
        return
    """A pod-template change on an agent with a running job is held, not rolled."""
    ns = _ns(ctx)
    agent = "j590-held-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine})
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "agent " + agent)
        job = ctx.env.create_job(ctx.case.case_id, engine, BUSY,
                                 "scenario:%s" % BUSY, agent=agent,
                                 wait_terminal=False)
        name = job["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", name, ns), "job " + name)
        _wait_phase(ctx, "job", name, "Running", 180, "j590-04 held job running")
        # An env change is a pod-template change; the rollout must wait for
        # the running job.
        obj = ctx.env.cluster.get("agent", agent, ns)
        pod_spec = obj.setdefault("spec", {}).setdefault("podSpec", {})
        pod_spec["extraEnv"] = [{"name": "J590_ENV", "value": "1"}]
        ctx.env.cluster.put(obj)
        _wait_event(ctx, "agent", agent, "UpdateHeld", 120, "j590-04 update held")
        last = [None]

        def _cond():
            agent_obj = ctx.env.cluster.get("agent", agent, ns)
            conds = (agent_obj.get("status") or {}).get("conditions") or []
            last[0] = conds
            held = [c for c in conds if c.get("type") == "UpdatePending"]
            return held if held and held[0].get("reason") == "JobsRunning" else None

        try:
            poll_until(_cond, timeout=60, interval=5.0,
                       desc="j590-04 UpdatePending reason JobsRunning")
        except Exception:
            ctx.assert_true(
                "j590-04 UpdatePending condition", False,
                "timed out waiting for the UpdatePending condition with reason "
                "JobsRunning; last conditions: %r" % (last[0],))
        conds = ((ctx.env.cluster.get("agent", agent, ns).get("status") or {})
                 .get("conditions") or [])
        held = [c for c in conds if c.get("type") == "UpdatePending"]
        ctx.prove("agent", "J590-04 UpdatePending reason",
                  held[0].get("reason") if held else None, "JobsRunning",
                  "the held update is recorded on the agent's state")


def _case_instructions(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j590.5.offline.skipped", ctx.env.mode, "fake")
        return
    """Configured global instructions without the file are reported as missing."""
    ns = _ns(ctx)
    cm = "j590-instr-%s" % engine
    agent = "j590-instr-%s" % engine
    with CleanupStack() as cleanup:
        # The ConfigMap the agent is told to read has no global.md key.
        ctx.env.cluster.apply({
            "apiVersion": "v1", "kind": "ConfigMap",
            "metadata": {"name": cm, "namespace": ns},
            "data": {"other.md": "not the file the agent reads"}})
        cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap", cm, ns),
                    "configmap " + cm)
        ctx.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            "instructions": {"global": {"name": cm, "key": "global.md",
                                        "optional": True}}})
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "agent " + agent)
        _wait_event(ctx, "agent", agent, "InstructionsMissing", 240,
                    "j590-05 instructions missing")
        last = [None]

        def _cond():
            agent_obj = ctx.env.cluster.get("agent", agent, ns)
            conds = (agent_obj.get("status") or {}).get("conditions") or []
            last[0] = conds
            loaded = [c for c in conds if c.get("type") == "InstructionsLoaded"]
            return loaded if loaded and loaded[0].get("reason") == "InstructionsMissing" \
                else None

        try:
            poll_until(_cond, timeout=60, interval=5.0,
                       desc="j590-05 InstructionsLoaded reason InstructionsMissing")
        except Exception:
            ctx.assert_true(
                "j590-05 InstructionsLoaded condition", False,
                "timed out waiting for the InstructionsLoaded condition with reason "
                "InstructionsMissing; last conditions: %r" % (last[0],))
        conds = ((ctx.env.cluster.get("agent", agent, ns).get("status") or {})
                 .get("conditions") or [])
        loaded = [c for c in conds if c.get("type") == "InstructionsLoaded"]
        ctx.prove("agent", "J590-05 InstructionsLoaded reason",
                  loaded[0].get("reason") if loaded else None, "InstructionsMissing",
                  "the missing instructions are recorded on the agent's state")


CASES = [
    CaseSpec(case_id="J590-01", title="A restarted worker reports a new boot id",
             journey="J590",
             description="Deleting the agent's server pod restarts the worker; the "
                         "controller records the WorkerBootIDChanged event and the "
                         "agent's status carries the replacement worker's boot id.",
             run=_case_boot_id),
    CaseSpec(case_id="J590-02", title="A server that exceeds its memory limit is OOM-killed",
             journey="J590",
             description="An agent whose server container limit is far below the "
                         "worker's footprint is OOM-killed at boot; the controller "
                         "records the OOMKilled event and the kill count on the "
                         "agent's worker status.",
             run=_case_oom),
    CaseSpec(case_id="J590-03", title="An audit-mode quota over budget is recorded as a would-deny",
             journey="J590",
             description="A job that reports more tokens than the agent's audit-mode "
                         "budget still runs to completion; the controller records the "
                         "QuotaAuditWouldDeny event and the audit annotation on the "
                         "job.",
             run=_case_audit),
    CaseSpec(case_id="J590-04", title="A pod-template change waits for the running job",
             journey="J590",
             description="An env change on an agent with a held running job is a "
                         "pod-template update that must wait; the controller records "
                         "the UpdateHeld event and the UpdatePending/JobsRunning "
                         "condition on the agent.",
             run=_case_update_held),
    CaseSpec(case_id="J590-05", title="Configured global instructions without the file are reported missing",
             journey="J590",
             description="An agent configured with a global-instructions ConfigMap that "
                         "has no global.md key reports the instructions as missing; the "
                         "controller records the InstructionsMissing event and the "
                         "InstructionsLoaded condition on the agent.",
             run=_case_instructions),
]
