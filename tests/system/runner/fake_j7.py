"""Fake AgentSession backend for the J7 journey (in-process, fake mode).

Mirrors the real orchestrator AgentSession semantics verified against the
product sources (agentsession_handler.go / agentsession_controller.go /
orchestrator.go):

- create requires the referenced Agent to exist and to host sessions
  (422 otherwise); the response is the just-created CRD and the controller
  converges status (phase Pending, engine = the agent's engine, sessionId =
  deterministic UUIDv5 of the name).
- start/stop/restart forward to the worker and the CRD status reflects the
  transition (Stopped / Running + restartCount++ / Running).
- log serves the events of the session, one JSON object per line (tail = last N
  events); text of a message is never in it.

Sessions are stored as CRDs in FakeCluster.objects under kind "agentsession"
so the journey can read the CRD as an independent source of truth.
"""

from __future__ import annotations

import hashlib
import secrets
import json
from typing import Any, Dict, Optional, Tuple, List


def session_uuid5(name: str) -> str:
    """The UUIDv5 of the id of a session (internal/controller/
    orchestrator.go SessionID, UUIDv5 in the DNS namespace)."""
    h = hashlib.sha1()
    h.update(bytes([0x6b, 0xa7, 0xb8, 0x10, 0x9d, 0xad, 0x11, 0xd1,
                    0x80, 0xb4, 0x00, 0xc0, 0x4f, 0xd4, 0x30, 0xc8]))
    h.update(name.encode("utf-8"))
    b = bytearray(h.digest()[:16])
    b[6] = (b[6] & 0x0f) | 0x50
    b[8] = (b[8] & 0x3f) | 0x80
    return "%s-%s-%s-%s-%s" % (b[0:4].hex(), b[4:6].hex(), b[6:8].hex(),
                               b[8:10].hex(), b[10:16].hex())


def to_response(crd: Dict[str, Any]) -> Dict[str, Any]:
    """The controller's AgentSessionResponse view (internal/server/types.go
    AgentSessionResponse + specToResponse): top-level phase/engine/restart
    come from status; spec.agentRef is a plain string; spec.sandbox/suspended
    mirror the CRD spec."""
    spec = crd.get("spec") or {}
    st = crd.get("status") or {}
    return {
        "name": crd["metadata"]["name"],
        "namespace": crd["metadata"]["namespace"],
        "agentName": (spec.get("agentRef") or {}).get("name", ""),
        "engine": st.get("engine", ""),
        "phase": st.get("phase", ""),
        "restartCount": st.get("restartCount", 0),
        "paused": st.get("paused", False),
        "controlled": st.get("controlled", False),
        "createdAt": crd["metadata"].get("createdAt", ""),
        "conditions": st.get("conditions") or [],
        "configHash": st.get("configHash", ""),
        "spec": {
            "agentRef": (spec.get("agentRef") or {}).get("name", ""),
            "sessionID": spec.get("sessionId", ""),
            "remoteName": spec.get("remoteName", ""),
            "sandbox": spec.get("sandbox"),
            "suspended": spec.get("suspended", False),
        },
    }


def _event(name: str, event: str, message: str, **facts: Any) -> str:
    """One line of the session event log."""
    return json.dumps({"time": "2026-01-01T00:00:00Z", "session": name,
                       "event": event, "message": message, **facts})


class FakeSessionBackend:
    def __init__(self, cluster: Any, namespace: str) -> None:
        self.cluster = cluster
        self.namespace = namespace

    # -- store -------------------------------------------------------------
    def _get(self, name: str) -> Optional[Dict[str, Any]]:
        return self.cluster.get("agentsession", name, self.namespace)

    def _agent(self, name: str) -> Optional[Dict[str, Any]]:
        return self.cluster.get("agent", name, self.namespace)

    def _converge(self, name: str, crd: Dict[str, Any]) -> None:
        """Simulate the agentsession controller: converge status from the spec
        + the owning Agent (internal/controller/agentsession_controller.go)."""
        agent = self._agent((crd["spec"]["agentRef"] or {}).get("name", "")) or {}
        engine = (agent.get("spec") or {}).get("engine", "") or "antigravity"
        session_id = crd["status"].get("id") or secrets.token_hex(6)
        crd["status"].update({
            "phase": "Pending",
            "engine": engine,
            "id": session_id,
            "sessionId": session_uuid5(session_id),
            "restartCount": 0,
            "configHash": "cfg-" + name,
            "paused": False,
            "controlled": False,
            "conditions": [],
        })
        crd.setdefault("metadata", {})["createdAt"] = "2026-01-01T00:00:00Z"

    # -- ops (each returns {code, obj, text}) ------------------------------
    def create(self, body: Dict[str, Any]) -> Dict[str, Any]:
        body = body or {}
        # The API decodes strictly: any other setting belongs into "spec".
        unknown = set(body) - {"name", "displayName", "agentName", "project", "model", "sandbox", "access",
                               "repoURL", "repoRef", "instructionsName", "instructionsKey", "spec"}
        if unknown:
            return {"code": 400, "obj": {"error": "Invalid request body",
                                         "message": 'json: unknown field "%s"' % sorted(unknown)[0], "code": 400}}
        name = body.get("name", "")
        agent_name = body.get("agentName", "")
        if not name or not agent_name:
            return {"code": 400, "obj": {"error": "Name and agentName are required",
                                         "message": "", "code": 400}}
        agent = self._agent(agent_name)
        if agent is None:
            return {"code": 404, "obj": {"error": "Agent %s not found" % agent_name,
                                         "message": "", "code": 404}}
        hosts = (agent.get("spec") or {}).get("hosts") or ["jobs", "sessions"]
        if "sessions" not in hosts:
            return {"code": 422, "obj": {
                "error": "Agent %s does not host sessions" % agent_name,
                "message": "", "code": 422}}
        if self._get(name) is not None:
            return {"code": 409, "obj": {"error": "Session already exists",
                                         "message": "", "code": 409}}
        spec: Dict[str, Any] = {**(body.get("spec") or {}), "agentRef": {"name": agent_name}}
        for key in ("project", "model"):
            if key in body:
                spec[key] = body[key]
        if body.get("sandbox") is not None:
            spec["sandbox"] = bool(body.get("sandbox"))
        spec["suspended"] = bool(body.get("suspended", False))
        crd = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentSession",
            "metadata": {"name": name, "namespace": self.namespace},
            "spec": spec,
            "status": {},
        }
        self._converge(name, crd)
        crd.setdefault("_log", []).append(_event(name, "started", "session started"))
        self.cluster.apply(crd)
        return {"code": 201, "obj": to_response(crd)}

    def get(self, name: str) -> Dict[str, Any]:
        crd = self._get(name)
        if crd is None:
            return {"code": 404, "obj": {"error": "AgentSession not found", "message": "", "code": 404}}
        return {"code": 200, "obj": to_response(crd)}

    def delete(self, name: str) -> Dict[str, Any]:
        crd = self._get(name)
        if crd is None:
            return {"code": 404, "obj": {"error": "Session not found", "message": "", "code": 404}}
        del self.cluster.objects[("agentsession", self.namespace, name)]
        return {"code": 204, "obj": None}

    def _control(self, name: str, phase: str, extra: Optional[Dict[str, Any]],
                 events: List[str]) -> Dict[str, Any]:
        crd = self._get(name)
        if crd is None:
            return {"code": 404, "obj": {"error": "AgentSession not found", "message": "", "code": 404}}
        crd["status"]["phase"] = phase
        if extra:
            crd["status"].update(extra)
        crd.setdefault("_log", []).extend(_event(name, e, "session " + e) for e in events)
        self.cluster.apply(crd)
        return {"code": 200, "obj": to_response(crd)}

    def start(self, name: str) -> Dict[str, Any]:
        return self._control(name, "Running", None, ["started"])

    def stop(self, name: str) -> Dict[str, Any]:
        return self._control(name, "Stopped", {"lastExitReason": "UserStopped"},
                             ["stopped"])

    def restart(self, name: str) -> Dict[str, Any]:
        return self._control(name, "Running",
                             {"restartCount": (self._get(name)["status"].get("restartCount", 0) + 1)},
                             ["stopped", "started"])

    def message(self, name: str, body: Dict[str, Any]) -> Dict[str, Any]:
        crd = self._get(name)
        if crd is None:
            return {"code": 404, "obj": {"error": "AgentSession not found", "message": "", "code": 404}}
        text = (body or {}).get("text", "")
        if not text:
            return {"code": 400, "obj": {"error": "Invalid request body",
                                         "message": "text is required", "code": 400}}
        crd.setdefault("_log", []).append(_event(name, "turn_started", "turn started"))
        self.cluster.apply(crd)
        return {"code": 202, "obj": {"text": text}}

    def log(self, name: str, params: Dict[str, Any]) -> Dict[str, Any]:
        crd = self._get(name)
        if crd is None:
            return {"code": 404, "obj": {"error": "AgentSession not found", "message": "", "code": 404}}
        tail = params.get("tail")
        if tail is not None and tail != "":
            if not str(tail).isdigit():
                return {"code": 400, "obj": {"error": "Invalid tail parameter",
                                             "message": "tail must be a non-negative integer",
                                             "code": 400}}
            n = int(tail)
            lines = crd.get("_log") or []
            lines = lines[-n:] if n > 0 else []
        else:
            lines = crd.get("_log") or []
        return {"code": 200, "text": "\n".join(lines), "text_only": True}

    def list(self) -> Dict[str, Any]:
        sessions = [to_response(o) for o in self.cluster.list("agentsession", self.namespace)]
        return {"code": 200, "obj": {"sessions": sessions, "total": len(sessions)}}
