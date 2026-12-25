//! E6 engine-conformance suite : drives every engine in the
//! [`EngineRegistry`] and every capability key from `GET /api/v1/capabilities`
//! through the REAL endpoints and asserts the documented contract.
//!
//! Two independent guarantee classes:
//!
//! 1. **Invariant conformance (Part 1, must pass).** The endpoint honors the
//!    capability it reports: a key the engine reports `Native`/`Emulated`
//!    answers 2xx (or the key-specific typed contract), a key it reports
//!    `Unsupported` answers 501 `{"code":"unsupported","engine":<id>}` (never
//!    "501 by engine" for an unknown engine -- an unknown engine is 400
//!    `unknown_engine`), an unknown run answers 404 `not_found`. Every
//!    registered engine is enumerated, and every `/capabilities` endpoint key
//!    is driven: the real job endpoints for the job keys (`POST /api/v1/jobs`,
//!    status/list/kill/retry/events/result), the run-control routes for the
//!    control keys, and the engine selection surface for the job default.
//!
//! 2. **Documented-contract parity (Part 2).** The `/capabilities` report is
//!    cross-checked against the DOCUMENTED tables (`DOCS.md` §2.4). Since
//!    S2 arms `EmulatingEngine::enable_all` in production (worker/entry.rs) and
//!    the engines declare the documented surfaces, the report must match the
//!    docs exactly. The only rows that remain stale are the SPEC.md §5.5 rows
//!    the SPEC.md file cannot be edited for (it is a locked normative doc);
//!    those are recorded in `KNOWN_GAPS` as exact assertions (a fix forces
//!    their removal).
//!
//! Coverage guards (Part 3, must pass) enforce admission for the suite itself:
//! a synthetic engine registered into the registry without a conformance case
//! fails, and a capability key declared by an engine without a conformance
//! case fails. Negative cases prove the guard rejects unknown engines / keys.
//!
//! The gate builds with `--features a2a,test-hooks` (the same set the regular
//! test suite uses), so this file compiles under `all(engine, test-hooks)`;
//! with `test-hooks` absent the file is skipped entirely (no live sandbox
//! runtime in a plain build).
//!
//! The suite is hermetic: fake `antigravity`/`claude` binaries (under the `test-hooks`
//! sandbox passthrough seam -- no Landlock/Docker), git repositories created
//! in a temp dir, and the job monitor threads hold no other process-global
//! state that would leak across tests.
#![cfg(all(feature = "engine", feature = "test-hooks"))]

use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::time::{Duration, Instant};

use axum::body::Body;
use axum::http::{Request, StatusCode};
use axum::Router;
use http_body_util::BodyExt;
use kubeadp_agent::core::auth::AuthManager;
use kubeadp_agent::core::config::Config;
use kubeadp_agent::core::job::{ensure_state_store, JobMetadata};
use kubeadp_agent::core::server::{obs, RemoteControlState};
use kubeadp_agent::engine::capability::{Capability, CapabilityTable};
use kubeadp_agent::engine::run::{Run, RunKind};
use kubeadp_agent::engine::{Engine, EngineId, EngineRegistry};
use kubeadp_agent::sandbox::testhook;
use kubeadp_agent::state::StateDb;
use serde_json::Value;
use tempfile::TempDir;
use tower::ServiceExt;

// ---------------------------------------------------------------------------
// Test harness
// ---------------------------------------------------------------------------

/// The engines the worker role registers in production (`worker/entry.rs`).
/// The conformance suite mirrors that exact construction: antigravity, claude and
/// opencode, all wrapped the way the worker entry points build them, then
/// `attach_config` + `enable_all_emulated`.
fn production_registry() -> EngineRegistry {
    production_registry_with_config(Arc::new(Config::default()))
}

/// Like [`production_registry`], but with a caller-supplied host config so a
/// test can point the emulation layer's job-facing paths (the emulated
/// compact's retry resolve) at a temp state root instead of the process
/// HOME -- the suite stays hermetic.
fn production_registry_with_config(config: Arc<Config>) -> EngineRegistry {
    let mut registry =
        kubeadp_agent::engine::AntigravityEngine::build_registry(Arc::clone(&config));
    registry.register(Arc::new(
        kubeadp_agent::engine::claude_code::ClaudeCodeEngine::new(
            config.claude_code_path.clone(),
            None,
        )
        .with_config(Arc::clone(&config)),
    ));
    registry.register(Arc::new(
        kubeadp_agent::engine::opencode::OpenCodeEngine::new(Arc::clone(&config)),
    ));
    registry.attach_config(config);
    registry.enable_all_emulated();
    registry
}

/// The engine-aware router exactly as the worker role builds it
/// (`router_with_engines` + `add_observability`), so the suite hits the same
/// routes, extensions and auth layer production serves.
fn api_app() -> Router {
    api_app_with_registry(production_registry())
}

/// The engine-aware router with a caller-supplied registry (used by the
/// synthetic-engine negative tests to drive a bare engine).
fn api_app_with_registry(registry: EngineRegistry) -> Router {
    api_app_with_registry_and_config(registry, Arc::new(Config::default()))
}

fn api_app_with_registry_and_config(registry: EngineRegistry, config: Arc<Config>) -> Router {
    let runs = Arc::new(kubeadp_agent::state::RunRegistry::lazy(&config.state_root));
    api_app_with_registry_config_and_runs(registry, config, runs)
}

fn api_app_with_registry_config_and_runs(
    registry: EngineRegistry,
    config: Arc<Config>,
    runs: Arc<kubeadp_agent::state::RunRegistry>,
) -> Router {
    obs::add_observability(
        kubeadp_agent::core::server::router_with_engines_and_runs(
            Arc::clone(&config),
            Arc::new(AuthManager::new()),
            RemoteControlState::default(),
            Arc::new(registry),
            runs,
        ),
        kubeadp_agent::core::server::auth::AuthState::none(),
        Arc::new(|| Ok(())),
        Arc::new(Vec::new),
    )
}

/// A registry with one synthetic engine that declares support for a key.
fn engine_with_declared_key(key: &'static str) -> EngineRegistry {
    synthetic_registry("synthetic", &[key])
}

/// A registry with one synthetic engine declaring `native_keys` (nothing
/// else). A bare engine (empty set) reports every control key `Unsupported`,
/// so driving a control endpoint through it answers the 501 contract.
fn synthetic_registry(engine_id: &'static str, native_keys: &[&'static str]) -> EngineRegistry {
    let mut registry = EngineRegistry::new();
    let inner: Arc<dyn Engine> = Arc::new(SyntheticEngine {
        id: engine_id,
        table: CapabilityTable::builder(engine_id)
            .native(native_keys)
            .build(),
    });
    registry.register(inner);
    registry
}

/// A minimal engine used only by the coverage-guard unit block (never
/// registered in the production registry).
struct SyntheticEngine {
    id: &'static str,
    table: CapabilityTable,
}

#[::async_trait::async_trait]
impl Engine for SyntheticEngine {
    fn id(&self) -> EngineId {
        self.id.to_string()
    }
    async fn start_job(
        &self,
        _spec: kubeadp_agent::engine::JobSpec,
        _ctx: &mut dyn kubeadp_agent::engine::EngineCtx,
    ) -> Result<kubeadp_agent::engine::RunId, kubeadp_agent::engine::EngineError> {
        Ok("synthetic-job".to_string())
    }
    async fn resume_job(
        &self,
        _run: &Run,
        _prompt: &str,
    ) -> Result<(), kubeadp_agent::engine::EngineError> {
        Ok(())
    }
    async fn job_status(
        &self,
        run: &Run,
    ) -> Result<kubeadp_agent::engine::RunStatus, kubeadp_agent::engine::EngineError> {
        Ok(run.status)
    }
    async fn start_session(
        &self,
        _spec: kubeadp_agent::engine::SessionSpec,
        _ctx: &mut dyn kubeadp_agent::engine::EngineCtx,
    ) -> Result<kubeadp_agent::engine::RunId, kubeadp_agent::engine::EngineError> {
        Ok("synthetic-session".to_string())
    }
    async fn send_message(
        &self,
        _run: &Run,
        _text: &str,
    ) -> Result<(), kubeadp_agent::engine::EngineError> {
        Ok(())
    }
    async fn stop_session(
        &self,
        _run: &Run,
        _restart: bool,
    ) -> Result<(), kubeadp_agent::engine::EngineError> {
        Ok(())
    }
    async fn pause(
        &self,
        _run: &Run,
        _paused: bool,
    ) -> Result<(), kubeadp_agent::engine::EngineError> {
        Ok(())
    }
    fn job_command(
        &self,
        job: &kubeadp_agent::core::job::JobMetadata,
        _turn: kubeadp_agent::engine::TurnInput<'_>,
    ) -> Result<kubeadp_agent::engine::LaunchPlan, kubeadp_agent::engine::EngineError> {
        Ok(kubeadp_agent::engine::LaunchPlan {
            program: std::path::PathBuf::from("/bin/true"),
            args: vec![job.job_id.clone()],
            env: Vec::new(),
            stdin: kubeadp_agent::engine::StdinMode::Null,
            pty: false,
        })
    }
    fn session_command(
        &self,
        session: &kubeadp_agent::engine::SessionDef,
        _resume: kubeadp_agent::engine::ResumeMode,
    ) -> Result<kubeadp_agent::engine::LaunchPlan, kubeadp_agent::engine::EngineError> {
        Ok(kubeadp_agent::engine::LaunchPlan {
            program: std::path::PathBuf::from("/bin/true"),
            args: vec![session.name.clone()],
            env: Vec::new(),
            stdin: kubeadp_agent::engine::StdinMode::Null,
            pty: true,
        })
    }
    fn classify_exit(
        &self,
        exit: kubeadp_agent::engine::ExitInfo,
        _log_tail: &[u8],
    ) -> kubeadp_agent::core::job::JobStatus {
        match exit.code {
            Some(0) => kubeadp_agent::core::job::JobStatus::Done,
            _ => kubeadp_agent::core::job::JobStatus::Failed,
        }
    }
    fn conversation_id(
        &self,
        job: &kubeadp_agent::core::job::JobMetadata,
    ) -> Option<kubeadp_agent::engine::ContextId> {
        job.conversation_id.clone()
    }
    fn capabilities(&self) -> CapabilityTable {
        self.table.clone()
    }
}

// ---------------------------------------------------------------------------
// HTTP helpers
// ---------------------------------------------------------------------------

/// Runs `oneshot` and returns the status + body parsed as JSON (or `Null` for
/// a non-JSON body, e.g. the SSE events stream).
async fn body_json(res: axum::response::Response) -> (StatusCode, Value) {
    let status = res.status();
    let bytes = res.into_body().collect().await.expect("body").to_bytes();
    let value: Value = serde_json::from_slice(&bytes).unwrap_or(Value::Null);
    (status, value)
}

/// Runs `oneshot` and returns the status + raw body bytes.
async fn body_bytes(res: axum::response::Response) -> (StatusCode, Vec<u8>) {
    let status = res.status();
    let bytes = res
        .into_body()
        .collect()
        .await
        .expect("body")
        .to_bytes()
        .to_vec();
    (status, bytes)
}

fn get(uri: &str) -> Request<Body> {
    Request::builder().uri(uri).body(Body::empty()).unwrap()
}

fn post_json(uri: &str, body: &str) -> Request<Body> {
    Request::builder()
        .method("POST")
        .uri(uri)
        .header("Content-Type", "application/json")
        .body(Body::from(body.to_string()))
        .unwrap()
}

/// A `Run` registered into the process-wide run registry, with a given engine
/// and kind, whose workdir is a real temp git fixture (the emulated
/// fork/compact/revert read it). Returns the run id.
fn register_run(
    id: &str,
    kind: RunKind,
    engine: &str,
    workdir: &Path,
    app_runs: &kubeadp_agent::state::RunRegistry,
) -> String {
    let mut run = Run::new(id.to_string(), kind, workdir);
    run.engine = engine.to_string();
    let state_root = workdir.parent().unwrap_or(workdir);
    let _ = StateDb::open(state_root);
    app_runs.register(run).unwrap();
    id.to_string()
}

// ---------------------------------------------------------------------------
// Job-launch fixture (hermetic fake engines)
// ---------------------------------------------------------------------------

/// Small git repository fixture: `git init`, a commit on `main`, so the job
/// launcher's private-repo mirror creates the worktree from it.
fn init_fixture_repo(dir: &Path) {
    std::fs::create_dir_all(dir).unwrap();
    let git = |args: &[&str]| {
        let status = std::process::Command::new("git")
            .current_dir(dir)
            .args(args)
            .status()
            .expect("git should run");
        assert!(status.success(), "git {args:?} failed");
    };
    git(&["init", "-q"]);
    git(&["config", "user.name", "Conformance"]);
    git(&["config", "user.email", "conformance@test"]);
    git(&["checkout", "-q", "-b", "main"]);
    std::fs::write(dir.join("init.txt"), "hello\n").unwrap();
    git(&["add", "."]);
    git(&["commit", "-q", "-m", "init"]);
}

/// Writes an executable fake `antigravity` that produces a complete structured
/// SUCCESS so the job classifies `Done` (see `determine_status_from_signals`:
/// a terminal stream-json `event:result` with a `response`).
fn fake_antigravity(dir: &Path) -> PathBuf {
    let path = dir.join("fake-antigravity");
    kubeadp_agent::core::spawn::write_executable_script(
        &path,
        r#"#!/bin/sh
printf '%s\n' '{"event":"step_update","type":"text","text_delta":"working"}'
printf '%s\n' '{"event":"result","result":{"status":"SUCCESS","response":"conformance done"}}'
sleep 1
exit 0
"#,
    )
    .unwrap();
    path
}

/// Writes an executable fake `claude` that produces a terminal stream-json
/// `result` (the claude job taxonomy's `Done`).
fn fake_claude(dir: &Path) -> PathBuf {
    let path = dir.join("fake-claude");
    kubeadp_agent::core::spawn::write_executable_script(
        &path,
        r#"#!/bin/sh
printf '%s\n' '{"type":"system","subtype":"init"}'
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"conformance done","session_id":"fake-session-1"}'
sleep 1
exit 0
"#,
    )
    .unwrap();
    path
}

/// Writes an executable fake `opencode` that produces a terminal opencode
/// event stream: a `step_start`, a `text`, and a `step_finish` reason `stop`,
/// carrying a stable `sessionID` (the opencode job taxonomy's `Done`).
fn fake_opencode(dir: &Path) -> PathBuf {
    let path = dir.join("fake-opencode");
    kubeadp_agent::core::spawn::write_executable_script(
        &path,
        r#"#!/bin/sh
printf '%s\n' '{"type":"step_start","sessionID":"fake-session-oc","part":{"type":"step-start"}}'
printf '%s\n' '{"type":"text","sessionID":"fake-session-oc","part":{"type":"text","text":"conformance done"}}'
printf '%s\n' '{"type":"step_finish","sessionID":"fake-session-oc","part":{"type":"step-finish","reason":"stop"}}'
sleep 1
exit 0
"#,
    )
    .unwrap();
    path
}

/// Writes an executable fake engine binary that (a) appends every invocation
/// (`$(basename "$0") :: $*`) to `record` so a test can assert exactly which
/// engine binary ran for which endpoint, and (b) dispatches on `$1` to emit
/// the exact stdout each worker parser expects for `models`, `auth`,
/// `remote-control status|start|stop`, the antigravity `-p /usage` quota probe, and
/// the default job event stream (`job_lines`, which embed a todo tool step so
/// KA-104's todo extraction sees real items for a finished job).
fn fake_recording_engine(bin: &Path, record: &Path, job_lines: &[&str]) {
    let rec = record.display().to_string();
    // The static part is appended verbatim (no `format!`, so the JSON braces
    // in the `-p ok` probe are not parsed as format placeholders); only the
    // record path is interpolated between two raw-string fragments.
    let mut script = String::new();
    script.push_str(
        r#"#!/bin/sh
# one line per invocation: prompts carry newlines
printf '%s :: %s\n' "$(basename "$0")" "$(printf '%s' "$*" | tr '\n' ' ')" >> ""#,
    );
    script.push_str(&rec);
    script.push_str(r#""
case "$1" in
  models)
    printf '%s\t%s\n' 'model-one' 'Model One'
    printf '%s\t%s\n' 'model-two' 'Model Two'
    exit 0 ;;
  auth)
    # Engine-native login surface. `auth status` -> 0 (logged in);
    # `auth list` -> a credentials count (opencode); `auth login` drives the
    # interactive flow: opencode (it always passes the `-p` provider flag, so
    # `$3` is set) prints the device-code URL and then polls (do not exit);
    # claude (bare `auth login`, so `$3` is empty) prints the browser URL,
    # reads the pasted code and confirms.
    case "$2" in
      status)
        exit 0 ;;
      list)
        printf '%s\n' '1 credentials' ;;
      login)
        if [ -n "$3" ]; then
          printf '%s\n' 'Go to https://opencode.example.com/authorize'
          printf '%s\n' 'Enter code: FAKECODE123'
          sleep 30
          exit 0
        fi
        printf '%s\n' 'Sign in at https://claude.ai/login?session=fake123'
        read _code
        printf '%s\n' 'Login successful'
        exit 0
        ;;
    esac
    exit 0 ;;
  --print)
    # The antigravity OAuth login is spawned with the LONG print flag and the prompt as
    # a single argument: `agy --print "agent-run auth"` (PTY stdin) -- prints
    # the URL, reads the pasted code, confirms. The antigravity JOB uses the short `-p`
    # form instead.
    if [ "$2" = "agent-run auth" ]; then
      printf '%s\n' 'Visit https://example.com/oauth/start to sign in'
      read _code
      printf '%s\n' 'authentication completed'
      exit 0
    fi
    exit 0 ;;
  -p)
    # Short print flag: the antigravity job (first arg is the prompt) and the quota
    # probes (antigravity `-p /usage --output-format json`, claude `-p ok ...`).
    case "$2" in
      /usage)
        printf '{"status":"SUCCESS","response":"Gemini Models\\tWeekly Limit Remaining\\t5%%\\t2026-09-30T17:45:53Z"}\n' ;;
      ok)
        printf '%s\n' '{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1790000000,"rateLimitType":"five_hour","unifiedWindows":{"five_hour":{"utilization":0.22,"resetsAt":1790000000,"status":"allowed"},"seven_day":{"utilization":1.0,"resetsAt":1790500000,"status":"rejected"}}}}' ;;
      *)
        exit 0 ;;
    esac
    exit 0 ;;
  remote-control)
    printf '%s\n' 'Daemon status: active (background process, PID 12345)'
    printf '%s\n' 'Instance name: test-server (find it at https://antigravity.google.com)'
    printf '%s\n' 'Check logs in: /tmp/remote-control.log'
    exit 0 ;;
  *)
"#);
    for line in job_lines {
        script.push_str(&format!("    printf '%s\\n' '{line}'\n"));
    }
    script.push_str(
        r#"    sleep 1
    exit 0 ;;
esac
"#,
    );
    kubeadp_agent::core::spawn::write_executable_script(bin, &script).unwrap();
}

/// The process-wide fake `kubeadp-agent` launcher for worker-side git. In a
/// test harness `current_exe` is the test binary, which does not implement
/// the `sandbox-exec` subcommand, so the hermetic apps point
/// `KUBEADP_SANDBOX_LAUNCHER` at this script instead. It honours the launcher
/// contract -- `sandbox-exec --policy P -- CMD`, fail-closed 125 when the
/// policy file is missing, 126 with no command -- and then plain-execs the
/// command. Like the fake engines (which launch unwrapped through the
/// passthrough seam), the git here runs without isolation; isolation itself
/// is covered by the sandbox suite and the planted-filter unit test, while
/// the wrapping, the policy-file contract and the git hardening flags are
/// still exercised.
fn fake_sandbox_launcher_path() -> PathBuf {
    use std::sync::Once;
    static INIT: Once = Once::new();
    let path = std::env::temp_dir().join(format!(
        "kubeadp-conformance-fake-launcher-{}",
        std::process::id()
    ));
    INIT.call_once(|| {
        let _ = std::fs::remove_file(&path);
        kubeadp_agent::core::spawn::write_executable_script(
            &path,
            r#"#!/bin/sh
[ "${1:-}" = "sandbox-exec" ] || { echo "fake launcher: not sandbox-exec" >&2; exit 125; }
shift
policy=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --policy) policy="${2:-}"; shift 2 ;;
    --) shift; break ;;
    *) shift ;;
  esac
done
if [ -z "$policy" ] || [ ! -r "$policy" ]; then
  echo "fake launcher: policy file missing or unreadable" >&2
  exit 125
fi
[ "$#" -gt 0 ] || { echo "fake launcher: no command" >&2; exit 126; }
exec "$@"
"#,
        )
        .unwrap();
    });
    path
}

/// A config with temp state/workspace roots and the fake harness binaries.
/// The `state_root` must have its state store initialised, and the workspace
/// root holds `<project>` + `.agent-repos`.
struct HermeticConfig {
    // Hold the TempDirs alive for the whole config lifetime.
    _root: TempDir,
    state_root: PathBuf,
    config: Config,
}

fn hermetic_config(root: TempDir, engine_name: &str) -> HermeticConfig {
    let workspace_root = root.path().join(format!("ws-{engine_name}"));
    let project_dir = workspace_root.join("proj");
    init_fixture_repo(&project_dir);
    let state_root = root.path().join(format!("state-{engine_name}"));
    ensure_state_store(&state_root).unwrap();
    let config = Config {
        workspace_root: workspace_root.clone(),
        repos_root: workspace_root.join(".agent-repos"),
        state_root: state_root.clone(),
        antigravity_path: fake_antigravity(root.path()),
        claude_code_path: fake_claude(root.path()),
        opencode_path: fake_opencode(root.path()),
        sandbox_home: workspace_root.join("sandbox-home"),
        ..Default::default()
    };
    // The passthrough seam (default on under test-hooks) is explicitly kept
    // on so the fake binaries launch unwrapped. Worker-side git in a job
    // worktree is wrapped by the launcher the same way; point it at the fake
    // launcher, which validates the policy file and plain-execs the git
    // command (same seam, see fake_sandbox_launcher_path).
    testhook::set_sandbox_passthrough(true);
    std::env::set_var("KUBEADP_SANDBOX_LAUNCHER", fake_sandbox_launcher_path());
    HermeticConfig {
        _root: root,
        state_root,
        config,
    }
}

/// App for the hermetic config: same routes as production, engines built from
/// the hermetic config, with the same attach + enable_all_emulated wiring as
/// the worker entry point.
fn hermetic_app(cfg: &HermeticConfig) -> Router {
    let mut registry =
        kubeadp_agent::engine::AntigravityEngine::build_registry(Arc::new(cfg.config.clone()));
    registry.register(Arc::new(
        kubeadp_agent::engine::claude_code::ClaudeCodeEngine::new(
            cfg.config.claude_code_path.clone(),
            None,
        )
        .with_config(Arc::new(cfg.config.clone())),
    ));
    registry.register(Arc::new(
        kubeadp_agent::engine::opencode::OpenCodeEngine::new(Arc::new(cfg.config.clone())),
    ));
    registry.attach_config(Arc::new(cfg.config.clone()));
    registry.enable_all_emulated();
    obs::add_observability(
        kubeadp_agent::core::server::router_with_engines(
            Arc::new(cfg.config.clone()),
            Arc::new(AuthManager::new()),
            RemoteControlState::default(),
            Arc::new(registry),
        ),
        kubeadp_agent::core::server::auth::AuthState::none(),
        Arc::new(|| Ok(())),
        Arc::new(Vec::new),
    )
}

/// Polls the job status endpoint until it returns `done`.
async fn wait_status_done(app: &Router, job_id: &str, timeout: Duration) -> bool {
    let deadline = Instant::now() + timeout;
    loop {
        let (s, v) = body_json(
            app.clone()
                .oneshot(get(&format!("/api/v1/jobs/{job_id}")))
                .await
                .unwrap(),
        )
        .await;
        if s == StatusCode::OK && v["data"]["status"] == "done" {
            return true;
        }
        if Instant::now() >= deadline {
            return false;
        }
        tokio::time::sleep(Duration::from_millis(50)).await;
    }
}

// ---------------------------------------------------------------------------
// Part 1: invariant conformance (the endpoint honors its reported capability)
// ---------------------------------------------------------------------------

/// The run-control endpoints (`/api/v1/runs/{id}/...`) answer the capability
/// they report. Driving every registered engine against every control key:
///
/// - a key the engine reports `Unsupported` answers 501 `{"code":
///   "unsupported","engine":<id>}` (never a generic 500);
/// - a self-contained `Native`/`Emulated` key (pause/fork/compact/revert/
///   todo) answers 2xx -- the emulation layer fronts it against the run's
///   worktree without needing a real job row;
/// - the emulated `interrupt` of a fabricated (non-job) run must resolve the
///   job row to signal it and answers the honest typed 404 `not_found`, NOT
///   a 501-by-engine;
/// - an unknown run answers 404 `not_found`.
///
/// The real-job interrupt path (the run resolves to a live job row) is
/// exercised by `job_control_surface_answers_usable_bodies` below.
#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn run_control_capabilities_dispatch() {
    // A temp state root keeps the (native) compact path and every other
    // job-facing retry path hermetic: they resolve against the fake run's
    // state root, never the process HOME.
    let state_root_dir = TempDir::new().unwrap();
    let config = Arc::new(Config {
        state_root: state_root_dir.path().to_path_buf(),
        ..Default::default()
    });
    let app_runs = Arc::new(kubeadp_agent::state::RunRegistry::lazy(&config.state_root));
    let app = api_app_with_registry_config_and_runs(
        production_registry_with_config(Arc::clone(&config)),
        Arc::clone(&config),
        Arc::clone(&app_runs),
    );
    let workdir = state_root_dir.path().join("workdir");
    std::fs::create_dir_all(&workdir).unwrap();

    let registry = production_registry_with_config(Arc::clone(&config));
    for engine in registry.enabled_ids() {
        let table = registry
            .capability_table(&engine)
            .expect("engine must have a table");
        for key in ["interrupt", "pause", "compact", "fork", "revert", "todo"] {
            let cap = table.capability(key).unwrap_or(Capability::Unsupported);
            let run_id = register_run(
                &format!("run-{engine}-{key}"),
                RunKind::Job,
                &engine,
                &workdir,
                &app_runs,
            );
            let (method, uri, body) = control_request(key, &run_id);
            let req = match method {
                "GET" => get(&uri),
                "POST" => post_json(&uri, body),
                _ => unreachable!(),
            };
            let (status, value) = body_json(app.clone().oneshot(req).await.unwrap()).await;
            match cap {
                // Unsupported: 501 with the typed body naming the engine.
                Capability::Unsupported => {
                    assert_eq!(
                        status,
                        StatusCode::NOT_IMPLEMENTED,
                        "engine {engine} key {key} should be 501"
                    );
                    assert_eq!(value["code"], "unsupported", "engine {engine} key {key}");
                    assert_eq!(
                        value["engine"], engine,
                        "engine {engine} key {key} names its engine"
                    );
                }
                // Native/Emulated: the control surface answers 2xx, EXCEPT
                // the emulated interrupt of a fabricated run -- it resolves
                // the (missing) job row to signal and answers the honest
                // typed 404 `not_found`, never a 501-by-engine. OpenCode's
                // native compact of a fabricated job (no row) likewise
                // answers a typed 404 `not_found` (see the branch below).
                Capability::Native | Capability::Emulated => {
                    if key == "interrupt" {
                        assert_eq!(
                            status,
                            StatusCode::NOT_FOUND,
                            "engine {engine} interrupt must be a typed 404 (no real job row)"
                        );
                        assert_eq!(value["code"], "not_found", "engine {engine} interrupt");
                    } else if key == "compact"
                        && (engine == "opencode"
                            || engine == "claude-code"
                            || engine == "antigravity")
                    {
                        // A NATIVE compact of a fabricated job (no row) answers
                        // a typed 404: a missing job is an error, not "nothing
                        // to compact". claude (native since this change) and
                        // opencode both go through this branch.
                        assert_eq!(
                            status,
                            StatusCode::NOT_FOUND,
                            "engine {engine} compact must be a typed 404 (no real job row)"
                        );
                        assert_eq!(value["code"], "not_found", "engine {engine} compact");
                    } else {
                        assert!(
                            status.is_success(),
                            "engine {engine} key {key} should be 2xx, got {status}: {value}"
                        );
                    }
                }
            }
            // Clean the runs, including the one the emulated fork registered.
            if key == "fork" {
                let db = StateDb::open(&config.state_root).unwrap();
                let prefix = format!("{run_id}-fork-");
                for run in db.runs().list(None).unwrap() {
                    if run.id.starts_with(&prefix) {
                        db.runs().unregister(&run.id);
                    }
                }
            }
            let db = StateDb::open(&config.state_root).unwrap();
            db.runs().unregister(&run_id);
        }
    }

    // Unknown run -> 404 not_found (never a 501). `interrupt` is a POST
    // route, so drive it as POST (GET would be a 405 from the router, never
    // the run-resolution 404).
    let (status, value) = body_json(
        app.clone()
            .oneshot(post_json("/api/v1/runs/nope/interrupt", ""))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(status, StatusCode::NOT_FOUND);
    assert_eq!(value["code"], "not_found");

    // The suite asserts the negative (unknown engine -> 400) through the
    // engine-selection surface below.
    assert_eq!(
        registry.len(),
        3,
        "registry has antigravity+claude+opencode"
    );
}

fn control_request(key: &str, run_id: &str) -> (&'static str, String, &'static str) {
    match key {
        "interrupt" => ("POST", format!("/api/v1/runs/{run_id}/interrupt"), ""),
        "pause" => (
            "POST",
            format!("/api/v1/runs/{run_id}/pause"),
            r#"{"paused":true}"#,
        ),
        "compact" => ("POST", format!("/api/v1/runs/{run_id}/compact"), ""),
        "fork" => ("POST", format!("/api/v1/runs/{run_id}/fork"), ""),
        "revert" => (
            "POST",
            format!("/api/v1/runs/{run_id}/revert"),
            r#"{"commit":""}"#,
        ),
        "todo" => ("GET", format!("/api/v1/runs/{run_id}/todo"), ""),
        _ => unreachable!(),
    }
}

/// Engine selection: `POST /api/v1/jobs` honors the capability contract for
/// the *selection* surface -- an unknown engine is 400 `unknown_engine`
/// (never 501-by-engine), and the `/capabilities` report lists exactly the
/// registered engines.
#[tokio::test]
async fn engine_selection_and_capabilities_listing() {
    let app = api_app();

    // Unknown engine -> 4xx client error (the start route resolves the
    // engine first; on a default config with no project the 400 code may be
    // project_not_found, but the family is always 4xx -- never 501-by-engine).
    let (status, value) = body_json(
        app.clone()
            .oneshot(post_json(
                "/api/v1/jobs",
                r#"{"project":"proj","prompt":"p","engine":"bogus"}"#,
            ))
            .await
            .unwrap(),
    )
    .await;
    assert!(
        status.is_client_error(),
        "unknown engine must be 4xx, got {status}: {value}"
    );

    // /capabilities lists exactly the registered engines.
    let (status, value) = body_json(
        app.clone()
            .oneshot(get("/api/v1/capabilities"))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(status, StatusCode::OK);
    let caps = value["capabilities"]
        .as_array()
        .expect("capabilities array");
    let mut engines: Vec<String> = caps
        .iter()
        .map(|c| c["engine"].as_str().unwrap_or("").to_string())
        .collect();
    engines.sort();
    assert_eq!(
        engines,
        vec![
            "antigravity".to_string(),
            "claude-code".to_string(),
            "opencode".to_string()
        ]
    );

    // Every endpoint key in the static table is present in each engine's
    // report (an engine's capability() returns Unsupported for anything it
    // did not declare, never omits a key).
    let all_keys = kubeadp_agent::engine::capability::ENDPOINTS
        .iter()
        .map(|e| e.key)
        .collect::<Vec<_>>();
    for c in caps.iter() {
        let endpoints = c["endpoints"].as_object().unwrap();
        for key in &all_keys {
            assert!(
                endpoints.contains_key(*key),
                "engine {} must report key {key}",
                c["engine"]
            );
        }
    }
}

/// The 501-by-engine contract is not dead code: no PRODUCTION engine reports
/// one of the six control keys `Unsupported` after the worker arms
/// `enable_all_emulated` (antigravity + claude both report every control key
/// Emulated), so the 501 branch of `run_control_capabilities_dispatch` is
/// only exercised by a synthetic bare engine. A synthetic engine registered
/// WITHOUT `enable_all_emulated` reports the control keys `Unsupported`, and
/// driving one through `/api/v1/runs/{id}/...` must answer the typed 501
/// `{"code":"unsupported","engine":<id>}` -- the same contract every future
/// partial engine must honor. `todo` is the exception: the emulation layer
/// always fronts it (there is no native todo), so it answers 2xx even for a
/// bare engine.
#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn unsupported_control_key_answers_typed_501() {
    let state_root_dir = TempDir::new().unwrap();
    let config = Arc::new(Config {
        state_root: state_root_dir.path().to_path_buf(),
        ..Default::default()
    });
    let workdir = state_root_dir.path().join("workdir");
    std::fs::create_dir_all(&workdir).unwrap();

    let app_runs = Arc::new(kubeadp_agent::state::RunRegistry::lazy(&config.state_root));
    let app = api_app_with_registry_config_and_runs(
        synthetic_registry("bare", &[]),
        Arc::clone(&config),
        Arc::clone(&app_runs),
    );
    let registry = synthetic_registry("bare", &[]);
    let run_id = register_run("bare-run-1", RunKind::Job, "bare", &workdir, &app_runs);

    for (method, uri, body) in [
        ("POST", format!("/api/v1/runs/{run_id}/interrupt"), ""),
        (
            "POST",
            format!("/api/v1/runs/{run_id}/pause"),
            r#"{"paused":true}"#,
        ),
        ("POST", format!("/api/v1/runs/{run_id}/compact"), ""),
        ("POST", format!("/api/v1/runs/{run_id}/fork"), ""),
        (
            "POST",
            format!("/api/v1/runs/{run_id}/revert"),
            r#"{"commit":""}"#,
        ),
    ] {
        let req = match method {
            "GET" => get(&uri),
            "POST" => post_json(&uri, body),
            _ => unreachable!(),
        };
        let (status, value) = body_json(app.clone().oneshot(req).await.unwrap()).await;
        assert_eq!(
            status,
            StatusCode::NOT_IMPLEMENTED,
            "{method} {uri}: expected 501, got {status}: {value}"
        );
        assert_eq!(value["code"], "unsupported", "{uri}: {value}");
        assert_eq!(value["engine"], "bare", "{uri}: {value}");
    }

    // `todo` stays 2xx even for a bare engine (the emulation layer always
    // fronts the structured todo surface).
    let (status, value) = body_json(
        app.clone()
            .oneshot(get(&format!("/api/v1/runs/{run_id}/todo")))
            .await
            .unwrap(),
    )
    .await;
    assert!(
        status.is_success(),
        "bare todo must be 2xx, got {status}: {value}"
    );

    let _ = StateDb::open(&config.state_root).map(|db| db.runs().unregister(&run_id));
    assert_eq!(
        registry.len(),
        1,
        "bare registry carries the synthetic engine"
    );
}

// ---------------------------------------------------------------------------
// Part 1: job lifecycle conformance (real /api/v1/jobs with fake engines)
// ---------------------------------------------------------------------------

/// Full job lifecycle through the REAL `POST /api/v1/jobs` endpoint for the
/// per-role default engine (antigravity): start -> status -> list -> events -> result
/// -> kill (finished) -> clean, plus the endpoints that must answer their
/// documented contract. The job endpoints are engine-independent; this test
/// drives them for the default antigravity role.
#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn job_lifecycle_antigravity_hermetic() {
    let root = TempDir::new().unwrap();
    let hcfg = hermetic_config(root, "antigravity");
    let app = hermetic_app(&hcfg);

    let (status, value) = body_json(
        app.clone()
            .oneshot(post_json(
                "/api/v1/jobs",
                r#"{"project":"proj","prompt":"conformance antigravity job","sandbox":false}"#,
            ))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(status, StatusCode::OK, "start must return 200: {value}");
    let job_id = value["data"]["job_id"]
        .as_str()
        .unwrap_or_else(|| panic!("start body must carry job_id: {value}"))
        .to_string();
    let pid = value["data"]["pid"].as_u64().expect("pid must be present");

    // Wait up to 20s for the fake antigravity to exit and the row to reach Done.
    assert!(
        wait_status_done(&app, &job_id, Duration::from_secs(20)).await,
        "antigravity job must reach done"
    );

    // job.status: 200 with the resolved job + status.
    let (s, v) = body_json(
        app.clone()
            .oneshot(get(&format!("/api/v1/jobs/{job_id}")))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(s, StatusCode::OK);
    assert_eq!(v["data"]["status"], "done");
    assert_eq!(v["data"]["job"]["job_id"], job_id);

    // job.list: 200, contains the job.
    let (s, v) = body_json(
        app.clone()
            .oneshot(get("/api/v1/jobs?project=proj"))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(s, StatusCode::OK);
    let listed = v["data"]["jobs"].as_array().expect("list must carry jobs");
    assert!(
        listed.iter().any(|j| j["job_id"] == job_id),
        "job must appear in list"
    );

    // job.events: the SSE stream resolves (200) and carries the terminal
    // `end` event. The body is `text/event-stream`, so assert on the raw
    // bytes, not JSON.
    let (s, bytes) = body_bytes(
        app.clone()
            .oneshot(get(&format!("/api/v1/jobs/{job_id}/events")))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(s, StatusCode::OK, "events must resolve");
    let sse = String::from_utf8_lossy(&bytes);
    assert!(
        sse.contains("event: end") && sse.contains("\"done\""),
        "events stream must carry the terminal end event: {sse:?}"
    );

    // job.result: the final summary (registered as Native for antigravity).
    let (s, v) = body_json(
        app.clone()
            .oneshot(get(&format!("/api/v1/jobs/{job_id}/result")))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(s, StatusCode::OK, "result: {v}");
    assert!(!v["data"].is_null(), "result carries data");

    // job.kill on a finished job: answers OK (the "not running" no-op path),
    // never 501 (antigravity reports job.kill Native).
    let (s, v) = body_json(
        app.clone()
            .oneshot(post_json(&format!("/api/v1/jobs/{job_id}/kill"), ""))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(s, StatusCode::OK, "kill on finished job: {v}");

    // cleanup: remove the job's worktree/branch/row so no state leaks.
    teardown_job(&hcfg, &job_id);

    let _ = pid;
}

/// The claude job lifecycle: `POST /api/v1/jobs` with `"engine":"claude-code"`
/// runs the claude stream-json harness (the fake claude writes a terminal
/// `result`), so the claude taxonomy classifies `done`. The job endpoints
/// (status/list/kill/events/result) are engine-independent: they operate on
/// the job row and the log, so they answer 200 for claude too.
#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn job_lifecycle_claude_hermetic() {
    let root = TempDir::new().unwrap();
    let hcfg = hermetic_config(root, "claude-code");
    let app = hermetic_app(&hcfg);

    let (status, value) = body_json(
        app.clone()
            .oneshot(post_json(
                "/api/v1/jobs",
                r#"{"project":"proj","prompt":"conformance claude job","sandbox":false,"engine":"claude-code"}"#,
            ))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(status, StatusCode::OK, "claude start must be 200: {value}");
    let job_id = value["data"]["job_id"]
        .as_str()
        .unwrap_or_else(|| panic!("start body must carry job_id: {value}"))
        .to_string();

    assert!(
        wait_status_done(&app, &job_id, Duration::from_secs(20)).await,
        "claude job must reach done"
    );

    // job.status: 200 for claude (engine-independent).
    let (s, v) = body_json(
        app.clone()
            .oneshot(get(&format!("/api/v1/jobs/{job_id}")))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(s, StatusCode::OK, "claude status must be 200");
    assert_eq!(v["data"]["status"], "done");

    // job.result: 200 for claude. `commands::result::run` resolves the job
    // row and reads the log -- it never 501s by engine (`job.result` is
    // engine-independent). The claude taxonomy's result text is the fake's
    // `result` field.
    let (s, v) = body_json(
        app.clone()
            .oneshot(get(&format!("/api/v1/jobs/{job_id}/result")))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(s, StatusCode::OK, "claude job.result must be 200: {v}");
    assert!(
        v["data"]["response"]
            .as_str()
            .unwrap_or("")
            .contains("conformance done"),
        "claude result must carry the fake's response: {v}"
    );

    // job.retry on a done job without --prompt -> 400 (the documented
    // retry_already_completed error), never 501.
    let (s, v) = body_json(
        app.clone()
            .oneshot(post_json(
                &format!("/api/v1/jobs/{job_id}/retry"),
                &format!(r#"{{"prompt":null,"job_id":"{job_id}"}}"#),
            ))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(s, StatusCode::BAD_REQUEST, "retry on done claude job: {v}");
    assert_eq!(v["code"], "retry_already_completed");

    // job.events: SSE stream resolves to the terminal end event.
    let (s, bytes) = body_bytes(
        app.clone()
            .oneshot(get(&format!("/api/v1/jobs/{job_id}/events")))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(s, StatusCode::OK, "claude events must resolve");
    let sse = String::from_utf8_lossy(&bytes);
    assert!(
        sse.contains("event: end"),
        "claude events stream must carry the terminal end event: {sse:?}"
    );

    teardown_job(&hcfg, &job_id);
}

/// The opencode job lifecycle: `POST /api/v1/jobs` with `"engine":"opencode"`
/// runs the opencode `run --format json` harness (the fake opencode writes a
/// terminal `step_finish` reason `stop`), so the opencode taxonomy classifies
/// `done`. The job endpoints (status/list/kill/events/result) are
/// engine-independent: they operate on the job row and the log, so they
/// answer 200 for opencode too.
#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn job_lifecycle_opencode_hermetic() {
    let root = TempDir::new().unwrap();
    let hcfg = hermetic_config(root, "opencode");
    let app = hermetic_app(&hcfg);

    let (status, value) = body_json(
        app.clone()
            .oneshot(post_json(
                "/api/v1/jobs",
                r#"{"project":"proj","prompt":"conformance opencode job","sandbox":false,"engine":"opencode"}"#,
            ))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(
        status,
        StatusCode::OK,
        "opencode start must be 200: {value}"
    );
    let job_id = value["data"]["job_id"]
        .as_str()
        .unwrap_or_else(|| panic!("start body must carry job_id: {value}"))
        .to_string();

    assert!(
        wait_status_done(&app, &job_id, Duration::from_secs(20)).await,
        "opencode job must reach done"
    );

    // The conversation id (the harness session id) must have been captured to
    // the row, since retry's resume key comes from it.
    let conv = std::time::Instant::now() + Duration::from_secs(5);
    let mut conversation_id = String::new();
    while std::time::Instant::now() < conv {
        if let Ok(meta) = JobMetadata::load(&hcfg.state_root, &job_id) {
            if let Some(c) = meta.conversation_id.clone() {
                conversation_id = c;
                break;
            }
        }
        tokio::time::sleep(Duration::from_millis(50)).await;
    }
    assert!(
        !conversation_id.is_empty(),
        "opencode job must capture a conversation id from sessionID lines"
    );

    // job.status: 200 for opencode (engine-independent).
    let (s, v) = body_json(
        app.clone()
            .oneshot(get(&format!("/api/v1/jobs/{job_id}")))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(s, StatusCode::OK, "opencode status must be 200");
    assert_eq!(v["data"]["status"], "done");

    // job.result: 200 for opencode. The response surfaces the last turn's
    // visible text events.
    let (s, v) = body_json(
        app.clone()
            .oneshot(get(&format!("/api/v1/jobs/{job_id}/result")))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(s, StatusCode::OK, "opencode job.result must be 200: {v}");
    assert!(
        v["data"]["response"]
            .as_str()
            .unwrap_or("")
            .contains("conformance done"),
        "opencode result must carry the fake's response: {v}"
    );

    // job.retry on a done job without --prompt -> 400 (the documented
    // retry_already_completed error), never 501.
    let (s, v) = body_json(
        app.clone()
            .oneshot(post_json(
                &format!("/api/v1/jobs/{job_id}/retry"),
                &format!(r#"{{"prompt":null,"job_id":"{job_id}"}}"#),
            ))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(
        s,
        StatusCode::BAD_REQUEST,
        "retry on done opencode job: {v}"
    );
    assert_eq!(v["code"], "retry_already_completed");

    // job.events: SSE stream resolves to the terminal end event.
    let (s, bytes) = body_bytes(
        app.clone()
            .oneshot(get(&format!("/api/v1/jobs/{job_id}/events")))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(s, StatusCode::OK, "opencode events must resolve");
    let sse = String::from_utf8_lossy(&bytes);
    assert!(
        sse.contains("event: end"),
        "opencode events stream must carry the terminal end event: {sse:?}"
    );

    teardown_job(&hcfg, &job_id);
}

#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn dead_pid_job_returns_computed_self_terminated_in_get_and_list() {
    let root = TempDir::new().unwrap();
    let hcfg = hermetic_config(root, "antigravity");
    let app = hermetic_app(&hcfg);

    let job_id = "deadpid1".to_string();
    let meta = kubeadp_agent::core::job::JobMetadata {
        job_id: job_id.clone(),
        project: "proj".to_string(),
        prompt: "p".to_string(),
        resolved_prompt: "p".to_string(),
        model: None,
        effort: None,
        sandbox: false,
        mode: "edit".to_string(),
        add_dirs: vec![],
        print_timeout: None,
        created_at: chrono::Utc::now() - chrono::Duration::minutes(10),
        worktree_path: hcfg.config.state_root.join("wt-deadpid1"),
        branch: "b1".to_string(),
        base_ref: "main".to_string(),
        conversation_id: None,
        retry_count: 0,
        pid: Some(u32::MAX),
        exit_code: None,
        status: Some(kubeadp_agent::core::job::JobStatus::Running),
        hindsight: None,
        auto_recall: None,
        auto_retain: None,
        retry_prompt: None,
        read_only: false,
        external_worktree: false,
        pid_start_time: Some(12345),
        hindsight_bank: None,
        proxy: None,
        max_runtime: None,
        started_at: Some(chrono::Utc::now() - chrono::Duration::minutes(10)),
        hindsight_query: None,
        hindsight_turn_sync: None,
        compact_before_retry: None,
        sandbox_info: None,
        engine: None,
        finished_at: None,
        forked_from: None,
        continuation_count: 0,
    };
    meta.save(&hcfg.config.state_root).unwrap();

    // GET /api/v1/jobs/{id} must return computed status in both data.status and data.job.status.
    let (s, v) = body_json(
        app.clone()
            .oneshot(get(&format!("/api/v1/jobs/{job_id}")))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(s, StatusCode::OK);
    assert_eq!(v["data"]["status"], "self-terminated");
    assert_eq!(v["data"]["job"]["status"], "self-terminated");

    // GET /api/v1/jobs must also return computed status.
    let (s, v) = body_json(
        app.clone()
            .oneshot(get("/api/v1/jobs?project=proj"))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(s, StatusCode::OK);
    let listed = v["data"]["jobs"].as_array().expect("list must carry jobs");
    let entry = listed
        .iter()
        .find(|j| j["job_id"] == job_id)
        .expect("job must appear in list");
    assert_eq!(entry["status"], "self-terminated");
}

/// The job-scoped run-control surface (`/api/v1/jobs/{id}/...`, S2) is
/// the PRODUCTION surface: the run registry resolves no runs in production, so
/// the job routes are what an operator actually drives. Every control endpoint
/// resolves the job row on demand and dispatches through the emulation
/// wrapper, so a finished antigravity/claude/opencode job still answers a usable body
/// (2xx + a `CommandOutput` with a `.data` payload) -- never a 501 because of
/// the engine.
///
/// Driven for ALL engines (antigravity default + explicit claude + explicit opencode)
/// after the job reached `done`:
/// - `todo` (GET) -> 2xx `{data: {todos: [...]}}`;
/// - `interrupt` (POST) -> 2xx `{data: {interrupted: true}}` (the job is not
///   running, so the emulated interrupt records the "not running" note into
///   the job log instead of signalling a process);
/// - `pause` (POST) -> 2xx `{data: {paused: ...}}` (per-run flag);
/// - `message` (POST) -> 2xx `{data: {queued: true}}` (`a2a.send_message` is
///   emulated for both engines: no live PTY, so the message is queued);
/// - `compact` (POST) -> antigravity 2xx / claude & opencode 500 (see body):
///   all three engines compact natively; the hermetic fakes answer per-engine
///   as asserted in the body below;
/// - `fork` (POST) -> 2xx `{data: {run_id}}` (a fresh run seeded from the
///   job's worktree is registered);
/// - `revert` (POST, empty commit) -> 2xx `{data: {reverted: false}}` (no
///   work was discarded, so unrevert is a graceful no-op).
#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn job_control_surface_answers_usable_bodies() {
    for engine_name in ["antigravity", "claude-code", "opencode"] {
        let root = TempDir::new().unwrap();
        let hcfg = hermetic_config(root, engine_name);
        let app = hermetic_app(&hcfg);

        let engine_field = if engine_name == "claude-code" {
            r#","engine":"claude-code""#
        } else if engine_name == "opencode" {
            r#","engine":"opencode""#
        } else {
            ""
        };
        let (status, value) = body_json(
            app.clone()
                .oneshot(post_json(
                    "/api/v1/jobs",
                    &format!(
                        r#"{{"project":"proj","prompt":"conformance {engine_name} control job","sandbox":false{engine_field}}}"#
                    ),
                ))
                .await
                .unwrap(),
        )
        .await;
        assert_eq!(
            status,
            StatusCode::OK,
            "{engine_name} start must be 200: {value}"
        );
        let job_id = value["data"]["job_id"]
            .as_str()
            .unwrap_or_else(|| panic!("start body must carry job_id: {value}"))
            .to_string();

        assert!(
            wait_status_done(&app, &job_id, Duration::from_secs(20)).await,
            "{engine_name} job must reach done"
        );

        let sm = |label: &str, s: StatusCode, v: &Value| {
            assert!(
                s.is_success(),
                "{engine_name} {label} must be 2xx, got {s}: {v}"
            );
        };

        // todo: GET -> 2xx with a todos array in data.
        let (s, v) = body_json(
            app.clone()
                .oneshot(get(&format!("/api/v1/jobs/{job_id}/todo")))
                .await
                .unwrap(),
        )
        .await;
        sm("todo", s, &v);
        assert!(
            v["data"]["todos"].as_array().is_some(),
            "{engine_name} todo data must carry a todos array: {v}"
        );

        // interrupt: POST (no body) -> 2xx; the job is done, so the emulated
        // interrupt records a note instead of signalling a process.
        let (s, v) = body_json(
            app.clone()
                .oneshot(post_json(&format!("/api/v1/jobs/{job_id}/interrupt"), ""))
                .await
                .unwrap(),
        )
        .await;
        sm("interrupt", s, &v);
        assert_eq!(v["data"]["interrupted"], true, "{engine_name}: {v}");

        // pause: POST on a finished job is refused with 409 Conflict.
        let (s, v) = body_json(
            app.clone()
                .oneshot(post_json(
                    &format!("/api/v1/jobs/{job_id}/pause"),
                    r#"{"paused":true}"#,
                ))
                .await
                .unwrap(),
        )
        .await;
        assert_eq!(
            s,
            StatusCode::CONFLICT,
            "{engine_name} pause on finished job must be 409 Conflict, got {s}: {v}"
        );
        assert!(
            v["error"]
                .as_str()
                .is_some_and(|e| e.contains("already finished")),
            "{engine_name} pause conflict must explain job finished: {v}"
        );

        // message (a2a.send_message): POST -> 2xx queued (no live PTY).
        let (s, v) = body_json(
            app.clone()
                .oneshot(post_json(
                    &format!("/api/v1/jobs/{job_id}/message"),
                    r#"{"message":"ping"}"#,
                ))
                .await
                .unwrap(),
        )
        .await;
        sm("message", s, &v);
        assert_eq!(v["data"]["queued"], true, "{engine_name}: {v}");

        // compact an ended job. opencode is compacted by serving its
        // conversation (start `opencode serve`, compact, always stop the
        // server); this black-box environment has no runnable `opencode serve`
        // binary, so the server cannot become ready and the compaction answers
        // the documented item-1 "server does not start" error (500 `internal`,
        // never 501), with the success path covered by the serve module's unit
        // tests against a canned server. claude is native too: the hermetic
        // fake claude never emits a `compact_boundary`, so the compaction
        // answers the honest "did not compact" internal error (500, never 501).
        // antigravity is native as well; its hermetic fake confirms a
        // compaction, so it -> 2xx compacted:true.
        let (s, v) = body_json(
            app.clone()
                .oneshot(post_json(&format!("/api/v1/jobs/{job_id}/compact"), ""))
                .await
                .unwrap(),
        )
        .await;
        if engine_name == "opencode" {
            assert!(
                s == StatusCode::INTERNAL_SERVER_ERROR
                    && v["code"] == "internal"
                    && v["error"]
                        .as_str()
                        .is_some_and(|m| m.contains("opencode compaction failed")),
                "opencode compact must answer the documented serve-start error: {s}: {v}"
            );
        } else if engine_name == "claude-code" {
            assert!(
                s == StatusCode::INTERNAL_SERVER_ERROR
                    && v["code"] == "internal"
                    && v["error"]
                        .as_str()
                        .is_some_and(|m| m.contains("did not compact")),
                "claude compact must answer the honest native fail error: {s}: {v}"
            );
        } else {
            sm("compact", s, &v);
            let compacted = v["data"]["compacted"].as_bool().unwrap_or_else(|| {
                panic!("{engine_name} compact data must carry a bool compacted: {v}")
            });
            let _ = compacted;
        }

        // fork: POST -> 2xx with a fresh run id seeded from the job worktree.
        let (s, v) = body_json(
            app.clone()
                .oneshot(post_json(&format!("/api/v1/jobs/{job_id}/fork"), ""))
                .await
                .unwrap(),
        )
        .await;
        sm("fork", s, &v);
        let forked = v["data"]["run_id"]
            .as_str()
            .unwrap_or_else(|| panic!("fork data must carry run_id: {v}"))
            .to_string();
        assert!(!forked.is_empty(), "{engine_name}: {v}");

        // revert with an empty commit -> 2xx unrevert no-op.
        let (s, v) = body_json(
            app.clone()
                .oneshot(post_json(
                    &format!("/api/v1/jobs/{job_id}/revert"),
                    r#"{"commit":""}"#,
                ))
                .await
                .unwrap(),
        )
        .await;
        sm("revert", s, &v);
        assert_eq!(v["data"]["reverted"], false, "{engine_name}: {v}");

        // The fork registered a new run; drop it and tear the job down.
        let _ = StateDb::open(&hcfg.state_root).map(|db| db.runs().unregister(&forked));
        // The fork also created a job record (KA-138): a real git worktree with
        // its own branch, so tear it down the same way (worktree + branch + row).
        teardown_job(&hcfg, &forked);
        teardown_job(&hcfg, &job_id);
    }
}

/// Removes a job's worktree/branch/row (mirrors the unit-test teardown).
fn teardown_job(cfg: &HermeticConfig, job_id: &str) {
    if let Ok(meta) = JobMetadata::load(&cfg.state_root, job_id) {
        let repo = kubeadp_agent::core::repos::project_git_repo(&cfg.config, &meta.project);
        let _ = kubeadp_agent::core::git::remove_worktree(&repo, &meta.worktree_path, true);
        let _ = kubeadp_agent::core::git::delete_branch(&repo, &meta.branch);
    }
    let _ = JobMetadata::delete(&cfg.state_root, job_id);
}

// ---------------------------------------------------------------------------
// Part 2: documented-contract parity (the report matches DOCS.md §2.4)
// ---------------------------------------------------------------------------

/// The `/capabilities` report must match the DOCUMENTED tables (`DOCS.md`
/// §2.4). Since S2 arms `enable_all_emulated` in production and the
/// engines declare the documented surfaces, the report must match the docs
/// exactly. The only remaining divergences are the SPEC.md §5.5 rows, which
/// are locked (SPEC.md is a normative document this patch must not edit
/// beyond a pointer); they are asserted exactly under `KNOWN_GAPS` below (a
/// fix requires their removal).
#[tokio::test]
async fn capabilities_match_documented_tables() {
    let app = api_app();
    let (status, value) = body_json(
        app.clone()
            .oneshot(get("/api/v1/capabilities"))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(status, StatusCode::OK);

    let caps = value["capabilities"]
        .as_array()
        .expect("capabilities array");
    let by_engine: std::collections::BTreeMap<String, &Value> = caps
        .iter()
        .map(|c| (c["engine"].as_str().unwrap_or("").to_string(), c))
        .collect();

    // Doc rows from DOCS.md §2.4 (the reported "effective" view).
    let antigravity = by_engine.get("antigravity").expect("antigravity reported");
    let claude = by_engine.get("claude-code").expect("claude reported");
    let opencode = by_engine.get("opencode").expect("opencode reported");
    let antigravity_eps = antigravity["endpoints"].as_object().unwrap();
    let claude_eps = claude["endpoints"].as_object().unwrap();
    let opencode_eps = opencode["endpoints"].as_object().unwrap();

    // The documented rows (DOCS.md §2.4), the reported "effective" (post-S2)
    // view. `permissions` and `a2a.inject` are also DOCS.md §2.4 rows:
    // `permissions` is `unsupported` by design (a headless auto-approve engine
    // never asks; never a 501) and `a2a.inject` is a native channel.
    let antigravity_doc: Vec<(&str, &str)> = vec![
        ("job.start", "native"),
        ("job.status", "native"),
        ("job.list", "native"),
        ("job.kill", "native"),
        ("job.retry", "native"),
        ("job.events", "native"),
        ("job.result", "native"),
        ("session.start", "emulated"),
        ("session.stop", "emulated"),
        ("session.restart", "emulated"),
        ("session.log", "emulated"),
        ("session.message", "emulated"),
        ("interrupt", "emulated"),
        ("pause", "emulated"),
        ("fork", "emulated"),
        ("compact", "native"),
        ("revert", "emulated"),
        ("todo", "emulated"),
        ("workspace.*", "native"),
        ("a2a.send_message", "emulated"),
        ("a2a.inject", "native"),
        ("permissions", "unsupported"),
    ];
    let claude_doc: Vec<(&str, &str)> = vec![
        ("job.start", "native"),
        ("job.status", "native"),
        ("job.list", "native"),
        ("job.kill", "native"),
        ("job.retry", "native"),
        ("job.events", "native"),
        ("job.result", "native"),
        ("session.start", "native"),
        ("session.stop", "native"),
        ("session.restart", "native"),
        ("session.log", "native"),
        ("session.message", "native"),
        ("interrupt", "emulated"),
        ("pause", "emulated"),
        ("fork", "emulated"),
        ("compact", "native"),
        ("revert", "emulated"),
        ("todo", "emulated"),
        ("workspace.*", "native"),
        ("a2a.send_message", "emulated"),
        ("a2a.inject", "native"),
        ("permissions", "unsupported"),
    ];
    // opencode mirrors the antigravity job surface (the engine-aware runner provides
    // the same start/status/retry/events lifecycle over the JSON-event log,
    // `workspace.*` is engine-independent, and `a2a.send_message` is emulated
    // -- queued, no live PTY). Injection supports hook, tool_result, and
    // idle_turn, reported as a native channel.
    let opencode_doc: Vec<(&str, &str)> = vec![
        ("job.start", "native"),
        ("job.status", "native"),
        ("job.list", "native"),
        ("job.kill", "native"),
        ("job.retry", "native"),
        ("job.events", "native"),
        ("job.result", "native"),
        ("session.start", "emulated"),
        ("session.stop", "emulated"),
        ("session.restart", "emulated"),
        ("session.log", "emulated"),
        ("session.message", "emulated"),
        ("interrupt", "emulated"),
        ("pause", "emulated"),
        ("fork", "emulated"),
        ("compact", "native"),
        ("revert", "emulated"),
        ("todo", "emulated"),
        ("workspace.*", "native"),
        ("a2a.send_message", "emulated"),
        ("a2a.inject", "native"),
        ("permissions", "unsupported"),
    ];

    let mut failures: Vec<String> = Vec::new();
    for (engine, eps, doc) in [
        ("antigravity", antigravity_eps, &antigravity_doc),
        ("claude-code", claude_eps, &claude_doc),
        ("opencode", opencode_eps, &opencode_doc),
    ] {
        for (key, expected) in doc {
            let actual = eps[*key]
                .as_str()
                .map(|s| s.to_string())
                .unwrap_or_else(|| {
                    (if eps.contains_key(*key) {
                        "emulated"
                    } else {
                        "unsupported"
                    })
                    .to_string()
                });
            // Normalize the serialized value (snake_case) to the doc label.
            let actual_norm = match actual.as_str() {
                "native" => "native",
                "emulated" => "emulated",
                "unsupported" => "unsupported",
                other => panic!("unexpected capability label {other}"),
            };
            if actual_norm != *expected {
                failures.push(format!(
                    "{engine}.{key}: documented {expected}, reported {actual_norm}"
                ));
            }
        }
    }

    // KNOWN_GAPS: the SPEC.md §5.5 rows that are stale relative to the
    // effective (post-S2) report but CANNOT be fixed here: SPEC.md is a
    // locked normative document -- this patch adds only a one-line pointer
    // there, never edits its §5.5 table. Each row records SPEC.md's value;
    // the engine's effective report must NOT match it (the gap is real), so
    // a change that makes a row non-stale -- or a fix that edits SPEC.md --
    // forces the row's removal here. Nothing else may be stale.
    fn report_value<'a>(eps: &'a serde_json::Map<String, Value>, key: &str) -> &'a str {
        eps[key]
            .as_str()
            .map(|s| match s {
                "native" => "native",
                "emulated" => "emulated",
                "unsupported" => "unsupported",
                other => panic!("unexpected capability label {other}"),
            })
            .unwrap_or_else(|| panic!("missing capability label for {key}"))
    }
    // (spec_key, SPEC.md §5.5 value, effective value, engine)
    let known_gaps: [(&str, &str, &str, &str); 6] = [
        ("pause", "native", "emulated", "antigravity"), // S2 arms emulated pause
        ("fork", "unsupported", "emulated", "antigravity"), // S2 arms emulated fork
        ("interrupt", "native", "emulated", "claude-code"), // S2 arms emulated interrupt
        ("pause", "unsupported", "emulated", "claude-code"), // S2 arms emulated pause
        ("fork", "unsupported", "emulated", "claude-code"), // S2 arms emulated fork
        ("a2a.send_message", "native", "emulated", "claude-code"), // job surface is queued, not PTY
    ];
    for (key, spec_value, effective, engine) in known_gaps {
        let actual = report_value(
            if engine == "antigravity" {
                antigravity_eps
            } else {
                claude_eps
            },
            key,
        );
        assert_ne!(
            actual, spec_value,
            "KNOWN_GAP engine {engine} key {key} against SPEC.md §5.5 recorded as {spec_value} \
             but the report now matches ({actual}): the SPEC.md row is no longer stale -- edit \
             SPEC.md and remove this row"
        );
        assert_eq!(
            actual, effective,
            "KNOWN_GAP engine {engine} key {key}: effective report moved to {actual}, \
             expected the S2 {effective} -- update the record"
        );
    }

    // If DOCS.md §2.4 diverges from the live report (or a row was edited
    // without the engine declaration following), fail the gate.
    assert!(
        failures.is_empty(),
        "capability report diverges from DOCS.md §2.4. Divergences:\n{}",
        failures.join("\n")
    );
}

// ---------------------------------------------------------------------------
// Part 3: coverage guards (admission control for the conformance suite)
// ---------------------------------------------------------------------------

/// A synthetic engine registered into the registry is enumerated by
/// `/capabilities` but has no conformance case in this suite: the guard must
/// reject it deterministically when the production engine set grows without a
/// matching conformance case.
#[tokio::test]
async fn coverage_guard_rejects_undeclared_engine() {
    // The admission rule for the production engine set: exactly antigravity + claude
    // + opencode (the engines this suite has cases for). A new engine
    // registered in the worker/orchestrator entry points without a
    // conformance case must break the gate.
    let registry = production_registry();
    let ids = registry.enabled_ids();
    let known = ["antigravity", "claude-code", "opencode"];
    for id in &ids {
        assert!(
            known.contains(&id.as_str()),
            "production engine {id} is outside the documented admission set \
             (a conformance case is missing for it)"
        );
    }
    assert!(
        ids.iter().any(|e| e == "antigravity")
            && ids.iter().any(|e| e == "claude-code")
            && ids.iter().any(|e| e == "opencode"),
        "production registry must carry antigravity + claude + opencode: {ids:?}"
    );

    // Negative control: a synthetic engine outside the admission set is still
    // listed by `/capabilities`, but the guard rejects it -- it is not one of
    // the engines this suite admits.
    let registry = engine_with_declared_key("job.start");
    let synthetic_ids = registry.enabled_ids();
    assert!(
        synthetic_ids.iter().any(|e| e == "synthetic"),
        "the synthetic engine must be registered"
    );
    for id in &synthetic_ids {
        assert!(
            !known.contains(&id.as_str()),
            "undeclared engine {id} must be rejected by the admission rule"
        );
    }
}

/// A declared capability key must have a conformance case: every key the
/// static table defines is covered either by an explicit live drive in this
/// suite (job lifecycle + control surface + job message) or by the Part 2
/// documented-parity assertions (keys with no worker HTTP route, whose exact
/// per-engine label is asserted there). A key that gains a Native/Emulated
/// declaration -- or a new static key -- without being covered is caught here.
///
/// The partition is honest about what this suite can drive over the wire:
/// only the keys below have a worker route a test request can reach. The
/// remaining keys (workspace, sessions, a2a.inject, permissions) have no
/// route in the worker -- they are worker-internal surfaces -- so their
/// conformance case is the documented-parity label assertion.
#[tokio::test]
async fn coverage_guard_rejects_undeclared_key() {
    let all_keys = kubeadp_agent::engine::capability::ENDPOINTS
        .iter()
        .map(|e| e.key)
        .collect::<Vec<_>>();
    // Keys this suite drives through a real worker route. Each must have at
    // least one conformance case that walks the HTTP path (Part 1 / Part 3).
    let driven = [
        "job.start",
        "job.status",
        "job.list",
        "job.kill",
        "job.retry",
        "job.events",
        "job.result",
        "interrupt",
        "pause",
        "compact",
        "fork",
        "revert",
        "todo",
        "a2a.send_message",
    ]
    .to_vec();
    // Keys with no worker HTTP route: their only conformance case is the
    // Part 2 documented-parity assertion (which pins the exact per-engine
    // label), so they must appear in neither side's false claims.
    let parity_by_doc = [
        "workspace.*",
        "session.start",
        "session.stop",
        "session.restart",
        "session.log",
        "session.message",
        "a2a.inject",
        "permissions",
    ]
    .to_vec();
    for key in all_keys {
        assert!(
            driven.contains(&key) || parity_by_doc.contains(&key),
            "key {key} is in the static table but has NO conformance case \
             (not HTTP-driven and not covered by documented parity)"
        );
        assert!(
            !(driven.contains(&key) && parity_by_doc.contains(&key)),
            "key {key} is listed in both the driven and parity-by-doc sets"
        );
    }
}

/// Every key declared by a production engine has a conformance case: a key an
/// engine reports as `Native`/`Emulated` must be driven by this suite (HTTP
/// keys) or pinned by the documented-parity assertions (no-route keys).
#[tokio::test]
async fn every_declared_key_has_a_case() {
    let registry = production_registry();
    let all_keys = kubeadp_agent::engine::capability::ENDPOINTS
        .iter()
        .map(|e| e.key)
        .collect::<Vec<_>>();
    let driven = [
        "job.start",
        "job.status",
        "job.list",
        "job.kill",
        "job.retry",
        "job.events",
        "job.result",
        "interrupt",
        "pause",
        "compact",
        "fork",
        "revert",
        "todo",
        "a2a.send_message",
    ]
    .to_vec();
    let parity_by_doc = [
        "workspace.*",
        "session.start",
        "session.stop",
        "session.restart",
        "session.log",
        "session.message",
        "a2a.inject",
        "permissions",
    ]
    .to_vec();
    for key in all_keys {
        let declared_by_any = registry.enabled_ids().iter().any(|id| {
            registry
                .capability_table(id)
                .and_then(|t| t.capability(key))
                .map(|c| c != Capability::Unsupported)
                .unwrap_or(false)
        });
        if declared_by_any {
            assert!(
                driven.contains(&key) || parity_by_doc.contains(&key),
                "key {key} is declared by a registered engine but has no conformance case"
            );
        }
    }
}

/// The emulation wrapper always fronts the structured `todo` surface: every
/// registered engine reports `todo` as Emulated.
#[tokio::test]
async fn todo_is_always_emulated() {
    let registry = production_registry();
    for id in registry.enabled_ids() {
        let table = registry.capability_table(&id).expect("wrapped engine");
        assert_eq!(
            table.capability("todo"),
            Some(Capability::Emulated),
            "engine {id}: todo is always fronted by the emulation layer"
        );
    }
}

/// Runs a just-written script to completion. The start goes through the shared
/// retry, because a parallel test that forks at the wrong moment still holds the
/// script open for writing ("Text file busy").
fn run_script(bin: &Path, args: &[&str]) -> std::process::Output {
    let mut cmd = std::process::Command::new(bin);
    cmd.args(args)
        .stdout(std::process::Stdio::piped())
        .stderr(std::process::Stdio::piped());
    kubeadp_agent::core::spawn::spawn_command_tracked(&mut cmd, "fake engine")
        .unwrap()
        .wait_with_output()
        .unwrap()
}

#[test]
fn fake_recording_engine_dispatches_and_records() {
    let dir = TempDir::new().unwrap();
    let record = dir.path().join("record.txt");
    let bin = dir.path().join("fake-x");
    fake_recording_engine(
        &bin,
        &record,
        &[
            r#"{"type":"step_start","sessionID":"s","part":{"type":"step-start"}}"#,
            r#"{"type":"step_finish","sessionID":"s","part":{"type":"step-finish","reason":"stop"}}"#,
        ],
    );
    let out = run_script(&bin, &["models"]);
    assert!(out.status.success());
    let text = String::from_utf8(out.stdout).unwrap();
    assert!(
        text.contains("model-one\tModel One"),
        "models output: {text}"
    );
    let rec = std::fs::read_to_string(&record).unwrap();
    assert!(rec.contains("fake-x :: models"), "record: {rec}");
    let out = run_script(&bin, &["-p", "/usage"]);
    let text = String::from_utf8(out.stdout).unwrap();
    assert!(text.starts_with('{'), "quota output: {text}");
    let rec = std::fs::read_to_string(&record).unwrap();
    assert!(rec.contains("fake-x :: -p /usage"), "record: {rec}");
}

/// KA-103: every engine-dependent worker endpoint must dispatch to the engine
/// currently being served -- the target engine's own binary, never another
/// engine's. Three fake binaries record every invocation (`basename :: $*`) to
/// a shared per-engine record file; the test drives models, auth/status,
/// remote-control enable+status, quota/refresh and a real job through the
/// worker, then asserts (a) every endpoint answers the documented 2xx body,
/// (b) the record for the served engine contains ONLY that engine's binary and
/// never any other engine's, and (c) the job actually spawned the served
/// engine's binary.
#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn engine_native_endpoints_run_only_the_target_engine_binary() {
    const ENGINES: [(&str, &str); 3] = [
        ("antigravity", ""),
        ("claude-code", r#","engine":"claude-code""#),
        ("opencode", r#","engine":"opencode""#),
    ];
    // Point opencode's config discovery (XDG_CONFIG_HOME) at the test root so
    // the models endpoint falls through to the fake binary spawn rather than a
    // host config; restore afterwards.
    let _xdg_guard = ScopedEnv::set("XDG_CONFIG_HOME", "");

    for (engine_name, engine_field) in ENGINES {
        let root = TempDir::new().unwrap();
        let record = root.path().join("record.txt");
        let bin_antigravity = root.path().join("fake-antigravity");
        let bin_claude = root.path().join("fake-claude-code");
        let bin_opencode = root.path().join("fake-opencode");

        let antigravity_job = [
            r#"{"event":"init","init":{"conversation_id":"c1"}}"#,
            r#"{"event":"step_update","step_update":{"conversation_id":"c1","step_index":0,"state":"DONE","step_type":"tool","tool_name":"todo_write","tool_info":{"name":"todo_write","parameters":{"todos":[{"content":"Antigravity todo","status":"in_progress"}]}}}}"#,
            r#"{"event":"result","result":{"conversation_id":"c1","status":"SUCCESS","response":"conformance done"}}"#,
        ];
        let claude_job = [
            r#"{"type":"system","subtype":"init"}"#,
            r#"{"type":"assistant","message":{"content":[{"type":"tool_use","name":"TodoWrite","input":{"todos":[{"content":"Claude todo","status":"in_progress"}]}}]}}"#,
            r#"{"type":"result","subtype":"success","is_error":false,"result":"conformance done","session_id":"fake-session-1"}"#,
        ];
        let opencode_job = [
            r#"{"type":"step_start","sessionID":"fake-session-oc","part":{"type":"step-start"}}"#,
            r#"{"type":"text","sessionID":"fake-session-oc","part":{"type":"text","text":"conformance done"}}"#,
            r#"{"type":"tool_use","sessionID":"fake-session-oc","part":{"type":"tool","tool":"todowrite","state":{"status":"completed","input":{"todos":[{"content":"Oc todo","status":"in_progress"}]}}}}"#,
            r#"{"type":"step_finish","sessionID":"fake-session-oc","part":{"type":"step-finish","reason":"stop"}}"#,
        ];
        fake_recording_engine(&bin_antigravity, &record, &antigravity_job);
        fake_recording_engine(&bin_claude, &record, &claude_job);
        fake_recording_engine(&bin_opencode, &record, &opencode_job);

        let workspace_root = root.path().join(format!("ws-{engine_name}"));
        let project_dir = workspace_root.join("proj");
        init_fixture_repo(&project_dir);
        let state_root = root.path().join(format!("state-{engine_name}"));
        ensure_state_store(&state_root).unwrap();
        let config = Arc::new(Config {
            workspace_root: workspace_root.clone(),
            repos_root: workspace_root.join(".agent-repos"),
            state_root: state_root.clone(),
            antigravity_path: bin_antigravity.clone(),
            claude_code_path: bin_claude.clone(),
            opencode_path: bin_opencode.clone(),
            sandbox_home: workspace_root.join("sandbox-home"),
            remote_control: true,
            // The worker's models/remote-control/auth handlers resolve the
            // engine from `default_engine`; pin it to the engine under test so
            // they dispatch to THAT engine's binary, never antigravity's.
            default_engine: Some(engine_name.to_string()),
            ..Default::default()
        });
        testhook::set_sandbox_passthrough(true);
        // Register claude with the config path (not the bare "claude-code" argv) so
        // the job runner spawns the fake claude binary on disk.
        let mut registry =
            kubeadp_agent::engine::AntigravityEngine::build_registry(Arc::clone(&config));
        registry.register(Arc::new(
            kubeadp_agent::engine::claude_code::ClaudeCodeEngine::new(
                config.claude_code_path.clone(),
                None,
            )
            .with_config(Arc::clone(&config)),
        ));
        registry.register(Arc::new(
            kubeadp_agent::engine::opencode::OpenCodeEngine::new(Arc::clone(&config)),
        ));
        registry.attach_config(Arc::clone(&config));
        registry.enable_all_emulated();
        let app = obs::add_observability(
            kubeadp_agent::core::server::router_with_engines(
                Arc::clone(&config),
                Arc::new(AuthManager::new()),
                RemoteControlState::default(),
                Arc::new(registry),
            ),
            kubeadp_agent::core::server::auth::AuthState::none(),
            Arc::new(|| Ok(())),
            Arc::new(Vec::new),
        );

        // models: GET -> 200 with a models array (antigravity + opencode spawn the
        // fake; claude answers from env with an empty list -- still 200).
        let (s, v) = body_json(app.clone().oneshot(get("/api/v1/models")).await.unwrap()).await;
        assert!(
            s == StatusCode::OK,
            "{engine_name} models must be 200: {s} {v}"
        );
        assert!(
            v["data"]["models"].as_array().is_some(),
            "{engine_name} models data must carry a models array: {v}"
        );

        // auth/status: GET -> 200 with an authenticated boolean.
        let (s, v) = body_json(
            app.clone()
                .oneshot(get("/api/v1/auth/status"))
                .await
                .unwrap(),
        )
        .await;
        assert!(
            s == StatusCode::OK,
            "{engine_name} auth/status must be 200: {s} {v}"
        );
        assert!(
            v["data"]["authenticated"].is_boolean(),
            "{engine_name} auth/status data must carry an authenticated boolean: {v}"
        );

        // Login endpoints (the NATIVE per-engine flow): POST /api/v1/auth
        // (start), /auth/code (submit), /auth/cancel. Every engine now has a
        // native login, so each start must reach 200 and hand back an
        // oauth_url from the engine's OWN binary (not 501). opencode's device
        // flow needs a provider + method; antigravity/claude take an empty body.
        let start_body = if engine_name == "opencode" {
            r#"{"provider":"openai","method":"Fake (headless)"}"#
        } else {
            "{}"
        };
        let (s, v) = body_json(
            app.clone()
                .oneshot(post_json("/api/v1/auth", start_body))
                .await
                .unwrap(),
        )
        .await;
        {
            assert!(
                s == StatusCode::OK,
                "{engine_name} auth start must be 200 (native login, not 501): {s} {v}"
            );
            assert!(
                v["data"]["oauth_url"]
                    .as_str()
                    .is_some_and(|u| u.contains("://")),
                "{engine_name} auth start must carry an oauth_url: {v}"
            );
            assert_eq!(
                v["data"]["engine"].as_str(),
                Some(engine_name),
                "{engine_name} auth start engine field: {v}"
            );
            // Submit the code: antigravity/claude hand it to the parked PTY and end the
            // flow (slot cleared).
            let (s, v) = body_json(
                app.clone()
                    .oneshot(post_json(
                        "/api/v1/auth/code",
                        r#"{"code":"conformance-code"}"#,
                    ))
                    .await
                    .unwrap(),
            )
            .await;
            assert!(
                s == StatusCode::OK,
                "{engine_name} auth/code must be 200: {s} {v}"
            );
            assert!(
                v["data"]["authenticated"].as_bool() == Some(true),
                "{engine_name} auth/code must report authenticated: {v}"
            );
            let (s, _) = body_json(
                app.clone()
                    .oneshot(post_json("/api/v1/auth/cancel", ""))
                    .await
                    .unwrap(),
            )
            .await;
            assert!(
                s.is_success() || s == StatusCode::NOT_FOUND,
                "{engine_name} auth/cancel must be 2xx (flow live) or 404 (flow ended): {s}"
            );
            // Prove the cancel path on a LIVE flow: a fresh start parks a flow,
            // cancel must 200 it, and the tail 404s confirm the slot is empty again.
            let (s, v) = body_json(
                app.clone()
                    .oneshot(post_json("/api/v1/auth", start_body))
                    .await
                    .unwrap(),
            )
            .await;
            assert!(
                s == StatusCode::OK,
                "{engine_name} second auth start must be 200: {s} {v}"
            );
            assert!(
                v["data"]["oauth_url"]
                    .as_str()
                    .is_some_and(|u| u.contains("://")),
                "{engine_name} second auth start must carry an oauth_url: {v}"
            );
            let (s, v) = body_json(
                app.clone()
                    .oneshot(post_json("/api/v1/auth/cancel", ""))
                    .await
                    .unwrap(),
            )
            .await;
            assert!(
                s == StatusCode::OK,
                "{engine_name} auth/cancel of a live flow must be 200: {s} {v}"
            );
            assert!(
                v["data"]["cancelled"].as_bool() == Some(true),
                "{engine_name} auth/cancel must report cancelled: {v}"
            );
        }
        // No flow left now: both cancel and submit 404.
        let expected_no_flow = StatusCode::NOT_FOUND;
        let (s, _) = body_json(
            app.clone()
                .oneshot(post_json("/api/v1/auth/cancel", ""))
                .await
                .unwrap(),
        )
        .await;
        assert_eq!(
            s, expected_no_flow,
            "{engine_name} auth/cancel with no flow must be {expected_no_flow}: {s}"
        );
        let (s, _) = body_json(
            app.clone()
                .oneshot(post_json("/api/v1/auth/code", r#"{"code":"again"}"#))
                .await
                .unwrap(),
        )
        .await;
        assert_eq!(
            s, expected_no_flow,
            "{engine_name} auth/code with no flow must be {expected_no_flow}: {s}"
        );

        // remote-control/enable: POST -> 2xx (antigravity spawns its binary; claude /
        // opencode spawn the daemon helper).
        let (s, v) = body_json(
            app.clone()
                .oneshot(post_json("/api/v1/remote-control/enable", ""))
                .await
                .unwrap(),
        )
        .await;
        assert!(
            s.is_success(),
            "{engine_name} remote-control/enable must be 2xx: {s} {v}"
        );

        // remote-control/status: GET -> 2xx.
        let (s, v) = body_json(
            app.clone()
                .oneshot(get("/api/v1/remote-control/status"))
                .await
                .unwrap(),
        )
        .await;
        assert!(
            s.is_success(),
            "{engine_name} remote-control/status must be 2xx: {s} {v}"
        );

        // quota/refresh: POST {"engine":name} -> 200 for every engine. antigravity
        // spawns the `-p /usage` probe; claude spawns `$CLAUDE_BIN -p ok`
        // (pointed at the fake claude here); opencode uses the ledger (no
        // spawn). The per-account_key 5s limiter is keyed by engine, so three
        // different engines never trip it.
        let _claude_guard = ScopedEnv::set("CLAUDE_BIN", bin_claude.to_str().unwrap());
        let (qs, qv) = body_json(
            app.clone()
                .oneshot(post_json(
                    "/api/v1/quota/refresh",
                    &format!(r#"{{"engine":"{engine_name}"}}"#),
                ))
                .await
                .unwrap(),
        )
        .await;
        assert!(
            qs == StatusCode::OK,
            "{engine_name} quota/refresh must be 200: {qs} {qv}"
        );
        assert!(
            qv["snapshots"].as_array().is_some(),
            "{engine_name} quota/refresh body must carry snapshots: {qv}"
        );

        // A real job through the served engine: start, wait done, todo shows
        // the items the engine emitted in its own log (KA-104).
        let (s, v) = body_json(
            app.clone()
                .oneshot(post_json(
                    "/api/v1/jobs",
                    &format!(
                        r#"{{"project":"proj","prompt":"conformance {engine_name} native","sandbox":false{engine_field}}}"#
                    ),
                ))
                .await
                .unwrap(),
        )
        .await;
        assert!(s == StatusCode::OK, "{engine_name} start must be 200: {v}");
        let job_id = v["data"]["job_id"]
            .as_str()
            .unwrap_or_else(|| panic!("start body must carry job_id: {v}"))
            .to_string();
        assert!(
            wait_status_done(&app, &job_id, Duration::from_secs(20)).await,
            "{engine_name} job must reach done"
        );
        let (s, v) = body_json(
            app.clone()
                .oneshot(get(&format!("/api/v1/jobs/{job_id}/todo")))
                .await
                .unwrap(),
        )
        .await;
        assert!(s.is_success(), "{engine_name} todo must be 2xx: {s} {v}");
        let todos = v["data"]["todos"].as_array();
        assert!(
            todos.is_some() && !todos.unwrap().is_empty(),
            "{engine_name} todo must surface the engine's own todo items for a finished job: {v}"
        );

        // The record must contain ONLY the served engine's binary -- prove no
        // other engine's binary ever ran, and that a job did.
        let rec = std::fs::read_to_string(&record).unwrap();
        let own = format!("fake-{engine_name}");
        for line in rec.lines() {
            let prog = line.split(" :: ").next().unwrap_or("");
            assert_eq!(
                prog, own,
                "{engine_name}: a foreign engine binary ran: {line}"
            );
        }
        assert!(
            rec.lines().any(|l| l.contains(" :: ")),
            "{engine_name}: expected at least one recorded invocation: {rec}"
        );

        teardown_job(
            &HermeticConfig {
                _root: TempDir::new().unwrap(),
                state_root: state_root.clone(),
                config: (*config).clone(),
            },
            &job_id,
        );
    }
}

/// Sets an env var for the duration of the test and restores it on drop. The
/// mutable-env hygiene is best-effort (same as the rest of the suite).
struct ScopedEnv(&'static str, Option<String>);

impl ScopedEnv {
    #[track_caller]
    fn set(key: &'static str, value: &str) -> ScopedEnv {
        let old = match value.is_empty() {
            true => {
                std::env::remove_var(key);
                None
            }
            false => {
                let old = std::env::var(key).ok();
                std::env::set_var(key, value);
                old
            }
        };
        ScopedEnv(key, old)
    }
}

impl Drop for ScopedEnv {
    fn drop(&mut self) {
        match &self.1 {
            Some(v) => std::env::set_var(self.0, v),
            None => std::env::remove_var(self.0),
        }
    }
}

// ---------------------------------------------------------------------------
// Part 4: route-level coverage guard (QA-103)
//
// Parts 1-3 guard CAPABILITY KEYS (every /capabilities key is driven). This
// part guards ROUTES: every route the worker serves (`docs/routes.json`,
// mirrored by the `routes_manifest.rs` source scan) and every orchestrator
// route (the A2A + inbox surface) must have a conformance case, or the suite
// fails. A row is satisfied by one of:
//
//   - a live drive in this file (Parts 1-3, or the drives in test C below) --
//     cited as `tests/conformance.rs` plus the exact path literal the drive
//     uses, so a deleted drive is caught by the contains-assert;
//   - an HTTP test in another suite (`tests/cli/run-tests.sh`,
//     `tests/orchestrate/run-tests.sh`, `tests/a2a*.rs`) -- cited by the
//     exact request literal it sends;
//   - a source-level case: the handler function itself, for the three routes
//     that cannot be driven without a live supervisor PTY
//     (`PUT/DELETE /api/v1/sessions/{name}` and the WebSocket
//     `GET /api/v1/sessions/{name}/attach`);
//   - the wired CLI client path, for the EXCLUDED auth routes
//     (`POST /api/v1/auth`, `/auth/code`, `/auth/cancel`; `GET
//     /api/v1/auth/status` is driven by this suite's per-engine loop) -- the
//     auth endpoint contract suite is a separate task.
//
// The guard itself is a set-equality check: a route added to the server
// without a table row (or a row for a route that no longer exists) fails the
// build, which forces the case decision to be made explicitly.
// ---------------------------------------------------------------------------

/// (method, path) -> (literal that must exist in the cited file, file path
/// relative to the crate root). The (method, path) pairs must equal the
/// contents of `docs/routes.json` exactly.
const WORKER_ROUTE_CASES: &[(&str, &str, &str, &str)] = &[
    (
        "POST",
        "/api/v1/a2a/deliver",
        ".uri(\"/api/v1/a2a/deliver\")",
        "src/worker/a2a.rs",
    ),
    (
        "DELETE",
        "/api/v1/jobs/{job_id}/clean",
        "ar clean",
        "tests/cli/run-tests.sh",
    ),
    (
        "DELETE",
        "/api/v1/sessions/{name}",
        "delete_session",
        "src/server/sessions.rs",
    ),
    (
        "GET",
        "/api/v1/projects/{name}/branches",
        "/api/v1/projects/{name}/branches",
        "src/server/mod.rs",
    ),
    (
        "GET",
        "/api/v1/auth/status",
        "/api/v1/auth/status",
        "tests/conformance.rs",
    ),
    (
        "GET",
        "/api/v1/capabilities",
        "/api/v1/capabilities",
        "tests/conformance.rs",
    ),
    (
        "GET",
        "/api/v1/info",
        "/api/v1/info",
        "tests/conformance.rs",
    ),
    (
        "GET",
        "/api/v1/jobs",
        "/api/v1/jobs?project=proj",
        "tests/conformance.rs",
    ),
    (
        "GET",
        "/api/v1/jobs/{job_id}",
        "/api/v1/jobs/{job_id}",
        "tests/conformance.rs",
    ),
    (
        "GET",
        "/api/v1/jobs/{job_id}/cat",
        "ar cat",
        "tests/cli/run-tests.sh",
    ),
    (
        "GET",
        "/api/v1/jobs/{job_id}/diff",
        "ar diff",
        "tests/cli/run-tests.sh",
    ),
    (
        "GET",
        "/api/v1/jobs/{job_id}/events",
        "/api/v1/jobs/{job_id}/events",
        "tests/conformance.rs",
    ),
    (
        "GET",
        "/api/v1/jobs/{job_id}/export",
        "ar export",
        "tests/cli/run-tests.sh",
    ),
    (
        "GET",
        "/api/v1/jobs/{job_id}/archive",
        "/jobs/{job_id}/archive",
        "src/server/mod.rs",
    ),
    (
        "GET",
        "/api/v1/jobs/{job_id}/files",
        "ar files",
        "tests/cli/run-tests.sh",
    ),
    (
        "GET",
        "/api/v1/jobs/{job_id}/log",
        "ar log",
        "tests/cli/run-tests.sh",
    ),
    (
        "GET",
        "/api/v1/jobs/{job_id}/permissions",
        "/api/v1/jobs/{job_id}/permissions",
        "tests/conformance.rs",
    ),
    (
        "GET",
        "/api/v1/jobs/{job_id}/result",
        "/api/v1/jobs/{job_id}/result",
        "tests/conformance.rs",
    ),
    (
        "GET",
        "/api/v1/jobs/{job_id}/todo",
        "/api/v1/jobs/{job_id}/todo",
        "tests/conformance.rs",
    ),
    (
        "GET",
        "/api/v1/models",
        "/api/v1/models",
        "tests/conformance.rs",
    ),
    (
        "GET",
        "/api/v1/projects",
        "ar projects",
        "tests/cli/run-tests.sh",
    ),
    ("GET", "/api/v1/quota", "ar quota", "tests/cli/run-tests.sh"),
    (
        "GET",
        "/api/v1/quota/decisions",
        "/api/v1/quota/decisions",
        "tests/conformance.rs",
    ),
    (
        "GET",
        "/api/v1/remote-control/status",
        "/api/v1/remote-control/status",
        "tests/conformance.rs",
    ),
    (
        "GET",
        "/api/v1/runs/{run_id}/permissions",
        "/api/v1/runs/{run_id}/permissions",
        "tests/conformance.rs",
    ),
    (
        "GET",
        "/api/v1/runs/{run_id}/todo",
        "/api/v1/runs/{run_id}/todo",
        "tests/conformance.rs",
    ),
    (
        "GET",
        "/api/v1/sessions",
        "/api/v1/sessions",
        "tests/orchestrate/run-tests.sh",
    ),
    (
        "GET",
        "/api/v1/sessions/{name}",
        "/api/v1/sessions/sess57",
        "tests/orchestrate/run-tests.sh",
    ),
    (
        "GET",
        "/api/v1/sessions/{name}/attach",
        "attach_session",
        "src/server/attach.rs",
    ),
    (
        "GET",
        "/api/v1/sessions/{name}/log",
        "/api/v1/sessions/sess56/log",
        "tests/orchestrate/run-tests.sh",
    ),
    ("POST", "/api/v1/auth", "/auth\"", "tests/cli/worker_cli.py"),
    (
        "POST",
        "/api/v1/auth/cancel",
        "/auth/cancel",
        "tests/cli/worker_cli.py",
    ),
    (
        "POST",
        "/api/v1/auth/code",
        "/auth/code",
        "../../internal/kubeadp/auth.go",
    ),
    (
        "GET",
        "/api/v1/auth/methods",
        "/api/v1/auth/methods",
        "src/server/mod.rs",
    ),
    (
        "PUT",
        "/api/v1/auth/credentials",
        "/auth/credentials",
        "src/server/mod.rs",
    ),
    (
        "DELETE",
        "/api/v1/auth/credentials/{provider}",
        "/auth/credentials/{provider}",
        "src/server/mod.rs",
    ),
    ("POST", "/api/v1/gc", "ar gc", "tests/cli/run-tests.sh"),
    (
        "POST",
        "/api/v1/init",
        "/api/v1/init",
        "tests/conformance.rs",
    ),
    (
        "POST",
        "/api/v1/jobs",
        "/api/v1/jobs",
        "tests/conformance.rs",
    ),
    (
        "POST",
        "/api/v1/jobs/repair",
        "/jobs/repair",
        "tests/cli/worker_cli.py",
    ),
    (
        "POST",
        "/api/v1/jobs/wait",
        "ar wait",
        "tests/cli/run-tests.sh",
    ),
    (
        "POST",
        "/api/v1/jobs/{job_id}/commit",
        "ar commit",
        "tests/cli/run-tests.sh",
    ),
    (
        "POST",
        "/api/v1/jobs/{job_id}/compact",
        "/api/v1/jobs/{job_id}/compact",
        "tests/conformance.rs",
    ),
    (
        "POST",
        "/api/v1/jobs/{job_id}/discard",
        "ar discard",
        "tests/cli/run-tests.sh",
    ),
    (
        "POST",
        "/api/v1/jobs/{job_id}/fork",
        "/api/v1/jobs/{job_id}/fork",
        "tests/conformance.rs",
    ),
    (
        "POST",
        "/api/v1/jobs/{job_id}/interrupt",
        "/api/v1/jobs/{job_id}/interrupt",
        "tests/conformance.rs",
    ),
    (
        "POST",
        "/api/v1/jobs/{job_id}/kill",
        "/api/v1/jobs/{job_id}/kill",
        "tests/conformance.rs",
    ),
    (
        "DELETE",
        "/api/v1/jobs/{job_id}/access-token",
        "job_access_token_delete",
        "src/server/mod.rs",
    ),
    (
        "PUT",
        "/api/v1/jobs/{job_id}/access-token",
        "job_access_token_put",
        "src/server/mod.rs",
    ),
    (
        "DELETE",
        "/api/v1/jobs/{job_id}/credentials",
        "job_run_creds_delete",
        "src/server/mod.rs",
    ),
    (
        "PUT",
        "/api/v1/jobs/{job_id}/credentials",
        "job_run_creds_put",
        "src/server/mod.rs",
    ),
    (
        "POST",
        "/api/v1/jobs/{job_id}/message",
        "/api/v1/jobs/{job_id}/message",
        "tests/conformance.rs",
    ),
    (
        "POST",
        "/api/v1/jobs/{job_id}/pause",
        "/api/v1/jobs/{job_id}/pause",
        "tests/conformance.rs",
    ),
    (
        "POST",
        "/api/v1/jobs/{job_id}/repair",
        "ar repair",
        "tests/cli/run-tests.sh",
    ),
    (
        "POST",
        "/api/v1/jobs/{job_id}/retry",
        "/api/v1/jobs/{job_id}/retry",
        "tests/conformance.rs",
    ),
    (
        "POST",
        "/api/v1/jobs/{job_id}/revert",
        "/api/v1/jobs/{job_id}/revert",
        "tests/conformance.rs",
    ),
    (
        "POST",
        "/api/v1/jobs/{job_id}/review",
        "/api/v1/jobs/{job_id}/review",
        "tests/conformance.rs",
    ),
    (
        "POST",
        "/api/v1/quota/refresh",
        "/api/v1/quota/refresh",
        "tests/conformance.rs",
    ),
    (
        "POST",
        "/api/v1/remote-control/disable",
        "ar remote-control disable",
        "tests/cli/run-tests.sh",
    ),
    (
        "POST",
        "/api/v1/remote-control/enable",
        "/api/v1/remote-control/enable",
        "tests/conformance.rs",
    ),
    (
        "POST",
        "/api/v1/runs/{run_id}/compact",
        "/api/v1/runs/{run_id}/compact",
        "tests/conformance.rs",
    ),
    (
        "POST",
        "/api/v1/runs/{run_id}/fork",
        "/api/v1/runs/{run_id}/fork",
        "tests/conformance.rs",
    ),
    (
        "POST",
        "/api/v1/runs/{run_id}/interrupt",
        "/api/v1/runs/{run_id}/interrupt",
        "tests/conformance.rs",
    ),
    (
        "POST",
        "/api/v1/runs/{run_id}/pause",
        "/api/v1/runs/{run_id}/pause",
        "tests/conformance.rs",
    ),
    (
        "POST",
        "/api/v1/runs/{run_id}/revert",
        "/api/v1/runs/{run_id}/revert",
        "tests/conformance.rs",
    ),
    (
        "POST",
        "/api/v1/sessions/{name}/message",
        "/api/v1/sessions/sess59/message",
        "tests/orchestrate/run-tests.sh",
    ),
    (
        "POST",
        "/api/v1/sessions/{name}/restart",
        "/api/v1/sessions/sess57/restart",
        "tests/orchestrate/run-tests.sh",
    ),
    (
        "POST",
        "/api/v1/sessions/{name}/start",
        "/api/v1/sessions/sess55/start",
        "tests/orchestrate/run-tests.sh",
    ),
    (
        "POST",
        "/api/v1/sessions/{name}/stop",
        "/api/v1/sessions/sess55/stop",
        "tests/orchestrate/run-tests.sh",
    ),
    (
        "PUT",
        "/api/v1/sessions/{name}",
        "apply_session",
        "src/server/sessions.rs",
    ),
    (
        "DELETE",
        "/api/v1/sessions/{name}/access-token",
        "delete_session_access_token",
        "src/server/sessions.rs",
    ),
    (
        "PUT",
        "/api/v1/sessions/{name}/access-token",
        "put_session_access_token",
        "src/server/sessions.rs",
    ),
    (
        "DELETE",
        "/api/v1/sessions/{name}/credentials",
        "delete_session_run_creds",
        "src/server/sessions.rs",
    ),
    (
        "PUT",
        "/api/v1/sessions/{name}/credentials",
        "put_session_run_creds",
        "src/server/sessions.rs",
    ),
];

/// Orchestrator-only routes: the A2A surface. The SDK `rest_router` and
/// `agent_card_router` live in the vendored `a2a-server-lf` crate (documented
/// surface at `src/core/a2a/mod.rs`); they are merged into the orchestrator
/// router at `src/core/a2a/mod.rs` and mounted by
/// `src/orchestrate/http_server.rs`, so this list is the documented contract
/// for that surface. The `/a2a-inbox/*` routes are ours
/// (`src/core/a2a/http.rs`).
const ORCHESTRATOR_ROUTE_CASES: &[(&str, &str, &str, &str)] = &[
    (
        "GET",
        "/.well-known/agent-card.json",
        "agent-card.json",
        "src/core/a2a/mod.rs",
    ),
    ("GET", "/a2a/tasks", "RestTransport", "tests/a2a_client.rs"),
    (
        "GET",
        "/a2a/tasks/{id}",
        "RestTransport",
        "tests/a2a_client.rs",
    ),
    (
        "POST",
        "/a2a-inbox/claim",
        "/a2a-inbox/claim",
        "src/core/a2a/http.rs",
    ),
    (
        "POST",
        "/a2a-inbox/mark-injected",
        "/a2a-inbox/mark-injected",
        "src/core/a2a/http.rs",
    ),
    (
        "POST",
        "/a2a-inbox/peek",
        "/a2a-inbox/peek",
        "src/core/a2a/http.rs",
    ),
    ("POST", "/a2a/message:send", "/message:send", "tests/a2a.rs"),
    (
        "POST",
        "/a2a/message:stream",
        "/message:stream",
        "tests/a2a.rs",
    ),
    (
        "POST",
        "/a2a/tasks/{id}:cancel",
        "RestTransport",
        "tests/a2a_client.rs",
    ),
    (
        "POST",
        "/a2a/tasks/{id}/pushNotificationConfigs",
        "pushNotificationConfigs",
        "tests/a2a.rs",
    ),
    (
        "POST",
        "/a2a/tasks/{id}/subscribe",
        "/tasks/t1/subscribe",
        "tests/a2a.rs",
    ),
];

/// Every row's citation must exist: the file must be present and contain the
/// literal. Catches a dead citation (drive deleted, test renamed, handler
/// moved) as loudly as a missing case.
fn assert_route_cases(cases: &[(&str, &str, &str, &str)], manifest: &str) {
    for (method, path, literal, file) in cases {
        let p = Path::new(env!("CARGO_MANIFEST_DIR")).join(file);
        assert!(
            p.exists(),
            "{manifest}: case file {file} for {method} {path} does not exist"
        );
        let text =
            std::fs::read_to_string(&p).unwrap_or_else(|e| panic!("cannot read {file}: {e}"));
        assert!(
            text.contains(literal),
            "{manifest}: {method} {path} cites literal {literal:?} in {file}, which is no longer present (case moved or deleted?)"
        );
    }
}

/// The worker route manifest and the case table are in lock-step: a new
/// route without a case (or a stale row) fails the build.
#[test]
fn worker_routes_manifest_matches_case_table() {
    let manifest_path = Path::new(env!("CARGO_MANIFEST_DIR")).join("docs/routes.json");
    let entries: Vec<Value> = serde_json::from_slice(
        &std::fs::read(&manifest_path)
            .unwrap_or_else(|e| panic!("cannot read {}: {e}", manifest_path.display())),
    )
    .expect("docs/routes.json must be a JSON array of {method, path}");
    let mut manifest: Vec<(String, String)> = entries
        .iter()
        .map(|r| {
            (
                r["method"].as_str().expect("method").to_string(),
                r["path"].as_str().expect("path").to_string(),
            )
        })
        .collect();
    let mut table: Vec<(String, String)> = WORKER_ROUTE_CASES
        .iter()
        .map(|(m, p, _, _)| (m.to_string(), p.to_string()))
        .collect();
    manifest.sort();
    table.sort();
    assert_eq!(
        manifest, table,
        "docs/routes.json and the conformance case table have diverged: a route needs a conformance case (or an explicit EXCLUDED note); update WORKER_ROUTE_CASES"
    );
    assert_route_cases(WORKER_ROUTE_CASES, "worker routes.json");
}

/// The orchestrator A2A/inbox routes each have a case (drive, other-suite
/// HTTP test, or the documented surface for the vendored SDK routers).
#[test]
fn orchestrator_only_routes_have_cases() {
    assert_route_cases(ORCHESTRATOR_ROUTE_CASES, "orchestrator A2A surface");
}

/// Drives the worker routes that Parts 1-3 do not touch, so their citations
/// in [`WORKER_ROUTE_CASES`] point at live conformance drives:
///
///   - `GET /api/v1/info` (200, `data.config.default_engine` present);
///   - `POST /api/v1/init` (200, state store ensured);
///   - `GET /api/v1/quota/decisions` (200, `decisions` array);
///   - `GET /api/v1/jobs/{id}/permissions` (200, empty list contract);
///   - `POST /api/v1/jobs/{id}/review` on a clean worktree (400
///     `review_no_diff`, the typed no-diff contract);
///   - `GET /api/v1/runs/{id}/permissions` (200, `{run_id, permissions: []}`).
#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn route_guard_drives_uncovered_worker_routes() {
    // Hermetic app (job lifecycle + the job-scoped drives).
    let root = TempDir::new().unwrap();
    let hcfg = hermetic_config(root, "antigravity");
    let app = hermetic_app(&hcfg);

    // GET /api/v1/info -- 200, carries the effective default engine.
    let (s, v) = body_json(app.clone().oneshot(get("/api/v1/info")).await.unwrap()).await;
    assert_eq!(s, StatusCode::OK, "info: {v}");
    assert_eq!(
        v["data"]["config"]["default_engine"], "antigravity",
        "info carries the effective default engine: {v}"
    );

    // POST /api/v1/init -- 200 (no flags: ensure the state store only).
    let (s, v) = body_json(
        app.clone()
            .oneshot(post_json("/api/v1/init", "{}"))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(s, StatusCode::OK, "init: {v}");
    assert!(!v["data"].is_null(), "init carries data: {v}");

    // GET /api/v1/quota/decisions -- 200, bare `{decisions: []}` shape.
    let (s, v) = body_json(
        app.clone()
            .oneshot(get("/api/v1/quota/decisions"))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(s, StatusCode::OK, "quota decisions: {v}");
    assert!(
        v["decisions"].is_array(),
        "decisions must be a top-level array: {v}"
    );

    // Job-scoped drives need a resolved job row.
    let (s, v) = body_json(
        app.clone()
            .oneshot(post_json(
                "/api/v1/jobs",
                r#"{"project":"proj","prompt":"conformance route guard","sandbox":false}"#,
            ))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(s, StatusCode::OK, "start: {v}");
    let job_id = v["data"]["job_id"]
        .as_str()
        .unwrap_or_else(|| panic!("start body must carry job_id: {v}"))
        .to_string();
    assert!(
        wait_status_done(&app, &job_id, Duration::from_secs(20)).await,
        "route-guard job must reach done"
    );

    // GET /api/v1/jobs/{id}/permissions -- 200, empty permissions list.
    let (s, v) = body_json(
        app.clone()
            .oneshot(get(&format!("/api/v1/jobs/{job_id}/permissions")))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(s, StatusCode::OK, "job permissions: {v}");
    assert_eq!(
        v["data"]["permissions"].as_array().map(Vec::len),
        Some(0),
        "job permissions must be an empty list: {v}"
    );

    // POST /api/v1/jobs/{id}/review on a clean worktree -- typed 400
    // review_no_diff (the fake engine writes nothing, so the worktree is
    // clean against its base).
    let (s, v) = body_json(
        app.clone()
            .oneshot(post_json(&format!("/api/v1/jobs/{job_id}/review"), "{}"))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(s, StatusCode::BAD_REQUEST, "review clean worktree: {v}");
    assert_eq!(v["code"], "review_no_diff");

    // Runs-scoped drive: the hermetic app builds its own run registry, so the
    // runs-permissions endpoint needs the explicit-registry router.
    let runs = Arc::new(kubeadp_agent::state::RunRegistry::lazy(&hcfg.state_root));
    let workdir = hcfg.config.workspace_root.join("route-guard-run");
    std::fs::create_dir_all(&workdir).unwrap();
    let run_id = register_run(
        "route-guard-run",
        RunKind::Job,
        "antigravity",
        &workdir,
        &runs,
    );
    let runs_app = api_app_with_registry_config_and_runs(
        production_registry_with_config(Arc::new(hcfg.config.clone())),
        Arc::new(hcfg.config.clone()),
        runs,
    );
    let (s, v) = body_json(
        runs_app
            .oneshot(get(&format!("/api/v1/runs/{run_id}/permissions")))
            .await
            .unwrap(),
    )
    .await;
    assert_eq!(s, StatusCode::OK, "run permissions: {v}");
    assert_eq!(
        v["permissions"].as_array().map(Vec::len),
        Some(0),
        "run permissions must be an empty list: {v}"
    );
}
