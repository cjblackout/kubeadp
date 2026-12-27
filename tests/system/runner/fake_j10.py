"""Fake RBAC + share-link logic for journey J10 (access control).

The product enforces access with pure Kubernetes RBAC (a SubjectAccessReview
per request, internal/server/authz.go), and the roles a user can hold are the
example ClusterRoles shipped in the chart
(charts/kubeadp/templates/rbac/example-clusterroles.yaml: viewer, operator,
admin). This module mirrors that chart table as data so the fake REST layer can
decide, per (resource, verb, subresource), whether the current role is allowed
to act. The journey drives a request "as" a role by setting FakeREST._role, and
the independent source of truth it asserts against is exactly this table.
"""

from __future__ import annotations

import ipaddress
from typing import List, Tuple

# (resource, verb, subresource) grants, mirroring the three example
# ClusterRoles in charts/kubeadp/templates/rbac/example-clusterroles.yaml.
# subresource "" means the base resource (no subresource).
_VIEWER_READ = [
    "jobs", "cronjobs", "agents", "agenttemplates", "projects",
    "agentsessions", "kubeadpconfigs",
]
_VIEWER_SUBREAD = [
    "jobs/logs", "jobs/session", "jobs/export", "jobs/diff", "jobs/files",
    "jobs/events", "jobs/todo", "jobs/permissions", "agents/share",
    "agents/worker/info", "agents/worker/capabilities", "agents/worker/models",
    "agents/worker/quota", "agents/worker/projects", "agents/worker/jobs",
    "agents/worker/auth", "agents/quota", "agentsessions/logs", "agentsessions/files",
    "agentsessions/terminal",
]
_OPERATOR_JOB_UPDATE = [
    "stop", "retry", "kill", "commit", "discard", "clean", "review", "message",
    "interrupt", "pause", "resume", "compact", "fork", "revert", "unrevert",
    "quota-override",
]


def _role_rules(role: str) -> List[Tuple[str, str, str]]:
    if role == "admin":
        # admin: * on kubeadp.io/*  (everything allowed)
        return [("*", "*", "")]
    rules: List[Tuple[str, str, str]] = []
    if role == "viewer":
        for r in _VIEWER_READ:
            for v in ("get", "list", "watch"):
                rules.append((r, v, ""))
        for r in _VIEWER_SUBREAD:
            rules.append((r, "get", ""))
        rules.append(("agents/teams", "get", ""))
        rules.append(("agents/teams", "list", ""))
        rules.append(("pods", "get", ""))
        rules.append(("pods", "list", ""))
        rules.append(("pods/log", "get", ""))
        rules.append(("pods/log", "list", ""))
    elif role == "operator":
        for r in _VIEWER_READ:
            for v in ("get", "list", "watch"):
                rules.append((r, v, ""))
        for r in ("jobs", "agentsessions"):
            for v in ("create", "update", "patch", "delete"):
                rules.append((r, v, ""))
        for r in _VIEWER_SUBREAD:
            rules.append((r, "get", ""))
        for sub in _OPERATOR_JOB_UPDATE:
            rules.append(("jobs", "update", sub))
        rules.append(("agentsessions", "update", "input"))
        rules.append(("agentsessions", "create", "terminal"))
        rules.append(("agents", "create", "terminal"))
        rules.append(("cronjobs", "create", "trigger"))
        rules.append(("agents", "update", "quota"))
        rules.append(("agents/teams", "get", ""))
        rules.append(("agents/teams", "list", ""))
        rules.append(("pods", "get", ""))
        rules.append(("pods", "list", ""))
        rules.append(("pods/log", "get", ""))
        rules.append(("pods/log", "list", ""))
        rules.append(("pods/exec", "create", ""))
    else:
        # unknown role: no grants
        return []
    return rules


def allowed(role: str, resource: str, verb: str, subresource: str = "") -> bool:
    """Does `role` have (resource, verb, subresource) per the chart table?

    The controller's SAR names the resource with the subresource folded into a
    "resource/subresource" token for subresource routes (e.g. agents/share),
    but a bare subresource (e.g. jobs/stop) is a separate SAR verb=update on
    resource=jobs. We accept either form so the mapping from a REST surface to
    a rule stays in one place (the FakeREST authz gate).
    """
    if role == "admin":
        return True
    sub = subresource or ""
    for r, v, s in _role_rules(role):
        if v != verb:
            continue
        if r == resource and s == sub:
            return True
        # subresource routes surface as "resource/subresource" in the table
        if r == "%s/%s" % (resource, sub) and sub:
            return True
    return False


def ip_allowed(allowed_ips: List[str], ip: str) -> bool:
    """Share IP gate (share_handler.go validateShareIP): empty list allows all,
    otherwise the client IP must fall inside one of the CIDRs / exact IPs."""
    if not allowed_ips:
        return True
    try:
        client = ipaddress.ip_address(ip)
    except ValueError:
        return False
    for entry in allowed_ips:
        try:
            net = ipaddress.ip_network(entry, strict=False)
        except ValueError:
            continue
        if client in net:
            return True
    return False


def parse_duration(text: str):
    """Minimal Go-duration parse for the share expiresIn (e.g. '24h', '1s').
    Returns seconds (float) or None if unparseable / non-positive."""
    if not text:
        return None
    total = 0.0
    units = {"ns": 1e-9, "us": 1e-6, "ms": 1e-3, "s": 1.0, "m": 60.0, "h": 3600.0}
    i = 0
    matched = False
    while i < len(text):
        j = i
        while j < len(text) and (text[j].isdigit() or text[j] == "."):
            j += 1
        if j == i:
            return None
        num = float(text[i:j])
        k = j
        while k < len(text) and text[k].isalpha():
            k += 1
        if k == j:
            # a trailing bare number with no unit is not a Go duration here
            return None
        unit = text[j:k]
        if unit not in units:
            return None
        total += num * units[unit]
        matched = True
        i = k
    if not matched or total <= 0:
        return None
    return total
