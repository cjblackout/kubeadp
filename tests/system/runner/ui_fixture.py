#!/usr/bin/env python3
"""Produce the real-mode J1 fixture manifest (j1.json) for tests/system/ui."""

from __future__ import annotations

import argparse
import json
import os
import sys
import time
from pathlib import Path
from typing import Any, Dict, List, Optional

_HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(_HERE))
sys.path.insert(0, str(_HERE.parent / "mocks"))

import gitea
import rest as rest_mod
import truth


DEFAULT_NAMESPACE = "kubeadp-ui-test"
DEFAULT_AGENT = "j1-agent"
DEFAULT_JOB = "j1-job"
DEFAULT_DESCRIPTION = "scenario:j1_edit"
DEFAULT_WORKDIR = "/workspace"


# Four agents have to fit into the storage quota of a test cluster.
SMALL_VOLUMES = {"sessions": {"size": "1Gi"}, "workspace": {"size": "2Gi"}}


class _FixtureClient(rest_mod.RestClient):
    """The client that builds the fixture. It proves nothing about the product,
    so a read survives a dropped connection (the port-forward of the runner)."""

    def get_json(self, *args, **kwargs):
        for _ in range(3):
            try:
                return super().get_json(*args, **kwargs)
            except rest_mod.RestError:
                time.sleep(3)
        return super().get_json(*args, **kwargs)


def _rest_client() -> rest_mod.RestClient:
    base = os.environ.get("KUBEADP_API_BASE", "").strip()
    if not base:
        raise SystemExit("KUBEADP_API_BASE is required")
    token = os.environ.get("KUBEADP_API_TOKEN", "").strip()
    return _FixtureClient(base, token)


def _read_worktree_files(
    cluster: truth.Cluster,
    pod: str,
    namespace: str,
    workdir: str,
    rel_paths: List[str],
) -> List[Dict[str, str]]:
    out: List[Dict[str, str]] = []
    for rel in rel_paths:
        target = f"{workdir.rstrip('/')}/{rel.lstrip('/')}"
        content = cluster.exec_in_pod(pod, namespace, ["cat", target])
        out.append({"path": rel, "content": content})
    return out


def _ensure_agent(
    cluster: truth.Cluster,
    namespace: str,
    agent_name: str,
    workdir: str,
) -> None:
    existing = cluster.get("Agent", agent_name, namespace)
    if existing is None:
        gitea_url, creds = gitea.ensure_gitea()
        repo_url = f"{gitea_url}/{creds[0]}/j1-proj.git" if creds else f"{gitea_url}/j1-proj.git"
        imgs = truth.agent_image()
        cluster.create_project("j1-proj", namespace, {
            "displayName": "J1",
            "contexts": [{"name": "j1-proj", "type": "Git", "mountPath": "j1-proj",
                          "git": {"repository": repo_url}}],
        })
        spec: Dict[str, Any] = {
            "engine": "antigravity",
            "workspaceDir": workdir,
            "projects": [{"name": "j1-proj"}],
            "persistence": SMALL_VOLUMES,
            "quota": {
                "provider": {
                    "enforcement": "Audit",
                    "budgets": {"fiveHour": {"tokens": 100000}},
                }
            },
            **imgs,
        }
        cluster.create_agent(agent_name, namespace, spec)
    cluster.wait_agent_ready(agent_name, namespace)


def _ensure_orchestrator_and_sessions(
    cluster: truth.Cluster,
    namespace: str,
    workdir: str,
    orch_name: str = "j1-orchestrator",
) -> None:
    if cluster.get("Agent", orch_name, namespace) is None:
        imgs = truth.agent_image()
        cluster.create_agent(
            orch_name,
            namespace,
            {
                "engine": "antigravity",
                "hosts": ["sessions"],
                "workspaceDir": workdir,
                "persistence": SMALL_VOLUMES,
                **imgs,
            },
        )
    cluster.wait_agent_ready(orch_name, namespace)
    for sname in ("s1-debug", "s2-cleanup"):
        if cluster.get("AgentSession", sname, namespace) is None:
            cluster.apply(
                {
                    "apiVersion": "kubeadp.io/v1alpha1",
                    "kind": "AgentSession",
                    "metadata": {"name": sname, "namespace": namespace},
                    "spec": {"agentRef": {"name": orch_name}, "project": "mock-project",
                             "model": "mock-model-a", "acceptTerms": True},
                }
            )


def _ensure_conditions_agent(
    cluster: truth.Cluster,
    namespace: str,
    workdir: str,
    cond_name: str = "j1-conditions-agent",
) -> None:
    if cluster.get("Agent", cond_name, namespace) is None:
        imgs = truth.agent_image()
        cluster.create_agent(
            cond_name,
            namespace,
            {
                "engine": "antigravity",
                "hosts": ["sessions"],
                "workspaceDir": workdir,
                "persistence": SMALL_VOLUMES,
                "sessions": {
                    "instructions": {"global": {"name": "missing-instructions-cm", "key": "global.md", "optional": True}}
                },
                "podSpec": {
                    "extraVolumes": [{"name": "tmp-hidden", "emptyDir": {}}],
                    "extraVolumeMounts": [{"name": "tmp-hidden", "mountPath": "/tmp/hidden"}],
                },
                **imgs,
            },
        )
    cluster.wait_agent_ready(cond_name, namespace)


def _ensure_auth_agent(
    cluster: truth.Cluster,
    namespace: str,
    workdir: str,
    auth_name: str = "j1-auth-agent",
) -> None:
    if cluster.get("Agent", auth_name, namespace) is None:
        imgs = truth.agent_image()
        cluster.create_agent(
            auth_name,
            namespace,
            {
                "engine": "claude-code",
                "workspaceDir": workdir,
                "persistence": SMALL_VOLUMES,
                **imgs,
            },
        )
    cluster.wait_agent_ready(auth_name, namespace)


def _ensure_j1_job(
    cluster: truth.Cluster,
    namespace: str,
    agent_name: str,
    job_name: str,
    description: str,
    restore: bool = False,
) -> Dict[str, Any]:
    if restore:
        cluster.delete_job(job_name, namespace)
    else:
        existing = cluster.get("Job", job_name, namespace)
        if existing is not None:
            phase = (existing.get("status") or {}).get("phase")
            wstatus = ((existing.get("status") or {}).get("worker") or {}).get("status")
            if phase == "Completed" and wstatus == "done":
                return existing
            cluster.delete_job(job_name, namespace)

    spec = {
        "agentRef": {"name": agent_name},
        "project": "j1-proj",
        "model": "mock-model-a",
        "description": description,
    }
    return cluster.create_job(
        name=job_name,
        namespace=namespace,
        spec=spec,
        scenario="j1_edit",
        engine="antigravity",
        prompt=description,
    )


def _ensure_empty_todo_job(
    cluster: truth.Cluster,
    namespace: str,
    agent_name: str,
    job_name: str = "j2-empty-todo",
    description: str = "scenario:j6_todo_empty",
) -> Dict[str, Any]:
    existing = cluster.get("Job", job_name, namespace)
    if existing is not None:
        phase = (existing.get("status") or {}).get("phase")
        if phase == "Completed":
            return existing
        cluster.delete_job(job_name, namespace)
    return cluster.create_job(
        name=job_name,
        namespace=namespace,
        spec={"agentRef": {"name": agent_name}, "project": "j1-proj", "model": "mock-model-a",
              "description": description},
        scenario="j6_todo_empty",
        engine="antigravity",
        prompt=description,
    )


def _collect_fixture(
    cluster: truth.Cluster,
    client: rest_mod.RestClient,
    namespace: str,
    agent_name: str,
    job_name: str,
    description: str,
    workdir: str,
) -> Dict[str, Any]:
    job_cr = cluster.get("Job", job_name, namespace)
    if job_cr is None:
        raise RuntimeError(f"Job {namespace}/{job_name} not found after creation")

    status = job_cr.get("status") or {}
    worker_cr = status.get("worker") or {}
    pod_name, _ = cluster.agent_server_pod(agent_name, namespace)

    _, job_api = client.get_json(f"/api/v1/namespaces/{namespace}/jobs/{job_name}")
    job_api = job_api if isinstance(job_api, dict) else {}
    worker_api = job_api.get("worker") or {}

    _, diff_text = client.get_text(f"/api/v1/namespaces/{namespace}/jobs/{job_name}/diff")

    _, todos_api = client.get_json(f"/api/v1/namespaces/{namespace}/jobs/{job_name}/todo")
    todos_list = todos_api if isinstance(todos_api, list) else (todos_api or {}).get("todos", [])

    _, raw_log_text = client.get_text(f"/api/v1/namespaces/{namespace}/jobs/{job_name}/logs?follow=false")
    log_lines = []
    for raw_line in raw_log_text.splitlines():
        if not raw_line or raw_line.startswith(("event:", "id:", "retry:", ":")):
            continue
        if raw_line.startswith("data: "):
            try:
                ev = json.loads(raw_line[6:])
                if isinstance(ev, dict):
                    if ev.get("type") == "log":
                        if "content" in ev:
                            log_lines.append(str(ev["content"]).rstrip("\n"))
                        elif "line" in ev:
                            log_lines.append(str(ev["line"]))
                    elif "text" in ev:
                        log_lines.append(str(ev["text"]).rstrip("\n"))
                    continue
            except Exception:
                pass
            log_lines.append(raw_line[6:])
            continue
        log_lines.append(raw_line)
    log_text = "\n".join(log_lines)

    _, projects_api = client.get_json(
        f"/api/v1/namespaces/{namespace}/agents/{agent_name}/worker/projects"
    )
    projects_list = (
        projects_api
        if isinstance(projects_api, list)
        else (projects_api or {}).get("projects", [])
    )

    _, quota_api = client.get_json(
        f"/api/v1/namespaces/{namespace}/agents/{agent_name}/worker/quota"
    )
    quota_api = quota_api if isinstance(quota_api, dict) else {}

    _, models_api = client.get_json(
        f"/api/v1/namespaces/{namespace}/agents/{agent_name}/worker/models"
    )
    models_list = (
        models_api
        if isinstance(models_api, list)
        else (models_api or {}).get("models", [])
    )

    _, agent_api = client.get_json(f"/api/v1/namespaces/{namespace}/agents/{agent_name}")
    agent_api = agent_api if isinstance(agent_api, dict) else {}
    worker_disk = (agent_api.get("workerStatus") or {}).get("disk") or {}
    if not worker_disk or "totalBytes" not in worker_disk:
        worker_disk = cluster.default_disk()

    _, quota_api = client.get_json(
        f"/api/v1/namespaces/{namespace}/agents/{agent_name}/quota"
    )
    quota_api = quota_api if isinstance(quota_api, dict) else {}
    _, quota_refresh_api = client.post_json(
        f"/api/v1/namespaces/{namespace}/agents/{agent_name}/quota/refresh", {}
    )
    quota_refresh_api = quota_refresh_api if isinstance(quota_refresh_api, dict) else quota_api

    _, auth_status = client.get_json(
        f"/api/v1/namespaces/{namespace}/agents/j1-auth-agent/worker/auth/status"
    )
    auth_status = auth_status if isinstance(auth_status, dict) else {}

    _, cond_agent_api = client.get_json(
        f"/api/v1/namespaces/{namespace}/agents/j1-conditions-agent"
    )
    cond_agent_api = cond_agent_api if isinstance(cond_agent_api, dict) else {}

    _, sessions_api = client.get_json(f"/api/v1/namespaces/{namespace}/agentsessions")
    all_sessions = (
        sessions_api
        if isinstance(sessions_api, list)
        else (sessions_api or {}).get("sessions", [])
    )
    sessions_list = [s for s in all_sessions if s.get("agentName") == "j1-orchestrator"]

    # the worktree lives in the agent's server pod
    server_pod, _ = cluster.agent_server_pod(agent_name, namespace)
    worktree = worker_cr.get("worktree") or ""
    if not worktree:
        # the project (and so the directory) depends on the Agent's repositories: find it by job id
        found = cluster.exec_in_pod(
            server_pod, namespace,
            ["sh", "-c", "ls -d %s/*/jobs/%s 2>/dev/null | head -1"
             % (workdir.rstrip("/"), status.get("jobId") or worker_cr.get("jobId") or "none")],
        ).strip()
        worktree = found or workdir
    try:
        files = _read_worktree_files(cluster, server_pod, namespace, worktree, ["notes/plan.md", "src/main.py"])
    except truth.ClusterError as exc:
        listing = cluster.exec_in_pod(
            server_pod, namespace,
            ["sh", "-c", "ls -la %s %s/*/jobs/* 2>&1 | head -40" % (worktree, workdir.rstrip("/"))])
        raise truth.ClusterError("%s\njobId=%r worker=%r worktree=%r\nstatus=%r\n%s" % (
            exc, status.get("jobId"), worker_cr, worktree, status, listing))

    worker_obj: Dict[str, Any] = {
        "status": worker_cr.get("status") or worker_api.get("status") or "done",
        "engine": worker_cr.get("engine") or worker_api.get("engine") or "antigravity",
        "model": worker_cr.get("model") or worker_api.get("model") or "",
        "branch": worker_cr.get("branch") or worker_api.get("branch") or "",
        "commit": worker_cr.get("commit") or worker_api.get("commit") or "",
        "usage": worker_cr.get("usage") or worker_api.get("usage") or {},
        "cost": worker_cr.get("cost") if worker_cr.get("cost") is not None else worker_api.get("cost", 0),
        "result": status.get("result") or worker_cr.get("result") or worker_api.get("result") or "",
        "commits": worker_cr.get("commits") or worker_api.get("commits") or [],
    }

    diff_stat = dict(worker_api.get("diff") or {})
    if "additions" not in diff_stat or "deletions" not in diff_stat:
        adds = 0
        dels = 0
        for dline in diff_text.splitlines():
            if dline.startswith("+") and not dline.startswith("+++"):
                adds += 1
            elif dline.startswith("-") and not dline.startswith("---"):
                dels += 1
        diff_stat.setdefault("additions", adds)
        diff_stat.setdefault("deletions", dels)

    return {
        "schema": "kubeadp-j1-fixture/v1",
        "namespace": namespace,
        "agent": {
            "name": agent_name,
            "engine": worker_obj["engine"],
            "model": worker_obj["model"],
        },
        "job": {
            "name": job_name,
            "description": description,
        },
        "phase": status.get("phase") or job_api.get("phase") or "Completed",
        "worker": worker_obj,
        "files": files,
        "diff": {
            "stat": diff_stat,
            "text": diff_text,
        },
        "todos": todos_list,
        "log": log_text,
        "projects": projects_list,
        "models": models_list,
        "orchestratorAgent": "j1-orchestrator",
        "sessions": sessions_list,
        "authAgent": "j1-auth-agent",
        "auth": {
            "engine": "claude-code",
            "authenticated": bool(auth_status.get("authenticated", False)),
            "oauth_url": "https://oauth.example.com/claude/login?code=MOCK-CLAUDE-1",
        },
        "terminalPanel": {
            "errorText": "Session is not running",
            "clipped": False,
        },
        "workspace": {
            "name": "workspace",
            "path": workdir,
        },
        "fileScope": {
            "foreignPrefix": "projects/j1/proj-beta",
        },
        "workerDisk": worker_disk,
        "agentQuota": quota_api,
        "quotaRefresh": quota_refresh_api,
        "emptyChecklistJob": {
            "name": "j2-empty-todo",
            "description": "job with no to-do list",
        },
        "conditionsAgent": "j1-conditions-agent",
        "conditions": cond_agent_api.get("conditions") or [],
        "sessionsRedirect": {"expandsSession": True},
        "sessionCollapse": {"collapseOthers": True},
        "agentQuota": quota_api,
        "quotaRefresh": quota_api,
    }


def main(argv: Optional[List[str]] = None) -> int:
    parser = argparse.ArgumentParser(description="Produce or restore the J1 UI fixture.")
    parser.add_argument("--namespace", default=os.environ.get("TEST_NAMESPACE", DEFAULT_NAMESPACE))
    parser.add_argument("--agent", default=os.environ.get("J1_AGENT_NAME", DEFAULT_AGENT))
    parser.add_argument("--job", default=os.environ.get("J1_JOB_NAME", DEFAULT_JOB))
    parser.add_argument("--description", default=os.environ.get("J1_JOB_DESCRIPTION", DEFAULT_DESCRIPTION))
    parser.add_argument("--workdir", default=os.environ.get("J1_WORKTREE", DEFAULT_WORKDIR))
    parser.add_argument("--output", default=os.environ.get("FIXTURE_FILE", "/tmp/j1.json"))
    parser.add_argument("--restore", action="store_true", help="Re-establish the canonical J1 job state.")
    parser.add_argument("--teardown", action="store_true", help="Tear down the test namespace.")
    args = parser.parse_args(argv)

    cluster = truth.Cluster()
    if args.teardown:
        cluster.teardown(args.namespace)
        return 0

    cluster.claim_namespace(args.namespace)
    _ensure_agent(cluster, args.namespace, args.agent, args.workdir)
    _ensure_j1_job(
        cluster,
        args.namespace,
        args.agent,
        args.job,
        args.description,
        restore=args.restore,
    )
    _ensure_empty_todo_job(cluster, args.namespace, args.agent)
    _ensure_orchestrator_and_sessions(cluster, args.namespace, args.workdir)
    _ensure_conditions_agent(cluster, args.namespace, args.workdir)
    _ensure_auth_agent(cluster, args.namespace, args.workdir)

    client = _rest_client()
    manifest = _collect_fixture(
        cluster,
        client,
        args.namespace,
        args.agent,
        args.job,
        args.description,
        args.workdir,
    )

    out_path = Path(args.output)
    out_path.parent.mkdir(parents=True, exist_ok=True)
    out_path.write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
    print(f"wrote {out_path}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
