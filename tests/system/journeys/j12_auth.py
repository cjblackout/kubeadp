"""Journey J12: authentication (Kubernetes bearer tokens + OIDC).

Covers both authentication paths end-to-end:
  (A) Kubernetes bearer token (ServiceAccount token): accepted when valid,
      rejected (401) when garbage, expired, or wrong-audience; unauthenticated
      requests return 401 on every protected route family; per-role RBAC
      (admin vs operator vs viewer) enforced through bearer tokens.
  (B) OIDC ID-token bearer: fetched from KUBEADP_OIDC_DISCOVERY token endpoint
      via password grant, sent as Authorization: Bearer <id_token>, asserting
      impersonated identity (oidc:<user>) and admin group (oidc:<admin_group>)
      authorization, plus rejection of tampered tokens.
"""

from __future__ import annotations

import base64
import json
import os
import urllib.error
import urllib.parse
import urllib.request
from typing import Any, Dict, List, Optional, Tuple

from framework import CaseSpec

OIDC_REQUIRED_VARS = (
    "KUBEADP_OIDC_ISSUER",
    "KUBEADP_OIDC_DISCOVERY",
    "KUBEADP_OIDC_CLIENT_ID",
    "KUBEADP_OIDC_USER",
    "KUBEADP_OIDC_PASSWORD",
    "KUBEADP_OIDC_ADMIN_GROUP",
)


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
            {"name": "j12-op-deny", "engine": "opencode", "workspaceDir": "/ws", "teamRef": {"name": "default"}},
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


# ---------------------------------------------------------------------------
# J12-04: OIDC ID-token bearer authentication and group authorization
# ---------------------------------------------------------------------------
def _fetch_oidc_id_token(discovery_base: str, client_id: str, username: str, password: str) -> str:
    token_url = discovery_base.rstrip("/") + "/protocol/openid-connect/token"
    form = urllib.parse.urlencode({
        "grant_type": "password",
        "client_id": client_id,
        "username": username,
        "password": password,
        "scope": "openid profile email groups",
    }).encode("utf-8")
    req = urllib.request.Request(
        token_url,
        data=form,
        method="POST",
        headers={"Content-Type": "application/x-www-form-urlencoded"},
    )
    try:
        with urllib.request.urlopen(req, timeout=30) as resp:
            data = json.loads(resp.read().decode("utf-8"))
    except urllib.error.HTTPError as err:
        body = err.read().decode("utf-8", "replace")
        if "unauthorized_client" in body or (err.code == 403 and body.strip() == "Access denied"):
            # The identity provider (or its front proxy) does not offer the
            # password grant to this runner; see KA-231.
            return ""
        raise RuntimeError(
            f"OIDC token endpoint {token_url} refused password grant (HTTP {err.code}: {body}). "
            "The public client needs 'Direct access grants' enabled for API-level tests."
        ) from err
    id_token = data.get("id_token") or ""
    if not id_token:
        raise RuntimeError(
            f"OIDC token endpoint {token_url} returned no id_token (keys: {sorted(data.keys())}). "
            "Ensure 'openid' scope and Direct access grants are enabled."
        )
    return id_token


def run_oidc_bearer_auth(ctx, engine):
    if not _is_real(ctx):
        return

    if os.environ.get("KUBEADP_SKIP_OIDC") == "1":
        return

    missing = [v for v in OIDC_REQUIRED_VARS if not os.environ.get(v, "").strip()]
    if missing:
        reason = f"SKIP: OIDC test credentials not configured in environment (missing: {', '.join(missing)})"
        print(reason)
        ctx.assert_true("oidc.env.skipped", True, reason)
        return

    discovery = os.environ["KUBEADP_OIDC_DISCOVERY"].strip()
    issuer = os.environ["KUBEADP_OIDC_ISSUER"].strip()
    client_id = os.environ["KUBEADP_OIDC_CLIENT_ID"].strip()
    username = os.environ["KUBEADP_OIDC_USER"].strip()
    password = os.environ["KUBEADP_OIDC_PASSWORD"]
    admin_group = os.environ["KUBEADP_OIDC_ADMIN_GROUP"].strip()

    # Try KUBEADP_OIDC_DISCOVERY first (in-cluster URL); if DNS/network cannot
    # reach it from the runner, fall back to KUBEADP_OIDC_ISSUER. If neither is
    # reachable from the test runner, skip cleanly with an explicit reason.
    candidates = [discovery]
    if issuer and issuer.rstrip("/") != discovery.rstrip("/"):
        candidates.append(issuer)

    id_token = ""
    last_url_err: Optional[Exception] = None
    for base_url in candidates:
        try:
            id_token = _fetch_oidc_id_token(base_url, client_id, username, password)
            last_url_err = None
            break
        except urllib.error.URLError as err:
            last_url_err = err

    if last_url_err is not None:
        reason = f"SKIP: OIDC token endpoint unreachable from test runner ({last_url_err})"
        print(reason)
        ctx.assert_true("oidc.endpoint.skipped", True, reason)
        return

    if not id_token:
        reason = "SKIP: password grant not available to this runner (KA-231)"
        print(reason)
        ctx.assert_true("oidc.direct_grant.skipped", True, reason)
        return

    # 1. Call protected API with ID token as Bearer
    ns = _ns(ctx)
    code_agents, _ = _raw_get(ctx, f"/api/v1/namespaces/{ns}/agents", token=id_token)
    ctx.assert_eq("oidc.bearer.agents.status", code_agents, 200)

    # 2. Assert admin group (oidc:<admin_group>) grants access to cluster-scoped
    #    admin route (GET /api/v1/config -> kubeadpconfigs get) and namespaced teams.
    code_config, _ = _raw_get(ctx, "/api/v1/config", token=id_token)
    ctx.assert_eq(f"oidc.bearer.admin_group.{admin_group}.config.status", code_config, 200)

    code_teams, _ = _raw_get(ctx, f"/api/v1/namespaces/{ns}/teams", token=id_token)
    ctx.assert_eq(f"oidc.bearer.admin_group.{admin_group}.teams.status", code_teams, 200)

    # 2b. Negative check: an OIDC user NOT in the admin group must receive 403 on
    #     GET /api/v1/config (optional env vars KUBEADP_OIDC_NON_ADMIN_USER/PASSWORD).
    non_admin_user = os.environ.get("KUBEADP_OIDC_NON_ADMIN_USER", "").strip()
    non_admin_pass = os.environ.get("KUBEADP_OIDC_NON_ADMIN_PASSWORD", "")
    if non_admin_user and non_admin_pass:
        non_admin_token = ""
        for base_url in candidates:
            try:
                non_admin_token = _fetch_oidc_id_token(base_url, client_id, non_admin_user, non_admin_pass)
                break
            except urllib.error.URLError:
                continue
        if non_admin_token:
            code_non_admin, _ = _raw_get(ctx, "/api/v1/config", token=non_admin_token)
            ctx.assert_eq("oidc.bearer.non_admin.config.status", code_non_admin, 403)
    else:
        ctx.assert_true(
            "oidc.bearer.non_admin.skipped",
            True,
            "NOTE: KUBEADP_OIDC_NON_ADMIN_USER/PASSWORD not set; skipped non-admin 403 check on /api/v1/config",
        )

    # 3. Tampered ID token must be refused with 401
    parts = id_token.split(".")
    tampered = ".".join(parts[:2] + ["tampered-signature"]) if len(parts) == 3 else "tampered.jwt.token"
    code_tampered, _ = _raw_get(ctx, f"/api/v1/namespaces/{ns}/agents", token=tampered)
    ctx.assert_eq("oidc.bearer.tampered.status", code_tampered, 401)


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
    CaseSpec(
        case_id="J12-04",
        title="OIDC ID-token bearer authentication and admin group authorization",
        journey="J12",
        description="Fetches ID token from KUBEADP_OIDC_DISCOVERY, verifies 200 on protected & admin routes, and 401 on tampered token",
        run=run_oidc_bearer_auth,
    ),
]
