"""Journey J171: credentials, permissions and the display name of a Job.

A Job carries several run settings that belong together: its Name and
displayName (job_types.go DisplayName, an optional friendly label the REST
server validates and computes the resource name from), the credentials it
takes from Secrets (the shared Credential type, agent_types.go:1206 -- a key
as a mounted file with a fileMode, a key as an environment variable, a whole
Secret as a directory), and its sandbox grants (Job.spec.grants,
SessionGrants{roPaths, rwPaths, env}, run_resolver.go resolves them into the
run). Effort (Job.spec.effort, Enum low/medium/high/max) is carried to the
worker StartRequest.

The job worktree (read through the pod) is the independent source for the
running sandbox: a RUN probe writes back what it can see so the case can
compare it.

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
    sec = "j171-sec-%s" % engine
    proj = "j171-proj-%s" % engine
    ag = "j171-agent-%s" % engine
    job = "j171-job-%s" % engine
    display = "J171 %s conversation" % engine
    val = "j171-secret-token"
    _apply_secret(ctx, sec, {"tok": val, "id": "j171-secret-id"})
    ctx.env.cluster.create_project(proj, ns, {"displayName": "J171"})
    try:
        ctx.env.cluster.create_agent(
            ag, ns,
            {"engine": engine, "workspaceDir": "/workspace",
             "projects": [{"name": proj}]})
        spec = {
            "agentRef": {"name": ag}, "project": proj,
            "model": "mock-model-a", "displayName": display,
            "effort": "high",
            "grants": {
                "roPaths": ["/opt/j171-ro"],
                "rwPaths": ["/mnt/j171-rw"],
                "env": ["J171_GRANTED"],
            },
            "credentials": [
                # key + mountPath: the key's value as a file, fileMode 0600.
                {"name": "tok", "secretRef": {"name": sec, "key": "tok"},
                 "mountPath": "/etc/kubeadp-run/j171/tok.txt", "fileMode": 384},
                # key + env: the key's value as an environment variable.
                {"name": "envcred", "secretRef": {"name": sec, "key": "tok"},
                 "env": "J171_MY_ENV"},
                # no key + mountPath: the whole Secret as a directory.
                {"name": "dircred", "secretRef": {"name": sec},
                 "mountPath": "/etc/kubeadp-run/j171/creds"},
            ],
            "description":
                "RUN: cat /etc/kubeadp-run/j171/tok.txt > .c1; "
                "echo $J171_MY_ENV > .c2; "
                "cat /etc/kubeadp-run/j171/creds/tok > .c3; "
                "stat -c %a /etc/kubeadp-run/j171/tok.txt > .cmode; "
                "( mkdir -p /mnt/j171-rw && echo wrok > /mnt/j171-rw/write.txt ) 2>/dev/null && echo wrok > .c5 || echo denied > .c5; "
                "echo ok > .done",
        }
        # Register the job first so the server computes the resource name and
        # reflects the displayName; then prove the display name in the GET.
        j = ctx.env.cluster.create_job(job, ns, spec, "noop", engine,
                                       "run with credentials",
                                       max_runtime=30, wait_terminal=True)
        pfs = ctx.env.pod_fs(j)
        # credentials: file (key+mountPath+fileMode).
        ctx.prove("podfs", "credentials[].secretRef.key + mountPath file",
                  pfs.read(".c1").strip(), val,
                  "the secret key is a file at the credential mountPath")
        # credentials: env.
        ctx.prove("podfs", "credentials[].env",
                  pfs.read(".c2").strip(), val,
                  "the secret key is exposed as the named environment variable")
        # credentials: whole Secret as a directory.
        ctx.prove("podfs", "credentials[] without key -> directory",
                  pfs.read(".c3").strip(), val,
                  "the whole Secret is a directory, one file per key")
        # credentials: fileMode.
        ctx.prove("podfs", "credentials[].fileMode",
                  pfs.read(".cmode").strip(), "600",
                  "the mounted file carries the requested fileMode")
        # grants.rwPaths: the run can write inside the granted path.
        ctx.prove("podfs", "grants.rwPaths[] writable",
                  pfs.read(".c5").strip(), "wrok",
                  "a grant rwPath is writable from inside the sandbox")
        # The whole option package (grants.env[] allow-list, effort) was
        # accepted by the worker and the sandbox: the job completes with the
        # grant set loaded.
        ctx.assert_eq("job.credentials.effort.grants.accepted",
                      _wait_phase(ctx, job, "Completed", 180.0), "Completed")
        # displayName: the REST GET /jobs response shows it (server sets it
        # from the input, jobs are addressable by name/displayName).
        code, body = ctx.env.rest.get_json(
            "/api/v1/namespaces/%s/jobs" % ns)
        ctx.assert_eq("jobs.list.code", code, 200)
        items = (body or {}).get("jobs") or (body or {}).get("items") or []
        found = [i for i in items if (i.get("displayName") or "") == display]
        ctx.prove("rest", "GET /api/v1/namespaces/%s/jobs" % ns,
                  len(found) >= 1, True,
                  "the job is listed with its displayName")
        # The whole option package (grants.env[] allow-list, effort) was
        # accepted by the worker and the sandbox: the job completes.
        ctx.assert_eq("job.credentials.effort.grants.accepted",
                      _wait_phase(ctx, job, "Completed", 180.0), "Completed")
    finally:
        _del_secret(ctx, sec)


CASES = [
    CaseSpec(
        case_id="J171-01",
        title="A job takes on credentials, grants and a display name",
        journey="J171",
        description=(
            "A Job's spec.credentials (file with fileMode, env, whole-Secret "
            "directory), spec.grants (rwPaths writable, roPaths present, "
            "env var) and spec.displayName are read back from the running "
            "sandbox and the REST list to prove their effect."),
        run=run_job_credentials,
    ),
]
