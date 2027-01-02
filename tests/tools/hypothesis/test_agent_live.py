#!/usr/bin/env python3
"""Unit tests and planted-defect proofs for live Agent change generation."""

from __future__ import annotations

import copy
import time
import unittest
from typing import Any, Dict, List, Optional

from hypothesis import HealthCheck, Phase, settings

import agent_live


class FakeAgentCluster:
    """In-memory Agent controller fake supporting 3 real historical defects."""

    def __init__(self, defect: Optional[str] = None) -> None:
        self.defect = defect
        self.agents: Dict[str, Dict[str, Any]] = {}
        self.managed: Dict[str, Dict[str, List[Dict[str, Any]]]] = {}
        self.rv = 1
        self.ever_latest: set[str] = set()

    def _next_rv(self) -> str:
        self.rv += 1
        return str(self.rv)

    def _reconcile(self, name: str, ns: str, spec: Dict[str, Any], *, is_update: bool) -> None:
        img = spec.get("kubeadpImage") or "ghcr.io/cjblackout/kubeadp-agent:2026.12.9"
        if img.endswith(":latest"):
            self.ever_latest.add(name)
        pull_policy = "Always" if img.endswith(":latest") else "IfNotPresent"
        repo_pull_policy = pull_policy

        # Planted defect fed9a607: repo-sync container ignores propagated pullPolicy
        # on live-updated Agent (detected by rule b: same end state vs fresh Agent).
        if self.defect == "fed9a607" and is_update and name == "live-agent-a" and spec.get("kubeadpImage"):
            repo_pull_policy = "IfNotPresent" if pull_policy == "Always" else "Always"

        # Planted defect eea9ef75: reverting a custom :latest image leaves Always
        # pullPolicy instead of restoring IfNotPresent (detected by rule c: revert).
        if self.defect == "eea9ef75" and name in self.ever_latest and not img.endswith(":latest"):
            pull_policy = "Always"

        dep = {
            "metadata": {
                "name": f"{name}-server",
                "namespace": ns,
                "labels": {"kubeadp.io/agent": name},
                "resourceVersion": self._next_rv(),
                "creationTimestamp": "2027-01-02T00:00:00Z",
                "annotations": {"kubeadp.io/config-hash": f"h-{len(spec)}-{name}"},
            },
            "spec": {
                "containers": [
                    {"name": "kubeadp-agent", "image": img, "imagePullPolicy": pull_policy},
                    {"name": "repo-sync", "image": img, "imagePullPolicy": repo_pull_policy},
                ],
                "port": spec.get("port", 4096),
                "maxConcurrentJobs": spec.get("maxConcurrentJobs", 4),
            },
        }
        svc = {
            "metadata": {
                "name": f"{name}-svc",
                "namespace": ns,
                "labels": {"kubeadp.io/agent": name},
                "resourceVersion": self._next_rv(),
            },
            "spec": {"port": spec.get("port", 4096)},
        }
        self.managed[name] = {"deployment": [dep], "service": [svc]}

        if spec.get("maxConcurrentJobs", 1) < 0 or spec.get("port", 4096) > 65535 or spec.get("engine") == "nonexistent-engine":
            conds = [{"type": "Ready", "status": "False", "reason": "InvalidConfig", "message": "invalid spec field"}]
        else:
            conds = [{"type": "Ready", "status": "True", "reason": "Ready", "message": "ok"}]
        self.agents[name] = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Agent",
            "metadata": {"name": name, "namespace": ns, "generation": 1},
            "spec": copy.deepcopy(spec),
            "status": {"observedGeneration": 1, "conditions": conds},
        }

    def get(self, kind: str, name: str, namespace: str) -> Optional[Dict[str, Any]]:
        if kind == "agent":
            return copy.deepcopy(self.agents.get(name))
        return None

    def put(self, obj: Dict[str, Any]) -> Dict[str, Any]:
        name = obj["metadata"]["name"]
        ns = obj["metadata"]["namespace"]
        is_update = name in self.agents
        self._reconcile(name, ns, obj.get("spec") or {}, is_update=is_update)
        return {"stdout": "ok"}

    def list(self, kind: str, namespace: str) -> List[Dict[str, Any]]:
        out: List[Dict[str, Any]] = []
        for by_kind in self.managed.values():
            for item in by_kind.get(kind, []):
                if self.defect == "634a9a16" and kind == "service":
                    # Planted defect 634a9a16: reconcileService updates Service on
                    # every reconcile even when unchanged, bumping resourceVersion.
                    item["metadata"]["resourceVersion"] = self._next_rv()
                out.append(copy.deepcopy(item))
        return out


class AgentLiveTests(unittest.TestCase):
    def _base_spec(self) -> Dict[str, Any]:
        return {
            "engine": "opencode",
            "teamRef": {"name": "journeys"},
            "projects": [{"name": "mock-project"}],
            "kubeadpImage": "ghcr.io/cjblackout/kubeadp-agent:2026.12.9",
        }

    def test_translate_schema_and_forbidden_fields(self) -> None:
        stats: Dict[str, int] = {}
        sample = {
            "type": "object",
            "x-kubernetes-preserve-unknown-fields": True,
            "x-kubernetes-validations": [{"rule": "true"}],
            "properties": {
                "size": {"x-kubernetes-int-or-string": True},
                "privileged": {"type": "boolean"},
                "hostNetwork": {"type": "boolean"},
                "label": {"type": "string", "pattern": r"^\p{L}+$"},
            },
            "required": ["privileged", "size"],
        }
        tr = agent_live.translate_schema(sample, stats)
        self.assertEqual(tr["additionalProperties"], True)
        self.assertNotIn("privileged", tr["properties"])
        self.assertNotIn("hostNetwork", tr["properties"])
        self.assertNotIn("privileged", tr["required"])
        self.assertEqual(tr["properties"]["size"], {"anyOf": [{"type": "integer"}, {"type": "string"}]})
        self.assertNotIn(r"\p{", tr["properties"]["label"]["pattern"])
        self.assertEqual(stats["dropped_privileged"], 2)

        strategies, crd_stats = agent_live.load_agent_field_strategies()
        self.assertEqual(len(strategies), 30)
        self.assertEqual(crd_stats["x-kubernetes-int-or-string"], 15)
        self.assertEqual(crd_stats["x-kubernetes-preserve-unknown-fields"], 2)
        self.assertEqual(crd_stats["x-kubernetes-validations"], 9)
        self.assertGreater(crd_stats["dropped_privileged"], 0)

    def test_rate_limiter_caps_at_5_rps(self) -> None:
        lim = agent_live.RateLimiter(max_rps=5.0)
        t0 = time.monotonic()
        for _ in range(4):
            lim.wait()
        elapsed = time.monotonic() - t0
        self.assertEqual(lim.calls, 4)
        self.assertGreaterEqual(elapsed, 0.55)

    def test_healthy_fake_passes_and_reports_metrics(self) -> None:
        cluster = FakeAgentCluster()
        adapter = agent_live.AgentAdapter(cluster, "kubeadp-trial-live", max_rps=1000.0, settle_s=0.0)
        strategies, _ = agent_live.load_agent_field_strategies()
        cls = agent_live.build_agent_machine(adapter, strategies, self._base_spec())
        cls.TestCase.settings = settings(
            max_examples=12,
            stateful_step_count=8,
            deadline=None,
            database=None,
            phases=[Phase.generate],
            suppress_health_check=[HealthCheck.too_slow, HealthCheck.filter_too_much, HealthCheck.data_too_large],
        )
        cls.TestCase("runTest").runTest()
        reached = sorted(cls.metrics["fields_reached"])
        avg_s = sum(cls.metrics["step_times"]) / len(cls.metrics["step_times"])
        print(f"\n[healthy] fields_reached={len(reached)}/{len(strategies)} avg_step_s={avg_s:.4f} steps_in_30m={int(1800/max(avg_s,1e-6))}")
        self.assertGreater(len(reached), 0)

    def test_planted_defect_fed9a607_detected_by_rule_b(self) -> None:
        cluster = FakeAgentCluster(defect="fed9a607")
        adapter = agent_live.AgentAdapter(cluster, "kubeadp-trial-b", max_rps=1000.0, settle_s=0.0)
        adapter.apply_agent(adapter.agent_name, self._base_spec())
        spec = dict(self._base_spec(), kubeadpImage="ghcr.io/cjblackout/kubeadp-agent:latest")
        adapter.apply_agent(adapter.agent_name, spec)
        errs = agent_live.check_rules(adapter, spec, None, ["kubeadpImage"], is_revert=False)
        self.assertTrue(any(e.startswith("(b)") for e in errs), errs)
        print("\n[fed9a607 rule b]:", errs)

    def test_planted_defect_eea9ef75_detected_by_rule_c(self) -> None:
        cluster = FakeAgentCluster(defect="eea9ef75")
        adapter = agent_live.AgentAdapter(cluster, "kubeadp-trial-c", max_rps=1000.0, settle_s=0.0)
        base = self._base_spec()
        adapter.apply_agent(adapter.agent_name, base)
        prev_norm = agent_live.normalize_objects(adapter.managed_objects(adapter.agent_name), adapter.agent_name)
        adapter.apply_agent(adapter.agent_name, dict(base, kubeadpImage="ghcr.io/cjblackout/kubeadp-agent:latest"))
        adapter.apply_agent(adapter.agent_name, base)
        errs = agent_live.check_rules(adapter, base, prev_norm, ["kubeadpImage"], is_revert=True)
        self.assertTrue(any(e.startswith("(c)") for e in errs), errs)
        print("\n[eea9ef75 rule c]:", errs)

    def test_planted_defect_634a9a16_detected_by_rule_d(self) -> None:
        cluster = FakeAgentCluster(defect="634a9a16")
        adapter = agent_live.AgentAdapter(cluster, "kubeadp-trial-d", max_rps=1000.0, settle_s=0.0)
        base = self._base_spec()
        adapter.apply_agent(adapter.agent_name, base)
        errs = agent_live.check_rules(adapter, base, None, ["port"], is_revert=False)
        self.assertTrue(any(e.startswith("(d)") for e in errs), errs)
        print("\n[634a9a16 rule d]:", errs)


if __name__ == "__main__":
    unittest.main(verbosity=2)
