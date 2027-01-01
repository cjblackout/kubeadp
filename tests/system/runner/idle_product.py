# Copyright Contributors to the kubeadp project
"""A product that stores and shows everything and does nothing.

It accepts every write, shows the written value on every surface, ends every
job at once as done and creates nothing else: no pod, no Secret, no process,
no file. A probe or a scenario that passes here looks only at what it wrote
itself (or at the status code of its request) and proves nothing.
"""
from __future__ import annotations

import copy
import re
from types import SimpleNamespace
from typing import Any, Dict, List, Optional, Tuple

from framework import Context

# Calls of the cluster helper that change something, by the start of their name.
_ACTS = ("apply", "check", "create", "delete", "patch", "provision", "exec", "scale", "restart", "drain", "kill", "annotate")
_OBJECT = re.compile(r"/api/v1/namespaces/[^/]+/(\w+?)s/([^/?]+)$")


def _merge(into: Dict[str, Any], patch: Dict[str, Any]) -> None:
    for key, value in (patch or {}).items():
        if isinstance(value, dict) and isinstance(into.get(key), dict):
            _merge(into[key], value)
        else:
            into[key] = copy.deepcopy(value)


class Clock:
    """Time that passes only when somebody waits."""

    def __init__(self) -> None:
        self.now = 1_800_000_000.0

    def read(self) -> float:
        self.now += 0.01
        return self.now

    def sleep(self, seconds: float) -> None:
        self.now += max(seconds, 0.01)


class Silent:
    """Whatever is asked: no error and nothing there."""

    def __init__(self, **known: Any) -> None:
        self.__dict__.update(known)

    def __getattr__(self, name: str) -> Any:
        if name.startswith("__"):
            raise AttributeError(name)
        return lambda *a, **k: ""


class IdleProduct(Silent):
    """The cluster and the REST API over one store of objects."""

    def __init__(self) -> None:
        super().__init__(mode="fake", namespace="ns", plan=[])
        self.acts = 0  # how often a case changed something
        self.objects: Dict[Tuple[str, str], Dict[str, Any]] = {}
        self.cluster = Silent(get=self._get, apply=self._apply, create_job=self._create_job,
                              exec_in_pod=lambda *a, **k: "", events_for=lambda *a, **k: [],
                              list_labeled=lambda *a, **k: [], list=lambda *a, **k: [],
                              agent_server_pod=lambda *a, **k: ("pod", "kubeadp-agent"))
        self.rest = Silent(base="http://idle", token="tok-idle", request=self._request,
                           get_json=lambda path, *a, **k: self._answer("GET", path),
                           get_text=lambda path, *a, **k: (200, ""),
                           post_json=lambda path, body=None, *a, **k: self._answer("POST", path, body),
                           patch_json=lambda path, body=None, *a, **k: self._answer("PATCH", path, body),
                           put_json=lambda path, body=None, *a, **k: self._answer("PUT", path, body),
                           delete=self._counted(lambda path, *a, **k: (200, {})))
        self.create_job = self._create_job
        for name, call in list(vars(self.cluster).items()):
            if name.startswith(_ACTS):
                setattr(self.cluster, name, self._counted(call))

        class Cluster(Silent):
            def __getattr__(_self, name: str) -> Any:  # noqa: N805
                call = super().__getattr__(name)
                return self._counted(call) if name.lstrip("_").startswith(_ACTS + ("run",)) else call

        self.cluster = Cluster(**vars(self.cluster))

    def _counted(self, call: Any) -> Any:
        def act(*a: Any, **k: Any) -> Any:
            self.acts += 1
            return call(*a, **k)
        return act

    def pod_fs(self, *_a: Any, **_k: Any) -> Silent:
        return Silent(read=lambda *a: "", exists=lambda *a: False, list_dir=lambda *a: [])

    def store(self, kind: str, name: str, patch: Dict[str, Any]) -> Dict[str, Any]:
        obj = self.objects.setdefault((kind.lower(), name), {
            "kind": kind, "metadata": {"name": name, "namespace": "ns", "generation": 1},
            "spec": {}, "status": {}})
        _merge(obj, patch)
        return obj

    def _get(self, kind: str, name: str = "", *_a: Any, **_k: Any) -> Any:
        return self.objects.get((kind.lower(), name))

    def _apply(self, obj: Dict[str, Any], *_a: Any, **_k: Any) -> Dict[str, Any]:
        return self.store(obj.get("kind", ""), obj["metadata"]["name"], obj)

    def _create_job(self, *a: Any, **_k: Any) -> Dict[str, Any]:
        self.acts += 1
        name = "idle-job-%d" % len(self.objects)
        return self.store("Job", name, {"status": {
            "phase": "Completed", "jobId": "idle", "worker": {"status": "done", "result": "done"},
            "conditions": [{"type": "Succeeded", "status": "True", "reason": "Completed", "message": "done"}]}})

    def _answer(self, method: str, path: str, body: Any = None) -> Tuple[int, Any]:
        self.acts += method != "GET"
        found = _OBJECT.search(path.split("?")[0])
        if not found:
            return (201 if method == "POST" else 200), dict(body or {})
        obj = self.objects.get((found.group(1).lower(), found.group(2)))
        if obj is None:
            return 404, {"error": "not found"}
        if isinstance(body, dict):
            _merge(obj, body)
        flat = copy.deepcopy(obj)
        flat.update(copy.deepcopy(obj.get("spec") or {}))
        flat.update({k: v for k, v in (obj.get("status") or {}).items() if k not in flat})
        return 200, flat

    def _request(self, method: str, path: str, body: Any = None, *_a: Any, **_k: Any) -> Tuple[int, Dict, bytes]:
        code, _answer = self._answer(method, path, body)
        return code, {}, b""


class IdleContext(Context):
    """The context of a real case; only the command line is not started."""

    def __init__(self, engine: str) -> None:
        super().__init__(SimpleNamespace(case_id="idle"), engine, IdleProduct())

    def prove_cli(self, command: str, argv: List[str], expected: str, code: int = 0,
                  env: Optional[Dict[str, str]] = None, refusal: Optional[str] = None) -> str:
        self.assert_in("cli." + command, expected, "")
        return ""


def nested(path: str, value: Any) -> Dict[str, Any]:
    """The patch of a row; a part with [] is a list with one entry."""
    out = value
    for part in reversed(path.split(".")):
        name = part[:-2] if part.endswith("[]") else part
        out = {name: [out] if part.endswith("[]") and not isinstance(out, list) else out}
    return out
