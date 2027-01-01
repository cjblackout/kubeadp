"""States, transitions and refused actions of job, session, agent, cron job.

Sources are code only — no AGENTS.md, no other tests, no fake product.

- TRANSITIONS: every state transition with the action that causes it and the
  code location (file:line) that implements it.
- ALLOWED: for every action and every state in which it is allowed, the
  resulting state ('' = the state does not change).
- REFUSED: for every action and every state in which it is refused, the
  message from the code.

coverage.py derives the transition universe from transitions() and the
consecutive-pair universe from transition_pairs() (t2 can follow t1, i.e.
same resource and t1.to == t2.from). record.py records a transition when a
passing case really observes the new state on the cluster object.
"""

from __future__ import annotations

# resource, from ('' = created), action, to ('' = unchanged), source
TRANSITIONS = [
    # ---- job (internal/controller/job_state.go decideJobState) ----
    {"resource": "job", "from": "", "action": "submit", "to": "Pending", "source": "internal/controller/job_state.go:249 (no JobID -> Pending)"},
    {"resource": "job", "from": "Pending", "action": "capacity", "to": "Queued", "source": "internal/controller/job_state.go:242-248 (Queued, ReasonCapacityAvailable)"},
    {"resource": "job", "from": "Queued", "action": "worker-start", "to": "Running", "source": "internal/controller/job_state.go:287 (reachable + running)"},
    {"resource": "job", "from": "Pending", "action": "worker-start", "to": "Running", "source": "internal/controller/job_state.go:287 (legacy worker path)"},
    {"resource": "job", "from": "Running", "action": "worker-finish", "to": "Completed", "source": "internal/controller/job_state.go:183-196 (worker terminal status)"},
    {"resource": "job", "from": "Running", "action": "worker-fail", "to": "Failed", "source": "internal/controller/job_state.go:183-196 (worker status lost/failed)"},
    {"resource": "job", "from": "Running", "action": "pause", "to": "Paused", "source": "internal/controller/job_state.go:208-217 (worker paused -> Running with Paused reason)"},
    {"resource": "job", "from": "Paused", "action": "resume", "to": "Running", "source": "internal/controller/job_actions.go:483 (executeWorkerAction resume)"},
    {"resource": "job", "from": "Running", "action": "stall", "to": "Running", "source": "internal/controller/stall_policy.go (stall detected, retry with backoff)"},
    {"resource": "job", "from": "Running", "action": "stall-abort", "to": "Failed", "source": "internal/controller/stall_policy.go (maxRetries exceeded -> Failed JobStalled)"},
    {"resource": "job", "from": "Failed", "action": "retry", "to": "Queued", "source": "internal/controller/job_actions.go:426 (resetForRetry)"},
    {"resource": "job", "from": "Completed", "action": "retry", "to": "Queued", "source": "internal/controller/job_actions.go:426 (resetForRetry)"},
    {"resource": "job", "from": "Running", "action": "stop", "to": "Completed", "source": "internal/controller/job_controller.go:60 AnnotationStop kubeadp.io/stop -> worker stop"},
    {"resource": "job", "from": "Queued", "action": "stop", "to": "Completed", "source": "internal/controller/job_controller.go:60 AnnotationStop kubeadp.io/stop"},
    {"resource": "job", "from": "Running", "action": "kill", "to": "Completed", "source": "internal/controller/job_controller.go:60 AnnotationStop (kill via stop annotation, worker kill)"},
    {"resource": "job", "from": "Queued", "action": "kill", "to": "Completed", "source": "internal/controller/job_controller.go:60 AnnotationStop"},
    {"resource": "job", "from": "Running", "action": "agent-lost", "to": "Failed", "source": "internal/controller/job_state.go:172-180 (WorkerNotFound -> Failed lost)"},
    {"resource": "job", "from": "Running", "action": "worker-unreachable", "to": "Running", "source": "internal/controller/job_state.go:258-285 (Running ReasonWorkerUnreachable, never lost)"},
    {"resource": "job", "from": "Running", "action": "timeout", "to": "Completed", "source": "internal/controller job timeout: startTime + spec.timeout -> worker job stopped (job_timeout path)"},
    {"resource": "job", "from": "Queued", "action": "agent-restart", "to": "Queued", "source": "internal/controller/agent_state.go ShouldRequeueJobs (podRestarted/BootIDChanged)"},
    {"resource": "job", "from": "Running", "action": "fork", "to": "Running", "source": "internal/controller/job_actions.go:548 (createForkedJob — child job, parent unchanged)"},
    # ---- session (src/kubeadp-agent/src/server/sessions.rs + controller) ----
    {"resource": "session", "from": "", "action": "submit", "to": "Pending", "source": "internal/controller/agentsession_controller.go:109 (Pending on create)"},
    {"resource": "session", "from": "Pending", "action": "start", "to": "Running", "source": "internal/controller/agentsession_controller.go:417-423 (phase mapping)"},
    {"resource": "session", "from": "Running", "action": "stop", "to": "Stopped", "source": "src/kubeadp-agent/src/server/sessions.rs:962 (paused=true, desired stopped)"},
    {"resource": "session", "from": "Pending", "action": "stop", "to": "Stopped", "source": "src/kubeadp-agent/src/server/sessions.rs:962"},
    {"resource": "session", "from": "Stopped", "action": "start", "to": "Running", "source": "src/kubeadp-agent/src/server/sessions.rs:991 (resume paused / respawn thread)"},
    {"resource": "session", "from": "Running", "action": "start", "to": "Running", "source": "src/kubeadp-agent/src/server/sessions.rs:991 (live thread -> unpause, no-op otherwise)"},
    {"resource": "session", "from": "Stopped", "action": "restart", "to": "Running", "source": "src/kubeadp-agent/src/server/sessions.rs:1027 (stop_and_wait + unpause + restart)"},
    {"resource": "session", "from": "Running", "action": "restart", "to": "Running", "source": "src/kubeadp-agent/src/server/sessions.rs:1027"},
    {"resource": "session", "from": "Running", "action": "fail", "to": "Failed", "source": "src/kubeadp-agent/src/server/sessions.rs:962 (status Failed stays Failed)"},
    {"resource": "session", "from": "Running", "action": "pod-roll", "to": "Pending", "source": "internal/controller/orchestrator.go:370-379 (spec.repo/instructions change -> RequiresPodRoll)"},
    {"resource": "session", "from": "Running", "action": "crash-restart", "to": "Running", "source": "src/kubeadp-agent/src/server/sessions.rs:233 (restart_count, supervisor respawn)"},
    {"resource": "session", "from": "Pending", "action": "pod-roll", "to": "Pending", "source": "internal/controller/agentsession_controller.go:274 (reset to Pending)"},
    # ---- agent (internal/controller/agent_state.go + agent_controller.go) ----
    {"resource": "agent", "from": "", "action": "submit", "to": "Pending", "source": "internal/controller/agent_state.go:88-101 (Deployment not ready)"},
    {"resource": "agent", "from": "Pending", "action": "worker-ready", "to": "Ready", "source": "internal/controller/agent_state.go:116-127"},
    {"resource": "agent", "from": "Ready", "action": "suspend", "to": "Suspended", "source": "internal/controller/agent_controller.go:1026-1043 (status.Suspended mirrors spec.suspend)"},
    {"resource": "agent", "from": "Suspended", "action": "resume", "to": "Ready", "source": "internal/controller/agent_controller.go:1797-1802 (standby resume path)"},
    {"resource": "agent", "from": "Ready", "action": "standby-idle", "to": "Suspended", "source": "internal/controller/agent_controller.go:1846-1855 (idle timeout -> auto-suspend)"},
    {"resource": "agent", "from": "Suspended", "action": "connection-active", "to": "Ready", "source": "internal/controller/agent_controller.go:1824-1833 (active workload/connection auto-resume)"},
    {"resource": "agent", "from": "Ready", "action": "worker-unreachable", "to": "Degraded", "source": "internal/controller/agent_state.go:102-115 (WorkerUnreachable)"},
    {"resource": "agent", "from": "Ready", "action": "spec-change", "to": "Ready", "source": "internal/controller/agent_controller.go:63-66,552-558 (UpdatePending condition, pod-template update)"},
    # ---- cronjob (internal/controller/cronjob_controller.go) ----
    {"resource": "cronjob", "from": "", "action": "submit", "to": "Active", "source": "internal/controller/cronjob_controller.go:120 (Status.Active maintained)"},
    {"resource": "cronjob", "from": "Active", "action": "suspend", "to": "Suspended", "source": "internal/controller/cronjob_controller.go:131-135 (Ready=False Suspended)"},
    {"resource": "cronjob", "from": "Suspended", "action": "resume", "to": "Active", "source": "internal/controller/cronjob_controller.go:131-135"},
    {"resource": "cronjob", "from": "Active", "action": "trigger", "to": "Active", "source": "internal/controller/cronjob_controller.go:89-99 (consumeTriggerAnnotation)"},
    {"resource": "cronjob", "from": "Active", "action": "schedule", "to": "Active", "source": "internal/controller/cronjob_controller.go:143-176 (scheduled path)"},
    {"resource": "cronjob", "from": "Active", "action": "replace-jobs", "to": "Active", "source": "internal/controller/cronjob_controller.go:428-435 (Replace stops active Jobs first)"},
]

# Allowed actions: resource, states in which the action is allowed, to =
# resulting state ('' = unchanged), source.
ALLOWED = [
    {"resource": "job", "action": "message", "states": ["Running", "Queued", "Pending", "Paused"], "to": "", "source": "internal/controller/job_actions.go:26-48 (executed per actionRequest on non-terminal phases)"},
    {"resource": "job", "action": "interrupt", "states": ["Running", "Paused"], "to": "", "source": "internal/controller/job_actions.go:483 (executeWorkerAction)"},
    {"resource": "job", "action": "compact", "states": ["Running"], "to": "", "source": "src/kubeadp-agent/src/server/mod.rs:168,283,297 (compact routes)"},
    {"resource": "job", "action": "fork", "states": ["Running", "Completed", "Failed"], "to": "", "source": "internal/controller/job_actions.go:548 (createForkedJob)"},
    {"resource": "job", "action": "review", "states": ["Running", "Completed", "Failed"], "to": "", "source": "internal/controller/job_actions.go:563 (createReviewJob)"},
    {"resource": "job", "action": "revert", "states": ["Completed", "Failed"], "to": "", "source": "internal/controller/job_actions.go (revert actionRequest on ended job)"},
    {"resource": "job", "action": "unrevert", "states": ["Completed", "Failed"], "to": "", "source": "internal/controller/job_actions.go (unrevert = revert with empty commit)"},
    {"resource": "job", "action": "commit", "states": ["Completed", "Failed"], "to": "", "source": "internal/controller/job_actions.go (commit actionRequest on ended job)"},
    {"resource": "job", "action": "discard", "states": ["Completed", "Failed"], "to": "", "source": "internal/controller/job_actions.go (discard actionRequest)"},
    {"resource": "job", "action": "clean", "states": ["Completed", "Failed"], "to": "", "source": "internal/controller/job_actions.go (clean actionRequest)"},
    {"resource": "job", "action": "delete", "states": ["Pending", "Queued", "Running", "Paused", "Completed", "Failed"], "to": "", "source": "kubernetes garbage collection (delete any object)"},
    {"resource": "session", "action": "message", "states": ["Running"], "to": "", "source": "src/kubeadp-agent/src/server/sessions.rs:1396 (409 not_running otherwise)"},
    {"resource": "session", "action": "share-enable", "states": ["Pending", "Running", "Stopped", "Failed"], "to": "", "source": "internal/server/handlers/agentsession_share_handler.go UpdateShare (no phase gate)"},
    {"resource": "session", "action": "share-disable", "states": ["Pending", "Running", "Stopped", "Failed"], "to": "", "source": "internal/server/handlers/agentsession_share_handler.go DELETE"},
    {"resource": "session", "action": "delete", "states": ["Pending", "Running", "Stopped", "Failed"], "to": "", "source": "internal/server/handlers/agentsession_handler.go DELETE (no phase gate)"},
    {"resource": "session", "action": "files", "states": ["Pending", "Running", "Stopped", "Failed"], "to": "", "source": "session workspace files read (pod fs, any phase)"},
    {"resource": "agent", "action": "spec-change", "states": ["Ready", "Pending", "Suspended", "Degraded"], "to": "", "source": "internal/controller/agent_controller.go:552-558 (UpdatePending hold)"},
    {"resource": "agent", "action": "team-move", "states": ["Ready", "Suspended"], "to": "", "source": "internal/controller/team_status.go (member lists follow spec.teamRef)"},
    {"resource": "agent", "action": "project-move", "states": ["Ready", "Suspended"], "to": "", "source": "internal/controller/project_controller.go (projects follow spec.projects)"},
    {"resource": "cronjob", "action": "delete", "states": ["Active", "Suspended"], "to": "", "source": "internal/controller/cronjob_controller.go (children are NOT deleted with it)"},
    {"resource": "project", "action": "change", "states": ["in-use"], "to": "", "source": "internal/controller/project_controller.go (Valid condition re-evaluated)"},
    {"resource": "team", "action": "change", "states": ["in-use"], "to": "", "source": "internal/controller/team_status.go (members/orchestrators re-evaluated)"},
]

# Refused actions: resource, action, states in which it is refused, the
# message from the code, and the source.
REFUSED = [
    {"resource": "job", "action": "message", "states": ["Completed", "Failed"], "message": "cannot deliver to a finished job", "source": "src/kubeadp-agent/src/server/mod.rs:1665-1667 (cannot deliver credentials/message to a finished job)"},
    {"resource": "job", "action": "pause", "states": ["Pending", "Queued"], "message": "not running", "source": "src/kubeadp-agent/src/server worker refuses pause for a non-started run"},
    {"resource": "job", "action": "resume", "states": ["Pending", "Queued", "Running"], "message": "not paused", "source": "src/kubeadp-agent/src/server (resume = paused:false; refused when not paused)"},
    {"resource": "job", "action": "retry", "states": ["Pending", "Queued", "Running", "Paused"], "message": "job is currently running", "source": "src/kubeadp-agent/src/core/commands/retry.rs:262-264 (job_running)"},
    {"resource": "job", "action": "quota-hold", "states": ["Pending", "Queued"], "message": "agent holds new jobs (SandboxReady False)", "source": "internal/controller/worker_sync.go agentHold (keeps new Jobs Queued)"},
    {"resource": "job", "action": "start", "states": ["(any)"], "message": "agent is suspended", "source": "internal/controller/job_state.go:235-241 (Queued ReasonAgentServerNotReady while suspended)"},
    {"resource": "session", "action": "message", "states": ["Pending", "Stopped", "Failed"], "message": "409 not_running", "source": "src/kubeadp-agent/src/server/sessions.rs:1396"},
    {"resource": "session", "action": "message", "states": ["(empty text)"], "message": "text is required", "source": "internal/server/handlers agentsession message handler (empty text refused)"},
    {"resource": "session", "action": "create", "states": ["(agent hosts jobs only)"], "message": "agent does not host sessions", "source": "internal/controller/agent_hosts.go EffectiveHosts host check"},
    {"resource": "agent", "action": "delete", "states": ["with running work"], "message": "finalizer blocks deletion while members/work exist", "source": "internal/controller/team_controller.go finalizer + agent finalizers"},
    {"resource": "agent", "action": "sign-in-expired", "states": ["Ready"], "message": "engine auth condition failed", "source": "internal/controller/agent conditions auth (worker_sync auth state)"},
    {"resource": "cronjob", "action": "trigger", "states": ["Suspended"], "message": "suspended", "source": "internal/controller/cronjob_controller.go:363 (TriggerPrecheck)"},
    {"resource": "cronjob", "action": "trigger", "states": ["Active at retention limit"], "message": "MaxRetainedJobsReached", "source": "internal/controller/cronjob_controller.go:351-356,155"},
    {"resource": "cronjob", "action": "trigger", "states": ["Active with running job (Forbid)"], "message": "skipped (Forbid + active job)", "source": "internal/controller/cronjob_controller.go:259-261,381"},
    {"resource": "project", "action": "delete", "states": ["in-use"], "message": "Project %q is still referenced", "source": "internal/server/handlers/projects.go:375"},
    {"resource": "team", "action": "delete", "states": ["with members"], "message": "team_has_members", "source": "internal/server/handlers/team_handler.go (Cannot delete team: member agents still belong to it)"},
]


def transition_id(t):
    """'<Resource> <from|new>--<action>--> <to>' (from '' shown as 'new')."""
    src = t["from"] or "new"
    dst = t["to"] or src
    return "%s %s--%s--> %s" % (t["resource"], src, t["action"], dst)


def transitions():
    """Sorted unique transition ids."""
    return sorted({transition_id(t) for t in TRANSITIONS})


def transition_pairs():
    """'<t1> => <t2>' for consecutive transitions of one resource where
    t1.to == t2.from (t1.to may not be empty)."""
    ids = {(t["resource"], t["from"] or "new", t["action"], t["to"] or (t["from"] or "new")): transition_id(t) for t in TRANSITIONS}
    out = []
    for (r1, _f1, _a1, to1), id1 in ids.items():
        if not to1:
            continue
        for (r2, from2, _a2, _to2), id2 in ids.items():
            if r1 == r2 and from2 == to1:
                out.append(id1 + " => " + id2)
    return sorted(set(out))


def allowed_actions(resource, state):
    """Actions allowed for the resource in the given state (from ALLOWED)."""
    return [a for a in ALLOWED if a["resource"] == resource and (state in a["states"] or "(any)" in a["states"] or state == "in-use" and "in-use" in a["states"])]


def refusals_for(resource, state):
    """Refusal entries that apply to the resource in the given state."""
    out = []
    for r in REFUSED:
        if r["resource"] != resource:
            continue
        if state in r["states"] or "(any)" in r["states"] or any(s.startswith("(") for s in r["states"]):
            out.append(r)
    return out
