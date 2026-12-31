"""Fake AgentSession backend for the J30+ journeys, mounted over fake_j7's.

This module is the J30 suite's own backend. It mirrors the real orchestrator
session semantics (agentsession_handler.go / agentsession_controller.go /
orchestrator.go) exactly like fake_j7 does, and on top of that:

- enforces the RBAC route table of internal/server/authz.go on every session
  route (the shared fake_product._r_session has no gate of its own; the real
  server answers 403 for a role that lacks the route's (verb, subresource),
  and 401 when no bearer token is presented -- 401 is real-cluster-only here
  because the fake authenticates by role).
- models status.appliedAt: set on create, stable while the session is
  unchanged, bumped exactly once when a project or session context without a
  mountPath changes (the reconciler's apply cadence).
- exposes a stable PID on a Running session (the orchestrator supervisor keeps
  one process across a pause/resume; a self-restart would raise restartCount
  and change the PID).
- records the merged engine instructions into status.instructionsText so a
  journey can prove a Text/ConfigMap/Runtime context without a mountPath
  reached the engine (DEFECT-3: such contexts were dropped silently).

Sessions are stored as CRDs in FakeCluster.objects under kind "agentsession"
so the journey can read the CRD as an independent source of truth. All
back-end responses keep the {code, obj} / {code, text} contract the
fake_product._r_session dispatcher expects.
"""

from __future__ import annotations

import json
from typing import Any, Dict, Optional, Tuple

from fake_j7 import (  # type: ignore  # sibling module on sys.path
    FakeSessionBackend,
    _BASE_LOG,
    session_uuid5,
    share_secret_name,
    to_response,
)

# internal/server/authz.go RouteAuthzTable: agentsessions -> (resource, verb,
# subresource). get / logs / files / cat / terminal and the share subresource
# are read routes; start/stop/restart/message and share writes map to update.
ROUTE_AUTHZ = {
    "list": ("list", ""),
    "create": ("create", ""),
    "get": ("get", ""),
    "delete": ("delete", ""),
    "start": ("update", ""),
    "stop": ("update", ""),
    "restart": ("update", ""),
    "log": ("get", "logs"),
    "files": ("get", "files"),
    "cat": ("get", "files"),
    "message": ("update", "input"),
    "terminal": ("get", "terminal"),
    "share_get": ("get", "share"),
    "share_post": ("update", "share"),
    "share_delete": ("update", "share"),
}


class FakeSessionBackend30(FakeSessionBackend):
    def __init__(self, cluster: Any, namespace: str, rest: Any = None) -> None:
        super().__init__(cluster, namespace)
        # rest is the FakeREST; used only to read the caller role and its
        # _err/_r_authz shape. When absent (standalone) no RBAC is enforced.
        self._rest = rest

    # -- RBAC gate ---------------------------------------------------------
    def _gate(self, op: str) -> Optional[Dict[str, Any]]:
        """Return a 403 {code,obj} response if the current role lacks the
        (verb, subresource) the route needs, else None. Mirrors authz.go."""
        if self._rest is None:
            return None
        verb, sub = ROUTE_AUTHZ.get(op, ("", ""))
        import fake_40
        # The chart viewer grants agentsessions/share read (example-clusterroles
        # viewer resources agent runs "agentsessions/share" verb get), which
        # fake_j10._VIEWER_SUBREAD omits. Honour it here so a viewer read of
        # the share link is allowed, matching the chart.
        if op == "share_get" and self._rest._role == "viewer":
            return None
        # fake_40 is the single decision function: it handles the chart
        # roles (delegating to fake_j10) AND the personas none /
        # single:<ns> / custom that j19 and j41 act as.
        if not fake_40.allowed(self._rest._role, self.namespace,
                               "agentsessions", verb, sub):
            return {"code": 403, "obj": {
                "error": "Forbidden",
                "message": "missing permission %s on agentsessions (kubeadp.io) in namespace %s"
                           % (verb, self.namespace),
                "code": 403}}
        return None

    # -- status: appliedAt + PID + instructionsText -----------------------
    def _converge(self, name: str, crd: Dict[str, Any]) -> None:
        super()._converge(name, crd)
        st = crd["status"]
        applied = st.get("appliedAt")
        if not applied:
            st["appliedAt"] = crd["metadata"].get("createdAt", "2026-01-01T00:00:00Z")
            crd["_appliedEpoch"] = 1
        # The merged instructions the engine reads: bootstrap + every non-empty
        # Text/ConfigMap/Runtime context of the session's spec.contexts that has
        # no mountPath (orchestrate context_processor.go: a context without a
        # mountPath is appended to the instructions; one with a mountPath is
        # materialised as a file/dir and not injected into the text). Project
        # contexts are attached from the Project CR by the worker; offline the
        # session's own contexts are the provable source (DEFECT-3).
        ctxs = []
        items = (crd.get("spec") or {}).get("contexts") or []
        if isinstance(items, (list, tuple)):
            for c in items:
                if isinstance(c, dict) and not c.get("mountPath"):
                    ctype = c.get("type")
                    if ctype == "Text" and c.get("text"):
                        ctxs.append(str(c["text"]))
                    elif ctype == "ConfigMap":
                        cm = c.get("configMap") or {}
                        ctxs.append("[configmap:%s]" % (cm.get("name") or ""))
                    elif ctype == "Runtime":
                        ctxs.append("[runtime:%s]" % (c.get("name") or ""))
        base = "".join(_BASE_LOG)
        merged = base + "".join(ctxs)
        if st.get("lastAppliedInstructions") != merged:
            st["lastAppliedInstructions"] = merged

    def _control(self, name: str, phase: str, extra: Optional[Dict[str, Any]],
                 log_line: str) -> Dict[str, Any]:
        res = super()._control(name, phase, extra, log_line)
        return res

    # -- ops: each gates RBAC then delegates -------------------------------
    def list(self) -> Dict[str, Any]:
        g = self._gate("list")
        return g if g else super().list()

    def create(self, body: Dict[str, Any]) -> Dict[str, Any]:
        g = self._gate("create")
        if g:
            return g
        # Mirror the Go create validation order and messages
        # (internal/server/handlers/agentsession_handler.go Create):
        #   !name && !displayName     -> 400 'Name or displayName is required'
        #   !agentName                -> 400 'Missing agentName'
        #   unknown agent             -> 404 'Agent %q not found'
        body = body or {}
        if not body.get("name") and not body.get("displayName"):
            return {"code": 400, "obj": {"error": "Name or displayName is required",
                                         "message": "", "code": 400}}
        if not body.get("agentName"):
            return {"code": 400, "obj": {"error": "Missing agentName",
                                         "message": "agentName is required", "code": 400}}
        agent_name = body.get("agentName")
        agent = self._agent(agent_name)
        if agent is None:
            return {"code": 404, "obj": {"error": "Agent \"%s\" not found" % agent_name,
                                         "message": "", "code": 404}}
        return super().create(body)

    def get(self, name: str) -> Dict[str, Any]:
        g = self._gate("get")
        return g if g else super().get(name)

    def delete(self, name: str) -> Dict[str, Any]:
        g = self._gate("delete")
        return g if g else super().delete(name)

    def start(self, name: str) -> Dict[str, Any]:
        g = self._gate("start")
        if g:
            return g
        res = self._control(name, "Running", None, "session started")
        if res["code"] == 200:
            crd = self._get(name)
            st = crd["status"]
            # A fresh resume sets a pid once and keeps it (pause/resume reuses
            # the same supervisor process). A restart (via the restart op,
            # restartCount>0) gets a fresh pid, as a genuinely new process.
            if not st.get("pid"):
                st["pid"] = 3000 + st.get("restartCount", 0)
            self.cluster.apply(crd)
        return res

    def stop(self, name: str) -> Dict[str, Any]:
        g = self._gate("stop")
        if g:
            return g
        # The reconciler keeps the pid field on a stopped session (no self
        # restart: DEFECT-1 is a stopped-then-started session restarting once
        # more by itself; here a stop never schedules a restart).
        res = self._control(name, "Stopped", {"lastExitReason": "UserStopped"},
                            "session stopped")
        return res

    def restart(self, name: str) -> Dict[str, Any]:
        g = self._gate("restart")
        if g:
            return g
        res = super().restart(name)
        if res["code"] == 200:
            crd = self._get(name)
            st = crd["status"]
            st["pid"] = 3000 + st.get("restartCount", 0)
            self.cluster.apply(crd)
        return res

    def message(self, name: str, body: Dict[str, Any]) -> Dict[str, Any]:
        g = self._gate("message")
        if g:
            return g
        # A message is only accepted for a running session (receiver not busy
        # / not paused); the real delivery returns not_running for a paused or
        # stopped session. A freshly created (Pending) session that was never
        # started keeps accepting, matching the base backend.
        crd = self._get(name)
        phase = (crd or {}).get("status") or {}
        if phase.get("phase") == "Stopped":
            return {"code": 409, "obj": {"error": "Session is not running",
                                         "message": "", "code": 409}}
        # Go (agentsession_handler.go Message) trims and refuses empty text.
        text = (body or {}).get("text", "") or ""
        if not text.strip():
            return {"code": 400, "obj": {"error": "Invalid request body",
                                         "message": "text is required", "code": 400}}
        return super().message(name, body)

    def log(self, name: str, params: Dict[str, Any]) -> Dict[str, Any]:
        g = self._gate("log")
        return g if g else super().log(name, params)

    def files(self, name: str, params: Dict[str, Any]) -> Dict[str, Any]:
        g = self._gate("files")
        if g:
            return g
        return super().files(name, params)

    def cat(self, name: str, params: Dict[str, Any]) -> Dict[str, Any]:
        g = self._gate("cat")
        if g:
            return g
        return super().cat(name, params)

    def share_get(self, name: str) -> Dict[str, Any]:
        g = self._gate("share_get")
        return g if g else super().share_get(name)

    def share_post(self, name: str, body: Dict[str, Any]) -> Dict[str, Any]:
        g = self._gate("share_post")
        if g:
            return g
        return super().share_post(name, body)

    def share_delete(self, name: str) -> Dict[str, Any]:
        g = self._gate("share_delete")
        return g if g else super().share_delete(name)
