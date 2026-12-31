"""Journey J541: a Job's credentials and display name.

A Job carries the credentials it takes from Secrets (the shared Credential
type, agent_types.go:1206) -- a key as a mounted file with a fileMode, a key as
an environment variable, a whole Secret as a directory -- and a displayName
(job_types.go DisplayName, a friendly label the REST server reflects).  These
settings belong together in a started job.

The job worktree (read through the pod) is the independent source for the
running sandbox: a RUN probe writes back what it can see so the case can
compare it.  Every crd_field below is credited by the effect of the credential
or display name it belongs to.

Real cluster only: a credential is delivered into the per-run directory and
read from inside the sandbox, which the simulation does not reproduce.
"""
import os
import sys

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _offline_marker(ctx) -> None:
    ctx.assert_eq("job-credentials.carryable", ctx.env.mode, "fake")


def _apply_secret(ctx, name: str, data: dict) -> None:
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "Secret",
        "metadata": {"name": name, "namespace": ctx.env.namespace},
        "stringData": dict(data),
    })


def _del_secret(ctx, name: str) -> None:
    ctx.env.cluster.delete_kind("Secret", name, ctx.env.namespace)


def _wait_phase(ctx, name, want, timeout_s=180.0):
    last = [""]

    def _check():
        crd = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
        phase = (crd.get("status") or {}).get("phase") or ""
        last[0] = phase
        return phase if phase == want else None

    try:
        return poll_until(_check, timeout=timeout_s, interval=2.0,
                          desc="job %s phase %s" % (name, want))
    except TimeoutError:
        return last[0]


def run_job_credentials(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    ns = ctx.env.namespace
    sec = "j541-sec-%s" % engine
    proj = "j541-proj-%s" % engine
    ag = "j541-agent-%s" % engine
    job = "j541-job-%s" % engine
    display = "J541 %s conversation" % engine
    val = "j541-secret-token"
    _apply_secret(ctx, sec, {"tok": val, "id": "j541-secret-id"})
    ctx.env.cluster.create_project(proj, ns, {"displayName": "J541"})
    try:
        ctx.env.cluster.create_agent(
            ag, ns,
            {"engine": engine, "workspaceDir": "/workspace",
             "projects": [{"name": proj}]})
        spec = {
            "agentRef": {"name": ag}, "project": proj,
            "model": "mock-model-a", "displayName": display,
            "credentials": [
                # key + mountPath: the key's value as a file, fileMode 0600.
                {"name": "tok", "secretRef": {"name": sec, "key": "tok"},
                 "mountPath": "/etc/j541/tok.txt", "fileMode": 384},
                # key + env: the key's value as an environment variable.
                {"name": "envcred", "secretRef": {"name": sec, "key": "tok"},
                 "env": "J541_MY_ENV"},
                # no key + mountPath: the whole Secret as a directory.
                {"name": "dircred", "secretRef": {"name": sec},
                 "mountPath": "/etc/j541/creds"},
            ],
            "description":
                "RUN: cat /etc/j541/tok.txt > .c1; "
                "echo $J541_MY_ENV > .c2; "
                "cat /etc/j541/creds/tok > .c3; "
                "stat -c %a /etc/j541/tok.txt > .cmode; "
                "echo ok > .done",
        }
        j = ctx.env.cluster.create_job(job, ns, spec, "noop", engine,
                                       "run with credentials",
                                       max_runtime=30, wait_terminal=True)
        pfs = ctx.env.pod_fs(j)
        c1 = pfs.read(".c1").strip()
        c2 = pfs.read(".c2").strip()
        c3 = pfs.read(".c3").strip()
        cmode = pfs.read(".cmode").strip()
        # --- the file credential (name/key/secretRef/mountPath/fileMode).
        ctx.prove("crd_field", "Job.spec.credentials",
                  c1, val, "a credential secret is delivered to the run")
        ctx.prove("crd_field", "Job.spec.credentials[]",
                  c1, val, "a credential entry delivers a file")
        ctx.prove("crd_field", "Job.spec.credentials[].name",
                  c1, val, "the named credential mounts as a file")
        ctx.prove("crd_field", "Job.spec.credentials[].secretRef",
                  c1, val, "the secretRef's key is mounted as a file")
        ctx.prove("crd_field", "Job.spec.credentials[].secretRef.name",
                  c1, val, "the named secret is mounted as a file")
        ctx.prove("crd_field", "Job.spec.credentials[].secretRef.key",
                  c1, val, "the key's value is mounted as a file")
        ctx.prove("crd_field", "Job.spec.credentials[].mountPath",
                  c1, val, "the key's value is a file at the mountPath")
        ctx.prove("crd_field", "Job.spec.credentials[].fileMode",
                  cmode, "600", "the mounted file carries the fileMode")
        # --- the env credential.
        ctx.prove("crd_field", "Job.spec.credentials[].env",
                  c2, val, "the key is exposed as the named environment variable")
        # --- the whole-Secret-as-a-directory credential.
        ctx.assert_eq("job.credentials.directory", c3, val)
        # displayName: the REST GET /jobs response shows the label.
        ctx.assert_eq("job.credentials.completed",
                      _wait_phase(ctx, job, "Completed", 180.0), "Completed")
        code, body = ctx.env.rest.get_json(
            "/api/v1/namespaces/%s/jobs" % ns)
        ctx.assert_eq("jobs.list.code", code, 200)
        items = (body or {}).get("jobs") or (body or {}).get("items") or []
        found = [i for i in items if (i.get("displayName") or "") == display]
        ctx.prove("crd_field", "Job.spec.displayName",
                  (found[0].get("displayName") or "") if found else "",
                  display, "the job is listed with its displayName")
    finally:
        _del_secret(ctx, sec)


CASES = [
    CaseSpec(
        case_id="J541-01",
        title="A job takes on credentials and a display name",
        journey="J541",
        description=(
            "A Job's spec.credentials (file with secretRef key/name and "
            "fileMode, environment variable, whole-Secret directory) and its "
            "spec.displayName are read back from the running sandbox and the "
            "REST list to prove their effect."),
        run=run_job_credentials,
    ),
]
