#!/usr/bin/env python3
"""Hypothesis + hypothesis-jsonschema live-change state machine for Agent.

Usage (cluster run):
  KUBECONFIG=/path/to/kubeconfig \\
    tests/tools/hypothesis/.venv/bin/python3 tests/tools/hypothesis/agent_live.py \\
    --expect-server https://api.example.invalid:6443 \\
    --budget-minutes 30 \\
    --report-dir tests/tools/hypothesis/reports/agent-live-1
"""

from __future__ import annotations

import argparse
import copy
import json
import re
import secrets
import signal
import sys
import time
from pathlib import Path
from typing import Any, Dict, List, Optional, Tuple

import yaml
from hypothesis import HealthCheck, Phase, seed as hyp_seed, settings, strategies as st
from hypothesis.database import DirectoryBasedExampleDatabase
from hypothesis.errors import Flaky, StopTest
from hypothesis.stateful import RuleBasedStateMachine, precondition, rule
from hypothesis_jsonschema import from_schema

HERE = Path(__file__).resolve().parent
REPO_ROOT = HERE.parents[2]
for p in (
    str(HERE),
    str(REPO_ROOT / "tests" / "system" / "runner"),
    str(REPO_ROOT / "tests" / "system"),
):
    if p not in sys.path:
        sys.path.insert(0, p)

from lib.wait import poll_until  # noqa: E402
from machine import (  # noqa: E402
    BudgetExhausted,
    DEFAULT_PROJECT,
    TrialGuardError,
    check_kubeconfig_and_server,
    create_trial_namespace,
    delete_trial_namespace,
    make_trial_namespace,
)
from truth import Cluster, ClusterError  # noqa: E402

CRD_PATH = REPO_ROOT / "deploy" / "crds" / "kubeadp.io_agents.yaml"
MANAGED_KINDS = (
    "deployment",
    "service",
    "configmap",
    "pvc",
    "networkpolicy",
    "role",
    "rolebinding",
    "serviceaccount",
)
# One list of API-server-assigned fields stripped before end-state comparison (not documented).
SERVER_ASSIGNED_FIELDS: Dict[str, Tuple[str, ...]] = {
    "service": (
        "spec.clusterIP",
        "spec.clusterIPs",
        "spec.healthCheckNodePort",
        "spec.ports[].nodePort",
    ),
    "pvc": (
        "spec.volumeName",
        "metadata.annotations.pv.kubernetes.io/bind-completed",
        "metadata.annotations.pv.kubernetes.io/bound-by-controller",
        "metadata.annotations.volume.beta.kubernetes.io/storage-provisioner",
        "metadata.annotations.volume.kubernetes.io/storage-provisioner",
        "metadata.annotations.volume.kubernetes.io/selected-node",
    ),
    "persistentvolumeclaim": (
        "spec.volumeName",
        "metadata.annotations.pv.kubernetes.io/bind-completed",
        "metadata.annotations.pv.kubernetes.io/bound-by-controller",
        "metadata.annotations.volume.beta.kubernetes.io/storage-provisioner",
        "metadata.annotations.volume.kubernetes.io/storage-provisioner",
        "metadata.annotations.volume.kubernetes.io/selected-node",
    ),
    "serviceaccount": ("secrets",),
    "deployment": ("metadata.annotations.deployment.kubernetes.io/revision",),
    "secret": ("data.token", "data.ca.crt", "data.namespace"),
}
FORBIDDEN_FIELDS = frozenset(
    {
        "privileged",
        "hostPath",
        "hostNetwork",
        "hostPID",
        "hostIPC",
        "capabilities",
        "allowPrivilegeEscalation",
        "runAsUser",
        "runAsGroup",
        "fsGroup",
        "seccompProfile",
        "seLinuxOptions",
    }
)
DROP_META_KEYS = frozenset(
    {
        "name",
        "uid",
        "resourceVersion",
        "generation",
        "creationTimestamp",
        "managedFields",
        "ownerReferences",
        "selfLink",
        "finalizers",
    }
)
HASH_KEY_RE = re.compile(r"(hash|checksum|pod-template-hash|observed-generation)", re.I)
REF_FIELDS = frozenset(
    {
        "projects",
        "project",
        "teamRef",
        "templateRef",
        "configRef",
        "caBundle",
        "credentials",
        "imagePullSecrets",
        "secretName",
        "configMapName",
    }
)
HAND_STRATEGIES: Dict[str, Any] = {
    "projects": st.just([{"name": DEFAULT_PROJECT}]),
    "teamRef": st.just({"name": "journeys"}),
    "kubeadpImage": st.sampled_from(
        [
            "ghcr.io/cjblackout/kubeadp-agent:2026.12.9",
            "ghcr.io/cjblackout/kubeadp-agent:latest",
        ]
    ),
    "runtimeClassName": st.sampled_from(["", "gvisor"]),
    "configRef": st.just({"name": "trial-config"}),
    "templateRef": st.just({"name": "trial-template"}),
    "imagePullSecrets": st.just([{"name": "trial-pull-secret"}]),
    "caBundle": st.just({"configMapName": "trial-ca", "key": "ca.crt"}),
}
REFUSED_PATCHES: List[Tuple[str, Dict[str, Any]]] = [
    ("maxConcurrentJobs", {"maxConcurrentJobs": -1}),
    ("port", {"port": 99999}),
    ("engine", {"engine": "nonexistent-engine"}),
]


def translate_schema(node: Any, stats: Optional[Dict[str, int]] = None) -> Any:
    """Translate Kubernetes CRD OpenAPI extensions for hypothesis-jsonschema."""
    if stats is None:
        stats = {}
    if isinstance(node, list):
        return [translate_schema(x, stats) for x in node]
    if not isinstance(node, dict):
        return node
    out: Dict[str, Any] = {}
    for k, v in node.items():
        if k == "x-kubernetes-int-or-string":
            stats[k] = stats.get(k, 0) + 1
            return {"anyOf": [{"type": "integer"}, {"type": "string"}]}
        if k == "x-kubernetes-preserve-unknown-fields":
            stats[k] = stats.get(k, 0) + 1
            if v:
                out.setdefault("type", "object")
                out["additionalProperties"] = True
            continue
        if k in (
            "x-kubernetes-validations",
            "x-kubernetes-list-type",
            "x-kubernetes-list-map-keys",
            "x-kubernetes-map-type",
        ):
            stats[k] = stats.get(k, 0) + 1
            continue
        if k == "pattern" and isinstance(v, str) and r"\p{" in v:
            stats["unicode_pattern"] = stats.get("unicode_pattern", 0) + 1
            out[k] = re.sub(r"\\p\{[^}]+\}", "[A-Za-z0-9_.-]", v)
            continue
        if k == "properties" and isinstance(v, dict):
            props = {}
            for pk, pv in v.items():
                if pk in FORBIDDEN_FIELDS:
                    stats["dropped_privileged"] = stats.get("dropped_privileged", 0) + 1
                    continue
                props[pk] = translate_schema(pv, stats)
            out[k] = props
            continue
        if k == "required" and isinstance(v, list):
            out[k] = [r for r in v if r not in FORBIDDEN_FIELDS]
            continue
        out[k] = translate_schema(v, stats)
    return out


def load_agent_field_strategies(
    crd_path: Path = CRD_PATH,
) -> Tuple[Dict[str, Any], Dict[str, int]]:
    """Build per-field Hypothesis strategies from deploy/crds/kubeadp.io_agents.yaml."""
    raw = yaml.safe_load(crd_path.read_text(encoding="utf-8"))
    spec_schema = raw["spec"]["versions"][0]["schema"]["openAPIV3Schema"]["properties"]["spec"]
    stats: Dict[str, int] = {}
    strategies: Dict[str, Any] = {}
    for name, field_schema in (spec_schema.get("properties") or {}).items():
        if name in FORBIDDEN_FIELDS:
            continue
        if name in HAND_STRATEGIES:
            strategies[name] = HAND_STRATEGIES[name]
        elif name in REF_FIELDS:
            strategies[name] = st.none()
        else:
            strategies[name] = from_schema(translate_schema(field_schema, stats))
    return strategies, stats


class RateLimiter:
    """Enforces at most max_rps API calls per second."""

    def __init__(self, max_rps: float = 5.0) -> None:
        self.min_interval = 1.0 / max(0.1, float(max_rps))
        self._last = 0.0
        self.calls = 0

    def wait(self) -> None:
        gap = self.min_interval - (time.monotonic() - self._last)
        if gap > 0:
            time.sleep(gap)
        self._last = time.monotonic()
        self.calls += 1


def _strip_value(obj: Any, agent_name: str) -> Any:
    if isinstance(obj, str):
        return obj.replace(agent_name, "<AGENT>")
    if isinstance(obj, list):
        return [_strip_value(x, agent_name) for x in obj]
    if isinstance(obj, dict):
        return {
            k: _strip_value(v, agent_name)
            for k, v in sorted(obj.items())
            if not HASH_KEY_RE.search(k)
        }
    return obj


def _drop_server_assigned(item: Dict[str, Any], kind: str) -> None:
    """Remove per-object fields assigned by the Kubernetes API server."""
    for path in SERVER_ASSIGNED_FIELDS.get(kind.lower(), ()):
        if path.startswith("metadata.annotations."):
            ann_key = path[len("metadata.annotations."):]
            anns = (item.get("metadata") or {}).get("annotations")
            if isinstance(anns, dict):
                anns.pop(ann_key, None)
        elif path == "spec.ports[].nodePort":
            ports = (item.get("spec") or {}).get("ports")
            if isinstance(ports, list):
                for p in ports:
                    if isinstance(p, dict):
                        p.pop("nodePort", None)
        elif "." in path:
            parent_key, child_key = path.split(".", 1)
            parent = item.get(parent_key)
            if isinstance(parent, dict):
                parent.pop(child_key, None)
        else:
            item.pop(path, None)


def normalize_objects(
    objs: Dict[str, List[Dict[str, Any]]],
    agent_name: str,
) -> Dict[str, List[Dict[str, Any]]]:
    """Canonicalize managed objects by removing names, times, statuses, hashes, and server-assigned fields."""
    out: Dict[str, List[Dict[str, Any]]] = {}
    for kind in sorted(objs):
        norm = []
        for item in objs[kind]:
            c = copy.deepcopy(item)
            c.pop("status", None)
            _drop_server_assigned(c, kind)
            meta = c.get("metadata") or {}
            for dk in DROP_META_KEYS:
                meta.pop(dk, None)
            for mk in ("annotations", "labels"):
                if isinstance(meta.get(mk), dict):
                    meta[mk] = {
                        k: v for k, v in meta[mk].items() if not HASH_KEY_RE.search(k)
                    }
            c["metadata"] = meta
            norm.append(_strip_value(c, agent_name))
        out[kind] = sorted(norm, key=lambda x: json.dumps(x, sort_keys=True))
    return out


def diff_objects(left: Any, right: Any, path: str = "", limit: int = 10) -> List[str]:
    """Return human-readable diffs showing object kind, JSON path, and both values."""
    diffs: List[str] = []

    def _walk(a: Any, b: Any, p: str) -> None:
        if len(diffs) >= limit:
            return
        if type(a) is not type(b):
            diffs.append(f"{p or '<root>'}: {a!r} != {b!r}")
            return
        if isinstance(a, dict):
            for key in sorted(set(a) | set(b)):
                if len(diffs) >= limit:
                    return
                sub = f"{p}.{key}" if p else key
                if key not in a:
                    diffs.append(f"{sub}: <missing> != {b[key]!r}")
                elif key not in b:
                    diffs.append(f"{sub}: {a[key]!r} != <missing>")
                else:
                    _walk(a[key], b[key], sub)
            return
        if isinstance(a, list):
            if len(a) != len(b):
                diffs.append(f"{p}.length: {len(a)} != {len(b)}")
            for idx in range(min(len(a), len(b))):
                if len(diffs) >= limit:
                    return
                _walk(a[idx], b[idx], f"{p}[{idx}]")
            return
        if a != b:
            diffs.append(f"{p or '<root>'}: {a!r} != {b!r}")

    _walk(left, right, path)
    return diffs


class AgentAdapter:
    """Rate-limited wrapper over truth.Cluster for live Agent change tests."""

    def __init__(
        self,
        cluster: Any,
        namespace: str,
        *,
        max_rps: float = 5.0,
        settle_s: float = 20.0,
        wait_timeout: float = 180.0,
        poll_interval: float = 2.0,
    ) -> None:
        self.cluster = cluster
        self.namespace = namespace
        self.limiter = RateLimiter(max_rps=max_rps)
        self.settle_s = settle_s
        self.wait_timeout = wait_timeout
        self.poll_interval = poll_interval
        self.agent_name = "live-agent-a"
        self.fresh_name = "live-agent-b"

    def _call(self, fn: Any, *args: Any, **kwargs: Any) -> Any:
        self.limiter.wait()
        return fn(*args, **kwargs)

    def provision_base_agent(self) -> Dict[str, Any]:
        """Provision a working Agent (Team, Project, mock engines, RBAC) via truth.Cluster."""
        ag = self._call(
            self.cluster.create_agent,
            self.agent_name,
            self.namespace,
            {"hosts": ["jobs", "sessions"]},
            wait_ready=True,
        )
        if not ag:
            raise ClusterError(f"Agent {self.namespace}/{self.agent_name} missing after create_agent")
        spec = ag.get("spec")
        if not isinstance(spec, dict) or not spec:
            raise ClusterError(f"Agent {self.namespace}/{self.agent_name} has empty spec")
        return copy.deepcopy(spec)

    def get_agent(self, name: str) -> Optional[Dict[str, Any]]:
        return self._call(self.cluster.get, "agent", name, self.namespace)

    def apply_agent(self, name: str, spec: Dict[str, Any]) -> Tuple[bool, str]:
        """Apply Agent spec; returns (accepted, error_message)."""
        obj = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Agent",
            "metadata": {"name": name, "namespace": self.namespace},
            "spec": copy.deepcopy(spec),
        }
        try:
            self._call(self.cluster.put, obj)
            return True, ""
        except ClusterError as exc:
            return False, str(exc)

    def wait_observed(self, name: str) -> Dict[str, Any]:
        """Wait until status.observedGeneration >= metadata.generation (up to wait_timeout)."""

        def _ready() -> Optional[Dict[str, Any]]:
            ag = self.get_agent(name)
            if ag is None:
                return None
            gen = int((ag.get("metadata") or {}).get("generation") or 0)
            obs = int((ag.get("status") or {}).get("observedGeneration") or 0)
            if gen > 0 and obs >= gen:
                return ag
            return None

        return poll_until(
            _ready,
            timeout=self.wait_timeout,
            interval=self.poll_interval,
            desc=f"Agent {self.namespace}/{name} observedGeneration >= generation",
        )

    def managed_objects(self, name: str) -> Dict[str, List[Dict[str, Any]]]:
        out: Dict[str, List[Dict[str, Any]]] = {}
        for kind in MANAGED_KINDS:
            items = self._call(self.cluster.list, kind, self.namespace)
            mine = [
                i
                for i in items
                if ((i.get("metadata") or {}).get("labels") or {}).get("kubeadp.io/agent") == name
            ]
            if mine:
                out[kind] = mine
        return out

    def resource_versions(self, name: str) -> Dict[str, str]:
        return {
            f"{k}/{(i.get('metadata') or {}).get('name', '')}": str(
                (i.get("metadata") or {}).get("resourceVersion", "")
            )
            for k, items in self.managed_objects(name).items()
            for i in items
        }

    def wait_stable(self, name: str) -> List[str]:
        """Rule (d): resourceVersion of managed objects stays still for settle_s."""
        first = self.resource_versions(name)
        deadline = time.monotonic() + max(0.0, self.settle_s)
        while True:
            if self.settle_s > 0:
                time.sleep(min(2.0, max(0.05, deadline - time.monotonic())))
            cur = self.resource_versions(name)
            if cur != first:
                return [
                    k for k in set(first) | set(cur) if first.get(k) != cur.get(k)
                ]
            if time.monotonic() >= deadline:
                return []


def _mentions_field_or_value(text: str, changed_fields: List[str], patch: Dict[str, Any]) -> bool:
    lower = (text or "").lower()
    for field in changed_fields:
        if field.lower() in lower:
            return True
        if field in patch:
            val_str = str(patch[field]).strip()
            if val_str and val_str.lower() in lower:
                return True
    return False


def check_rules(
    adapter: AgentAdapter,
    spec: Dict[str, Any],
    prev_norm: Optional[Dict[str, Any]],
    changed_fields: List[str],
    *,
    is_revert: bool,
    patch: Optional[Dict[str, Any]] = None,
    apply_accepted: bool = True,
    apply_error: str = "",
    compare_fresh: bool = True,
    check_stable: bool = True,
) -> List[str]:
    """Check product rules (a), (b), (c), and (d) after observedGeneration catches up."""
    patch = patch or {}
    errs: List[str] = []

    if not apply_accepted:
        # SPEC.md:328 (unknown/invalid field refused by API server without changing object)
        if not _mentions_field_or_value(apply_error, changed_fields, patch):
            errs.append(
                f"(a) API server refused apply without naming field/value for {changed_fields}: {apply_error}"
            )
        cur_norm = normalize_objects(
            adapter.managed_objects(adapter.agent_name),
            adapter.agent_name,
        )
        if prev_norm is not None and cur_norm != prev_norm:
            details = "; ".join(diff_objects(cur_norm, prev_norm))
            errs.append(f"(a) refused apply still changed managed objects for {changed_fields}: {details}")
        return errs

    try:
        # internal/controller/agent_controller.go (not documented: wait until observedGeneration catches up)
        ag_a = adapter.wait_observed(adapter.agent_name)
    except TimeoutError as exc:
        return [f"(a) timed out waiting for observedGeneration on {adapter.agent_name}: {exc}"]

    conds = (ag_a.get("status") or {}).get("conditions") or []
    # website/docs/reference/conditions-and-reasons.md:18 (Ready names cause when not Ready)
    ready = any(c.get("type") == "Ready" and c.get("status") == "True" for c in conds)
    if not ready:
        not_ready_msgs = [
            str(c.get("message", ""))
            for c in conds
            if c.get("type") == "Ready" and c.get("status") == "False"
        ]
        if not any(_mentions_field_or_value(m, changed_fields, patch) for m in not_ready_msgs):
            errs.append(
                f"(a) Agent not Ready and Ready=False message does not name changed field/value for {changed_fields}: {not_ready_msgs}"
            )

    norm_a = normalize_objects(
        adapter.managed_objects(adapter.agent_name),
        adapter.agent_name,
    )
    if compare_fresh:
        # Product rule (not documented): live-updated Agent must match a fresh Agent with the same spec.
        ok_b, err_b = adapter.apply_agent(adapter.fresh_name, spec)
        if not ok_b:
            errs.append(f"(b) fresh Agent {adapter.fresh_name} refused spec that live Agent accepted: {err_b}")
        else:
            try:
                adapter.wait_observed(adapter.fresh_name)
            except TimeoutError as exc:
                errs.append(f"(b) timed out waiting for observedGeneration on {adapter.fresh_name}: {exc}")
                return errs
            norm_b = normalize_objects(
                adapter.managed_objects(adapter.fresh_name),
                adapter.fresh_name,
            )
            if norm_a != norm_b:
                details = "; ".join(diff_objects(norm_a, norm_b))
                errs.append(f"(b) end-state mismatch vs fresh Agent for {changed_fields}: {details}")

    # Product rule (not documented): reverting a change must restore the prior managed state.
    if is_revert and prev_norm is not None and norm_a != prev_norm:
        details = "; ".join(diff_objects(norm_a, prev_norm))
        errs.append(f"(c) reverted state differs from state before {changed_fields}: {details}")

    if check_stable:
        # internal/controller/agent_controller.go:1068,1393,1513 (not documented: no writes of unchanged objects)
        changed_rvs = adapter.wait_stable(adapter.agent_name)
        if changed_rvs:
            errs.append(f"(d) resourceVersion kept changing during settle window: {changed_rvs}")
    return errs


def build_agent_machine(
    adapter: AgentAdapter,
    field_strategies: Dict[str, Any],
    base_spec: Dict[str, Any],
    deadline_monotonic: Optional[float] = None,
    *,
    batch_size: int = 6,
) -> type[RuleBasedStateMachine]:
    selectable = sorted(field_strategies.keys())
    metrics: Dict[str, Any] = {
        "fields_reached": set(),
        "fields_attempted": set(),
        "step_times": [],
        "failure_steps": [],
        "errors": [],
        "fresh_checks": 0,
    }

    def _batch(start: int) -> List[str]:
        """The batch_size fields from ``start`` on: an example counts for itself, so that its replay draws the same."""
        count = min(max(1, batch_size), len(selectable))
        return [selectable[(start + i) % len(selectable)] for i in range(count)]

    class AgentLiveMachine(RuleBasedStateMachine):
        def __init__(self) -> None:
            super().__init__()
            self.spec = copy.deepcopy(base_spec)
            self.history: List[Tuple[Dict[str, Any], Dict[str, Any], List[str]]] = []
            self.steps: List[str] = []
            self.refused_active = False
            self.last_changed: List[str] = []
            self.example_failed = False
            self.next_field: Optional[int] = None
            ok, err = adapter.apply_agent(adapter.agent_name, self.spec)
            if not ok:
                raise ClusterError(f"failed to apply base Agent spec: {err}")
            adapter.wait_observed(adapter.agent_name)

        def _guard(self) -> None:
            if deadline_monotonic is not None and time.monotonic() >= deadline_monotonic:
                raise BudgetExhausted("time budget exhausted")

        def _assert(
            self,
            prev_norm: Optional[Dict[str, Any]],
            changed: List[str],
            *,
            is_revert: bool,
            patch: Optional[Dict[str, Any]] = None,
            apply_accepted: bool = True,
            apply_error: str = "",
            compare_fresh: bool = False,
            check_stable: bool = False,
        ) -> None:
            t0 = time.monotonic()
            errs = check_rules(
                adapter,
                self.spec,
                prev_norm,
                changed,
                is_revert=is_revert,
                patch=patch,
                apply_accepted=apply_accepted,
                apply_error=apply_error,
                compare_fresh=compare_fresh,
                check_stable=check_stable,
            )
            metrics["step_times"].append(time.monotonic() - t0)
            if errs:
                self.example_failed = True
                if not metrics["failure_steps"] or len(self.steps) <= len(metrics["failure_steps"]):
                    metrics["failure_steps"] = list(self.steps)
                steps_txt = "\n".join(
                    f"  {i + 1}. {s}" for i, s in enumerate(self.steps)
                )
                metrics["errors"].append({"errors": errs, "steps": list(self.steps)})
                raise AssertionError("; ".join(errs) + "\nSteps:\n" + steps_txt)

        def teardown(self) -> None:
            if self.example_failed or not self.steps or self.refused_active:
                return
            metrics["fresh_checks"] += 1
            self._assert(
                None,
                self.last_changed or ["end-of-example"],
                is_revert=False,
                compare_fresh=True,
                check_stable=True,
            )

        @precondition(lambda self: not self.refused_active)
        @rule(data=st.data())
        def change_fields(self, data: st.DataObject) -> None:
            self._guard()
            if self.next_field is None:
                self.next_field = data.draw(st.integers(0, max(0, len(selectable) - 1)), label="first field")
            fields = _batch(self.next_field) if selectable else []
            self.next_field += len(fields)
            prev_spec = copy.deepcopy(self.spec)
            prev_norm = normalize_objects(
                adapter.managed_objects(adapter.agent_name),
                adapter.agent_name,
            )
            patch: Dict[str, Any] = {}
            for f in fields:
                metrics["fields_attempted"].add(f)
                val = data.draw(field_strategies[f], label=f)
                if val is not None:
                    patch[f] = val
                    self.spec[f] = val
                    metrics["fields_reached"].add(f)
            self.last_changed = list(patch.keys()) or fields
            self.history.append((prev_spec, prev_norm, fields))
            self.steps.append(f"change_fields({patch})")
            ok, err = adapter.apply_agent(adapter.agent_name, self.spec)
            if not ok:
                self.spec = prev_spec
            self._assert(
                prev_norm,
                fields,
                is_revert=False,
                patch=patch,
                apply_accepted=ok,
                apply_error=err,
                compare_fresh=False,
                check_stable=False,
            )

        @precondition(lambda self: bool(self.history) and not self.refused_active)
        @rule()
        def revert_change(self) -> None:
            self._guard()
            prev_spec, prev_norm, fields = self.history.pop()
            self.spec = prev_spec
            self.steps.append(f"revert_change({fields})")
            ok, err = adapter.apply_agent(adapter.agent_name, self.spec)
            self._assert(
                prev_norm,
                fields,
                is_revert=True,
                apply_accepted=ok,
                apply_error=err,
            )

        @precondition(lambda self: not self.refused_active)
        @rule(idx=st.integers(min_value=0, max_value=len(REFUSED_PATCHES) - 1))
        def set_refused_value(self, idx: int) -> None:
            self._guard()
            name, patch = REFUSED_PATCHES[idx]
            prev_spec = copy.deepcopy(self.spec)
            prev_norm = normalize_objects(
                adapter.managed_objects(adapter.agent_name),
                adapter.agent_name,
            )
            self.history.append((prev_spec, prev_norm, [name]))
            self.spec.update(patch)
            self.refused_active = True
            self.steps.append(f"set_refused_value({patch})")
            ok, err = adapter.apply_agent(adapter.agent_name, self.spec)
            if not ok:
                self.spec = prev_spec
            self._assert(
                prev_norm,
                [name],
                is_revert=False,
                patch=patch,
                apply_accepted=ok,
                apply_error=err,
            )

        @precondition(lambda self: self.refused_active and bool(self.history))
        @rule()
        def revert_refused(self) -> None:
            self._guard()
            prev_spec, prev_norm, fields = self.history.pop()
            self.spec = prev_spec
            self.refused_active = False
            self.steps.append(f"revert_refused({fields})")
            ok, err = adapter.apply_agent(adapter.agent_name, self.spec)
            self._assert(
                prev_norm,
                fields,
                is_revert=True,
                apply_accepted=ok,
                apply_error=err,
            )

    AgentLiveMachine.metrics = metrics  # type: ignore[attr-defined]
    return AgentLiveMachine


def run_live(
    cluster: Any,
    namespace: str,
    *,
    budget_minutes: float = 30.0,
    seed: Optional[int] = None,
    report_dir: Path,
    max_rps: float = 5.0,
    settle_seconds: float = 20.0,
    wait_timeout: float = 180.0,
    max_examples: int = 15,
    step_count: int = 8,
    batch_size: int = 6,
    min_fields: int = 20,
    allow_shrink: bool = False,
) -> Dict[str, Any]:
    """Callable entry point for kubeadp-test (tests/system/RULES.md:49)."""
    report_dir.mkdir(parents=True, exist_ok=True)
    chosen_seed = secrets.randbits(63) if seed is None else int(seed)
    deadline = time.monotonic() + max(0.05, budget_minutes) * 60.0
    phases = [Phase.explicit, Phase.reuse, Phase.generate, Phase.target]
    if allow_shrink:
        phases.append(Phase.shrink)

    strategies, stats = load_agent_field_strategies()
    adapter = AgentAdapter(
        cluster,
        namespace,
        max_rps=max_rps,
        settle_s=settle_seconds,
        wait_timeout=wait_timeout,
    )
    base = adapter.provision_base_agent()
    cls = build_agent_machine(adapter, strategies, base, deadline, batch_size=batch_size)
    cls.TestCase.settings = settings(
        max_examples=max_examples,
        stateful_step_count=step_count,
        deadline=None,
        database=DirectoryBasedExampleDatabase(str(report_dir / "examples")),
        phases=phases,
        suppress_health_check=[
            HealthCheck.too_slow,
            HealthCheck.filter_too_much,
            HealthCheck.data_too_large,
        ],
        print_blob=True,
    )
    cls.TestCase.runTest = hyp_seed(chosen_seed)(cls.TestCase.runTest)
    out: Dict[str, Any] = {
        "status": "passed",
        "seed": chosen_seed,
        "namespace": namespace,
        "budget_minutes": budget_minutes,
        "batch_size": batch_size,
        "min_fields": min_fields,
        "total_top_fields": len(strategies),
        "schema_stats": stats,
    }
    try:
        cls.TestCase("runTest").runTest()
    except BudgetExhausted:
        out["status"] = "budget_exhausted"
    except (AssertionError, Flaky, StopTest) as exc:
        out["status"] = "failed"
        out["error"] = str(exc)
        out["failure_steps"] = list(cls.metrics.get("failure_steps") or [])
        out["errors"] = list(cls.metrics.get("errors") or [])
    m = cls.metrics
    avg_s = sum(m["step_times"]) / len(m["step_times"]) if m["step_times"] else 0.0
    reached = len(m["fields_reached"])
    out.update(
        {
            "api_calls": adapter.limiter.calls,
            "fields_reached": reached,
            "fields_attempted": len(m["fields_attempted"]),
            "fresh_checks": m["fresh_checks"],
            "avg_step_s": round(avg_s, 3),
            "est_steps_30m": int(1800 / avg_s) if avg_s > 0 else 0,
        }
    )
    if out["status"] in ("passed", "budget_exhausted") and reached < min_fields:
        out["status"] = "insufficient_coverage"
        out["error"] = f"only {reached}/{len(strategies)} fields reached (minimum required: {min_fields})"
    (report_dir / "agent_live_report.json").write_text(
        json.dumps(out, indent=2) + "\n",
        encoding="utf-8",
    )
    return out


def main(argv: Optional[List[str]] = None) -> int:
    ap = argparse.ArgumentParser(description="Hypothesis live Agent change state machine")
    ap.add_argument("--expect-server", required=True)
    ap.add_argument("--budget-minutes", type=float, default=30.0)
    ap.add_argument("--report-dir", required=True)
    ap.add_argument("--max-rps", type=float, default=5.0)
    ap.add_argument("--settle-seconds", type=float, default=20.0)
    ap.add_argument("--wait-timeout", type=float, default=180.0)
    ap.add_argument("--max-examples", type=int, default=15)
    ap.add_argument("--step-count", type=int, default=8)
    ap.add_argument("--batch-size", type=int, default=6)
    ap.add_argument("--min-fields", type=int, default=20)
    ap.add_argument("--seed", type=int, default=None)
    ap.add_argument("--shrink", action="store_true", help="Enable shrinking (off by default)")
    ap.add_argument("--shrink-minutes", type=float, default=2.0)
    args = ap.parse_args(argv)

    report_dir = Path(args.report_dir)
    report_dir.mkdir(parents=True, exist_ok=True)
    cluster = Cluster()
    try:
        server = check_kubeconfig_and_server(cluster, args.expect_server)
    except (TrialGuardError, ClusterError) as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        return 2

    ns = make_trial_namespace()
    created = False

    def _on_sigterm(signum: int, _frame: Any) -> None:
        raise KeyboardInterrupt(f"received signal {signum}")

    prev_sigterm = signal.signal(signal.SIGTERM, _on_sigterm)

    try:
        create_trial_namespace(cluster, ns)
        created = True
        out = run_live(
            cluster,
            ns,
            budget_minutes=args.budget_minutes,
            seed=args.seed,
            report_dir=report_dir,
            max_rps=args.max_rps,
            settle_seconds=args.settle_seconds,
            wait_timeout=args.wait_timeout,
            max_examples=args.max_examples,
            step_count=args.step_count,
            batch_size=args.batch_size,
            min_fields=args.min_fields,
            allow_shrink=args.shrink,
        )
        out["server"] = server
        (report_dir / "agent_live_report.json").write_text(
            json.dumps(out, indent=2) + "\n",
            encoding="utf-8",
        )
        print(json.dumps(out, indent=2))
        if out["status"] in ("failed", "insufficient_coverage"):
            replay = (
                f"python3 tests/tools/hypothesis/agent_live.py "
                f"--expect-server {server} --budget-minutes {args.budget_minutes} "
                f"--report-dir {report_dir} --seed {out['seed']}"
            )
            print(f"Replay: {replay}", file=sys.stderr)
            return 1
        return 0
    except KeyboardInterrupt:
        print(f"INTERRUPTED: cleaning up {ns}", file=sys.stderr)
        return 130
    finally:
        signal.signal(signal.SIGTERM, prev_sigterm)
        if created:
            delete_trial_namespace(cluster, ns)


if __name__ == "__main__":
    raise SystemExit(main())
