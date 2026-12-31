"""Fake helpers for J70 (CronJob jobTemplate metadata, spec.access, spec.actionRequests).

Simulates the controller behaviors that runner/fake_j8.py omits:
- internal/controller/cronjob_controller.go:476-520 (createJob):
  copies jobTemplate.metadata.labels (kubeadp.io/cronjob always wins),
  copies jobTemplate.metadata.annotations, and deep-copies jobTemplate.spec
  onto the created child Job.
- internal/controller/access.go:383-530, 694-760 (reconcileAccess, reconcileRule):
  creates the owned ServiceAccount (kubeadp-job-<name>), RoleBinding /
  ClusterRoleBinding for spec.access.roles, Role+RoleBinding /
  ClusterRole+ClusterRoleBinding for spec.access.rules, and records
  job.status.access.
- internal/controller/job_actions.go:76-170, 484-538 (executeWorkerAction):
  records each pending spec.actionRequests entry (id, type, by, result/error)
  in job.status.actions and job.status.worker.lastAction, and records the
  exact forwarded worker payload in ACTION_CALLS.
- internal/controller/job_direct_submit.go:160-215, 355-366:
  forwards addDirs, compaction.beforeRetry, contexts, and agentRef.name in
  the StartRequest (recorded in SUBMITTED); refuses contexts when the Agent
  does not advertise the job.contexts feature.
"""

from __future__ import annotations

import copy
import hashlib
import json
import re
from typing import Any, Dict, List, Optional, Tuple

CRON_LABEL = "kubeadp.io/cronjob"
JOB_SA_PREFIX = "kubeadp-job-"
ACCESS_ROLE_BINDING_PREFIX = "kubeadp-ar-"
ACCESS_RULE_BINDING_PREFIX = "kubeadp-al-"
ACCESS_RULES_PREFIX = "kubeadp-ao-"
ACCESS_MANAGED_LABEL = "app.kubernetes.io/managed-by"
ACCESS_MANAGED_VALUE = "kubeadp-operator"
ACCESS_OWNER_KIND_LABEL = "kubeadp.io/access-owner-kind"
ACCESS_OWNER_NS_LABEL = "kubeadp.io/access-owner-namespace"
ACCESS_OWNER_NAME_LABEL = "kubeadp.io/access-owner-name"
ACCESS_OWNER_UID_LABEL = "kubeadp.io/access-owner-uid"

_TRIGGER_RE = re.compile(r"^/api/v1/namespaces/[^/]+/cronjobs/([^/]+)/trigger$")

# Recorded controller->worker payloads for offline assertions (keyed by child job name).
SUBMITTED: Dict[str, Dict[str, Any]] = {}
ACTION_CALLS: Dict[Tuple[str, str], Dict[str, Any]] = {}


def _short_hash(s: str) -> str:
    return hashlib.sha256(s.encode("utf-8")).hexdigest()[:8]


def _bounded_access_name(prefix: str, owner: Dict[str, Any], content_hash: str) -> str:
    # Mirrors internal/controller/access.go:317-337 (boundedAccessName).
    meta = owner.get("metadata") or {}
    kind = (owner.get("kind") or "job").lower()
    ns = meta.get("namespace") or ""
    name = meta.get("name") or ""
    owner_hash = _short_hash(kind + "\x00" + ns + "\x00" + name)
    suffix = "-" + owner_hash + "-" + content_hash
    max_stem = 63 - len(prefix) - len(suffix)
    stem = (kind + "-" + name).strip("-")
    if len(stem) > max_stem:
        stem = stem[:max_stem].rstrip("-") if max_stem > 0 else ""
    if not stem:
        return prefix + suffix.lstrip("-")
    return prefix + stem + suffix


def _owner_labels(owner: Dict[str, Any]) -> Dict[str, str]:
    # Mirrors internal/controller/access.go:234-240 (accessOwnerLabels).
    meta = owner.get("metadata") or {}
    return {
        ACCESS_MANAGED_LABEL: ACCESS_MANAGED_VALUE,
        ACCESS_OWNER_KIND_LABEL: (owner.get("kind") or "job").lower(),
        ACCESS_OWNER_UID_LABEL: str(meta.get("uid") or ""),
    }


def _owner_annotations(owner: Dict[str, Any]) -> Dict[str, str]:
    # Mirrors internal/controller/access.go:244-249 (accessOwnerAnnotations).
    meta = owner.get("metadata") or {}
    return {
        ACCESS_OWNER_NS_LABEL: meta.get("namespace") or "",
        ACCESS_OWNER_NAME_LABEL: meta.get("name") or "",
    }


def _job_sa_name(job_name: str) -> str:
    # Mirrors internal/a2a/names.go:20-22 (JobSAName).
    full = JOB_SA_PREFIX + job_name
    return full if len(full) <= 63 else full[:54].rstrip("-") + "-" + _short_hash(full)


def _reconcile_access(cluster: Any, owner: Dict[str, Any]) -> None:
    """Materialize job.spec.access into RBAC objects and status.access."""
    meta = owner.get("metadata") or {}
    owner_ns = meta.get("namespace") or ""
    job_name = meta.get("name") or ""
    access = (owner.get("spec") or {}).get("access")
    if not isinstance(access, dict):
        return
    roles = access.get("roles") or []
    rules = access.get("rules") or []
    if not roles and not rules:
        return

    sa_name = _job_sa_name(job_name)
    labels = _owner_labels(owner)
    annotations = _owner_annotations(owner)

    # internal/controller/access.go:391-395: owned ServiceAccount.
    cluster.apply({
        "apiVersion": "v1",
        "kind": "ServiceAccount",
        "metadata": {
            "name": sa_name,
            "namespace": owner_ns,
            "labels": dict(labels),
            "annotations": dict(annotations),
        },
    })

    subject = {"kind": "ServiceAccount", "name": sa_name, "namespace": owner_ns}
    bindings: List[Dict[str, Any]] = []

    # internal/controller/access.go:400-462: spec.access.roles.
    for role in roles:
        kind = role.get("kind") or "Role"
        rname = role.get("name") or ""
        rns = role.get("namespace") or ""
        target_ns = rns if rns else (owner_ns if kind == "Role" else "")
        h = _short_hash(json.dumps({"kind": kind, "name": rname, "namespace": rns}, sort_keys=True))
        binding_name = _bounded_access_name(ACCESS_ROLE_BINDING_PREFIX, owner, h)
        role_ref = {
            "apiGroup": "rbac.authorization.k8s.io",
            "kind": kind,
            "name": rname,
        }
        if kind == "Role" or rns != "":
            cluster.apply({
                "apiVersion": "rbac.authorization.k8s.io/v1",
                "kind": "RoleBinding",
                "metadata": {
                    "name": binding_name,
                    "namespace": target_ns,
                    "labels": dict(labels),
                    "annotations": dict(annotations),
                },
                "roleRef": role_ref,
                "subjects": [dict(subject)],
            })
        else:
            cluster.apply({
                "apiVersion": "rbac.authorization.k8s.io/v1",
                "kind": "ClusterRoleBinding",
                "metadata": {
                    "name": binding_name,
                    "namespace": "",
                    "labels": dict(labels),
                    "annotations": dict(annotations),
                },
                "roleRef": role_ref,
                "subjects": [dict(subject)],
            })
        binding: Dict[str, Any] = {
            "kind": kind,
            "name": rname,
            "state": "granted",
        }
        if target_ns:
            binding["namespace"] = target_ns
        bindings.append(binding)

    # internal/controller/access.go:464-500, 694-755: spec.access.rules.
    for rule in rules:
        rns = rule.get("namespace") or ""
        pol_rule: Dict[str, Any] = {
            "apiGroups": list(rule.get("apiGroups") or []),
            "resources": list(rule.get("resources") or []),
            "verbs": list(rule.get("verbs") or []),
        }
        if rule.get("resourceNames"):
            pol_rule["resourceNames"] = list(rule["resourceNames"])
        h = _short_hash(json.dumps({"namespace": rns, "rule": pol_rule}, sort_keys=True))
        role_name = _bounded_access_name(ACCESS_RULES_PREFIX, owner, h)
        binding_name = _bounded_access_name(ACCESS_RULE_BINDING_PREFIX, owner, h)
        if rns != "":
            cluster.apply({
                "apiVersion": "rbac.authorization.k8s.io/v1",
                "kind": "Role",
                "metadata": {
                    "name": role_name,
                    "namespace": rns,
                    "labels": dict(labels),
                    "annotations": dict(annotations),
                },
                "rules": [pol_rule],
            })
            cluster.apply({
                "apiVersion": "rbac.authorization.k8s.io/v1",
                "kind": "RoleBinding",
                "metadata": {
                    "name": binding_name,
                    "namespace": rns,
                    "labels": dict(labels),
                    "annotations": dict(annotations),
                },
                "roleRef": {
                    "apiGroup": "rbac.authorization.k8s.io",
                    "kind": "Role",
                    "name": role_name,
                },
                "subjects": [dict(subject)],
            })
            bindings.append({
                "kind": "Role",
                "name": role_name,
                "namespace": rns,
                "state": "granted",
            })
        else:
            cluster.apply({
                "apiVersion": "rbac.authorization.k8s.io/v1",
                "kind": "ClusterRole",
                "metadata": {
                    "name": role_name,
                    "namespace": "",
                    "labels": dict(labels),
                    "annotations": dict(annotations),
                },
                "rules": [pol_rule],
            })
            cluster.apply({
                "apiVersion": "rbac.authorization.k8s.io/v1",
                "kind": "ClusterRoleBinding",
                "metadata": {
                    "name": binding_name,
                    "namespace": "",
                    "labels": dict(labels),
                    "annotations": dict(annotations),
                },
                "roleRef": {
                    "apiGroup": "rbac.authorization.k8s.io",
                    "kind": "ClusterRole",
                    "name": role_name,
                },
                "subjects": [dict(subject)],
            })
            bindings.append({
                "kind": "ClusterRole",
                "name": role_name,
                "state": "granted",
            })

    owner.setdefault("status", {})["access"] = {
        "serviceAccountName": sa_name,
        "bindings": bindings,
    }


def _resolve_job_contexts(cluster: Any, owner: Dict[str, Any], ns: str,
                          start_req: Dict[str, Any]) -> Optional[str]:
    """Mirror internal/controller/job_contexts.go:151-230 (addJobContext).

    Returns an error message when context resolution fails (ContextError),
    else populates start_req['contextFiles'], start_req['contextRepositories'],
    and start_req['contextPrompt'].
    """
    spec = owner.get("spec") or {}
    items = spec.get("contexts") or []
    if not items:
        return None
    files: List[Dict[str, Any]] = []
    repos: List[Dict[str, Any]] = []
    used_paths: Dict[str, str] = {}
    prompt = ""
    for i, item in enumerate(items):
        itype = item.get("type") or ""
        name = item.get("name") or ("context-%d" % (i + 1))
        raw_mp = item.get("mountPath") or ""
        if raw_mp and itype != "Runtime":
            # internal/controller/job_contexts.go:234-243 (worktreePath)
            parts = [p for p in raw_mp.split("/") if p and p != "."]
            if raw_mp.startswith("/") or ".." in parts or (parts and parts[0] == ".git"):
                return "context %r: mountPath %r is not a path below the worktree of the job" % (name, raw_mp)
            target = "/".join(parts)
            if target in used_paths:
                # internal/controller/job_contexts.go:70-76
                return "contexts %r and %r have the same path %r" % (used_paths[target], name, target)
            used_paths[target] = name
        else:
            target = ""

        if itype == "Git" and isinstance(item.get("git"), dict):
            git = item["git"]
            repo_url = git.get("repository") or ""
            if not target:
                return "context %r: a Git context needs a mountPath" % name
            if not repo_url.startswith("https://"):
                return "context %r: repository %r is not an https URL" % (name, repo_url)
            sref = git.get("secretRef")
            if isinstance(sref, dict) and sref.get("name"):
                # job_contexts.go:171-173: refuse secretRef unless Agent's Project shares the repo host+secret.
                agent_name = ((spec.get("agentRef") or {}).get("name") or "")
                agent = cluster.get("agent", agent_name, ns) or {}
                proj_ctxs: List[Dict[str, Any]] = []
                for pref in ((agent.get("spec") or {}).get("projects") or []):
                    pname = pref.get("name") if isinstance(pref, dict) else ""
                    if pname:
                        proj = cluster.get("project", pname, ns) or {}
                        proj_ctxs.extend(((proj.get("spec") or {}).get("contexts") or []))
                host = repo_url.split("://", 1)[1].split("/", 1)[0]
                allowed = any(
                    (c.get("type") == "Git"
                     and isinstance(c.get("git"), dict)
                     and (c["git"].get("repository") or "").startswith("https://" + host)
                     and ((c["git"].get("secretRef") or {}).get("name") == sref["name"]))
                    for c in proj_ctxs
                )
                if not allowed:
                    return (
                        "context %r: the Agent has no Git repository on this host with Secret %r; "
                        "a job uses only credentials of its Agent" % (name, sref["name"])
                    )
            entry: Dict[str, Any] = {
                "path": target,
                "url": repo_url,
                "authenticate": bool(isinstance(sref, dict) and sref.get("name")),
            }
            if git.get("ref"):
                entry["git_ref"] = git["ref"]
            if git.get("path"):
                entry["subpath"] = git["path"]
            if git.get("recurseSubmodules"):
                entry["submodules"] = True
            # Note: git.depth and git.sync are NOT copied (job_contexts.go:174-177).
            repos.append(entry)
            continue

        if itype == "ConfigMap" and isinstance(item.get("configMap"), dict):
            ref = item["configMap"]
            cm_name = ref.get("name") or ""
            cm_key = ref.get("key") or ""
            optional = bool(ref.get("optional"))
            cm = cluster.get("configmap", cm_name, ns)
            if cm is None:
                if optional:
                    continue
                return "context %r: ConfigMap %r not found" % (name, cm_name)
            data = cm.get("data") or {}
            if not cm_key and target:
                for k in sorted(data.keys()):
                    f_entry: Dict[str, Any] = {"path": target + "/" + k, "content": data[k]}
                    if item.get("fileMode") is not None:
                        f_entry["mode"] = item["fileMode"]
                    files.append(f_entry)
                continue
            if cm_key not in data:
                if optional:
                    continue
                return "context %r: key %r not found in ConfigMap %r" % (name, cm_key, cm_name)
            content = data[cm_key]
            if target:
                f_entry = {"path": target, "content": content}
                if item.get("fileMode") is not None:
                    f_entry["mode"] = item["fileMode"]
                files.append(f_entry)
            else:
                prompt = (prompt + "\n\n<context name=%r type=%r>\n%s\n</context>" % (name, itype, content)).strip()
            continue

        if itype == "URL" and isinstance(item.get("url"), dict):
            # job_contexts.go:180-195, 258-291 (contextURLHeaders)
            u = item["url"]
            url_target = target if target else (".kubeadp/contexts/" + name)
            headers: Dict[str, str] = {}
            sref = u.get("secretRef")
            has_sref = isinstance(sref, dict) and bool(sref.get("name"))
            for k, v in (u.get("headers") or {}).items():
                if not has_sref or k.lower() != "authorization":
                    headers[k] = v
            if has_sref:
                sname = sref["name"]
                agent_name = ((spec.get("agentRef") or {}).get("name") or "")
                agent = cluster.get("agent", agent_name, ns) or {}
                agent_creds = ((agent.get("spec") or {}).get("credentials") or [])
                if not any(((c.get("secretRef") or {}).get("name") == sname) for c in agent_creds):
                    return (
                        "context %r: the Agent has no credential from Secret %r; "
                        "a job uses only credentials of its Agent" % (name, sname)
                    )
                sec = cluster.get("secret", sname, ns)
                if sec is None:
                    return "context %r: Secret %r not found" % (name, sname)
                sdata = sec.get("data") or {}
                tok = str(sdata.get("token") or "").strip()
                user = str(sdata.get("username") or "").strip()
                pw = str(sdata.get("password") or "").strip()
                if tok:
                    headers["Authorization"] = "Bearer " + tok
                elif user and pw:
                    import base64
                    headers["Authorization"] = "Basic " + base64.b64encode((user + ":" + pw).encode("utf-8")).decode("ascii")
                else:
                    return "context %r: the Secret %r has neither token nor username and password" % (name, sname)
            u_entry: Dict[str, Any] = {
                "path": url_target,
                "url": u.get("source") or "",
                "headers": headers,
            }
            if item.get("fileMode") is not None:
                u_entry["mode"] = item["fileMode"]
            if u.get("insecureSkipTLSVerify"):
                u_entry["insecure"] = True
            if u.get("timeout") is not None:
                u_entry["timeout_seconds"] = u["timeout"]
            start_req.setdefault("contextURLs", []).append(u_entry)
            continue

        if itype == "Runtime":
            # context_processor.go:186-187 + job_contexts.go:222-226
            content = "RuntimeSystemPrompt"
            prompt = (prompt + "\n\n<context name=%r type=%r>\n%s\n</context>" % (name, itype, content)).strip()
            continue

        if itype == "Text":
            content = item.get("text") or ""
            if target:
                f_entry = {"path": target, "content": content}
                if item.get("fileMode") is not None:
                    f_entry["mode"] = item["fileMode"]
                files.append(f_entry)
            elif content:
                prompt = (prompt + "\n\n<context name=%r type=%r>\n%s\n</context>" % (name, itype, content)).strip()
            continue

        # job_contexts.go:228-230: Skill and any other unsupported context type.
        return "context %r: a %s context is not possible on a job, or its settings are missing" % (name, itype)

    if files:
        start_req["contextFiles"] = files
    if repos:
        start_req["contextRepositories"] = repos
    if prompt:
        start_req["contextPrompt"] = prompt
    return None


def _resolve_run_creds(cluster: Any, owner: Dict[str, Any], ns: str,
                       start_req: Dict[str, Any]) -> None:
    """Mirror internal/controller/run_creds.go:310-340 for job.spec.credentials."""
    creds = (owner.get("spec") or {}).get("credentials") or []
    if not creds:
        return
    resolved: List[Dict[str, Any]] = []
    statuses: List[Dict[str, Any]] = []
    for cred in creds:
        cname = cred.get("name") or ""
        sref = cred.get("secretRef") or {}
        sname = sref.get("name") or ""
        skey = sref.get("key") or ""
        fmode = cred.get("fileMode")
        eff_mode = int(fmode) if fmode is not None and 0 < int(fmode) <= 0o777 else 0o600
        sec = cluster.get("secret", sname, ns) if sname else None
        if sec is None:
            statuses.append({
                "name": cname, "origin": "job", "secretName": sname,
                "state": "missing",
            })
            continue
        sdata = sec.get("data") or {}
        if skey and skey not in sdata:
            statuses.append({
                "name": cname, "origin": "job", "secretName": sname,
                "state": "missing",
            })
            continue
        entry: Dict[str, Any] = {
            "name": cname,
            "file_mode": eff_mode,
            "secret": sname,
        }
        if cred.get("env"):
            entry["env"] = cred["env"]
        if cred.get("mountPath"):
            entry["mount_path"] = cred["mountPath"]
        if skey:
            entry["key"] = skey
            entry["value"] = sdata[skey]
        resolved.append(entry)
        statuses.append({
            "name": cname, "origin": "job", "secretName": sname, "state": "delivered",
        })
    if resolved:
        start_req["credentials"] = resolved
    if statuses:
        owner.setdefault("status", {})["credentials"] = statuses


def _build_start_request(cluster: Any, owner: Dict[str, Any]) -> None:
    """Record direct-submit StartRequest fields (job_direct_submit.go:160-215, 355-366)."""
    meta = owner.get("metadata") or {}
    job_name = meta.get("name") or ""
    ns = meta.get("namespace") or ""
    spec = owner.get("spec") or {}
    agent_ref = spec.get("agentRef") or {}
    agent_name = agent_ref.get("name") if isinstance(agent_ref, dict) else ""
    agent = cluster.get("agent", agent_name, ns) if agent_name else None

    start_req: Dict[str, Any] = {
        "agent": agent_name,
        "project": spec.get("project") or "",
        "model": spec.get("model") or "",
        "prompt": spec.get("description") or "",
    }
    if spec.get("displayName"):
        start_req["displayName"] = spec["displayName"]
    if spec.get("effort"):
        start_req["effort"] = spec["effort"]
    if spec.get("gitRef"):
        start_req["gitRef"] = spec["gitRef"]
    if spec.get("fromWorktree"):
        start_req["fromWorktree"] = spec["fromWorktree"]
    if spec.get("maxRuntime"):
        start_req["maxRuntime"] = spec["maxRuntime"]
    # job_direct_submit.go:175-177, job_contexts.go:27-34
    fp = spec.get("fromPatch")
    if isinstance(fp, dict):
        if fp.get("text"):
            start_req["fromPatchContent"] = fp["text"]
        elif isinstance(fp.get("configMapKeyRef"), dict):
            ref = fp["configMapKeyRef"]
            cm = cluster.get("configmap", ref.get("name") or "", ns)
            if cm is not None and (ref.get("key") or "") in (cm.get("data") or {}):
                start_req["fromPatchContent"] = cm["data"][ref["key"]]
    # job_direct_submit.go:195-205
    hs = spec.get("hindsight")
    if isinstance(hs, dict):
        if hs.get("enabled") is not None:
            start_req["hindsight"] = "on" if hs["enabled"] else "off"
        if hs.get("query"):
            start_req["hindsightQuery"] = hs["query"]
        if hs.get("turnSync") is not None:
            start_req["hindsightTurnSync"] = bool(hs["turnSync"])
    # run_creds.go:455-459 (forwarded on RunCredsPayload)
    if spec.get("grants"):
        start_req["grants"] = copy.deepcopy(spec["grants"])
    if spec.get("instructions"):
        start_req["instructions"] = spec["instructions"]
    if spec.get("mcpServers"):
        start_req["mcpServers"] = copy.deepcopy(spec["mcpServers"])
    if spec.get("addDirs"):
        start_req["addDirs"] = list(spec["addDirs"])
    comp = spec.get("compaction")
    if isinstance(comp, dict) and comp.get("beforeRetry") is not None:
        start_req["compactBeforeRetry"] = bool(comp["beforeRetry"])
    _resolve_run_creds(cluster, owner, ns, start_req)
    if spec.get("contexts"):
        start_req["contexts"] = copy.deepcopy(spec["contexts"])
        features = (((agent or {}).get("status") or {}).get("worker") or {}).get("features") or []
        if agent is not None and features and "job.contexts" not in features:
            # internal/controller/job_direct_submit.go:363-366
            status = owner.setdefault("status", {})
            status["phase"] = "Failed"
            conds = list(status.get("conditions") or [])
            conds.append({
                "type": "Ready",
                "status": "False",
                "reason": "ContextError",
                "message": "the kubeadp-agent of Agent %r does not support contexts of a job yet" % agent_name,
                "lastTransitionTime": "2026-01-01T00:00:01Z",
            })
            status["conditions"] = conds
            SUBMITTED[job_name] = start_req
            return
        ctx_err = _resolve_job_contexts(cluster, owner, ns, start_req)
        if ctx_err:
            status = owner.setdefault("status", {})
            status["phase"] = "Failed"
            conds = list(status.get("conditions") or [])
            conds.append({
                "type": "Ready",
                "status": "False",
                "reason": "ContextError",
                "message": ctx_err,
                "lastTransitionTime": "2026-01-01T00:00:01Z",
            })
            status["conditions"] = conds
            SUBMITTED[job_name] = start_req
            return

    if agent_name and agent is not None:
        # job_project.go:76-112: when the Agent declares projects, check attachment and repo.
        agent_projects = [
            p.get("name") for p in ((agent.get("spec") or {}).get("projects") or [])
            if isinstance(p, dict) and p.get("name")
        ]
        proj_name = spec.get("project") or ""
        repo_name = spec.get("repository") or ""
        if agent_projects and proj_name:
            if proj_name not in agent_projects:
                status = owner.setdefault("status", {})
                status["phase"] = "Failed"
                conds = list(status.get("conditions") or [])
                conds.append({
                    "type": "Ready",
                    "status": "False",
                    "reason": "ProjectNotAttached",
                    "message": "project %r is not attached to agent %r" % (proj_name, agent_name),
                    "lastTransitionTime": "2026-01-01T00:00:01Z",
                })
                status["conditions"] = conds
                SUBMITTED[job_name] = start_req
                return
            proj = cluster.get("project", proj_name, ns)
            if proj is not None:
                repos = [r.get("name") for r in ((proj.get("spec") or {}).get("repos") or [])
                         if isinstance(r, dict) and r.get("name")]
                if repo_name and repo_name not in repos and not (len(repos) == 0 and repo_name == proj_name):
                    status = owner.setdefault("status", {})
                    status["phase"] = "Failed"
                    conds = list(status.get("conditions") or [])
                    conds.append({
                        "type": "Ready",
                        "status": "False",
                        "reason": "RepositoryRequired",
                        "message": "project %r does not have repository %r" % (proj_name, repo_name),
                        "lastTransitionTime": "2026-01-01T00:00:01Z",
                    })
                    status["conditions"] = conds
                    SUBMITTED[job_name] = start_req
                    return
                if not repo_name and len(repos) > 1:
                    status = owner.setdefault("status", {})
                    status["phase"] = "Failed"
                    conds = list(status.get("conditions") or [])
                    conds.append({
                        "type": "Ready",
                        "status": "False",
                        "reason": "RepositoryRequired",
                        "message": "project %r has %d repositories; name one with spec.repository" % (proj_name, len(repos)),
                        "lastTransitionTime": "2026-01-01T00:00:01Z",
                    })
                    status["conditions"] = conds
                    SUBMITTED[job_name] = start_req
                    return
        # run_creds.go:702-706: sandbox=false refuses mountPath credentials.
        has_mount = any(
            bool(c.get("mountPath")) for c in (spec.get("credentials") or [])
            if isinstance(c, dict)
        )
        if spec.get("sandbox") is False and has_mount:
            status = owner.setdefault("status", {})
            status["phase"] = "Failed"
            conds = list(status.get("conditions") or [])
            conds.append({
                "type": "Ready",
                "status": "False",
                "reason": "MountPathUnsupported",
                "message": "this sandbox mode does not support mountPath credentials",
                "lastTransitionTime": "2026-01-01T00:00:01Z",
            })
            status["conditions"] = conds
            SUBMITTED[job_name] = start_req
            return
        owner.setdefault("status", {})["agentRef"] = {"name": agent_name}
        if spec.get("model"):
            owner.setdefault("status", {}).setdefault("worker", {})["model"] = spec["model"]
    SUBMITTED[job_name] = start_req


def _action_payload_and_result(req: Dict[str, Any]) -> Tuple[str, Dict[str, Any]]:
    """Mirror internal/controller/job_actions.go:484-538 (executeWorkerAction)."""
    atype = req.get("type") or ""
    if atype == "retry":
        return "retried", {
            "prompt": req.get("prompt") or "",
            "model": req.get("model") or "",
            "hindsight": req.get("hindsight") or "",
            "hindsightQuery": req.get("hindsightQuery") or "",
            "hindsightTurnSync": req.get("hindsightTurnSync"),
            "compact": req.get("compact"),
        }
    if atype == "revert":
        # job_actions.go:520-524: commit wins; prompt is deprecated fallback.
        commit = req.get("commit") or req.get("prompt") or ""
        return "reverted", {"commit": commit}
    if atype == "commit":
        return "committed", {
            "message": req.get("prompt") or "",
            "only": list(req.get("only") or []),
            "exclude": list(req.get("exclude") or []),
        }
    if atype == "discard":
        return "discarded", {"files": list(req.get("files") or [])}
    if atype == "clean":
        return "cleaned", {
            "force": bool(req.get("force")),
            "purgeLog": bool(req.get("purgeLog")),
        }
    if atype == "message":
        return "delivered", {"prompt": req.get("prompt") or ""}
    return "executed", {}


def _reconcile_action_requests(cluster: Any, owner: Dict[str, Any]) -> None:
    """Record pending spec.actionRequests in status.actions (job_actions.go:76-170)."""
    reqs = (owner.get("spec") or {}).get("actionRequests") or []
    if not reqs:
        return
    status = owner.setdefault("status", {})
    existing_actions = list(status.get("actions") or [])
    executed = {a.get("id") for a in existing_actions if a.get("id")}
    agent_ref = (owner.get("spec") or {}).get("agentRef") or {}
    agent_name = agent_ref.get("name") if isinstance(agent_ref, dict) else ""
    meta = owner.get("metadata") or {}
    job_name = meta.get("name") or ""
    ns = meta.get("namespace") or ""
    agent_missing = bool(agent_name) and cluster.get("agent", agent_name, ns) is None

    changed = False
    for req in reqs:
        rid = req.get("id") or ""
        if not rid or rid in executed:
            continue
        rec: Dict[str, Any] = {
            "id": rid,
            "type": req.get("type") or "",
            "by": req.get("by") or "",
            "time": "2026-01-01T00:00:01Z",
        }
        if agent_missing:
            # internal/controller/job_actions.go:100-112
            rec["error"] = "the referenced Agent no longer exists"
        else:
            result_msg, payload = _action_payload_and_result(req)
            rec["result"] = result_msg
            ACTION_CALLS[(job_name, rid)] = payload
        existing_actions.append(rec)
        worker = status.setdefault("worker", {})
        worker["lastAction"] = dict(rec)
        executed.add(rid)
        changed = True
    if changed:
        status["actions"] = existing_actions


def _materialize_child_from_template(cluster: Any, cron_crd: Dict[str, Any],
                                     job: Dict[str, Any]) -> None:
    """Apply cronjob_controller.go:476-520 onto a newly created child Job."""
    cron_name = (cron_crd.get("metadata") or {}).get("name") or ""
    jt = ((cron_crd.get("spec") or {}).get("jobTemplate") or {})
    jt_meta = jt.get("metadata") or {}
    jt_spec = jt.get("spec") or {}

    # Labels: template labels merged with tracking label (tracking label wins).
    labels = dict(jt_meta.get("labels") or {})
    labels[CRON_LABEL] = cron_name
    job.setdefault("metadata", {})["labels"] = labels

    # Annotations: copied verbatim from template metadata.
    annotations = dict(jt_meta.get("annotations") or {})
    job.setdefault("metadata", {})["annotations"] = annotations

    # Spec: deep copy of jobTemplate.spec (cronjob_controller.go:509).
    if jt_spec:
        job["spec"] = copy.deepcopy(jt_spec)

    _build_start_request(cluster, job)
    _reconcile_access(cluster, job)
    _reconcile_action_requests(cluster, job)
    cluster.apply(job)


def route_cron(rest: Any, method: str, path: str, body: Optional[Any],
               params: Dict[str, str]) -> Tuple[int, Dict[str, str], bytes]:
    """Wrap rest._r_cron so POST .../trigger materializes full jobTemplate."""
    m = _TRIGGER_RE.match(path) if method == "POST" else None
    if not m:
        return rest._r_cron(method, path, body, params)

    name = m.group(1)
    existing_cron = rest.cluster.get("cronjob", name, rest.namespace)
    if existing_cron is not None and "status" not in existing_cron:
        existing_cron["status"] = {"active": 0, "totalExecutions": 0, "conditions": []}
        rest.cluster.apply(existing_cron)
    before = {
        (j.get("metadata") or {}).get("name", "")
        for j in rest.cluster.list_labeled("job", rest.namespace, CRON_LABEL, name)
    }
    code, headers, raw = rest._r_cron(method, path, body, params)
    if code == 200:
        cron_crd = rest.cluster.get("cronjob", name, rest.namespace)
        if cron_crd is not None:
            after = rest.cluster.list_labeled("job", rest.namespace, CRON_LABEL, name)
            for job in after:
                jname = (job.get("metadata") or {}).get("name", "")
                if jname and jname not in before:
                    _materialize_child_from_template(rest.cluster, cron_crd, job)
    return code, headers, raw
