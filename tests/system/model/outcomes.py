"""The documented expected outcomes of a world's run.

Every form here is read from the product's code: the job controller's
admission order (job_controller.go initializeJob: hosts, suspend,
sandbox, server readiness, capacity), the quota webhook (it runs at
create, before any of that, and a Strict refusal is the only create
refusal), and the agent controller's standby wake (reconcileStandby
resumes a suspended standby agent for its queued jobs). The walker
asks this module, before it creates the run: what is this world
allowed to show? A documented refusal or hold is a proof of the
world; any other refusal is a failure.
"""

# job_controller.go:824 (updateJobFailed): the job of an agent that
# does not host jobs ends Failed with this Ready condition
# (api/v1alpha1/job_types.go:79).
HOSTS_FAILED_REASON = "AgentDoesNotHostJobs"
HOSTS_FAILED_MESSAGE = "Agent %s does not host jobs"


def hosts_failed(agent, job_obj):
    """The documented form of the job an agent does not host jobs for:
    phase Failed, Ready condition False with the documented reason and
    message."""
    status = job_obj.get("status") or {}
    if status.get("phase") != "Failed":
        return False
    for cond in status.get("conditions") or []:
        if cond.get("type") == "Ready" \
                and cond.get("status") == "False" \
                and cond.get("reason") == HOSTS_FAILED_REASON \
                and cond.get("message") == (HOSTS_FAILED_MESSAGE % agent):
            return True
    return False


# job_controller.go: the documented Queued reasons and their messages
# (api/v1alpha1/job_types.go:97,99,102,105).
QUEUED_REAL = {
    "AgentSuspended": 'Agent "%s" is suspended',
    "AgentServerNotReady": 'Agent "%s" server is not ready',
    "UpdatePending":
        'Agent "%s" finishes its running jobs, then updates; '
        "the job starts afterwards",
    "AgentSandboxNotReady":
        'The sandbox of Agent "%s" cannot start; '
        "the job starts when it can",
}

# The offline product's documented holds (fake_product.py create_job).
QUEUED_FAKE = {
    "AgentServerNotReady": "Waiting for the agent server (suspended)",
    "AgentAtCapacity": 'Waiting for agent "%s" capacity (max: %d)',
}


def queued_condition(job_obj):
    """(reason, message) of the job's Queued condition, or (None, None)."""
    for cond in (job_obj.get("status") or {}).get("conditions") or []:
        if cond.get("type") == "Queued" and cond.get("status") == "True":
            return cond.get("reason"), cond.get("message")
    return None, None


def queued_documented(mode, agent, reason, message):
    """The job's Queued condition matches a documented form for the
    mode (real: the controller's table; fake: the offline product's).
    The capacity max is the agent's maxConcurrentJobs, which varies:
    its message is matched up to the number."""
    table = QUEUED_REAL if mode == "real" else QUEUED_FAKE
    if reason not in table:
        return False
    if reason == "AgentAtCapacity":
        # the max is the agent's maxConcurrentJobs (it varies): match
        # the documented form up to the number
        return message.startswith(
            'Waiting for agent "%s" capacity (max: ' % agent)
    return message == (table[reason] % agent)


# quota_webhook.go: the two documented forms of a Strict refusal at
# create. quotaUnreadableReason (quota_gate.go:935) is stable; the
# violation text (quotaBlockedMessage) is window-dependent, so its
# documented marker is nextStartSuffix (quota_webhook.go:217), which
# is always appended to a Strict denial.
QUOTA_UNREADABLE = "Provider quota of agent %s cannot be read"
QUOTA_NEXT_START = " The next start is possible"


def create_refusal_documented(agent, err_text):
    """A create error carries a documented quota refusal (the webhook
    refused at create, in Strict mode)."""
    return (QUOTA_UNREADABLE % agent) in err_text \
        or QUOTA_NEXT_START in err_text
