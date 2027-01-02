#!/usr/bin/env python3
# Mock Hindsight memory API for the stress suite.
#
# It keeps retained documents by document_id per bank in memory so tests can
# inspect the exact stored state and recorded requests via JSON endpoints:
#   POST   /v1/default/banks/{bank}/memories         -> stores/replaces by document_id, 202 {"operation_id": "op-N"}
#   POST   /v1/default/banks/{bank}/memories/recall  -> returns stored texts of that bank, 200 {"results": [...]}
#   DELETE /v1/default/banks/{bank}/documents/{id}   -> removes document_id from that bank, 200 {}
#   GET    /_documents[?bank=...]                    -> returns stored documents as JSON
#   GET    /_requests[?bank=...&method=...]          -> returns recorded requests (incl. Authorization) as JSON
#   POST   /_reset                                   -> clears stored documents and recorded requests, 200 {}
#
# A body containing "__FAIL500__" makes retain answer 500, so the worker keeps
# the item in its waiting queue and retries later (delivery-on-recover).
# A recall body containing "__SLOW<digits>__" makes recall sleep for <digits>
# seconds before answering, so the agent's memory recall is slower than the
# operator's submit timeout.
import json
import re
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, unquote, urlparse

PORT = int(sys.argv[1]) if len(sys.argv) > 1 else 8888

_LOCK = threading.Lock()
_DOCS = {}      # bank -> {doc_id: {document_id, bank, content, context, tags}}
_REQUESTS = []  # [{method, path, authorization, bank, body, parsed}]
_OP_COUNTER = 0

_RETAIN_RE = re.compile(r"^/v1/default/banks/([^/]+)/memories$")
_RECALL_RE = re.compile(r"^/v1/default/banks/([^/]+)/memories/recall$")
_DELETE_RE = re.compile(r"^/v1/default/banks/([^/]+)/documents/(.+)$")


class H(BaseHTTPRequestHandler):
    def log_message(self, *a):
        pass

    def _j(self, o, c=200):
        b = json.dumps(o).encode("utf-8")
        self.send_response(c)
        self.send_header("content-type", "application/json")
        self.send_header("content-length", str(len(b)))
        self.end_headers()
        self.wfile.write(b)

    def _body(self):
        n = int(self.headers.get("content-length") or 0)
        return self.rfile.read(n).decode("utf-8", "replace") if n else ""

    def _record(self, method, path, bank, body, parsed):
        auth = self.headers.get("Authorization") or ""
        entry = {
            "method": method,
            "path": path,
            "authorization": auth,
            "bank": bank,
            "body": body,
            "parsed": parsed,
        }
        with _LOCK:
            _REQUESTS.append(entry)
        print("MOCK MEMORY %s %s %s" % (method, path, body), flush=True)

    def do_GET(self):
        url = urlparse(self.path)
        qs = parse_qs(url.query)
        bank = qs.get("bank", [None])[0]
        method = qs.get("method", [None])[0]

        if url.path == "/_documents":
            with _LOCK:
                if bank is not None:
                    data = dict(_DOCS.get(bank, {}))
                else:
                    data = {b: dict(docs) for b, docs in _DOCS.items()}
            self._j(data, 200)
            return

        if url.path == "/_requests":
            with _LOCK:
                reqs = list(_REQUESTS)
            if bank is not None:
                reqs = [r for r in reqs if r["bank"] == bank]
            if method is not None:
                reqs = [r for r in reqs if r["method"].upper() == method.upper()]
            self._j(reqs, 200)
            return

        self._j({"error": "not found"}, 404)

    def do_POST(self):
        global _OP_COUNTER
        url = urlparse(self.path)
        path = url.path
        body = self._body()

        if path == "/_reset":
            with _LOCK:
                _DOCS.clear()
                _REQUESTS.clear()
                _OP_COUNTER = 0
            self._j({}, 200)
            return

        try:
            parsed = json.loads(body) if body else None
        except Exception:
            parsed = None

        m_recall = _RECALL_RE.match(path)
        if m_recall:
            bank = unquote(m_recall.group(1))
            self._record("POST", path, bank, body, parsed)
            m_slow = re.search(r"__SLOW(\d+)__", body)
            if m_slow:
                time.sleep(int(m_slow.group(1)))
            with _LOCK:
                docs = dict(_DOCS.get(bank, {}))
            results = [
                {"id": doc_id, "text": doc.get("content", "")}
                for doc_id, doc in docs.items()
            ]
            self._j({"results": results}, 200)
            return

        m_retain = _RETAIN_RE.match(path)
        if m_retain:
            bank = unquote(m_retain.group(1))
            self._record("POST", path, bank, body, parsed)
            if "__FAIL500__" in body:
                self._j({"error": {"message": "mock retain 500"}}, 500)
                return
            items = []
            if isinstance(parsed, dict) and isinstance(parsed.get("items"), list):
                items = parsed["items"]
            with _LOCK:
                bucket = _DOCS.setdefault(bank, {})
                for item in items:
                    if not isinstance(item, dict):
                        continue
                    doc_id = str(item.get("document_id") or item.get("id") or "")
                    if not doc_id:
                        continue
                    bucket[doc_id] = {
                        "document_id": doc_id,
                        "bank": bank,
                        "content": item.get("content", ""),
                        "context": item.get("context", ""),
                        "tags": list(item.get("tags") or []),
                    }
                _OP_COUNTER += 1
                op_id = "op-%d" % _OP_COUNTER
            self._j({"operation_id": op_id}, 202)
            return

        self._record("POST", path, None, body, parsed)
        self._j({"error": "not found"}, 404)

    def do_DELETE(self):
        url = urlparse(self.path)
        path = url.path
        m_del = _DELETE_RE.match(path)
        if m_del:
            bank = unquote(m_del.group(1))
            doc_id = unquote(m_del.group(2))
            self._record("DELETE", path, bank, "", None)
            with _LOCK:
                if bank in _DOCS:
                    _DOCS[bank].pop(doc_id, None)
            self._j({}, 200)
            return

        self._record("DELETE", path, None, "", None)
        self._j({"error": "not found"}, 404)


if __name__ == "__main__":
    ThreadingHTTPServer(("0.0.0.0", PORT), H).serve_forever()
