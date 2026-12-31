//! Instruction-file hierarchy (stream 6,): per-run instruction files
//! for both engines, layered global -> per-session/per-project.
//!
//! A run (a session on the orchestrator, a job on the worker) materialises
//! the *same* instruction text into each engine's own file, so one operator
//! edit feeds claude and antigravity alike:
//!
//! - claude reads the global `~/.claude/CLAUDE.md` and the per-session
//!   `CLAUDE.md` in the run's working directory,
//! - antigravity reads the global `<antigravity-home>/.gemini/config/AGENTS.md`
//!   (the config file that already holds the MCP configuration) and the
//!   per-session `GEMINI.md` in the run's working directory,
//! - opencode reads the global `~/.config/opencode/AGENTS.md` and the
//!   per-session `AGENTS.md` in the run's working directory (opencode
//!   auto-loads `AGENTS.md` walking up from the working directory, and also
//!   loads the global user `AGENTS.md`).
//!
//! The engine files may also carry *user* content that is not managed by the
//! agent (the antigravity `AGENTS.md` doubles as the MCP configuration file, and the
//! worker's antigravity home is persistent and shared by every job). The agent
//! therefore writes only a *managed block* — delimited by the
//! [`BLOCK_BEGIN`]/[`BLOCK_END`] marker lines — and every run *replaces* that
//! block (or removes it when no level exists), leaving all other content of
//! the file untouched. This keeps the materialisation idempotent (the same
//! inputs leave the file byte-identical) and project-safe (two different
//! projects in sequence never see each other's text).
//!
//! ## Hierarchy (design 6.1)
//!
//! Merge order, highest wins last: **global -> per-session**. For a session
//! the per-session text is the private mounted `instructions_file` of that
//! session (or `<sessions-dir>/<session>.md`); for a worker job it is
//! `<sessions-dir>/<project>.md`, derived from `meta.project`.
//!
//! Content rules are enforced by the SPEC (§9.2 / the hierarchy section): a
//! per-level file may contain *rules only* -- no dates, no task ids, no
//! incident stories. The hierarchy is additive: later files append their
//! rules; they never replace a lower level.
//!
//! ## Read semantics (design 6.2)
//!
//! A **missing** configured instruction file is logged once (info) at run
//! start and skipped. A path that **exists but cannot be read** (a directory,
//! or a file without read permission) is an ERROR log line but never a start
//! failure: the run continues without that level.
//!
//! ## Witness files (design 6.3)
//!
//! Materialisation rewrites the engine's witness file on every run start (the
//! mounted sources are read again each time; the targets are written
//! read-only to the sandbox — the sandbox allows the runtime paths below).
//! Only the managed block (see [`BLOCK_BEGIN`]) is rewritten; user content
//! outside it is preserved.
//! The **legacy** per-project `memory_file` keeps working unchanged when the
//! new per-session file is absent; the new per-session file takes precedence
//! when present.
//!
//! This module is part of `core` (which must compile without the `server`
//! feature) and therefore contains its own small git helpers for the
//! tracked-`CLAUDE.md` refusal and the `.git/info/exclude` entry, mirroring
//! `orchestrate::memory` (the layer boundary forbids importing it here).

use std::io::Write;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::Mutex;

/// Process-wide sequence number making every temp file name unique per call
/// (together with the pid), so concurrent materialisation in the same process
/// can never share a temp file.
static TMP_SEQ: AtomicU64 = AtomicU64::new(0);
/// Serialises the read-splice-write of the witness files inside the process
/// so concurrent sessions cannot lose each other's edits.
static MANAGED_WRITE_LOCK: Mutex<()> = Mutex::new(());

/// Environment variable selecting the global instructions file
/// (design 6.2: `[common] instructions_file`).
pub const INSTRUCTIONS_FILE_ENV: &str = "KUBEADP_INSTRUCTIONS_FILE";
/// Default global instructions file (ConfigMap-mounted).
pub const DEFAULT_GLOBAL_INSTRUCTIONS: &str = "/etc/kubeadp-agent/instructions/global.md";
/// Environment variable overriding the directory that holds the per-session
/// / per-project instruction files (design 6.2; env-only, mirrors
/// `KUBEADP_INSTRUCTIONS_FILE`).
pub const SESSIONS_DIR_ENV: &str = "KUBEADP_INSTRUCTIONS_SESSIONS_DIR";
/// Default directory for the per-session / per-project instruction files.
pub const DEFAULT_SESSIONS_INSTRUCTIONS_DIR: &str = "/etc/kubeadp-agent/instructions/sessions";

/// Marker delimiting the managed block written into the engine witness files
/// (the antigravity `AGENTS.md` and, when present, a `CLAUDE.md` that already holds
/// user content). Every materialisation replaces the region between the
/// markers (inclusive) or removes it entirely; content outside the markers is
/// never touched.
pub const BLOCK_BEGIN: &str = "<!-- kubeadp-agent instructions: begin -->";
/// Closing marker of the managed block; see [`BLOCK_BEGIN`].
pub const BLOCK_END: &str = "<!-- kubeadp-agent instructions: end -->";

/// Resolution of one instruction level.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ReadOutcome {
    /// The level is not configured at all.
    None,
    /// The level is configured but the path does not exist; `path` is the
    /// configured path (for one INFO log line at start).
    Missing(PathBuf),
    /// The level is configured and readable; `path` is the file and `text`
    /// its content.
    Content { path: PathBuf, text: String },
    /// The level is configured but cannot be read (directory, permission
    /// denied, ...); `reason` explains. This is an ERROR log line, never a
    /// start failure.
    Unreadable { path: PathBuf, reason: String },
}

/// The absolute path of the global instructions file:
/// `KUBEADP_INSTRUCTIONS_FILE` if set (and not blank), else the default.
pub fn global_instructions_path() -> PathBuf {
    std::env::var(INSTRUCTIONS_FILE_ENV)
        .map(|v| v.trim().to_string())
        .ok()
        .filter(|v| !v.is_empty())
        .map(PathBuf::from)
        .unwrap_or_else(|| PathBuf::from(DEFAULT_GLOBAL_INSTRUCTIONS))
}

/// The absolute path of the per-session instructions file for `name`:
/// `<sessions-dir>/<name>.md`. An explicit session `instructions_file`
/// overrides this; see [`per_session_path`].
pub fn session_instructions_path(name: &str) -> PathBuf {
    sessions_dir().join(format!("{name}.md"))
}

/// The absolute path of the per-project instructions file for a worker job on
/// `project`: `<sessions-dir>/<project>.md` (the per-session analog; there is
/// no per-job configuration, design 6.5).
pub fn project_instructions_path(project: &str) -> PathBuf {
    sessions_dir().join(format!("{project}.md"))
}

/// The per-session instructions directory:
/// `KUBEADP_INSTRUCTIONS_SESSIONS_DIR` if set (and not blank), else the
/// default `/etc/kubeadp-agent/instructions/sessions`.
pub fn sessions_dir() -> PathBuf {
    std::env::var(SESSIONS_DIR_ENV)
        .map(|v| v.trim().to_string())
        .ok()
        .filter(|v| !v.is_empty())
        .map(PathBuf::from)
        .unwrap_or_else(|| PathBuf::from(DEFAULT_SESSIONS_INSTRUCTIONS_DIR))
}

/// The per-session instructions path for a session: an explicit
/// `instructions_file` wins, else `<sessions-dir>/<name>.md`.
pub fn per_session_path(explicit: Option<&Path>, name: &str) -> PathBuf {
    explicit
        .map(PathBuf::from)
        .unwrap_or_else(|| session_instructions_path(name))
}

/// Reads one instruction level, applying the design 6.2 semantics: `None`
/// when unconfigured, `Missing` for a configured-but-absent path,
/// `Unreadable` (never an error) for a path that exists but cannot be read,
/// `Content` otherwise. `path` is always the path that was examined.
pub fn read(path: &Path) -> ReadOutcome {
    if path.as_os_str().is_empty() {
        return ReadOutcome::None;
    }
    let meta = match std::fs::metadata(path) {
        Ok(m) => m,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => {
            return ReadOutcome::Missing(path.to_path_buf());
        }
        Err(e) => {
            return ReadOutcome::Unreadable {
                path: path.to_path_buf(),
                reason: e.to_string(),
            }
        }
    };
    if !meta.is_file() {
        return ReadOutcome::Unreadable {
            path: path.to_path_buf(),
            reason: "not a regular file".to_string(),
        };
    }
    match std::fs::read_to_string(path) {
        Ok(text) => ReadOutcome::Content {
            path: path.to_path_buf(),
            text,
        },
        Err(e) => ReadOutcome::Unreadable {
            path: path.to_path_buf(),
            reason: e.to_string(),
        },
    }
}

/// Outcome of one materialisation call (a single run start).
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum MaterializeOutcome {
    /// Nothing materialised (no change to any witness file: no levels and no
    /// stale managed block to remove).
    Noop,
    /// At least one witness file was changed (a managed block written or
    /// removed).
    Written,
}

/// Materialises the full hierarchy for a run on an engine.
///
/// `engine` is a registered engine id (`"antigravity"`, `"claude-code"`, `"opencode"`);
/// an unregistered id falls back to `"antigravity"`, the job role default (a `None`
/// job row is antigravity by the legacy-row convention). `home` is the effective run home
/// (the process `HOME` for a trusted run, the `<sandbox-home>` path the way
/// the sandbox exposes it for a sandboxed run). `workdir` is the run's
/// working directory. `global_text`/`per_session_text` are the already-read
/// hierarchy levels (see [`read`]).
///
/// Each witness file is written as a **managed block** (see [`BLOCK_BEGIN`]):
/// the levels present are rendered into the block (in hierarchy order), the
/// block is replaced on every run and removed when no level is present, and
/// any user content outside the block is left untouched. The materialisation
/// is therefore idempotent and project-safe.
///
/// Returns `(outcome, log_lines)` where `log_lines` are the messages the
/// caller logs through its own channel (`log_event` for sessions,
/// `append_to_log_file` for jobs). Errors are never fatal: they become
/// `ERROR:` log lines exactly like the design requires.
pub fn materialize(
    engine: &str,
    home: &Path,
    workdir: &Path,
    global_text: Option<(PathBuf, String)>,
    per_session_text: Option<(PathBuf, String)>,
) -> (MaterializeOutcome, Vec<String>) {
    let mut log: Vec<String> = Vec::new();
    let core_config = crate::core::config::Config::load().unwrap_or_default();
    let registry = crate::engine::EngineRegistry::with_builtin(&core_config);
    let written = if let Ok(eng) = registry.resolve(crate::engine::RunKind::Job, Some(engine), None)
    {
        eng.materialize_instructions(home, workdir, global_text, per_session_text, &mut log)
    } else if let Ok(eng) = registry.resolve(crate::engine::RunKind::Session, Some(engine), None) {
        eng.materialize_instructions(home, workdir, global_text, per_session_text, &mut log)
    } else {
        materialize_antigravity(home, workdir, global_text, per_session_text, &mut log)
    };
    let outcome = if written {
        MaterializeOutcome::Written
    } else {
        MaterializeOutcome::Noop
    };
    (outcome, log)
}

/// Materialises the claude witness files: the global `~/.claude/CLAUDE.md` and
/// the per-session `CLAUDE.md` in `workdir`. Each holds a managed block (see
/// [`BLOCK_BEGIN`]) so user content outside the block is kept; the workdir
/// file is excluded via `.git/info/exclude` (a tracked `CLAUDE.md` is never
/// touched).
pub fn materialize_claude_code(
    home: &Path,
    workdir: &Path,
    global_text: Option<(PathBuf, String)>,
    per_session_text: Option<(PathBuf, String)>,
    log: &mut Vec<String>,
) -> bool {
    let mut written = false;
    // Global level -> ~/.claude/CLAUDE.md (a managed block; user content outside
    // the block is kept, the block is replaced each run or removed when absent).
    let global_target = home.join(".claude").join("CLAUDE.md");
    let global_src = global_text.as_ref().map(|(s, _)| s.display().to_string());
    let global_inner = block_content(render_inner(global_text.iter()));
    let global_set = global_inner.is_some();
    match write_managed(&global_target, global_inner) {
        Ok(true) => {
            written = true;
            log.push(if global_set {
                format!(
                    "instructions: claude global written: {} -> {}",
                    global_src.as_deref().unwrap_or_default(),
                    global_target.display()
                )
            } else {
                format!(
                    "instructions: claude global managed block removed: {}",
                    global_target.display()
                )
            });
        }
        Ok(false) => {}
        Err(e) => log.push(format!(
            "ERROR: instructions: claude global write failed: {} (continuing without it)",
            e
        )),
    }
    // Per-session level -> <workdir>/CLAUDE.md (managed block, git-excluded; a
    // tracked CLAUDE.md is never touched).
    let per_target = workdir.join("CLAUDE.md");
    let per_src = per_session_text
        .as_ref()
        .map(|(s, _)| s.display().to_string());
    let per_inner = block_content(render_inner(per_session_text.iter()));
    let per_set = per_inner.is_some();
    match inject_entry(workdir, &per_target, &per_inner) {
        Ok(InjectOutcome::Written) => {
            written = true;
            log.push(if per_set {
                format!(
                    "instructions: claude per-session written: {} -> {}",
                    per_src.as_deref().unwrap_or_default(),
                    per_target.display()
                )
            } else {
                format!(
                    "instructions: claude per-session managed block removed: {}",
                    per_target.display()
                )
            });
        }
        Ok(InjectOutcome::Unchanged) => {}
        Ok(InjectOutcome::Tracked) => {
            log.push(format!(
                "instructions: per-session CLAUDE.md {} is tracked in the repository; not touched",
                per_target.display()
            ));
        }
        Err(e) => log.push(format!(
            "ERROR: instructions: claude per-session write failed: {} (continuing without it)",
            e
        )),
    }
    written
}

/// Materialises the antigravity witness files: the global
/// `<home>/.gemini/config/AGENTS.md` and the per-session `GEMINI.md` in
/// `workdir`. Each holds a managed block (see [`BLOCK_BEGIN`]) so user content
/// outside the block is kept; the workdir file is excluded via
/// `.git/info/exclude` (a tracked `GEMINI.md` is never touched). Writing only
/// the global level to the shared home file also cleans any legacy combined
/// block that previously included per-session text.
pub fn materialize_antigravity(
    home: &Path,
    workdir: &Path,
    global_text: Option<(PathBuf, String)>,
    per_session_text: Option<(PathBuf, String)>,
    log: &mut Vec<String>,
) -> bool {
    use crate::core::antigravity_home::{
        oversized_repo_rules, remove_prefixed_rule_files, remove_rule_files_from,
        repo_rule_warning_sentences, split_rule_chunks, FULL_SESSION_INSTRUCTIONS_FILENAME,
        REPO_WARNING_RULE_FILENAME, RULE_FRONTMATTER, SPLIT_GLOBAL_RULES_PREFIX,
        SPLIT_SESSION_RULES_PREFIX,
    };
    let max_bytes = crate::engine::antigravity::RULE_FILE_MAX_BYTES;
    let mut written = false;

    // Global level -> <home>/.gemini/config/AGENTS.md (managed block; user
    // content outside the block is kept, and any legacy combined block is
    // replaced with only the global level or removed when absent).
    // When the global block exceeds Antigravity's per-file limit, split it at
    // line endings into <home>/.gemini/config/rules/kubeadp-global-part-XX.md.
    let global_target = home.join(".gemini").join("config").join("AGENTS.md");
    let rules_dir = home.join(".gemini").join("config").join("rules");
    let full_global_path = home.join(".gemini").join("kubeadp-global-full.md");
    let global_src = global_text.as_ref().map(|(s, _)| s.display().to_string());
    let global_inner = block_content(render_inner(global_text.iter()));
    let global_set = global_inner.is_some();

    let (global_block, global_split_note) = match global_inner {
        Some(ref inner) if render_block(inner).len() > max_bytes => {
            if let Err(e) = std::fs::create_dir_all(&rules_dir) {
                log.push(format!(
                    "ERROR: instructions: antigravity rules dir create failed: {} (falling back to single file)",
                    e
                ));
                (global_inner.clone(), None)
            } else {
                let _ = write_atomic(&full_global_path, inner.as_bytes());
                let chunk_budget = max_bytes.saturating_sub(RULE_FRONTMATTER.len());
                let chunks = split_rule_chunks(inner, chunk_budget);
                let mut ok = true;
                for (i, chunk) in chunks.iter().enumerate() {
                    let part =
                        rules_dir.join(format!("{SPLIT_GLOBAL_RULES_PREFIX}{:02}.md", i + 1));
                    let body = format!("{RULE_FRONTMATTER}{chunk}");
                    if let Err(e) = write_atomic(&part, body.as_bytes()) {
                        log.push(format!(
                            "ERROR: instructions: antigravity global split write failed: {}",
                            e
                        ));
                        ok = false;
                        break;
                    }
                }
                // Every part is replaced in one step and only surplus ones are
                // removed: another run may read them at this moment.
                remove_rule_files_from(&rules_dir, SPLIT_GLOBAL_RULES_PREFIX, chunks.len() + 1);
                if ok {
                    written = true;
                    let note = format!(
                        "Global instructions ({} bytes) exceed Antigravity's {}-byte per-file limit and were split in order into {} files under {} ({}01.md..{}{:02}.md). The complete file is at {}. If any part was omitted or truncated, read {} completely before starting.",
                        inner.len(),
                        max_bytes,
                        chunks.len(),
                        rules_dir.display(),
                        SPLIT_GLOBAL_RULES_PREFIX,
                        SPLIT_GLOBAL_RULES_PREFIX,
                        chunks.len(),
                        full_global_path.display(),
                        full_global_path.display()
                    );
                    (
                        Some(note.clone()),
                        Some(format!("split into {} parts", chunks.len())),
                    )
                } else {
                    (global_inner.clone(), None)
                }
            }
        }
        _ => {
            remove_prefixed_rule_files(&rules_dir, SPLIT_GLOBAL_RULES_PREFIX);
            let _ = std::fs::remove_file(&full_global_path);
            (global_inner, None)
        }
    };

    match write_managed(&global_target, global_block) {
        Ok(true) => {
            written = true;
            log.push(if global_set {
                match global_split_note {
                    Some(note) => format!(
                        "instructions: antigravity global written ({note}): {} -> {}",
                        global_src.as_deref().unwrap_or_default(),
                        global_target.display()
                    ),
                    None => format!(
                        "instructions: antigravity global written: {} -> {}",
                        global_src.as_deref().unwrap_or_default(),
                        global_target.display()
                    ),
                }
            } else {
                format!(
                    "instructions: antigravity global managed block removed: {}",
                    global_target.display()
                )
            });
        }
        Ok(false) => {}
        Err(e) => log.push(format!(
            "ERROR: instructions: antigravity global write failed: {} (continuing without it)",
            e
        )),
    }

    // Warn about oversized repository rule files without modifying them.
    let oversized = oversized_repo_rules(workdir);
    for (path, size) in &oversized {
        log.push(format!(
            "WARN: instructions: repository rule file {} is {} bytes (limit {} bytes); engine will truncate it",
            path.display(),
            size,
            max_bytes
        ));
    }
    let repo_warning = if oversized.is_empty() {
        None
    } else {
        Some(repo_rule_warning_sentences(&oversized))
    };

    // Per-session/per-project level -> <workdir>/GEMINI.md (managed block,
    // git-excluded; a tracked GEMINI.md is never touched).
    // Split files and tracked-GEMINI.md fallbacks live under
    // `<workdir>/.agents/rules/` so concurrent runs sharing the same `home`
    // never overwrite or see each other's parts.
    let per_target = workdir.join("GEMINI.md");
    let per_src = per_session_text
        .as_ref()
        .map(|(s, _)| s.display().to_string());
    let session_rules_dir = workdir.join(".agents").join("rules");
    let full_session_path = workdir
        .join(".agents")
        .join(FULL_SESSION_INSTRUCTIONS_FILENAME);
    let repo_warning_path = session_rules_dir.join(REPO_WARNING_RULE_FILENAME);
    // Files are removed only in the workdir itself, never behind a link.
    let clear_session_rules = || {
        if stays_in_workdir(workdir, &session_rules_dir) {
            remove_prefixed_rule_files(&session_rules_dir, SPLIT_SESSION_RULES_PREFIX);
            let _ = std::fs::remove_file(&full_session_path);
        }
    };
    let clear_repo_warning = || {
        if stays_in_workdir(workdir, &session_rules_dir) {
            let _ = std::fs::remove_file(&repo_warning_path);
        }
    };

    let mut combined_per = render_inner(per_session_text.iter());
    if let Some(ref warn_text) = repo_warning {
        if !combined_per.trim().is_empty() {
            combined_per.push_str("\n\n");
        }
        combined_per.push_str(warn_text);
    }

    let is_tracked = match is_entry_tracked(workdir, "GEMINI.md") {
        Ok(t) => t,
        Err(e) => {
            log.push(format!(
                "ERROR: instructions: antigravity GEMINI.md git check failed: {} (continuing without it)",
                e
            ));
            false
        }
    };

    if is_tracked {
        log.push(format!(
            "instructions: GEMINI.md {} is tracked in the repository and not touched; the instructions go to .agents/rules",
            per_target.display()
        ));
        // Deliver oversized repo rule warnings via <workdir>/.agents/rules/ so
        // they still reach the run without modifying the tracked GEMINI.md.
        if let Some(ref warn_text) = repo_warning {
            let body = format!("{RULE_FRONTMATTER}{warn_text}\n");
            match write_workdir_rule(
                workdir,
                &repo_warning_path,
                &format!(".agents/rules/{REPO_WARNING_RULE_FILENAME}"),
                body.as_bytes(),
            ) {
                Ok(()) => {
                    written = true;
                    log.push(format!(
                        "instructions: antigravity repo-rule warning written: {}",
                        repo_warning_path.display()
                    ));
                }
                Err(e) => log.push(format!(
                    "ERROR: instructions: antigravity repo-rule warning write failed: {}",
                    e
                )),
            }
        } else {
            clear_repo_warning();
        }
        // Deliver per-session instructions via <workdir>/.agents/rules/ so they
        // are not lost when the repository tracks GEMINI.md.
        let session_body = render_inner(per_session_text.iter());
        clear_session_rules();
        if !session_body.trim().is_empty() {
            let chunk_budget = max_bytes.saturating_sub(RULE_FRONTMATTER.len());
            let chunks = split_rule_chunks(&session_body, chunk_budget);
            let mut ok = true;
            if chunks.len() > 1 {
                if let Err(e) = write_workdir_rule(
                    workdir,
                    &full_session_path,
                    &format!(".agents/{FULL_SESSION_INSTRUCTIONS_FILENAME}"),
                    session_body.as_bytes(),
                ) {
                    log.push(format!(
                        "ERROR: instructions: antigravity full session copy write failed: {}",
                        e
                    ));
                }
            }
            for (i, chunk) in chunks.iter().enumerate() {
                let name = format!("{SPLIT_SESSION_RULES_PREFIX}{:02}.md", i + 1);
                let part = session_rules_dir.join(&name);
                let body = format!("{RULE_FRONTMATTER}{chunk}");
                if let Err(e) = write_workdir_rule(
                    workdir,
                    &part,
                    &format!(".agents/rules/{name}"),
                    body.as_bytes(),
                ) {
                    log.push(format!(
                        "ERROR: instructions: antigravity session rule write failed: {}",
                        e
                    ));
                    ok = false;
                    break;
                }
            }
            if ok {
                written = true;
                log.push(format!(
                    "instructions: antigravity per-session written via rules ({} part(s)): {}",
                    chunks.len(),
                    session_rules_dir.display()
                ));
            }
        }
    } else {
        // Not tracked: any repo warning goes into our managed block in
        // GEMINI.md (or the split parts if GEMINI.md exceeds the limit).
        clear_repo_warning();

        let per_inner = block_content(combined_per.clone());
        let existing = std::fs::read_to_string(&per_target).unwrap_or_default();
        let prospective =
            splice_block(&existing, per_inner.as_deref().map(render_block).as_deref());
        let exceeds_limit = per_inner.is_some() && prospective.len() > max_bytes;

        let effective_inner = if exceeds_limit {
            clear_session_rules();
            let _ = write_workdir_rule(
                workdir,
                &full_session_path,
                &format!(".agents/{FULL_SESSION_INSTRUCTIONS_FILENAME}"),
                combined_per.as_bytes(),
            );
            let chunk_budget = max_bytes.saturating_sub(RULE_FRONTMATTER.len());
            let chunks = split_rule_chunks(&combined_per, chunk_budget);
            let mut ok = true;
            for (i, chunk) in chunks.iter().enumerate() {
                let name = format!("{SPLIT_SESSION_RULES_PREFIX}{:02}.md", i + 1);
                let part = session_rules_dir.join(&name);
                let body = format!("{RULE_FRONTMATTER}{chunk}");
                if let Err(e) = write_workdir_rule(
                    workdir,
                    &part,
                    &format!(".agents/rules/{name}"),
                    body.as_bytes(),
                ) {
                    log.push(format!(
                        "ERROR: instructions: antigravity session split write failed: {}",
                        e
                    ));
                    ok = false;
                    break;
                }
            }
            if ok {
                written = true;
                Some(format!(
                    "Session/project instructions ({} bytes) exceed Antigravity's {}-byte per-file limit and were split in order into {} files under {} ({}01.md..{}{:02}.md). The complete file is at {}. If any part was omitted or truncated, read {} completely before starting.",
                    combined_per.len(),
                    max_bytes,
                    chunks.len(),
                    session_rules_dir.display(),
                    SPLIT_SESSION_RULES_PREFIX,
                    SPLIT_SESSION_RULES_PREFIX,
                    chunks.len(),
                    full_session_path.display(),
                    full_session_path.display()
                ))
            } else {
                per_inner
            }
        } else {
            clear_session_rules();
            per_inner
        };

        let per_set = effective_inner.is_some();
        match inject_entry(workdir, &per_target, &effective_inner) {
            Ok(InjectOutcome::Written) => {
                written = true;
                log.push(if per_set {
                    format!(
                        "instructions: antigravity per-session written: {} -> {}",
                        per_src.as_deref().unwrap_or_default(),
                        per_target.display()
                    )
                } else {
                    format!(
                        "instructions: antigravity per-session managed block removed: {}",
                        per_target.display()
                    )
                });
            }
            Ok(InjectOutcome::Unchanged) => {}
            Ok(InjectOutcome::Tracked) => {
                log.push(format!(
                    "instructions: per-session GEMINI.md {} is tracked in the repository; not touched",
                    per_target.display()
                ));
            }
            Err(e) => log.push(format!(
                "ERROR: instructions: antigravity per-session write failed: {} (continuing without it)",
                e
            )),
        }
    }
    written
}

/// Materialises the opencode witness files: the global `~/.config/opencode/
/// AGENTS.md` and the per-session `AGENTS.md` in the run's working directory
/// (SPEC §4.10 targets). opencode auto-loads `AGENTS.md` walking up
/// from the working directory and also loads the global user `AGENTS.md`, so
/// the two levels map to the same global -> per-session hierarchy the other
/// engines use. Each holds a managed block (see [`BLOCK_BEGIN`]) so user
/// content outside the block is kept; the per-session file is git-excluded
/// like the claude `CLAUDE.md` (a tracked `AGENTS.md` is never touched).
pub fn materialize_opencode(
    home: &Path,
    workdir: &Path,
    global_text: Option<(PathBuf, String)>,
    per_session_text: Option<(PathBuf, String)>,
    log: &mut Vec<String>,
) -> bool {
    let mut written = false;
    // Global level -> ~/.config/opencode/AGENTS.md (a managed block).
    let global_target = home.join(".config").join("opencode").join("AGENTS.md");
    let global_src = global_text.as_ref().map(|(s, _)| s.display().to_string());
    let global_inner = block_content(render_inner(global_text.iter()));
    let global_set = global_inner.is_some();
    match write_managed(&global_target, global_inner) {
        Ok(true) => {
            written = true;
            log.push(if global_set {
                format!(
                    "instructions: opencode global written: {} -> {}",
                    global_src.as_deref().unwrap_or_default(),
                    global_target.display()
                )
            } else {
                format!(
                    "instructions: opencode global managed block removed: {}",
                    global_target.display()
                )
            });
        }
        Ok(false) => {}
        Err(e) => log.push(format!(
            "ERROR: instructions: opencode global write failed: {} (continuing without it)",
            e
        )),
    }
    // Per-session level -> <workdir>/AGENTS.md (managed block, git-excluded; a
    // tracked AGENTS.md is never touched).
    let per_target = workdir.join("AGENTS.md");
    let per_src = per_session_text
        .as_ref()
        .map(|(s, _)| s.display().to_string());
    let per_inner = block_content(render_inner(per_session_text.iter()));
    let per_set = per_inner.is_some();
    match inject_entry(workdir, &per_target, &per_inner) {
        Ok(InjectOutcome::Written) => {
            written = true;
            log.push(if per_set {
                format!(
                    "instructions: opencode per-session written: {} -> {}",
                    per_src.as_deref().unwrap_or_default(),
                    per_target.display()
                )
            } else {
                format!(
                    "instructions: opencode per-session managed block removed: {}",
                    per_target.display()
                )
            });
        }
        Ok(InjectOutcome::Unchanged) => {}
        Ok(InjectOutcome::Tracked) => {
            log.push(format!(
                "instructions: per-session AGENTS.md {} is tracked in the repository; not touched",
                per_target.display()
            ));
        }
        Err(e) => log.push(format!(
            "ERROR: instructions: opencode per-session write failed: {} (continuing without it)",
            e
        )),
    }
    written
}

/// Renders the inner text of the managed block for the given hierarchy levels
/// (in order): one `## kubeadp-agent instructions (source: <path>)` section per
/// non-empty level. Empty when no level contributes content.
fn render_inner<'a>(levels: impl Iterator<Item = &'a (PathBuf, String)>) -> String {
    let mut out = String::new();
    for (src, text) in levels {
        if text.is_empty() {
            continue;
        }
        if !out.is_empty() {
            out.push('\n');
        }
        out.push_str("## kubeadp-agent instructions (source: ");
        out.push_str(&src.display().to_string());
        out.push_str(")\n");
        out.push_str(text);
        if !out.ends_with('\n') {
            out.push('\n');
        }
    }
    out
}

/// The inner content for the managed block, or `None` when no level
/// contributes content — `None` means "remove the block" rather than write it.
fn block_content(inner: String) -> Option<String> {
    if inner.is_empty() {
        None
    } else {
        Some(inner)
    }
}

/// Renders the full managed block (markers + inner text) for `inner`; `inner`
/// is normalised to end with a newline.
fn render_block(inner: &str) -> String {
    let inner = if inner.ends_with('\n') {
        inner.to_string()
    } else {
        format!("{inner}\n")
    };
    format!("{BLOCK_BEGIN}\n{inner}{BLOCK_END}\n")
}

/// The byte range `(start, end)` of the managed block inside `existing`, or
/// `None` when the file holds no managed block.
fn managed_block_span(existing: &str) -> Option<(usize, usize)> {
    let begin = existing.find(BLOCK_BEGIN)?;
    let end_begin = begin + BLOCK_BEGIN.len();
    let rel_end = existing[end_begin..].find(BLOCK_END)?;
    Some((begin, end_begin + rel_end + BLOCK_END.len()))
}

/// Returns `existing` with any kubeadp managed block removed.
pub(crate) fn strip_managed_block(existing: &str) -> String {
    splice_block(existing, None)
}

/// Returns `true` when `entry_name` is tracked in git inside `workdir`.
fn is_entry_tracked(workdir: &Path, entry_name: &str) -> Result<bool, String> {
    let is_work_tree = git_in_workdir(workdir, &["rev-parse", "--is-inside-work-tree"])?
        .map(|s| s == "true")
        .unwrap_or(false);
    if !is_work_tree {
        return Ok(false);
    }
    Ok(git_in_workdir(workdir, &["ls-files", "--error-unmatch", "--", entry_name])?.is_some())
}

/// Whether `dir` lies in `workdir` when every link is followed. A repository or
/// an earlier run can plant links there, and the agent writes outside of the
/// sandbox: behind a link the file could end up in the folder of another run.
fn stays_in_workdir(workdir: &Path, dir: &Path) -> bool {
    let Ok(root) = workdir.canonicalize() else {
        return false;
    };
    // Folders that do not exist yet are created in the last one that does.
    dir.ancestors()
        .find(|d| std::fs::symlink_metadata(d).is_ok())
        .and_then(|d| d.canonicalize().ok())
        .is_some_and(|d| d.starts_with(&root))
}

/// Writes `content` to `target` inside `workdir` and ensures `exclude_rel` is
/// listed in `.git/info/exclude` when `workdir` is a git work tree.
fn write_workdir_rule(
    workdir: &Path,
    target: &Path,
    exclude_rel: &str,
    content: &[u8],
) -> Result<(), String> {
    if !target
        .parent()
        .is_some_and(|d| stays_in_workdir(workdir, d))
    {
        return Err(format!(
            "{} leads out of the working directory through a link; remove the link",
            target.display()
        ));
    }
    let is_work_tree = git_in_workdir(workdir, &["rev-parse", "--is-inside-work-tree"])?
        .map(|s| s == "true")
        .unwrap_or(false);
    if is_work_tree {
        if let Some(exclude) = exclude_file_path(workdir)? {
            ensure_exclude_entry(&exclude, exclude_rel)?;
        }
    }
    write_atomic(target, content)
}

/// Splices the managed block into `existing`: it is replaced with `new_block`
/// (a full block including the marker lines) or removed when `new_block` is
/// `None`. Content outside the block is preserved, and the surrounding
/// whitespace is normalised to a single newline separator so that repeated
/// runs with the same inputs are byte-identical.
fn splice_block(existing: &str, new_block: Option<&str>) -> String {
    // No managed block present.
    let Some((start, end)) = managed_block_span(existing) else {
        return match new_block {
            // Nothing to write and nothing to remove: leave the file untouched.
            None => existing.to_string(),
            Some(block) => {
                if existing.is_empty() {
                    block.to_string()
                } else {
                    let base = if existing.ends_with('\n') {
                        existing.to_string()
                    } else {
                        format!("{existing}\n")
                    };
                    format!("{base}{block}")
                }
            }
        };
    };
    // A block is present. `before`/`after` are the content outside it; the
    // whitespace adjoing the block is normalised to a single newline, which is
    // what keeps repeated runs with the same inputs byte-identical.
    let before = existing[..start].trim_end_matches('\n');
    let after = existing[end..].trim_start_matches('\n');
    let mut out = String::new();
    if !before.is_empty() {
        out.push_str(before);
        out.push('\n');
    }
    if let Some(block) = new_block {
        out.push_str(block);
        if !after.is_empty() {
            out.push_str(after);
        }
    } else {
        out.push_str(after);
    }
    out
}

/// Reads the file at `path` (if present), splices the managed block in (or
/// removes it when `inner` is `None`), and writes the result atomically,
/// creating parent directories. Returns `Ok(true)` when the file was
/// (re)written, `Ok(false)` when nothing changed (the idempotent no-op), and
/// `Err` on a write failure. `inner` is the managed-block content (see
/// [`block_content`]); `None` removes any existing block and never creates a
/// file that does not exist.
fn write_managed(path: &Path, inner: Option<String>) -> Result<bool, String> {
    // Hold the lock across read-splice-write: two concurrent sessions
    // materialising into the same witness file must not lose each other's
    // block edit (the read and the write are one critical section).
    let _lock = MANAGED_WRITE_LOCK.lock().unwrap_or_else(|e| e.into_inner());
    let existing = std::fs::read_to_string(path).unwrap_or_default();
    let new_block = inner.as_ref().map(|i| render_block(i));
    let out = splice_block(&existing, new_block.as_deref());
    if out == existing {
        return Ok(false);
    }
    write_atomic(path, out.as_bytes())?;
    Ok(true)
}

/// Writes `data` to `path` atomically (temp file + rename, mode 0644),
/// creating parent directories. Returns an error string on failure.
fn write_atomic(path: &Path, data: &[u8]) -> Result<(), String> {
    if let Some(parent) = path.parent() {
        std::fs::create_dir_all(parent)
            .map_err(|e| format!("failed to create {}: {}", parent.display(), e))?;
    }
    let tmp = path.with_extension(format!(
        "tmp-{}-{}-{}",
        path.extension()
            .map(|e| e.to_string_lossy().to_string())
            .unwrap_or_else(|| "instructions".to_string()),
        std::process::id(),
        TMP_SEQ.fetch_add(1, Ordering::Relaxed)
    ));
    let write = || -> Result<(), String> {
        let mut file = std::fs::OpenOptions::new()
            .write(true)
            .create_new(true)
            .open(&tmp)
            .map_err(|e| format!("failed to create temp file {}: {}", tmp.display(), e))?;
        file.write_all(data)
            .map_err(|e| format!("failed to write temp file {}: {}", tmp.display(), e))?;
        use std::os::unix::fs::PermissionsExt;
        file.set_permissions(std::fs::Permissions::from_mode(0o644))
            .map_err(|e| format!("failed to set mode on {}: {}", tmp.display(), e))?;
        file.flush()
            .map_err(|e| format!("failed to flush temp file {}: {}", tmp.display(), e))?;
        drop(file);
        std::fs::rename(&tmp, path).map_err(|e| {
            format!(
                "failed to rename {} -> {}: {}",
                tmp.display(),
                path.display(),
                e
            )
        })
    };
    match write() {
        Ok(()) => Ok(()),
        Err(e) => {
            let _ = std::fs::remove_file(&tmp);
            Err(e)
        }
    }
}

/// The result of applying the managed block to the workdir `CLAUDE.md`.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum InjectOutcome {
    /// The managed block was (re)written.
    Written,
    /// The file already held the correct content (idempotent no-op).
    Unchanged,
    /// The file is tracked in the workdir's git repository and was left
    /// untouched (neither injected nor removed).
    Tracked,
}

/// Applies the managed block to the workdir witness file (the claude
/// `CLAUDE.md` or the opencode `AGENTS.md`), keeping the git safety rules (a
/// tracked witness file is never touched; the injected file is excluded via
/// `.git/info/exclude`). A non-git `workdir` is written directly.
///
/// `inner` is the managed-block content (see [`block_content`]); `None`
/// removes any existing block. `Err` is returned only for a write failure.
fn inject_entry(
    workdir: &Path,
    target: &Path,
    inner: &Option<String>,
) -> Result<InjectOutcome, String> {
    let entry_name = target
        .file_name()
        .map(|n| n.to_string_lossy().to_string())
        .unwrap_or_else(|| "CLAUDE.md".to_string());
    let is_work_tree = git_in_workdir(workdir, &["rev-parse", "--is-inside-work-tree"])?
        .map(|s| s == "true")
        .unwrap_or(false);
    if is_work_tree {
        // Never touch a tracked witness file: when one is tracked the file is
        // owned by the repository, so neither the block is injected nor
        // removed (the file is left byte-identical).
        if git_in_workdir(workdir, &["ls-files", "--error-unmatch", "--", &entry_name])?.is_some() {
            return Ok(InjectOutcome::Tracked);
        }
        // Only maintain the git-exclude entry when we actually write the
        // block; a removal must not touch the repository's state.
        if inner.is_some() {
            if let Some(exclude) = exclude_file_path(workdir)? {
                ensure_exclude_entry(&exclude, &entry_name)?;
            }
        }
    }
    // Same critical section as [`write_managed`]: the read-splice-write of the
    // witness file is serialised so concurrent sessions on the same workdir
    // cannot lose each other's edits. The git checks above stay unlocked.
    let _lock = MANAGED_WRITE_LOCK.lock().unwrap_or_else(|e| e.into_inner());
    let existing = std::fs::read_to_string(target).unwrap_or_default();
    let new_block = inner.as_ref().map(|i| render_block(i));
    let out = splice_block(&existing, new_block.as_deref());
    if out == existing {
        return Ok(InjectOutcome::Unchanged);
    }
    write_atomic(target, out.as_bytes())?;
    Ok(InjectOutcome::Written)
}

/// Runs `git <args>` in `workdir`, returning `Ok(Some(stdout))` on exit 0,
/// `Ok(None)` when git reports it is not inside a work tree, and `Err` on any
/// other failure.
fn git_in_workdir(workdir: &Path, args: &[&str]) -> Result<Option<String>, String> {
    // Instruction materialisation prepares the run's workdir before the run
    // starts (worktree-creation phase): the engine is launched afterwards,
    // so nothing it could plant exists yet and the creation exception
    // applies. Once the run is live, git in the workdir runs in the run's
    // sandbox (worktree_git_command with the run's policy).
    let mut cmd = crate::core::git::fresh_worktree_git(workdir)
        .map_err(|e| format!("failed to build git in '{}': {}", workdir.display(), e))?;
    cmd.args(args);
    cmd.stdout(std::process::Stdio::piped());
    cmd.stderr(std::process::Stdio::null());
    let output = cmd
        .output()
        .map_err(|e| format!("failed to run git in '{}': {}", workdir.display(), e))?;
    if output.status.success() {
        Ok(Some(
            String::from_utf8_lossy(&output.stdout).trim().to_string(),
        ))
    } else {
        Ok(None)
    }
}

/// The absolute path of the repo's `info/exclude` file for `workdir`.
fn exclude_file_path(workdir: &Path) -> Result<Option<PathBuf>, String> {
    let out = git_in_workdir(workdir, &["rev-parse", "--git-path", "info/exclude"])?;
    let Some(raw) = out else {
        return Ok(None);
    };
    let p = PathBuf::from(&raw);
    let resolved = if p.is_absolute() { p } else { workdir.join(p) };
    Ok(Some(resolved))
}

/// Ensures the line `/CLAUDE.md` (or the given witness entry name) is present
/// in the repository's `info/exclude` file (idempotent, creates parents and
/// the file itself).
fn ensure_exclude_entry(exclude: &Path, entry_name: &str) -> Result<(), String> {
    let contents = std::fs::read_to_string(exclude).unwrap_or_default();
    let has_entry = contents.lines().any(|l| l == format!("/{entry_name}"));
    if has_entry {
        return Ok(());
    }
    if let Some(parent) = exclude.parent() {
        std::fs::create_dir_all(parent)
            .map_err(|e| format!("failed to create {}: {}", parent.display(), e))?;
    }
    let entry = if contents.is_empty() || contents.ends_with('\n') {
        format!("/{entry_name}\n")
    } else {
        format!("\n/{entry_name}\n")
    };
    let mut file = std::fs::OpenOptions::new()
        .create(true)
        .append(true)
        .open(exclude)
        .map_err(|e| format!("failed to open {}: {}", exclude.display(), e))?;
    file.write_all(entry.as_bytes())
        .map_err(|e| format!("failed to write {}: {}", exclude.display(), e))?;
    Ok(())
}

/// Materialises the instruction-file hierarchy for a worker job (design 6.5).
/// Jobs have no per-job configuration; the per-project analog is derived from
/// `meta.project`. Reads the levels (with the design 6.2 log semantics), calls
/// [`materialize`] with the engine-resolved home, and appends every resulting
/// line to the job's log file. Never a start failure.
pub fn job_materialize(
    config: &crate::core::config::Config,
    meta: &crate::core::job::JobMetadata,
    log_path: &Path,
) {
    let engine = meta.engine.as_deref().unwrap_or("antigravity");
    use crate::core::hindsight::append_to_log_file;
    let global = match read(&global_instructions_path()) {
        ReadOutcome::None => None,
        ReadOutcome::Content { path, text } => Some((path, text)),
        ReadOutcome::Missing(path) => {
            append_to_log_file(
                log_path,
                &format!(
                    "instructions: global file {} not present; continuing without it",
                    path.display()
                ),
            );
            None
        }
        ReadOutcome::Unreadable { path, reason } => {
            append_to_log_file(
                log_path,
                &format!(
                    "ERROR: instructions: global file {} cannot be read: {} (continuing without it)",
                    path.display(),
                    reason
                ),
            );
            None
        }
    };
    let per = match read(&project_instructions_path(&meta.project)) {
        ReadOutcome::None => None,
        ReadOutcome::Content { path, text } => Some((path, text)),
        ReadOutcome::Missing(path) => {
            append_to_log_file(
                log_path,
                &format!(
                    "instructions: per-project file {} not present; continuing without it",
                    path.display()
                ),
            );
            None
        }
        ReadOutcome::Unreadable { path, reason } => {
            append_to_log_file(
                log_path,
                &format!(
                    "ERROR: instructions: per-project file {} cannot be read: {} (continuing without it)",
                    path.display(),
                    reason
                ),
            );
            None
        }
    };
    // The job's home as configured on the worker/runner (`Config::load`
    // reads `HOME` once at startup).
    let home = &config.home;
    let (_, lines) = materialize(engine, home, &meta.worktree_path, global, per);
    for line in lines {
        append_to_log_file(log_path, &line);
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::process::Command;

    fn unique_temp_dir(label: &str) -> PathBuf {
        let dir = std::env::temp_dir().join(format!(
            "kubeadp_instructions_{}_{}_{}",
            label,
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::SystemTime::UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        ));
        std::fs::create_dir_all(&dir).unwrap();
        dir
    }

    /// The managed-block content of a file (between the marker lines), or
    /// `None` when the file holds no managed block.
    fn block_text(file: &str) -> Option<&str> {
        let begin = file.find(BLOCK_BEGIN)?;
        let end_begin = begin + BLOCK_BEGIN.len();
        let rel_end = file[end_begin..].find(BLOCK_END)?;
        Some(&file[end_begin..end_begin + rel_end])
    }

    fn git_init(dir: &Path) {
        for args in [
            vec!["init", "-q"],
            vec!["config", "user.email", "test@example.com"],
            vec!["config", "user.name", "test"],
        ] {
            let out = Command::new("git")
                .arg("-C")
                .arg(dir)
                .args(&args)
                .output()
                .expect("git must be available");
            assert!(out.status.success(), "git {:?} failed", args);
        }
    }

    #[test]
    fn test_read_full_lifecycle() {
        let root = unique_temp_dir("read");
        let missing = root.join("missing.md");
        assert_eq!(read(&missing), ReadOutcome::Missing(missing.clone()));
        let dir = root.join("adir");
        std::fs::create_dir_all(&dir).unwrap();
        assert!(matches!(
            read(&dir),
            ReadOutcome::Unreadable { ref path, .. } if *path == dir
        ));
        let file = root.join("f.md");
        std::fs::write(&file, "rule 1\n").unwrap();
        assert!(matches!(
            read(&file),
            ReadOutcome::Content { ref path, ref text } if *path == file && text == "rule 1\n"
        ));
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn test_claude_materialize_writes_global_and_per_session_and_excludes() {
        let root = unique_temp_dir("claude-code");
        let home = root.join("home");
        let work = root.join("repo-workdir");
        std::fs::create_dir_all(&work).unwrap();
        git_init(&work);
        let (outcome, log) = materialize(
            "claude-code",
            &home,
            &work,
            Some((PathBuf::from("/g.md"), "global rule\n".to_string())),
            Some((PathBuf::from("/p.md"), "per rule\n".to_string())),
        );
        assert_eq!(outcome, MaterializeOutcome::Written);
        let gfile = std::fs::read_to_string(home.join(".claude/CLAUDE.md")).unwrap();
        let gblock = block_text(&gfile).expect("global managed block");
        assert!(gblock.contains("global rule"), "global block: {gblock}");
        assert!(gblock.contains("source: /g.md"), "global block: {gblock}");
        let pfile = std::fs::read_to_string(work.join("CLAUDE.md")).unwrap();
        let pblock = block_text(&pfile).expect("per-session managed block");
        assert!(pblock.contains("per rule"), "per-session block: {pblock}");
        assert!(
            pblock.contains("source: /p.md"),
            "per-session block: {pblock}"
        );
        let exclude = exclude_file_path(&work).unwrap().unwrap();
        assert!(std::fs::read_to_string(&exclude)
            .unwrap()
            .lines()
            .any(|l| l == "/CLAUDE.md"));
        let status = Command::new("git")
            .arg("-C")
            .arg(&work)
            .args(["status", "--porcelain"])
            .output()
            .unwrap();
        assert_eq!(status.stdout, b"");
        assert!(log.iter().any(|l| l.contains("claude global written")));
        assert!(log.iter().any(|l| l.contains("claude per-session written")));
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn test_claude_global_write_failure_is_error_line_not_fatal() {
        let root = unique_temp_dir("claude-fail");
        let home = root.join("home");
        std::fs::create_dir_all(home.join(".claude")).unwrap();
        // A directory at the target path makes the atomic rename fail even when
        // the test process is running as root (where mode 0o000 does not block).
        std::fs::create_dir(home.join(".claude/CLAUDE.md")).unwrap();

        let work = root.join("work");
        std::fs::create_dir_all(&work).unwrap();
        let (outcome, log) = materialize(
            "claude-code",
            &home,
            &work,
            Some((PathBuf::from("/g.md"), "global rule\n".to_string())),
            None,
        );
        assert_eq!(outcome, MaterializeOutcome::Noop);
        assert!(log
            .iter()
            .any(|l| l.starts_with("ERROR: instructions: claude global write failed")));

        let _ = std::fs::remove_dir_all(home.join(".claude/CLAUDE.md"));
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn test_tracked_claude_md_not_overwritten() {
        let root = unique_temp_dir("tracked");
        let work = root.join("repo");
        std::fs::create_dir_all(&work).unwrap();
        git_init(&work);
        let tracked = work.join("CLAUDE.md");
        std::fs::write(&tracked, "original tracked content\n").unwrap();
        Command::new("git")
            .arg("-C")
            .arg(&work)
            .args(["add", "CLAUDE.md"])
            .status()
            .unwrap();
        Command::new("git")
            .arg("-C")
            .arg(&work)
            .args(["commit", "-q", "-m", "add"])
            .status()
            .unwrap();
        let home = root.join("home");
        let (outcome, log) = materialize(
            "claude-code",
            &home,
            &work,
            None,
            Some((PathBuf::from("/p.md"), "per rule\n".to_string())),
        );
        assert_eq!(outcome, MaterializeOutcome::Noop);
        assert_eq!(
            std::fs::read_to_string(&tracked).unwrap(),
            "original tracked content\n"
        );
        assert!(log
            .iter()
            .any(|l| l.contains("is tracked in the repository")));
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn test_antigravity_writes_global_to_home_and_per_session_to_workdir() {
        let root = unique_temp_dir("antigravity");
        let home = root.join("home");
        let work = root.join("work");
        std::fs::create_dir_all(&work).unwrap();
        git_init(&work);
        let (outcome, log) = materialize(
            "antigravity",
            &home,
            &work,
            Some((PathBuf::from("/g.md"), "global rule\n".to_string())),
            Some((PathBuf::from("/p.md"), "per rule\n".to_string())),
        );
        assert_eq!(outcome, MaterializeOutcome::Written);
        let global_file = std::fs::read_to_string(home.join(".gemini/config/AGENTS.md")).unwrap();
        assert!(global_file.contains("global rule"), "{global_file}");
        assert!(
            !global_file.contains("per rule"),
            "per-session rule must not be written to shared home AGENTS.md:\n{global_file}"
        );
        let per_file = std::fs::read_to_string(work.join("GEMINI.md")).unwrap();
        assert!(per_file.contains("per rule"), "{per_file}");
        assert!(
            !per_file.contains("global rule"),
            "global rule must not be duplicated into workdir GEMINI.md:\n{per_file}"
        );
        let exclude = std::fs::read_to_string(work.join(".git/info/exclude")).unwrap();
        assert!(
            exclude.lines().any(|l| l.trim() == "/GEMINI.md"),
            "GEMINI.md must be git-excluded:\n{exclude}"
        );
        assert!(log.iter().any(|l| l.contains("antigravity global written")));
        assert!(log
            .iter()
            .any(|l| l.contains("antigravity per-session written")));
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn test_antigravity_no_levels_is_noop() {
        let root = unique_temp_dir("antigravity-none");
        let home = root.join("home");
        let work = root.join("work");
        let (outcome, log) = materialize("antigravity", &home, &work, None, None);
        assert_eq!(outcome, MaterializeOutcome::Noop);
        assert!(!home.join(".gemini/config/AGENTS.md").exists());
        assert!(!work.join("GEMINI.md").exists());
        assert!(log.is_empty());
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn test_non_git_workdir_gets_entry() {
        let root = unique_temp_dir("nongit");
        let work = root.join("plain");
        std::fs::create_dir_all(&work).unwrap();
        let home = root.join("home");
        let (outcome, _log) = materialize(
            "claude-code",
            &home,
            &work,
            None,
            Some((PathBuf::from("/p.md"), "no git here\n".to_string())),
        );
        assert_eq!(outcome, MaterializeOutcome::Written);
        let file = std::fs::read_to_string(work.join("CLAUDE.md")).unwrap();
        let block = block_text(&file).expect("managed block present");
        assert!(block.contains("no git here"), "block: {block}");
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn test_antigravity_idempotent_same_inputs_byte_identical() {
        let root = unique_temp_dir("antigravity-idem");
        let home = root.join("home");
        let work = root.join("work");
        std::fs::create_dir_all(&work).unwrap();
        let levels = (
            Some((PathBuf::from("/g.md"), "global rule\n".to_string())),
            Some((PathBuf::from("/p.md"), "per rule\n".to_string())),
        );
        for _ in 0..3 {
            materialize(
                "antigravity",
                &home,
                &work,
                levels.0.clone(),
                levels.1.clone(),
            );
        }
        let g = home.join(".gemini/config/AGENTS.md");
        let p = work.join("GEMINI.md");
        let first_g = std::fs::read(&g).unwrap();
        let first_p = std::fs::read(&p).unwrap();
        // Two more runs with identical inputs must leave both files byte-identical.
        let (outcome, _) = materialize(
            "antigravity",
            &home,
            &work,
            levels.0.clone(),
            levels.1.clone(),
        );
        assert_eq!(outcome, MaterializeOutcome::Noop);
        assert_eq!(
            first_g,
            std::fs::read(&g).unwrap(),
            "global file must be byte-identical"
        );
        assert_eq!(
            first_p,
            std::fs::read(&p).unwrap(),
            "workdir GEMINI.md must be byte-identical"
        );
        assert_eq!(
            std::fs::read_to_string(&g).unwrap(),
            format!("{BLOCK_BEGIN}\n## kubeadp-agent instructions (source: /g.md)\nglobal rule\n{BLOCK_END}\n")
        );
        assert_eq!(
            std::fs::read_to_string(&p).unwrap(),
            format!("{BLOCK_BEGIN}\n## kubeadp-agent instructions (source: /p.md)\nper rule\n{BLOCK_END}\n")
        );
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn test_antigravity_concurrent_runs_isolated_per_workdir() {
        let root = unique_temp_dir("antigravity-concurrent");
        let home = root.join("home");
        let work_a = root.join("work-a");
        let work_b = root.join("work-b");
        std::fs::create_dir_all(&work_a).unwrap();
        std::fs::create_dir_all(&work_b).unwrap();
        // Run A and Run B share one home but have distinct workdirs and project rules.
        materialize(
            "antigravity",
            &home,
            &work_a,
            Some((PathBuf::from("/g.md"), "shared global\n".to_string())),
            Some((
                PathBuf::from("/proj-a.md"),
                "PROJECT-A-SECRET\n".to_string(),
            )),
        );
        materialize(
            "antigravity",
            &home,
            &work_b,
            Some((PathBuf::from("/g.md"), "shared global\n".to_string())),
            Some((
                PathBuf::from("/proj-b.md"),
                "PROJECT-B-SECRET\n".to_string(),
            )),
        );
        let global_text = std::fs::read_to_string(home.join(".gemini/config/AGENTS.md")).unwrap();
        assert!(global_text.contains("shared global"), "{global_text}");
        assert!(
            !global_text.contains("PROJECT-A-SECRET") && !global_text.contains("PROJECT-B-SECRET"),
            "project instructions leaked into shared home AGENTS.md: {global_text}"
        );
        let text_a = std::fs::read_to_string(work_a.join("GEMINI.md")).unwrap();
        let text_b = std::fs::read_to_string(work_b.join("GEMINI.md")).unwrap();
        assert!(text_a.contains("PROJECT-A-SECRET"), "expected A: {text_a}");
        assert!(
            !text_a.contains("PROJECT-B-SECRET"),
            "B leaked into A: {text_a}"
        );
        assert!(text_b.contains("PROJECT-B-SECRET"), "expected B: {text_b}");
        assert!(
            !text_b.contains("PROJECT-A-SECRET"),
            "A leaked into B: {text_b}"
        );
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn test_antigravity_upgrade_cleans_legacy_combined_home_block() {
        let root = unique_temp_dir("antigravity-upgrade");
        let home = root.join("home");
        let work = root.join("work");
        std::fs::create_dir_all(&work).unwrap();
        let g = home.join(".gemini/config/AGENTS.md");
        std::fs::create_dir_all(g.parent().unwrap()).unwrap();
        let foreign = "mcpServers:\n  my-tool:\n    cmd: 'x'\n";
        let legacy = format!(
            "{foreign}\n{BLOCK_BEGIN}\n## kubeadp-agent instructions (source: /g.md)\nglobal rule\n\n## kubeadp-agent instructions (source: /old-session.md)\nSTALE-SESSION-RULE\n{BLOCK_END}\n"
        );
        std::fs::write(&g, &legacy).unwrap();

        // Next run with global + new per-session replaces the legacy combined block
        // in home AGENTS.md with only the global level, and writes per-session to workdir.
        let (outcome, _) = materialize(
            "antigravity",
            &home,
            &work,
            Some((PathBuf::from("/g.md"), "global rule\n".to_string())),
            Some((
                PathBuf::from("/new-session.md"),
                "NEW-SESSION-RULE\n".to_string(),
            )),
        );
        assert_eq!(outcome, MaterializeOutcome::Written);
        let after_g = std::fs::read_to_string(&g).unwrap();
        assert!(
            after_g.starts_with(foreign),
            "foreign content lost: {after_g}"
        );
        assert!(after_g.contains("global rule"), "{after_g}");
        assert!(
            !after_g.contains("STALE-SESSION-RULE") && !after_g.contains("NEW-SESSION-RULE"),
            "per-session content must be cleaned from home AGENTS.md: {after_g}"
        );
        let after_p = std::fs::read_to_string(work.join("GEMINI.md")).unwrap();
        assert!(after_p.contains("NEW-SESSION-RULE"), "{after_p}");

        // Legacy combined block when global is None: block is removed from home, foreign kept.
        std::fs::write(&g, &legacy).unwrap();
        let (outcome2, _) = materialize(
            "antigravity",
            &home,
            &work,
            None,
            Some((
                PathBuf::from("/new-session.md"),
                "NEW-SESSION-RULE\n".to_string(),
            )),
        );
        assert_eq!(outcome2, MaterializeOutcome::Written);
        assert_eq!(std::fs::read_to_string(&g).unwrap(), foreign);
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn test_antigravity_tracked_gemini_md_never_overwritten() {
        let root = unique_temp_dir("antigravity-tracked");
        let home = root.join("home");
        let work = root.join("work");
        std::fs::create_dir_all(&work).unwrap();
        git_init(&work);
        let tracked = work.join("GEMINI.md");
        std::fs::write(&tracked, "# Repo-owned GEMINI.md\n").unwrap();
        let status = std::process::Command::new("git")
            .args(["add", "GEMINI.md"])
            .current_dir(&work)
            .status()
            .unwrap();
        assert!(status.success());

        let (outcome, log) = materialize(
            "antigravity",
            &home,
            &work,
            Some((PathBuf::from("/g.md"), "global rule\n".to_string())),
            Some((PathBuf::from("/p.md"), "per rule\n".to_string())),
        );
        assert_eq!(outcome, MaterializeOutcome::Written);
        assert_eq!(
            std::fs::read_to_string(&tracked).unwrap(),
            "# Repo-owned GEMINI.md\n"
        );
        assert!(
            log.iter()
                .any(|l| l.contains("is tracked in the repository and not touched")),
            "expected tracked refusal log, got: {log:?}"
        );
        let g = std::fs::read_to_string(home.join(".gemini/config/AGENTS.md")).unwrap();
        assert!(g.contains("global rule"), "{g}");
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn test_antigravity_preserves_foreign_content_and_replaces_block() {
        let root = unique_temp_dir("antigravity-foreign");
        let home = root.join("home");
        let work = root.join("work");
        std::fs::create_dir_all(&work).unwrap();
        let f = home.join(".gemini/config/AGENTS.md");
        let p = work.join("GEMINI.md");
        // Pre-existing user content in both home AGENTS.md and workdir GEMINI.md.
        let foreign_home = "mcpServers:\n  my-tool:\n    cmd: 'x'\nuser note (keep me)\n";
        let foreign_work = "# local gemini notes\nkeep this too\n";
        std::fs::create_dir_all(f.parent().unwrap()).unwrap();
        std::fs::write(&f, foreign_home).unwrap();
        std::fs::write(&p, foreign_work).unwrap();
        materialize(
            "antigravity",
            &home,
            &work,
            Some((PathBuf::from("/g.md"), "global rule\n".to_string())),
            Some((PathBuf::from("/p.md"), "per rule\n".to_string())),
        );
        let after_home = std::fs::read_to_string(&f).unwrap();
        assert!(
            after_home.starts_with(foreign_home),
            "foreign home prefix lost: {after_home}"
        );
        assert!(
            after_home.contains("global rule") && !after_home.contains("per rule"),
            "{after_home}"
        );
        let after_work = std::fs::read_to_string(&p).unwrap();
        assert!(
            after_work.starts_with(foreign_work),
            "foreign workdir prefix lost: {after_work}"
        );
        assert!(after_work.contains("per rule"), "{after_work}");
        // Replacing the blocks keeps foreign content in both files.
        materialize(
            "antigravity",
            &home,
            &work,
            None,
            Some((PathBuf::from("/p2.md"), "per rule two\n".to_string())),
        );
        assert_eq!(std::fs::read_to_string(&f).unwrap(), foreign_home);
        let after_work2 = std::fs::read_to_string(&p).unwrap();
        assert!(
            after_work2.starts_with(foreign_work),
            "foreign workdir prefix lost on replace: {after_work2}"
        );
        assert!(
            after_work2.contains("per rule two") && !after_work2.contains("per rule\n"),
            "{after_work2}"
        );
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn test_antigravity_no_levels_removes_block_keeps_foreign() {
        let root = unique_temp_dir("antigravity-remove");
        let home = root.join("home");
        let work = root.join("work");
        std::fs::create_dir_all(&work).unwrap();
        let f = home.join(".gemini/config/AGENTS.md");
        let p = work.join("GEMINI.md");
        let foreign = "mcpServers: {}\n";
        let foreign_work = "# local notes\n";
        std::fs::create_dir_all(f.parent().unwrap()).unwrap();
        std::fs::write(&f, foreign).unwrap();
        std::fs::write(&p, foreign_work).unwrap();
        // Run 1: with both levels, blocks are appended after foreign content.
        materialize(
            "antigravity",
            &home,
            &work,
            Some((PathBuf::from("/g.md"), "global rule\n".to_string())),
            Some((PathBuf::from("/p.md"), "per rule\n".to_string())),
        );
        let with_home = std::fs::read_to_string(&f).unwrap();
        assert!(
            with_home.starts_with(foreign) && with_home.contains("global rule"),
            "{with_home}"
        );
        let with_work = std::fs::read_to_string(&p).unwrap();
        assert!(
            with_work.starts_with(foreign_work) && with_work.contains("per rule"),
            "{with_work}"
        );
        // Run 2: no levels -> both blocks are removed, foreign content survives.
        let (outcome, _log) = materialize("antigravity", &home, &work, None, None);
        assert_eq!(outcome, MaterializeOutcome::Written);
        assert_eq!(std::fs::read_to_string(&f).unwrap(), foreign);
        assert_eq!(std::fs::read_to_string(&p).unwrap(), foreign_work);
        // A third run (still no levels) is a no-op and byte-identical.
        let (outcome2, _log2) = materialize("antigravity", &home, &work, None, None);
        assert_eq!(outcome2, MaterializeOutcome::Noop);
        assert_eq!(std::fs::read_to_string(&f).unwrap(), foreign);
        assert_eq!(std::fs::read_to_string(&p).unwrap(), foreign_work);
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn test_antigravity_no_levels_no_file_is_noop() {
        let root = unique_temp_dir("antigravity-remove-absent");
        let home = root.join("home");
        let f = home.join(".gemini/config/AGENTS.md");
        let (outcome, _log) = materialize("antigravity", &home, &root.join("work"), None, None);
        assert_eq!(outcome, MaterializeOutcome::Noop);
        assert!(!f.exists(), "no levels must not create the file");
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn test_claude_global_preserves_foreign_content() {
        let root = unique_temp_dir("claude-foreign");
        let home = root.join("home");
        let work = root.join("work");
        std::fs::create_dir_all(&work).unwrap();
        let g = home.join(".claude/CLAUDE.md");
        std::fs::create_dir_all(g.parent().unwrap()).unwrap();
        let foreign = "# my user notes\nkeep this\n";
        std::fs::write(&g, foreign).unwrap();
        materialize(
            "claude-code",
            &home,
            &work,
            Some((PathBuf::from("/g.md"), "global rule\n".to_string())),
            None,
        );
        let after = std::fs::read_to_string(&g).unwrap();
        assert!(after.starts_with(foreign), "foreign prefix lost: {after}");
        assert!(after.contains("global rule"), "{after}");
        // Idempotent: same inputs again leave the file byte-identical.
        let before = std::fs::read(&g).unwrap();
        materialize(
            "claude-code",
            &home,
            &work,
            Some((PathBuf::from("/g.md"), "global rule\n".to_string())),
            None,
        );
        assert_eq!(before, std::fs::read(&g).unwrap());
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn test_claude_global_concurrent_materialise_16_threads() {
        // 16 sessions materialise the SAME global witness file in one process
        // (the live failure mode at orchestrator start): no thread may error,
        // the final file must hold exactly the managed block with the right
        // content, and no temp file may be left behind.
        let root = unique_temp_dir("claude-conc");
        let home = root.join("home");
        let work = root.join("work");
        std::fs::create_dir_all(&work).unwrap();
        git_init(&work);
        let global_src = root.join("global.md");
        std::fs::write(&global_src, "global rule\n").unwrap();

        let home: &Path = &home;
        let work: &Path = &work;
        let global_src: &Path = &global_src;

        for round in 0..8 {
            std::thread::scope(|s| {
                for t in 0..16usize {
                    s.spawn(move || {
                        let (outcome, log) = materialize(
                            "claude-code",
                            home,
                            work,
                            Some((
                                global_src.to_path_buf(),
                                format!("global rule (t{t}) round {round}\n"),
                            )),
                            None,
                        );
                        assert!(
                            !log.iter().any(|l| l.starts_with("ERROR")),
                            "round {round} thread {t}: concurrent write error: {log:?}"
                        );
                        assert_eq!(
                            outcome,
                            MaterializeOutcome::Written,
                            "round {round} thread {t}"
                        );
                    });
                }
            });
            // After every round the file must hold one well-formed block.
            let gfile = std::fs::read_to_string(home.join(".claude/CLAUDE.md")).unwrap_or_default();
            let gblock = block_text(&gfile)
                .unwrap_or_else(|| panic!("round {round}: no managed block: {gfile:?}"));
            assert!(
                gblock.contains("global rule"),
                "round {round}: block content lost: {gblock:?}"
            );
            for entry in std::fs::read_dir(home.join(".claude")).unwrap() {
                let name = entry.unwrap().file_name().to_string_lossy().to_string();
                assert!(
                    name == "CLAUDE.md",
                    "round {round}: leftover temp file {name:?} in .claude"
                );
            }
        }

        // Final content: exactly one block, no duplicates, no cross-thread loss
        // beyond the last-writer-wins inner text.
        let gfile = std::fs::read_to_string(home.join(".claude/CLAUDE.md")).unwrap();
        assert_eq!(
            gfile.matches(BLOCK_BEGIN).count(),
            1,
            "block duplicated: {gfile:?}"
        );
        assert_eq!(
            gfile.matches(BLOCK_END).count(),
            1,
            "block duplicated: {gfile:?}"
        );
        assert!(gfile.contains("global rule (t"), "final: {gfile:?}");
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn test_path_resolvers_honor_env() {
        let _guard = crate::core::lock_test_env();
        std::env::remove_var(INSTRUCTIONS_FILE_ENV);
        std::env::remove_var(SESSIONS_DIR_ENV);
        assert_eq!(
            global_instructions_path(),
            PathBuf::from(DEFAULT_GLOBAL_INSTRUCTIONS)
        );
        assert_eq!(
            sessions_dir(),
            PathBuf::from(DEFAULT_SESSIONS_INSTRUCTIONS_DIR)
        );
        assert_eq!(
            session_instructions_path("sess"),
            PathBuf::from(DEFAULT_SESSIONS_INSTRUCTIONS_DIR).join("sess.md")
        );
        std::env::set_var(INSTRUCTIONS_FILE_ENV, "/tmp/glob.md");
        std::env::set_var(SESSIONS_DIR_ENV, "/tmp/sess");
        assert_eq!(global_instructions_path(), PathBuf::from("/tmp/glob.md"));
        assert_eq!(sessions_dir(), PathBuf::from("/tmp/sess"));
        assert_eq!(
            session_instructions_path("s"),
            PathBuf::from("/tmp/sess/s.md")
        );
        assert_eq!(
            per_session_path(Some(Path::new("/explicit.md")), "s"),
            PathBuf::from("/explicit.md")
        );
        assert_eq!(per_session_path(None, "s"), PathBuf::from("/tmp/sess/s.md"));
        assert_eq!(
            project_instructions_path("project-a"),
            PathBuf::from("/tmp/sess/project-a.md")
        );
    }

    #[test]
    fn test_instructions_hierarchy_full_lifecycle_and_invariants() {
        let root = unique_temp_dir("hierarchy-invariants");
        let home = root.join("home");
        let work = root.join("repo-workdir");
        std::fs::create_dir_all(&work).unwrap();
        git_init(&work);

        // Pre-create project's AGENTS.md in repo root
        let repo_agents = work.join("AGENTS.md");
        let original_repo_agents = "# User Project Docs\nDo not modify.\n";
        std::fs::write(&repo_agents, original_repo_agents).unwrap();

        // 1. Files exist -> global + per-session text materialised into witness files
        let (outcome1, _log1) = materialize(
            "claude-code",
            &home,
            &work,
            Some((PathBuf::from("/global.md"), "GLOBAL-RULE\n".to_string())),
            Some((PathBuf::from("/per.md"), "PER-RULE\n".to_string())),
        );
        assert_eq!(outcome1, MaterializeOutcome::Written);
        let gfile = std::fs::read_to_string(home.join(".claude/CLAUDE.md")).unwrap();
        assert!(gfile.contains("GLOBAL-RULE"));
        let pfile = std::fs::read_to_string(work.join("CLAUDE.md")).unwrap();
        assert!(pfile.contains("PER-RULE"));
        // Project's AGENTS.md is untouched
        assert_eq!(
            std::fs::read_to_string(&repo_agents).unwrap(),
            original_repo_agents
        );

        // For antigravity: global in ~/.gemini/config/AGENTS.md, per-session in <workdir>/GEMINI.md
        let (outcome_antigravity, _log_antigravity) = materialize(
            "antigravity",
            &home,
            &work,
            Some((PathBuf::from("/global.md"), "GLOBAL-RULE\n".to_string())),
            Some((PathBuf::from("/per.md"), "PER-RULE\n".to_string())),
        );
        assert_eq!(outcome_antigravity, MaterializeOutcome::Written);
        let antigravity_agents =
            std::fs::read_to_string(home.join(".gemini/config/AGENTS.md")).unwrap();
        assert!(antigravity_agents.contains("GLOBAL-RULE"));
        assert!(!antigravity_agents.contains("PER-RULE"));
        let antigravity_per = std::fs::read_to_string(work.join("GEMINI.md")).unwrap();
        assert!(antigravity_per.contains("PER-RULE"));
        assert_eq!(
            std::fs::read_to_string(&repo_agents).unwrap(),
            original_repo_agents
        );

        // 2. Files do not exist (None / Missing) -> no error, witness managed block removed/noop
        let (outcome2, _log2) = materialize("claude-code", &home, &work, None, None);
        assert_eq!(outcome2, MaterializeOutcome::Written); // removed previously written block
        let pfile_after = std::fs::read_to_string(work.join("CLAUDE.md")).unwrap();
        assert_eq!(pfile_after, "");
        assert_eq!(
            std::fs::read_to_string(&repo_agents).unwrap(),
            original_repo_agents
        );

        // Missing file on read produces ReadOutcome::Missing (logged once as info line)
        let missing_path = root.join("nonexistent.md");
        assert_eq!(
            read(&missing_path),
            ReadOutcome::Missing(missing_path.clone())
        );

        // 3. Existing but unreadable file produces ReadOutcome::Unreadable (logged as error line)
        let unreadable_dir = root.join("unreadable-dir.md");
        std::fs::create_dir_all(&unreadable_dir).unwrap();
        let unreadable_outcome = read(&unreadable_dir);
        assert!(matches!(
            unreadable_outcome,
            ReadOutcome::Unreadable { ref path, ref reason } if *path == unreadable_dir && reason == "not a regular file"
        ));

        // 4. In antigravity job, verify repo workdir never gets CLAUDE.md created, repo AGENTS.md untouched
        let antigravity_work = root.join("antigravity-work");
        std::fs::create_dir_all(&antigravity_work).unwrap();
        git_init(&antigravity_work);
        let antigravity_repo_agents = antigravity_work.join("AGENTS.md");
        std::fs::write(&antigravity_repo_agents, "# ANTIGRAVITY Repo Docs\n").unwrap();
        materialize(
            "antigravity",
            &home,
            &antigravity_work,
            Some((PathBuf::from("/global.md"), "RULE-A\n".to_string())),
            Some((PathBuf::from("/per.md"), "RULE-B\n".to_string())),
        );
        assert!(!antigravity_work.join("CLAUDE.md").exists());
        assert_eq!(
            std::fs::read_to_string(&antigravity_repo_agents).unwrap(),
            "# ANTIGRAVITY Repo Docs\n"
        );

        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn antigravity_warns_on_oversized_repo_rules_and_splits_oversized_global() {
        let root = unique_temp_dir("antigravity-oversized");
        let home = root.join("home");
        let work_over = root.join("work-over");
        let work_under = root.join("work-under");
        std::fs::create_dir_all(&home).unwrap();
        std::fs::create_dir_all(&work_over).unwrap();
        std::fs::create_dir_all(&work_under).unwrap();

        let max_bytes = crate::engine::antigravity::RULE_FILE_MAX_BYTES;
        let big_agents = "r".repeat(max_bytes + 500);
        std::fs::write(work_over.join("AGENTS.md"), &big_agents).unwrap();
        std::fs::write(work_under.join("AGENTS.md"), "short\n").unwrap();

        let mut big_global = String::new();
        while big_global.len() < 30_000 {
            big_global.push_str("global rule line with utf8 äöü\n");
        }

        let mut log_over = Vec::new();
        materialize_antigravity(
            &home,
            &work_over,
            Some((PathBuf::from("/global.md"), big_global.clone())),
            Some((PathBuf::from("/per.md"), "run note\n".to_string())),
            &mut log_over,
        );
        // Oversized repo AGENTS.md is never modified.
        assert_eq!(
            std::fs::read_to_string(work_over.join("AGENTS.md")).unwrap(),
            big_agents
        );
        // One WARN line logged with path, size, and limit.
        assert!(
            log_over.iter().any(|l| l.starts_with("WARN:")
                && l.contains("AGENTS.md")
                && l.contains(&(max_bytes + 500).to_string())
                && l.contains(&max_bytes.to_string())),
            "expected WARN line, got {log_over:?}"
        );
        // Run instructions file contains sentence pointing at oversized AGENTS.md.
        let gemini_over = std::fs::read_to_string(work_over.join("GEMINI.md")).unwrap();
        assert!(gemini_over.contains("read ") && gemini_over.contains("AGENTS.md"));

        // Global instructions split into rules/kubeadp-global-part-*.md.
        let part1 = home.join(".gemini/config/rules/kubeadp-global-part-01.md");
        let part2 = home.join(".gemini/config/rules/kubeadp-global-part-02.md");
        assert!(part1.exists() && part2.exists());
        assert!(std::fs::read_to_string(&part1).unwrap().len() <= max_bytes);
        assert!(std::fs::read_to_string(&part2).unwrap().len() <= max_bytes);

        // A shorter text leaves no part of the longer one behind.
        let shorter: String = big_global.split_inclusive('\n').skip(50).collect();
        std::fs::write(
            home.join(".gemini/config/rules/kubeadp-global-part-03.md"),
            "old",
        )
        .unwrap();
        materialize_antigravity(
            &home,
            &work_over,
            Some((PathBuf::from("/global.md"), shorter)),
            None,
            &mut Vec::new(),
        );
        assert!(part1.exists() && part2.exists());
        assert!(!home
            .join(".gemini/config/rules/kubeadp-global-part-03.md")
            .exists());

        // Repository file under the limit produces no warning and no added sentence.
        let mut log_under = Vec::new();
        materialize_antigravity(
            &home,
            &work_under,
            None,
            Some((PathBuf::from("/per.md"), "run note\n".to_string())),
            &mut log_under,
        );
        assert!(!log_under.iter().any(|l| l.starts_with("WARN:")));
        let gemini_under = std::fs::read_to_string(work_under.join("GEMINI.md")).unwrap();
        assert!(!gemini_under.contains("exceeds the"));

        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn antigravity_splits_oversized_session_instructions_and_isolates_shared_home() {
        let root = unique_temp_dir("antigravity-session-split-iso");
        let shared_home = root.join("home");
        let work_a = root.join("work-a");
        let work_b = root.join("work-b");
        std::fs::create_dir_all(&shared_home).unwrap();
        std::fs::create_dir_all(&work_a).unwrap();
        std::fs::create_dir_all(&work_b).unwrap();

        let max_bytes = crate::engine::antigravity::RULE_FILE_MAX_BYTES;
        let mut session_a = String::new();
        while session_a.len() < 30_000 {
            session_a.push_str("SESSION-A rule line with äöü\n");
        }
        let mut session_b = String::new();
        while session_b.len() < 30_000 {
            session_b.push_str("SESSION-B rule line with €\n");
        }

        let mut log_a = Vec::new();
        materialize_antigravity(
            &shared_home,
            &work_a,
            None,
            Some((PathBuf::from("/a.md"), session_a.clone())),
            &mut log_a,
        );
        let mut log_b = Vec::new();
        materialize_antigravity(
            &shared_home,
            &work_b,
            None,
            Some((PathBuf::from("/b.md"), session_b.clone())),
            &mut log_b,
        );

        // Neither session's parts leak into the shared home rules folder.
        let home_rules = shared_home.join(".gemini/config/rules");
        if home_rules.is_dir() {
            for ent in std::fs::read_dir(&home_rules).unwrap().flatten() {
                let name = ent.file_name().to_string_lossy().to_string();
                assert!(
                    !name.starts_with(crate::core::antigravity_home::SPLIT_SESSION_RULES_PREFIX),
                    "session part leaked into shared home: {name}"
                );
            }
        }

        // Workdir A has only A's split parts + full copy + pointer GEMINI.md.
        let a_p1 = work_a.join(".agents/rules/kubeadp-session-part-01.md");
        let a_p2 = work_a.join(".agents/rules/kubeadp-session-part-02.md");
        let a_full = work_a.join(".agents/kubeadp-session-full.md");
        assert!(a_p1.exists() && a_p2.exists() && a_full.exists());
        let a_p1_txt = std::fs::read_to_string(&a_p1).unwrap();
        let a_p2_txt = std::fs::read_to_string(&a_p2).unwrap();
        assert!(a_p1_txt.len() <= max_bytes && a_p2_txt.len() <= max_bytes);
        assert!(a_p1_txt.contains("SESSION-A") && !a_p1_txt.contains("SESSION-B"));
        assert!(std::fs::read_to_string(&a_full)
            .unwrap()
            .contains("SESSION-A"));
        assert!(
            std::fs::read_to_string(work_a.join("GEMINI.md"))
                .unwrap()
                .len()
                <= max_bytes
        );

        // Workdir B has only B's split parts.
        let b_p1 = std::fs::read_to_string(work_b.join(".agents/rules/kubeadp-session-part-01.md"))
            .unwrap();
        assert!(b_p1.contains("SESSION-B") && !b_p1.contains("SESSION-A"));

        // Shortening session A removes its stale split parts and full copy.
        let mut log_a2 = Vec::new();
        materialize_antigravity(
            &shared_home,
            &work_a,
            None,
            Some((PathBuf::from("/a.md"), "short A\n".to_string())),
            &mut log_a2,
        );
        assert!(!a_p1.exists() && !a_p2.exists() && !a_full.exists());
        assert!(std::fs::read_to_string(work_a.join("GEMINI.md"))
            .unwrap()
            .contains("short A"));

        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn antigravity_tracked_gemini_delivers_warning_and_session_via_rules() {
        let root = unique_temp_dir("antigravity-tracked-gemini");
        let home = root.join("home");
        let work = root.join("work");
        std::fs::create_dir_all(&home).unwrap();
        std::fs::create_dir_all(&work).unwrap();
        git_init(&work);

        let max_bytes = crate::engine::antigravity::RULE_FILE_MAX_BYTES;
        let orig_gemini = "# Repo GEMINI\n";
        std::fs::write(work.join("GEMINI.md"), orig_gemini).unwrap();
        let _ = git_in_workdir(&work, &["add", "GEMINI.md"]);
        let _ = git_in_workdir(&work, &["commit", "-m", "track gemini"]);

        let big_agents = "x".repeat(max_bytes + 200);
        std::fs::write(work.join("AGENTS.md"), &big_agents).unwrap();

        let mut log = Vec::new();
        materialize_antigravity(
            &home,
            &work,
            None,
            Some((
                PathBuf::from("/per.md"),
                "SESSION-TRACKED-RULE\n".to_string(),
            )),
            &mut log,
        );

        // Tracked GEMINI.md is untouched.
        assert_eq!(
            std::fs::read_to_string(work.join("GEMINI.md")).unwrap(),
            orig_gemini
        );
        // Repo warning delivered through .agents/rules/kubeadp-repo-warning.md.
        let warn_file = work.join(".agents/rules/kubeadp-repo-warning.md");
        assert!(warn_file.exists());
        let warn_text = std::fs::read_to_string(&warn_file).unwrap();
        assert!(warn_text.starts_with(crate::core::antigravity_home::RULE_FRONTMATTER));
        assert!(
            warn_text.contains("AGENTS.md") && warn_text.contains(&(max_bytes + 200).to_string())
        );
        // Session instructions delivered through .agents/rules/kubeadp-session-part-01.md.
        let sess_file = work.join(".agents/rules/kubeadp-session-part-01.md");
        assert!(sess_file.exists());
        assert!(std::fs::read_to_string(&sess_file)
            .unwrap()
            .contains("SESSION-TRACKED-RULE"));

        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn antigravity_rules_never_leave_the_workdir_through_a_link() {
        for link in [".agents", ".agents/rules"] {
            let root = unique_temp_dir("antigravity-rules-link");
            let (home, work, other) = (root.join("home"), root.join("work"), root.join("other"));
            for dir in [&home, &work, &other] {
                std::fs::create_dir_all(dir).unwrap();
            }
            let foreign = other.join("kubeadp-session-part-01.md");
            std::fs::write(&foreign, "of another run").unwrap();
            let link = work.join(link);
            std::fs::create_dir_all(link.parent().unwrap()).unwrap();
            std::os::unix::fs::symlink(&other, &link).unwrap();

            let long = "rule line\n".repeat(3_000);
            for text in [long.as_str(), "short\n"] {
                let mut log = Vec::new();
                materialize_antigravity(
                    &home,
                    &work,
                    None,
                    Some((PathBuf::from("/per.md"), text.to_string())),
                    &mut log,
                );
                assert_eq!(std::fs::read_to_string(&foreign).unwrap(), "of another run");
                assert_eq!(std::fs::read_dir(&other).unwrap().count(), 1);
                assert_eq!(
                    log.iter().any(|l| l.contains("through a link")),
                    text.len() > 100,
                    "{log:?}"
                );
            }
            let _ = std::fs::remove_dir_all(&root);
        }
    }

    #[test]
    fn antigravity_second_start_ignores_own_managed_block_in_gemini() {
        let root = unique_temp_dir("antigravity-own-long-gemini");
        let home = root.join("home");
        let work = root.join("work");
        std::fs::create_dir_all(&home).unwrap();
        std::fs::create_dir_all(&work).unwrap();

        // Simulate an earlier kubeadp start that wrote a >24KB managed block into GEMINI.md.
        let max_bytes = crate::engine::antigravity::RULE_FILE_MAX_BYTES;
        let long_inner = "m".repeat(max_bytes + 1000);
        let managed = render_block(&long_inner);
        std::fs::write(work.join("GEMINI.md"), managed).unwrap();

        let mut log = Vec::new();
        materialize_antigravity(
            &home,
            &work,
            None,
            Some((PathBuf::from("/per.md"), "short\n".to_string())),
            &mut log,
        );
        assert!(
            !log.iter()
                .any(|l| l.starts_with("WARN:") && l.contains("GEMINI.md")),
            "must not warn on kubeadp's own managed block: {log:?}"
        );

        let _ = std::fs::remove_dir_all(&root);
    }
}
