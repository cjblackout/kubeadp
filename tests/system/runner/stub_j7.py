"""Fault-injecting AgentSession stub for the J7 journey (--self-proof).

The broken product answers every session route with an empty/broken object
(201/200/202 with ``{}``, empty log text, 400 for validation). Every J7 case
must FAIL against this: the empty response lacks the phase / engine /
deterministic id the case asserts, and the empty CRD lacks the spec/status
the case reads as independent truth.

Method shapes match runner/fake_j7.FakeSessionBackend so FakeREST / StubREST
can dispatch identically.
"""

from __future__ import annotations

from typing import Any, Dict, Optional


class StubSessionBackend:
    def __init__(self, namespace: str) -> None:
        self.namespace = namespace

    def create(self, body: Dict[str, Any]) -> Dict[str, Any]:
        return {"code": 201, "obj": {}}

    def get(self, name: str) -> Dict[str, Any]:
        return {"code": 200, "obj": {}}

    def delete(self, name: str) -> Dict[str, Any]:
        return {"code": 204, "obj": None}

    def start(self, name: str) -> Dict[str, Any]:
        return {"code": 200, "obj": {}}

    def stop(self, name: str) -> Dict[str, Any]:
        return {"code": 200, "obj": {}}

    def restart(self, name: str) -> Dict[str, Any]:
        return {"code": 200, "obj": {}}

    def message(self, name: str, body: Dict[str, Any]) -> Dict[str, Any]:
        text = (body or {}).get("text", "")
        if not text:
            return {"code": 400, "obj": {"Error": "Invalid request body",
                                         "Message": "text is required", "Code": 400}}
        return {"code": 202, "obj": {}}

    def log(self, name: str, params: Dict[str, Any]) -> Dict[str, Any]:
        tail = params.get("tail")
        if tail is not None and tail != "" and not str(tail).isdigit():
            return {"code": 400, "obj": {"Error": "Invalid tail parameter",
                                         "Message": "tail must be a non-negative integer",
                                         "Code": 400}}
        return {"code": 200, "text": "", "text_only": True}

    def list(self) -> Dict[str, Any]:
        return {"code": 200, "obj": {"sessions": [], "total": 0}}
