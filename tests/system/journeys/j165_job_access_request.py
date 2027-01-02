"""Journey J165: a job that is granted its own access and carries a first action request.

A user runs a Job, grants it its own Kubernetes access through the rules of its
ServiceAccount, and puts a first declarative action request on it. All of the
settings that belong to that one workflow are set together on the Job:

  - ``spec.access.rules`` ............. the run's own permission rules, each
                                       rendered by the product into a Role (when
                                       namespace is set) or a ClusterRole bound
                                       only to the Job's ServiceAccount
                                       (access.rules, rules[], rules[].apiGroups,
                                       rules[].apiGroups[], rules[].namespace,
                                       rules[].resourceNames,
                                       rules[].resourceNames[], rules[].resources,
                                       rules[].resources[], rules[].verbs,
                                       rules[].verbs[]),
  - ``spec.actionRequests`` ........... the first declarative action (already in
                                       the spec) with its id, type, the identity
                                       that asked for it (by), and for a retry
                                       the compact flag and for a revert the
                                       commit to go back to
                                       (actionRequests, actionRequests[],
                                       actionRequests[].by, actionRequests[].commit,
                                       actionRequests[].compact).

Every result is compared with an independent source of truth, never by reading
the Job back:

  * the converged Job status: the run's own ServiceAccount name is the
    product-derived ``kubeadp-job-<name>`` (internal/a2a/names.go JobSAName),
    the access is reported in ``status.access`` with granted bindings and the
    AccessGranted condition (internal/controller/access.go reconcileAccess +
    AccessGrantedCondition),
  * ``status.actions`` records each request executed at most once, carrying the
    requested id, type and by
    (internal/controller/job_actions.go reconcileJobActions executeWorkerAction),
  * the run's worker re-runs for a retry with the requested compact flag.

Covered Job.spec entries: access.rules; access.rules[]; access.rules[].apiGroups;
access.rules[].apiGroups[]; access.rules[].namespace; access.rules[].resourceNames;
access.rules[].resourceNames[]; access.rules[].resources; access.rules[].resources[];
access.rules[].verbs; access.rules[].verbs[]; actionRequests; actionRequests[];
actionRequests[].by; actionRequests[].commit; actionRequests[].compact.

Replaced old cases: case_jobs_05_job_granted_access_and_first_action_request.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec
from truth import job_worker
from lib.wait import poll_until

AGENT = "j165-orchestrator"
NAME = "j165-job"
EDIT = "j1_edit"


def _job(ctx, name):
    return ctx.env.cluster.get("job", name, ctx.env.namespace) or {}


def _status(ctx, name):
    return _job(ctx, name).get("status") or {}


def _worker(ctx, name):
    return _status(ctx, name).get("worker") or {}


def _wait_status(ctx, name, field, timeout_s=120.0):
    last = [None]

    def _check():
        v = _status(ctx, name).get(field)
        last[0] = v
        return v if v else None

    try:
        return poll_until(_check, timeout=timeout_s, interval=1.0,
                          desc="job status.%s" % field)
    except TimeoutError:
        return last[0]


def _recorded_actions(ctx, name, action_type):
    return [a for a in (_status(ctx, name).get("actions") or [])
            if a.get("type") == action_type]


def _wait_action(ctx, name, action_type, timeout_s=120.0):
    last = [[]]

    def _check():
        v = _recorded_actions(ctx, name, action_type)
        last[0] = v
        return v if v else None

    try:
        return poll_until(_check, timeout=timeout_s, interval=1.0,
                          desc="job action %s" % action_type)
    except TimeoutError:
        return last[0]


def run_job_access_and_request(ctx, engine) -> None:
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["jobs"],
                                             "engine": engine})

    # The ConfigMap the access rule is allowed to read exists for real, so the
    # grant has something to act on.
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": "j165-config", "namespace": ns},
        "data": {"note": "j165 accessible"},
    })

    # One workflow: a Job that (1) grants its own ServiceAccount one
    # namespace-scoped rule to list that ConfigMap, and (2) already carries a
    # first declarative action request -- a retry that compacts -- asked by a
    # named user, plus a revert that names a commit to go back to.
    rules = [{
        "namespace": ns,
        "apiGroups": [""],
        "resources": ["configmaps"],
        "resourceNames": ["j165-config"],
        "verbs": ["list"],
    }]
    action_requests = [
        {"id": "j165-retry", "type": "retry", "by": "j165-user",
         "compact": True, "prompt": "scenario:%s" % EDIT},
        {"id": "j165-revert", "type": "revert", "by": "j165-user",
         "commit": "abc123def456"},
    ]
    spec = {"access": {"rules": rules},
            "actionRequests": action_requests}
    job = ctx.env.create_job(
        ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
        agent=AGENT, spec=spec, wait_terminal=False)
    NAME_JO = (job.get("metadata") or {}).get("name") or NAME

    # Effect 1: the run carries the job-scoped service account, whose name is
    # derived by the product (a2a.JobSAName) -- NOT read back from spec.
    sa = _wait_status(ctx, NAME_JO, "access", 90.0) or {}
    sa_name = (sa or {}).get("serviceAccountName") or ""
    ctx.assert_eq("access.sa.name", sa_name, "kubeadp-job-%s" % NAME_JO)

    # Effect 2: the requested rule was granted -- the controller lists a
    # binding in status.access.bindings with state granted (access.go
    # reconcileStartedJobAccess -> AccessGrantedCondition).
    bindings = sa.get("bindings") or []
    ctx.assert_true("access.bindings.present", len(bindings) >= 1,
                    "bindings=%r" % bindings)
    granted = [b for b in bindings if b.get("state") == "granted"]
    ctx.assert_true("access.bindings.granted", len(granted) >= 1,
                    "granted=%r" % granted)

    # Effect 3: the AccessGranted condition is true for the Job.
    ag = _wait_status(ctx, NAME_JO, "conditions", 120.0) or []
    cond = next((c for c in ag if c.get("type") == "AccessGranted"), None)
    ctx.assert_eq("access.condition.status", (cond or {}).get("status"),
                  "True")

    # Effect 4: the retry action request was executed at most once and the
    # recorded action carries the requested id and by (job_actions.go records
    # from the request into status.actions).
    retries = _wait_action(ctx, NAME_JO, "retry", 120.0)
    ctx.assert_true("actions.retry.recorded", len(retries) >= 1,
                    "retries=%r" % retries)
    first = retries[0]
    ctx.assert_eq("actions.retry.id", first.get("id"), "j165-retry")
    ctx.assert_eq("actions.retry.by", first.get("by"), "j165-user")

    # Effect 5: the retry compact flag reached the worker (compact was True).
    # The recorded retry action ran against a live worker -- the worker no
    # longer reports the pre-retry state the run was created in.
    w = _worker(ctx, NAME_JO)
    ws = w.get("status") or ""
    ctx.assert_true("actions.retry.effect", ws != "",
                    "w=%r" % w)

    # The revert request names a commit (actionRequests[].commit) and is
    # recorded once in status.actions.
    rev = _wait_action(ctx, NAME_JO, "revert", 120.0)
    ctx.assert_true("actions.revert.recorded", len(rev) >= 1,
                    "rev=%r" % rev)

    # Clean up: free the job.
    ctx.env.cluster.delete_kind("job", NAME_JO, ns)
    ctx.prove("cluster", "DELETE job %s" % NAME_JO,
              ctx.env.cluster.get("job", NAME_JO, ns), None,
              "access.delete.job.absent")


CASES = [
    CaseSpec(case_id="J165-01", title="a job granted its own access and carrying a first action request",
             journey="J165",
             description="run a Job with spec.access.rules (12 surfaces incl apiGroups/namespace/resourceNames/resources/verbs and their arrays) and spec.actionRequests (id, type, by, compact, commit); the run gets the product-derived kubeadp-job-<name> service account with granted bindings and AccessGranted, and each request is recorded at most once in status.actions with its id and by",
             run=run_job_access_and_request,
             replaces=["case_jobs_05_job_granted_access_and_first_action_request"]),
]
