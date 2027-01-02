# Copyright Contributors to the kubeadp project
"""Custom Schemathesis 4.x checks for the kubeadp API trial slice.

Built-in checks already cover:
  - not_a_server_error (no 5xx)
  - response_schema_conformance (response matches OpenAPI 3.1 schema)
  - content_type_conformance (rejects HTML fallbacks on JSON routes)
  - status_code_conformance (status code is documented)
  - ignored_auth (unauthenticated request is refused)
  - use_after_free (stateful DELETE -> GET returns 404)

These two checks fill the gaps that built-ins do not guarantee:
  1. unknown_field_refused: replays one POST/PATCH per operation with an extra
     unknown JSON property and fails if the server accepts it (2xx) instead of
     refusing it (400 or 422).
  2. deleted_get_is_404: after any DELETE returning 200/204, immediately sends
     an authenticated GET to the same URL and fails if the status is not 404.
"""

from __future__ import annotations

import copy
import json
import threading
import uuid
from typing import Any

import requests
import schemathesis
from schemathesis.core.failures import CustomFailure

_LOCK = threading.Lock()
_UNKNOWN_FIELD_CHECKED: set[tuple[str, str]] = set()
_UNKNOWN_KEY = "__kubeadp_trial_unknown_field__"
_TIMEOUT = 15.0


def reset_state() -> None:
    """Clear per-process replay deduplication (used by unit tests)."""
    with _LOCK:
        _UNKNOWN_FIELD_CHECKED.clear()


def _auth_header_from_response(response: Any) -> dict[str, str]:
    req = getattr(response, "request", None)
    headers = getattr(req, "headers", None) or {}
    for k, v in headers.items():
        if k.lower() == "authorization":
            return {"Authorization": v}
    return {}


def _request_url(response: Any) -> str:
    req = getattr(response, "request", None)
    return str(getattr(req, "url", "") or getattr(response, "url", ""))


def _request_json(response: Any) -> dict[str, Any] | None:
    req = getattr(response, "request", None)
    body = getattr(req, "body", None)
    if not body:
        return None
    if isinstance(body, (bytes, bytearray)):
        raw = body.decode("utf-8", errors="ignore")
    else:
        raw = str(body)
    try:
        parsed = json.loads(raw)
    except Exception:
        return None
    return parsed if isinstance(parsed, dict) else None


def _raise_failure(check_name: str, title: str, message: str) -> None:
    raise CustomFailure(title=title, message=message, check_name=check_name)


@schemathesis.check
def unknown_field_refused(ctx: Any, response: Any, case: Any) -> None:
    """Verify POST/PATCH JSON bodies with an unknown field are refused with 400/422."""
    method = str(getattr(case, "method", "")).upper()
    if method not in ("POST", "PATCH"):
        return
    # Only probe once we have a real authenticated request to the operation.
    if response.status_code in (401, 403):
        return
    op_key = (method, str(getattr(case, "path", "")))
    with _LOCK:
        if op_key in _UNKNOWN_FIELD_CHECKED:
            return
        body = _request_json(response)
        if body is None:
            return
        _UNKNOWN_FIELD_CHECKED.add(op_key)

    mutated = copy.deepcopy(body)
    # Give POST a unique name when present so we don't accidentally hit 409
    # before the decoder runs.
    if method == "POST" and "name" in mutated and isinstance(mutated["name"], str):
        mutated["name"] = f"trial-unk-{uuid.uuid4().hex[:8]}"
    mutated[_UNKNOWN_KEY] = True

    url = _request_url(response)
    headers = {"Content-Type": "application/json", **_auth_header_from_response(response)}
    replay = requests.request(method, url, json=mutated, headers=headers, timeout=_TIMEOUT)
    if 200 <= replay.status_code < 300:
        _raise_failure(
            "unknown_field_refused",
            "Unknown JSON field accepted",
            f"{method} {url} with unknown key {_UNKNOWN_KEY!r} returned {replay.status_code} instead of 400/422",
        )
    if replay.status_code >= 500:
        _raise_failure(
            "unknown_field_refused",
            "Server error on unknown JSON field",
            f"{method} {url} with unknown key {_UNKNOWN_KEY!r} returned {replay.status_code}",
        )


@schemathesis.check
def deleted_get_is_404(ctx: Any, response: Any, case: Any) -> None:
    """Verify GET returns 404 immediately after a successful DELETE."""
    method = str(getattr(case, "method", "")).upper()
    if method != "DELETE":
        return
    if response.status_code not in (200, 202, 204):
        return
    url = _request_url(response)
    headers = _auth_header_from_response(response)
    followup = requests.get(url, headers=headers, timeout=_TIMEOUT)
    if followup.status_code != 404:
        _raise_failure(
            "deleted_get_is_404",
            "Resource still readable after DELETE",
            f"GET {url} after DELETE ({response.status_code}) returned {followup.status_code}, expected 404",
        )
