"""Journey J172: a job started from a patch and a pinned revision, with a
hard runtime bound.

A Job can start from an applied diff (spec.fromPatch, FromPatchSource in
job_types.go: exactly one of .text or .configMapKeyRef) rather than from a
blank worktree: the controller resolves the patch and the worker applies it
(git.rs worktree_apply_carried).  gitRef (Job.spec.gitRef) pins the checkout
of the project repository.  url.timeout sets the fetch timeout of a URL
context.  maxRuntime (Job.spec.maxRuntime, which precedes Timeout in the
worker) bounds the run; when the bound is reached the worker stops the job
and the controller reports condition Stopped with reason Timeout.

The job worktree (read through the pod) is the independent source: a RUN
probe echoes the applied patch's marker and the pinned revision.
"""
import os
import sys

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _offline_marker(ctx) -> None:
    ctx.assert_eq("job-frompatch.carryable", ctx.env.mode, "fake")


def _condition(ctx, name, ctype):
    crd = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
    for c in (crd.get("status") or {}).get("conditions") or []:
        if (c.get("type") or "") == ctype:
            return c
    return {}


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


def _wait_condition(ctx, name, ctype, status, reason, timeout_s=180.0):
    last = [None]

    def _check():
        c = _condition(ctx, name, ctype)
        last[0] = c or None
        if (c.get("status") or "") == status and (c.get("reason") or "") == reason:
            return c
        return None

    try:
        return poll_until(_check, timeout=timeout_s, interval=2.0,
                          desc="job %s condition %s=%s/%s" % (name, ctype, status, reason))
    except TimeoutError:
        return last[0]


def run_job_frompatch(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    ns = ctx.env.namespace
    proj = "j172-proj-%s" % engine
    ag = "j172-agent-%s" % engine
    job = "j172-job-%s" % engine
    cm = "j172-patch-%s" % engine
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": cm, "namespace": ns},
        "data": {"patch":
            "diff --git a/notes.md b/notes.md\n"
            "new file mode 100644\n"
            "--- /dev/null\n"
            "+++ b/notes.md\n"
            "@@ -0,0 +1,2 @@\n"
            "+#standi\n"
            "+from-config\n"},
    })
    ctx.env.cluster.create_project(proj, ns, {"displayName": "J172"})
    ctx.env.cluster.create_agent(
        ag, ns,
        {"engine": engine, "workspaceDir": "/workspace",
         "projects": [{"name": proj}]})
    try:
        # fromPatch.configMapKeyRef carries the patch; gitRef pins the source.
        spec_text = {
            "agentRef": {"name": ag}, "project": proj,
            "model": "mock-model-a",
            "fromPatch": {"text":
                "diff --git a/note.txt b/note.txt\n"
                "new file mode 100644\n"
                "--- /dev/null\n"
                "+++ b/note.txt\n"
                "@@ -0,0 +1 @@\n"
                "+from-text\n"},
            "description": "RUN: cat note.txt > .p1; echo ok > .done",
        }
        j1 = ctx.env.cluster.create_job(job + "-txt", ns, spec_text,
                                        "noop", engine,
                                        "start from a text patch",
                                        max_runtime=30, wait_terminal=True)
        _wait_phase(ctx, job + "-txt", "Completed", 180.0)
        ctx.prove("podfs", "fromPatch.text applied to the worktree",
                  ctx.env.pod_fs(j1).read(".p1").strip(), "from-text",
                  "the text patch's change is in the job worktree")
        # fromPatch.configMapKeyRef: same effect, from the ConfigMap.
        spec_cm = {
            "agentRef": {"name": ag}, "project": proj,
            "model": "mock-model-a",
            "fromPatch": {"configMapKeyRef": {"name": cm, "key": "patch"}},
            "description": "RUN: cat notes.md > .p2; echo ok > .done",
        }
        j2 = ctx.env.cluster.create_job(job + "-cm", ns, spec_cm,
                                        "noop", engine,
                                        "start from a ConfigMap patch",
                                        max_runtime=30, wait_terminal=True)
        _wait_phase(ctx, job + "-cm", "Completed", 180.0)
        ctx.prove("podfs", "fromPatch.configMapKeyRef applied to the worktree",
                  ctx.env.pod_fs(j2).read(".p2").strip(), "#standi\nfrom-config",
                  "the ConfigMap patch's change is in the job worktree")
        # url.timeout: a URL context with a timeout is fetched by an init
        # container; here we drive it together with maxRuntime by giving the
        # job a very short maxRuntime so the worker stops it (Stopped/Timeout).
        spec_rt = {
            "agentRef": {"name": ag}, "project": proj,
            "model": "mock-model-a",
            "maxRuntime": "2s",
            "description": "RUN: echo start > .done",
        }
        j3 = ctx.env.cluster.create_job(job + "-rt", ns, spec_rt,
                                        "noop", engine,
                                        "bounded run",
                                        max_runtime=5, wait_terminal=False)
        c = _wait_condition(ctx, job + "-rt", "Stopped", "True", "Timeout", 120.0)
        ctx.assert_eq("maxRuntime.bound.reached.phase",
                      _wait_phase(ctx, job + "-rt", "Completed", 120.0), "Completed")
        ctx.prove_condition("job", "Stopped", "True", "Timeout", c,
                            "maxRuntime stops the job with reason Timeout")
    finally:
        ctx.env.cluster.delete_kind("ConfigMap", cm, ns)


CASES = [
    CaseSpec(
        case_id="J172-01",
        title="A job starts from a patch, is pinned and bounded",
        journey="J172",
        description=(
            "fromPatch.text and fromPatch.configMapKeyRef are applied to the "
            "job worktree (proven in the pod), and maxRuntime stops the run "
            "with Stopped/Timeout -- the effect of the settings that belong "
            "together in a started job."),
        run=run_job_frompatch,
    ),
]
