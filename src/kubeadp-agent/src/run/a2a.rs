//! Kind-agnostic A2A task backend, message sink, and delivery router for runs.
//!
//! Each run kind implements [`RunTarget`] (plus [`AgentSink`]) in its own
//! module. [`RunA2A`] holds an ordered list of registered targets, serializes
//! escalations per run id with a bounded FIFO slot map, manages ladder
//! watchers and restart recovery, and serves `POST /api/v1/a2a/deliver`.
//!
//! This module knows no run kind by name.

use std::collections::{HashMap, HashSet, VecDeque};
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex, MutexGuard};

use a2a::{error_code, A2AError as SdkA2AError, Artifact, TaskState};
use axum::extract::State;
use axum::http::StatusCode;
use axum::response::{IntoResponse, Response};
use axum::{Json, Router};

use crate::core::a2a::deliver_message::DeliverMessage;
use crate::core::a2a::delivery::{
    clear_expiry, read_expiry, sender_task_state as map_sender_task_state, LadderStep,
    LadderWatchers, SenderTaskState,
};
use crate::core::a2a::inbox::{
    now_unix, runs_with_uninjected, sweep_retention, Inbox, QueuedMessage,
};
use crate::core::a2a::sink::{ladder_pass as shared_ladder_pass, AgentSink};
use crate::core::a2a::{A2AError, A2aTask, DeliveryMeta, MessageSink, TaskBackend};

/// Upper bound on distinct in-memory per-run escalation slots.
const MAX_SLOTS: usize = 16384;

fn lock<T>(m: &Mutex<T>) -> MutexGuard<'_, T> {
    m.lock().unwrap_or_else(|e| e.into_inner())
}

/// Outcome of validating an inbound delivery before enqueueing.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum DeliveryCheck {
    /// Proceed to enqueue the message into the target's durable inbox.
    Accept,
    /// Already accepted previously; return success without enqueueing again.
    Duplicate,
}

/// Interface implemented by each run kind registered with [`RunA2A`].
pub trait RunTarget: AgentSink {
    /// Wire kind name matched against `DeliverMessage::to.kind`.
    fn kind(&self) -> &'static str;
    /// Noun used in enqueue error messages.
    fn inbox_label(&self) -> &'static str {
        self.kind()
    }
    /// Root directory containing this target's durable inboxes.
    fn inbox_root(&self) -> PathBuf;
    /// Whether this target owns `id`.
    fn contains(&self, id: &str) -> bool;
    fn get_task(&self, id: &str) -> Result<A2aTask, A2AError>;
    fn list_tasks(
        &self,
        ctx: Option<&str>,
        st: Option<&TaskState>,
    ) -> Result<Vec<A2aTask>, A2AError>;
    fn cancel_task(&self, id: &str) -> Result<A2aTask, A2AError>;
    /// Validates a delivery before it is enqueued.
    fn check_delivery(
        &self,
        id: &str,
        sender: &str,
        msg_id: &str,
        interrupt: bool,
    ) -> Result<DeliveryCheck, SdkA2AError>;
    /// Called only after a message is durably enqueued.
    fn after_enqueue(&self, _id: &str, _msg_id: &str) {}
    /// Optional target-specific immediate interrupt handler, called under the
    /// per-run serialization gate. Returning `None` falls through to the shared
    /// ladder with `interrupt = true`.
    fn immediate_interrupt(&self, _id: &str, _gate: &Mutex<()>) -> Option<Result<(), SdkA2AError>> {
        None
    }
}

/// Overlays durable inbox pending/expiry state onto a target's base `TaskState`.
pub(crate) fn overlay_task_state(
    id: &str,
    inbox: &Path,
    base: TaskState,
    status_message: Option<String>,
    err: Option<String>,
    artifacts: Vec<Artifact>,
) -> A2aTask {
    let (state, error) = match map_sender_task_state(
        Inbox::new(inbox).pending_count(),
        read_expiry(inbox).as_ref(),
    ) {
        SenderTaskState::Submitted => (TaskState::Submitted, err),
        SenderTaskState::Failed { reason } => (TaskState::Failed, Some(reason)),
        SenderTaskState::Working => (base, err),
    };
    A2aTask {
        id: id.into(),
        context_id: Some(id.into()),
        state,
        status_message,
        error,
        artifacts: (!artifacts.is_empty()).then_some(artifacts),
    }
}

fn err_resp(status: StatusCode, code: &str, msg: impl Into<String>) -> Response {
    (
        status,
        Json(serde_json::json!({ "code": code, "message": msg.into() })),
    )
        .into_response()
}

/// Kind-agnostic A2A runtime coordinating one or more [`RunTarget`]s.
pub struct RunA2A {
    targets: Vec<Arc<dyn RunTarget>>,
    host_label: &'static str,
    slots: Mutex<HashMap<String, Arc<Mutex<()>>>>,
    slot_order: Mutex<VecDeque<String>>,
    interrupt_pending: Mutex<HashSet<String>>,
    ladders: LadderWatchers,
    test_ladder_disabled: AtomicBool,
}

impl RunA2A {
    /// Creates a runtime over the ordered `targets`. When multiple targets are
    /// registered, earlier entries win `contains(id)` lookups and appear first
    /// in `list_tasks`.
    pub fn new(targets: Vec<Arc<dyn RunTarget>>, host_label: &'static str) -> Self {
        Self {
            targets,
            host_label,
            slots: Mutex::new(HashMap::new()),
            slot_order: Mutex::new(VecDeque::new()),
            interrupt_pending: Mutex::new(HashSet::new()),
            ladders: LadderWatchers::new(),
            test_ladder_disabled: AtomicBool::new(false),
        }
    }

    #[cfg(test)]
    pub(crate) fn set_test_ladder_disabled(&self, v: bool) {
        self.test_ladder_disabled.store(v, Ordering::Relaxed);
    }

    fn target_by_kind(&self, kind: &str) -> Option<&Arc<dyn RunTarget>> {
        self.targets.iter().find(|t| t.kind() == kind)
    }

    fn resolve(&self, id: &str) -> Option<&Arc<dyn RunTarget>> {
        self.targets.iter().find(|t| t.contains(id)).or_else(|| {
            // Fall back to the last registered target only when single-target
            // lookup should report target-specific errors (e.g. killed/missing).
            self.targets.last().filter(|_| self.targets.len() > 1)
        })
    }

    /// Sweeps expired retention rows and restarts ladder watchers across every
    /// registered target's inbox root.
    pub fn recover_pending(self: &Arc<Self>) {
        let mut seen_roots = Vec::new();
        for t in &self.targets {
            let root = t.inbox_root();
            if !seen_roots.contains(&root) {
                seen_roots.push(root);
            }
        }
        for root in seen_roots {
            sweep_retention(&root);
            for run in runs_with_uninjected(&root) {
                if let Some(target) = self.targets.iter().find(|t| t.contains(&run)) {
                    self.ensure_ladder(&run, Arc::clone(target));
                }
            }
        }
    }

    fn slot(&self, id: &str) -> Arc<Mutex<()>> {
        let (mut order, mut map) = (lock(&self.slot_order), lock(&self.slots));
        if !map.contains_key(id) {
            let mut skipped = 0usize;
            while map.len() >= MAX_SLOTS && skipped < order.len() {
                let Some(oldest) = order.pop_front() else {
                    break;
                };
                if map.get(&oldest).is_some_and(|s| Arc::strong_count(s) > 1) {
                    order.push_back(oldest);
                    skipped += 1;
                } else {
                    map.remove(&oldest);
                }
            }
            order.push_back(id.into());
        }
        map.entry(id.into())
            .or_insert_with(|| Arc::new(Mutex::new(())))
            .clone()
    }

    fn enqueue(
        &self,
        target: &dyn RunTarget,
        id: &str,
        sender: &str,
        text: &str,
        msg_id: &str,
        meta: DeliveryMeta,
    ) -> Result<(), SdkA2AError> {
        let dir = target.inbox_dir(id);
        clear_expiry(&dir);
        let msg = QueuedMessage {
            message_id: msg_id.into(),
            sender: sender.into(),
            hop: meta.hop,
            context_id: meta.context_id,
            task_id: meta.task_id,
            framed: text.into(),
            queued_at: now_unix(),
        };
        Inbox::with_ttl(&dir, target.ladder_config().ttl_secs)
            .enqueue(msg)
            .map(|_| ())
            .map_err(|e| {
                SdkA2AError::internal(format!(
                    "failed to enqueue the A2A message into the {} inbox: {e}",
                    target.inbox_label()
                ))
            })
    }

    pub(crate) fn ladder_pass(
        &self,
        target: &dyn RunTarget,
        id: &str,
        interrupt: bool,
    ) -> LadderStep {
        let slot = self.slot(id);
        let _gate = lock(&slot);
        shared_ladder_pass(target, id, interrupt, now_unix())
    }

    fn ensure_ladder(self: &Arc<Self>, run_id: &str, target: Arc<dyn RunTarget>) {
        if self.test_ladder_disabled.load(Ordering::Relaxed) {
            return;
        }
        let dir = target.inbox_dir(run_id);
        let (me, me2) = (Arc::clone(self), Arc::clone(self));
        let (id, id2) = (run_id.to_string(), run_id.to_string());
        self.ladders.ensure(
            run_id,
            move || {
                let int = lock(&me.interrupt_pending).contains(&id);
                let step = me.ladder_pass(&*target, &id, int);
                if matches!(step, LadderStep::Interrupt | LadderStep::Injected) {
                    lock(&me.interrupt_pending).remove(&id);
                }
                step
            },
            move || {
                let empty = Inbox::new(&dir).uninjected_count() == 0;
                if empty {
                    lock(&me2.interrupt_pending).remove(&id2);
                }
                empty
            },
        );
    }

    fn deliver_to(
        self: &Arc<Self>,
        target: &Arc<dyn RunTarget>,
        id: &str,
        sender: &str,
        text: &str,
        msg_id: &str,
        meta: DeliveryMeta,
    ) -> Result<(), SdkA2AError> {
        let interrupt = meta.interrupt;
        if target.check_delivery(id, sender, msg_id, interrupt)? == DeliveryCheck::Duplicate {
            return Ok(());
        }
        self.enqueue(&**target, id, sender, text, msg_id, meta)?;
        target.after_enqueue(id, msg_id);
        if interrupt {
            let slot = self.slot(id);
            if let Some(res) = target.immediate_interrupt(id, &slot) {
                if res.is_err() {
                    self.ensure_ladder(id, Arc::clone(target));
                }
                return res;
            }
            lock(&self.interrupt_pending).insert(id.into());
            let step = self.ladder_pass(&**target, id, true);
            let empty = Inbox::new(target.inbox_dir(id)).uninjected_count() == 0;
            if matches!(step, LadderStep::Interrupt | LadderStep::Injected) || empty {
                lock(&self.interrupt_pending).remove(id);
                if empty {
                    return Ok(());
                }
            }
        }
        self.ensure_ladder(id, Arc::clone(target));
        Ok(())
    }
}

impl TaskBackend for RunA2A {
    fn get_task(&self, id: &str) -> Result<A2aTask, A2AError> {
        self.resolve(id)
            .ok_or_else(|| A2AError::task_not_found(id))?
            .get_task(id)
    }

    fn list_tasks(
        &self,
        ctx: Option<&str>,
        st: Option<&TaskState>,
    ) -> Result<Vec<A2aTask>, A2AError> {
        let mut out = Vec::new();
        for t in &self.targets {
            out.extend(t.list_tasks(ctx, st)?);
        }
        Ok(out)
    }

    fn cancel_task(&self, id: &str) -> Result<A2aTask, A2AError> {
        self.resolve(id)
            .ok_or_else(|| A2AError::task_not_found(id))?
            .cancel_task(id)
    }
}

impl MessageSink for Arc<RunA2A> {
    fn deliver_with_meta(
        &self,
        id: &str,
        sender: &str,
        text: &str,
        msg_id: &str,
        meta: DeliveryMeta,
    ) -> Result<(), SdkA2AError> {
        let target = self
            .targets
            .iter()
            .find(|t| t.contains(id))
            .or_else(|| self.targets.first().filter(|_| self.targets.len() == 1))
            .ok_or_else(|| SdkA2AError::task_not_found(id))?;
        self.deliver_to(target, id, sender, text, msg_id, meta)
    }
}

/// `POST /api/v1/a2a/deliver` handler shared by every registered host layout.
pub async fn deliver(State(a2a): State<Arc<RunA2A>>, Json(req): Json<DeliverMessage>) -> Response {
    let Some(target) = a2a.target_by_kind(&req.to.kind) else {
        let exp = a2a.targets.first().map_or("target", |t| t.kind());
        return err_resp(
            StatusCode::NOT_FOUND,
            "unknown_target",
            format!(
                "no such {exp} (kind '{}' is not served by {})",
                req.to.kind, a2a.host_label
            ),
        );
    };
    let meta = DeliveryMeta {
        hop: req.hop,
        interrupt: false,
        ..Default::default()
    };
    match a2a.deliver_to(
        target,
        &req.to.name,
        &req.from.address(),
        &req.framed(),
        &req.message_id,
        meta,
    ) {
        Ok(()) => (
            StatusCode::OK,
            Json(serde_json::json!({ "delivered": true, "delivery": "queued" })),
        )
            .into_response(),
        Err(e) if e.code == error_code::TASK_NOT_FOUND => err_resp(
            StatusCode::NOT_FOUND,
            "unknown_target",
            format!("no such {}", target.kind()),
        ),
        Err(e) => err_resp(
            StatusCode::SERVICE_UNAVAILABLE,
            "target_unreachable",
            e.message,
        ),
    }
}

/// Builds the server-routed `POST /api/v1/a2a/deliver` router.
pub fn deliver_router(a2a: Arc<RunA2A>) -> Router {
    Router::new()
        .route("/api/v1/a2a/deliver", axum::routing::post(deliver))
        .with_state(a2a)
}
