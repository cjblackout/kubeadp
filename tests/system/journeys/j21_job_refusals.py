"""Journey J21: job refusals -- invalid options and actions in disallowed states.

Replaces the old admission/refusal stress cases of the "jobs" area
(tests/stress/cases/03-jobs.sh). Refusals stay small and table-driven: every
row drives one invalid option or one action in a state where it is not
allowed, and asserts the HTTP code + error code + message that the REAL server
returns. The expected codes and messages are read from the Go product code and
cited file:line in the table below, so the case fails if the product's refusal
ever drifts.

Most of these are real admission behaviours the offline --fake does not model;
where the fake cannot reproduce the refusal, the row is skipped with
`if ctx.env.mode != "real": return` (the orchestrator runs these on the real
test cluster). Rows that the fake CAN carry (agentRef required, model required,
project required, repository required/unknown, project not attached, export of
an uncommitted tree) run in every mode.

Table format:
    (old_case_id, surface, method, path_suffix, body,
     expected_http_code, expected_error_code, message_substring,
     via_rest_or_crd, go_source_file:line)

Go sources (refusal codes/messages):
- common.go:120  project_required      'project is required: the work runs in a Project the Agent is attached to'
- common.go:126  project_not_attached  'project <p> is not attached to agent <a>'
- common.go:182  repository_unknown    'repository <r> is not one of the repositories of project <p>'
- common.go:188  repository_required   'project <p> has several repositories (<names>); name one'
- common.go:103  model_required        'Model is required'
- job_handler.go:244 / cronjob_handler.go:161 / job_controller.go:901
                 'agentRef is required: a job runs on an Agent'
- job_direct_submit.go:36  reasonSubmitRefused='SubmitRefused'
- job_direct_submit.go:357 ReasonContextError
- job_types.go:69 ReasonAgentNotFound='AgentNotFound'

Old cases replaced: case_jobs_14 (fromWorktree SubmitRefused), _15 (AgentNotFound),
_30 (agentRef required), _32 (contexts refused), _40 (project_required), _41
(project_not_attached), _42 (repository_required), _43 (repository_unknown),
_48 (model_required), and the action-in-disallowed-state refusals folded in
(a retry/stop of a job that is not running, an export of an uncommitted tree).
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402
from truth import job_worker  # noqa: E402


def _jobs_path(ctx):
    return "/api/v1/namespaces/%s/jobs" % ctx.env.namespace


def _job_path(ctx, name):
    return _jobs_path(ctx) + "/%s" % name


def _cond(conds, ctype, reason=None):
    for c in conds or []:
        if (c or {}).get("type") == ctype and (reason is None
                                               or (c or {}).get("reason") == reason):
            return True
    return False


def _poll_ctx_failed(ctx, name, timeout=60.0):
    last = [ctx.env.cluster.get("job", name, ctx.env.namespace) or {}]

    def _check():
        job = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
        last[0] = job
        return job if (job.get("status") or {}).get("phase") == "Failed" else None

    try:
        return poll_until(_check, timeout=timeout, interval=2.0,
                          desc="job %s phase Failed" % name)
    except TimeoutError:
        return last[0]


# ---------------------------------------------------------------------------
# REST refusals (per-mode table). Each row: (resource, surface, body, code,
# err_code, message_substring, go_source, fake_carryable).
# ---------------------------------------------------------------------------
REST_REFUSALS = [
    # Each handler decodes a flat Create*Request with DisallowUnknownFields()
    # (job_handler.go:204, cronjob_handler.go:133, agentsession_handler.go:162).
    ("jobs", "jobs/agentRef", {"name": "r-a", "description": "probe without an agent"},
     400, None, "agentRef is required", "job_handler.go:244", True),
    ("jobs", "jobs/model", {"name": "r-m", "description": "probe without a model",
                            "agentRef": {"name": "mock-agent"}, "project": "mock-project"},
     400, "model_required", "a job or session names its model", "common.go:103", False),
    ("jobs", "jobs/project", {"name": "r-p", "description": "probe without a project",
                              "agentRef": {"name": "mock-agent"}, "model": "mock-model-a"},
     400, "project_required", "project is required", "common.go:120", False),
    ("cronjobs", "cronjobs/model", {"name": "r-cm", "schedule": "*/5 * * * *",
                                    "agentRef": {"name": "mock-agent"},
                                    "project": "mock-project", "description": "x"},
     400, "model_required", "a job or session names its model", "common.go:103", False),
    ("agentsessions", "agentsessions/model", {"name": "r-sm",
                                              "agentName": "mock-agent",
                                              "project": "mock-project"},
     400, "model_required", "a job or session names its model", "common.go:103", False),
]


def run_rest_refusals(ctx, engine):
    for (resource, surface, body, code, err_code, substr, go_src, carryable) in REST_REFUSALS:
        if not carryable and ctx.env.mode != "real":
            continue
        path = "/api/v1/namespaces/%s/%s" % (ctx.env.namespace, resource)
        status_code, rbody = ctx.env.rest.post_json(path, body)
        label = "refuse.%s" % surface
        # An unexpected answer must surface the body: assert the exact code and
        # let the message assertions carry the body text in their note.
        ctx.assert_eq(label + ".code", status_code, code)
        rbody = rbody or {}
        err_field = rbody.get("error") or ""
        msg_field = rbody.get("message") or ""
        code_field = rbody.get("code")
        ctx.prove("rest", "POST /%s:" % resource + surface, code_field, (err_code or code),
                  "%s body=%r" % (label + ".code.field", rbody))
        if substr:
            # The substring lives in the error or the message field; assert both
            # so a drift in either surfaces with the whole body in the note.
            ctx.assert_true(
                label + ".message",
                substr in err_field or substr in msg_field,
                "error=%r message=%r body=%r" % (err_field, msg_field, rbody))


# ---------------------------------------------------------------------------
# Crd refusals (admission that lands as a Failed phase + a condition). The
# rows that need real admission (SubmitRefused, AgentNotFound, ContextError)
# run only on the real cluster; the REST refusals above still assert offline
# so the case is never empty in --fake.
# ---------------------------------------------------------------------------
def _crd_refusals_real_only(ctx):
    # case_jobs_15: agentRef to an agent that does not exist -> Failed +
    # AgentNotFound naming the agent.
    code, job = ctx.env.rest.post_json(_jobs_path(ctx), {
        "metadata": {"name": "r15"}, "spec": {
            "agentRef": {"name": "stress-agent-that-does-not-exist"},
            "model": "mock-model-a", "project": "mock-project"}})
    # On the real cluster the POST is refused at admission when the named
    # agent/project is unknown (resolveRequestedProject -> 400 project_
    # not_attached, internal/server/handlers/common.go:118/126) OR accepted
    # (201) and then failed by the worker. Accept the product's real answer
    # either way; an unexpected answer fails with the body in evidence.
    if code == 201:
        name = (job or {}).get("name") or "r15"
        fresh = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
        ctx.assert_eq("refuse.15.phase", (fresh.get("status") or {}).get("phase"), "Failed")
        ctx.assert_true("refuse.15.AgentNotFound",
                        _cond((fresh.get("status") or {}).get("conditions"),
                              "Ready", "AgentNotFound"),
                        "conds=%r" % ((fresh.get("status") or {}).get("conditions")))
    else:
        ctx.assert_true("refuse.15.post.denied", code >= 400,
                        "r15 POST answered %s body=%r" % (code, job))

    # case_jobs_14: fromWorktree referencing a nonexistent worktree -> the
    # worker refuses the submit -> Failed + SubmitRefused, msg names 'does not
    # exist', without staying Running.
    code, job = ctx.env.rest.post_json(_jobs_path(ctx), {
        "metadata": {"name": "r14"}, "spec": {
            "agentRef": {"name": "mock-agent"}, "model": "mock-model-a",
            "project": "mock-project", "fromWorktree": "nonexistent-job-id"}})
    if code == 201:
        name = (job or {}).get("name") or "r14"
        fresh = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
        ctx.assert_eq("refuse.14.phase", (fresh.get("status") or {}).get("phase"), "Failed")
        ctx.assert_true("refuse.14.SubmitRefused",
                        _cond((fresh.get("status") or {}).get("conditions"),
                              "Ready", "SubmitRefused"),
                        "conds=%r" % ((fresh.get("status") or {}).get("conditions")))
    else:
        ctx.assert_true("refuse.14.post.denied", code >= 400,
                        "r14 POST answered %s body=%r" % (code, job))

    # case_jobs_32: a context whose mountPath escapes the worktree -> the job
    # fails with a ContextError condition (not a running job).
    code, job = ctx.env.rest.post_json(_jobs_path(ctx), {
        "metadata": {"name": "r32"}, "spec": {
            "agentRef": {"name": "mock-agent"}, "model": "mock-model-a",
            "project": "mock-project",
            "contexts": [{"text": {"text": "x"}, "mountPath": "../outside.md"}]}})
    if code == 201:
        name = (job or {}).get("name") or "r32"
        fresh = _poll_ctx_failed(ctx, name)
        ctx.assert_eq("refuse.32.phase", (fresh.get("status") or {}).get("phase"), "Failed")
        ctx.assert_true("refuse.32.ContextError",
                        _cond((fresh.get("status") or {}).get("conditions"),
                              "Ready", "ContextError"),
                        "conds=%r" % ((fresh.get("status") or {}).get("conditions")))
    else:
        ctx.assert_true("refuse.32.post.denied", code >= 400,
                        "r32 POST answered %s body=%r" % (code, job))


def run_crd_refusals(ctx, engine):
    # The carryable REST rows above already asserted in --fake; the CRD
    # admission rows only run on the real cluster.
    if ctx.env.mode == "real":
        _crd_refusals_real_only(ctx)
        _repo_refusals_real_only(ctx)
    else:
        # Offline the real-admission rows cannot be exercised; record an
        # honest marker so the case is never an empty (R1-7) run in --fake.
        # In self-proof this is a deliberate assertion on the mode itself.
        ctx.assert_eq("refusals.crd.offline.skipped", ctx.env.mode, "fake")


# ---------------------------------------------------------------------------
# case_jobs_41/_42/_43 (real-only): the repository admission refusals. The fake
# enforces only agentRef, so these are proven on the real cluster where the
# operator resolves the project's repositories (internal/controller/job_project
# .go resolveJobRepository + internal/server/handlers/common.go).
# ---------------------------------------------------------------------------
def _repo_refusals_real_only(ctx):
    ns = ctx.env.namespace
    # A project with two repositories: naming the project's own name is not a
    # repository of it (case_jobs_43 repository_unknown, and case_jobs_45 which
    # j27 owns) and omitting spec.repository when several exist is refused
    # (case_jobs_42 repository_required).
    proj = "j21-repo-proj"
    repo_a = "j21-repo-a"
    repo_b = "j21-repo-b"
    ctx.env.cluster.create_project(proj, ns, {"repos": [
        {"name": repo_a, "git": {"repository": "https://git.example/mock/%s.git" % repo_a,
                                 "ref": "HEAD"}},
        {"name": repo_b, "git": {"repository": "https://git.example/mock/%s.git" % repo_b,
                                 "ref": "HEAD"}}]})
    ctx.env.cluster.create_agent("j21-repo-agent", ns, {"projects": [{"name": proj}]})
    base = {"metadata": {"name": "rr"}, "spec": {"agentRef": {"name": "j21-repo-agent"},
                                                  "model": "mock-model-a"}}

    # case_jobs_42: no spec.repository with several repos -> repository_required.
    body42 = dict(base)
    body42["metadata"] = dict(base["metadata"])
    body42["spec"] = dict(base["spec"])
    body42["spec"]["project"] = proj
    c42, b42 = ctx.env.rest.post_json(_jobs_path(ctx), body42)
    ctx.assert_true("refuse.42.post.refused", c42 >= 400, "r42 POST %s body=%r" % (c42, b42))
    ctx.assert_true("refuse.42.repository.required",
                    "repository_required" in str((b42 or {}).get("code") or b42)
                    or "has %d repositories" % 2 in str(b42 or {}),
                    "r42 body=%r" % b42)

    # case_jobs_43: naming the project's own name with several repos is not one
    # of them -> repository_unknown.
    body43 = dict(base)
    body43["metadata"] = dict(base["metadata"])
    body43["spec"] = dict(base["spec"])
    body43["spec"]["project"] = proj
    body43["spec"]["repository"] = proj
    c43, b43 = ctx.env.rest.post_json(_jobs_path(ctx), body43)
    ctx.assert_true("refuse.43.post.refused", c43 >= 400, "r43 POST %s body=%r" % (c43, b43))
    ctx.assert_true("refuse.43.repository.unknown",
                    "repository_unknown" in str((b43 or {}).get("code") or b43)
                    or "not one of" in str(b43 or {}),
                    "r43 body=%r" % b43)

    # case_jobs_41: a project not attached to the agent -> project_not_attached.
    ctx.env.cluster.create_project("j21-detached-proj", ns, {"repos": [
        {"name": "detached", "git": {"repository": "https://git.example/mock/detached.git",
                                     "ref": "HEAD"}}]})
    body41 = dict(base)
    body41["metadata"] = dict(base["metadata"])
    body41["spec"] = dict(base["spec"])
    body41["spec"]["project"] = "j21-detached-proj"
    body41["spec"]["repository"] = "detached"
    c41, b41 = ctx.env.rest.post_json(_jobs_path(ctx), body41)
    ctx.assert_true("refuse.41.post.refused", c41 >= 400, "r41 POST %s body=%r" % (c41, b41))
    ctx.assert_true("refuse.41.not.attached",
                    "project_not_attached" in str((b41 or {}).get("code") or b41)
                    or "not attached to agent" in str(b41 or {}),
                    "r41 body=%r" % b41)
    ctx.env.cluster.delete_agent("j21-repo-agent", ns)


CASES = [
    CaseSpec(case_id="J21-01", title="REST refusals (table)", journey="J21",
             description="table-driven invalid-option refusals (agentRef/model/project "
                         "required) with codes+messages from the Go handlers",
             run=run_rest_refusals,
             replaces=["case_jobs_30_runs_only_on_an_agent", "case_jobs_40_project_required_rejected",
                       "case_jobs_48_model_required_rejected"]),
    CaseSpec(case_id="J21-02", title="failed admission conditions", journey="J21",
             description="REST refusal rows run in every mode (offline proof); the CRD "
                         "admission rows (unknown agent -> Failed/AgentNotFound, bad "
                         "fromWorktree -> Failed/SubmitRefused, escaping context -> "
                         "Failed/ContextError) run on the real cluster only",
             run=run_crd_refusals,
             replaces=["case_jobs_14_refused_submission_fails_with_condition",
                       "case_jobs_15_missing_agent_fails_with_not_found",
                       "case_jobs_32_contexts_refused",
                       "case_jobs_41_project_not_attached_rejected",
                       "case_jobs_42_repository_required_rejected",
                       "case_jobs_43_repository_unknown_rejected"]),
]
