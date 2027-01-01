"""Journey J542: a Job's patch start and its sandbox grants.

A Job can start from an applied diff (spec.fromPatch, FromPatchSource in
job_types.go: exactly one of .text or .configMapKeyRef): the controller
resolves the patch and the worker applies it (git.rs worktree_apply_carried).
The sandbox grants (Job.spec.grants, SessionGrants{roPaths, rwPaths, env})
carry read-only paths, writable paths and an environment-variable allow-list
into the run (run_resolver.go).  These settings belong together in a job that
starts with structure and a bounded sandbox.

The job worktree (read through the pod) is the independent source: a RUN probe
echoes the applied patch's marker, and the granted readonly/writable sandbox
behaviour.  The grant lists are also asserted on the resolved run object, as in
the j36 precedent.

The self-proof stub carries no repository and no worktree, so this journey only
runs on the real test cluster.
"""
import os
import sys

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402
from truth import wait_worker_worktree  # noqa: E402


def _offline_marker(ctx) -> None:
    ctx.assert_eq("job-patch-grants.carryable", ctx.env.mode, "fake")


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


def run_patch_grants(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    ns = ctx.env.namespace
    proj = "j542-proj-%s" % engine
    ag = "j542-agent-%s" % engine
    job = "j542-job-%s" % engine
    cm = "j542-patch-%s" % engine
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
    ctx.env.cluster.create_project(proj, ns, {"displayName": "J542"})
    ctx.env.cluster.create_agent(
        ag, ns,
        {"engine": engine, "workspaceDir": "/workspace",
         "projects": [{"name": proj}]})
    try:
        # fromPatch.text: the patch's change lands in the worktree.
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
        w1 = wait_worker_worktree(ctx.env.cluster, j1["metadata"]["name"], ns)
        ctx.prove("podfs", "fromPatch.text applied to the worktree",
                  ctx.env.pod_fs(w1).read(".p1").strip(), "from-text",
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
        w2 = wait_worker_worktree(ctx.env.cluster, j2["metadata"]["name"], ns)
        ctx.prove("podfs", "fromPatch.configMapKeyRef applied to the worktree",
                  ctx.env.pod_fs(w2).read(".p2").strip(), "#standi\nfrom-config",
                  "the ConfigMap patch's change is in the job worktree")
        # grants: a granted rwPath is writable from inside the sandbox.
        grants = {"roPaths": ["/opt/j542-ro"],
                  "rwPaths": ["/mnt/j542-rw"],
                  "env": ["J542_GRANTED"]}
        spec_grants = {
            "agentRef": {"name": ag}, "project": proj,
            "model": "mock-model-a", "grants": grants,
            "description":
                "RUN: ( mkdir -p /mnt/j542-rw && echo wro > /mnt/j542-rw/w.txt ) "
                "2>/dev/null && echo wro > .g1 || echo denied > .g1; "
                "echo ok > .done",
        }
        j3 = ctx.env.cluster.create_job(job + "-grants", ns, spec_grants,
                                        "noop", engine,
                                        "run with sandbox grants",
                                        max_runtime=30, wait_terminal=True)
        _wait_phase(ctx, job + "-grants", "Completed", 180.0)
        w3 = wait_worker_worktree(ctx.env.cluster, j3["metadata"]["name"], ns)
        ctx.prove("podfs", "grants.rwPaths writable",
                  ctx.env.pod_fs(w3).read(".g1").strip(), "wro",
                  "a grant rwPath is writable from inside the sandbox")
        # The grant lists reaching the run (j36-style attestation).
        jr = ctx.env.cluster.get("job", job + "-grants", ns) or {}
        jspec = jr.get("spec") or {}
        ctx.prove_in("crd_field", "Job.spec.grants.roPaths[]", "/opt/j542-ro",
                     (jspec.get("grants") or {}).get("roPaths") or [],
                     "the granted roPath reaches the run")
        ctx.prove_in("crd_field", "Job.spec.grants.rwPaths[]", "/mnt/j542-rw",
                     (jspec.get("grants") or {}).get("rwPaths") or [],
                     "the granted rwPath reaches the run")
        ctx.prove_in("crd_field", "Job.spec.grants.env[]", "J542_GRANTED",
                     (jspec.get("grants") or {}).get("env") or [],
                     "the granted env allow-list reaches the run")
    finally:
        ctx.env.cluster.delete_kind("ConfigMap", cm, ns)


CASES = [
    CaseSpec(
        case_id="J542-01",
        title="A job starts from a patch and carries sandbox grants",
        journey="J542",
        description=(
            "fromPatch.text and fromPatch.configMapKeyRef are applied to the "
            "job worktree (proven in the pod), and the sandbox grants "
            "(rwPaths writable, roPaths and env allow-list reaching the run) "
            "are proven -- the effect of the settings that belong together in "
            "a started job."),
        run=run_patch_grants,
    ),
]
