# Copyright Contributors to the kubeadp project
"""Unit tests for offline CRD validation parity in runner/crd_validate.py."""
from __future__ import annotations

import sys
import unittest
from pathlib import Path

_RUNNER = Path(__file__).resolve().parent
_REPO = _RUNNER.parents[2]
sys.path.insert(0, str(_RUNNER))
import crd_validate as cv  # noqa: E402


class TestCRDValidateParity(unittest.TestCase):
    def test_kubeadpconfig_must_be_named_cluster(self):
        bad = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "KubeadpConfig",
            "metadata": {"name": "sys-r615-kubeadpconfig"},
            "spec": {"a2a": {"audit": {}}},
        }
        with self.assertRaises(cv.CRDValidationError) as cm:
            cv.validate_cr(bad, _REPO)
        self.assertIn("must be named 'cluster'", str(cm.exception))

        good = dict(bad, metadata={"name": "cluster"})
        cv.validate_cr(good, _REPO)

    def test_access_role_requires_namespace(self):
        job_bad = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Job",
            "metadata": {"name": "j1", "namespace": "ns"},
            "spec": {
                "agentRef": {"name": "a"},
                "project": "p",
                "model": "m",
                "access": {"roles": [{"kind": "Role", "name": "r"}]},
            },
        }
        with self.assertRaises(cv.CRDValidationError) as cm:
            cv.validate_cr(job_bad, _REPO)
        self.assertIn("must specify a namespace", str(cm.exception))

        job_good = {
            **job_bad,
            "spec": {
                **job_bad["spec"],
                "access": {"roles": [{"kind": "Role", "name": "r", "namespace": "ns"}]},
            },
        }
        cv.validate_cr(job_good, _REPO)

        cj_bad = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "CronJob",
            "metadata": {"name": "cj1", "namespace": "ns"},
            "spec": {
                "schedule": "*/5 * * * *",
                "jobTemplate": {"spec": job_bad["spec"]},
            },
        }
        with self.assertRaises(cv.CRDValidationError) as cm:
            cv.validate_cr(cj_bad, _REPO)
        self.assertIn("must specify a namespace", str(cm.exception))

    def test_defaulted_required_field_is_accepted_when_omitted(self):
        sess = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentSession",
            "metadata": {"name": "sess-1", "namespace": "ns"},
            "spec": {
                "agentRef": {"name": "a"},
                "project": "p",
                "model": "m",
            },
        }
        cv.validate_cr(sess, _REPO)

    def test_empty_model_is_refused(self):
        job = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Job",
            "metadata": {"name": "j1", "namespace": "ns"},
            "spec": {
                "agentRef": {"name": "a"},
                "project": "p",
                "model": "",
            },
        }
        with self.assertRaises(cv.CRDValidationError) as cm:
            cv.validate_cr(job, _REPO)
        self.assertIn("model is required", str(cm.exception))

    def test_quota_single_field_only_triggers_pair_rule(self):
        agent = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Agent",
            "metadata": {"name": "a1", "namespace": "ns"},
            "spec": {
                "projects": [{"name": "p"}],
                "teamRef": {"name": "t"},
                "quota": {"maxJobStarts": 10},
            },
        }
        with self.assertRaises(cv.CRDValidationError) as cm:
            cv.validate_cr(agent, _REPO)
        self.assertEqual(len(cm.exception.errors), 1)
        self.assertIn("must be set together", cm.exception.errors[0])

    def test_root_spec_cel_names_spec(self):
        sess = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentSession",
            "metadata": {"name": "sess-2", "namespace": "ns"},
            "spec": {
                "agentRef": {"name": "a"},
                "project": "p",
                "model": "m",
                "grants": {"roPaths": ["/a"]},
                "sandbox": False,
            },
        }
        with self.assertRaises(cv.CRDValidationError) as cm:
            cv.validate_cr(sess, _REPO)
        self.assertIn("spec: grants require sandbox=true", cm.exception.errors)


if __name__ == "__main__":
    unittest.main()
