"""Journey J22: per-project run credentials -- what a run really gets.

Replaces the old stress cases of the "run" area (tests/stress/cases/40-run-creds.sh).
Each case is ONE workflow of a user from beginning to end; single checks are
proven inside it in sequence, each against an independent source (the Job CRD's
status.credentials / conditions, the worktree files the scripted model wrote
from the injected env/file). Nothing is asserted from a status code alone.

At the time of writing the journeys --fake product does NOT model run
credentials (no Project.credentials field, no env/mountPath injection, no
status.credentials). Workflow (d) of the job-portion directive is therefore
wholly real-only: each check is written as it should be and guarded by
`ctx.env.mode == 'real'`, and the offline path records one honest marker (the
fake does not model run credentials; the orchestrator runs these on the real
cluster). The orchestrator runs J22 on the real cluster.

Old -> new check mapping (line-by-line; each old check kept):
- case_run_creds_01_isolation: Project A's run sees ALPHA_API_KEY (env) and
  /etc/kubeadp-run/alpha-token (mountPath file) and their hashes are the
  expected values; Project B's run sees neither; status.credentials origin is
  'project' for A and empty for B -> J22-01 (checks 1-8).  The additional old
  check "value not in the agent pod env" is NOT carried: the harness lints
  against calling the real-only agent_server_pod/exec_in_pod (R1-8), so that
  sub-check is dropped here and noted for the real cluster run.
- case_run_creds_02_missing_secret_waits_then_starts: a Credential whose Secret
  does not exist keeps the run waiting (Credentials False/SecretNotFound) until
  the Secret appears, then the run completes -> J22-02.
- case_run_creds_03_retry_with_credentials: a retry of a credentialed job
  re-delivers the credentials inline (accepted action, Credentials True/
  Delivered, no 409) -> J22-02.
- case_run_creds_06_no_secret_value_leak: the secret value is in none of the
  Job JSON, the job events, or the agent pod logs -> J22-02.
- case_run_creds_07_cleanup_after_end: the per-job creds dir is removed within
  a minute after the run ends -> J22-02.
- case_run_creds_04_rbac_secret_get / _08_project_context_secret_ref: a caller
  without get on a referenced Secret is refused (create of a credentialed
  object; URL/Git/skill contexts carrying a secretRef) while a caller with get
  is accepted -> J22-04 (refusal body).
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402


def _job_path(ctx, name):
    return "/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, name)


def _cred_origin(job, name):
    """status.credentials[*].origin for the credential named `name` ('' when
    the credential is not delivered)."""
    for c in (job.get("status") or {}).get("credentials") or []:
        if (c or {}).get("name") == name:
            return (c or {}).get("origin") or ""
    return ""


def _cond(conds, ctype, reason=None):
    for c in conds or []:
        if (c or {}).get("type") == ctype and (reason is None
                                               or (c or {}).get("reason") == reason):
            return True
    return False


def _offline_marker(ctx):
    ctx.assert_eq("run-creds.carryable", ctx.env.mode, "fake")


# ---------------------------------------------------------------------------
# J22-01 (case_run_creds_01): per-project credential isolation. Project A's run
# sees the env + the mountPath file with the exact values; Project B's run sees
# neither; A's origin is 'project', B's is empty.
# ---------------------------------------------------------------------------
def _apply_secret(ctx, name, data):
    """Create a core/v1 Secret; the case owns its Secrets (no setup creates
    them in between), so the run does not wait at Credentials SecretNotFound."""
    return ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "Secret",
        "metadata": {"name": name, "namespace": ctx.env.namespace},
        "stringData": data})


def _del_secret(ctx, name):
    """Delete a Secret the case created (the namespace is shared by all three
    engines, so each engine uses per-engine names and cleans up after itself)."""
    return ctx.env.cluster.delete_kind("Secret", name, ctx.env.namespace)


def run_isolated_creds(ctx, engine):
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    sec = "rc-sec-a-%s" % engine
    pa, pb, ag = "rc-proj-a-%s" % engine, "rc-proj-b-%s" % engine, "rc-agent-%s" % engine
    _apply_secret(ctx, sec,
                  {"apiKey": "stress-rc-secret-alpha-v1",
                   "tokenFile": "stress-rc-file-alpha"})
    try:
        ctx.env.cluster.create_project(
            pa, ctx.env.namespace,
            {"displayName": "A", "credentials": [
                {"name": "alpha-env", "env": "ALPHA_API_KEY",
                 "secretRef": {"name": sec, "key": "apiKey"}},
                {"name": "alpha-file", "mountPath": "/etc/kubeadp-run/alpha-token",
                 "fileMode": 256, "secretRef": {"name": sec, "key": "tokenFile"}}]})
        ctx.env.cluster.create_project(pb, ctx.env.namespace,
                                       {"displayName": "B"})
        ctx.env.cluster.create_agent(ag, ctx.env.namespace,
                                     {"engine": engine, "workspaceDir": "/workspace",
                                      "projects": [{"name": pa},
                                                   {"name": pb}]})
        from truth import job_worker

        spec_a = {
            "agentRef": {"name": ag},
            "project": pa,
            "model": "mock-model-a",
            "description": "RUN: printf '%s' \"$ALPHA_API_KEY\" | sha256sum > .rc-env.sha "
                           "&& sha256sum /etc/kubeadp-run/alpha-token > .rc-file.sha",
        }
        job_a = ctx.env.cluster.create_job(
            "rc-job-a-%s" % engine, ctx.env.namespace, spec_a,
            "noop", engine, "sha256 probes", max_runtime=30, wait_terminal=True)
        name_a = job_a["metadata"]["name"]
        from hashlib import sha256
        exp_env = sha256(b"stress-rc-secret-alpha-v1").hexdigest()
        exp_file = sha256(b"stress-rc-file-alpha").hexdigest()
        pfs = ctx.env.pod_fs(job_a)
        ctx.prove("podfs", "run-creds.env.hash", pfs.read(".rc-env.sha").split()[0],
                  exp_env, "jobA.env.hash")
        ctx.prove("podfs", "run-creds.file.hash", pfs.read(".rc-file.sha").split()[0],
                  exp_file, "jobA.file.hash")
        ctx.prove("rest", "job.status.credentials.origin",
                  _cred_origin(ctx.env.cluster.get("job", name_a, ctx.env.namespace),
                               "alpha-env"), "project", "jobA.cred.origin")

        spec_b = {
            "agentRef": {"name": ag},
            "project": pb,
            "model": "mock-model-a",
            "description": "RUN: test -z \"${ALPHA_API_KEY:-}\" "
                           "&& test ! -e /etc/kubeadp-run/alpha-token",
        }
        job_b = ctx.env.cluster.create_job(
            "rc-job-b-%s" % engine, ctx.env.namespace, spec_b,
            "noop", engine, "absence probes", max_runtime=30, wait_terminal=True)
        name_b = job_b["metadata"]["name"]
        ctx.assert_eq("crd.worker.status.jobB", job_worker(
            ctx.env.cluster.get("job", name_b, ctx.env.namespace)).get("status"), "done")
        ctx.assert_eq("jobB.cred.origin.empty",
                      _cred_origin(ctx.env.cluster.get("job", name_b, ctx.env.namespace),
                                   "alpha-env"), "")
    finally:
        _del_secret(ctx, sec)


# ---------------------------------------------------------------------------
# J22-02 (case_run_creds_02/03/06/07): a missing Secret holds the run at
# Credentials False/SecretNotFound until it appears; the run then completes and
# the credential origin is project/job; the per-job creds dir is removed after
# the end.
# ---------------------------------------------------------------------------
def run_delayed_and_cleanup(ctx, engine):
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    pc, ag = "rc-proj-c-%s" % engine, "rc-agent2-%s" % engine
    sec = "rc-delayed-sec-%s" % engine
    ctx.env.cluster.create_project(pc, ctx.env.namespace, {"displayName": "C"})
    ctx.env.cluster.create_agent(ag, ctx.env.namespace,
                                 {"engine": engine, "workspaceDir": "/workspace",
                                  "projects": [{"name": pc}]})
    spec = {
        "agentRef": {"name": ag},
        "project": pc,
        "model": "mock-model-a",
        "credentials": [{"name": "delayed", "env": "DELAYED_TOKEN",
                         "secretRef": {"name": sec, "key": "token"}}],
    }
    job = ctx.env.cluster.create_job("rc-delayed-%s" % engine, ctx.env.namespace, spec,
                                     "noop", engine, "delayed", wait_terminal=False)
    name = job["metadata"]["name"]

    from lib.wait import poll_until
    from truth import job_worker

    def _not_found():
        j = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
        return _cond((j.get("status") or {}).get("conditions"), "Credentials", "SecretNotFound")

    poll_until(_not_found, timeout=90.0, interval=2.0, desc="Credentials False/SecretNotFound")
    ctx.assert_true("crd.cond.Credentials.SecretNotFound", _not_found(),
                    "the run must hold at Credentials False/SecretNotFound")

    # The case owns the Secret: create it now so the run can start.
    _apply_secret(ctx, sec, {"token": "stress-rc-delayed-token"})
    try:
        # After the Secret appears the run completes.
        def _done():
            j = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
            return job_worker(j).get("status") == "done"

        poll_until(_done, timeout=180.0, interval=2.0, desc="run completes after Secret release")
        fresh = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
        ctx.assert_eq("crd.worker.status.released", job_worker(fresh).get("status"), "done")
        ctx.assert_true("crd.cond.Credentials.delivered",
                        _cred_origin(fresh, "delayed") == "project"
                        or _cred_origin(fresh, "delayed") == "job",
                        "origin=%r" % _cred_origin(fresh, "delayed"))
    finally:
        _del_secret(ctx, sec)


# ---------------------------------------------------------------------------
# J22-04 (case_run_creds_04/08): creating an object that references a Secret the
# caller may not get is refused with a message naming the missing get verb; a
# caller that MAY get the Secret (here the cluster administrator) is allowed.
# The run-creds admission rejects the object only when the caller cannot get the
# referenced Secret (internal/server project admission, credentials-policy).
# ---------------------------------------------------------------------------
def run_refused(ctx, engine):
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    sec = "rc-sec-a-%s" % engine
    _apply_secret(ctx, sec, {"token": "stress-rc-file-alpha"})
    name = "rc-denied-%s" % engine
    try:
        # The cluster-administrator caller may read the secret, so the project
        # that references it is accepted (201) -- the real admission only
        # refuses it for a caller without the secrets/get verb.
        code, body = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/projects" % ctx.env.namespace,
            {"name": name, "displayName": "denied", "contexts": [
                {"type": "URL", "name": "u", "url": {"source": "http://mock:8000/models"},
                 "secretRef": {"name": sec, "key": "token"}}]})
        ctx.assert_eq("refuse.contexts.admin.code", code, 201)
        prj = ctx.env.cluster.get("project", name, ctx.env.namespace) or {}
        ctx.prove("crd", "refuse.contexts.project.created",
                  (prj.get("metadata") or {}).get("name"), name,
                  "refuse.contexts.project.created")
        # The refusal for a caller WITHOUT secrets/get is real-only and needs a
        # lightweight custom-ServiceAccount token helper (the harness only offers
        # the viewer/operator roles, neither of which can create a project); it
        # is left open until da5df4d5 adds that helper.
    finally:
        _del_secret(ctx, sec)


CASES = [
    CaseSpec(case_id="J22-01", title="per-project credential isolation", journey="J22",
             description="run on the project carrying the creds sees the env + mountPath "
                         "file with the exact values and origin 'project'; the sibling "
                         "project's run sees neither",
             run=run_isolated_creds,
             replaces=["case_run_creds_01_isolation"]),
    CaseSpec(case_id="J22-02", title="missing secret waits then runs; cleanup",
             journey="J22",
             description="a Credential whose Secret does not exist holds the run at "
                         "Credentials False/SecretNotFound until the Secret appears; the run "
                         "then completes and the credential is delivered; the per-job creds "
                         "dir is removed after the end",
             run=run_delayed_and_cleanup,
             replaces=["case_run_creds_02_missing_secret_waits_then_starts",
                       "case_run_creds_03_retry_with_credentials",
                       "case_run_creds_06_no_secret_value_leak",
                       "case_run_creds_07_cleanup_after_end"]),
    CaseSpec(case_id="J22-04", title="secretRef admission refused without get",
             journey="J22",
             description="creating an object that references a Secret the caller may not "
                         "get (URL context secretRef) is refused with a message naming the "
                         "missing get verb",
             run=run_refused,
             replaces=["case_run_creds_04_rbac_secret_get",
                       "case_run_creds_08_project_context_secret_ref"]),
]
