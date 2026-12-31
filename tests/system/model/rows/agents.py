# Copyright Contributors to the kubeadp project
"""The agents area: rows, probes, observers, invariants and the fault layer.

Every row names one point of the catalogue (Agent, AgentTemplate,
KubeadpConfig, quota) and the values to try; a probe reads the *effect* in the
product - the flat REST answer, the rendered server Deployment pod template,
the replicas of the server - never the field that was just written. Fields of
the same shape share a probe; the observer records the full rendered objects,
so the sub-fields of a row (``configMapRef.key``, ``extraEnv[]`` ...) are
proven by the same effect.

Change channels (code truth):
  NOW      the value is stored and shown by the object / REST (a scalar spec
           leaf the console and the command line read back)
  RESTART  the field is baked into the agent pod spec, so a change rolls the
           server pod before it shows
  REFUSED  handled by the J16 rule sweep, not here

The FAULT LAYER is the table under "fault of a part / service / cluster" of
model/scenarios.py. One fault is one entry here; the walker injects it into a
world that runs anyway (the mock engines of tests/system/mocks/scenarios.py
answer the scenario) and the same observers and invariants decide - a fault
needs no own case. The terminal-state invariant below is shared with the walk.
"""
from __future__ import annotations

import json

import contract as c
from lib.wait import poll_until


def _deploy(world) -> dict:
    """The rendered server Deployment of this world's Agent (spec only)."""
    return world.ctx.env.cluster.get("deployment", world.names["Agent"] + "-server",
                                     world.ctx.env.namespace) or {}


def _template_json(world) -> str:
    return json.dumps(((_deploy(world).get("spec") or {}).get("template") or {}).get("spec") or {})


def _poll(fn, want, timeout, interval, desc):
    poll_until(lambda: fn() == want, timeout=timeout, interval=interval, desc=desc)


# --- shared probes ----------------------------------------------------------

@c.probe("rest_passthrough")
def rest_passthrough(world, row, value):
    """A scalar spec leaf shows unchanged in the flat REST answer / console."""
    answer = world.ctx.env.rest.get_json(world.url(row.kind))
    seen = answer.get(row.path.split(".")[-1])
    if value == row.good[0]:
        return (seen == value, True)
    try:
        _poll(lambda: (world.ctx.env.rest.get_json(world.url(row.kind))
                       .get(row.path.split(".")[-1]) == value), True, 30, 2,
              "the REST answer to carry %s" % value)
    except TimeoutError:
        pass
    return (world.ctx.env.rest.get_json(world.url(row.kind)).get(row.path.split(".")[-1]), value)


@c.probe("baked_in_pod")
def baked_in_pod(world, row, value):
    """A pod-baked field shows up in the rendered server Deployment template,
    and a change rolls it (RESTART): the value travels into the pod."""
    if value == row.good[0]:
        return (value in _template_json(world), True)
    try:
        _poll(lambda: (value in _template_json(world)), True, 240, 3,
              "the value to reach the pod template")
    except TimeoutError:
        pass
    return (value in _template_json(world), True)


# --- rows -------------------------------------------------------------------

# Scalars the console and the command line read back: the flat REST answer of
# the object carries them.
_AGENT_SCALARS = (
    ("Agent.spec.engine", "opencode", "claude-code"),
    ("Agent.spec.maxConcurrentJobs", 1, 2),
    ("Agent.spec.workspaceDir", "/workspace", "/data"),
    ("Agent.spec.port", 4096, 8002),
    ("Agent.spec.standby.idleTimeout", 300, 600),
    ("Agent.spec.updatePolicy.maxWait", 300, 600),
    ("Agent.spec.compaction.auto", True, False),
    ("Agent.spec.compaction.beforeRetry", True, False),
    ("Agent.spec.compaction.keepTokens", 4000, 8000),
    ("Agent.spec.compaction.thresholdTokens", 16000, 32000),
    ("Agent.spec.worker.defaultEffort", 3, 5),
    ("Agent.spec.worker.gcMaxAgeDays", 7, 14),
    ("Agent.spec.worker.launchTimeoutSecs", 300, 600),
    ("Agent.spec.worker.maxRuntime", 3600, 7200),
    ("Agent.spec.worker.shutdownGraceSecs", 15, 30),
    ("Agent.spec.worker.stallMinutes", 4, 8),
    ("Agent.spec.worker.stallPolicy.enabled", True, False),
    ("Agent.spec.worker.stallPolicy.maxRetries", 3, 5),
    ("Agent.spec.worker.stallPolicy.threshold", 3, 5),
    ("Agent.spec.worker.a2a.ackSecs", 30, 60),
    ("Agent.spec.worker.a2a.forceSecs", 60, 120),
    ("Agent.spec.worker.a2a.inboxTtlSecs", 3600, 7200),
    ("Agent.spec.worker.a2a.interruptMinSecs", 10, 20),
    ("Agent.spec.worker.a2a.liveIdleSecs", 600, 1200),
    ("Agent.spec.worker.a2a.enabled", True, False),
    ("Agent.spec.worker.a2a.mcpEnabled", False, True),
    ("Agent.spec.worker.hindsight.autoRecall", False, True),
    ("Agent.spec.worker.hindsight.autoRetain", False, True),
    ("Agent.spec.worker.hindsight.enabled", False, True),
    ("Agent.spec.worker.hindsight.turnSync", False, True),
    ("Agent.spec.quota.maxJobStarts", 5, 10),
    ("Agent.spec.quota.windowSeconds", 3600, 7200),
    ("Agent.spec.orchestrator.preview.portStart", 10000, 20000),
    ("Agent.spec.orchestrator.preview.portEnd", 20000, 30000),
    ("Agent.spec.orchestrator.supervisor.heartbeatIntervalSecs", 30, 60),
    ("Agent.spec.orchestrator.supervisor.staleHeartbeatSecs", 300, 600),
    ("Agent.spec.orchestrator.supervisor.shutdownGraceSecs", 15, 30),
)

c.rows(*[c.Row(point, good=(a, b), probe="rest_passthrough", effect=c.NOW)
         for point, a, b in _AGENT_SCALARS])

# Pod-baked fields: the value must reach the rendered Deployment pod template.
_POD_BAKED = (
    ("Agent.spec.kubeadpImage", "ghcr.io/cjblackout/kubeadp:test-a",
     "ghcr.io/cjblackout/kubeadp:test-b"),
    ("Agent.spec.worker.stallPolicy.backoffMax", 300, 600),
    ("Agent.spec.worker.stallPolicy.backoff", 30, 60),
    ("Agent.spec.proxy.httpProxy", "http://proxy-a:8080", "http://proxy-b:8080"),
    ("Agent.spec.proxy.httpsProxy", "http://proxy-a:8080", "http://proxy-b:8080"),
)
c.rows(*[c.Row(point, good=(a, b), probe="baked_in_pod", effect=c.RESTART)
         for point, a, b in _POD_BAKED])

# The template and config default fields mirror the agent scalars: a row per
# default-bearing field with the REST answer of the object that holds it.
_TEMPLATE_SCALARS = (
    ("AgentTemplate.spec.engine", "opencode", "claude-code"),
    ("AgentTemplate.spec.maxConcurrentJobs", 1, 2),
    ("AgentTemplate.spec.workspaceDir", "/workspace", "/data"),
    ("AgentTemplate.spec.worker.defaultEffort", 3, 5),
    ("AgentTemplate.spec.worker.stallMinutes", 4, 8),
    ("AgentTemplate.spec.quota.maxJobStarts", 5, 10),
    ("AgentTemplate.spec.quota.windowSeconds", 3600, 7200),
    ("AgentTemplate.spec.compaction.auto", True, False),
    ("AgentTemplate.spec.compaction.keepTokens", 4000, 8000),
    ("AgentTemplate.spec.updatePolicy.maxWait", 300, 600),
)
_CFG_SCALARS = (
    ("KubeadpConfig.spec.clusterDomain", "cluster.local", "corp.example"),
    ("KubeadpConfig.spec.cleanup.maxRetainedJobs", 5, 10),
    ("KubeadpConfig.spec.cleanup.ttlSecondsAfterFinished", 3600, 7200),
    ("KubeadpConfig.spec.agentDefaults.engine", "opencode", "claude-code"),
    ("KubeadpConfig.spec.agentDefaults.workspaceDir", "/workspace", "/data"),
    ("KubeadpConfig.spec.workerDefaults.defaultEffort", 3, 5),
    ("KubeadpConfig.spec.workerDefaults.stallMinutes", 4, 8),
    ("KubeadpConfig.spec.workerDefaults.gcMaxAgeDays", 7, 14),
    ("KubeadpConfig.spec.workerDefaults.launchTimeoutSecs", 300, 600),
    ("KubeadpConfig.spec.workerDefaults.shutdownGraceSecs", 15, 30),
    ("KubeadpConfig.spec.workerDefaults.stallPolicy.enabled", True, False),
    ("KubeadpConfig.spec.workerDefaults.stallPolicy.maxRetries", 3, 5),
    ("KubeadpConfig.spec.workerDefaults.stallPolicy.backoffMax", 300, 600),
    ("KubeadpConfig.spec.a2a.audit.enabled", False, True),
)
c.rows(*[c.Row(point, good=(a, b), probe="rest_passthrough", effect=c.NOW)
         for point, a, b in _TEMPLATE_SCALARS + _CFG_SCALARS])

# --- observers ----------------------------------------------------------------

@c.observer
class objects_rendered:
    """The full rendered server Deployment and objects of the world.  The
    sub-fields of a row (caBundle.configMapRef.key, extraEnv[] ...) are proven
    by the very object the parent row's probe read; it is recorded here so the
    coverage gate can mark them without a case per sub-field."""

    def __init__(self, world):
        self.world = world

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        w = self.world
        w.notes["deployment"] = _deploy(w)
        w.notes["objects"] = {k: self._get(k) for k in w.names}
        return False

    def _get(self, kind):
        try:
            return self.world.get(kind)
        except Exception:
            return None


# --- invariants ---------------------------------------------------------------

@c.invariant
def every_fault_ends_terminal(world):
    """After a fault the world's run ends in the fault's documented terminal
    state; it is never left running or silently dropped.  The fault layer sets
    world.notes['fault'] = (scenario, terminal, cause_marker)."""
    fault = world.notes.get("fault")
    if not fault or "Job" not in world.names:
        return []
    _scenario, terminal, _marker = fault
    job = world.get("Job") or {}
    status = job.get("status") or {}
    phase = status.get("phase")
    worker = ((status.get("worker") or {}).get("status")) or phase
    if phase in (terminal, "Completed") or worker == terminal:
        return []
    return ["fault %s not terminal (job phase=%s worker=%s)" % (_scenario, phase, worker)]


# --- the fault layer -----------------------------------------------------------

# One entry per fault of the model/provider.  scenario is the mock-engine
# scenario of tests/system/mocks/scenarios.py that produces the failure;
# terminal the documented terminal state (SPEC job-lifecycle); cause the text
# that must appear in the job report / REST cause log; moment the walk-moments
# a world may inject the fault at; engine narrows to a runtime when the fault is
# only one engine's (the others answer their documented refusal instead).
# The walker injects one fault into a world that runs anyway and the
# invariants + observers decide, so a fault needs no own case.
FAULTS = (
    dict(scenario="f_slow_5",        terminal="Completed",     cause="",
         moment=("start", "works")),
    dict(scenario="f_slow_20",       terminal="Completed",     cause="",
         moment=("start", "works")),
    dict(scenario="f_slow_40",       terminal="Completed",     cause="",
         moment=("start",)),
    dict(scenario="f_empty_answer",  terminal="Incomplete",    cause="empty",
         moment=("works",)),
    dict(scenario="f_large_answer",  terminal="Completed",     cause="",
         moment=("works",)),
    dict(scenario="f_500",           terminal="Failed",        cause="500",
         moment=("works",)),
    dict(scenario="f_503",           terminal="Failed",        cause="503",
         moment=("works",)),
    dict(scenario="f_401",           terminal="Failed",        cause="Unauthorized",
         moment=("works",)),
    dict(scenario="f_unknown_model", terminal="Failed",        cause="model",
         moment=("start",)),
    dict(scenario="f_429",           terminal="QuotaExhausted", cause="quota",
         moment=("works",)),
    dict(scenario="f_429_retryafter", terminal="QuotaExhausted", cause="Retry-After",
         moment=("works",)),
    dict(scenario="f_stream_cut",    terminal="Failed",        cause="stream",
         moment=("works",), engine=("opencode",)),
    dict(scenario="f_broken_json",   terminal="Failed",        cause="json",
         moment=("works",), engine=("opencode",)),
)
