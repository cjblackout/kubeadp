# Copyright Contributors to the kubeadp project
"""The controllable service proxy must REALLY pass a real service's answer
through in its healthy state (the reviewer required: check that the proxy
forwards to the real service and compare an answer of the real service through
it). This rushes the actual _PROXY_SCRIPT from faults.py against a local
upstream HTTP server and compares the answer received through the proxy with
the answer the real upstream gives directly, for the healthy (normal), the
holding (slow) and the faulting (refuses) modes."""
import os
import socket
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import urllib.error
import urllib.request
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
sys.path[:0] = [str(ROOT / p) for p in ("tests/system/model", "tests/system",
                                        "tests/coverage", "tests/system/runner",
                                        "tests/system/mocks")]

import contract as c  # noqa: E402

c.load()
_faults = sys.modules["model_rows_faults"]
_PROXY = _faults._PROXY_SCRIPT

_UPSTREAM_BODY = b"the-real-service-answer"


def _free_port():
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    p = s.getsockname()[1]
    s.close()
    return p


class _Upstream(BaseHTTPRequestHandler):
    """A local stand-in for the real service the proxy sits in front of."""

    def _reply(self):
        self.send_response(200)
        self.send_header("Content-Length", str(len(_UPSTREAM_BODY)))
        self.end_headers()
        self.wfile.write(_UPSTREAM_BODY)

    def do_GET(self):
        self._reply()

    def do_POST(self):
        self._reply()

    def log_message(self, *a):
        pass


class ProxyHealthyForwardTest(unittest.TestCase):
    """Run the real proxy script and prove it forwards the real answer."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.upstream = HTTPServer(("127.0.0.1", 0), _Upstream)
        self.up_port = self.upstream.server_address[1]
        threading.Thread(target=self.upstream.serve_forever,
                         daemon=True).start()
        script = os.path.join(self.tmp.name, "proxy.py")
        with open(script, "w") as f:
            f.write(_PROXY)
        self.data_port = _free_port()
        self.ctl_port = _free_port()
        env = dict(os.environ,
                   FAULT_UPSTREAM="http://127.0.0.1:%d" % self.up_port)
        self.proc = subprocess.Popen(
            ["python3", script, str(self.data_port), str(self.ctl_port)],
            env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        self._wait_ready()
        # always start healthy, whatever a previous test left in the mode file
        self._set_mode("normal")

    def tearDown(self):
        self.proc.terminate()
        try:
            self.proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            self.proc.kill()
        self.upstream.shutdown()
        self.upstream.server_close()
        self.tmp.cleanup()

    def _wait_ready(self):
        for _ in range(100):
            try:
                s = socket.create_connection(("127.0.0.1", self.ctl_port),
                                             timeout=0.2)
                s.close()
                return
            except OSError:
                time.sleep(0.05)
        self.fail("proxy control port never came up")

    def _set_mode(self, mode):
        urllib.request.urlopen("http://127.0.0.1:%d/mode?m=%s" %
                               (self.ctl_port, mode), data=b"").read()

    def _through_proxy(self):
        url = "http://127.0.0.1:%d/anything?x=1" % self.data_port
        return urllib.request.urlopen(url, timeout=15).read()

    def _direct_upstream(self):
        url = "http://127.0.0.1:%d/what" % self.up_port
        return urllib.request.urlopen(url, timeout=5).read()

    def test_healthy_proxy_returns_the_real_services_own_answer(self):
        """In the healthy state the proxy is a real forwarder: the answer the
        caller gets through it is the real service's own answer, byte for
        byte."""
        through = self._through_proxy()
        self.assertEqual(through, _UPSTREAM_BODY)

    def test_healthy_proxy_answer_matches_direct_upstream_answer(self):
        """Comparing the answer through the proxy with the real service's
        direct answer: they are identical (the proxy did not fake it)."""
        self.assertEqual(self._through_proxy(), self._direct_upstream())

    def test_slow_mode_holds_then_passes_the_real_answer_through(self):
        """The 'slow' fault holds, then still passes the REAL answer through
        (a cast run reads the real service's answer once the hold ends)."""
        self._set_mode("slow")
        t0 = time.time()
        through = self._through_proxy()
        self.assertGreaterEqual(time.time() - t0, 2.5)
        self.assertEqual(through, _UPSTREAM_BODY)

    def test_refuses_mode_is_a_real_fault_yet_healthy_returns(self):
        """The 'refuses' fault is a genuine 500 while set, and returning to
        'normal' restores the real pass-through: the healthy answer is real
        service data, so 'others go on' is proven, not faked."""
        self._set_mode("refuses")
        with self.assertRaises(urllib.error.HTTPError):
            self._through_proxy()
        self._set_mode("normal")
        self.assertEqual(self._through_proxy(), _UPSTREAM_BODY)


if __name__ == "__main__":
    unittest.main()
