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

import base64
import datetime
import hashlib
import secrets
import ipaddress
import json
import os
import re
from typing import Any, Dict, List, Optional, Tuple

# Session share links (internal/server/handlers/agentsession_share_handler.go +
# internal/controller/share.go): the token Secret is named <session>-share,
# labelled for the public /s/{token} resolver and annotated with the session.
SHARE_TOKEN_LABEL = "kubeadp.io/share-token"
ANN_SESSION_NAME = "kubeadp.io/session-name"
ANN_SESSION_NAMESPACE = "kubeadp.io/session-namespace"


def share_secret_name(session: str) -> str:
    return "%s-share" % session


# The agent-level instruction text a session's merged
# status.lastAppliedInstructions carries before its own contexts
# (fake_30 merges _BASE_LOG + the session's path-less contexts). The fake
# agents model no inherited instructions, so the base is empty and the
# session's own contexts remain the only provable source.
_BASE_LOG: tuple = ()


def new_share_token() -> str:
    """base64url(32 random bytes) without padding = 43 chars
    (internal/controller/share.go generateShareToken)."""
    return base64.urlsafe_b64encode(os.urandom(32)).rstrip(b"=").decode("ascii")


def parse_go_duration(s: str) -> Optional[float]:
    """Parse a Go duration string (time.ParseDuration subset: h/m/s/ms/us/ns)."""
    m = re.match(r"^(\d+(?:\.\d+)?)(ns|us|µs|ms|s|m|h)$", s)
    if not m:
        return None
    factor = {"ns": 1e-9, "us": 1e-6, "µs": 1e-6, "ms": 1e-3,
              "s": 1.0, "m": 60.0, "h": 3600.0}[m.group(2)]
    return float(m.group(1)) * factor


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
        # The controller derives spec.sessionId from status.id when the
        # creator posted none (internal/controller/agentsession_controller.go
        # SessionID; CRD "Default: derived from status.id") -- the response
        # view exposes it from the spec, so the fake must fill it too.
        if not crd["spec"].get("sessionId"):
            crd["spec"]["sessionId"] = session_uuid5(session_id)
        # The controller resolves the session's run settings (the merged
        # RunEffectiveSettings, run_resolver.go) and the memory bank from the
        # named Project (ResolveSessionHindsight): a project with hindsight
        # disabled leaves the session without a bank.
        project = self.cluster.get("project", crd["spec"].get("project", ""), self.namespace)
        enabled = not ((project or {}).get("spec") or {}).get("hindsight", {}).get("enabled") is False
        crd["status"]["effective"] = {"instructionsOrigins":
                                      ["agent", "project"] if project else ["agent"]}
        crd["status"]["hindsightBank"] = "sessions/%s" % name if enabled else ""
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
        # buildSessionSpec: a short field wins over the same field in the
        # spec; an absent short field leaves the spec's value standing
        # (internal/server/handlers/agentsession_handler.go buildSessionSpec).
        if body.get("suspended") is not None:
            spec["suspended"] = bool(body.get("suspended"))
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

    def files(self, name: str, params: Dict[str, Any]) -> Dict[str, Any]:
        crd = self._get(name)
        if crd is None:
            return {"code": 404, "obj": {"error": "AgentSession not found", "message": "", "code": 404}}
        # The fake session workspace carries one note file; the entry shape
        # is kubeadp.FileEntry (name/type/size, mtime omitempty).
        return {"code": 200, "obj": [{"name": "notes.md", "type": "f", "size": 24}]}

    def cat(self, name: str, params: Dict[str, Any]) -> Dict[str, Any]:
        crd = self._get(name)
        if crd is None:
            return {"code": 404, "obj": {"error": "AgentSession not found", "message": "", "code": 404}}
        if (params or {}).get("path", "") != "notes.md":
            return {"code": 404, "obj": {"error": "Not found", "message": "file not found", "code": 404}}
        return {"code": 200, "text": "notes from the fake session\n", "text_only": True}

    def list(self) -> Dict[str, Any]:
        sessions = [to_response(o) for o in self.cluster.list("agentsession", self.namespace)]
        return {"code": 200, "obj": {"sessions": sessions, "total": len(sessions)}}

    # -- share links (agentsession_share_handler.go + the agent controller's
    #    status.share/Secret write, converged synchronously here) -----------
    def share_post(self, name: str, body: Dict[str, Any]) -> Dict[str, Any]:
        crd = self._get(name)
        if crd is None:
            return {"code": 404, "obj": {"error": "AgentSession not found", "message": "", "code": 404}}
        body = body or {}
        allowed = body.get("allowedIPs")
        if allowed is not None:
            for entry in allowed:
                try:
                    ipaddress.ip_network(entry, strict=False)
                    continue
                except ValueError:
                    pass
                try:
                    ipaddress.ip_address(entry)
                    continue
                except ValueError:
                    return {"code": 400, "obj": {
                        "error": "Invalid allowedIPs entry",
                        "message": '"%s" is not a valid IP address or CIDR' % entry, "code": 400}}
        share = dict((crd.get("spec") or {}).get("share") or {})
        was_enabled = bool(share.get("enabled"))
        expires_in = str(body.get("expiresIn") or "")
        if expires_in == "0":
            share.pop("expiresAt", None)
        elif expires_in:
            secs = parse_go_duration(expires_in)
            if secs is None or secs <= 0:
                return {"code": 400, "obj": {
                    "error": "Invalid expiresIn format",
                    "message": "expected a positive Go duration (e.g. 1h, 24h), or 0 for no expiry",
                    "code": 400}}
            exp = datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(seconds=secs)
            share["expiresAt"] = exp.strftime("%Y-%m-%dT%H:%M:%SZ")
        # expiresIn '' keeps the existing expiry; a nil allowedIPs list keeps
        # the existing list once enabled, and means "no restriction" otherwise.
        if allowed is not None:
            share["allowedIPs"] = list(allowed)
        elif not was_enabled:
            share.setdefault("allowedIPs", [])
        read_only = body.get("readOnly")
        if read_only is not None:
            share["readOnly"] = bool(read_only)
        elif not was_enabled:
            share["readOnly"] = True
        share["enabled"] = bool(body.get("enabled", False))
        crd.setdefault("spec", {})["share"] = share
        if share["enabled"]:
            # The agent controller writes the token Secret + status.share after
            # UpdateShare persists spec.share.
            secret = self.cluster.get("secret", share_secret_name(name), self.namespace)
            token = ((secret or {}).get("data") or {}).get("token") or new_share_token()
            self.cluster.objects[("secret", self.namespace, share_secret_name(name))] = {
                "apiVersion": "v1", "kind": "Secret",
                "metadata": {"name": share_secret_name(name), "namespace": self.namespace,
                             "labels": {SHARE_TOKEN_LABEL: "true"},
                             "annotations": {ANN_SESSION_NAME: name,
                                             ANN_SESSION_NAMESPACE: self.namespace}},
                "data": {"token": token},
            }
            crd.setdefault("status", {})["share"] = {
                "active": (crd.get("status") or {}).get("phase") == "Running",
                "secretName": share_secret_name(name)}
        self.cluster.apply(crd)
        return {"code": 200, "obj": to_response(crd)}

    def share_get(self, name: str) -> Dict[str, Any]:
        crd = self._get(name)
        if crd is None:
            return {"code": 404, "obj": {"error": "AgentSession not found", "message": "", "code": 404}}
        spec = crd.get("spec") or {}
        share = spec.get("share") or {}
        st = crd.get("status") or {}
        enabled = bool(share.get("enabled"))
        resp: Dict[str, Any] = {"enabled": enabled,
                                "active": False,
                                "readOnly": bool(share.get("readOnly", True)),
                                "token": "", "path": "",
                                "allowedIPs": list(share.get("allowedIPs") or [])}
        if share.get("expiresAt"):
            resp["expiresAt"] = share["expiresAt"]
        if enabled:
            secret = self.cluster.get("secret", (st.get("share") or {}).get("secretName")
                                       or share_secret_name(name), self.namespace)
            token = ((secret or {}).get("data") or {}).get("token", "")
            resp["token"] = token
            resp["path"] = "/s/" + token
            active = bool((st.get("share") or {}).get("active", False))
            # The controller marks the share inactive once its expiry lapses
            # (the token Secret is retained, so the token still reads back).
            if share.get("expiresAt"):
                try:
                    exp = datetime.datetime.strptime(share["expiresAt"], "%Y-%m-%dT%H:%M:%SZ")
                    exp = exp.replace(tzinfo=datetime.timezone.utc)
                    if datetime.datetime.now(datetime.timezone.utc) >= exp:
                        active = False
                except ValueError:
                    pass
            resp["active"] = active
        return {"code": 200, "obj": resp}

    def share_delete(self, name: str) -> Dict[str, Any]:
        crd = self._get(name)
        if crd is None:
            return {"code": 404, "obj": {"error": "AgentSession not found", "message": "", "code": 404}}
        crd.setdefault("spec", {}).pop("share", None)
        crd.setdefault("status", {})["share"] = {}
        # The controller removes the token Secret asynchronously; converged
        # synchronously here so the link stops resolving immediately after.
        self.cluster.objects.pop(("secret", self.namespace, share_secret_name(name)), None)
        self.cluster.apply(crd)
        return {"code": 200, "obj": to_response(crd)}
