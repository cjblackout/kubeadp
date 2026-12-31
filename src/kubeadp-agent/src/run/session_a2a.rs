//! Session implementation of [`RunTarget`] for A2A task and message delivery.

use std::path::PathBuf;
use std::sync::atomic::Ordering;
use std::sync::{Arc, Mutex, MutexGuard};
use std::time::Instant;

use a2a::{A2AError as SdkA2AError, TaskState};

use crate::core::a2a::delivery::{ApplyOutcome, LadderConfig, LadderStep};
use crate::core::a2a::inbox::{inbox_dir_for, QueuedMessage};
use crate::core::a2a::inject::join_framed;
use crate::core::a2a::sink::AgentSink;
use crate::core::a2a::{A2AError, A2aTask};
use crate::orchestrate::session_control::set_paused;
use crate::orchestrate::sessions_api::{
    deliver_message, deliver_synthetic_message, DeliverOutcome, SessionsApiState,
};
use crate::orchestrate::state::{SessionState, SessionStatus};
use crate::run::a2a::{overlay_task_state, DeliveryCheck, RunTarget};

fn lock<T>(m: &Mutex<T>) -> MutexGuard<'_, T> {
    m.lock().unwrap_or_else(|e| e.into_inner())
}

/// Maps a [`SessionStatus`] and paused flag to A2A [`TaskState`].
pub fn map_session_status(status: SessionStatus, paused: bool) -> TaskState {
    match status {
        SessionStatus::Starting
        | SessionStatus::Restarting
        | SessionStatus::Running
        | SessionStatus::Backoff => TaskState::Working,
        SessionStatus::Stopped if paused => TaskState::Canceled,
        SessionStatus::Stopped => TaskState::Completed,
        SessionStatus::Failed | SessionStatus::StartBlocked => TaskState::Failed,
    }
}

/// Derives a stable opencode synthetic message id (`msg_` + sanitized id).
fn sanitize_synthetic_id(id: &str) -> String {
    let s: String = id
        .chars()
        .filter(|c| c.is_ascii_alphanumeric() || matches!(c, '_' | '-'))
        .collect();
    if s.is_empty() {
        "a2a".into()
    } else {
        s
    }
}

/// [`RunTarget`] backed by the supervisor's session state and PTY/serve API.
pub struct SessionTarget {
    api: Arc<SessionsApiState>,
    inbox_root: PathBuf,
    ladder: LadderConfig,
}

impl SessionTarget {
    pub fn new(api: Arc<SessionsApiState>, inbox_root: PathBuf, ladder: LadderConfig) -> Self {
        Self {
            api,
            inbox_root,
            ladder,
        }
    }

    fn is_session(&self, name: &str) -> bool {
        self.api.controls.contains_key(name)
            || lock(&self.api.supervisor_state).sessions.contains_key(name)
    }

    fn to_task(&self, s: &SessionState) -> A2aTask {
        let paused = self
            .api
            .controls
            .get(&s.name)
            .is_some_and(|c| c.paused.load(Ordering::SeqCst));
        let msg = s
            .last_health_result
            .clone()
            .or_else(|| s.last_exit_reason.clone());
        let err = (s.status == SessionStatus::Failed)
            .then(|| s.last_exit_reason.clone())
            .flatten();
        overlay_task_state(
            &s.name,
            &self.inbox_dir(&s.name),
            map_session_status(s.status, paused),
            msg,
            err,
            vec![],
        )
    }

    fn deliver_synthetic(&self, session: &str, m: &QueuedMessage) -> bool {
        let id = format!("msg_{}", sanitize_synthetic_id(&m.message_id));
        let desc = format!("A2A from {} (hop {})", m.sender, m.hop);
        let md = serde_json::json!({
            "source": "a2a",
            "sender": m.sender,
            "message_id": m.message_id,
            "hop": m.hop,
        });
        let r = deliver_synthetic_message(
            &self.api, session, &m.sender, &id, &m.framed, &desc, &md, false,
        );
        matches!(r, DeliverOutcome::Accepted { .. })
    }
}

impl AgentSink for SessionTarget {
    fn ladder_config(&self) -> LadderConfig {
        self.ladder
    }

    fn inbox_dir(&self, id: &str) -> PathBuf {
        inbox_dir_for(&self.inbox_root, id)
    }

    fn unclaimed_step(&self) -> LadderStep {
        LadderStep::Queued
    }

    fn undeliverable(&self, id: &str) -> Option<String> {
        (!self.is_session(id))
            .then(|| format!("A2A message not delivered: session '{id}' no longer exists"))
    }

    fn is_idle(&self, id: &str) -> bool {
        lock(&self.api.supervisor_state)
            .sessions
            .get(id)
            .is_some_and(|s| s.status == SessionStatus::Running)
    }

    fn apply_idle_turn(&self, id: &str, claimed: &[QueuedMessage]) -> ApplyOutcome {
        let engine = lock(&self.api.supervisor_state)
            .sessions
            .get(id)
            .and_then(|s| s.engine.clone());
        let ok = match engine.as_deref() {
            Some("opencode") => claimed.iter().all(|m| self.deliver_synthetic(id, m)),
            // Claude sessions are woken by the asyncRewake waiter (`a2a-wait`); never paste as user input.
            Some("claude-code") => return ApplyOutcome::Held,
            _ => matches!(
                deliver_message(
                    &self.api,
                    id,
                    &claimed[0].sender,
                    &join_framed(claimed),
                    false
                ),
                DeliverOutcome::Accepted { .. }
            ),
        };
        if ok {
            ApplyOutcome::Applied
        } else {
            ApplyOutcome::Held
        }
    }

    fn apply_interrupt(&self, id: &str, claimed: &[QueuedMessage]) -> ApplyOutcome {
        self.apply_idle_turn(id, claimed)
    }
}

impl RunTarget for SessionTarget {
    fn kind(&self) -> &'static str {
        "session"
    }

    fn inbox_root(&self) -> PathBuf {
        self.inbox_root.clone()
    }

    fn contains(&self, id: &str) -> bool {
        self.is_session(id)
    }

    fn get_task(&self, id: &str) -> Result<A2aTask, A2AError> {
        let s = lock(&self.api.supervisor_state)
            .sessions
            .get(id)
            .cloned()
            .ok_or_else(|| A2AError::task_not_found(id))?;
        Ok(self.to_task(&s))
    }

    fn list_tasks(
        &self,
        ctx: Option<&str>,
        st: Option<&TaskState>,
    ) -> Result<Vec<A2aTask>, A2AError> {
        let rows: Vec<_> = lock(&self.api.supervisor_state)
            .sessions
            .values()
            .cloned()
            .collect();
        let mut out: Vec<_> = rows
            .iter()
            .map(|s| self.to_task(s))
            .filter(|t| {
                ctx.is_none_or(|c| t.context_id.as_deref() == Some(c))
                    && st.is_none_or(|sf| &t.state == sf)
            })
            .collect();
        out.sort_by(|a, b| a.id.cmp(&b.id));
        Ok(out)
    }

    fn cancel_task(&self, id: &str) -> Result<A2aTask, A2AError> {
        let ctrl = self
            .api
            .controls
            .get(id)
            .ok_or_else(|| A2AError::task_not_found(id))?;
        set_paused(&ctrl, true);
        let mut st = lock(&self.api.supervisor_state);
        let s = st
            .sessions
            .get_mut(id)
            .ok_or_else(|| A2AError::task_not_found(id))?;
        if s.status != SessionStatus::Failed {
            s.status = SessionStatus::Stopped;
        }
        let s = s.clone();
        drop(st);
        Ok(self.to_task(&s))
    }

    fn check_delivery(
        &self,
        id: &str,
        sender: &str,
        _msg_id: &str,
        _interrupt: bool,
    ) -> Result<DeliveryCheck, SdkA2AError> {
        if !lock(&self.api.supervisor_state).sessions.contains_key(id) {
            return Err(SdkA2AError::task_not_found(id));
        }
        if lock(&self.api.message_limits)
            .record(id, sender, Instant::now())
            .is_some()
        {
            return Err(SdkA2AError::invalid_params(
                "session message budget exhausted",
            ));
        }
        Ok(DeliveryCheck::Accept)
    }
}
