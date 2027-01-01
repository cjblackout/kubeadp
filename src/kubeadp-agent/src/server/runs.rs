//! E4 run-control endpoints (design section 2.5): `interrupt`, `pause`,
//! `compact`, `fork`, `revert` and `todo`, all addressed by run id.
//!
//! A request resolves the [`Run`] through [`crate::state::RunRegistry`] and the run's
//! engine through the [`EngineRegistry`]; the engine's reported capability for
//! the endpoint then decides the answer (design 2.4 rule, 501 only where
//! genuinely impossible):
//!
//! - `Unsupported` -- 501 `{"code":"unsupported","engine":<id>}` (the E1
//!   contract body via [`crate::engine::errors::to_response`]),
//! - `Native`/`Emulated` -- dispatched through the [`EmulatingEngine`]
//!   wrapper, which delegates a native endpoint to the inner engine and fronts
//!   an emulated one itself.

use axum::extract::{Extension, State};
use axum::response::{IntoResponse, Response};
use axum::Json;
use serde::Deserialize;
use serde_json::json;
use std::sync::Arc;

use crate::core::config::Config;
use crate::core::job::JobMetadata;
use crate::core::output::CommandOutput;
use crate::engine::capability::{CapEndpointKey, Capability};
use crate::engine::emulate::EmulatingEngine;
use crate::engine::errors::EngineError;
use crate::engine::run::{Compaction, Run};
use crate::engine::{Engine, EngineRegistry, MessageDelivery, RunKind};
use crate::server::{ApiJson, ApiPath, AppState};
use crate::state::RunRegistry;

/// Runs a job-mode engine control dispatch for `key` off the tokio worker
/// pool. Job control dispatches are blocking: interrupt terminates a process
/// group with grace, pause/compact/revert walk the git worktree, fork copies
/// it, message reaches the run's PTY. A direct inline call on a worker thread
/// would hold that worker (and, with a single-worker runtime, the whole HTTP
/// surface) for the duration. The dispatch runs on the blocking pool (via
/// `Handle::block_on`) and the handler awaits it, so `/healthz` and `/readyz`
/// stay schedulable even when a job control call is stuck in synchronous code.
async fn engine_run_blocking<O, F, Fut>(
    config: &Config,
    registry: &Arc<EngineRegistry>,
    job_id: &str,
    key: CapEndpointKey,
    dispatch: F,
) -> Result<O, EngineError>
where
    O: Send + 'static,
    F: FnOnce(Arc<EmulatingEngine>, Run) -> Fut + Send + 'static,
    Fut: std::future::Future<Output = Result<O, EngineError>> + Send + 'static,
{
    let config = config.clone();
    let registry = Arc::clone(registry);
    let job_id = job_id.to_string();
    let job_id_for_task = job_id.clone();
    // The engine is resolved AND the dispatch run inside the blocking task so
    // the (sqlite + git + process) work never touches a tokio worker.
    let result = tokio::task::spawn_blocking(move || {
        let resolved = resolve_job_run_control(&config, &registry, &job_id_for_task, key);
        match resolved {
            Ok((run, engine)) => {
                let fut = dispatch(engine, run);
                tokio::runtime::Handle::current().block_on(fut)
            }
            Err(err) => Err(err),
        }
    })
    .await;
    match result {
        Ok(result) => result,
        Err(e) => Err(EngineError::Internal(format!(
            "job '{job_id}' control task failed: {e}"
        ))),
    }
}

/// Resolves `run` and its emulation wrapper, gating `key` on the engine's
/// reported capability (an `Unsupported` endpoint answers 501).
fn resolve_run_control(
    registry: &EngineRegistry,
    runs: &RunRegistry,
    run_id: &str,
    key: CapEndpointKey,
) -> Result<(Run, Arc<EmulatingEngine>), EngineError> {
    let run = runs
        .get(run_id)
        .map_err(|e| EngineError::Internal(format!("{e:#}")))?
        .ok_or_else(|| EngineError::NotFound {
            run: run_id.to_string(),
        })?;
    let engine = registry
        .emulating(&run.engine)
        .ok_or_else(|| EngineError::UnknownEngine {
            engine: run.engine.clone(),
        })?;
    if engine.capability(key) == Capability::Unsupported {
        return Err(EngineError::unsupported(run.engine.clone(), key));
    }
    Ok((run, engine))
}

/// Resolves a JOB to its `Run` view and emulation wrapper, gating `key` on
/// the engine's reported capability (an `Unsupported` endpoint answers 501).
///
/// The job surface (`/api/v1/jobs/{id}/...`) resolves the job row on demand
/// ([`crate::core::job::JobMetadata::resolve`], prefix-tolerant) and builds
/// the trait `Run` from it; the engine is the row's recorded engine (falling
/// back to the config's job default, then "antigravity" for rows written before
/// engine selection existed). No in-memory registry is consulted, so the
/// routes keep working across process restarts and agree with `status`/
/// `retry`/`kill`, which all resolve the row the same way.
/// Resolves a job row, mapping the command error to the worker's error
/// types (404 for an unknown job, 500 otherwise).
fn resolve_job_meta(config: &Config, job_id: &str) -> Result<JobMetadata, EngineError> {
    JobMetadata::resolve(&config.state_root, job_id).map_err(|e| {
        if let Some(err) = e.downcast_ref::<crate::core::error::AgentRunError>() {
            if matches!(err.kind, crate::core::error::ErrorKind::NotFound) {
                return EngineError::NotFound {
                    run: job_id.to_string(),
                };
            }
        }
        let msg = e.to_string();
        let clean = match msg.find(" (no job record in ") {
            Some(idx) => &msg[..idx],
            None => msg.as_str(),
        };
        EngineError::Internal(format!("failed to resolve job '{job_id}': {clean}"))
    })
}

fn resolve_job_run_control(
    config: &Config,
    registry: &EngineRegistry,
    job_id: &str,
    key: CapEndpointKey,
) -> Result<(Run, Arc<EmulatingEngine>), EngineError> {
    let meta = resolve_job_meta(config, job_id)?;
    let engine = match meta.engine.as_deref() {
        Some(e) => e.to_string(),
        None => registry.default_for(RunKind::Job).clone(),
    };
    let run = Run::from_job(&meta, &engine, &config.state_root);
    let engine = registry
        .emulating(&run.engine)
        .ok_or_else(|| EngineError::UnknownEngine {
            engine: run.engine.clone(),
        })?;
    if engine.capability(key) == Capability::Unsupported {
        return Err(EngineError::unsupported(run.engine.clone(), key));
    }
    Ok((run, engine))
}

/// `POST /api/v1/runs/{id}/interrupt` -- interrupt a run (native or emulated).
pub async fn interrupt_run(
    Extension(registry): Extension<Arc<EngineRegistry>>,
    Extension(runs): Extension<Arc<RunRegistry>>,
    ApiPath(run_id): ApiPath<String>,
) -> Response {
    let result = match resolve_run_control(&registry, &runs, &run_id, "interrupt") {
        Ok((run, engine)) => engine.interrupt(&run).await,
        Err(err) => Err(err),
    };
    match result {
        Ok(()) => Json(json!({ "run_id": run_id, "interrupted": true })).into_response(),
        Err(err) => crate::engine::errors::to_response(&err),
    }
}

/// The `pause`/`resume` request body.
#[derive(Debug, Deserialize)]
pub struct PauseBody {
    #[serde(default)]
    paused: bool,
    /// Prompt for the turn that follows a resume (jobs only).
    #[serde(default)]
    prompt: String,
}

/// `POST /api/v1/runs/{id}/pause` -- pause/resume a run. `{"paused": true}`
/// pauses, `{"paused": false}` resumes.
pub async fn pause_run(
    Extension(registry): Extension<Arc<EngineRegistry>>,
    Extension(runs): Extension<Arc<RunRegistry>>,
    ApiPath(run_id): ApiPath<String>,
    ApiJson(body): ApiJson<PauseBody>,
) -> Response {
    let result = match resolve_run_control(&registry, &runs, &run_id, "pause") {
        Ok((run, engine)) => engine.pause(&run, body.paused).await,
        Err(err) => Err(err),
    };
    match result {
        Ok(()) => Json(json!({ "run_id": run_id, "paused": body.paused })).into_response(),
        Err(err) => crate::engine::errors::to_response(&err),
    }
}

/// Builds the JSON body for a compact endpoint answer from the engine's
/// [`Compaction`] outcome.
fn compact_answer(
    run_id: Option<String>,
    job_id: Option<String>,
    outcome: Compaction,
) -> serde_json::Value {
    let (compacted, tokens_before, tokens_after) = match outcome {
        Compaction::Done {
            tokens_before,
            tokens_after,
        } => (true, tokens_before, tokens_after),
        Compaction::NothingToCompact => (false, None, None),
    };
    let mut obj = serde_json::Map::new();
    if let Some(run_id) = run_id {
        obj.insert("run_id".to_string(), json!(run_id));
    }
    if let Some(job_id) = job_id {
        obj.insert("job_id".to_string(), json!(job_id));
    }
    obj.insert("compacted".to_string(), json!(compacted));
    if let Some(t) = tokens_before {
        obj.insert("tokens_before".to_string(), json!(t));
    }
    if let Some(t) = tokens_after {
        obj.insert("tokens_after".to_string(), json!(t));
    }
    serde_json::Value::Object(obj)
}

/// `POST /api/v1/runs/{id}/compact` -- compact a run's context (engine-native
/// compaction; every engine compacts natively). The request carries no
/// instructions, so the compact gets the agent's live compaction instructions.
pub async fn compact_run(
    Extension(registry): Extension<Arc<EngineRegistry>>,
    Extension(runs): Extension<Arc<RunRegistry>>,
    ApiPath(run_id): ApiPath<String>,
) -> Response {
    let result = match resolve_run_control(&registry, &runs, &run_id, "compact") {
        Ok((run, engine)) => {
            let instructions = crate::core::config::live_compaction()
                .current()
                .instructions;
            engine.compact(&run, instructions.as_deref()).await
        }
        Err(err) => Err(err),
    };
    match result {
        Ok(outcome) => Json(compact_answer(Some(run_id), None, outcome)).into_response(),
        Err(err) => crate::engine::errors::to_response(&err),
    }
}

/// `POST /api/v1/runs/{id}/fork` -- fork a run into a new run (native or
/// emulated worktree copy), returning the new run id.
pub async fn fork_run(
    Extension(registry): Extension<Arc<EngineRegistry>>,
    Extension(runs): Extension<Arc<RunRegistry>>,
    ApiPath(run_id): ApiPath<String>,
) -> Response {
    let result = match resolve_run_control(&registry, &runs, &run_id, "fork") {
        Ok((from, engine)) => {
            // The E4 emulated fork seeds itself from the source run; the
            // placeholder run is the kubeadp-agent (new) run the caller
            // pre-created, which native forks may populate.
            let placeholder = Run::new(
                format!("{}:pending", from.id),
                from.kind,
                from.workdir.clone(),
            );
            engine.fork(&placeholder, &from).await
        }
        Err(err) => Err(err),
    };
    match result {
        Ok(new_id) => Json(json!({ "run_id": new_id, "forked_from": run_id })).into_response(),
        Err(err) => crate::engine::errors::to_response(&err),
    }
}

/// The `revert` request body. An empty commit means *unrevert* (restore the
/// work `revert` discarded).
#[derive(Debug, Deserialize)]
pub struct RevertBody {
    #[serde(default)]
    commit: String,
}

/// `POST /api/v1/runs/{id}/revert` -- revert a run's worktree to its latest
/// checkpoint (`{"commit": ""}` unreverts).
pub async fn revert_run(
    Extension(registry): Extension<Arc<EngineRegistry>>,
    Extension(runs): Extension<Arc<RunRegistry>>,
    ApiPath(run_id): ApiPath<String>,
    ApiJson(body): ApiJson<RevertBody>,
) -> Response {
    let result = match resolve_run_control(&registry, &runs, &run_id, "revert") {
        Ok((run, engine)) => engine.revert(&run, &body.commit).await,
        Err(err) => Err(err),
    };
    match result {
        Ok(()) => Json(json!({
            "run_id": run_id,
            "reverted": !body.commit.is_empty(),
            "commit": body.commit,
        }))
        .into_response(),
        Err(err) => crate::engine::errors::to_response(&err),
    }
}

/// `GET /api/v1/runs/{id}/todo` -- the run's structured todo list (collected
/// from its event stream by the emulation layer).
pub async fn todo_run(
    Extension(registry): Extension<Arc<EngineRegistry>>,
    Extension(runs): Extension<Arc<RunRegistry>>,
    ApiPath(run_id): ApiPath<String>,
) -> Response {
    let result = match resolve_run_control(&registry, &runs, &run_id, "todo") {
        Ok((run, engine)) => Ok(engine.todo_for(&run)),
        Err(err) => Err(err),
    };
    match result {
        Ok(todos) => Json(json!({ "run_id": run_id, "todos": todos })).into_response(),
        Err(err) => crate::engine::errors::to_response(&err),
    }
}

/// `GET /api/v1/runs/{id}/permissions` -- returns permissions for a run.
/// For an engine whose capability is `Unsupported`, answers 200 with an empty list
/// (`{"permissions": []}`). If the run does not exist, answers 404.
pub async fn permissions_run(
    Extension(registry): Extension<Arc<EngineRegistry>>,
    Extension(runs): Extension<Arc<RunRegistry>>,
    ApiPath(run_id): ApiPath<String>,
) -> Response {
    let run = match runs
        .get(&run_id)
        .map_err(|e| EngineError::Internal(format!("{e:#}")))
    {
        Ok(Some(r)) => r,
        Ok(None) => {
            return crate::engine::errors::to_response(&EngineError::NotFound { run: run_id })
        }
        Err(err) => return crate::engine::errors::to_response(&err),
    };
    if registry.emulating(&run.engine).is_none() {
        return crate::engine::errors::to_response(&EngineError::UnknownEngine {
            engine: run.engine.clone(),
        });
    }
    Json(json!({ "run_id": run_id, "permissions": [] })).into_response()
}

// ---------------------------------------------------------------------------
// Job-scoped run control (`/api/v1/jobs/{job_id}/...`, S2).
//
// The job surface resolves the job row on demand (prefix-tolerant) and gates
// on the recorded engine's reported capability; the same emulation wrapper
// the run surface uses fronts the endpoint, so claude/antigravity jobs answer
// interrupt/pause/message/fork/compact/revert/todo with real behaviour --
// never 501 because of the engine. `/api/v1/runs/{id}/*` resolves no runs in
// production (the run registry is populated only by tests); the job-scoped
// routes are the production surface.
// ---------------------------------------------------------------------------

/// `POST /api/v1/jobs/{id}/interrupt` -- interrupt a running job (emulated:
/// process-group SIGTERM -> SIGKILL, no kill bookkeeping).
pub async fn interrupt_job(
    State(config): State<AppState>,
    Extension(registry): Extension<Arc<EngineRegistry>>,
    ApiPath(job_id): ApiPath<String>,
) -> Response {
    // The engine dispatch performs a blocking process-group
    // terminate-with-grace (`terminate_process_to`); run it off the tokio
    // worker threads so a stuck child cannot hold a worker thread (and the
    // whole HTTP surface) hostage.
    let result = engine_run_blocking(
        &config,
        &registry,
        &job_id,
        "interrupt",
        |engine, run| async move { engine.interrupt(&run).await },
    )
    .await;
    match result {
        Ok(()) => {
            let mut output = CommandOutput::new(json!({
                "job_id": job_id,
                "interrupted": true,
            }));
            output.push_out(format!("Job '{job_id}' interrupted."));
            Json(output).into_response()
        }
        Err(err) => crate::engine::errors::to_response(&err),
    }
}

/// `POST /api/v1/jobs/{id}/pause` -- pause/resume a job. `{"paused": true}`
/// pauses (the E4 per-run flag; messages queue), `false` resumes.
pub async fn pause_job(
    State(config): State<AppState>,
    Extension(registry): Extension<Arc<EngineRegistry>>,
    ApiPath(job_id): ApiPath<String>,
    ApiJson(body): ApiJson<PauseBody>,
) -> Response {
    let paused = body.paused;
    let result = engine_run_blocking(
        &config,
        &registry,
        &job_id,
        "pause",
        move |engine, run| async move {
            match body.prompt.trim() {
                prompt if !paused && !prompt.is_empty() => {
                    engine.resume_with_prompt(&run, prompt).await
                }
                _ => engine.pause(&run, paused).await,
            }
        },
    )
    .await;
    match result {
        Ok(()) => {
            let mut output = CommandOutput::new(json!({
                "job_id": job_id,
                "paused": paused,
            }));
            let verb = if paused { "paused" } else { "resumed" };
            output.push_out(format!("Job '{job_id}' {verb}."));
            Json(output).into_response()
        }
        Err(err) => crate::engine::errors::to_response(&err),
    }
}

/// The `message` request body for `POST /api/v1/jobs/{id}/message`. The
/// payload is named `text` by the CLI and by the session message endpoint,
/// and `message` by the operator's worker client; either field is accepted
/// (so the CLI stops silently sending an empty message), `text` wins.
#[derive(Debug, Default, Deserialize)]
pub struct MessageBody {
    #[serde(default)]
    pub text: Option<String>,
    #[serde(default)]
    pub message: Option<String>,
}

impl MessageBody {
    /// The message payload: `text`, then `message`, then empty.
    pub fn payload(&self) -> String {
        self.text
            .clone()
            .or_else(|| self.message.clone())
            .unwrap_or_default()
    }
}

/// `POST /api/v1/jobs/{id}/message` -- deliver a message to a running job.
/// The result reports truthfully where the message landed:
/// `delivery: "live"` (the engine stored it and the running turn carries it
/// into its next step), `delivery: "stored"` (the engine stored it in the
/// conversation; the model sees it as the newest message at the next turn) or
/// `delivery: "queued"` (the engine had no channel; the harness holds it and
/// delivers it at the next resume or retry). `delivered` is true only when the
/// engine itself stored the message -- never before.
pub async fn message_job(
    State(config): State<AppState>,
    Extension(registry): Extension<Arc<EngineRegistry>>,
    ApiPath(job_id): ApiPath<String>,
    ApiJson(body): ApiJson<MessageBody>,
) -> Response {
    let message = body.payload();
    let resolved = tokio::task::spawn_blocking({
        let config = config.clone();
        let registry = Arc::clone(&registry);
        let job_id = job_id.clone();
        let message = message.clone();
        move || message_job_work(&config, &registry, &job_id, &message)
    })
    .await;
    let outcome = match resolved {
        Ok(Ok(outcome)) => outcome,
        Ok(Err(err)) => return crate::engine::errors::to_response(&err),
        Err(e) => {
            return crate::engine::errors::to_response(&EngineError::Internal(format!(
                "job '{job_id}' message task failed: {e}"
            )))
        }
    };
    match outcome {
        MessageOutcome::Resumed => {
            let mut payload = serde_json::Map::new();
            payload.insert("job_id".to_string(), json!(job_id));
            payload.insert("delivered".to_string(), json!(true));
            payload.insert("queued".to_string(), json!(false));
            payload.insert(
                "delivery".to_string(),
                json!(MessageDelivery::Turn.as_str()),
            );
            let mut output = CommandOutput::new(serde_json::Value::Object(payload));
            output.push_out(format!(
                "Message delivered to job '{job_id}'; the interrupted job resumed and the new turn starts with it as the newest user message."
            ));
            Json(output).into_response()
        }
        MessageOutcome::Send(run, engine, is_finished) => {
            let result = engine.send_message(&run, &message).await;
            match result {
                Ok(delivery) => {
                    let mut payload = serde_json::Map::new();
                    payload.insert("job_id".to_string(), json!(job_id));
                    payload.insert("delivered".to_string(), json!(delivery.is_delivered()));
                    payload.insert(
                        "queued".to_string(),
                        json!(delivery == MessageDelivery::Queued),
                    );
                    payload.insert("delivery".to_string(), json!(delivery.as_str()));
                    let mut output = CommandOutput::new(serde_json::Value::Object(payload));
                    match delivery {
                        MessageDelivery::Live => output.push_out(format!(
                            "Message delivered to job '{job_id}'; the running turn sees it at its next step."
                        )),
                        MessageDelivery::Stored => output.push_out(format!(
                            "Message stored in the job '{job_id}' conversation; the model sees it as the newest message at the next turn."
                        )),
                        MessageDelivery::Turn => output.push_out(format!(
                            "Message delivered to job '{job_id}'; the interrupted job resumed with it as the newest user message."
                        )),
                        MessageDelivery::Queued => output.push_out(queued_message_text(&job_id, is_finished)),
                    }
                    Json(output).into_response()
                }
                Err(err) => crate::engine::errors::to_response(&err),
            }
        }
    }
}

fn queued_message_text(job_id: &str, is_finished: bool) -> String {
    if is_finished {
        format!("Message stored for job '{job_id}'; it will be delivered on the next retry.")
    } else {
        format!("Message queued for job '{job_id}'; it will be delivered at the next turn.")
    }
}

/// The blocking work of [`message_job`]: resolve the job, and either hand the
/// run and engine back for the live send, or (for a job whose turn was
/// interrupted) resume the job with the message already.
enum MessageOutcome {
    /// The normal path: the engine's `send_message` still has to run.
    /// The `bool` is true when the job is already finished.
    Send(Box<Run>, Arc<EmulatingEngine>, bool),
    /// An interrupted job was resumed by its message; the response is fixed.
    Resumed,
}

fn message_job_work(
    config: &Config,
    registry: &EngineRegistry,
    job_id: &str,
    message: &str,
) -> Result<MessageOutcome, EngineError> {
    let (run, engine) = resolve_job_run_control(config, registry, job_id, "a2a.send_message")?;

    // A job whose turn was interrupted has a dead engine process, so its
    // `send_message` can only fail or queue. Instead the message resumes the
    // job: it is enqueued like any other queued message, and the retry below
    // drains the queue into the new turn's prompt, so the model sees it as
    // the newest user message. Compaction is forced off: an interrupted
    // job's context must be preserved as-is, never compacted on the resume.
    let meta = resolve_job_meta(config, job_id)?;
    let status = crate::core::job::compute_status(&meta, &config.state_root);
    if status == crate::core::job::JobStatus::Interrupted {
        crate::engine::emulate::queue::enqueue(&run, message)
            .map_err(|e| EngineError::Internal(format!("cannot queue the message: {e}")))?;
        let args = crate::core::args::RetryArgs {
            job_id: job_id.to_string(),
            prompt: None,
            compact_before_retry: Some(crate::core::args::CompactFlag::Off),
            ..Default::default()
        };
        crate::core::commands::retry::run(config, &args).map_err(|e| {
            EngineError::Internal(format!("cannot resume the interrupted job: {e}"))
        })?;
        return Ok(MessageOutcome::Resumed);
    }
    let is_finished = !matches!(
        status,
        crate::core::job::JobStatus::Running
            | crate::core::job::JobStatus::Paused
            | crate::core::job::JobStatus::Interrupted
    );
    Ok(MessageOutcome::Send(Box::new(run), engine, is_finished))
}

/// `POST /api/v1/jobs/{id}/compact` -- compact a job's context (engine-native
/// compaction; every engine compacts natively). The request carries no
/// instructions, so the compact gets the agent's live compaction instructions.
pub async fn compact_job(
    State(config): State<AppState>,
    Extension(registry): Extension<Arc<EngineRegistry>>,
    ApiPath(job_id): ApiPath<String>,
) -> Response {
    let result = engine_run_blocking(&config, &registry, &job_id, "compact", |engine, run| {
        let instructions = crate::core::config::live_compaction()
            .current()
            .instructions;
        async move { engine.compact(&run, instructions.as_deref()).await }
    })
    .await;
    match result {
        Ok(outcome) => {
            let mut output =
                CommandOutput::new(compact_answer(None, Some(job_id.clone()), outcome));
            output.push_out(format!("Job '{job_id}' compacted."));
            Json(output).into_response()
        }
        Err(err) => crate::engine::errors::to_response(&err),
    }
}

/// `POST /api/v1/jobs/{id}/fork` -- fork a job into a new run (emulated
/// worktree copy seeded from the source job's worktree), returning the new
/// run id.
pub async fn fork_job(
    State(config): State<AppState>,
    Extension(registry): Extension<Arc<EngineRegistry>>,
    ApiPath(job_id): ApiPath<String>,
) -> Response {
    let result = engine_run_blocking(
        &config,
        &registry,
        &job_id,
        "fork",
        move |engine, from| async move {
            let placeholder = Run::new(
                format!("{}:pending", from.id),
                from.kind,
                from.workdir.clone(),
            );
            engine
                .fork(&placeholder, &from)
                .await
                .map(|new_id| (from, new_id))
        },
    )
    .await;
    match result {
        Ok((from, new_id)) => {
            let mut output = CommandOutput::new(json!({
                "job_id": job_id,
                "run_id": new_id,
                "forked_from": from.id,
            }));
            output.push_out(format!("Forked job '{job_id}' as run '{new_id}'."));
            Json(output).into_response()
        }
        Err(err) => crate::engine::errors::to_response(&err),
    }
}

/// `POST /api/v1/jobs/{id}/revert` -- revert a job's worktree to its latest
/// engine checkpoint (`{"commit": ""}` unreverts).
pub async fn revert_job(
    State(config): State<AppState>,
    Extension(registry): Extension<Arc<EngineRegistry>>,
    ApiPath(job_id): ApiPath<String>,
    ApiJson(body): ApiJson<RevertBody>,
) -> Response {
    let commit = body.commit.clone();
    let result = engine_run_blocking(&config, &registry, &job_id, "revert", {
        let commit = commit.clone();
        move |engine, run| async move { engine.revert(&run, &commit).await }
    })
    .await;
    match result {
        Ok(()) => {
            let mut output = CommandOutput::new(json!({
                "job_id": job_id,
                "reverted": !commit.is_empty(),
                "commit": commit,
            }));
            let verb = if commit.is_empty() {
                "unreverted"
            } else {
                "reverted"
            };
            output.push_out(format!("Job '{job_id}' {verb}."));
            Json(output).into_response()
        }
        Err(err) => crate::engine::errors::to_response(&err),
    }
}

/// `GET /api/v1/jobs/{id}/todo` -- the job's structured todo list (collected
/// from its event stream by the emulation layer).
pub async fn todo_job(
    State(config): State<AppState>,
    Extension(registry): Extension<Arc<EngineRegistry>>,
    ApiPath(job_id): ApiPath<String>,
) -> Response {
    let config = config.clone();
    let registry = Arc::clone(&registry);
    let job_id_for_task = job_id.clone();
    let result = tokio::task::spawn_blocking(move || {
        match resolve_job_run_control(&config, &registry, &job_id_for_task, "todo") {
            Ok((run, engine)) => Ok(engine.todo_for(&run)),
            Err(err) => Err(err),
        }
    })
    .await;
    let result = match result {
        Ok(result) => result,
        Err(e) => Err(EngineError::Internal(format!(
            "job '{job_id}' todo task failed: {e}"
        ))),
    };
    match result {
        Ok(todos) => {
            let mut output = CommandOutput::new(json!({
                "job_id": job_id,
                "todos": todos,
            }));
            output.push_out(format!("Job '{job_id}' has {} todo item(s).", todos.len()));
            Json(output).into_response()
        }
        Err(err) => crate::engine::errors::to_response(&err),
    }
}

/// `GET /api/v1/jobs/{id}/permissions` -- returns permissions for a job.
/// For an engine whose capability is `Unsupported`, answers 200 with an empty list
/// (`{"permissions": []}`). If the job does not exist, answers 404.
pub async fn permissions_job(
    State(config): State<AppState>,
    Extension(registry): Extension<Arc<EngineRegistry>>,
    ApiPath(job_id): ApiPath<String>,
) -> Response {
    let meta = match JobMetadata::resolve(&config.state_root, &job_id) {
        Ok(m) => m,
        Err(e) => {
            if let Some(err) = e.downcast_ref::<crate::core::error::AgentRunError>() {
                if matches!(err.kind, crate::core::error::ErrorKind::NotFound) {
                    return crate::engine::errors::to_response(&EngineError::NotFound {
                        run: job_id,
                    });
                }
            }
            let msg = e.to_string();
            let clean = match msg.find(" (no job record in ") {
                Some(idx) => &msg[..idx],
                None => msg.as_str(),
            };
            return crate::engine::errors::to_response(&EngineError::Internal(format!(
                "failed to resolve job '{job_id}': {clean}"
            )));
        }
    };
    let engine_id = match meta.engine.as_deref() {
        Some(e) => e.to_string(),
        None => registry.default_for(RunKind::Job).clone(),
    };
    if registry.emulating(&engine_id).is_none() {
        return crate::engine::errors::to_response(&EngineError::UnknownEngine {
            engine: engine_id,
        });
    }
    let mut output = CommandOutput::new(json!({
        "job_id": job_id,
        "permissions": []
    }));
    output.push_out(format!("Job '{job_id}' has 0 permission(s)."));
    Json(output).into_response()
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::auth::AuthManager;
    use crate::core::config::Config;
    use crate::engine::capability::CapabilityTable;
    use crate::engine::run::{RunKind, RunStatus, TodoItem};
    use crate::engine::Engine;
    use crate::server::obs;
    use axum::body::Body;
    use axum::http::{Request, StatusCode};
    use axum::Router;
    use http_body_util::BodyExt;
    use serde_json::Value;
    use tower::ServiceExt;

    /// A minimal test engine with a table the run-control routes can dispatch
    /// against (todos are surfaced by the emulation layer, not the inner
    /// engine).
    struct TestRunEngine {
        id: &'static str,
        table: CapabilityTable,
    }

    #[::async_trait::async_trait]
    impl Engine for TestRunEngine {
        fn id(&self) -> crate::engine::EngineId {
            self.id.to_string()
        }
        async fn start_job(
            &self,
            _spec: crate::engine::JobSpec,
            _ctx: &mut dyn crate::engine::EngineCtx,
        ) -> Result<crate::engine::RunId, EngineError> {
            Ok("run-engine-job".to_string())
        }
        async fn resume_job(&self, _run: &Run, _prompt: &str) -> Result<(), EngineError> {
            Ok(())
        }
        async fn job_status(&self, run: &Run) -> Result<RunStatus, EngineError> {
            Ok(run.status)
        }
        async fn start_session(
            &self,
            _spec: crate::engine::SessionSpec,
            _ctx: &mut dyn crate::engine::EngineCtx,
        ) -> Result<crate::engine::RunId, EngineError> {
            Ok("run-engine-session".to_string())
        }
        async fn send_message(
            &self,
            _run: &Run,
            _text: &str,
        ) -> Result<crate::engine::MessageDelivery, EngineError> {
            Ok(crate::engine::MessageDelivery::Queued)
        }
        async fn stop_session(&self, _run: &Run, _restart: bool) -> Result<(), EngineError> {
            Ok(())
        }
        fn job_command(
            &self,
            job: &crate::core::job::JobMetadata,
            _turn: crate::engine::TurnInput<'_>,
        ) -> Result<crate::engine::LaunchPlan, EngineError> {
            Ok(crate::engine::LaunchPlan {
                program: std::path::PathBuf::from("/bin/true"),
                args: vec![job.job_id.clone()],
                env: Vec::new(),
                stdin: crate::engine::StdinMode::Null,
                pty: false,
            })
        }
        fn session_command(
            &self,
            session: &crate::engine::SessionDef,
            _resume: crate::engine::ResumeMode,
        ) -> Result<crate::engine::LaunchPlan, EngineError> {
            Ok(crate::engine::LaunchPlan {
                program: std::path::PathBuf::from("/bin/true"),
                args: vec![session.name.clone()],
                env: Vec::new(),
                stdin: crate::engine::StdinMode::Null,
                pty: true,
            })
        }
        fn classify_exit(
            &self,
            exit: crate::engine::run::ExitInfo,
            _log_tail: &[u8],
        ) -> crate::core::job::JobStatus {
            match exit.code {
                Some(0) => crate::core::job::JobStatus::Done,
                _ => crate::core::job::JobStatus::Failed,
            }
        }
        fn conversation_id(
            &self,
            job: &crate::core::job::JobMetadata,
        ) -> Option<crate::engine::ContextId> {
            job.conversation_id.clone()
        }
        async fn pause(&self, _run: &Run, _paused: bool) -> Result<(), EngineError> {
            Ok(())
        }
        fn capabilities(&self) -> CapabilityTable {
            self.table.clone()
        }
    }

    /// The observable test app with one registered engine and the extensions
    /// the run-control routes need.
    fn run_control_app(runs: std::sync::Arc<RunRegistry>) -> Router {
        let mut registry = crate::engine::EngineRegistry::new();
        let inner: std::sync::Arc<dyn Engine> = std::sync::Arc::new(TestRunEngine {
            id: "rterm",
            table: CapabilityTable::builder("rterm").native(&["pause"]).build(),
        });
        registry.register(inner);
        run_control_app_with(std::sync::Arc::new(registry), runs)
    }

    fn run_control_app_with(
        registry: std::sync::Arc<crate::engine::EngineRegistry>,
        runs: std::sync::Arc<RunRegistry>,
    ) -> Router {
        obs::add_observability(
            crate::server::router_with_engines_and_runs(
                std::sync::Arc::new(Config::default()),
                std::sync::Arc::new(AuthManager::new()),
                registry,
                runs,
            ),
            crate::server::auth::AuthState::none(),
            std::sync::Arc::new(|| Ok(())),
            std::sync::Arc::new(Vec::new),
        )
    }

    fn test_runs() -> std::sync::Arc<RunRegistry> {
        std::sync::Arc::new(RunRegistry::lazy(
            &crate::core::config::Config::default().state_root,
        ))
    }

    async fn body_json(res: axum::response::Response) -> (StatusCode, Value) {
        let status = res.status();
        let bytes = res.into_body().collect().await.expect("body").to_bytes();
        let value: Value = serde_json::from_slice(&bytes).unwrap_or(Value::Null);
        (status, value)
    }

    fn get(uri: &str) -> Request<Body> {
        Request::builder().uri(uri).body(Body::empty()).unwrap()
    }

    fn post(uri: &str, body: &str) -> Request<Body> {
        Request::builder()
            .method("POST")
            .uri(uri)
            .header("Content-Type", "application/json")
            .body(Body::from(body.to_string()))
            .unwrap()
    }

    fn run(id: &str, kind: RunKind, workdir: &str, engine: &str) -> Run {
        let mut r = Run::new(id, kind, workdir);
        r.engine = engine.to_string();
        r
    }

    #[tokio::test]
    async fn pause_on_native_engine_returns_200() {
        // The engine reports pause native; dispatching through the wrapper must
        // reach the inner engine (which records nothing but answers Ok).
        let runs = test_runs();
        let app = run_control_app(Arc::clone(&runs));
        runs.register(run("p-run", RunKind::Job, "/workspace/proj", "rterm"))
            .unwrap();
        let res = app
            .oneshot(post("/api/v1/runs/p-run/pause", r#"{"paused":true}"#))
            .await
            .unwrap();
        let (status, body) = body_json(res).await;
        assert_eq!(status, StatusCode::OK);
        assert_eq!(body["paused"], true);
        assert_eq!(body["run_id"], "p-run");
    }

    #[tokio::test]
    async fn compact_unsupported_answers_501() {
        // rterm declares no native compact and nothing is emulated -> 501 with
        // the E1 contract body.
        let runs = test_runs();
        let app = run_control_app(Arc::clone(&runs));
        runs.register(run("c-run", RunKind::Job, "/workspace/proj", "rterm"))
            .unwrap();
        let res = app
            .oneshot(post("/api/v1/runs/c-run/compact", "{}"))
            .await
            .unwrap();
        let (status, body) = body_json(res).await;
        assert_eq!(status, StatusCode::NOT_IMPLEMENTED);
        assert_eq!(body["code"], "unsupported");
        assert_eq!(body["engine"], "rterm");
    }

    #[tokio::test]
    async fn todo_returns_recorded_todos() {
        // The emulation's todo list is fed by the event stream; the route
        // surfaces what was recorded. Feed it through the same wrapper the app
        // resolves (the registry's emulating() accessor reaches it).
        let mut registry = crate::engine::EngineRegistry::new();
        let inner: std::sync::Arc<dyn Engine> = std::sync::Arc::new(TestRunEngine {
            id: "tterm",
            table: CapabilityTable::builder("tterm").build(),
        });
        registry.register(inner);
        let registry = std::sync::Arc::new(registry);
        let runs = test_runs();
        let app = run_control_app_with(Arc::clone(&registry), Arc::clone(&runs));

        let run = run("t-run", RunKind::Job, "/workspace/proj", "tterm");
        runs.register(run.clone()).unwrap();
        let wrap = registry.emulating("tterm").expect("registered wrapper");
        wrap.record_todo(
            &run,
            TodoItem {
                content: "do a thing".into(),
                status: None,
            },
        );

        let res = app.oneshot(get("/api/v1/runs/t-run/todo")).await.unwrap();
        let (status, body) = body_json(res).await;
        assert_eq!(status, StatusCode::OK);
        let todos = body["todos"].as_array().cloned().unwrap_or_default();
        assert!(
            todos.iter().any(|t| t["content"] == "do a thing"),
            "todo list missing the recorded item: {body}"
        );
    }

    #[tokio::test]
    async fn unknown_run_answers_404() {
        let runs = test_runs();
        let app = run_control_app(Arc::clone(&runs));
        runs.register(run("exists", RunKind::Job, "/workspace/proj", "rterm"))
            .unwrap();
        let res = app
            .oneshot(post("/api/v1/runs/nope/interrupt", "{}"))
            .await
            .unwrap();
        let (status, body) = body_json(res).await;
        assert_eq!(status, StatusCode::NOT_FOUND);
        assert_eq!(body["code"], "not_found");
    }

    #[tokio::test]
    async fn unknown_job_on_run_control_route_answers_404_not_500() {
        let runs = test_runs();
        let app = run_control_app(runs);
        let res = app
            .oneshot(post("/api/v1/jobs/nope-job/interrupt", "{}"))
            .await
            .unwrap();
        let (status, body) = body_json(res).await;
        assert_eq!(status, StatusCode::NOT_FOUND);
        assert_eq!(body["code"], "not_found");
    }

    #[tokio::test]
    async fn permissions_on_run_answers_200_empty_list() {
        let runs = test_runs();
        let app = run_control_app(Arc::clone(&runs));
        runs.register(run("perm-run", RunKind::Job, "/workspace/proj", "rterm"))
            .unwrap();
        let res = app
            .oneshot(get("/api/v1/runs/perm-run/permissions"))
            .await
            .unwrap();
        let (status, body) = body_json(res).await;
        assert_eq!(status, StatusCode::OK);
        assert_eq!(body["run_id"], "perm-run");
        assert_eq!(body["permissions"], json!([]));
    }

    #[tokio::test]
    async fn permissions_on_unknown_run_answers_404() {
        let runs = test_runs();
        let app = run_control_app(Arc::clone(&runs));
        let res = app
            .oneshot(get("/api/v1/runs/nope/permissions"))
            .await
            .unwrap();
        let (status, body) = body_json(res).await;
        assert_eq!(status, StatusCode::NOT_FOUND);
        assert_eq!(body["code"], "not_found");
    }

    #[test]
    fn queued_message_text_distinguishes_finished_job() {
        let finished = queued_message_text("j-1", true);
        assert!(
            finished.contains("stored") && finished.contains("next retry"),
            "expected finished-job message to mention stored for next retry, got {finished:?}"
        );
        let active = queued_message_text("j-1", false);
        assert!(
            active.contains("queued") && active.contains("next turn"),
            "expected active-job message to mention queued for next turn, got {active:?}"
        );
    }
}
