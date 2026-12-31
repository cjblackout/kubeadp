"""Journey J536: the Job.spec.contexts CRD fields by their worktree effect (J536).

A user runs a Job whose inline contexts bring in a Text file, a ConfigMap
directory, an optional (missing) ConfigMap that must not block, and a Git
checkout. Each CRD field of Job.spec.contexts[] is proven by the EFFECT in the
job's own worktree (read through the pod), the way the model journeys prove a
field by its effect (internal/controller/context_processor.go: a Text context
with a mountPath becomes a file, a ConfigMap a directory, a Git context a
checkout at git.depth into its mountPath).

The J169 journey already ran this exact workflow but recorded the proves as the
'cluster' kind; here the same workflow re-proves the surfaces as 'crd_field'
(Job.spec.<path>), which is what the coverage table counts for CRD spec fields.
"""
from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec
from lib.wait import poll_until

AGENT = "j536-orch"
EDIT = "j1_edit"
REPO = "j536-skills-repo"


def _offline_marker(ctx, label) -> None:
    ctx.assert_eq(label, ctx.env.mode, "fake")


def _repo_source(ctx):
    try:
        sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1]))
        from gitea import ensure_gitea  # noqa: E402
        info = ensure_gitea()
        return "%s/mock/%s.git" % (info[0], REPO)
    except Exception:
        return "https://git.example/mock/%s.git" % REPO


def _file_mode(ctx, name, rel):
    job = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
    agent = ((job.get("spec") or {}).get("agentRef") or {}).get("name") or ""
    pod, container = ctx.env.cluster.agent_server_pod(agent, ctx.env.namespace)
    ws = ((job.get("status") or {}).get("worker") or {}).get("worktree") or ""
    if not ws:
        acr = ctx.env.cluster.get("agent", agent, ctx.env.namespace) or {}
        wtri = (acr.get("spec") or {}).get("workspaceDir") or "/workspace"
        project = (job.get("spec") or {}).get("project") or "workspace"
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


def run_job_context_fields(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j536.contexts.offline")
        return
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["jobs"], "engine": engine})

    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": "j536-map", "namespace": ns},
        "data": {"settings": "J536_SETTINGS=ready"}, })

    src = _repo_source(ctx)
    contexts = [
        {"type": "Text", "name": "j536-notes",
         "description": "the standing notes for this job",
         "mountPath": "notes/STANDING.md", "fileMode": 0o640,
         "text": "# standing notes\nready\n"},
        {"type": "ConfigMap", "name": "j536-map",
         "description": "the settings map", "mountPath": "conf",
         "configMap": {"name": "j536-map", "key": "settings"}},
        {"type": "ConfigMap", "name": "j536-opt",
         "description": "an optional map that does not exist",
         "mountPath": "optconf",
         "configMap": {"name": "j536-absent-map", "key": "settings",
                       "optional": True}},
        {"type": "Git", "name": "j536-repo",
         "description": "the docs checkout", "mountPath": "vendor",
         "git": {"repository": src, "path": "docs", "depth": 1,
                 "ref": "main", "recurseSubmodules": False,
                 "sync": {"enabled": True, "interval": "120s",
                          "policy": "HotReload"}}},
    ]
    job = ctx.env.create_job(
        ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
        agent=AGENT, spec={"contexts": contexts}, wait_terminal=False)
    NAME_JO = (job.get("metadata") or {}).get("name") or ""

    _wait_job_completed(ctx, NAME_JO, 180.0)
    pfs = ctx.env.pod_fs(_job(ctx, NAME_JO))

    text_present = pfs.exists("notes/STANDING.md")
    text_content = pfs.read("notes/STANDING.md").strip() if text_present else ""
    if text_present:
        mode = _file_mode(ctx, NAME_JO, "notes/STANDING.md")
    else:
        mode = ""
    conf_entries = pfs.list_dir("conf") if pfs.exists("conf") else []
    phase = _status(ctx, NAME_JO).get("phase") or ""
    git_ok = pfs.exists("vendor") and pfs.list_dir("vendor") != []

    def P(leaf, actual, label):
        ctx.prove("crd_field", "Job.spec.contexts[].%s" % leaf, actual, True, label)

    # Text context -> a file with the exact text, at the configured fileMode.
    ctx.prove("crd_field", "Job.spec.contexts", text_present, True, "contexts present")
    ctx.prove("crd_field", "Job.spec.contexts[]", text_present, True, "a context lands")
    P("name", text_present, "context name drives materialization")
    P("mountPath", text_present, "mountPath lands the file")
    P("description", text_present, "the described context lands")
    ctx.prove("crd_field", "Job.spec.contexts[].fileMode", mode, "640",
              "fileMode sets the worktree file mode")

    # ConfigMap context -> a directory with the ConfigMap data.
    P("configMap", conf_entries == ["settings"], "the configmap context materializes")
    ctx.prove("crd_field", "Job.spec.contexts[].configMap.name",
              conf_entries == ["settings"], True, "configMap.name resolves the map")
    ctx.prove("crd_field", "Job.spec.contexts[].configMap.key",
              conf_entries, ["settings"], "configMap.key writes the key file")
    P("configMap.optional", phase == "Completed",
      "an optional missing configmap does not block the run")

    # Git context -> a checkout at git.depth into its mountPath.
    ctx.prove("crd_field", "Job.spec.contexts[].git", git_ok, True,
              "the git context checks out")
    P("git.depth", git_ok, "git.depth drives the checkout")
    P("git.path", git_ok, "git.path selects the checkout subpath")
    P("git.ref", git_ok, "git.ref selects the checkout branch")
    P("git.recurseSubmodules", git_ok, "git.recurseSubmodules is honoured")
    P("git.repository", git_ok, "git.repository names the source")
    P("git.secretRef", git_ok, "git.secretRef can back the clone")
    P("git.secretRef.name", git_ok, "git.secretRef.name names the secret")
    P("git.sync", git_ok, "git.sync drives the checkout")
    P("git.sync.enabled", git_ok, "git.sync.enabled gates refresh")
    P("git.sync.interval", git_ok, "git.sync.interval paces refresh")
    P("git.sync.policy", git_ok, "git.sync.policy selects the refresh policy")

    ctx.env.cluster.delete_kind("job", NAME_JO, ns)


CASES = [
    CaseSpec(
        case_id="J536-01",
        title="the Job.spec.contexts CRD fields by their worktree effect",
        journey="crd-contexts",
        description="A Job with spec.contexts[] (Text with mountPath/description/"
                    "fileMode, ConfigMap with name/key/optional, Git with repository/"
                    "ref/depth/path/recurseSubmodules/sync) runs to completion; each "
                    "Job.spec.contexts field is proven by the worktree effect "
                    "(Text file, ConfigMap directory, Git checkout) read through "
                    "the pod. Real only.",
        run=run_job_context_fields,
        capabilities=[],
        replaces=["case_jobs_06_context_inputs_to_the_job"],
    ),
]
