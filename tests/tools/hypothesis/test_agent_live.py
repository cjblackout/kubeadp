#!/usr/bin/env python3
"""Unit tests and delayed-fake / planted-defect proofs for live Agent changes."""

from __future__ import annotations

import copy
import time
import unittest
from typing import Any, Dict, List, Optional

from hypothesis import HealthCheck, Phase, settings

import agent_live
from truth import ClusterError


class FakeAgentCluster:
    """In-memory Agent controller fake supporting delayed reconciliation and defects."""

    def __init__(
        self,
        defect: Optional[str] = None,
        *,
        lag_polls: int = 0,
        never_reconcile: bool = False,
        refuse_port: bool = False,
    ) -> None:
        self.defect = defect
        self.lag_polls = lag_polls
        self.never_reconcile = never_reconcile
        self.refuse_port = refuse_port
        self.agents: Dict[str, Dict[str, Any]] = {}
        self.managed: Dict[str, Dict[str, List[Dict[str, Any]]]] = {}
        self.gen: Dict[str, int] = {}
        self.obs: Dict[str, int] = {}
        self.pending_polls: Dict[str, int] = {}
        self.rv = 1
        self.ever_latest: set[str] = set()
        self.provisioned_calls = 0

    def _next_rv(self) -> str:
        self.rv += 1
        return str(self.rv)

    def create_agent(
        self,
        name: str,
        namespace: str,
        spec: Dict[str, Any],
        wait_ready: bool = True,
    ) -> Dict[str, Any]:
        self.provisioned_calls += 1
        full_spec = {
            "engine": "opencode",
            "teamRef": {"name": "journeys"},
            "projects": [{"name": "mock-project"}],
            "kubeadpImage": "ghcr.io/cjblackout/kubeadp-agent:2026.12.9",
        }
        full_spec.update(spec)
        self.put(
            {
                "apiVersion": "kubeadp.io/v1alpha1",
                "kind": "Agent",
                "metadata": {"name": name, "namespace": namespace},
                "spec": full_spec,
            }
        )
        return copy.deepcopy(self.agents[name])

    def _reconcile(
        self,
        name: str,
        ns: str,
        spec: Dict[str, Any],
        *,
        is_update: bool,
    ) -> None:
        img = spec.get("kubeadpImage") or "ghcr.io/cjblackout/kubeadp-agent:2026.12.9"
        if img.endswith(":latest"):
            self.ever_latest.add(name)
        pull_policy = "Always" if img.endswith(":latest") else "IfNotPresent"
        repo_pull_policy = pull_policy

        if self.defect == "fed9a607" and is_update and name == "live-agent-a" and spec.get("kubeadpImage"):
            repo_pull_policy = "IfNotPresent" if pull_policy == "Always" else "Always"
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

        if self.defect == "bad_rule_a":
            conds = [
                {
                    "type": "Ready",
                    "status": "False",
                    "reason": "GenericReason",
                    "message": "something went wrong",
                }
            ]
        elif spec.get("maxConcurrentJobs", 1) < 0:
            conds = [
                {
                    "type": "Ready",
                    "status": "False",
                    "reason": "InvalidConfig",
                    "message": "maxConcurrentJobs must be >= 0",
                }
            ]
        elif spec.get("port", 4096) > 65535:
            conds = [
                {
                    "type": "Ready",
                    "status": "False",
                    "reason": "InvalidConfig",
                    "message": "port out of range",
                }
            ]
        elif spec.get("engine") == "nonexistent-engine":
            conds = [
                {
                    "type": "Ready",
                    "status": "False",
                    "reason": "InvalidConfig",
                    "message": "unknown engine nonexistent-engine",
                }
            ]
        else:
            conds = [{"type": "Ready", "status": "True", "reason": "Ready", "message": "ok"}]

        self.gen[name] = self.gen.get(name, 0) + 1
        if self.never_reconcile:
            self.obs[name] = 0
            self.pending_polls[name] = 10**6
        elif self.lag_polls > 0:
            self.pending_polls[name] = self.lag_polls
        else:
            self.obs[name] = self.gen[name]
            self.pending_polls[name] = 0

        self.agents[name] = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Agent",
            "metadata": {"name": name, "namespace": ns, "generation": self.gen[name]},
            "spec": copy.deepcopy(spec),
            "status": {"observedGeneration": self.obs.get(name, 0), "conditions": conds},
        }

    def get(self, kind: str, name: str, namespace: str) -> Optional[Dict[str, Any]]:
        if kind != "agent" or name not in self.agents:
            return None
        ag = self.agents[name]
        if self.pending_polls.get(name, 0) > 0 and not self.never_reconcile:
            self.pending_polls[name] -= 1
            if self.pending_polls[name] == 0:
                self.obs[name] = self.gen[name]
                ag["status"]["observedGeneration"] = self.obs[name]
        return copy.deepcopy(ag)

    def put(self, obj: Dict[str, Any]) -> Dict[str, Any]:
        spec = obj.get("spec") or {}
        if self.refuse_port and spec.get("port", 4096) > 65535:
            raise ClusterError("admission refused: spec.port must be <= 65535")
        name = obj["metadata"]["name"]
        ns = obj["metadata"]["namespace"]
        is_update = name in self.agents
        self._reconcile(name, ns, spec, is_update=is_update)
        return {"stdout": "ok"}

    def list(self, kind: str, namespace: str) -> List[Dict[str, Any]]:
        out: List[Dict[str, Any]] = []
        for by_kind in self.managed.values():
            for item in by_kind.get(kind, []):
                if self.defect == "634a9a16" and kind == "service":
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
        self.assertEqual(tr["properties"]["size"], {"anyOf": [{"type": "integer"}, {"type": "string"}]})
        self.assertNotIn(r"\p{", tr["properties"]["label"]["pattern"])
        self.assertEqual(stats["dropped_privileged"], 2)

        strategies, crd_stats = agent_live.load_agent_field_strategies()
        self.assertEqual(len(strategies), 30)
        self.assertGreater(crd_stats["dropped_privileged"], 0)

    def test_rate_limiter_caps_at_5_rps(self) -> None:
        lim = agent_live.RateLimiter(max_rps=5.0)
        t0 = time.monotonic()
        for _ in range(4):
            lim.wait()
        self.assertGreaterEqual(time.monotonic() - t0, 0.55)

    def test_delayed_healthy_fake_passes_and_provisions_agent(self) -> None:
        cluster = FakeAgentCluster(lag_polls=3)
        adapter = agent_live.AgentAdapter(
            cluster,
            "kubeadp-trial-delayed",
            max_rps=1000.0,
            settle_s=0.0,
            wait_timeout=5.0,
            poll_interval=0.01,
        )
        base = adapter.provision_base_agent()
        self.assertEqual(cluster.provisioned_calls, 1)
        strategies, _ = agent_live.load_agent_field_strategies()
        cls = agent_live.build_agent_machine(adapter, strategies, base)
        cls.TestCase.settings = settings(
            max_examples=8,
            stateful_step_count=6,
            deadline=None,
            database=None,
            phases=[Phase.generate],
            suppress_health_check=[
                HealthCheck.too_slow,
                HealthCheck.filter_too_much,
                HealthCheck.data_too_large,
            ],
        )
        cls.TestCase("runTest").runTest()
        self.assertGreater(len(cls.metrics["fields_reached"]), 0)

    def test_never_reconciling_fake_fails(self) -> None:
        cluster = FakeAgentCluster(never_reconcile=True)
        adapter = agent_live.AgentAdapter(
            cluster,
            "kubeadp-trial-stuck",
            max_rps=1000.0,
            settle_s=0.0,
            wait_timeout=0.1,
            poll_interval=0.01,
        )
        base = adapter.provision_base_agent()
        errs = agent_live.check_rules(adapter, base, None, ["port"], is_revert=False)
        self.assertTrue(any("timed out waiting for observedGeneration" in e for e in errs), errs)

    def test_rule_a_rejects_generic_reason_without_field_or_value(self) -> None:
        cluster = FakeAgentCluster(defect="bad_rule_a")
        adapter = agent_live.AgentAdapter(
            cluster,
            "kubeadp-trial-rule-a",
            max_rps=1000.0,
            settle_s=0.0,
            wait_timeout=1.0,
            poll_interval=0.01,
        )
        base = adapter.provision_base_agent()
        errs = agent_live.check_rules(adapter, base, None, ["port"], is_revert=False)
        self.assertTrue(any("does not name changed field/value" in e for e in errs), errs)

    def test_refused_apply_naming_field_passes_when_unchanged(self) -> None:
        cluster = FakeAgentCluster(refuse_port=True)
        adapter = agent_live.AgentAdapter(
            cluster,
            "kubeadp-trial-refused",
            max_rps=1000.0,
            settle_s=0.0,
            wait_timeout=1.0,
            poll_interval=0.01,
        )
        base = adapter.provision_base_agent()
        prev_norm = agent_live.normalize_objects(
            adapter.managed_objects(adapter.agent_name),
            adapter.agent_name,
        )
        ok, err = adapter.apply_agent(adapter.agent_name, dict(base, port=99999))
        self.assertFalse(ok)
        errs = agent_live.check_rules(
            adapter,
            base,
            prev_norm,
            ["port"],
            is_revert=False,
            patch={"port": 99999},
            apply_accepted=ok,
            apply_error=err,
        )
        self.assertEqual(errs, [])

    def test_server_assigned_fields_ignored_and_real_diff_printed(self) -> None:
        objs_a = {
            "service": [
                {
                    "metadata": {"name": "live-agent-a-svc", "resourceVersion": "10"},
                    "spec": {
                        "clusterIP": "10.96.0.10",
                        "clusterIPs": ["10.96.0.10"],
                        "healthCheckNodePort": 31001,
                        "ports": [{"name": "http", "port": 4096, "nodePort": 30001}],
                    },
                }
            ],
            "pvc": [
                {
                    "metadata": {
                        "name": "live-agent-a-ws",
                        "annotations": {
                            "pv.kubernetes.io/bind-completed": "yes",
                            "pv.kubernetes.io/bound-by-controller": "yes",
                            "volume.beta.kubernetes.io/storage-provisioner": "rancher.io/local-path",
                        },
                    },
                    "spec": {"volumeName": "pvc-1111", "resources": {"requests": {"storage": "1Gi"}}},
                }
            ],
            "serviceaccount": [
                {
                    "metadata": {"name": "kubeadp-agent-live-agent-a"},
                    "secrets": [{"name": "kubeadp-agent-live-agent-a-token-aaa"}],
                }
            ],
            "deployment": [
                {
                    "metadata": {
                        "name": "live-agent-a-server",
                        "annotations": {"deployment.kubernetes.io/revision": "1"},
                    },
                    "spec": {"replicas": 1},
                }
            ],
            "secret": [
                {
                    "metadata": {"name": "live-agent-a-tok"},
                    "data": {"token": "aaa", "ca.crt": "bbb", "namespace": "ns-a"},
                }
            ],
        }
        objs_b = {
            "service": [
                {
                    "metadata": {"name": "live-agent-b-svc", "resourceVersion": "20"},
                    "spec": {
                        "clusterIP": "10.96.0.20",
                        "clusterIPs": ["10.96.0.20"],
                        "healthCheckNodePort": 31002,
                        "ports": [{"name": "http", "port": 4096, "nodePort": 30002}],
                    },
                }
            ],
            "pvc": [
                {
                    "metadata": {
                        "name": "live-agent-b-ws",
                        "annotations": {
                            "pv.kubernetes.io/bind-completed": "yes",
                            "pv.kubernetes.io/bound-by-controller": "yes",
                            "volume.kubernetes.io/storage-provisioner": "ebs.csi.aws.com",
                            "volume.kubernetes.io/selected-node": "node-2",
                        },
                    },
                    "spec": {"volumeName": "pvc-2222", "resources": {"requests": {"storage": "1Gi"}}},
                }
            ],
            "serviceaccount": [
                {
                    "metadata": {"name": "kubeadp-agent-live-agent-b"},
                    "secrets": [{"name": "kubeadp-agent-live-agent-b-token-bbb"}],
                }
            ],
            "deployment": [
                {
                    "metadata": {
                        "name": "live-agent-b-server",
                        "annotations": {"deployment.kubernetes.io/revision": "7"},
                    },
                    "spec": {"replicas": 1},
                }
            ],
            "secret": [
                {
                    "metadata": {"name": "live-agent-b-tok"},
                    "data": {"token": "zzz", "ca.crt": "yyy", "namespace": "ns-b"},
                }
            ],
        }
        na = agent_live.normalize_objects(objs_a, "live-agent-a")
        nb = agent_live.normalize_objects(objs_b, "live-agent-b")
        self.assertEqual(agent_live.diff_objects(na, nb), [])

        objs_b["deployment"][0]["spec"]["replicas"] = 2
        nb2 = agent_live.normalize_objects(objs_b, "live-agent-b")
        diffs = agent_live.diff_objects(na, nb2)
        self.assertEqual(diffs, ["deployment[0].spec.replicas: 1 != 2"])

    def test_planted_defect_fed9a607_detected_by_rule_b(self) -> None:
        cluster = FakeAgentCluster(defect="fed9a607")
        adapter = agent_live.AgentAdapter(cluster, "kubeadp-trial-b", max_rps=1000.0, settle_s=0.0)
        base = adapter.provision_base_agent()
        spec = dict(base, kubeadpImage="ghcr.io/cjblackout/kubeadp-agent:latest")
        adapter.apply_agent(adapter.agent_name, spec)
        errs = agent_live.check_rules(adapter, spec, None, ["kubeadpImage"], is_revert=False)
        self.assertTrue(any(e.startswith("(b)") for e in errs), errs)

    def test_planted_defect_eea9ef75_detected_by_rule_c(self) -> None:
        cluster = FakeAgentCluster(defect="eea9ef75")
        adapter = agent_live.AgentAdapter(cluster, "kubeadp-trial-c", max_rps=1000.0, settle_s=0.0)
        base = adapter.provision_base_agent()
        prev_norm = agent_live.normalize_objects(
            adapter.managed_objects(adapter.agent_name),
            adapter.agent_name,
        )
        adapter.apply_agent(adapter.agent_name, dict(base, kubeadpImage="ghcr.io/cjblackout/kubeadp-agent:latest"))
        adapter.apply_agent(adapter.agent_name, base)
        errs = agent_live.check_rules(adapter, base, prev_norm, ["kubeadpImage"], is_revert=True)
        self.assertTrue(any(e.startswith("(c)") for e in errs), errs)

    def test_planted_defect_634a9a16_detected_by_rule_d(self) -> None:
        cluster = FakeAgentCluster(defect="634a9a16")
        adapter = agent_live.AgentAdapter(cluster, "kubeadp-trial-d", max_rps=1000.0, settle_s=0.0)
        base = adapter.provision_base_agent()
        errs = agent_live.check_rules(adapter, base, None, ["port"], is_revert=False)
        self.assertTrue(any(e.startswith("(d)") for e in errs), errs)

    def test_round_robin_reaches_all_fields_and_fresh_only_at_teardown(self) -> None:
        import tempfile
        from pathlib import Path

        cluster = FakeAgentCluster()
        with tempfile.TemporaryDirectory() as rdir:
            res = agent_live.run_live(
                cluster,
                "kubeadp-trial-rr",
                budget_minutes=1.0,
                seed=123,
                report_dir=Path(rdir),
                max_rps=1000.0,
                settle_seconds=0.0,
                wait_timeout=2.0,
                max_examples=3,
                step_count=8,
                batch_size=6,
                min_fields=20,
            )
        self.assertEqual(res["status"], "passed", res)
        self.assertGreaterEqual(res["fields_reached"], 20, res)
        self.assertGreaterEqual(res["fields_attempted"], 20, res)
        self.assertLess(res["fresh_checks"], 10, res)

    def test_insufficient_coverage_fails_nonzero(self) -> None:
        import tempfile
        from pathlib import Path

        cluster = FakeAgentCluster()
        with tempfile.TemporaryDirectory() as rdir:
            res = agent_live.run_live(
                cluster,
                "kubeadp-trial-lowcov",
                budget_minutes=1.0,
                seed=123,
                report_dir=Path(rdir),
                max_rps=1000.0,
                settle_seconds=0.0,
                wait_timeout=2.0,
                max_examples=1,
                step_count=1,
                batch_size=1,
                min_fields=20,
            )
        self.assertEqual(res["status"], "insufficient_coverage", res)
        self.assertIn("minimum required: 20", res["error"])


if __name__ == "__main__":
    unittest.main(verbosity=2)
