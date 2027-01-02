# Copyright Contributors to the kubeadp project
"""The J614 live-field sweep runs one kind after the other, Job first."""
import sys
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
sys.path[:0] = [str(ROOT / p) for p in (
    "tests/system/model", "tests/system", "tests/coverage",
    "tests/system/runner", "tests/system/mocks", "tests/system/journeys")]

import contract as c  # noqa: E402
c.load()

import j614_live_sweep as j614  # noqa: E402


def _kind(case):
    # The kind is the second dash-separated part of the case id:
    # "J614-Job-next-run" -> "Job", "J614-AgentTemplate-restart" -> "AgentTemplate".
    return case.case_id.split("-", 2)[1]


class TestJ614Order(unittest.TestCase):
    def test_job_is_swept_first(self):
        cases = j614.CASES
        self.assertTrue(cases, "J614 emits no case")
        job = [i for i, case in enumerate(cases) if _kind(case) == "Job"]
        self.assertTrue(job, "J614 emits no Job case")
        self.assertEqual(min(job), 0, "J614 must sweep Job first")

    def test_kinds_run_one_after_another(self):
        kinds = [_kind(case) for case in j614.CASES]
        for kind in set(kinds):
            idx = [i for i, k in enumerate(kinds) if k == kind]
            self.assertEqual(
                max(idx) - min(idx) + 1, len(idx),
                "kind %s is interleaved, not swept one after the others" % kind)


if __name__ == "__main__":
    unittest.main()
