"""Expected AgentSession state model with source citation per rule.

Sources: website/docs/user-guide/sessions.md, website/docs/reference/conditions-and-reasons.md, SPEC.md.
"""
from __future__ import annotations
from dataclasses import dataclass, field
from typing import Any, Dict, List, Optional

ALLOWED_PHASES = ("Pending", "Running", "Stopped", "Failed")


@dataclass
class SessionModel:
    """Plain-Python model of one AgentSession and its host Agent."""
    agent_suspended: bool = False
    exists: bool = False
    deleting: bool = False
    desired_suspended: bool = False
    has_repo: bool = False
    repo_note: Optional[str] = None
    phase: Optional[str] = None
    messages_delivered: List[str] = field(default_factory=list)
    daemon_state_present: bool = False
    restarts: int = 0

    def expected_phase(self) -> Optional[str]:
        if not self.exists:
            return None
        if self.deleting:
            # website/docs/user-guide/sessions.md:89 (SPEC.md:227)
            return "Pending"
        if self.agent_suspended:
            # internal/controller/agentsession_controller.go:399 (not documented)
            return "Stopped"
        # internal/controller/agentsession_controller.go:417-423 (not documented)
        return "Stopped" if self.desired_suspended else "Running"

    def _clear(self) -> None:
        self.exists = self.deleting = self.daemon_state_present = self.has_repo = False
        self.phase = self.repo_note = None
        self.messages_delivered.clear()

    def create(self, *, suspended: bool = False, has_repo: bool = False) -> None:
        self.exists, self.deleting = True, False
        self.desired_suspended, self.has_repo, self.repo_note = suspended, has_repo, None
        self.daemon_state_present = not self.agent_suspended
        self.phase = self.expected_phase()

    def start(self) -> None:
        self.desired_suspended = False
        if not self.agent_suspended:
            self.daemon_state_present = True
        self.phase = self.expected_phase()

    def stop(self) -> None:
        self.desired_suspended = True
        self.phase = self.expected_phase()

    def restart(self) -> None:
        self.restarts += 1
        if not self.agent_suspended and not self.desired_suspended:
            self.daemon_state_present = True
        self.phase = self.expected_phase()

    def suspend_agent(self) -> None:
        self.agent_suspended = True
        self.phase = self.expected_phase()

    def resume_agent(self) -> None:
        self.agent_suspended = False
        if self.deleting:
            # website/docs/user-guide/sessions.md:89 (SPEC.md:227)
            self._clear()
            return
        if self.exists:
            # internal/controller/agentsession_controller.go:407 (not documented: session restarts with agent)
            self.daemon_state_present = True
            self.phase = self.expected_phase()

    def send_message(self, text: str) -> bool:
        # src/kubeadp-agent/src/server/sessions.rs:1396 (not documented: 409 when not running)
        if not self.exists or self.deleting or self.agent_suspended or self.desired_suspended:
            return False
        self.messages_delivered.append(text)
        return True

    def delete(self) -> None:
        if not self.exists:
            return
        if self.agent_suspended:
            # website/docs/user-guide/sessions.md:89 (SPEC.md:227)
            self.deleting, self.phase = True, "Pending"
            return
        # website/docs/user-guide/sessions.md:87 (SPEC.md:227)
        self._clear()


def cond_map(obj: Optional[Dict[str, Any]]) -> Dict[str, Dict[str, Any]]:
    conds = ((obj or {}).get("status") or {}).get("conditions") or []
    return {c["type"]: c for c in conds if isinstance(c, dict) and c.get("type")}


def check_invariants(
    model: SessionModel,
    obj: Optional[Dict[str, Any]],
    sessions_for_name: List[Dict[str, Any]],
    pods_for_session: List[Dict[str, Any]],
    delivered_messages: Optional[List[str]] = None,
    daemon_sessions: Optional[List[str]] = None,
) -> List[str]:
    """Return invariant violations (empty list means healthy)."""
    errors: List[str] = []
    # internal/controller/agentsession_controller.go (not documented: one object and at most one pod per session)
    if len(sessions_for_name) > 1:
        errors.append(f"duplicate AgentSession objects: {len(sessions_for_name)}")
    if len(pods_for_session) > 1:
        errors.append(f"second pod for session: {len(pods_for_session)}")

    if not model.exists:
        # website/docs/user-guide/sessions.md:87 (SPEC.md:227: deletion removes session and its state)
        if obj is not None:
            errors.append(f"object still exists after delete (phase={(obj.get('status') or {}).get('phase')})")
        if sessions_for_name:
            errors.append("AgentSession still listed after delete")
        if pods_for_session:
            errors.append("pod still present after delete")
        if daemon_sessions:
            errors.append(f"daemon kept deleted session state: {daemon_sessions}")
        return errors

    if obj is None:
        return [f"expected AgentSession in phase {model.expected_phase()}, got missing object"]

    phase = (obj.get("status") or {}).get("phase")
    conds = cond_map(obj)
    if phase not in ALLOWED_PHASES:
        errors.append(f"unexpected phase {phase!r}")
    elif phase != model.expected_phase():
        errors.append(f"phase mismatch: got {phase!r}, expected {model.expected_phase()!r}")

    sup = conds.get("Supervised")
    if model.deleting:
        # website/docs/user-guide/sessions.md:89 (SPEC.md:227)
        if not sup or sup.get("status") != "False" or sup.get("reason") != "DeleteWaitingForAgent":
            errors.append(f"deleting while unreachable must set Supervised=False/DeleteWaitingForAgent, got {sup!r}")
    elif model.agent_suspended:
        # internal/controller/agentsession_controller.go:402-409 (not documented)
        ag_ready = conds.get("AgentReady")
        if not ag_ready or ag_ready.get("status") != "False" or ag_ready.get("reason") != "AgentSuspended":
            errors.append(f"suspended agent must set AgentReady=False/AgentSuspended, got {ag_ready!r}")
        if not sup or sup.get("status") != "False" or sup.get("reason") != "AgentSuspended":
            errors.append(f"suspended agent must set Supervised=False/AgentSuspended, got {sup!r}")
    elif phase == "Running" and sup and sup.get("reason") == "DeleteWaitingForAgent":
        # website/docs/user-guide/sessions.md:89 (SPEC.md:227)
        errors.append("Running session carries stale DeleteWaitingForAgent")

    if model.has_repo and model.repo_note and model.repo_note.startswith("ref-blocked"):
        # SPEC.md:227 (website/docs/reference/conditions-and-reasons.md:69)
        applied, repo_c = conds.get("Applied"), conds.get("RepositoryInSync")
        if applied and applied.get("status") == "False" and "ref-blocked" in str(applied.get("message", "")):
            errors.append("ref-blocked leaked into Applied=False instead of RepositoryInSync")
        if not repo_c or repo_c.get("status") != "False" or repo_c.get("reason") != "RefChangeBlocked":
            errors.append(f"expected RepositoryInSync=False/RefChangeBlocked, got {repo_c!r}")

    if delivered_messages is not None and not model.agent_suspended and not model.desired_suspended:
        # internal/controller/agentsession_controller.go (not documented: accepted messages are delivered while running)
        missing = [m for m in model.messages_delivered if m not in delivered_messages]
        if missing:
            errors.append(f"accepted messages never delivered: {missing}")

    return errors
