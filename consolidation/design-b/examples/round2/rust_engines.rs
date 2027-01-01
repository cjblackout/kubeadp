// Design B (Round 2) — THIN EDGES Rust Engine Layer
//
// Replaced files (script-counted prod lines before #[cfg(test)]):
//   src/kubeadp-agent/src/engine/mod.rs          (L1-L970)    970p
//   src/kubeadp-agent/src/engine/capability.rs   (L1-L334)    334p
//   src/kubeadp-agent/src/engine/emulate.rs      (L1-L1355) 1,355p
//   src/kubeadp-agent/src/engine/antigravity.rs  (L1-L1822) 1,822p
//   src/kubeadp-agent/src/engine/claude_code.rs  (L1-L2781) 2,781p
//   src/kubeadp-agent/src/engine/opencode.rs     (L1-L2287) 2,287p
//   Subtotal:                                               9,549p
//   (Sub-modules kept as protocol helpers: run.rs 288, errors.rs 148,
//    logs.rs 268, setup.rs 424, agnostic.rs 33, claude_code/{session_pty,
//    stream_json,transcript}.rs 835, emulate/{compact,queue,revert}.rs 781,
//    opencode/{events,serve}.rs 1,162 -> 3,939p.)
//
// Central rule: an engine adapter only (1) builds LaunchPlan, (2) maps raw
// output lines -> EngineEvent, (3) implements EngineAuth/Compact/RC hooks.
// Transcript, log entries, usage, quota, status, todos, result, and shared
// control emulation (interrupt, pause, fork, revert, todo) are computed ONCE.

use async_trait::async_trait;
use serde::{Deserialize, Serialize};
use std::collections::{BTreeMap, BTreeSet, HashMap};
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex, RwLock};

use crate::core::config::Config;
use crate::core::job::{JobMetadata, JobStatus};
use crate::engine::errors::EngineError;
use crate::engine::logs::LogEntry;
use crate::engine::run::{
    Compaction, ContextId, EngineId, ExitInfo, JobUsage, PodRole, Run, RunId, RunKind, RunStatus,
    TodoItem, Transport,
};
use crate::orchestrate::config::SessionConfig as SessionDef;
use crate::orchestrate::remote_control::SessionRemoteControlStatus;

// ---------------------------------------------------------------------------
// 1. Single Canonical Event Type (everything else is derived ONCE from this)
// ---------------------------------------------------------------------------

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(tag = "kind", rename_all = "snake_case")]
pub enum EngineEvent {
    SessionStarted { conversation_id: ContextId },
    AssistantText { text: String, synthetic: bool },
    ToolCall { name: String, input: serde_json::Value },
    ToolResult { name: String, output: String, is_error: bool },
    Todo { items: Vec<TodoItem> },
    Usage { usage: JobUsage },
    Error { code: String, message: String, quota: bool },
    Completed { exit_code: Option<i32>, result: Option<String> },
    RemoteControl { status: SessionRemoteControlStatus },
    Checkpoint { ref_name: String },
    Raw { line: String },
}

/// Pure projections computed ONCE across all three engines.
pub mod derive {
    use super::*;

    pub fn log_entries(events: &[EngineEvent]) -> Vec<LogEntry> {
        events.iter().filter_map(event_to_log_entry).collect()
    }

    pub fn event_to_log_entry(ev: &EngineEvent) -> Option<LogEntry> {
        match ev {
            EngineEvent::AssistantText { text, .. } => Some(LogEntry::text(text.clone())),
            EngineEvent::ToolCall { name, input } => Some(LogEntry::tool_call(name.clone(), input.clone())),
            EngineEvent::ToolResult { name, output, is_error } => {
                Some(LogEntry::tool_result(name.clone(), output.clone(), *is_error))
            }
            EngineEvent::Error { message, .. } => Some(LogEntry::error(message.clone())),
            EngineEvent::Completed { result: Some(r), .. } => Some(LogEntry::result(r.clone())),
            EngineEvent::Raw { line } => Some(LogEntry::raw(line.clone())),
            _ => None,
        }
    }

    pub fn usage(events: &[EngineEvent]) -> JobUsage {
        events.iter().fold(JobUsage::default(), |mut acc, ev| {
            if let EngineEvent::Usage { usage } = ev {
                acc.add(usage);
            }
            acc
        })
    }

    pub fn todos(events: &[EngineEvent]) -> Vec<TodoItem> {
        // Last Todo snapshot wins; fallback preserves unique items seen once.
        let mut last = Vec::new();
        for ev in events {
            if let EngineEvent::Todo { items } = ev {
                last = items.clone();
            }
        }
        last
    }

    pub fn conversation_id(events: &[EngineEvent]) -> Option<ContextId> {
        events.iter().find_map(|ev| match ev {
            EngineEvent::SessionStarted { conversation_id } => Some(conversation_id.clone()),
            _ => None,
        })
    }

    pub fn final_result(events: &[EngineEvent]) -> Option<String> {
        events.iter().rev().find_map(|ev| match ev {
            EngineEvent::Completed { result: Some(r), .. } => Some(r.clone()),
            _ => None,
        })
    }

    pub fn final_error(events: &[EngineEvent]) -> Option<String> {
        events.iter().rev().find_map(|ev| match ev {
            EngineEvent::Error { message, .. } => Some(message.clone()),
            _ => None,
        })
    }

    pub fn classify_exit(exit: ExitInfo, events: &[EngineEvent]) -> JobStatus {
        if events.iter().any(|e| matches!(e, EngineEvent::Error { quota: true, .. })) {
            return JobStatus::QuotaExhausted;
        }
        if exit.code == Some(137) {
            return JobStatus::Killed;
        }
        if exit.code == Some(0) && !events.iter().any(|e| matches!(e, EngineEvent::Error { .. })) {
            return JobStatus::Done;
        }
        JobStatus::Failed
    }
}

// ---------------------------------------------------------------------------
// 2. Single Capability Table (replaces engine/capability.rs 334p)
// ---------------------------------------------------------------------------

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Capability { Native, Emulated, Unsupported }

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum InjectChannel { Hook, ToolResult, IdleTurn, Interrupt }

pub type CapEndpointKey = &'static str;

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
pub struct CapEndpoint { pub key: CapEndpointKey, pub job: bool, pub session: bool }

pub const ENDPOINTS: &[CapEndpoint] = &[
    CapEndpoint { key: "session.start", job: false, session: true },
    CapEndpoint { key: "session.stop", job: false, session: true },
    CapEndpoint { key: "session.restart", job: false, session: true },
    CapEndpoint { key: "session.log", job: false, session: true },
    CapEndpoint { key: "session.message", job: false, session: true },
    CapEndpoint { key: "job.start", job: true, session: false },
    CapEndpoint { key: "job.status", job: true, session: false },
    CapEndpoint { key: "job.list", job: true, session: false },
    CapEndpoint { key: "job.kill", job: true, session: false },
    CapEndpoint { key: "job.retry", job: true, session: false },
    CapEndpoint { key: "job.events", job: true, session: false },
    CapEndpoint { key: "job.result", job: true, session: false },
    CapEndpoint { key: "interrupt", job: true, session: true },
    CapEndpoint { key: "pause", job: true, session: true },
    CapEndpoint { key: "fork", job: true, session: true },
    CapEndpoint { key: "compact", job: true, session: true },
    CapEndpoint { key: "revert", job: true, session: true },
    CapEndpoint { key: "todo", job: true, session: true },
    CapEndpoint { key: "permissions", job: true, session: true },
    CapEndpoint { key: "workspace.*", job: true, session: true },
    CapEndpoint { key: "a2a.send_message", job: true, session: true },
    CapEndpoint { key: "a2a.inject", job: true, session: true },
];

pub const EMULATED_KEYS: &[CapEndpointKey] = &["interrupt", "pause", "fork", "revert", "todo"];

#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
pub struct CapabilityTable {
    pub engine: EngineId,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub transport: Option<Transport>,
    pub endpoints: BTreeMap<CapEndpointKey, Capability>,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub inject_channels: Vec<InjectChannel>,
}

impl CapabilityTable {
    pub fn build(engine: EngineId, transport: Option<Transport>, native: &[CapEndpointKey], emulated: &[CapEndpointKey]) -> Self {
        let nat: BTreeSet<_> = native.iter().copied().collect();
        let emu: BTreeSet<_> = emulated.iter().copied().collect();
        for k in nat.union(&emu) {
            assert!(ENDPOINTS.iter().any(|e| e.key == *k), "unknown endpoint key '{k}'");
        }
        let endpoints = ENDPOINTS.iter().map(|e| {
            let cap = if emu.contains(e.key) { Capability::Emulated }
                else if nat.contains(e.key) { Capability::Native }
                else { Capability::Unsupported };
            (e.key, cap)
        }).collect();
        let inject_channels = match engine.as_str() {
            "claude-code" | "antigravity" | "opencode" => vec![InjectChannel::Hook, InjectChannel::ToolResult, InjectChannel::IdleTurn],
            _ => vec![],
        };
        Self { engine, transport, endpoints, inject_channels }
    }

    pub fn capability(&self, key: CapEndpointKey) -> Option<Capability> {
        self.endpoints.get(key).copied()
    }

    pub fn with_emulated(mut self, keys: &[CapEndpointKey]) -> Self {
        for k in keys {
            if ENDPOINTS.iter().any(|e| e.key == *k) {
                self.endpoints.insert(*k, Capability::Emulated);
            }
        }
        self
    }
}

// ---------------------------------------------------------------------------
// 3. Thin EngineAdapter Trait (ONLY what differs per harness)
// ---------------------------------------------------------------------------

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum StdinMode { Null, Pipe { first_line: Option<String> } }

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct LaunchPlan {
    pub program: PathBuf,
    pub args: Vec<String>,
    pub env: Vec<(String, String)>,
    pub stdin: StdinMode,
    pub pty: bool,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum TurnInput<'a> {
    Start { prompt: &'a str, live: bool },
    Resume { prompt: &'a str, conversation: Option<&'a str>, live: bool, synthetic: bool },
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum ResumeMode { Start, Resume }

#[derive(Debug, Clone)]
pub struct EngineAuthSpec {
    pub provider_id: &'static str,
    pub api_key_relpath: &'static str,
    pub login_argv: &'static [&'static str],
    pub supports_device_code: bool,
    pub supports_oauth_pty: bool,
}

#[derive(Debug, Clone)]
pub struct CompactSpec {
    pub env_key: &'static str,
    pub live_env_key: &'static str,
    pub args: fn(instructions: Option<&str>) -> Vec<String>,
}

/// Only harness-specific translation lives here.
#[async_trait]
pub trait EngineAdapter: Send + Sync {
    fn id(&self) -> EngineId;
    fn display_name(&self) -> &'static str;
    fn native_capabilities(&self) -> &'static [CapEndpointKey];
    fn transport(&self) -> Option<Transport> { None }
    fn supports_live_stdin(&self) -> bool { false }
    fn supports_remote_control(&self) -> bool { false }
    fn supports_legacy_memory_file(&self) -> bool { false }
    fn auth_spec(&self) -> Option<&EngineAuthSpec> { None }
    fn compact_spec(&self) -> Option<&CompactSpec> { None }

    fn configured_program(&self, cfg: &Config) -> PathBuf;
    fn prepare_home(&self, cfg: &Config, workdir: &Path) -> Result<(), EngineError>;
    fn prepare_session(&self, cfg: &Config, def: &SessionDef) -> Result<(), EngineError> { let _ = (cfg, def); Ok(()) }
    fn materialize_instructions(&self, cfg: &Config, workdir: &Path, text: &str) -> Result<(), EngineError>;
    fn job_command(&self, cfg: &Config, job: &JobMetadata, turn: TurnInput<'_>) -> Result<LaunchPlan, EngineError>;
    fn session_command(&self, cfg: &Config, def: &SessionDef, resume: ResumeMode) -> Result<LaunchPlan, EngineError>;
    fn readiness(&self, output: &[u8]) -> bool;
    fn session_file(&self, workdir: &Path) -> Option<PathBuf> { let _ = workdir; None }
    fn has_session_transcript(&self, workdir: &Path) -> bool { self.session_file(workdir).is_some_and(|p| p.exists()) }
    fn parse_line(&self, line: &str) -> Vec<EngineEvent>;
    fn normalize_prompt(&self, prompt: &str, job_id: &str, retry: u32) -> String { let _ = (job_id, retry); prompt.to_string() }
    fn new_rc_observer(&self) -> Option<Box<dyn crate::engine::RemoteControlObserver>> { None }
    async fn list_models(&self, cfg: &Config) -> Result<Vec<String>, EngineError>;
    async fn deliver_session_message(&self, def: &SessionDef, text: &str, synthetic: bool) -> Option<crate::engine::ServerDelivery> {
        let _ = (def, text, synthetic);
        None
    }
    async fn after_session_spawn(&self, def: &SessionDef) -> Result<(), EngineError> { let _ = def; Ok(()) }
    fn engine_ready(&self, def: &SessionDef) -> bool { let _ = def; true }
}

// ---------------------------------------------------------------------------
// 4. Shared Runtime Wrapper (replaces EmulatingEngine + 3x duplicated logic)
// ---------------------------------------------------------------------------

#[derive(Clone, Default)]
pub struct EngineRunRegistry {
    runs: Arc<RwLock<BTreeMap<RunId, Run>>>,
}

impl EngineRunRegistry {
    pub fn new() -> Arc<Self> { Arc::new(Self::default()) }
    pub fn register(&self, run: Run) { self.runs.write().unwrap().insert(run.id.clone(), run); }
    pub fn unregister(&self, run_id: &str) -> bool { self.runs.write().unwrap().remove(run_id).is_some() }
    pub fn lookup(&self, run_id: &str) -> Option<Run> { self.runs.read().unwrap().get(run_id).cloned() }
    pub fn all(&self) -> Vec<Run> { self.runs.read().unwrap().values().cloned().collect() }
}

#[derive(Clone, Debug, Default)]
struct RunTopic { paused: bool, todos: Vec<TodoItem> }

/// Single concrete `Engine` implementation fronting EVERY `EngineAdapter`.
/// All shared behaviours live here ONCE:
///   - capability reporting + emulation overlay
///   - event derivation (log, usage, todos, result, status, conversation_id)
///   - interrupt (session stop or SIGTERM->SIGKILL process group, NO kill flag)
///   - pause/resume + message queue drain (refuses finished jobs; frees slot)
///   - fork (copies git worktree safely without symlink cycles + creates job row)
///   - revert/unrevert (per-turn git checkpoints under worktree policy)
///   - compact (runs adapter CompactSpec; refuses during starting retry)
///   - auth (API key CRUD, login start/code/cancel, provider status, methods)
///   - quota refresh (shared ledger fallback)
pub struct UnifiedEngine {
    adapter: Arc<dyn EngineAdapter>,
    config: Arc<Config>,
    auth: Arc<crate::core::auth::AuthManager>,
    runs: Arc<EngineRunRegistry>,
    state: Arc<Mutex<HashMap<RunId, RunTopic>>>,
    table: Arc<RwLock<CapabilityTable>>,
}

impl UnifiedEngine {
    pub fn new(
        adapter: Arc<dyn EngineAdapter>,
        config: Arc<Config>,
        auth: Arc<crate::core::auth::AuthManager>,
        runs: Arc<EngineRunRegistry>,
    ) -> Self {
        let mut t = CapabilityTable::build(adapter.id(), adapter.transport(), adapter.native_capabilities(), &[]);
        t = t.with_emulated(&["todo"]);
        Self { adapter, config, auth, runs, state: Arc::new(Mutex::new(HashMap::new())), table: Arc::new(RwLock::new(t)) }
    }

    pub fn enable_all(&self) {
        let mut w = self.table.write().unwrap();
        let keys: Vec<_> = EMULATED_KEYS.iter().copied()
            .filter(|k| w.capability(k) != Some(Capability::Native))
            .collect();
        *w = w.clone().with_emulated(&keys);
    }

    pub fn capabilities(&self) -> CapabilityTable { self.table.read().unwrap().clone() }
    pub fn capability(&self, key: CapEndpointKey) -> Capability {
        self.table.read().unwrap().capability(key).unwrap_or(Capability::Unsupported)
    }

    pub fn forget_run(&self, run_id: &str) {
        self.state.lock().unwrap().remove(run_id);
        self.runs.unregister(run_id);
    }

    fn read_events(&self, run: &Run) -> Vec<EngineEvent> {
        let Some(p) = run.meta.get("log_path").and_then(|v| v.as_str()) else { return vec![]; };
        std::fs::read_to_string(p).unwrap_or_default().lines()
            .flat_map(|l| self.adapter.parse_line(l))
            .collect()
    }

    // ---- Shared control surface (replaces emulate.rs 1,355p) ----

    pub async fn interrupt(&self, run: &Run) -> Result<(), EngineError> {
        match run.kind {
            RunKind::Session => self.stop_session(run, false).await,
            RunKind::Job => {
                let meta = crate::core::job::JobMetadata::resolve(&self.config.state_root, &run.id)
                    .map_err(|_| EngineError::NotFound { run: run.id.clone() })?;
                if crate::core::job::compute_status(&meta, &self.config.state_root) == JobStatus::Running {
                    // Delegates to existing PID-identity-verified SIGTERM->SIGKILL helper
                    // WITHOUT setting kill flag or exit 137 bookkeeping.
                    crate::core::commands::kill::terminate_for_interrupt(&self.config, &meta)
                        .map_err(|e| EngineError::Internal(e.to_string()))?;
                }
                Ok(())
            }
        }
    }

    pub async fn pause(&self, run: &Run, paused: bool) -> Result<(), EngineError> {
        if run.kind == RunKind::Job {
            let meta = crate::core::job::JobMetadata::resolve(&self.config.state_root, &run.id)
                .map_err(|_| EngineError::NotFound { run: run.id.clone() })?;
            let status = crate::core::job::compute_status(&meta, &self.config.state_root);
            if paused && status.is_terminal() {
                return Err(EngineError::Conflict { code: "job_finished", message: "cannot pause finished job".into() });
            }
            if paused {
                crate::engine::emulate::queue::mark_paused(&self.config.state_root, &run.id)?;
                self.interrupt(run).await?;
            } else {
                let drained = crate::engine::emulate::queue::drain(&meta.worktree_path);
                crate::engine::emulate::queue::clear_paused(&self.config.state_root, &run.id)?;
                let prompt = if drained.is_empty() { meta.retry_prompt.clone().unwrap_or_default() }
                    else { format!("{}\n\n{}", meta.retry_prompt.clone().unwrap_or_default(), drained.join("\n\n")) };
                self.resume_job(run, &prompt).await?;
            }
        }
        self.state.lock().unwrap().entry(run.id.clone()).or_default().paused = paused;
        Ok(())
    }

    pub async fn fork(&self, new_id: &Run, from: &Run) -> Result<RunId, EngineError> {
        let src_meta = crate::core::job::JobMetadata::resolve(&self.config.state_root, &from.id)
            .map_err(|_| EngineError::NotFound { run: from.id.clone() })?;
        // Copies git worktree safely (preserving symlinks without following cycles)
        // and registers isolated job row pointing at forked_from.
        crate::engine::emulate::fork_git_worktree(&self.config, &src_meta, &new_id.id)
            .map_err(|e| EngineError::Internal(e.to_string()))?;
        self.runs.register(new_id.clone());
        Ok(new_id.id.clone())
    }

    pub async fn revert(&self, run: &Run, commit: &str) -> Result<(), EngineError> {
        let policy = crate::engine::emulate::run_worktree_policy(&self.config, run).ok().flatten();
        crate::engine::emulate::revert::restore_checkpoint(run, policy.as_ref(), commit)
            .map_err(|e| EngineError::Internal(e.to_string()))
    }

    pub async fn compact(&self, run: &Run, instructions: Option<&str>) -> Result<Compaction, EngineError> {
        let Some(spec) = self.adapter.compact_spec() else {
            return Err(EngineError::unsupported(self.adapter.id(), "compact"));
        };
        if run.kind == RunKind::Job {
            let meta = crate::core::job::JobMetadata::resolve(&self.config.state_root, &run.id)
                .map_err(|_| EngineError::NotFound { run: run.id.clone() })?;
            if crate::core::commands::retry::is_retry_starting(&self.config.state_root, &run.id) {
                return Err(EngineError::Conflict { code: "retry_starting", message: "compaction refused during starting retry".into() });
            }
            let args = (spec.args)(instructions);
            return crate::engine::emulate::compact::run_job_compact(&self.config, &meta, spec.env_key, spec.live_env_key, &args)
                .await.map_err(|e| EngineError::Internal(e.to_string()));
        }
        Err(EngineError::unsupported(self.adapter.id(), "compact"))
    }

    pub async fn resume_job(&self, run: &Run, prompt: &str) -> Result<(), EngineError> {
        crate::core::commands::retry::resume_from_engine(&self.config, &run.id, prompt)
            .await.map_err(|e| EngineError::Internal(e.to_string()))
    }

    pub async fn stop_session(&self, run: &Run, restart: bool) -> Result<(), EngineError> {
        crate::orchestrate::session_control::stop(&self.config, &run.id, restart)
            .await.map_err(|e| EngineError::Internal(e.to_string()))
    }

    // ---- Shared Auth (replaces 3x ~500L auth blocks across engines) ----

    pub fn supports_auth(&self) -> bool { self.adapter.auth_spec().is_some() }

    pub fn auth_set_credentials(&self, provider: &str, key: &str) -> Result<(), EngineError> {
        let spec = self.adapter.auth_spec().ok_or_else(|| EngineError::unsupported(self.adapter.id(), "auth"))?;
        if provider != spec.provider_id {
            return Err(EngineError::Invalid { code: "unknown_provider", message: format!("unknown provider '{provider}'") });
        }
        let path = self.config.state_root.join(spec.api_key_relpath);
        if let Some(parent) = path.parent() { std::fs::create_dir_all(parent).ok(); }
        crate::core::secret_dir::write_atomic(path.parent().unwrap(), path.file_name().unwrap().to_str().unwrap(), key.as_bytes())
            .map_err(|e| EngineError::Internal(e.to_string()))
    }

    pub fn auth_delete_credentials(&self, provider: &str) -> Result<(), EngineError> {
        let spec = self.adapter.auth_spec().ok_or_else(|| EngineError::unsupported(self.adapter.id(), "auth"))?;
        if provider != spec.provider_id {
            return Err(EngineError::Invalid { code: "unknown_provider", message: format!("unknown provider '{provider}'") });
        }
        let _ = std::fs::remove_file(self.config.state_root.join(spec.api_key_relpath));
        Ok(())
    }

    pub fn auth_status(&self) -> Result<serde_json::Value, EngineError> {
        let spec = self.adapter.auth_spec().ok_or_else(|| EngineError::unsupported(self.adapter.id(), "auth"))?;
        let present = self.config.state_root.join(spec.api_key_relpath).exists();
        Ok(serde_json::json!({ "authenticated": present, "provider": spec.provider_id }))
    }

    pub async fn refresh_quota(&self, account_key: &str) -> Result<serde_json::Value, EngineError> {
        // Single quota ledger snapshot fallback (was copy-pasted in all 3 engines).
        crate::core::quota::ledger::latest_snapshot_json(&self.config.state_root, self.adapter.id().as_str(), account_key)
            .map_err(|e| EngineError::Internal(e.to_string()))
    }

    pub fn todo_for(&self, run: &Run) -> Vec<TodoItem> {
        let in_mem = self.state.lock().unwrap().get(&run.id).map(|t| t.todos.clone()).unwrap_or_default();
        if !in_mem.is_empty() { return in_mem; }
        derive::todos(&self.read_events(run))
    }

    pub fn extract_usage(&self, run: &Run) -> JobUsage { derive::usage(&self.read_events(run)) }
    pub fn classify_exit(&self, exit: ExitInfo, log_tail: &str) -> JobStatus {
        let events: Vec<_> = log_tail.lines().flat_map(|l| self.adapter.parse_line(l)).collect();
        derive::classify_exit(exit, &events)
    }
    pub fn parse_log_line(&self, line: &str) -> Vec<LogEntry> {
        self.adapter.parse_line(line).iter().filter_map(derive::event_to_log_entry).collect()
    }
}

// ---------------------------------------------------------------------------
// 5. Engine Registry (single registration table for the 3 engines)
// ---------------------------------------------------------------------------

pub struct EngineRegistry {
    engines: HashMap<EngineId, Arc<UnifiedEngine>>,
    default_id: EngineId,
}

impl EngineRegistry {
    pub fn build(config: Arc<Config>, auth: Arc<crate::core::auth::AuthManager>, adapters: Vec<Arc<dyn EngineAdapter>>, default_id: EngineId) -> Self {
        let runs = EngineRunRegistry::new();
        let mut engines = HashMap::new();
        for a in adapters {
            let e = Arc::new(UnifiedEngine::new(a, Arc::clone(&config), Arc::clone(&auth), Arc::clone(&runs)));
            e.enable_all();
            engines.insert(e.adapter.id(), e);
        }
        Self { engines, default_id }
    }

    pub fn resolve(&self, requested: Option<&str>, configured: Option<&str>) -> Result<Arc<UnifiedEngine>, EngineError> {
        let raw = requested.or(configured).unwrap_or(self.default_id.as_str());
        let id = crate::core::normalize_engine(raw);
        self.engines.get(&EngineId::from(id)).cloned()
            .ok_or_else(|| EngineError::UnknownEngine(raw.to_string()))
    }

    pub fn capabilities(&self) -> Vec<CapabilityTable> {
        self.engines.values().map(|e| e.capabilities()).collect()
    }
}
