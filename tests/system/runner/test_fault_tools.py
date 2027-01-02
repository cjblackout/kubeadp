# Copyright Contributors to the kubeadp project
"""Every command of a real tool (helm, openssl) that the fault scenarios run
must be exercised here with a recording stand-in on PATH that compares the
exact argument list. A subprocess call no test runs is an unproven claim (the
duplicated-verb helm bug shipped that way): kubectl is never invoked by these
scenarios, so only helm and openssl are covered."""
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace

ROOT = Path(__file__).resolve().parents[3]
sys.path[:0] = [str(ROOT / p) for p in ("tests/system/model", "tests/system",
                                        "tests/coverage", "tests/system/runner",
                                        "tests/system/mocks")]

import contract as c  # noqa: E402

c.load()
_faults = sys.modules["model_rows_faults"]


def _fake_ctx():
    """A ctx good enough for the fault helpers: record-only asserts that never
    raise (the real ctx asserts the same way), and a workdir root."""
    class _Ctx:
        env = SimpleNamespace(workdir_root=None)

        def assert_true(self, label, cond, detail=""):
            pass  # record-only, like framework.Context

    return _Ctx()


class RecordingStandInTest(unittest.TestCase):
    """A fake `helm`/`openssl` on PATH that appends every argv to a file and
    exits with TOOL_RC writing TOOL_OUT, plus the original PATH underneath."""

    @classmethod
    def setUpClass(cls):
        cls._tmp = tempfile.TemporaryDirectory()
        cls.dir = cls._tmp.name
        script = (
            "#!/usr/bin/env python3\n"
            "import json, os, sys\n"
            "with open(os.environ['REC_FILE'], 'a') as _f:\n"
            "    _f.write(json.dumps([os.path.basename(sys.argv[0])]"
            " + sys.argv[1:]) + '\\n')\n"
            "sys.stdout.write(os.environ.get('TOOL_OUT', ''))\n"
            "sys.exit(int(os.environ.get('TOOL_RC', '0')))\n"
        )
        for name in ("helm", "openssl"):
            path = os.path.join(cls.dir, name)
            with open(path, "w") as f:
                f.write(script)
            os.chmod(path, 0o755)
        cls.old_path = os.environ["PATH"]
        os.environ["PATH"] = cls.dir + os.pathsep + cls.old_path
        cls.rec = os.path.join(cls.dir, "rec.txt")
        os.environ["REC_FILE"] = cls.rec
        os.environ.pop("TOOL_OUT", None)
        os.environ.pop("TOOL_RC", None)

    @classmethod
    def tearDownClass(cls):
        os.environ["PATH"] = cls.old_path
        os.environ.pop("REC_FILE", None)
        cls._tmp.cleanup()

    def setUp(self):
        if os.path.exists(self.rec):
            os.unlink(self.rec)

    def env(self, out="", rc=0):
        os.environ["TOOL_OUT"] = out
        os.environ["TOOL_RC"] = str(rc)

    def recorded(self):
        lines = []
        if os.path.exists(self.rec):
            with open(self.rec) as f:
                lines = [json.loads(ln) for ln in f if ln.strip()]
        return lines

    def test_helm_get_values_exact_argv_and_unreadable_is_notclaimed(self):
        ctx = _fake_ctx()
        self.env(out="a: b\n")
        got = _faults._helm_get_values(ctx, "kubeadp", "kubeadp-system")
        self.assertEqual(got, "a: b\n")
        self.assertEqual(self.recorded(),
                         [["helm", "get", "values", "kubeadp",
                           "-n", "kubeadp-system", "-o", "yaml"]])

        self.setUp()
        self.env(rc=1, out="")
        with self.assertRaises(c.NotClaimed):
            _faults._helm_get_values(ctx, "kubeadp", "kubeadp-system")
        self.assertEqual(self.recorded(),
                         [["helm", "get", "values", "kubeadp",
                           "-n", "kubeadp-system", "-o", "yaml"]])

    def test_helm_list_exact_argv_and_chart_version_parsing(self):
        ctx = _fake_ctx()
        self.env(out='[{"name":"kubeadp","chart":"kubeadp-0.0.0"}]')
        ver = _faults._installed_chart_version(ctx, "kubeadp", "kubeadp-system")
        self.assertEqual(ver, "0.0.0")
        self.assertEqual(self.recorded(),
                         [["helm", "list", "-n", "kubeadp-system", "-o", "json"]])

        self.setUp()
        self.env(out='[]')
        with self.assertRaises(c.NotClaimed):
            _faults._installed_chart_version(ctx, "kubeadp", "kubeadp-system")

        self.setUp()
        self.env(rc=1)
        with self.assertRaises(c.NotClaimed):
            _faults._installed_chart_version(ctx, "kubeadp", "kubeadp-system")

    def test_helm_uninstall_exact_argv(self):
        ctx = _fake_ctx()
        self.env()
        _faults._helm_uninstall_release(ctx, "kubeadp", "kubeadp-system")
        self.assertEqual(self.recorded(),
                         [["helm", "uninstall", "kubeadp", "-n", "kubeadp-system"]])

    def test_helm_install_exact_argv(self):
        ctx = _fake_ctx()
        self.env()
        chart = _faults._repo_chart()
        _faults._helm_install_release(ctx, "kubeadp", chart,
                                      "/tmp/values.yaml", "kubeadp-system")
        self.assertEqual(self.recorded(),
                         [["helm", "install", "kubeadp", chart, "-n",
                           "kubeadp-system", "-f", "/tmp/values.yaml", "--wait"]])

        # a non-zero helm install is a recorded failure, never an exception
        self.setUp()
        _calls = []
        class _Ctx(SimpleNamespace):
            def assert_true(self, label, cond, detail=""):
                _calls.append((label, cond, detail))
        self.env(rc=2, out="boom")
        _faults._helm_install_release(_Ctx(), "kubeadp", chart,
                                      "/tmp/values.yaml", "kubeadp-system")
        self.assertEqual(_calls[0][0], "helm.install-release.ok")
        self.assertFalse(_calls[0][1])

    def test_helm_value_differ_compares_splits(self):
        ctx = _fake_ctx()
        self.env(out="a: b\nc: d\n")
        self.assertFalse(_faults._helm_values_differ(
            ctx, "kubeadp", "kubeadp-system", "a: b\nc: d\n"))
        self.assertTrue(_faults._helm_values_differ(
            ctx, "kubeadp", "kubeadp-system", "a: b\n"))
        self.assertEqual(self.recorded(),
                         [["helm", "get", "values", "kubeadp",
                           "-n", "kubeadp-system", "-o", "yaml"],
                          ["helm", "get", "values", "kubeadp",
                           "-n", "kubeadp-system", "-o", "yaml"]])

    def test_openssl_expired_cert_pair_exact_argv(self):
        base = os.path.join(self.dir, "certbase")
        os.makedirs(base, exist_ok=True)
        self.env()
        # the stand-in never writes the cert files, so _expired_cert_pair stops
        # at the missing file; the argv it recorded is what we assert.
        try:
            _faults._expired_cert_pair(base)
        except OSError:
            pass
        crt = os.path.join(base, "crt.pem")
        key = os.path.join(base, "key.pem")
        self.assertEqual(self.recorded(),
                         [["openssl", "req", "-x509", "-newkey", "rsa:2048",
                           "-nodes", "-keyout", key, "-out", crt, "-days", "-1",
                           "-subj", "/CN=quota.kubeadp.io"]])

    def test_openssl_cert_still_valid_uses_rc(self):
        self.env(rc=0)
        self.assertTrue(_faults._cert_still_valid("a certificate"))
        line = self.recorded()[0]
        self.assertEqual(line[0], "openssl")
        self.assertEqual(line[1:3], ["x509", "-in"])
        self.assertIn("-checkend", line)
        self.assertIn("0", line)
        self.assertIn("-noout", line)

        self.setUp()
        self.env(rc=1)
        self.assertFalse(_faults._cert_still_valid("a certificate"))

        self.setUp()
        self.env(rc=0)
        self.assertFalse(_faults._cert_still_valid(""))
        self.assertEqual(self.recorded(), [])  # empty needs no tool call


if __name__ == "__main__":
    unittest.main()
