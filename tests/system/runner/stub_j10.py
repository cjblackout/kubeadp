"""Broken RBAC + share-link stand-in for journey J10 (self-proof).

Every role-gated action is denied (allowed -> False) and every share surface
answers broken, so every J10 assertion fails against the stub. The real
self-proof requirement is that a case FAILS on an assertion, not that it
crashes, so the stub still answers every method the journey calls.
"""

from __future__ import annotations

from typing import List


def allowed(role: str, resource: str, verb: str, subresource: str = "") -> bool:
    # Stub denies everything: no role "does" anything here.
    return False


def ip_allowed(allowed_ips: List[str], ip: str) -> bool:
    return True


def parse_duration(text: str):
    # Stub: nothing is a valid duration (so share expiry never resolves).
    return None
