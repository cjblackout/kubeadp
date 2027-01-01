# Copyright Contributors to the kubeadp project
"""The offline products answer like the real client.

Two bugs escaped to the cluster because the offline doubles did not
behave like the product: a read of a stored value at the wrong path
(spec.spec.x instead of spec.x, where the row path starts at the
object) stayed invisible, and a double that answered the wrong type
(a bare dict instead of (status, parsed)) accepted the client misuse.
These tests pin the behaviour both offline products must share with the
real client:

- get_json answers (status, parsed), the real client's shape
- an accepted write is STORED and readable at the object-root path
  (spec.x), the way the API server stores it - a wrong path
  (spec.spec.x) then reads nothing, so the bug cannot hide offline
"""
import os
import shutil
import subprocess
import sys
import tempfile
import unittest

_RUNNER_DIR = os.path.dirname(os.path.abspath(__file__))
if _RUNNER_DIR not in sys.path:
    sys.path.insert(0, _RUNNER_DIR)


def _envs():
    """(name, cluster, rest) for both offline products."""
    from fake_product import FakeCluster, FakeREST
    from stub import make_stub_env

    wd = tempfile.mkdtemp(prefix="offline-truth-")
    fake = FakeCluster(wd)
    out = [("fake", fake, FakeREST(fake, "default"))]
    sc, sr, _fs = make_stub_env(wd)
    out.append(("stub", sc, sr))
    return out


class MockEngines(unittest.TestCase):
    def test_the_mocks_start_with_the_files_that_reach_the_pod(self):
        # A pod gets MOCK_FILES and nothing else of this repository.
        from truth import MOCK_FILES
        source = os.path.join(_RUNNER_DIR, "..", "mocks")
        with tempfile.TemporaryDirectory() as pod:
            for name in MOCK_FILES:
                shutil.copy(os.path.join(source, name), pod)
            for engine in ("antigravity", "claude-code", "opencode"):
                with self.subTest(engine=engine):
                    done = subprocess.run(
                        [sys.executable, os.path.join(pod, engine), "models"],
                        cwd=pod, env={"PATH": os.environ["PATH"], "HOME": pod},
                        capture_output=True, text=True, timeout=20)
                    self.assertNotIn("Traceback", done.stderr)


class OfflineTruth(unittest.TestCase):
    def test_get_json_answers_like_the_real_client(self):
        # The real client answers (status, parsed); both offline doubles
        # inherit the same mixin - pin it.
        for name, _cluster, rest in _envs():
            res = rest.get_json("/health")
            self.assertIsInstance(res, tuple, name)
            self.assertEqual(len(res), 2, name)
            self.assertIsInstance(res[0], int, name)

    def test_accepted_write_is_stored_at_the_object_root(self):
        # The bug that escaped: a stored-value read at the wrong path
        # (spec.spec.x). Both offline products must store the accepted
        # write, so the right path (spec.x) reads the value and the
        # wrong path (spec.spec.x) reads nothing.
        for name, cluster, rest in _envs():
            ns = "default"
            cluster.create_agent("offline-truth-a", ns,
                                 {"engine": "opencode", "suspend": False})
            code, _h, _raw = rest.request(
                "PATCH", "/api/v1/namespaces/%s/agents/offline-truth-a" % ns,
                {"spec": {"suspend": True}})
            self.assertIn(code, (200, 201, 202, 204), name)
            obj = cluster.get("agent", "offline-truth-a", ns) or {}
            spec = obj.get("spec") or {}
            self.assertIs(
                spec.get("suspend"), True,
                "%s: the accepted write is stored at the object-root "
                "path (spec.x)" % name)
            node = obj
            for part in ("spec", "spec", "suspend"):
                node = (node or {}).get(part)
            self.assertIsNone(
                node,
                "%s: the wrong path (spec.spec.x) reads nothing" % name)


if __name__ == "__main__":
    unittest.main()
