"""REST client for the kubeadp controller API.

Real mode talks HTTP to KUBEADP_API_BASE with KUBEADP_API_TOKEN. Fake and
stub modes are in-process implementations of the same interface so cases
read one code path either way.
"""

from __future__ import annotations

import json
import os
import urllib.parse
from typing import Any, Dict, List, Optional, Tuple

import http.client


class RestError(Exception):
    pass


Response = Tuple[int, Dict[str, str], bytes]


def parse_response(resp: Response) -> Any:
    _, _, body = resp
    if not body:
        return None
    try:
        return json.loads(body.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError):
        return body.decode("utf-8", "replace")


class RESTMixin:
    """Convenience methods shared by RestClient and the fake/stub targets.

    Concrete classes only implement request(method, path, body, params) ->
    (status, headers, bytes) and get_sse(path, timeout_s) -> (status, events).
    """

    def get(self, path: str, params: Optional[Dict[str, str]] = None,
            headers: Optional[Dict[str, str]] = None) -> Response:
        return self.request("GET", path, params=params, headers=headers)

    def get_json(self, path: str, params: Optional[Dict[str, str]] = None,
                 headers: Optional[Dict[str, str]] = None) -> Tuple[int, Any]:
        status, _h, data = self.request("GET", path, params=params, headers=headers)
        return status, parse_response((status, {}, data))

    def get_text(self, path: str, params: Optional[Dict[str, str]] = None,
                 headers: Optional[Dict[str, str]] = None) -> Tuple[int, str]:
        status, _h, data = self.request("GET", path, params=params, headers=headers)
        return status, data.decode("utf-8", "replace")

    def post(self, path: str, body: Optional[Any] = None,
             headers: Optional[Dict[str, str]] = None) -> Response:
        return self.request("POST", path, body=body, headers=headers)

    def post_json(self, path: str, body: Optional[Any] = None,
                  headers: Optional[Dict[str, str]] = None) -> Tuple[int, Any]:
        status, _h, data = self.request("POST", path, body=body, headers=headers)
        return status, parse_response((status, {}, data))

    def put(self, path: str, body: Optional[Any] = None,
            headers: Optional[Dict[str, str]] = None) -> Response:
        return self.request("PUT", path, body=body, headers=headers)

    def delete(self, path: str, headers: Optional[Dict[str, str]] = None) -> Response:
        return self.request("DELETE", path, headers=headers)


class RestClient(RESTMixin):
    def __init__(self, base: str, token: str = "") -> None:
        self.base = base.rstrip("/")
        self.token = token
        # A case may drive a specific ServiceAccount role by stashing a token
        # here (empty = use the default token); see _as() in the J10 journey.
        self._role_token = ""

    def request(
        self,
        method: str,
        path: str,
        body: Optional[Any] = None,
        params: Optional[Dict[str, str]] = None,
        headers: Optional[Dict[str, str]] = None,
    ) -> Response:
        status, headers, data = self._request_unrecorded(method, path, body, params, headers)
        rec = getattr(self, "surface_recorder", None)
        if rec is not None:
            rec.rest(method, path, status)
        return status, headers, data

    def _request_unrecorded(
        self,
        method: str,
        path: str,
        body: Optional[Any] = None,
        params: Optional[Dict[str, str]] = None,
        headers: Optional[Dict[str, str]] = None,
    ) -> Response:
        url = path if path.startswith("http") else self.base + path
        if params:
            qs = urllib.parse.urlencode(params)
            url = url + ("&" if "?" in url else "?") + qs
        parsed = urllib.parse.urlparse(url)
        conn = http.client.HTTPConnection(parsed.hostname, parsed.port or 80, timeout=60)
        hdrs = dict(headers or {})
        payload: Optional[bytes] = None
        if body is not None:
            if isinstance(body, (dict, list)):
                payload = json.dumps(body).encode("utf-8")
                hdrs.setdefault("Content-Type", "application/json")
            elif isinstance(body, str):
                payload = body.encode("utf-8")
            else:
                payload = body
            hdrs.setdefault("Content-Type", "application/octet-stream")
        # A per-role token (set by a case to drive the API as a specific
        # ServiceAccount) wins over the default; an explicit Authorization
        # header still wins over both.
        auth_token = getattr(self, "_role_token", "") or self.token
        if auth_token:
            hdrs.setdefault("Authorization", "Bearer " + auth_token)
        req_path = parsed.path or "/"
        if parsed.query:
            req_path += "?" + parsed.query
        try:
            conn.request(method, req_path, body=payload, headers=hdrs)
            r = conn.getresponse()
            data = r.read()
            return r.status, dict(r.getheaders()), data
        except (OSError, http.client.HTTPException) as e:
            raise RestError("REST %s %s failed: %s" % (method, url, e))
        finally:
            conn.close()

    def get_sse(self, path: str, timeout_s: float = 10.0) -> Tuple[int, List[Tuple[str, str]]]:
        """Read an SSE stream until the server closes it (or timeout)."""
        status, events = self._sse_unrecorded(path, timeout_s)
        rec = getattr(self, "surface_recorder", None)
        if rec is not None:
            rec.rest("GET", path, status)
        return status, events

    def _sse_unrecorded(self, path: str, timeout_s: float = 10.0) -> Tuple[int, List[Tuple[str, str]]]:
        url = self.base + path
        parsed = urllib.parse.urlparse(url)
        conn = http.client.HTTPConnection(parsed.hostname, parsed.port or 80, timeout=timeout_s)
        hdrs = {}
        if self.token:
            hdrs["Authorization"] = "Bearer " + self.token
        try:
            conn.request("GET", parsed.path or "/", headers=hdrs)
            r = conn.getresponse()
            body = r.read().decode("utf-8", "replace")
            events: List[Tuple[str, str]] = []
            kind = "message"
            data_lines: List[str] = []
            for line in body.splitlines():
                if line.startswith("event: "):
                    kind = line[7:].strip()
                elif line.startswith("data: "):
                    data_lines.append(line[6:])
                elif line == "":
                    if data_lines:
                        events.append((kind, "\n".join(data_lines)))
                    kind = "message"
                    data_lines = []
            if data_lines:
                events.append((kind, "\n".join(data_lines)))
            return r.status, events
        except (OSError, http.client.HTTPException) as e:
            raise RestError("SSE GET %s failed: %s" % (path, e))
        finally:
            conn.close()


def make_real_rest() -> RestClient:
    base = os.environ.get("KUBEADP_API_BASE", "")
    token = os.environ.get("KUBEADP_API_TOKEN", "")
    if not base:
        raise RestError("KUBEADP_API_BASE not set; real-mode REST cannot run")
    return RestClient(base, token)
