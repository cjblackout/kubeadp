//! `core`: the job-execution engine (all of the former `agent-core` crate).
//!
//! This is the ONLY execution engine in the system. It owns:
//! - the job state store (`state.sqlite`) and log files,
//! - git worktree lifecycle (`<workspace>/<jobs_dir_name>/<project>/<job-id>`,
//!   outside the project checkout),
//! - the job monitor (`runner::run_internal_runner`), which runs on an
//!   in-process OS thread spawned by [`runner::launch_background_job`],
//! - hindsight recall/retain integration and antigravity conversation cleanup,
//! - the uniform [`output::CommandOutput`] contract that both the
//!   `agent-run` CLI shim (which renders it) and the `agent-run-api`
//!   server (which returns it as JSON) build on.
//!
//! The axum-based HTTP API server (`core::server`) that the `orchestrate` and
//! `worker` roles re-export lives in this module behind the `server` cargo
//! feature, so the `cli` module (which does not serve HTTP) stays free of the
//! HTTP dependency tree.

pub mod a2a_live;
pub mod access_token;
pub mod activity;
pub mod antigravity_cleanup;
pub mod antigravity_conversations;
pub mod antigravity_home;
pub mod args;
pub mod auth;
pub mod backoff;
pub mod commands;
pub mod compacting;
pub mod config;
pub mod contexts;
pub mod crypto;
pub mod error;
pub mod git;
pub mod hindsight;
#[cfg(test)]
pub mod hindsight_mock;
pub mod hindsight_queue;
pub mod hindsight_session;
pub mod instructions;
pub mod job;
pub mod job_data;
pub mod max_runtime;
pub mod migrations;
pub mod output;
pub mod program;
pub mod proxy;
pub mod pty;
pub mod quota;
pub mod reaper;
pub mod redact;
pub mod repos;
pub mod reposync;
pub mod run_creds;
pub mod run_home;
pub mod run_settings;
pub mod runner;
pub mod source;
pub mod spawn;
pub mod storage_usage;
pub mod workspace_layout;

/// Normalises stored engine identifiers (e.g. `"agy"` -> `"antigravity"`, `"claude"` -> `"claude-code"`).
pub fn normalize_engine(engine: &str) -> &str {
    match engine {
        "agy" => "antigravity",
        "claude" => "claude-code",
        _ => engine,
    }
}

/// Returns the human-readable display name for an engine identifier.
pub fn engine_display_name(engine: &str) -> &str {
    match engine {
        "antigravity" => "Antigravity",
        "opencode" => "OpenCode",
        "claude-code" => "Claude Code",
        other => other,
    }
}

#[cfg(feature = "server")]
pub mod server;

#[cfg(feature = "a2a")]
pub mod a2a;

/// Shared process-wide mutex for unit tests that mutate or depend on
/// process-global environment variables (`std::env::set_var` / `remove_var`).
#[cfg(test)]
pub fn lock_test_env() -> std::sync::MutexGuard<'static, ()> {
    crate::test_env_lock()
}
