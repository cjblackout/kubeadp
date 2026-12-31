"""Broken CronJob backend for --self-proof (J8).

Every CronJob route answers a broken (empty) value so that each J8 case FAILS
on an assertion, never errors on a missing method (a raising case is not a pass
in --self-proof). No child Jobs are ever created, so child-count / history /
delete assertions all fail against the empty truth.
"""

from __future__ import annotations

from typing import Any, Dict


class StubCronBackend:
    def __init__(self, namespace: str) -> None:
        self.namespace = namespace

    def create(self, body: Dict[str, Any]) -> Dict[str, Any]:
        return {"code": 201, "obj": {}}

    def get(self, name: str) -> Dict[str, Any]:
        return {"code": 200, "obj": {}}

    def list(self) -> Dict[str, Any]:
        return {"code": 200, "obj": {"cronJobs": [], "total": 0}}

    def update(self, name: str, body: Dict[str, Any]) -> Dict[str, Any]:
        return {"code": 200, "obj": {}}

    def delete(self, name: str) -> Dict[str, Any]:
        return {"code": 204, "obj": None}

    def suspend(self, name: str) -> Dict[str, Any]:
        return {"code": 200, "obj": {}}

    def resume(self, name: str) -> Dict[str, Any]:
        return {"code": 200, "obj": {}}

    def trigger(self, name: str) -> Dict[str, Any]:
        return {"code": 200, "obj": {"message": ""}}

    def history(self, name: str) -> Dict[str, Any]:
        return {"code": 200, "obj": {"jobs": [], "total": 0}}
