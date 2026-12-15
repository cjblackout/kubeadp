"""Shared bounded polling helpers for kubeadp system journeys."""

from __future__ import annotations

import time
from typing import Callable, TypeVar

T = TypeVar("T")


def poll_until(
    predicate: Callable[[], T],
    *,
    timeout: float = 30.0,
    interval: float = 0.5,
    desc: str = "condition",
) -> T:
    """Poll predicate until it returns a truthy value or timeout expires."""
    deadline = time.monotonic() + timeout
    last_err: Exception | None = None
    while True:
        try:
            result = predicate()
            if result:
                return result
        except Exception as exc:  # noqa: BLE001
            last_err = exc
        if time.monotonic() >= deadline:
            if last_err is not None:
                raise TimeoutError(
                    f"Timed out after {timeout}s waiting for {desc}: {last_err}"
                ) from last_err
            raise TimeoutError(f"Timed out after {timeout}s waiting for {desc}")
        time.sleep(min(interval, max(0.05, deadline - time.monotonic())))


def wait_worker_ready(
    ctx,
    ns: str,
    agent_name: str,
    *,
    timeout: float = 60.0,
    interval: float = 2.0,
) -> bool:
    """Wait until an agent's worker/info endpoint returns HTTP 200 (real mode only)."""
    if getattr(ctx.env, "mode", "") != "real":
        return True

    def _ready() -> bool:
        st, _ = ctx.env.rest.get_json(
            f"/api/v1/namespaces/{ns}/agents/{agent_name}/worker/info"
        )
        return st == 200

    try:
        return bool(
            poll_until(
                _ready,
                timeout=timeout,
                interval=interval,
                desc=f"agent {ns}/{agent_name} worker/info 200",
            )
        )
    except TimeoutError:
        return False
