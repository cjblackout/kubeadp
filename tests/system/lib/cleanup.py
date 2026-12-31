"""Shared LIFO cleanup stack for kubeadp system journeys."""

from __future__ import annotations

from typing import Callable


class CleanupStack:
    """Register cleanup callbacks executed in LIFO order on exit."""

    def __init__(self) -> None:
        self._callbacks: list[tuple[str, Callable[[], None]]] = []

    def add(self, fn: Callable[[], None], label: str = "") -> None:
        self._callbacks.append((label or getattr(fn, "__name__", "cleanup"), fn))

    def run(self) -> list[tuple[str, Exception]]:
        errors: list[tuple[str, Exception]] = []
        while self._callbacks:
            label, fn = self._callbacks.pop()
            try:
                fn()
            except Exception as exc:  # noqa: BLE001
                errors.append((label, exc))
        return errors

    def __enter__(self) -> CleanupStack:
        return self

    def __exit__(self, exc_type, exc, tb) -> None:
        self.run()
