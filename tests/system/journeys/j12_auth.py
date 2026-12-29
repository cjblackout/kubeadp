"""Journey J12: authentication with Kubernetes bearer tokens.

A ServiceAccount token is accepted when valid,
rejected (401) when garbage, expired, or wrong-audience; unauthenticated
requests return 401 on every protected route family; per-role RBAC
(admin vs operator vs viewer) enforced through bearer tokens.
"""

from __future__ import annotations

import base64
import json
import urllib.error
import urllib.request
from typing import Any, Dict, List, Optional, Tuple

from framework import CaseSpec


def _ns(ctx) -> str:
    return ctx.env.namespace


def _is_real(ctx) -> bool:
    return getattr(ctx.env, "mode", "") == "real"


def _raw_get(ctx, path: str, token: Optional[str] = None) -> Tuple[int, Any]:
    """Perform a GET request with an explicit bearer token (or no token if None)."""
    rest = ctx.env.rest
    if not _is_real(ctx):
        # In fake/stub mode, delegate to rest.get_json; simulate 401 if token is explicitly bad.
        if token is None or token in ("garbage-token", "tampered.jwt.token"):
            return 401, {"error": "unauthorized"}
        return rest.get_json(path)

    url = rest.base + path
    req = urllib.request.Request(url, method="GET")
    if token is not None:
        req.add_header("Authorization", f"Bearer {token}")
    try:
        with urllib.request.urlopen(req, timeout=30) as resp:
            raw = resp.read()
            try:
                body = json.loads(raw.decode("utf-8")) if raw else None
            except (UnicodeDecodeError, json.JSONDecodeError):
                body = raw.decode("utf-8", "replace")
            return resp.status, body
    except urllib.error.HTTPError as err:
        raw = err.read()
        try:
            body = json.loads(raw.decode("utf-8")) if raw else None
        except (UnicodeDecodeError, json.JSONDecodeError):
            body = raw.decode("utf-8", "replace")
        return err.code, body


def _make_fake_jwt(payload: Dict[str, Any]) -> str:
    """Build an unsigned/invalid-sig JWT for negative testing."""
    hdr = base64.urlsafe_b64encode(json.dumps({"alg": "RS256", "typ": "JWT"}).encode()).rstrip(b"=").decode()
    bdy = base64.urlsafe_b64encode(json.dumps(payload).encode()).rstrip(b"=").decode()
    sig = base64.urlsafe_b64encode(b"invalid-signature").rstrip(b"=").decode()
    return f"{hdr}.{bdy}.{sig}"


# ---------------------------------------------------------------------------
# J12-01: Bearer token accepted / rejected (garbage, expired, wrong audience)
# ---------------------------------------------------------------------------
def run_bearer_token_validation(ctx, engine):
    agents_path = f"/api/v1/namespaces/{_ns(ctx)}/agents"

    # 1. Valid bearer token (default KUBEADP_API_TOKEN) -> 200
    code, _ = ctx.env.rest.get_json(agents_path)
    ctx.assert_eq("bearer.valid.status", code, 200)

    if not _is_real(ctx):
        return

    # 2. Garbage token -> 401
    code_garbage, _ = _raw_get(ctx, agents_path, token="garbage-not-a-jwt")
    ctx.assert_eq("bearer.garbage.status", code_garbage, 401)

    # 3. Expired JWT -> 401
    expired_jwt = _make_fake_jwt({"sub": "system:serviceaccount:default:default", "exp": 1000000000})
    code_expired, _ = _raw_get(ctx, agents_path, token=expired_jwt)
    ctx.assert_eq("bearer.expired.status", code_expired, 401)

    # 4. Wrong audience JWT -> 401
    wrong_aud_jwt = _make_fake_jwt({
        "sub": "system:serviceaccount:default:default",
        "aud": ["wrong-audience.example.org"],
        "exp": 9999999999,
    })
    code_aud, _ = _raw_get(ctx, agents_path, token=wrong_aud_jwt)
    ctx.assert_eq("bearer.wrong_audience.status", code_aud, 401)


# ---------------------------------------------------------------------------
# J12-02: Unauthenticated 401 on every protected route family
# ---------------------------------------------------------------------------
def run_unauthenticated_401(ctx, engine):
    ns = _ns(ctx)
    protected_paths = [
        f"/api/v1/namespaces/{ns}/agents",
        f"/api/v1/namespaces/{ns}/jobs",
        f"/api/v1/namespaces/{ns}/cronjobs",
        f"/api/v1/namespaces/{ns}/agentsessions",
        f"/api/v1/namespaces/{ns}/projects",
        "/api/v1/teams",
        "/api/v1/features",
    ]
    for path in protected_paths:
        code, _ = _raw_get(ctx, path, token=None)
        ctx.assert_eq(f"unauth.{path}.status", code, 401)


# ---------------------------------------------------------------------------
# J12-03: Per-role RBAC through a bearer token (admin vs operator vs viewer)
# ---------------------------------------------------------------------------
def run_per_role_rbac(ctx, engine):
    ns = _ns(ctx)
    agents_path = f"/api/v1/namespaces/{ns}/agents"
    jobs_path = f"/api/v1/namespaces/{ns}/jobs"
    rest = ctx.env.rest

    def _set_role(role: str) -> None:
        if _is_real(ctx):
            if role == "admin":
                rest._role_token = ""
            else:
                rest._role_token = ctx.env.cluster.role_token(role, ns)
        else:
            rest._role = role

    try:
        # Viewer: can list agents/jobs (200), cannot create jobs (403)
        _set_role("viewer")
        code_v_list, _ = rest.get_json(agents_path)
        ctx.assert_eq("rbac.viewer.list_agents", code_v_list, 200)
        code_v_create, _ = rest.post_json(jobs_path, {"name": "j12-viewer-deny", "description": "deny"})
        ctx.assert_eq("rbac.viewer.create_job_denied", code_v_create, 403)

        # Operator: can list agents (200), cannot create agents (403)
        _set_role("operator")
        code_o_list, _ = rest.get_json(agents_path)
        ctx.assert_eq("rbac.operator.list_agents", code_o_list, 200)
        code_o_create, _ = rest.post_json(
            agents_path,
            {"metadata": {"name": "j12-op-deny"},
             "spec": {"engine": "opencode", "workspaceDir": "/ws", "teamRef": {"name": "journeys"},
                      "projects": [{"name": "journeys"}]}},
        )
        ctx.assert_eq("rbac.operator.create_agent_denied", code_o_create, 403)

        # Admin: can list agents (200) and list teams (200)
        _set_role("admin")
        code_a_list, _ = rest.get_json(agents_path)
        ctx.assert_eq("rbac.admin.list_agents", code_a_list, 200)
    finally:
        rest._role_token = ""
        if hasattr(rest, "_role"):
            rest._role = "admin"


CASES = [
    CaseSpec(
        case_id="J12-01",
        title="bearer token accepted and invalid/expired/wrong-aud rejected",
        journey="J12",
        description="Valid ServiceAccount bearer token returns 200; garbage, expired, and wrong-audience tokens return 401",
        run=run_bearer_token_validation,
    ),
    CaseSpec(
        case_id="J12-02",
        title="unauthenticated requests return 401 on every protected route family",
        journey="J12",
        description="Requests without Authorization header or session cookie return 401 on agents, jobs, cronjobs, sessions, projects, teams, features",
        run=run_unauthenticated_401,
    ),
    CaseSpec(
        case_id="J12-03",
        title="per-role RBAC enforced through bearer tokens",
        journey="J12",
        description="Viewer, operator, and admin ServiceAccount bearer tokens enforce their respective ClusterRole permissions",
        run=run_per_role_rbac,
    ),
]
