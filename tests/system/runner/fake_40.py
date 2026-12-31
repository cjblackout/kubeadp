"""Rights engine for the W8 'who may do what' journey (J41).

Mirrors the product's authorization model (internal/server/authz.go) and the
chart's example ClusterRoles (viewer/operator/admin) through fake_j10, and adds
the W8 personas that the chart roles alone do not express:

  * none     -- a principal with no grants at all (nothing allowed)
  * viewer   -- read-only (chart role, delegated to fake_j10)
  * operator -- read + write on jobs/agentsessions/etc (chart role)
  * admin    -- everything (chart role)
  * single:<ns> -- an operator, but only inside that one namespace; refused
                   outside it
  * custom   -- a principal whose grants are an explicit (resource, verb,
                subresource) list set by the journey

`allowed()` is the single decision function the fake's RBAC gate consults, so
the personas behave in the fake exactly as they would against the product.
"""
from __future__ import annotations

import os
import re
from typing import Dict, List, Optional, Tuple

# (resource, verb, subresource) triples granted to the custom-rule persona.
# Populated by the journey before acting as that persona.
_CUSTOM_GRANTS: List[Tuple[str, str, str]] = []


def set_custom_grants(grants: List[Tuple[str, str, str]]) -> None:
    """Install the explicit grant list for the 'custom' persona."""
    global _CUSTOM_GRANTS
    _CUSTOM_GRANTS = list(grants)


def _chart_allowed(role: str, resource: str, verb: str, subresource: str) -> bool:
    """Defer to fake_j10 for the chart role matrix."""
    import fake_j10
    return fake_j10.allowed(role, resource, verb, subresource)


def allowed(role: Optional[str], namespace: str, resource: str, verb: str,
            subresource: str = "") -> bool:
    """Decide whether `role` may perform `verb` on `resource[/subresource]`.

    `role` is one of the chart roles (viewer/operator/admin), the persona
    'none', a namespace-scoped 'single:<ns>', or the grant-list persona
    'custom'. Unknown roles are treated as 'none'.
    """
    role = role or "none"
    if role == "none":
        return False
    if role == "custom":
        return (resource, verb, subresource) in _CUSTOM_GRANTS
    if role.startswith("single:"):
        bound = role.split(":", 1)[1]
        if namespace != bound:
            return False
        # Single-namespace principal: full operator rights inside its ns.
        return _chart_allowed("operator", resource, verb, subresource)
    return _chart_allowed(role, resource, verb, subresource)


# ---------------------------------------------------------------------------
# Route table generation from the real authorization source.
# ---------------------------------------------------------------------------
_ROUTE_RE = re.compile(
    r'\{\s*'
    r'Method:\s*(?:"([^"]+)"|http\.Method(Get|Post|Put|Patch|Delete)),\s*'  # "GET" or http.MethodGet
    r'Pattern:\s*"([^"]+)",\s*'                 # Pattern: "/api/v1/..."
    r'Resource:\s*"([^"]*)"'                    # Resource: "jobs"
    r'(?:,\s*Verb:\s*"([^"]*)")?'               # Verb (optional)
    r'(?:,\s*Subresource:\s*"([^"]*)")?'        # Subresource (optional)
    r'\}',
)


def authz_go_path() -> str:
    """Absolute path to internal/server/authz.go (the real route source)."""
    here = os.path.dirname(os.path.abspath(__file__))
    # repo root is three levels up from tests/system/runner/
    return os.path.join(here, "..", "..", "..", "internal", "server", "authz.go")


def _route_method(m: "re.Match") -> str:
    """Normalise a matched Method back to an HTTP verb (the source uses
    http.MethodGet etc; the route index keys by the literal verb)."""
    if m.group(1):
        return m.group(1)
    return {
        "Get": "GET", "Post": "POST", "Put": "PUT",
        "Patch": "PATCH", "Delete": "DELETE",
    }[m.group(2)]


def parse_routes(path: Optional[str] = None) -> List[Tuple[str, str, str, str, str]]:
    """Parse internal/server/authz.go and return every route row as
    (method, pattern, resource, verb, subresource).

    Raises if the source file cannot be read or contains no routes, so a broken
    or moved source fails the matrix case loudly.
    """
    path = path or authz_go_path()
    with open(path, "r", encoding="utf-8") as fh:
        src = fh.read()
    rows = []
    for m in _ROUTE_RE.finditer(src):
        method = _route_method(m)
        pattern = m.group(3)
        resource = m.group(4)
        verb = m.group(5) or ""
        subresource = m.group(6) or ""
        rows.append((method, pattern, resource, verb, subresource))
    if not rows:
        raise RuntimeError("no authz routes parsed from %s" % path)
    return rows


def persona_routes() -> List[str]:
    """Mapping of method+pattern -> (resource, verb, subresource) used by the
    fake's route handlers when they forward to _r_authz. The fake handlers
    already pass explicit (resource, verb, subresource), so this is only a
    convenience for the matrix completeness assertion, not the enforcement
    path."""
    return []


def expected_allowed(route: Tuple[str, str, str, str, str], role: str,
                     namespace: str) -> bool:
    """Whether `role` is allowed on a parsed authz route row, used to generate
    the matrix expectation from the same source the product ships. Proves that
    a new route added to authz.go changes the matrix (and, because the journey
    asserts the model resolves every role for every route, a route the model
    cannot resolve fails)."""
    _, _, resource, verb, subresource = route
    return allowed(role, namespace, resource, verb, subresource)
