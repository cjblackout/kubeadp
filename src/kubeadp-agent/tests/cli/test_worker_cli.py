#!/usr/bin/env python3
"""Unit tests for worker_cli.py (the worker-plane test helper).

Runs worker_cli.py against a small in-process fake HTTP server and checks,
for every verb, that it issues the request the deleted kubeadp-cli worker
client issued (method / path / query / body) and renders the reply (stdout,
stderr, exit code) the same way.

Run with:  python3 test_worker_cli.py
"""

import json
import os
import subprocess
import sys
import threading
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

SCRIPT_DIR = os.path.dirname(os.path.abspath(__file__))
HELPER = os.path.join(SCRIPT_DIR, "worker_cli.py")


class RequestRecorder(ThreadingHTTPServer):
    daemon_threads = True

    def __init__(self, *args, **kwargs):
        super().__init__(*args, **kwargs)
        self.requests = []
        self.lock = threading.Lock()

    def record(self, method, target, body):
        with self.lock:
            self.requests.append(
                {"method": method, "target": target, "body": body.decode("utf-8", "replace")}
            )


class FakeHandler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *args):
        pass

    # -- helpers ------------------------------------------------------------
    def _body(self):
        length = int(self.headers.get("Content-Length") or 0)
        return self.rfile.read(length) if length else b""

    def _send(self, status, content, ctype="application/json", headers=()):
        raw = content if isinstance(content, bytes) else content.encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(raw)))
        for key, value in headers:
            self.send_header(key, value)
        self.end_headers()
        self.wfile.write(raw)

    def _command_output(self, stdout_lines, stderr_lines=None, exit_code=0, data=None):
        return json.dumps(
            {
                "stdout_lines": list(stdout_lines),
                "stderr_lines": list(stderr_lines or []),
                "exit_code": int(exit_code),
                "data": data if data is not None else {},
            }
        )

    def _cop(self, out, code=0, data=None):
        return self._command_output(out, exit_code=code, data=data)

    def _record_and_pick(self):
        method = self.command
        target = self.path
        body = self._body()
        self.server.record(method, target, body)
        return method, target, body

    # -- verbs --------------------------------------------------------------
    def do_GET(self):
        self._handle("GET")

    def do_POST(self):
        self._handle("POST")

    def do_DELETE(self):
        self._handle("DELETE")

    def do_PUT(self):
        self._handle("PUT")

    def _handle(self, method):
        method, target, body = self._record_and_pick()
        path = target.split("?", 1)[0]
        # health
        if path == "/healthz":
            self._send(200, "ok", ctype="text/plain")
            return
        if path == "/api/v1/jobs/badbad01":
            self._send(404, json.dumps({"error": "job not found", "code": "job_not_found"}))
            return
        if path == "/api/v1/jobs/whatever/discard":
            payload = json.loads(body) if body else {}
            if not payload.get("paths"):
                self._send(
                    400,
                    json.dumps({"error": "no paths", "code": "discard_no_paths"}),
                )
            else:
                self._send(200, self._cop(["discarded"]))
            return
        if path == "/api/v1/jobs":
            if method == "POST":
                req = json.loads(body)
                self._send(
                    200,
                    self._cop(
                        ["Job 'abcd1234' started (project %s)" % req.get("project", "")]
                    ),
                )
            else:
                self._send(200, self._cop([], data={}))
            return
        if path == "/api/v1/jobs/repair":
            self._send(200, self._cop(["repair-all done"]))
            return
        if path == "/api/v1/jobs/wait":
            self._send(200, self._cop(["wait done"]))
            return
        if path == "/api/v1/gc":
            self._send(200, self._cop(["gc done"]))
            return
        if path.startswith("/api/v1/jobs/") and "/log" in path:
            self._send(
                200,
                b"FAKE-LOG-LINE\n",
                ctype="text/plain",
                headers=[("Agent-Run-Log-Offset", str(len(b"FAKE-LOG-LINE\n")))],
            )
            return
        if path.startswith("/api/v1/jobs/") and "/cat" in path:
            self._send(200, self._cop(["cat of the file"]))
            return
        if path.startswith("/api/v1/jobs/") and "/files" in path:
            self._send(200, self._cop(["a.txt"]))
            return
        if path.startswith("/api/v1/jobs/") and "/diff" in path:
            if "stat=true" in target:
                self._send(200, self._cop(["+2 -0 a.txt"]))
            else:
                self._send(200, b"+2 -0\ndiff --git a/a.txt b/a.txt\n", ctype="text/plain")
            return
        if path.startswith("/api/v1/jobs/") and "/export" in path:
            self._send(
                200,
                b"export-payload",
                ctype="application/octet-stream",
                headers=[
                    ("X-Agent-Run-Export-Commits", "1"),
                    ("X-Agent-Run-Export-Files", "1"),
                    ("X-Agent-Run-Export-Insertions", "2"),
                    ("X-Agent-Run-Export-Deletions", "0"),
                    ("X-Agent-Run-Export-Committed-Files", "0"),
                    ("X-Agent-Run-Export-Deleted", "0"),
                    ("X-Agent-Run-Export-Project", "proj"),
                ],
            )
            return
        if path.startswith("/api/v1/jobs/") and "/events" in path:
            self._sse_done()
            return
        if path.startswith("/api/v1/jobs/") and "/result" in path:
            self._send(200, self._cop(["result body"], data={"ok": True}))
            return
        # single job sub-resources (action posts)
        if path.startswith("/api/v1/jobs/") and method == "POST" and not path.endswith(
            ("/events", "/wait")
        ):
            if path.endswith("/interrupt"):
                self._send(200, self._cop(["Job 'abcd1234' interrupted."]))
            elif path.endswith("/pause"):
                self._send(200, self._cop(["Job 'abcd1234' paused."]))
            elif path.endswith("/message"):
                self._send(200, self._cop(["Message delivered."]))
            elif path.endswith("/fork"):
                self._send(200, self._cop(["Forked job 'abcd1234' as run 'efef0000'."]))
            elif path.endswith("/compact"):
                self._send(200, self._cop(["Job 'abcd1234' compacted."]))
            elif path.endswith("/revert"):
                self._send(200, self._cop(["Job 'abcd1234' reverted."]))
            elif path.endswith("/retry"):
                self._send(200, self._cop(["Job 'abcd1234' retried."]))
            elif path.endswith("/repair"):
                self._send(200, self._cop(["Job 'abcd1234' repaired."]))
            elif path.endswith("/commit"):
                self._send(200, self._cop(["Committed."]))
            elif path.endswith("/discard"):
                self._send(200, self._cop(["Discarded."]))
            elif path.endswith("/review"):
                self._send(200, self._cop(["Review queued."]))
            elif path.endswith("/kill"):
                self._send(200, self._cop(["Job 'abcd1234' killed."]))
            else:
                self._send(404, json.dumps({"error": "not found", "code": "job_not_found"}))
            return
        # single job object
        if path.startswith("/api/v1/jobs/"):
            self._send(
                200,
                self._cop(
                    ["Status: done", "Worktree: /w", "Conversation: /c"],
                    data={"status": "done", "id": "abcd1234"},
                ),
            )
            return
        # todo
        if path.startswith("/api/v1/jobs/") and "/todo" in path:
            self._send(200, self._cop([], data={}))
            return
        if path == "/api/v1/info":
            self._send(200, self._cop(["proxy: none", "engine: antigravity"]))
            return
        if path == "/api/v1/projects":
            self._send(200, self._cop(["proj"]))
            return
        if path == "/api/v1/models":
            self._send(200, self._cop(["model-a"]))
            return
        if path == "/api/v1/quota":
            self._send(
                200,
                json.dumps(
                    {
                        "snapshots": [
                            {
                                "engine": "antigravity",
                                "fetched_at": "2026-01-01T00:00:00Z",
                                "windows": [
                                    {
                                        "name": "weekly",
                                        "group": "anthrope",
                                        "limit": "100x",
                                        "remaining_percent": 5,
                                        "used_percent": 95,
                                        "resets_at": "2026-01-08T00:00:00Z",
                                    }
                                ],
                            }
                        ],
                        "decision": {"mode": "warn", "can_use_percent": 100, "allowed": True},
                        "fetched_at": "2026-01-01T00:00:00Z",
                    }
                ),
            )
            return
        if path == "/api/v1/remote-control/status":
            self._send(200, self._cop(["disabled"]))
            return
        if path in ("/api/v1/remote-control/enable", "/api/v1/remote-control/disable"):
            self._send(200, self._cop(["ok"]))
            return
        if path == "/api/v1/capabilities":
            self._send(200, json.dumps({"capabilities": []}))
            return
        self._send(404, json.dumps({"error": "not found", "code": "job_not_found"}))

    def _sse_done(self):
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        payload = (
            'event: status\ndata: {"status":"running","elapsed_seconds":0}\n\n'
            "event: log\ndata: {\"offset\":0,\"text\":\"FAKE-DONE\\n\"}\n\n"
            'event: status\ndata: {"status":"done","elapsed_seconds":1}\n\n'
            'event: end\ndata: {"status":"done"}\n\n'
        )
        chunk = "%X\r\n%s\r\n" % (len(payload), payload)
        self.wfile.write(chunk.encode("utf-8"))
        self.wfile.write(b"0\r\n\r\n")
        self.wfile.flush()


def start_server():
    server = RequestRecorder(("127.0.0.1", 0), FakeHandler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    return server


class WorkerCliTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.server = start_server()
        cls.base = "http://127.0.0.1:%d" % cls.server.server_address[1]

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()
        cls.server.server_close()

    def run_cli(self, *args):
        env = dict(os.environ)
        proc = subprocess.run(
            [sys.executable, HELPER, "--remote", self.base] + list(args),
            capture_output=True,
            text=True,
            env=env,
        )
        return proc.returncode, proc.stdout, proc.stderr

    def last_request(self):
        return self.server.requests[-1]

    def test_start(self):
        rc, out, err = self.run_cli("start", "proj", "hello world", "--effort", "high", "--plan")
        req = self.last_request()
        self.assertEqual(req["method"], "POST")
        self.assertEqual(req["target"], "/api/v1/jobs")
        body = json.loads(req["body"])
        self.assertEqual(body["project"], "proj")
        self.assertEqual(body["prompt"], "hello world")
        self.assertEqual(body["effort"], "high")
        self.assertEqual(body["sandbox"], False)
        self.assertEqual(body["plan"], True)
        self.assertEqual(rc, 0)
        self.assertIn("Job 'abcd1234' started", out)

    def test_start_invalid_effort(self):
        rc, out, err = self.run_cli("start", "proj", "p", "--effort", "ultra")
        self.assertNotEqual(rc, 0)
        self.assertIn("invalid value", out + err)

    def test_start_unknown_option(self):
        rc, out, err = self.run_cli("start", "proj", "p", "--hindsight-bank", "other")
        self.assertNotEqual(rc, 0)

    def test_status(self):
        rc, out, err = self.run_cli("status", "abcd1234")
        req = self.last_request()
        self.assertEqual(req["method"], "GET")
        self.assertEqual(req["target"], "/api/v1/jobs/abcd1234")
        self.assertEqual(rc, 0)
        self.assertIn("Status: done", out)

    def test_status_unknown(self):
        rc, out, err = self.run_cli("status", "badbad01")
        req = self.last_request()
        self.assertEqual(req["target"], "/api/v1/jobs/badbad01")
        self.assertEqual(rc, 1)
        self.assertIn("Error:", err)

    def test_status_debug(self):
        env = dict(os.environ)
        env["AGENT_RUN_DEBUG"] = "1"
        proc = subprocess.run(
            [sys.executable, HELPER, "--remote", self.base, "status", "badbad01"],
            capture_output=True,
            text=True,
            env=env,
        )
        self.assertIn("kubeadp-cli: HTTP 404 (code job_not_found)", proc.stderr)

    def test_log(self):
        rc, out, err = self.run_cli("log", "abcd1234")
        req = self.last_request()
        self.assertEqual(req["method"], "GET")
        self.assertEqual(req["target"], "/api/v1/jobs/abcd1234/log?offset=0&plane=all")
        self.assertEqual(rc, 0)
        self.assertIn("FAKE-LOG-LINE", out)

    def test_result(self):
        rc, out, err = self.run_cli("result", "abcd1234")
        req = self.last_request()
        self.assertEqual(req["target"], "/api/v1/jobs/abcd1234/result")
        self.assertEqual(rc, 0)
        self.assertIn("result body", out)

    def test_cat(self):
        rc, out, err = self.run_cli("cat", "abcd1234", "a.txt", "--lines", "1:5")
        req = self.last_request()
        self.assertEqual(req["target"], "/api/v1/jobs/abcd1234/cat?path=a.txt&lines=1%3A5")
        self.assertEqual(rc, 0)
        self.assertIn("cat of the file", out)

    def test_files(self):
        rc, out, err = self.run_cli("files", "abcd1234")
        req = self.last_request()
        self.assertEqual(req["target"], "/api/v1/jobs/abcd1234/files")
        self.assertEqual(rc, 0)

    def test_diff(self):
        rc, out, err = self.run_cli("diff", "abcd1234")
        req = self.last_request()
        self.assertEqual(req["target"], "/api/v1/jobs/abcd1234/diff")
        self.assertEqual(rc, 0)
        self.assertIn("diff --git", out)

    def test_diff_stat(self):
        rc, out, err = self.run_cli("diff", "abcd1234", "--stat", "--base", "--only", "a.txt")
        req = self.last_request()
        target = req["target"]
        self.assertTrue(target.startswith("/api/v1/jobs/abcd1234/diff?"))
        for frag in ("stat=true", "base=true", "only=a.txt"):
            self.assertIn(frag, target)
        self.assertEqual(rc, 0)
        self.assertIn("+2 -0", out)

    def test_tail(self):
        rc, out, err = self.run_cli("tail", "abcd1234")
        self.assertEqual(rc, 0)
        self.assertIn("FAKE-LOG-LINE", out)

    def test_watch_done(self):
        rc, out, err = self.run_cli("watch", "abcd1234")
        self.assertEqual(rc, 0)
        self.assertIn("FAKE-DONE", out)
        self.assertIn("status: done", err)

    def test_list(self):
        rc, out, err = self.run_cli("list", "--project", "proj", "--status", "done,running")
        req = self.last_request()
        self.assertEqual(req["target"], "/api/v1/jobs?project=proj&status=done&status=running")
        self.assertEqual(rc, 0)

    def test_info(self):
        rc, out, err = self.run_cli("info")
        req = self.last_request()
        self.assertEqual(req["target"], "/api/v1/info")
        self.assertEqual(rc, 0)
        self.assertIn("proxy:", out)

    def test_projects(self):
        rc, out, err = self.run_cli("projects")
        self.assertEqual(rc, 0)
        self.assertIn("proj", out)

    def test_models(self):
        rc, out, err = self.run_cli("models")
        self.assertEqual(rc, 0)
        self.assertIn("model-a", out)

    def test_quota(self):
        rc, out, err = self.run_cli("quota", "--fresh")
        req = self.last_request()
        self.assertEqual(req["target"], "/api/v1/quota?fresh=true")
        self.assertEqual(rc, 0)
        self.assertIn("Weekly Limit Remaining", out)

    def test_clean(self):
        rc, out, err = self.run_cli("clean", "abcd1234", "--force", "--purge-log")
        req = self.last_request()
        self.assertEqual(req["method"], "DELETE")
        self.assertEqual(req["target"], "/api/v1/jobs/abcd1234/clean?force=true&purge_log=true")

    def test_kill(self):
        rc, out, err = self.run_cli("kill", "abcd1234")
        req = self.last_request()
        self.assertEqual(req["method"], "POST")
        self.assertEqual(req["target"], "/api/v1/jobs/abcd1234/kill")
        self.assertEqual(req["body"], "")
        self.assertEqual(rc, 0)
        self.assertIn("killed", out)

    def test_interrupt(self):
        rc, out, err = self.run_cli("interrupt", "abcd1234")
        self.assertEqual(self.last_request()["target"], "/api/v1/jobs/abcd1234/interrupt")
        self.assertEqual(rc, 0)

    def test_pause(self):
        rc, out, err = self.run_cli("pause", "abcd1234", "--paused", "false")
        req = self.last_request()
        self.assertEqual(req["target"], "/api/v1/jobs/abcd1234/pause")
        self.assertEqual(json.loads(req["body"])["paused"], False)

    def test_message(self):
        rc, out, err = self.run_cli("message", "abcd1234", "please stop")
        req = self.last_request()
        self.assertEqual(req["target"], "/api/v1/jobs/abcd1234/message")
        self.assertEqual(json.loads(req["body"])["message"], "please stop")
        self.assertEqual(rc, 0)

    def test_fork(self):
        rc, out, err = self.run_cli("fork", "abcd1234")
        self.assertEqual(self.last_request()["target"], "/api/v1/jobs/abcd1234/fork")
        self.assertIn("Forked", out)

    def test_compact(self):
        rc, out, err = self.run_cli("compact", "abcd1234")
        self.assertEqual(self.last_request()["target"], "/api/v1/jobs/abcd1234/compact")

    def test_revert(self):
        rc, out, err = self.run_cli("revert", "abcd1234", "--commit", "abc")
        req = self.last_request()
        self.assertEqual(req["target"], "/api/v1/jobs/abcd1234/revert")
        self.assertEqual(json.loads(req["body"])["commit"], "abc")

    def test_todo(self):
        rc, out, err = self.run_cli("todo", "abcd1234")
        self.assertEqual(self.last_request()["method"], "GET")

    def test_retry(self):
        rc, out, err = self.run_cli("retry", "abcd1234", "--prompt", "again")
        req = self.last_request()
        self.assertEqual(req["target"], "/api/v1/jobs/abcd1234/retry")
        self.assertEqual(json.loads(req["body"])["job_id"], "abcd1234")
        self.assertEqual(json.loads(req["body"])["prompt"], "again")

    def test_repair(self):
        rc, out, err = self.run_cli("repair", "abcd1234")
        req = self.last_request()
        self.assertEqual(req["target"], "/api/v1/jobs/abcd1234/repair")
        self.assertEqual(json.loads(req["body"])["job_id"], "abcd1234")
        self.assertEqual(json.loads(req["body"])["all"], False)

    def test_repair_all(self):
        rc, out, err = self.run_cli("repair", "--all")
        req = self.last_request()
        self.assertEqual(req["target"], "/api/v1/jobs/repair")
        self.assertEqual(json.loads(req["body"])["all"], True)

    def test_commit(self):
        rc, out, err = self.run_cli("commit", "abcd1234", "-m", "msg", "--only", "a.txt")
        req = self.last_request()
        self.assertEqual(req["target"], "/api/v1/jobs/abcd1234/commit")
        body = json.loads(req["body"])
        self.assertEqual(body["job_id"], "abcd1234")
        self.assertEqual(body["message"], "msg")
        self.assertEqual(body["only"], ["a.txt"])

    def test_discard(self):
        rc, out, err = self.run_cli("discard", "abcd1234", "a.txt", "*.txt")
        req = self.last_request()
        self.assertEqual(req["target"], "/api/v1/jobs/abcd1234/discard")
        self.assertEqual(json.loads(req["body"])["paths"], ["a.txt", "*.txt"])

    def test_export(self):
        import tempfile

        with tempfile.TemporaryDirectory() as td:
            outfile = os.path.join(td, "my.patch")
            rc, out, err = self.run_cli("export", "abcd1234", "-m", "msg", "--out", outfile)
            req = self.last_request()
            self.assertIn("/api/v1/jobs/abcd1234/export?format=patch", req["target"])
            self.assertIn("message=msg", req["target"])
            self.assertEqual(rc, 0)
            self.assertTrue(os.path.exists(outfile))
            self.assertIn("Wrote", out)
            self.assertIn("git am", out)

    def test_gc(self):
        rc, out, err = self.run_cli("gc", "--older-than", "0", "--dry-run")
        req = self.last_request()
        self.assertEqual(req["method"], "POST")
        self.assertEqual(req["target"], "/api/v1/gc")
        self.assertEqual(json.loads(req["body"])["dry_run"], True)

    def test_wait(self):
        rc, out, err = self.run_cli("wait", "abcd1234", "--any", "--timeout", "5s")
        req = self.last_request()
        self.assertEqual(req["target"], "/api/v1/jobs/wait")
        body = json.loads(req["body"])
        self.assertEqual(body["job_ids"], ["abcd1234"])
        self.assertEqual(body["any"], True)
        self.assertEqual(body["timeout"], "5s")

    def test_remote_control_status(self):
        rc, out, err = self.run_cli("remote-control", "status")
        self.assertEqual(self.last_request()["target"], "/api/v1/remote-control/status")
        self.assertEqual(rc, 0)

    def test_version(self):
        rc, out, err = self.run_cli("--version")
        self.assertEqual(rc, 0)
        self.assertIn("kubeadp-cli", out)

    def test_unknown_verb(self):
        rc, out, err = self.run_cli("not-a-verb")
        self.assertEqual(rc, 2)

    def test_raw_get(self):
        proc = subprocess.run(
            [
                sys.executable,
                HELPER,
                "--remote",
                self.base,
                "__get",
                "/api/v1/jobs/badbad01",
            ],
            capture_output=True,
            text=True,
        )
        self.assertEqual(proc.returncode, 0)
        self.assertIn("job_not_found", proc.stdout)

    def test_raw_post(self):
        proc = subprocess.run(
            [
                sys.executable,
                HELPER,
                "--remote",
                self.base,
                "__post",
                "/api/v1/jobs/whatever/discard",
                '{"job_id":"whatever","paths":[]}',
            ],
            capture_output=True,
            text=True,
        )
        self.assertEqual(proc.returncode, 0)
        self.assertIn("discard_no_paths", proc.stdout)

    def test_raw_sse(self):
        proc = subprocess.run(
            [sys.executable, HELPER, "--remote", self.base, "__sse", "abcd1234"],
            capture_output=True,
            text=True,
        )
        self.assertEqual(proc.returncode, 0)
        names = set(proc.stdout.split())
        self.assertTrue({"status", "log", "end"}.issubset(names))

    def test_raw_healthz(self):
        proc = subprocess.run(
            [sys.executable, HELPER, "--remote", self.base, "__healthz"],
            capture_output=True,
            text=True,
        )
        self.assertEqual(proc.returncode, 0)

    def test_raw_curl_post_status(self):
        url = "%s/api/v1/jobs/whatever/discard" % self.base
        proc = subprocess.run(
            [
                sys.executable,
                HELPER,
                "__curl",
                "-s",
                "-X",
                "POST",
                "-H",
                "Content-Type: application/json",
                "-d",
                '{"job_id":"whatever","paths":[]}',
                "-w",
                "%{http_code}",
                url,
            ],
            capture_output=True,
            text=True,
        )
        self.assertEqual(proc.returncode, 0)
        self.assertIn("discard_no_paths", proc.stdout)
        self.assertIn("400", proc.stdout)


if __name__ == "__main__":
    unittest.main(verbosity=2)
