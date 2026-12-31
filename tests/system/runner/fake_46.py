"""Worker-route parity backend for --fake (J46).

Serves the operator's worker proxy pass-through (``/agents/{agent}/worker/
api/v1/<route>``) for the engine-parity journey. The route table is parsed at
run time from the worker's own route manifest (src/kubeadp-agent/docs/
routes.json - the independent source of the worker surface), so a new worker
route is picked up automatically.

For each route x engine the backend answers with a valid result (never a 500,
the body never mentions a foreign engine) or, for the routes an engine does
not support, a clear 501 ``code: unsupported`` response - mirroring how the
worker proxy answers an unsupported engine.
"""

import json
import os
import re

_REPO = os.path.dirname(os.path.dirname(os.path.dirname(os.path.dirname(
    os.path.abspath(__file__)))))
_ROUTES_JSON = os.path.join(_REPO, "src", "kubeadp-agent", "docs", "routes.json")

# Routes an engine answers 501 "not supported by engine" (the documented gaps:
# compact/revert are reported unsupported for antigravity; claude-code lacks
# compact, revert and interrupt).
UNSUPPORTED = {
    "antigravity": ("/compact", "/revert"),
    "claude-code": ("/compact", "/revert", "/interrupt"),
    "opencode": (),
}


def _ok(obj, status=200):
    return status, {"Content-Type": "application/json"}, json.dumps(obj).encode()


def _werr(msg, status):
    return _ok({
        "error": "WorkerError",
        "message": "kubeadp api error (status %d, code unsupported): %s"
                   % (status, msg),
        "code": status,
    }, status)


def routes_table(path=None):
    """read-only worker route manifest -> [(method, path), ...]."""
    p = path or _ROUTES_JSON
    with open(p) as fh:
        data = json.load(fh)
    return [(r["method"], r["path"]) for r in data]


def _known(path=None):
    return [p for (_m, p) in routes_table(path)]


def _engine_for(cluster, namespace, agent):
    obj = cluster.get("agent", agent, namespace) or {}
    return ((obj.get("spec") or {}).get("engine", "") or "opencode")


def worker_parity(cluster, namespace, agent, method, path, body=None):
    """Pass-through for /api/v1/namespaces/{ns}/agents/{agent}/worker/<api>."""
    marker = "/worker"
    idx = path.find(marker)
    if idx < 0:
        return 404, {}, b""
    api_path = path[idx + len(marker):]  # e.g. /api/v1/jobs/{job_id}/compact
    engine = _engine_for(cluster, namespace, agent)
    if any(api_path.endswith(s) for s in UNSUPPORTED[engine]):
        return _werr("%s is not supported by engine %s" % (api_path, engine), 501)
    if api_path in _known():
        if method in ("DELETE", "PUT"):
            return 204, {}, b""
        return _ok({"ok": True})
    return 404, {}, b""
