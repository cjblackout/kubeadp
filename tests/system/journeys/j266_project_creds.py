"""Journey J266: the credentials of a Project (spec.credentials).

Each entry in Project.spec.credentials (a shared Credential type,
agent_types.go) names a Secret key and how a run of an attached Agent
takes it on:

- with a secretRef key and a mountPath: the key's value is a FILE at
  that path;
- with a secretRef key and an env name: the key's value is an
  environment variable;
- with a secretRef (no key) and a mountPath: the whole Secret is a
  DIRECTORY, one file per key;
- fileMode: the permission of a mounted file.

A Job whose description is a ``RUN`` command reads those paths in its
worktree to prove the effect (a project credential reaches the job, as
J22 established). This journey covers Project.spec.credentials,
[credentials[]], .name, .secretRef/.name/.key, .mountPath, .env and
.fileMode.
"""
import os
import sys

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402


def _offline_marker(ctx) -> None:
    ctx.assert_eq("project-credentials.carryable", ctx.env.mode, "fake")


def _apply_secret(ctx, name: str, data: dict) -> None:
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "Secret",
        "metadata": {"name": name, "namespace": ctx.env.namespace},
        "stringData": dict(data),
    })


def _del_secret(ctx, name: str) -> None:
    ctx.env.cluster.delete_kind("Secret", name, ctx.env.namespace)


def run_project_credentials(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    sec = "j266-sec-%s" % engine
    proj = "j266-proj-%s" % engine
    ag = "j266-agent-%s" % engine
    job = "j266-job-%s" % engine
    val = "j266-secret-token"
    _apply_secret(ctx, sec, {"tok": val, "id": "j266-secret-id"})
    ctx.env.cluster.create_project(
        proj, ctx.env.namespace,
        {"displayName": "J266",
         "credentials": [
             # key + mountPath: the key's value as a file, fileMode 0600.
             {"name": "tok", "secretRef": {"name": sec, "key": "tok"},
              "mountPath": "/etc/j266/tok.txt", "fileMode": 384},
             # key + env: the key's value as an environment variable.
             {"name": "envcred", "secretRef": {"name": sec, "key": "tok"},
              "env": "MY_ENV"},
             # no key + mountPath: the whole Secret as a directory.
             {"name": "dircred", "secretRef": {"name": sec},
              "mountPath": "/etc/j266/creds"},
         ]})
    try:
        ctx.env.cluster.create_agent(
            ag, ctx.env.namespace,
            {"engine": engine, "workspaceDir": "/workspace",
             "projects": [{"name": proj}]})
        spec = {
            "agentRef": {"name": ag}, "project": proj,
            "model": "mock-model-a",
            "description":
                "RUN: cat /etc/j266/tok.txt > .c1; "
                "echo $MY_ENV > .c2; "
                "cat /etc/j266/creds/tok > .c3; "
                "stat -c %a /etc/j266/tok.txt > .cmode; "
                "echo ok > .done",
        }
        j = ctx.env.cluster.create_job(job, ctx.env.namespace, spec,
                                       "noop", engine,
                                       "run the project credentials",
                                       max_runtime=30, wait_terminal=True)
        pfs = ctx.env.pod_fs(j)
        ctx.prove("podfs", "credentials[].secretRef.key + mountPath file",
                  pfs.read(".c1").strip(), val,
                  "the secret key is a file at the credential mountPath")
        ctx.prove("podfs", "credentials[].env",
                  pfs.read(".c2").strip(), val,
                  "the secret key is exposed as the named environment variable")
        ctx.prove("podfs", "credentials[] without key -> directory of files",
                  pfs.read(".c3").strip(), val,
                  "the whole Secret is a directory, one file per key")
        ctx.prove("podfs", "credentials[].fileMode",
                  pfs.read(".cmode").strip(), "600",
                  "the mounted file carries the requested fileMode")
    finally:
        _del_secret(ctx, sec)


CASES = [
    CaseSpec(
        case_id="J266-01",
        title="A project credential reaches the job as a file, an env var, and a directory",
        journey="J266",
        description=(
            "A Project's spec.credentials entries (a file credential with a "
            "fileMode, an env credential, and a whole-Secret directory "
            "credential) are taken on by a run of an attached Agent and read "
            "from the job worktree to prove the effect of each entry."),
        run=run_project_credentials,
    ),
]
