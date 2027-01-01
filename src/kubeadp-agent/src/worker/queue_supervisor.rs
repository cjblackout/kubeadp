//! The queue supervisor: keeps the per-run message queue honest between
//! turns, in the case that the next turn does not come on its own.
//!
//! A message that the engine could not take live is parked in the run's
//! queue (`a2a_message`, sender `'api'`): while a job is paused or on an
//! engine without a live channel it is delivered at the next turn boundary
//! (the resume/retry prompt drain). This supervisor closes the remaining
//! gap: a message parked while a RUNNING OpenCode job's conversation was not
//! reachable yet (the run starting, the private serve child not up) is
//! stored in the engine's own conversation as soon as the serve answers, so
//! the model sees it as the newest user message without waiting for the
//! turn to end.
//!
//! One background thread per worker process:
//! - one sweep at startup (messages parked before a restart),
//! - one sweep after every enqueue (the queue's hook; best-effort),
//! - one sweep every [`TICK_SECS`] (covers a dropped notification).
//!
//! Only a RUNNING OpenCode job is touched: an interrupted job is resumed by
//! its message or the operator's retry, a paused or terminal job by the
//! operator, and a running claude-code/antigravity job delivers its queue at
//! the turn boundary by design.
//!
//! Storing is all-or-nothing per sweep (the same rule as the A2A ladder's
//! serve-backed idle turn): a failure leaves the whole batch queued for the
//! next sweep, and a repeated store of the same message id is a no-op in the
//! engine (a 409 for the same synthetic id counts as stored).

use std::path::{Path, PathBuf};
use std::sync::mpsc;
use std::time::Duration;

/// The sweep period when no enqueue has notified (seconds).
const TICK_SECS: u64 = 15;

/// Starts the supervisor on a background thread bound to `state_root` and
/// registers the queue's enqueue hook so a fresh message triggers a sweep
/// without waiting for the tick.
pub fn start(state_root: PathBuf) {
    let (tx, rx) = mpsc::channel::<String>();
    crate::engine::emulate::queue::set_enqueue_hook(Box::new(move |run_id| {
        // Best effort: the channel is unbounded, so a send only fails if the
        // sweep thread has died, and a lost notification is picked up by the
        // periodic tick.
        let _ = tx.send(run_id.to_string());
    }));
    match std::thread::Builder::new()
        .name("queue-supervisor".into())
        .spawn(move || {
            sweep_all(&state_root);
            loop {
                let _ = rx.recv_timeout(Duration::from_secs(TICK_SECS));
                sweep_all(&state_root);
            }
        }) {
        Ok(_) => {}
        Err(e) => {
            tracing::warn!(
                component = "worker",
                error = %e,
                action = "queued messages will be stored at the next agent start",
                "failed to start the queue supervisor thread"
            );
        }
    }
}

/// Sweeps every run that still has queued (api) messages.
fn sweep_all(state_root: &Path) {
    for run_id in crate::engine::emulate::queue::pending_run_ids(state_root) {
        sweep_run(state_root, &run_id);
    }
}

/// Stores `run_id`'s queued messages in the job's conversation when the job
/// is a RUNNING OpenCode job; otherwise the queue keeps them for the next
/// turn boundary (or the operator).
fn sweep_run(state_root: &Path, run_id: &str) {
    let meta = match crate::core::job::JobMetadata::resolve(state_root, run_id) {
        Ok(meta) => meta,
        Err(_) => return, // the row is gone; the rows are reaped with it
    };
    let status = crate::core::job::compute_status(&meta, state_root);
    if status != crate::core::job::JobStatus::Running {
        return;
    }
    if meta.engine.as_deref() != Some("opencode") {
        return;
    }
    let Some(pid) = meta.pid else {
        return;
    };
    let run = crate::engine::run::Run::from_job(&meta, "opencode", state_root);
    let pending = match crate::engine::emulate::queue::pending(&run) {
        Ok(p) if !p.is_empty() => p,
        _ => return,
    };
    let messages = pending
        .iter()
        .map(|p| {
            (
                engine_message_id(&p.message_id),
                p.message.clone(),
                "message from the operator".to_string(),
                serde_json::json!({ "source": "operator" }),
            )
        })
        .collect::<Vec<_>>();
    let conversation = match crate::engine::opencode::serve::job_conversation(
        pid as i32,
        meta.conversation_id.as_deref(),
    ) {
        Ok(conversation) => conversation,
        Err(e) => {
            // The run is starting or ending: the next sweep or turn takes them.
            tracing::debug!(
                component = "worker",
                job = %run_id,
                error = %e,
                "queued message(s) held: the job's conversation is not reachable"
            );
            return;
        }
    };
    match crate::engine::opencode::serve::store_messages(&conversation, &messages) {
        Ok(()) => {
            let ids: Vec<String> = pending.iter().map(|p| p.message_id.clone()).collect();
            match crate::engine::emulate::queue::mark_injected_ids(
                state_root, run_id, &ids, "store",
            ) {
                Ok(marked) if marked == ids.len() => {
                    tracing::info!(
                        component = "worker",
                        job = %run_id,
                        messages = marked,
                        "queued message(s) stored in the running job's conversation"
                    );
                }
                other => {
                    tracing::warn!(
                        component = "worker",
                        job = %run_id,
                        error = ?other,
                        action = "the stored message is injected on the next resume or retry",
                        "stored the queued message(s) but could not record the delivery"
                    );
                }
            }
        }
        Err(e) => {
            tracing::warn!(
                component = "worker",
                job = %run_id,
                error = %e,
                action = "retried",
                "the engine refused the queued message(s)"
            );
        }
    }
}

/// The id of a queued message (`msg-<uuid>`) in the form the engine accepts
/// (`msg_...`), the same for every attempt so that none is stored twice.
fn engine_message_id(queued: &str) -> String {
    format!("msg_{}", queued.trim_start_matches("msg-"))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_queued_id_has_the_form_the_engine_accepts() {
        assert_eq!(engine_message_id("msg-1f-2a"), "msg_1f-2a");
        assert_eq!(engine_message_id("plain"), "msg_plain");
    }

    /// A job row with the given engine/status/pid facts, persisted in a
    /// fresh state root.
    fn persist_job(
        state_root: &Path,
        job_id: &str,
        engine: &str,
        pid: Option<u32>,
        pid_start_time: Option<u64>,
    ) -> PathBuf {
        let work = state_root.join("work").join(job_id);
        std::fs::create_dir_all(&work).unwrap();
        let meta = crate::core::job::JobMetadata {
            job_id: job_id.to_string(),
            project: "proj".to_string(),
            prompt: "p".to_string(),
            resolved_prompt: "p".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "normal".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: chrono::Utc::now(),
            worktree_path: work.clone(),
            branch: format!("job/{job_id}"),
            base_ref: "main".to_string(),
            conversation_id: None,
            retry_count: 0,
            pid,
            exit_code: None,
            status: None,
            hindsight: None,
            auto_recall: None,
            auto_retain: None,
            retry_prompt: None,
            read_only: false,
            external_worktree: false,
            pid_start_time,
            hindsight_bank: None,
            proxy: None,
            max_runtime: None,
            started_at: None,
            hindsight_query: None,
            hindsight_turn_sync: None,
            compact_before_retry: None,
            sandbox_info: None,
            engine: Some(engine.to_string()),
            finished_at: None,
            forked_from: None,
            continuation_count: 0,
            reason: None,
        };
        meta.insert_new(state_root, None).unwrap();
        work
    }

    fn run_view(state_root: &Path, job_id: &str) -> crate::engine::run::Run {
        let meta = crate::core::job::JobMetadata::resolve(state_root, job_id)
            .unwrap_or_else(|e| panic!("job {job_id} must resolve: {e}"));
        crate::engine::run::Run::from_job(
            &meta,
            meta.engine.as_deref().unwrap_or("antigravity"),
            state_root,
        )
    }

    /// A finished job keeps its queued messages: the supervisor only stores
    /// for a RUNNING opencode job, a terminal one is the operator's to resume.
    #[test]
    fn sweep_leaves_a_finished_job_alone() {
        let dir = tempfile::tempdir().unwrap();
        let state_root = dir.path().to_path_buf();
        crate::state::StateDb::open(&state_root).unwrap();
        persist_job(&state_root, "qs-done", "opencode", None, None);

        let run = run_view(&state_root, "qs-done");
        crate::engine::emulate::queue::enqueue(&run, "still queued").unwrap();
        assert_eq!(crate::engine::emulate::queue::len(&run).unwrap(), 1);

        sweep_run(&state_root, "qs-done");

        assert_eq!(crate::engine::emulate::queue::len(&run).unwrap(), 1);
        assert!(crate::engine::emulate::queue::injected_deliveries(&run, 10)
            .unwrap()
            .is_empty());
    }

    /// A RUNNING opencode job whose conversation is not reachable keeps the
    /// batch queued (all-or-nothing hold): nothing is marked delivered, so
    /// the next sweep (or the next turn) still sees it.
    #[test]
    fn sweep_holds_when_the_serve_is_not_reachable() {
        let dir = tempfile::tempdir().unwrap();
        let state_root = dir.path().to_path_buf();
        crate::state::StateDb::open(&state_root).unwrap();

        // A live process the row can point at: a sleep that outlives the test.
        let mut child = std::process::Command::new("sleep")
            .arg("30")
            .spawn()
            .unwrap();
        let pid = child.id();
        // Wait until the start time is observable so compute_status trusts it.
        let start_time = (0..50)
            .find_map(|_| {
                std::thread::sleep(std::time::Duration::from_millis(50));
                crate::core::job::get_process_start_time(pid)
            })
            .unwrap_or_else(|| panic!("no start time for pid {pid}"));
        persist_job(
            &state_root,
            "qs-running",
            "opencode",
            Some(pid),
            Some(start_time),
        );
        assert_eq!(
            crate::core::job::compute_status(
                &crate::core::job::JobMetadata::resolve(&state_root, "qs-running").unwrap(),
                &state_root,
            ),
            crate::core::job::JobStatus::Running
        );

        let run = run_view(&state_root, "qs-running");
        crate::engine::emulate::queue::enqueue(&run, "held message").unwrap();
        assert_eq!(crate::engine::emulate::queue::len(&run).unwrap(), 1);

        // No `opencode serve` child exists for that pid, so the store cannot
        // reach the conversation and the message must stay queued.
        sweep_run(&state_root, "qs-running");

        assert_eq!(crate::engine::emulate::queue::len(&run).unwrap(), 1);
        assert!(crate::engine::emulate::queue::injected_deliveries(&run, 10)
            .unwrap()
            .is_empty());
        let _ = child.kill();
        let _ = child.wait();
    }
}
