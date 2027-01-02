#!/usr/bin/env python3
"""Hypothesis + hypothesis-jsonschema live-change state machine for Agent.

Usage: KUBECONFIG=/path/to/kc python3 tests/tools/hypothesis/agent_live.py \
  --expect-server https://api.example.invalid:6443 --budget-minutes 30 --report-dir reports/live
"""
from __future__ import annotations
import argparse, copy, json, re, signal, sys, time
from pathlib import Path
from typing import Any, Dict, List, Optional, Tuple
import yaml
from hypothesis import HealthCheck, Phase, settings, strategies as st
from hypothesis.database import DirectoryBasedExampleDatabase
from hypothesis.stateful import RuleBasedStateMachine, precondition, rule
from hypothesis_jsonschema import from_schema

HERE = Path(__file__).resolve().parent
REPO_ROOT = HERE.parents[2]
for p in (str(HERE), str(REPO_ROOT / "tests" / "system" / "runner"), str(REPO_ROOT / "tests" / "system")):
    if p not in sys.path:
        sys.path.insert(0, p)

from machine import (  # noqa: E402
    BudgetExhausted, DEFAULT_PROJECT, TrialGuardError, check_kubeconfig_and_server,
    create_trial_namespace, delete_trial_namespace, make_trial_namespace,
)
from truth import Cluster, ClusterError  # noqa: E402

CRD_PATH = REPO_ROOT / "deploy" / "crds" / "kubeadp.io_agents.yaml"
MANAGED_KINDS = ("deployment", "service", "configmap", "pvc", "networkpolicy", "role", "rolebinding", "serviceaccount")
FORBIDDEN_FIELDS = frozenset({
    "privileged", "hostPath", "hostNetwork", "hostPID", "hostIPC", "capabilities",
    "allowPrivilegeEscalation", "runAsUser", "runAsGroup", "fsGroup", "seccompProfile", "seLinuxOptions",
})
DROP_META_KEYS = frozenset({"name", "uid", "resourceVersion", "generation", "creationTimestamp", "managedFields", "ownerReferences", "selfLink", "finalizers"})
HASH_KEY_RE = re.compile(r"(hash|checksum|pod-template-hash|observed-generation)", re.I)
REF_FIELDS = frozenset({"projects", "project", "teamRef", "templateRef", "configRef", "caBundle", "credentials", "imagePullSecrets", "secretName", "configMapName"})
HAND_STRATEGIES: Dict[str, Any] = {
    "projects": st.just([{"name": DEFAULT_PROJECT}]), "teamRef": st.just({"name": "journeys"}),
    "kubeadpImage": st.sampled_from(["ghcr.io/cjblackout/kubeadp-agent:2026.12.9", "ghcr.io/cjblackout/kubeadp-agent:latest"]),
    "runtimeClassName": st.sampled_from(["", "gvisor"]), "configRef": st.just({"name": "trial-config"}),
    "templateRef": st.just({"name": "trial-template"}), "imagePullSecrets": st.just([{"name": "trial-pull-secret"}]),
    "caBundle": st.just({"configMapName": "trial-ca", "key": "ca.crt"}),
}
REFUSED_PATCHES: List[Tuple[str, Dict[str, Any]]] = [
    ("maxConcurrentJobs", {"maxConcurrentJobs": -1}), ("port", {"port": 99999}), ("engine", {"engine": "nonexistent-engine"}),
]


def translate_schema(node: Any, stats: Optional[Dict[str, int]] = None) -> Any:
    """Translate Kubernetes CRD OpenAPI extensions for hypothesis-jsonschema."""
    stats = {} if stats is None else stats
    if isinstance(node, list):
        return [translate_schema(x, stats) for x in node]
    if not isinstance(node, dict):
        return node
    out: Dict[str, Any] = {}
    for k, v in node.items():
        if k == "x-kubernetes-int-or-string":
            stats[k] = stats.get(k, 0) + 1; return {"anyOf": [{"type": "integer"}, {"type": "string"}]}
        if k == "x-kubernetes-preserve-unknown-fields":
            stats[k] = stats.get(k, 0) + 1
            if v: out.setdefault("type", "object"); out["additionalProperties"] = True
            continue
        if k in ("x-kubernetes-validations", "x-kubernetes-list-type", "x-kubernetes-list-map-keys", "x-kubernetes-map-type"):
            stats[k] = stats.get(k, 0) + 1; continue
        if k == "pattern" and isinstance(v, str) and r"\p{" in v:
            stats["unicode_pattern"] = stats.get("unicode_pattern", 0) + 1
            out[k] = re.sub(r"\\p\{[^}]+\}", "[A-Za-z0-9_.-]", v); continue
        if k == "properties" and isinstance(v, dict):
            props = {}
            for pk, pv in v.items():
                if pk in FORBIDDEN_FIELDS: stats["dropped_privileged"] = stats.get("dropped_privileged", 0) + 1; continue
                props[pk] = translate_schema(pv, stats)
            out[k] = props; continue
        if k == "required" and isinstance(v, list):
            out[k] = [r for r in v if r not in FORBIDDEN_FIELDS]; continue
        out[k] = translate_schema(v, stats)
    return out


def load_agent_field_strategies(crd_path: Path = CRD_PATH) -> Tuple[Dict[str, Any], Dict[str, int]]:
    """Build per-field Hypothesis strategies from deploy/crds/kubeadp.io_agents.yaml."""
    raw = yaml.safe_load(crd_path.read_text(encoding="utf-8"))
    spec_schema = raw["spec"]["versions"][0]["schema"]["openAPIV3Schema"]["properties"]["spec"]
    stats: Dict[str, int] = {}; strategies: Dict[str, Any] = {}
    for name, field_schema in (spec_schema.get("properties") or {}).items():
        if name in FORBIDDEN_FIELDS: continue
        if name in HAND_STRATEGIES: strategies[name] = HAND_STRATEGIES[name]
        elif name in REF_FIELDS: strategies[name] = st.none()
        else: strategies[name] = from_schema(translate_schema(field_schema, stats))
    return strategies, stats


class RateLimiter:
    """Enforces at most max_rps API calls per second."""
    def __init__(self, max_rps: float = 5.0) -> None:
        self.min_interval = 1.0 / max(0.1, float(max_rps)); self._last, self.calls = 0.0, 0

    def wait(self) -> None:
        gap = self.min_interval - (time.monotonic() - self._last)
        if gap > 0: time.sleep(gap)
        self._last = time.monotonic(); self.calls += 1


def _strip_value(obj: Any, agent_name: str) -> Any:
    if isinstance(obj, str): return obj.replace(agent_name, "<AGENT>")
    if isinstance(obj, list): return [_strip_value(x, agent_name) for x in obj]
    if isinstance(obj, dict): return {k: _strip_value(v, agent_name) for k, v in sorted(obj.items()) if not HASH_KEY_RE.search(k)}
    return obj


def normalize_objects(objs: Dict[str, List[Dict[str, Any]]], agent_name: str) -> Dict[str, List[Dict[str, Any]]]:
    """Canonicalize managed objects by removing names, times, statuses, and hashes."""
    out: Dict[str, List[Dict[str, Any]]] = {}
    for kind in sorted(objs):
        norm = []
        for item in objs[kind]:
            c = copy.deepcopy(item); c.pop("status", None); meta = c.get("metadata") or {}
            for dk in DROP_META_KEYS: meta.pop(dk, None)
            for mk in ("annotations", "labels"):
                if isinstance(meta.get(mk), dict):
                    meta[mk] = {k: v for k, v in meta[mk].items() if not HASH_KEY_RE.search(k)}
            c["metadata"] = meta; norm.append(_strip_value(c, agent_name))
        out[kind] = sorted(norm, key=lambda x: json.dumps(x, sort_keys=True))
    return out


class AgentAdapter:
    """Rate-limited wrapper over truth.Cluster for live Agent change tests."""
    def __init__(self, cluster: Any, namespace: str, max_rps: float = 5.0, settle_s: float = 20.0) -> None:
        self.cluster, self.namespace, self.settle_s = cluster, namespace, settle_s
        self.limiter = RateLimiter(max_rps=max_rps)
        self.agent_name, self.fresh_name = "live-agent-a", "live-agent-b"

    def _call(self, fn, *args, **kwargs):
        self.limiter.wait(); return fn(*args, **kwargs)

    def get_agent(self, name: str) -> Optional[Dict[str, Any]]:
        return self._call(self.cluster.get, "agent", name, self.namespace)

    def apply_agent(self, name: str, spec: Dict[str, Any]) -> None:
        self._call(self.cluster.put, {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent",
                                      "metadata": {"name": name, "namespace": self.namespace}, "spec": copy.deepcopy(spec)})

    def managed_objects(self, name: str) -> Dict[str, List[Dict[str, Any]]]:
        out: Dict[str, List[Dict[str, Any]]] = {}
        for kind in MANAGED_KINDS:
            items = self._call(self.cluster.list, kind, self.namespace)
            mine = [i for i in items if ((i.get("metadata") or {}).get("labels") or {}).get("kubeadp.io/agent") == name]
            if mine: out[kind] = mine
        return out

    def resource_versions(self, name: str) -> Dict[str, str]:
        return {f"{k}/{(i.get('metadata') or {}).get('name', '')}": str((i.get("metadata") or {}).get("resourceVersion", ""))
                for k, items in self.managed_objects(name).items() for i in items}

    def wait_stable(self, name: str) -> List[str]:
        """Rule (d): resourceVersion of managed objects stays still for settle_s."""
        first = self.resource_versions(name); deadline = time.monotonic() + max(0.0, self.settle_s)
        while True:
            if self.settle_s > 0: time.sleep(min(2.0, max(0.05, deadline - time.monotonic())))
            cur = self.resource_versions(name)
            if cur != first: return [k for k in set(first) | set(cur) if first.get(k) != cur.get(k)]
            if time.monotonic() >= deadline: return []


def check_rules(adapter: AgentAdapter, spec: Dict[str, Any], prev_norm: Optional[Dict[str, Any]], changed_fields: List[str], *, is_revert: bool) -> List[str]:
    errs: List[str] = []
    conds = (((adapter.get_agent(adapter.agent_name) or {}).get("status") or {}).get("conditions") or [])
    if not any(c.get("type") == "Ready" and c.get("status") == "True" for c in conds):
        if not any(c.get("reason") or any(f in str(c.get("message", "")) for f in changed_fields) for c in conds):
            errs.append(f"(a) Agent not Ready and no condition names field/reason for {changed_fields}")
    norm_a = normalize_objects(adapter.managed_objects(adapter.agent_name), adapter.agent_name)
    adapter.apply_agent(adapter.fresh_name, spec)
    norm_b = normalize_objects(adapter.managed_objects(adapter.fresh_name), adapter.fresh_name)
    if norm_a != norm_b: errs.append(f"(b) end-state mismatch vs fresh Agent for {changed_fields}")
    if is_revert and prev_norm is not None and norm_a != prev_norm:
        errs.append(f"(c) reverted state differs from state before {changed_fields}")
    if (changed_rvs := adapter.wait_stable(adapter.agent_name)):
        errs.append(f"(d) resourceVersion kept changing during settle window: {changed_rvs}")
    return errs


def build_agent_machine(adapter: AgentAdapter, field_strategies: Dict[str, Any], base_spec: Dict[str, Any], deadline_monotonic: Optional[float] = None) -> type[RuleBasedStateMachine]:
    selectable = sorted(field_strategies.keys())
    metrics: Dict[str, Any] = {"fields_reached": set(), "step_times": [], "shortest_steps": []}

    class AgentLiveMachine(RuleBasedStateMachine):
        def __init__(self) -> None:
            super().__init__()
            self.spec = copy.deepcopy(base_spec); self.history: List[Tuple[Dict[str, Any], Dict[str, Any], List[str]]] = []
            self.steps: List[str] = []; self.refused_active = False
            adapter.apply_agent(adapter.agent_name, self.spec)

        def _guard(self) -> None:
            if deadline_monotonic is not None and time.monotonic() >= deadline_monotonic: raise BudgetExhausted("time budget exhausted")

        def _assert(self, prev_norm: Optional[Dict[str, Any]], changed: List[str], *, is_revert: bool) -> None:
            t0 = time.monotonic(); errs = check_rules(adapter, self.spec, prev_norm, changed, is_revert=is_revert)
            metrics["step_times"].append(time.monotonic() - t0)
            if errs:
                if not metrics["shortest_steps"] or len(self.steps) <= len(metrics["shortest_steps"]): metrics["shortest_steps"] = list(self.steps)
                raise AssertionError("; ".join(errs) + "\nSteps:\n" + "\n".join(f"  {i+1}. {s}" for i, s in enumerate(self.steps)))

        @rule(data=st.data(), fields=st.lists(st.sampled_from(selectable), min_size=1, max_size=3, unique=True))
        def change_fields(self, data: st.DataObject, fields: List[str]) -> None:
            self._guard(); prev_spec = copy.deepcopy(self.spec)
            prev_norm = normalize_objects(adapter.managed_objects(adapter.agent_name), adapter.agent_name); patch = {}
            for f in fields:
                val = data.draw(field_strategies[f], label=f)
                if val is not None: patch[f] = self.spec[f] = val; metrics["fields_reached"].add(f)
            self.history.append((prev_spec, prev_norm, fields)); self.steps.append(f"change_fields({list(patch.keys())})")
            adapter.apply_agent(adapter.agent_name, self.spec); self._assert(prev_norm, fields, is_revert=False)

        @precondition(lambda self: bool(self.history))
        @rule()
        def revert_change(self) -> None:
            self._guard(); prev_spec, prev_norm, fields = self.history.pop()
            self.spec = prev_spec; self.steps.append(f"revert_change({fields})")
            adapter.apply_agent(adapter.agent_name, self.spec); self._assert(prev_norm, fields, is_revert=True)

        @precondition(lambda self: not self.refused_active)
        @rule(idx=st.integers(min_value=0, max_value=len(REFUSED_PATCHES) - 1))
        def set_refused_value(self, idx: int) -> None:
            self._guard(); name, patch = REFUSED_PATCHES[idx]; prev_spec = copy.deepcopy(self.spec)
            prev_norm = normalize_objects(adapter.managed_objects(adapter.agent_name), adapter.agent_name)
            self.history.append((prev_spec, prev_norm, [name])); self.spec.update(patch); self.refused_active = True
            self.steps.append(f"set_refused_value({name})")
            adapter.apply_agent(adapter.agent_name, self.spec); self._assert(prev_norm, [name], is_revert=False)

        @precondition(lambda self: self.refused_active and bool(self.history))
        @rule()
        def revert_refused(self) -> None:
            self._guard(); prev_spec, prev_norm, fields = self.history.pop()
            self.spec = prev_spec; self.refused_active = False; self.steps.append(f"revert_refused({fields})")
            adapter.apply_agent(adapter.agent_name, self.spec); self._assert(prev_norm, fields, is_revert=True)

    AgentLiveMachine.metrics = metrics  # type: ignore[attr-defined]
    return AgentLiveMachine


def main(argv: Optional[List[str]] = None) -> int:
    ap = argparse.ArgumentParser(description="Hypothesis live Agent change state machine")
    ap.add_argument("--expect-server", required=True); ap.add_argument("--budget-minutes", type=float, default=30.0)
    ap.add_argument("--report-dir", required=True); ap.add_argument("--max-rps", type=float, default=5.0)
    ap.add_argument("--settle-seconds", type=float, default=20.0); ap.add_argument("--max-examples", type=int, default=15)
    ap.add_argument("--step-count", type=int, default=8)
    args = ap.parse_args(argv); report_dir = Path(args.report_dir); report_dir.mkdir(parents=True, exist_ok=True)
    cluster = Cluster()
    try: server = check_kubeconfig_and_server(cluster, args.expect_server)
    except (TrialGuardError, ClusterError) as exc: print(f"ERROR: {exc}", file=sys.stderr); return 2
    ns = make_trial_namespace(); created = False
    signal.signal(signal.SIGTERM, lambda s, _f: (_ for _ in ()).throw(KeyboardInterrupt(f"sig {s}")))
    try:
        create_trial_namespace(cluster, ns); created = True
        strategies, stats = load_agent_field_strategies()
        adapter = AgentAdapter(cluster, ns, max_rps=args.max_rps, settle_s=args.settle_seconds)
        base = {"engine": "opencode", "teamRef": {"name": "journeys"}, "projects": [{"name": DEFAULT_PROJECT}]}
        cls = build_agent_machine(adapter, strategies, base, time.monotonic() + args.budget_minutes * 60.0)
        cls.TestCase.settings = settings(
            max_examples=args.max_examples, stateful_step_count=args.step_count, deadline=None,
            database=DirectoryBasedExampleDatabase(str(report_dir / "examples")),
            phases=[Phase.explicit, Phase.reuse, Phase.generate, Phase.shrink],
            suppress_health_check=[HealthCheck.too_slow, HealthCheck.filter_too_much, HealthCheck.data_too_large],
        )
        cls.TestCase("runTest").runTest(); m = cls.metrics
        avg_s = sum(m["step_times"]) / len(m["step_times"]) if m["step_times"] else 0.0
        out = {"status": "passed", "server": server, "namespace": ns, "api_calls": adapter.limiter.calls,
               "fields_reached": len(m["fields_reached"]), "total_top_fields": len(strategies),
               "avg_step_s": round(avg_s, 3), "est_steps_30m": int(1800 / avg_s) if avg_s > 0 else 0, "schema_stats": stats}
        (report_dir / "agent_live_report.json").write_text(json.dumps(out, indent=2) + "\n", encoding="utf-8")
        print(json.dumps(out, indent=2)); return 0
    except BudgetExhausted: return 0
    except AssertionError as exc: print(f"FAILURE:\n{exc}", file=sys.stderr); return 1
    finally:
        if created: delete_trial_namespace(cluster, ns)


if __name__ == "__main__":
    raise SystemExit(main())
