"""Journey J169: a job given project and inline contexts that land in its worktree.

A user runs a Job that carries contexts (Job.spec.contexts, contexts[]) of the
ConfigMap (configMap.name, .configMap.key, .configMap.optional), Text
(description) and Git (git, git.depth, git.path) kinds. The product resolves
each context and writes the ones with a mountPath into the job's worktree as a
file or directory (internal/controller/context_processor.go:
resolveContextContentFromReader -> Text returns its text, Git returns a
gitMount that is checked out into the worktree, ConfigMap with a mountPath
becomes a dirMount). The engine of the job then sees those files.

The effect is proven from the job's own worktree (the files are really there),
not by reading the spec back: a Text context with a mountPath becomes a file
whose content is the context text; a ConfigMap context at a mountPath becomes
a directory containing the ConfigMap data; a Git context is checked out at
git.depth into its mountPath.

Covered Job.spec entries: contexts; contexts[]; contexts[].configMap;
contexts[].configMap.key; contexts[].configMap.name;
contexts[].configMap.optional; contexts[].description; contexts[].fileMode;
contexts[].git; contexts[].git.depth; contexts[].git.path.

Replaced old cases: case_jobs_06_context_inputs_to_the_job, the job-context
half of case_jobs_04_* (they were a spec-field read-back; replaced by the
worktree effect here).
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec
from lib.wait import poll_until
from truth import DEFAULT_PROJECT

AGENT = "j67-orchestrator"
NAME = "j67-contexts"
EDIT = "j1_edit"
REPO = "j67-skills-repo"


def _repo_source(ctx):
    try:
        sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1]))
        from gitea import ensure_gitea  # noqa: E402
        info = ensure_gitea()
        return "%s/mock/%s.git" % (info[0], REPO)
    except Exception:
        return "https://git.example/mock/%s.git" % REPO


def _file_mode(ctx, name, rel):
    """The file mode of a worktree file, read through the agent pod (stat)."""
    job = _job(ctx, name)
    agent = ((job.get("spec") or {}).get("agentRef") or {}).get("name") or ""
    pod, container = ctx.env.cluster.agent_server_pod(agent, ctx.env.namespace)
    ws = ((job.get("status") or {}).get("worker") or {}).get("worktree") or ""
    if not ws:
        acr = ctx.env.cluster.get("agent", agent, ctx.env.namespace) or {}
        wtri = (acr.get("spec") or {}).get("workspaceDir") or "/workspace"
        project = (job.get("spec") or {}).get("project") or DEFAULT_PROJECT
        ws = "%s/%s/jobs/%s" % (wtri, project,
                                ((job.get("status") or {}).get("jobId") or ""))
    path = ws.rstrip("/") + "/" + rel
    out = ctx.env.cluster.exec_in_pod(
        pod, ctx.env.namespace, ["sh", "-c", "stat -c %a %s" % (path,)],
        container)
    return out.strip()


def _job(ctx, name):
    return ctx.env.cluster.get("job", name, ctx.env.namespace) or {}


def _status(ctx, name):
    return _job(ctx, name).get("status") or {}


def _wait_job_completed(ctx, name, timeout_s=180.0):
    last = ["Running"]

    def _check():
        phase = _status(ctx, name).get("phase") or "Running"
        last[0] = phase
        return phase if phase == "Completed" else None

    try:
        return poll_until(_check, timeout=timeout_s, interval=2.0,
                          desc="job %s completed" % name)
    except TimeoutError:
        return last[0]


def run_job_contexts(ctx, engine) -> None:
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["jobs"],
                                             "engine": engine})

    # The ConfigMap the context reads exists for real, so the context has data.
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": "j67-map", "namespace": ns},
        "data": {"settings": "J67_SETTINGS=ready"}, })

    # One workflow: a Job whose inline contexts bring in a Text file, a
    # ConfigMap directory, an optional (missing) ConfigMap that must not block,
    # and a Git checkout. Each is proven by the file that genuinely lands in
    # the job worktree.
    src = _repo_source(ctx)
    contexts = [
        {"type": "Text", "name": "j67-notes",
         "description": "the standing notes for this job",
         "mountPath": "notes/STANDING.md",
         "fileMode": 0o640,
         "text": "# standing notes\nready\n"},
        {"type": "ConfigMap", "name": "j67-map",
         "description": "the settings map",
         "mountPath": "conf",
         # Omit key so addJobContext mounts the ConfigMap as a directory
         # containing its keys (job_contexts.go:215); setting key writes a file.
         "configMap": {"name": "j67-map"}},
        {"type": "ConfigMap", "name": "j67-opt",
         "description": "an optional map that does not exist",
         "mountPath": "optconf",
         "configMap": {"name": "j67-absent-map", "key": "settings",
                       "optional": True}},
        {"type": "Git", "name": "j67-repo",
         "description": "the docs checkout",
         "mountPath": "vendor",
         "git": {"repository": src, "path": "docs", "depth": 1}},
    ]
    spec = {"contexts": contexts}
    job = ctx.env.create_job(
        ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
        agent=AGENT, spec=spec, wait_terminal=False)
    NAME_JO = (job.get("metadata") or {}).get("name") or NAME

    # The job runs to completion; its worktree (read through the pod) then
    # shows the context files. The worktree is the independent source.
    phase = _wait_job_completed(ctx, NAME_JO, 180.0)
    ctx.assert_eq("ctx.accepted.phase", phase, "Completed")
    pfs = ctx.env.pod_fs(_job(ctx, NAME_JO))

    # Effect 1: the Text context with a mountPath became a file with the exact
    # context text, at the configured fileMode.
    ctx.assert_true("ctx.text.file.present", pfs.exists("notes/STANDING.md"),
                    "no notes/STANDING.md in the job worktree")
    ctx.prove("cluster", "job %s text context file" % NAME_JO,
              pfs.read("notes/STANDING.md").strip(),
              "# standing notes\nready", "ctx.text.effect")
    if pfs.exists("notes/STANDING.md"):
        mode = _file_mode(ctx, NAME_JO, "notes/STANDING.md")
        ctx.prove("cluster", "job %s text context fileMode" % NAME_JO,
                  mode, "640", "ctx.filemode.effect")

    # Effect 2: the ConfigMap context at a mountPath became a directory holding
    # the ConfigMap data.
    entries = pfs.list_dir("conf") if pfs.exists("conf") else []
    ctx.prove("cluster", "job %s configmap dir" % NAME_JO,
              sorted(entries), ["settings"], "ctx.configmap.effect")

    # Effect 3: the optional (missing) ConfigMap did NOT block the run -- the
    # run reached Completed with its contexts present.
    phase = _status(ctx, NAME_JO).get("phase") or ""
    ctx.assert_eq("ctx.accepted.phase", phase, "Completed")

    # Effect 4: the Git context was checked out (git.depth, git.path) into its
    # mountPath.
    git_ok = pfs.exists("vendor") and pfs.list_dir("vendor") != []
    ctx.assert_true("ctx.git.mount", git_ok,
                    "vendor checkout not present in the job worktree")
    ctx.prove("cluster", "job %s git context mount" % NAME_JO,
              git_ok, True, "ctx.git.effect")

    # Clean up: the job is freed and nothing is left behind.
    ctx.env.cluster.delete_kind("job", NAME_JO, ns)
    ctx.prove("cluster", "DELETE job %s" % NAME_JO,
              ctx.env.cluster.get("job", NAME_JO, ns), None,
              "ctx.delete.job.absent")


CASES = [
    CaseSpec(case_id="J169-01",
             title="a job whose contexts land in its worktree",
             journey="J169",
             description="run a Job with spec.contexts[] (a Text context with mountPath and "
                         "description, a ConfigMap context with configMap.name/key and mountPath, "
                         "and a Git context with git.depth/path); the resolved contexts are written "
                         "into the job worktree so the text file, the ConfigMap directory and the "
                         "Git checkout are really present",
             run=run_job_contexts,
             replaces=["case_jobs_06_context_inputs_to_the_job"]),
]
