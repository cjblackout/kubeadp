//! Policy definitions and parsing for the sandbox launcher.

use serde::{Deserialize, Serialize};
use std::io::Read;
use std::path::{Path, PathBuf};

/// Secret injection specification: inherited file descriptor written to `<tmp>/dest` with mode 0400.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct SecretConfig {
    pub fd: i32,
    pub dest: String,
}

/// Execution role for a sandbox policy.
/// Grants are restricted to `Session` role policies and are rejected for `Worker` role.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize, Default)]
#[serde(rename_all = "lowercase")]
pub enum PolicyRole {
    #[default]
    Worker,
    Session,
}

/// Per-session grants configuration (passed from trusted supervisor config).
#[derive(Debug, Clone, PartialEq, Eq, Default, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct GrantsConfig {
    /// Absolute paths granted read-only. Entries may be directories (the grant
    /// covers their contents recursively) or single regular files. Must not be
    /// `/`, under `/proc` or `/dev`, contain `..`, or be empty.
    #[serde(default)]
    pub ro_paths: Vec<PathBuf>,

    /// Absolute paths granted read-write; same shape rules as `ro_paths`. A
    /// missing entry is created as a directory at launch; an entry that
    /// already exists as a regular file is a valid single-file grant and is
    /// kept as-is (never created or replaced).
    #[serde(default)]
    pub rw_paths: Vec<PathBuf>,

    /// Environment variable names passed through from supervisor process environment.
    /// Trailing wildcard `*` allowed only.
    #[serde(default)]
    pub env: Vec<String>,
}

/// Read-only bind mount from a private host `source` onto `dest` inside the
/// sandbox namespace (used for per-run `mountPath` credentials).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct RoBind {
    pub source: PathBuf,
    pub dest: PathBuf,
}

/// Sandbox policy matching CONTRACT v1:
/// Unknown policy keys are an error (`deny_unknown_fields`).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct SandboxPolicy {
    #[serde(default)]
    pub role: PolicyRole,
    #[serde(default)]
    pub grants: Option<GrantsConfig>,
    #[serde(default)]
    pub agent_id: Option<String>,
    #[serde(default)]
    pub jobset_id: Option<String>,
    #[serde(default)]
    pub rw: Vec<PathBuf>,
    #[serde(default)]
    pub ro: Vec<PathBuf>,
    #[serde(default)]
    pub ro_binds: Vec<RoBind>,
    #[serde(default)]
    pub shared_rw: Vec<PathBuf>,
    #[serde(default)]
    pub hide: Vec<PathBuf>,
    #[serde(default = "default_tmp")]
    pub tmp: String,
    #[serde(default)]
    pub secret: Option<SecretConfig>,
    #[serde(default = "default_env_allow")]
    pub env_allow: Vec<String>,
    /// Network mode: `host` (the default; the agent keeps the pod's network
    /// namespace -- today's behaviour; the legacy value `shared` is an alias),
    /// or `relay` (the agent gets its own loopback-only network namespace and
    /// reaches the outside through a unix-socket relay proxy; honoured by all
    /// three backends: the gVisor shim unshares the namespace, the kata and
    /// runc-Landlock children unshare user+network namespaces).
    #[serde(default = "default_net")]
    pub net: String,
}

fn default_tmp() -> String {
    "auto".to_string()
}

fn default_env_allow() -> Vec<String> {
    vec![
        "PATH".to_string(),
        "HOME".to_string(),
        "LANG".to_string(),
        "TERM".to_string(),
        "SSL_CERT_FILE".to_string(),
        "REQUESTS_CA_BUNDLE".to_string(),
        "NODE_USE_SYSTEM_CA".to_string(),
        "A2A_*".to_string(),
        "KUBEADP_JOBSET_ID".to_string(),
        "KUBEADP_JOBSET_CREDENTIALS_FILE".to_string(),
        "KUBEADP_JOBSET_EPOCH".to_string(),
        "KUBEADP_SANDBOX_HOME".to_string(),
        "KUBEADP_A2A_LOCAL_SOCKET".to_string(),
        "KUBEADP_A2A_INBOX_DIR".to_string(),
        "KUBEADP_A2A_INBOX_TOKEN".to_string(),
        "KUBEADP_A2A_INBOX_URL".to_string(),
        "KUBEADP_A2A_ECHO".to_string(),
        "KUBEADP_SELF_AGENT_ID".to_string(),
        // The operator server CA file, injected by the controller; the run's
        // CLI trusts the operator TLS certificate over it. The file itself is
        // readable in the sandbox because /etc is mounted read-only by default.
        "KUBEADP_SERVER_CA_FILE".to_string(),
        // The compaction settings the engine launch sets: plain numbers and
        // flags, which only take effect when they reach the engine.
        "CLAUDE_CODE_AUTO_COMPACT_WINDOW".to_string(),
        "DISABLE_AUTO_COMPACT".to_string(),
        "AGY_CLI_AUTO_COMPACT_OVERRIDE".to_string(),
    ]
}

/// The `net` values the policy accepts. `shared` is the legacy alias of the
/// default `host` (the agent keeps the pod's network namespace); `relay` is
/// the opt-in private-namespace + unix-socket-relay mode (all three
/// backends). Anything else is rejected at parse time.
pub const NET_MODES: &[&str] = &["host", "shared", "relay"];

/// The environment variable carrying the long-lived claude OAuth token
/// (`claude setup-token`) that claude-engine jobs authenticate with. Only the
/// NAME is ever listed in a policy's `env_allow` (and so written into a policy
/// file); the VALUE travels through the filtered process environment and is
/// never logged or serialized.
pub const CLAUDE_OAUTH_TOKEN_ENV: &str = "CLAUDE_CODE_OAUTH_TOKEN";

fn default_net() -> String {
    "host".to_string()
}

/// The environment variable naming the workspace root for worker jobs.
const AGENT_RUN_WORKSPACE_ROOT_ENV: &str = "AGENT_RUN_WORKSPACE_ROOT";

/// The environment variable naming the workspace root for sessions.
const CLAUDE_WORKSPACE_ROOT_ENV: &str = "CLAUDE_WORKSPACE_ROOT";

/// The environment variable naming the jobs directory within workspace root.
const AGENT_RUN_JOBS_DIR_NAME_ENV: &str = "AGENT_RUN_JOBS_DIR_NAME";

/// The environment variable naming the sandbox home directory.
const SANDBOX_HOME_ENV: &str = "KUBEADP_SANDBOX_HOME";

/// Resolves the default workspace root from the environment, falling back to `/workspace`.
pub fn default_workspace_root() -> PathBuf {
    std::env::var(AGENT_RUN_WORKSPACE_ROOT_ENV)
        .or_else(|_| std::env::var(CLAUDE_WORKSPACE_ROOT_ENV))
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .map(PathBuf::from)
        .unwrap_or_else(|| PathBuf::from("/workspace"))
}

/// Resolves the default jobs subdirectory name within workspace root, falling back to `.agent-jobs`.
pub fn default_jobs_dir_name() -> String {
    std::env::var(AGENT_RUN_JOBS_DIR_NAME_ENV)
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .unwrap_or_else(|| ".agent-jobs".to_string())
}

/// Resolves the default shared_rw directory for sandbox policies.
/// Honours `KUBEADP_SANDBOX_HOME` if set and non-empty, falling back to `/home/agent`.
pub fn default_shared_rw() -> Vec<PathBuf> {
    let home = std::env::var(SANDBOX_HOME_ENV)
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .map(PathBuf::from)
        .unwrap_or_else(|| PathBuf::from("/home/agent"));
    vec![home]
}

/// Resolves the default hide directories for sandbox policies.
/// Hides `<workspace_root>/<jobs_dir_name>` derived from configured workspace root and jobs dir.
pub fn default_hide() -> Vec<PathBuf> {
    vec![default_workspace_root().join(default_jobs_dir_name())]
}

/// Validates the policy `net` value. Unknown values are an error so a policy
/// that was never parsed cannot silently select a weaker (or unknown) mode.
fn validate_net(net: &str) -> Result<(), String> {
    if NET_MODES.contains(&net) {
        Ok(())
    } else {
        Err(format!(
            "unknown net value '{net}' (accepted: host, shared, relay)"
        ))
    }
}

impl Default for SandboxPolicy {
    fn default() -> Self {
        Self {
            role: PolicyRole::Worker,
            grants: None,
            agent_id: None,
            jobset_id: None,
            rw: Vec::new(),
            ro: vec![
                PathBuf::from("/usr"),
                PathBuf::from("/lib"),
                PathBuf::from("/lib64"),
                PathBuf::from("/bin"),
                PathBuf::from("/sbin"),
                PathBuf::from("/etc"),
                PathBuf::from("/opt/tools"),
            ],
            ro_binds: Vec::new(),
            shared_rw: default_shared_rw(),
            hide: default_hide(),
            tmp: default_tmp(),
            secret: None,
            env_allow: default_env_allow(),
            net: default_net(),
        }
    }
}

impl SandboxPolicy {
    /// Builds a default policy for a worker job.
    /// `shared_rw` overrides the production default writable shared path
    /// (`/home/agent`); `None` keeps that default.
    pub fn for_job(
        job_id: &str,
        worktree_path: &Path,
        project_root: Option<&Path>,
        antigravity_path: Option<&Path>,
        shared_rw: Option<Vec<PathBuf>>,
    ) -> Self {
        let mut policy = Self {
            role: PolicyRole::Worker,
            grants: None,
            agent_id: Some(job_id.to_string()),
            rw: vec![worktree_path.to_path_buf()],
            ..Default::default()
        };
        if let Some(srw) = shared_rw {
            policy.shared_rw = srw;
        }
        if let Some(proj) = project_root {
            if !policy.ro.contains(&proj.to_path_buf()) {
                policy.ro.push(proj.to_path_buf());
            }
        }
        if let Some(antigravity) = antigravity_path {
            let antigravity_buf = antigravity.to_path_buf();
            if !policy.ro.contains(&antigravity_buf) {
                policy.ro.push(antigravity_buf);
            }
            if let Some(parent) = antigravity.parent() {
                let parent_buf = parent.to_path_buf();
                if !policy.ro.contains(&parent_buf) {
                    policy.ro.push(parent_buf);
                }
            }
        }
        policy
    }

    /// Builds a default policy for an orchestrator session with optional grants.
    pub fn for_session(session_id: &str, workdir: &Path, grants: Option<GrantsConfig>) -> Self {
        Self {
            role: PolicyRole::Session,
            grants,
            agent_id: Some(session_id.to_string()),
            rw: vec![workdir.to_path_buf()],
            ..Default::default()
        }
    }

    /// Builds the policy for ONE worker-side git command in a place a run can
    /// write (a job worktree, a session workdir) after the run's own policy is
    /// gone or the command is a worker-side probe of such a place: the
    /// worktree and its git dir are readable, nothing else is writable, there
    /// is no private tmp, the environment carries nothing but `PATH`, and the
    /// network is relay-only. A filter, fsmonitor or hook a run planted in
    /// the repository's config can then execute -- if at all -- only inside
    /// this sandbox (no credentials, no network, no writes), never at worker
    /// privilege.
    ///
    /// `dir` is the worktree (or checkout) the command runs in; `gitdir` is
    /// its git admin dir (the target of the worktree's `.git` file, or its
    /// `.git` directory), or `None` when it cannot be resolved (the command
    /// then fails cleanly inside the sandbox with "not a git repository").
    /// The jobs root and the sessions root are added to `hide` so the probe
    /// cannot read any other run's worktree; the `ro` grants for `dir` and
    /// `gitdir` take precedence for the probed place itself.
    ///
    /// When `gitdir` names a linked worktree's admin dir, the COMMON
    /// repository it points at (its `commondir`, usually the parent private
    /// repo) is granted read-only too: git resolves the worktree's objects,
    /// refs and config through the common dir, so a read command such as
    /// `git diff` needs them even though they live in the run's own
    /// (planted) repository.
    ///
    /// `repo` names the private bare repository the worktree belongs to --
    /// the repair flow, whose post-repair re-index must write: the place is
    /// then readable AND writable, as is the worktree's own admin dir
    /// (`worktrees/<id>`), and the private repository gets exactly what a job
    /// gets for its own repository (see `project_repo_grants` in
    /// `core::runner`): objects, refs, logs and packed-refs writable, and the
    /// repo config, hooks and info read-only. Nothing beyond that is granted.
    pub fn for_one_command(dir: &Path, gitdir: Option<&Path>, repo: Option<&Path>) -> Self {
        let mut policy = SandboxPolicy {
            agent_id: Some("one-command".to_string()),
            tmp: String::new(),
            env_allow: vec!["PATH".to_string()],
            net: "relay".to_string(),
            ..Default::default()
        };
        policy.rw.clear();
        policy.shared_rw.clear();
        if let Some(repo) = repo {
            // The repair flow: the re-index `git reset` writes the index and
            // the worktree's reflog, so the worktree and its admin dir are
            // writable as well, with the repository's rw/ro split of a job's
            // own repository (see the doc comment).
            policy.rw.push(dir.to_path_buf());
            if let Some(g) = gitdir {
                policy.rw.push(g.to_path_buf());
            }
            policy.rw.push(repo.join("objects"));
            policy.rw.push(repo.join("refs"));
            policy.rw.push(repo.join("logs"));
            if repo.join("packed-refs").is_file() {
                policy.rw.push(repo.join("packed-refs"));
            }
            for sub in ["config", "hooks", "info"] {
                policy.ro.push(repo.join(sub));
            }
        } else {
            policy.ro.push(dir.to_path_buf());
            if let Some(g) = gitdir {
                if g != dir {
                    policy.ro.push(g.to_path_buf());
                }
                let common = common_repo_for_gitdir(g);
                for sub in ["objects", "refs", "config", "hooks", "info"] {
                    policy.ro.push(common.join(sub));
                }
                if common.join("packed-refs").is_file() {
                    policy.ro.push(common.join("packed-refs"));
                }
            }
        }
        let workspace_root = default_workspace_root();
        policy = policy
            .with_hidden_path(Some(&workspace_root.join(default_jobs_dir_name())))
            .with_hidden_path(Some(
                &workspace_root.join(crate::core::config::SESSIONS_DIR_NAME),
            ));
        policy.hide_agent_credentials()
    }
}

/// The common repository of a linked worktree's admin dir: the target of the
/// admin dir's `commondir` file (usually `..`, the private bare repo), or the
/// admin dir itself when there is no `commondir` (a plain repository). A
/// missing or unreadable target falls back to the admin dir: the grant is
/// then simply unreadable and git reports the underlying problem inside the
/// sandbox.
fn common_repo_for_gitdir(gitdir: &Path) -> PathBuf {
    let cd = gitdir.join("commondir");
    if let Ok(rel) = std::fs::read_to_string(&cd) {
        let rel = rel.trim();
        if !rel.is_empty() {
            let p = gitdir.join(rel);
            if p.is_dir() {
                return p.canonicalize().unwrap_or(p);
            }
        }
    }
    gitdir.to_path_buf()
}

impl SandboxPolicy {
    /// Validates the policy and its grants.
    /// Fails closed (returns Err) if:
    /// - `net` is not one of the accepted values (`host`, `shared`, `relay`).
    /// - `role` is `Worker` but `grants` is set (worker jobs can never have grants).
    /// - Any grant path is non-absolute, empty, root `/`, `/proc`, `/dev`, or contains traversal `..`.
    /// - Any grant env name is invalid.
    /// - The secret destination is empty, absolute, contains traversal `..`, or contains a NUL byte.
    pub fn validate(&self) -> Result<(), String> {
        validate_net(&self.net)?;
        if self.role == PolicyRole::Worker && self.grants.is_some() {
            return Err("Worker job policy must not specify grants (grants are restricted to session policies)".to_string());
        }
        if let Some(ref g) = self.grants {
            for p in &g.ro_paths {
                validate_policy_grant_path(p, "ro_paths")?;
            }
            for p in &g.rw_paths {
                validate_policy_grant_path(p, "rw_paths")?;
            }
            for env in &g.env {
                validate_policy_grant_env_name(env)?;
            }
        }
        if let Some(ref sec) = self.secret {
            validate_policy_secret_dest(&sec.dest)?;
        }
        for bind in &self.ro_binds {
            for (label, p) in [("source", &bind.source), ("dest", &bind.dest)] {
                if !p.is_absolute() {
                    return Err(format!("ro_binds.{label} {:?} must be absolute", p));
                }
                if p.components()
                    .any(|c| matches!(c, std::path::Component::ParentDir))
                {
                    return Err(format!(
                        "ro_binds.{label} {:?} must not contain parent traversal",
                        p
                    ));
                }
                if p.as_os_str().to_string_lossy().contains('\0') {
                    return Err(format!("ro_binds.{label} {:?} must not contain NUL", p));
                }
            }
        }
        Ok(())
    }

    /// Loads a policy from a file path or stdin if path is "-".
    pub fn load_from_file_or_stdin(path: &str) -> Result<Self, String> {
        let content = if path == "-" {
            let mut buf = String::new();
            std::io::stdin()
                .read_to_string(&mut buf)
                .map_err(|e| format!("failed to read policy from stdin: {e}"))?;
            buf
        } else {
            std::fs::read_to_string(path)
                .map_err(|e| format!("failed to read policy file '{path}': {e}"))?
        };
        let policy = Self::parse_json(&content)?;
        policy.validate()?;
        Ok(policy)
    }

    /// Parses policy from JSON string. Unknown keys and unknown `net` values
    /// produce an error.
    pub fn parse_json(json_str: &str) -> Result<Self, String> {
        let policy: Self =
            serde_json::from_str(json_str).map_err(|e| format!("invalid policy JSON: {e}"))?;
        validate_net(&policy.net)?;
        Ok(policy)
    }

    /// Materializes a policy document on disk at `path` as pretty JSON.
    ///
    /// Isolation is always applied (Contract v1.3), so a policy that cannot
    /// be written must abort the launch: callers must NOT ignore the returned
    /// error (there is no fallback that would run the command without the
    /// policy file). Returns a descriptive message on failure.
    pub fn write_policy_file(policy: &SandboxPolicy, path: &Path) -> Result<(), String> {
        let json = serde_json::to_string_pretty(policy)
            .map_err(|e| format!("failed to serialize sandbox policy: {e}"))?;
        std::fs::write(path, json)
            .map_err(|e| format!("failed to write sandbox policy '{}': {e}", path.display()))?;
        Ok(())
    }

    /// Checks whether an environment variable name matches any pattern in `env_allow`
    /// or in `grants.env` if grants are configured.
    /// Patterns support simple trailing `*` wildcard (e.g. `A2A_*`, `EXAMPLE_*`).
    /// Sensitive operator credentials and secret file paths are hard-denied regardless of allow patterns.
    pub fn is_env_allowed(&self, var_name: &str) -> bool {
        // Hard deny check: operator tokens, root keys, git credentials, and operator secret files.
        // Exception: supervised session processes (`PolicyRole::Session`) may receive
        // `OPENCODE_PASSWORD` / `OPENCODE_SERVER_PASSWORD` when explicitly granted so
        // `opencode serve` starts with the supervisor's per-session password; worker jobs
        // (`PolicyRole::Worker`) still hard-deny both.
        let session_opencode_pw = self.role == PolicyRole::Session
            && (var_name == "OPENCODE_PASSWORD" || var_name == "OPENCODE_SERVER_PASSWORD");
        if !session_opencode_pw && is_env_denied(var_name) {
            return false;
        }

        for pattern in &self.env_allow {
            if pattern.ends_with('*') {
                let prefix = &pattern[..pattern.len() - 1];
                if var_name.starts_with(prefix) {
                    return true;
                }
            } else if pattern == var_name {
                return true;
            }
        }
        if let Some(ref g) = self.grants {
            for pattern in &g.env {
                if pattern.ends_with('*') {
                    let prefix = &pattern[..pattern.len() - 1];
                    if var_name.starts_with(prefix) {
                        return true;
                    }
                } else if pattern == var_name {
                    return true;
                }
            }
        }
        false
    }

    /// Filters the given environment variables, retaining only allowed variables.
    pub fn filter_env<'a, I>(&self, env_iter: I) -> Vec<(String, String)>
    where
        I: IntoIterator<Item = (&'a str, &'a str)>,
    {
        env_iter
            .into_iter()
            .filter(|(k, _)| self.is_env_allowed(k))
            .map(|(k, v)| (k.to_string(), v.to_string()))
            .collect()
    }

    /// Computes the private tmp directory (under `/tmp`) without touching the
    /// filesystem. `tmp == "auto"` names it after the agent; `tmp == ""`
    /// disables the private tmp; otherwise `tmp` is used verbatim.
    pub fn private_tmp_path(&self) -> Option<PathBuf> {
        if self.tmp.is_empty() {
            return None;
        }
        if self.tmp == "auto" {
            let agent = self.agent_id.as_deref().unwrap_or("agent");
            Some(PathBuf::from(format!("/tmp/agent-sandbox-{agent}")))
        } else {
            Some(PathBuf::from(self.tmp.as_str()))
        }
    }

    /// Normalizes a policy path: absolute paths are used as-is, relative paths
    /// are resolved against the private tmp (the agent's working scratch).
    /// Shared paths are expected to be absolute already.
    pub fn normalize_policy_path(&self, path: &Path, private_tmp: Option<&Path>) -> PathBuf {
        if path.is_absolute() {
            path.to_path_buf()
        } else if let Some(tmp) = private_tmp {
            tmp.join(path)
        } else {
            path.to_path_buf()
        }
    }

    /// Ensures every writable policy path exists as a real directory so the
    /// sandbox can actually grant write access to it. Shared between the
    /// backends because the isolation step that needs the directory to exist
    /// differs per backend:
    /// - gVisor: the private-tmp/mount planning needs the normalized writable
    ///   dirs to exist before the hide overmounts are built.
    /// - Kata/runc-Landlock: `landlock_add_rule` silently skips non-existent
    ///   paths, so a writable path that cannot be created would be silently
    ///   dropped from the domain instead of failing the launch. Contract
    ///   v1.3 requires fail-closed: a policy rw/shared_rw path that cannot be
    ///   created is a launch failure (exit 125), not a quietly-weaker domain.
    ///
    /// Relative writable paths are resolved against `private_tmp` (the agent's
    /// scratch), matching `plan_mounts`; if no private tmp is configured they
    /// are used as-is. Absolute paths are used verbatim. An existing path
    /// (directory or regular file) is kept as-is; a missing path is created
    /// as a directory, and an error names the first path that could not be
    /// created.
    pub fn ensure_writable_dirs(&self, private_tmp: Option<&Path>) -> Result<(), String> {
        let mut paths: Vec<PathBuf> = Vec::new();
        paths.extend(self.rw.iter().cloned());
        paths.extend(self.shared_rw.iter().cloned());
        if let Some(pt) = private_tmp {
            paths.push(pt.to_path_buf());
        }
        for p in paths {
            let norm = self.normalize_policy_path(&p, private_tmp);
            // An existing writable path may be a directory or a single
            // regular file (e.g. a repository's packed-refs): an existing
            // file is a valid file grant and is kept as-is -- never created,
            // replaced or rejected here. A missing path is created as a
            // directory (the launch still fails closed when it cannot be).
            if std::fs::metadata(&norm).is_ok() {
                continue;
            }
            std::fs::create_dir_all(&norm).map_err(|e| {
                format!(
                    "sandbox policy writable path {} cannot be created: {e}",
                    norm.display()
                )
            })?;
            if let Ok(m) = std::fs::metadata(&norm) {
                if !m.is_dir() {
                    return Err(format!(
                        "sandbox policy writable path {} is not a directory",
                        norm.display()
                    ));
                }
            }
        }
        if let Some(ref g) = self.grants {
            for p in &g.rw_paths {
                // A granted rw path may be a directory (created when missing,
                // the launch still fails closed when it cannot be) or a single
                // regular file: an existing file is a valid file grant and is
                // kept as-is -- never created, replaced or rejected here.
                if std::fs::metadata(p).is_ok() {
                    continue;
                }
                std::fs::create_dir_all(p).map_err(|e| {
                    format!(
                        "sandbox policy granted rw path {} cannot be created: {e}",
                        p.display()
                    )
                })?;
                if let Ok(m) = std::fs::metadata(p) {
                    if !m.is_dir() {
                        return Err(format!(
                            "sandbox policy granted rw path {} is not a directory",
                            p.display()
                        ));
                    }
                }
            }
        }
        Ok(())
    }

    /// Adds every credential of the pod to the policy's `hide` list so a
    /// sandboxed agent can never read any of them. This is the ONE place the
    /// launcher hides agent credentials; every sandboxed entry point (jobs,
    /// sessions, engine starts, `sandbox-exec`) calls it. Hides:
    /// - the operator token file (`KUBEADP_API_TOKEN_FILE`) - the credential
    ///   that guards the host's `/api/v1` and A2A surface;
    /// - the jobset root key file (`KUBEADP_JOBSET_ROOT_KEY_FILE`) - the root
    ///   of trust that derives every jobset secret (agents only ever see
    ///   their DERIVED per-jobset secret through the `secret` channel);
    /// - the DIRECTORY containing the A2A mesh service account token file
    ///   (`KUBEADP_A2A_SA_TOKEN_FILE`) - the pod's mesh credential for A2A
    ///   peer traffic;
    /// - the DIRECTORY containing the operator server token file
    ///   (`KUBEADP_TOKEN_FILE`) - the pod's credential for the operator REST
    ///   API.
    ///
    /// A run never reads these files: it authenticates with its own per-run
    /// credentials (its access kubeconfig/token, and the A2A delivery socket,
    /// which the host stamps and authenticates host-side). Hiding the mesh
    /// directories - not just the two files - closes the sibling-file
    /// exposure inside the shared mesh secret mount.
    ///
    /// Each part is a no-op when the corresponding file is not configured,
    /// and `with_hidden_path` is idempotent, so the shared mesh parent
    /// directory is added at most once.
    pub fn hide_agent_credentials(self) -> Self {
        let mut policy = self
            .with_hidden_path(operator_token_file_path().as_deref())
            .with_hidden_path(jobset_root_key_file_path().as_deref());
        for token_file in [mesh_token_file_path(), server_token_file_path()] {
            let Some(parent) = token_file
                .as_deref()
                .and_then(Path::parent)
                .filter(|p| !p.as_os_str().is_empty())
            else {
                continue;
            };
            policy = policy.with_hidden_path(Some(parent));
        }
        policy
    }

    /// Adds `CLAUDE_CODE_OAUTH_TOKEN` to the policy's `env_allow` list so a
    /// claude-engine job receives the pod's durable claude login through the
    /// env_allow filter. Callers use it ONLY for claude-engine job policies
    /// (antigravity jobs keep the default allowlist). Idempotent: an entry already
    /// present (e.g. a hand-written policy) is not duplicated. The allowlist
    /// carries the variable NAME only: the token VALUE stays in the pod
    /// environment and reaches the job exclusively through the filtered
    /// process env (`build_agent_env`), never through the policy file, argv
    /// or any log line.
    pub fn allow_claude_oauth_env(mut self) -> Self {
        let var = CLAUDE_OAUTH_TOKEN_ENV.to_string();
        if !self.env_allow.iter().any(|p| p == &var) {
            self.env_allow.push(var);
        }
        self
    }

    /// Allows the per-job XDG base directory variables (`XDG_DATA_HOME`,
    /// `XDG_STATE_HOME`, `XDG_CACHE_HOME`) through the sandbox env filter
    /// without going through the user-controlled `KUBEADP_SANDBOX_ENV_ALLOW`.
    pub fn allow_xdg_env(mut self) -> Self {
        for var in ["XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"] {
            if !self.env_allow.iter().any(|p| p == var) {
                self.env_allow.push(var.to_string());
            }
        }
        self
    }

    /// Adds `path` to the policy's `hide` list so a sandboxed agent can never
    /// read it. No-op when `path` is `None`. Idempotent: an already-hidden
    /// path is not duplicated.
    /// Follows symlinks and Kubernetes secret volume structures, hiding both the lexical
    /// path, the canonical path, and any intermediate `..data` / timestamp directory paths.
    pub fn with_hidden_path(mut self, path: Option<&Path>) -> Self {
        if let Some(path) = path {
            for p in expand_hidden_path(path) {
                if !self.hide.iter().any(|h| h == &p) {
                    self.hide.push(p);
                }
            }
        }
        self
    }

    /// Appends extra read-only paths to the policy. Duplicates are ignored.
    pub fn with_extra_ro_paths(mut self, paths: &[PathBuf]) -> Self {
        for p in paths {
            if !self.ro.iter().any(|existing| existing == p) {
                self.ro.push(p.clone());
            }
        }
        self
    }

    /// Appends an executable's path and its parent directory to the policy's
    /// read-only list when `program` is absolute (matching `for_job` for
    /// custom-mounted engine binaries).
    pub fn with_program_ro_paths(self, program: &Path) -> Self {
        if !program.is_absolute() {
            return self;
        }
        let mut paths = vec![program.to_path_buf()];
        if let Some(parent) = program.parent() {
            if !parent.as_os_str().is_empty() && parent != Path::new("/") {
                paths.push(parent.to_path_buf());
            }
        }
        self.with_extra_ro_paths(&paths)
    }

    /// Appends extra environment allow-list patterns to the policy. Duplicates are ignored.
    pub fn with_extra_env_allow(mut self, envs: &[String]) -> Self {
        for e in envs {
            if !self.env_allow.iter().any(|existing| existing == e) {
                self.env_allow.push(e.clone());
            }
        }
        self
    }

    /// Updates or replaces the jobs root directory in the policy's `hide` list
    /// with `<workspace_root>/<jobs_dir_name>`.
    ///
    /// If an existing hide entry matches either `<workspace_root>/<jobs_dir_name>`
    /// or the default `<default_workspace_root()>/<default_jobs_dir_name()>`, it is replaced.
    /// Otherwise, the new path is appended.
    pub fn with_workspace_root(
        mut self,
        workspace_root: &Path,
        jobs_dir_name: Option<&str>,
    ) -> Self {
        let dir_name = jobs_dir_name
            .map(|s| s.trim())
            .filter(|s| !s.is_empty())
            .unwrap_or(".agent-jobs");
        let target = workspace_root.join(dir_name);
        let default_target = default_workspace_root().join(default_jobs_dir_name());

        let mut replaced = false;
        for entry in self.hide.iter_mut() {
            if *entry == default_target || *entry == target {
                *entry = target.clone();
                replaced = true;
                break;
            }
        }
        if !replaced && !self.hide.iter().any(|h| h == &target) {
            self.hide.push(target);
        }
        self
    }

    /// Sets or replaces the `shared_rw` paths for the policy.
    pub fn with_shared_rw(mut self, shared_rw: Vec<PathBuf>) -> Self {
        self.shared_rw = shared_rw;
        self
    }

    /// Skips non-existent `ro` paths with a warning on stderr.
    /// Missing `ro` paths (default or from `sandbox_ro_paths`) do not abort setup,
    /// while missing `rw`, `hide`, or `secret` paths remain fail-closed.
    pub fn filter_missing_ro_paths(&mut self) {
        self.ro.retain(|p| {
            if !p.exists() {
                eprintln!("sandbox: ro path {} does not exist, skipped", p.display());
                false
            } else {
                true
            }
        });
    }
}

/// The paths to hide for one configured secret file: the path as configured. (The gVisor and
/// Landlock backends hide the file the path resolves to; an earlier variant that also added the
/// Kubernetes secret-volume `..data` and timestamp directories made every job fail at sandbox
/// setup, because the directory overmount hides the file below it before its own bind.)
pub fn expand_hidden_path(path: &Path) -> Vec<PathBuf> {
    vec![path.to_path_buf()]
}

/// Returns true if an environment variable name is strictly denied from being passed to sandboxed jobs.
/// Hard-denies:
/// - KUBEADP_API_TOKEN*
/// - KUBEADP_JOBSET_ROOT_KEY*
/// - KUBEADP_GIT_*
/// - Any variable ending in _TOKEN_FILE or _ROOT_KEY_FILE
/// - Any variable whose value in the host environment matches the operator token file or jobset root key file path
///
/// Note: `KUBEADP_A2A_INBOX_TOKEN` is deliberately NOT denied. It is the
/// per-run derived bearer token the sandboxed A2A inbox receive side uses to
/// authenticate against the pod-local inbox HTTP API, so it must reach the
/// sandbox (it is in the default `env_allow`). It is not an operator or
/// root-key secret.
pub fn is_env_denied(var_name: &str) -> bool {
    if var_name.starts_with("KUBEADP_API_TOKEN")
        || var_name.starts_with("KUBEADP_JOBSET_ROOT_KEY")
        || var_name.starts_with("KUBEADP_GIT_")
        || var_name == "AGENT_ORCHESTRATE_TOKEN"
        || var_name == "AGENT_RUN_HINDSIGHT_API_KEY"
        || var_name == "OPENCODE_PASSWORD"
        || var_name == "OPENCODE_SERVER_PASSWORD"
        || var_name == "KUBEADP_REPO_SYNC_TOKEN"
        || var_name.ends_with("_TOKEN_FILE")
        || var_name.ends_with("_ROOT_KEY_FILE")
    {
        return true;
    }
    // Also check if the variable's value in the current environment names the operator token or root key file
    if let Ok(val) = std::env::var(var_name) {
        let val_trimmed = val.trim();
        if !val_trimmed.is_empty() {
            let p = Path::new(val_trimmed);
            if let Some(token_p) = operator_token_file_path() {
                if p == token_p
                    || matches!(
                        (std::fs::canonicalize(p), std::fs::canonicalize(&token_p)),
                        (Ok(a), Ok(b)) if a == b
                    )
                {
                    return true;
                }
            }
            if let Some(root_p) = jobset_root_key_file_path() {
                if p == root_p
                    || matches!(
                        (std::fs::canonicalize(p), std::fs::canonicalize(&root_p)),
                        (Ok(a), Ok(b)) if a == b
                    )
                {
                    return true;
                }
            }
        }
    }
    false
}

/// Environment variable naming the operator token file (config key
/// `api_token_file`). Mirrors `crate::core::server::token::API_TOKEN_FILE_ENV`;
/// duplicated here because the sandbox module is compiled without the `server`
/// feature (a cli-only build) and so cannot reference that module.
const API_TOKEN_FILE_ENV: &str = "KUBEADP_API_TOKEN_FILE";

/// The absolute path of the operator token file (the file named by
/// `KUBEADP_API_TOKEN_FILE`, config key `api_token_file`), if configured.
///
/// This is the credential that guards the host's `/api/v1` and A2A surface; an
/// agent must never be able to read it, so every sandbox policy the launcher
/// builds hides this path. `None` means the host has no operator token file
/// configured.
pub fn operator_token_file_path() -> Option<PathBuf> {
    std::env::var(API_TOKEN_FILE_ENV)
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .map(PathBuf::from)
}

/// Environment variable naming the jobset root key file (config key
/// `jobset_root_key_file`). Mirrors
/// `crate::core::jobset::ROOT_KEY_FILE_ENV`; duplicated here because the
/// sandbox module is compiled without the `server` feature (a cli-only build)
/// and so cannot reference that module.
const JOBSET_ROOT_KEY_FILE_ENV: &str = "KUBEADP_JOBSET_ROOT_KEY_FILE";

/// The absolute path of the jobset root key file (the file named by
/// `KUBEADP_JOBSET_ROOT_KEY_FILE`, config key `jobset_root_key_file`), if
/// configured.
///
/// This is the root of trust that derives every jobset secret; an agent must
/// never be able to read it, so every sandbox policy the launcher builds hides
/// this path. `None` means the host has no root key file configured.
pub fn jobset_root_key_file_path() -> Option<PathBuf> {
    std::env::var(JOBSET_ROOT_KEY_FILE_ENV)
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .map(PathBuf::from)
}

/// Environment variable naming the A2A mesh service account token file (the
/// file the worker pod mounts for A2A peer traffic). Mirrors the operator's
/// `KUBEADP_A2A_SA_TOKEN_FILE`; duplicated here because the sandbox module is
/// compiled without the `server` feature (a cli-only build) and so cannot
/// reference that module.
const MESH_TOKEN_FILE_ENV: &str = "KUBEADP_A2A_SA_TOKEN_FILE";

/// The absolute path of the A2A mesh service account token file (the file
/// named by `KUBEADP_A2A_SA_TOKEN_FILE`), if configured.
///
/// This is the pod's mesh credential for A2A peer traffic; an agent must
/// never be able to read it, so every sandbox policy the launcher builds
/// hides the directory that contains it. `None` means the host has no mesh
/// token file configured.
pub fn mesh_token_file_path() -> Option<PathBuf> {
    std::env::var(MESH_TOKEN_FILE_ENV)
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .map(PathBuf::from)
}

/// Environment variable naming the operator server token file (the file the
/// worker pod mounts for calls to the operator REST API). Mirrors the
/// operator's `KUBEADP_TOKEN_FILE`; duplicated here because the sandbox
/// module is compiled without the `server` feature (a cli-only build) and so
/// cannot reference that module.
const SERVER_TOKEN_FILE_ENV: &str = "KUBEADP_TOKEN_FILE";

/// The absolute path of the operator server token file (the file named by
/// `KUBEADP_TOKEN_FILE`), if configured.
///
/// This is the pod's credential for the operator REST API; an agent must
/// never be able to read it, so every sandbox policy the launcher builds
/// hides the directory that contains it. `None` means the host has no server
/// token file configured.
pub fn server_token_file_path() -> Option<PathBuf> {
    std::env::var(SERVER_TOKEN_FILE_ENV)
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .map(PathBuf::from)
}

/// Validates a single path intended for `sandbox_ro_paths` or extra read-only mounts.
/// Path must be non-empty, absolute, and contain no '..' components.
pub fn validate_sandbox_ro_path(path: &Path) -> Result<(), String> {
    if path.as_os_str().is_empty() {
        return Err("sandbox_ro_paths: path entry must not be empty".to_string());
    }
    if !path.is_absolute() {
        return Err(format!(
            "sandbox_ro_paths: path '{}' must be absolute",
            path.display()
        ));
    }
    for comp in path.components() {
        if let std::path::Component::ParentDir = comp {
            return Err(format!(
                "sandbox_ro_paths: path '{}' must not contain '..'",
                path.display()
            ));
        }
    }
    Ok(())
}

/// Parses and validates a colon-separated string of paths from `KUBEADP_SANDBOX_RO_PATHS`.
pub fn parse_sandbox_ro_paths(raw: &str) -> Result<Vec<PathBuf>, String> {
    let mut paths = Vec::new();
    for part in raw.split(':') {
        let trimmed = part.trim();
        if trimmed.is_empty() {
            continue;
        }
        let p = PathBuf::from(trimmed);
        validate_sandbox_ro_path(&p)?;
        if !paths.contains(&p) {
            paths.push(p);
        }
    }
    Ok(paths)
}

/// Validates a single glob pattern for `sandbox_env_allow`.
/// Non-empty, only characters matching `^[A-Za-z0-9_*]+$`.
pub fn validate_sandbox_env_allow_pattern(pattern: &str) -> Result<(), String> {
    if pattern.is_empty() {
        return Err("sandbox_env_allow: pattern must not be empty".to_string());
    }
    for c in pattern.chars() {
        if !c.is_ascii_alphanumeric() && c != '_' && c != '*' {
            return Err(format!(
                "sandbox_env_allow: invalid pattern '{pattern}': only [A-Za-z0-9_*] allowed"
            ));
        }
    }
    Ok(())
}

/// Parses and validates a comma-separated string of patterns from `KUBEADP_SANDBOX_ENV_ALLOW`.
pub fn parse_sandbox_env_allow(raw: &str) -> Result<Vec<String>, String> {
    let mut patterns = Vec::new();
    for part in raw.split(',') {
        let trimmed = part.trim();
        if trimmed.is_empty() {
            continue;
        }
        validate_sandbox_env_allow_pattern(trimmed)?;
        if !patterns.iter().any(|p| p == trimmed) {
            patterns.push(trimmed.to_string());
        }
    }
    Ok(patterns)
}

/// Validates that a granted path in a sandbox policy is absolute, not root or forbidden system dirs,
/// and has no path traversal components ('..').
pub fn validate_policy_grant_path(path: &Path, field: &str) -> Result<(), String> {
    if path.as_os_str().is_empty() {
        return Err(format!(
            "Sandbox policy error: field 'grants.{}' contains an empty path entry",
            field
        ));
    }
    if !path.is_absolute() {
        return Err(format!(
            "Sandbox policy error: field 'grants.{}' contains non-absolute path '{}'",
            field,
            path.display()
        ));
    }
    let s = path.to_string_lossy();
    if s == "/" || s == "/proc" || s.starts_with("/proc/") || s == "/dev" || s.starts_with("/dev/")
    {
        return Err(format!(
            "Sandbox policy error: field 'grants.{}' contains forbidden path '{}'",
            field,
            path.display()
        ));
    }
    for comp in path.components() {
        if let std::path::Component::ParentDir = comp {
            return Err(format!(
                "Sandbox policy error: field 'grants.{}' contains parent traversal '..' in '{}'",
                field,
                path.display()
            ));
        }
    }
    Ok(())
}

/// Validates that a secret destination is a path relative to the private tmp:
/// not empty, not absolute, no traversal components, no NUL bytes.
fn validate_policy_secret_dest(dest: &str) -> Result<(), String> {
    if dest.is_empty() {
        return Err("Sandbox policy error: field 'secret.dest' is empty".to_string());
    }
    if dest.contains('\0') {
        return Err("Sandbox policy error: field 'secret.dest' contains a NUL byte".to_string());
    }
    if dest.starts_with('/') {
        return Err(format!(
            "Sandbox policy error: field 'secret.dest' must be relative to the private tmp, got absolute path '{dest}'"
        ));
    }
    for comp in Path::new(dest).components() {
        if let std::path::Component::ParentDir = comp {
            return Err(format!(
                "Sandbox policy error: field 'secret.dest' contains parent traversal '..' in '{dest}'"
            ));
        }
    }
    Ok(())
}

/// Validates an environment variable name in a sandbox policy grant: valid identifier, trailing '*' allowed only.
fn validate_policy_grant_env_name(name: &str) -> Result<(), String> {
    if name.is_empty() {
        return Err(
            "Sandbox policy error: field 'grants.env' contains empty variable name".to_string(),
        );
    }
    let (ident, has_wildcard) = if let Some(stripped) = name.strip_suffix('*') {
        (stripped, true)
    } else {
        (name, false)
    };
    if has_wildcard && ident.contains('*') {
        return Err(format!(
            "Sandbox policy error: field 'grants.env' has '*' not at the trailing position in '{}'",
            name
        ));
    }
    if ident.is_empty() && has_wildcard {
        return Err(format!(
            "Sandbox policy error: field 'grants.env' wildcard '*' requires prefix in '{}'",
            name
        ));
    }
    for c in ident.chars() {
        if !c.is_ascii_alphanumeric() && c != '_' {
            return Err(format!(
                "Sandbox policy error: field 'grants.env' contains invalid identifier character '{c}' in '{name}'"
            ));
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_parse_valid_policy() {
        let json = r#"{
            "agent_id": "job-7",
            "jobset_id": "js-1",
            "rw": ["/workspace/.agent-jobs/sample/ab12"],
            "ro": ["/usr", "/lib", "/lib64", "/bin", "/sbin", "/etc", "/opt/tools"],
            "shared_rw": ["/home/agent"],
            "hide": ["/workspace/.agent-jobs"],
            "tmp": "auto",
            "secret": {"fd": 3, "dest": "secret"},
            "env_allow": ["PATH", "HOME", "LANG", "TERM", "SSL_CERT_FILE", "REQUESTS_CA_BUNDLE", "NODE_USE_SYSTEM_CA", "A2A_*", "KUBEADP_*"],
            "net": "shared"
        }"#;

        let policy = SandboxPolicy::parse_json(json).expect("valid policy should parse");
        assert_eq!(policy.agent_id.as_deref(), Some("job-7"));
        assert_eq!(policy.jobset_id.as_deref(), Some("js-1"));
        assert_eq!(
            policy.rw,
            vec![PathBuf::from("/workspace/.agent-jobs/sample/ab12")]
        );
        assert_eq!(
            policy.ro,
            vec![
                PathBuf::from("/usr"),
                PathBuf::from("/lib"),
                PathBuf::from("/lib64"),
                PathBuf::from("/bin"),
                PathBuf::from("/sbin"),
                PathBuf::from("/etc"),
                PathBuf::from("/opt/tools"),
            ]
        );
        assert_eq!(policy.shared_rw, vec![PathBuf::from("/home/agent")]);
        assert_eq!(
            policy.secret,
            Some(SecretConfig {
                fd: 3,
                dest: "secret".to_string()
            })
        );
        assert_eq!(policy.net, "shared");
        assert!(policy.is_env_allowed("PATH"));
        assert!(policy.is_env_allowed("A2A_SOMETHING"));
        assert!(policy.is_env_allowed("KUBEADP_ROLE"));
        assert!(!policy.is_env_allowed("EXAMPLE_API_TOKEN"));
    }

    #[test]
    fn test_allow_claude_oauth_env_name_only() {
        // The default for_job policy does NOT pass the claude OAuth token env
        // (the name matches no literal and no wildcard pattern), so antigravity jobs
        // keep it out of their environment.
        let base = SandboxPolicy::for_job(
            "job-71",
            Path::new("/workspace/.agent-jobs/project-a/job-71"),
            None,
            None,
            None,
        );
        assert!(!base.is_env_allowed(CLAUDE_OAUTH_TOKEN_ENV));

        // The claude-job policy adds the NAME to `env_allow` so the pod's
        // CLAUDE_CODE_OAUTH_TOKEN value passes the sandbox-exec env filter
        // into the agent process.
        let policy = base.clone().allow_claude_oauth_env();
        assert!(policy.is_env_allowed(CLAUDE_OAUTH_TOKEN_ENV));

        // Idempotent: a second call does not duplicate the entry.
        let policy = policy.allow_claude_oauth_env();
        assert_eq!(
            policy
                .env_allow
                .iter()
                .filter(|p| *p == CLAUDE_OAUTH_TOKEN_ENV)
                .count(),
            1
        );

        // Only the NAME is ever serialized: the policy JSON lists the env var
        // name and never a token VALUE (values ride the filtered process
        // environment via `filter_env`, which never feeds the policy file).
        let json = serde_json::to_string(&policy).unwrap();
        assert!(json.contains(CLAUDE_OAUTH_TOKEN_ENV));
        assert!(!json.contains("oat01-fake-token-value"));
    }

    #[test]
    fn test_filter_env_passes_claude_token_value() {
        // The env filter passes the token VALUE from the worker pod's
        // environment to the job process when the policy allows the NAME;
        // other secret-named variables stay filtered out.
        let policy = SandboxPolicy::for_job(
            "job-71",
            Path::new("/workspace/.agent-jobs/project-a/job-71"),
            None,
            None,
            None,
        )
        .allow_claude_oauth_env();
        let env = [
            ("PATH".to_string(), "/usr/bin".to_string()),
            (
                CLAUDE_OAUTH_TOKEN_ENV.to_string(),
                "oat01-fake-token-value".to_string(),
            ),
            ("EXAMPLE_API_TOKEN".to_string(), "vj-secret".to_string()),
        ];
        let filtered = policy.filter_env(env.iter().map(|(k, v)| (k.as_str(), v.as_str())));
        assert!(filtered.contains(&(
            CLAUDE_OAUTH_TOKEN_ENV.to_string(),
            "oat01-fake-token-value".to_string()
        )));
        assert!(filtered.iter().all(|(k, _)| k != "EXAMPLE_API_TOKEN"));

        // Without the allowlist entry the same variable is dropped entirely.
        let denied = SandboxPolicy::for_job(
            "job-71",
            Path::new("/workspace/.agent-jobs/project-a/job-71"),
            None,
            None,
            None,
        );
        let filtered = denied.filter_env(env.iter().map(|(k, v)| (k.as_str(), v.as_str())));
        assert!(filtered.iter().all(|(k, _)| k != CLAUDE_OAUTH_TOKEN_ENV));
    }

    #[test]
    fn test_unknown_key_rejected() {
        let json = r#"{
            "rw": ["/workspace"],
            "unknown_field": 123
        }"#;
        let err = SandboxPolicy::parse_json(json).unwrap_err();
        assert!(err.contains("unknown field"), "error was: {err}");
    }

    #[test]
    fn test_net_default_host_and_accepted_values() {
        // No `net` field: the default is `host` (today's behaviour, opt-out).
        let policy = SandboxPolicy::parse_json(r#"{"rw": ["/workspace"]}"#).expect("parse");
        assert_eq!(policy.net, "host");
        // Default::default() carries the host default too.
        assert_eq!(SandboxPolicy::default().net, "host");
        // The legacy `shared` alias stays accepted (same behaviour as host).
        let policy = SandboxPolicy::parse_json(r#"{"net": "shared"}"#).expect("parse");
        assert_eq!(policy.net, "shared");
        // The opt-in `relay` value is accepted.
        let policy = SandboxPolicy::parse_json(r#"{"net": "relay"}"#).expect("parse");
        assert_eq!(policy.net, "relay");
        // An unknown value is rejected at parse time.
        let err = SandboxPolicy::parse_json(r#"{"net": "bridged"}"#).unwrap_err();
        assert!(
            err.contains("unknown net value"),
            "error must name the net value: {err}"
        );
    }

    #[test]
    fn test_write_policy_file_roundtrip_and_failure() {
        let dir = tempfile::tempdir().unwrap();
        let policy = SandboxPolicy::for_job(
            "job-write1",
            std::path::Path::new("/workspace/.agent-jobs/project-a/job-write1"),
            None,
            None,
            None,
        );

        let path = dir.path().join("policy.json");
        SandboxPolicy::write_policy_file(&policy, &path).expect("policy write must succeed");
        let on_disk = std::fs::read_to_string(&path).unwrap();
        let reparsed = SandboxPolicy::parse_json(&on_disk).expect("written policy must reparse");
        assert_eq!(reparsed, policy);

        // A path under a missing directory must fail with a descriptive error.
        let bad_path = dir.path().join("no-such-dir").join("policy.json");
        let err = SandboxPolicy::write_policy_file(&policy, &bad_path).unwrap_err();
        assert!(
            err.contains("failed to write sandbox policy"),
            "unexpected error: {err}"
        );
    }

    #[test]
    fn test_hide_calculation_and_preservation() {
        let policy = SandboxPolicy {
            rw: vec![
                PathBuf::from("/workspace/.agent-jobs/project-a/job1"),
                PathBuf::from("/tmp/other"),
            ],
            hide: vec![PathBuf::from("/workspace/.agent-jobs")],
            ..Default::default()
        };

        // Check which rw entries are under the hide path
        let hide_dir = &policy.hide[0];
        let sub_rws: Vec<_> = policy
            .rw
            .iter()
            .filter(|rw| rw.starts_with(hide_dir) && *rw != hide_dir)
            .collect();
        assert_eq!(sub_rws.len(), 1);
        assert_eq!(
            sub_rws[0].strip_prefix(hide_dir).unwrap(),
            Path::new("project-a/job1")
        );
    }

    // F2 (R09): every writable policy path (rw, shared_rw and the private tmp)
    // must exist as a real directory, or the launch fails closed (exit 125).
    #[test]
    fn test_ensure_writable_dirs_creates_missing_paths() {
        let dir = tempfile::tempdir().unwrap();
        let policy = SandboxPolicy {
            rw: vec![dir.path().join("rw/deep/nested")],
            shared_rw: vec![dir.path().join("shared")],
            tmp: dir.path().join("tmp").to_string_lossy().to_string(),
            ..Default::default()
        };
        let private_tmp = policy.private_tmp_path();
        policy
            .ensure_writable_dirs(private_tmp.as_deref())
            .expect("all writable paths must be created");
        for p in [
            dir.path().join("rw/deep/nested"),
            dir.path().join("shared"),
            dir.path().join("tmp"),
        ] {
            assert!(p.is_dir(), "expected dir {p:?} to exist");
        }
    }

    // F2 (R09): an rw path rooted at an uncreatable location (system paths,
    // or a regular file used as a parent) must fail the launch, never silently
    // drop the writable grant.
    #[test]
    fn test_ensure_writable_dirs_fails_closed_on_uncreatable_path() {
        let dir = tempfile::tempdir().unwrap();
        let policy = SandboxPolicy {
            rw: vec![PathBuf::from("/proc/hl86-nonexistent/deeply/nested")],
            ..Default::default()
        };
        let err = policy
            .ensure_writable_dirs(None)
            .expect_err("an uncreatable rw path must fail closed");
        assert!(
            err.contains("cannot be created") || err.contains("not a directory"),
            "error must explain the writable-path problem: {err}"
        );

        // A regular file used as a parent (file-as-directory) also fails.
        let blocker = dir.path().join("blocker");
        std::fs::write(&blocker, b"x").unwrap();
        let policy2 = SandboxPolicy {
            rw: vec![blocker.join("sub")], // under a regular file
            ..Default::default()
        };
        let err2 = policy2
            .ensure_writable_dirs(None)
            .expect_err("a writable path under a file must fail closed");
        assert!(
            err2.contains("cannot be created") || err2.contains("not a directory"),
            "error must explain the writable-path problem: {err2}"
        );
    }

    // F2: a relative writable path is resolved against the private tmp, so it
    // lands inside the agent's own scratch (matching plan_mounts).
    #[test]
    fn test_ensure_writable_dirs_resolves_relative_against_private_tmp() {
        let dir = tempfile::tempdir().unwrap();
        let policy = SandboxPolicy {
            rw: vec![PathBuf::from("work")],
            shared_rw: Vec::new(),
            tmp: dir.path().to_string_lossy().to_string(),
            ..Default::default()
        };
        let private_tmp = policy.private_tmp_path();
        policy
            .ensure_writable_dirs(private_tmp.as_deref())
            .expect("relative writable path resolved to private tmp must exist");
        assert!(
            private_tmp.unwrap().join("work").is_dir(),
            "relative rw path must be created under the private tmp"
        );
    }

    #[test]
    fn test_with_hidden_path_adds_and_is_idempotent() {
        let base = SandboxPolicy::for_job(
            "job-h",
            Path::new("/w/.agent-jobs/h/job-h"),
            None,
            None,
            None,
        );
        let token = Path::new("/run/secrets/api-token");
        let p1 = base.clone().with_hidden_path(Some(token));
        assert!(p1
            .hide
            .iter()
            .any(|h| h.as_path() == Path::new("/run/secrets/api-token")));
        // Idempotent: a second call does not duplicate the entry.
        let p2 = p1.with_hidden_path(Some(token));
        let n = p2
            .hide
            .iter()
            .filter(|h| h.as_path() == Path::new("/run/secrets/api-token"))
            .count();
        assert_eq!(n, 1);
        // None: the policy is unchanged.
        let unchanged = base.hide.len();
        let p3 = base.clone().with_hidden_path(None);
        assert_eq!(p3.hide.len(), unchanged);
    }

    #[test]
    fn test_hide_agent_credentials_reads_env() {
        let _guard = crate::test_env_lock();
        // `hide_agent_credentials` maps the configured credential file paths
        // into the `hide` list. Asserted via the pure `with_hidden_path`
        // on the same resolved values (avoids mutating the process env, which
        // is shared with the token tests).
        let base = SandboxPolicy::for_job(
            "job-h",
            Path::new("/w/.agent-jobs/h/job-h"),
            None,
            None,
            None,
        );
        let p = base.hide_agent_credentials();
        if let Some(path) = operator_token_file_path() {
            assert!(p.hide.iter().any(|h| h.as_path() == path.as_path()));
        }
        if let Some(path) = jobset_root_key_file_path() {
            assert!(p.hide.iter().any(|h| h.as_path() == path.as_path()));
        }
        for path in [mesh_token_file_path(), server_token_file_path()]
            .into_iter()
            .flatten()
        {
            let parent = path
                .parent()
                .filter(|p| !p.as_os_str().is_empty())
                .expect("token file path has a parent directory");
            assert!(p.hide.iter().any(|h| h.as_path() == parent));
        }
        // The mesh and server token files live in the same directory; the
        // shared parent must be hidden exactly once.
        if mesh_token_file_path().is_some() && server_token_file_path().is_some() {
            let m = mesh_token_file_path().unwrap();
            let s = server_token_file_path().unwrap();
            if m.parent() == s.parent() {
                let parent = m.parent().unwrap();
                let count = p.hide.iter().filter(|h| h.as_path() == parent).count();
                assert_eq!(count, 1, "shared mesh directory hidden once");
            }
        }
    }

    /// Saves the four credential-file env vars, runs `f`, then restores them.
    fn with_credential_env<R>(f: impl FnOnce() -> R) -> R {
        let saved = [
            (MESH_TOKEN_FILE_ENV, std::env::var_os(MESH_TOKEN_FILE_ENV)),
            (
                SERVER_TOKEN_FILE_ENV,
                std::env::var_os(SERVER_TOKEN_FILE_ENV),
            ),
            (API_TOKEN_FILE_ENV, std::env::var_os(API_TOKEN_FILE_ENV)),
            (
                JOBSET_ROOT_KEY_FILE_ENV,
                std::env::var_os(JOBSET_ROOT_KEY_FILE_ENV),
            ),
        ];
        let result = f();
        for (name, prev) in saved {
            match prev {
                Some(v) => std::env::set_var(name, v),
                None => std::env::remove_var(name),
            }
        }
        result
    }

    // The two mesh token files (SA + server) live in one shared directory of
    // the pod's mesh secret mount. The DIRECTORY is hidden exactly once; the
    // operator token and jobset root key stay hidden as files.
    #[test]
    fn test_hide_agent_credentials_hides_mesh_directories() {
        let _guard = crate::test_env_lock();
        let dir = tempfile::tempdir().unwrap();
        let mesh_dir = dir.path().join("mesh");
        std::fs::create_dir_all(&mesh_dir).unwrap();
        let sa_token = mesh_dir.join("token");
        let server_token = mesh_dir.join("server-token");
        std::fs::write(&sa_token, b"sa").unwrap();
        std::fs::write(&server_token, b"server").unwrap();
        let api_token = dir.path().join("api-token");
        std::fs::write(&api_token, b"api").unwrap();
        let root_key = dir.path().join("jobset-root-key");
        std::fs::write(&root_key, b"root").unwrap();

        with_credential_env(|| {
            std::env::set_var(MESH_TOKEN_FILE_ENV, &sa_token);
            std::env::set_var(SERVER_TOKEN_FILE_ENV, &server_token);
            std::env::set_var(API_TOKEN_FILE_ENV, &api_token);
            std::env::set_var(JOBSET_ROOT_KEY_FILE_ENV, &root_key);

            let base = SandboxPolicy::for_job(
                "job-h",
                Path::new("/w/.agent-jobs/h/job-h"),
                None,
                None,
                None,
            );
            let p = base.hide_agent_credentials();

            let count = p
                .hide
                .iter()
                .filter(|h| h.as_path() == mesh_dir.as_path())
                .count();
            assert_eq!(
                count, 1,
                "shared mesh directory must be hidden exactly once: {:?}",
                p.hide
            );
            for file in [&sa_token, &server_token] {
                assert!(
                    !p.hide.iter().any(|h| h.as_path() == file),
                    "mesh files are hidden via their directory, not named individually"
                );
            }
            assert!(
                p.hide.iter().any(|h| h.as_path() == api_token.as_path()),
                "operator token file must be hidden"
            );
            assert!(
                p.hide.iter().any(|h| h.as_path() == root_key.as_path()),
                "jobset root key file must be hidden"
            );
        });
    }

    // With no credential files configured, `hide_agent_credentials` must not
    // change the policy at all (each part is a no-op).
    #[test]
    fn test_hide_agent_credentials_noop_without_env() {
        let _guard = crate::test_env_lock();
        with_credential_env(|| {
            std::env::remove_var(MESH_TOKEN_FILE_ENV);
            std::env::remove_var(SERVER_TOKEN_FILE_ENV);
            std::env::remove_var(API_TOKEN_FILE_ENV);
            std::env::remove_var(JOBSET_ROOT_KEY_FILE_ENV);

            let base = SandboxPolicy::for_job(
                "job-h",
                Path::new("/w/.agent-jobs/h/job-h"),
                None,
                None,
                None,
            );
            let unchanged = base.clone().hide.len();
            let p = base.hide_agent_credentials();
            assert_eq!(
                p.hide.len(),
                unchanged,
                "no credential files configured: hide list must stay unchanged"
            );
        });
    }

    #[test]
    fn test_worker_grants_rejected() {
        let json = r#"{
            "role": "worker",
            "grants": {
                "ro_paths": ["/opt/tools"]
            }
        }"#;
        let policy: SandboxPolicy = serde_json::from_str(json).unwrap();
        let err = policy.validate().unwrap_err();
        assert!(err.contains("Worker job policy must not specify grants"));
    }

    #[test]
    fn test_session_grants_shape_validation() {
        // Forbidden root /
        let mut policy = SandboxPolicy::for_session(
            "s1",
            Path::new("/tmp"),
            Some(GrantsConfig {
                ro_paths: vec![PathBuf::from("/")],
                ..Default::default()
            }),
        );
        let err = policy.validate().unwrap_err();
        assert!(err.contains("forbidden path '/'"));

        // Forbidden /proc
        policy.grants = Some(GrantsConfig {
            ro_paths: vec![PathBuf::from("/proc/version")],
            ..Default::default()
        });
        let err2 = policy.validate().unwrap_err();
        assert!(err2.contains("forbidden path '/proc/version'"));

        // Non-absolute path
        policy.grants = Some(GrantsConfig {
            rw_paths: vec![PathBuf::from("relative/path")],
            ..Default::default()
        });
        let err3 = policy.validate().unwrap_err();
        assert!(err3.contains("non-absolute path"));

        // Parent traversal
        policy.grants = Some(GrantsConfig {
            rw_paths: vec![PathBuf::from("/workspace/../etc")],
            ..Default::default()
        });
        let err4 = policy.validate().unwrap_err();
        assert!(err4.contains("parent traversal '..'"));

        // Valid grants
        policy.grants = Some(GrantsConfig {
            ro_paths: vec![
                PathBuf::from("/opt/tools"),
                PathBuf::from("/opt/ssh-home-cloud"),
            ],
            rw_paths: vec![PathBuf::from("/workspace"), PathBuf::from("/home/agent")],
            env: vec!["EXAMPLE_*".to_string(), "GH_TOKEN".to_string()],
        });
        assert!(policy.validate().is_ok());
        assert!(policy.is_env_allowed("EXAMPLE_API_TOKEN"));
        assert!(policy.is_env_allowed("GH_TOKEN"));
        assert!(!policy.is_env_allowed("OTHER_SECRET"));
    }

    // The secret destination is written under the private tmp: an absolute or
    // traversal destination would escape it and must be rejected.
    #[test]
    fn test_secret_dest_validation() {
        let base = || {
            let mut p = SandboxPolicy::for_session("s-sec", Path::new("/tmp"), None);
            p.secret = Some(SecretConfig {
                fd: 3,
                dest: "secret".to_string(),
            });
            p
        };

        // A nested relative destination is valid.
        let mut ok = base();
        ok.secret.as_mut().unwrap().dest = "secret/creds".to_string();
        assert!(ok.validate().is_ok());

        // An absolute destination would replace the private tmp base.
        let mut abs = base();
        abs.secret.as_mut().unwrap().dest = "/tmp/x".to_string();
        let err = abs.validate().unwrap_err();
        assert!(err.contains("must be relative"), "{err}");

        // Parent traversal would escape the private tmp.
        for dest in ["../x", "a/../../x"] {
            let mut p = base();
            p.secret.as_mut().unwrap().dest = dest.to_string();
            let err = p.validate().unwrap_err();
            assert!(err.contains("parent traversal"), "{dest}: {err}");
        }

        // An empty destination is rejected.
        let mut empty = base();
        empty.secret.as_mut().unwrap().dest = String::new();
        let err = empty.validate().unwrap_err();
        assert!(err.contains("empty"), "{err}");

        // A NUL byte in the destination is rejected.
        let mut nul = base();
        nul.secret.as_mut().unwrap().dest = "a\0b".to_string();
        let err = nul.validate().unwrap_err();
        assert!(err.contains("NUL"), "{err}");
    }

    // Grants entries may be files or directories: a single regular file (e.g. a
    // kubeconfig inside a mounted-secret directory) validates like a directory.
    #[test]
    fn test_grant_paths_may_be_files_or_directories() {
        let dir = tempfile::tempdir().unwrap();
        let file = dir.path().join("config");
        std::fs::write(&file, b"kubeconfig").unwrap();
        let subdir = dir.path().join("secrets");
        std::fs::create_dir_all(&subdir).unwrap();

        let policy = SandboxPolicy::for_session(
            "s-files",
            Path::new("/tmp"),
            Some(GrantsConfig {
                ro_paths: vec![file.clone(), subdir.clone()],
                rw_paths: vec![file.clone()],
                ..Default::default()
            }),
        );
        assert!(
            policy.validate().is_ok(),
            "file and directory grants must both validate"
        );
    }

    // An empty grant entry is rejected with a clear error (never silently
    // normalized into `/` or a wildcard).
    #[test]
    fn test_grant_empty_path_entry_rejected() {
        let policy = SandboxPolicy::for_session(
            "s-empty",
            Path::new("/tmp"),
            Some(GrantsConfig {
                ro_paths: vec![PathBuf::from("")],
                ..Default::default()
            }),
        );
        let err = policy.validate().unwrap_err();
        assert!(
            err.contains("empty path entry"),
            "error must name the empty entry: {err}"
        );

        let mut policy2 = SandboxPolicy::for_session("s-empty2", Path::new("/tmp"), None);
        policy2.grants = Some(GrantsConfig {
            rw_paths: vec![PathBuf::from("")],
            ..Default::default()
        });
        let err2 = policy2.validate().unwrap_err();
        assert!(err2.contains("empty path entry"), "error was: {err2}");
    }

    // F-grants: `ensure_writable_dirs` keeps a granted rw FILE as-is (never
    // creates or replaces it), creates a missing directory grant, and keeps an
    // existing directory grant untouched.
    #[test]
    fn test_ensure_writable_dirs_keeps_single_file_grants() {
        let dir = tempfile::tempdir().unwrap();
        let file_grant = dir.path().join("mounted-secret/config");
        std::fs::create_dir_all(file_grant.parent().unwrap()).unwrap();
        std::fs::write(&file_grant, b"secret").unwrap();
        let dir_grant = dir.path().join("created/dir");

        let policy = SandboxPolicy::for_session(
            "s-filegrant",
            Path::new("/tmp"),
            Some(GrantsConfig {
                rw_paths: vec![file_grant.clone(), dir_grant.clone()],
                ..Default::default()
            }),
        );
        policy
            .ensure_writable_dirs(None)
            .expect("a file grant and a creatable dir grant must both succeed");
        // The file grant was neither replaced by a directory nor dropped.
        assert!(
            file_grant.is_file(),
            "granted file must stay a regular file"
        );
        assert!(
            dir_grant.is_dir(),
            "missing directory grant must be created"
        );
    }

    // An ordinary (non-grant) rw path may also be an existing regular file --
    // the job's own repository's packed-refs is granted writable that way.
    // `ensure_writable_dirs` must keep it as a file, create a missing rw
    // directory, and still fail closed on an uncreatable one.
    #[test]
    fn test_ensure_writable_dirs_keeps_an_existing_rw_file() {
        let dir = tempfile::tempdir().unwrap();
        let file = dir.path().join("packed-refs");
        std::fs::write(&file, b"ref\n").unwrap();
        let missing = dir.path().join("created/dir");
        let policy = SandboxPolicy {
            rw: vec![file.clone(), missing.clone()],
            ..Default::default()
        };
        policy
            .ensure_writable_dirs(None)
            .expect("an existing rw file and a creatable rw dir must both succeed");
        assert!(
            file.is_file(),
            "the existing rw file must be kept as a file"
        );
        assert!(
            std::fs::read_to_string(&file).unwrap() == "ref\n",
            "the existing rw file must be untouched"
        );
        assert!(missing.is_dir(), "the missing rw directory must be created");
        // Fail-closed is unchanged for a path that cannot be created.
        let blocker = dir.path().join("blocker");
        std::fs::write(&blocker, b"x").unwrap();
        let bad = SandboxPolicy {
            rw: vec![blocker.join("sub")],
            ..Default::default()
        };
        let err = bad
            .ensure_writable_dirs(None)
            .expect_err("a writable path under a file must fail closed");
        assert!(
            err.contains("cannot be created") || err.contains("not a directory"),
            "error must explain the writable-path problem: {err}"
        );
    }

    // The operator API token file stays hidden from every sandboxed agent by
    // default; it may be re-exposed ONLY by a single-file ro_paths grant naming
    // it explicitly (existing behaviour), which must keep validating.
    #[test]
    fn test_operator_token_file_hidden_and_single_file_grant_reexposes() {
        if let Some(token) = operator_token_file_path() {
            let policy = SandboxPolicy::for_session("s-tok", Path::new("/tmp"), None)
                .hide_agent_credentials();
            assert!(
                policy.hide.iter().any(|h| h == &token),
                "the token file must be hidden by default"
            );
        }
        // A single-file grant naming the token file (the documented re-expose
        // path) is a valid session policy.
        let explicit = SandboxPolicy::for_session(
            "s-tok2",
            Path::new("/tmp"),
            Some(GrantsConfig {
                ro_paths: vec![PathBuf::from("/var/run/kubeadp/api-token")],
                ..Default::default()
            }),
        );
        assert!(
            explicit.validate().is_ok(),
            "a single-file grant of the token file must validate"
        );
        assert!(explicit.hide_agent_credentials().validate().is_ok());
    }

    #[test]
    fn test_default_ro_paths_have_no_workspace() {
        let policy = SandboxPolicy::default();
        let ro_strings: Vec<String> = policy
            .ro
            .iter()
            .map(|p| p.to_string_lossy().to_string())
            .collect();
        assert!(
            !ro_strings.iter().any(|s| s.starts_with("/workspace")),
            "default ro must not contain any /workspace path: {ro_strings:?}"
        );
        let expected = vec![
            "/usr",
            "/lib",
            "/lib64",
            "/bin",
            "/sbin",
            "/etc",
            "/opt/tools",
        ];
        assert_eq!(ro_strings, expected);
    }

    #[test]
    fn test_validate_and_parse_sandbox_ro_paths() {
        assert!(validate_sandbox_ro_path(Path::new("/valid/abs/path")).is_ok());
        assert!(validate_sandbox_ro_path(Path::new("relative/path")).is_err());
        assert!(validate_sandbox_ro_path(Path::new("")).is_err());
        assert!(validate_sandbox_ro_path(Path::new("/bad/../path")).is_err());

        let raw = "/opt/tools:/data/shared:/opt/tools";
        let parsed = parse_sandbox_ro_paths(raw).expect("parse must succeed");
        assert_eq!(
            parsed,
            vec![PathBuf::from("/opt/tools"), PathBuf::from("/data/shared")]
        );

        let invalid_raw = "/opt/tools:relative/path";
        assert!(parse_sandbox_ro_paths(invalid_raw).is_err());
    }

    #[test]
    fn test_filter_missing_ro_paths_skips_nonexistent() {
        let dir = tempfile::tempdir().unwrap();
        let existing = dir.path().join("exists");
        std::fs::create_dir_all(&existing).unwrap();
        let missing = dir.path().join("does-not-exist");

        let mut policy = SandboxPolicy {
            ro: vec![existing.clone(), missing.clone()],
            ..Default::default()
        };
        policy.filter_missing_ro_paths();
        assert_eq!(policy.ro, vec![existing]);
    }

    #[test]
    fn test_with_extra_ro_paths_appends() {
        let policy = SandboxPolicy::default();
        let extra = vec![PathBuf::from("/custom/ro1"), PathBuf::from("/usr")];
        let updated = policy.with_extra_ro_paths(&extra);
        assert!(updated.ro.contains(&PathBuf::from("/custom/ro1")));
        // /usr was already present in default ro, must not be duplicated
        let usr_path = Path::new("/usr");
        assert_eq!(
            updated
                .ro
                .iter()
                .filter(|p| p.as_path() == usr_path)
                .count(),
            1
        );
    }

    #[test]
    fn test_with_workspace_root_derives_hide_no_workspace() {
        let policy = SandboxPolicy::default().with_workspace_root(Path::new("/srv/ws"), None);
        assert_eq!(policy.hide, vec![PathBuf::from("/srv/ws/.agent-jobs")]);
        let hide_strings: Vec<String> = policy
            .hide
            .iter()
            .map(|p| p.to_string_lossy().to_string())
            .collect();
        assert!(
            !hide_strings.iter().any(|s| s.contains("/workspace")),
            "hide list must contain no /workspace string when workspace_root is /srv/ws: {hide_strings:?}"
        );

        // Custom jobs_dir_name
        let policy_custom = SandboxPolicy::default()
            .with_workspace_root(Path::new("/srv/ws"), Some(".custom-jobs"));
        assert_eq!(
            policy_custom.hide,
            vec![PathBuf::from("/srv/ws/.custom-jobs")]
        );
    }

    #[test]
    fn test_shared_rw_follows_sandbox_home() {
        let policy =
            SandboxPolicy::default().with_shared_rw(vec![PathBuf::from("/srv/agent-home")]);
        assert_eq!(policy.shared_rw, vec![PathBuf::from("/srv/agent-home")]);
    }

    #[test]
    fn test_env_allow_and_deny_list() {
        let policy = SandboxPolicy::default();
        // Allowed by default
        assert!(policy.is_env_allowed("PATH"));
        assert!(policy.is_env_allowed("HOME"));
        assert!(policy.is_env_allowed("A2A_INBOX_URL"));
        assert!(policy.is_env_allowed("KUBEADP_JOBSET_ID"));
        assert!(policy.is_env_allowed("KUBEADP_SANDBOX_HOME"));
        // The operator server CA file: allowed so a run's CLI can trust the
        // operator TLS certificate (the file is readable via the default
        // read-only /etc mount).
        assert!(policy.is_env_allowed("KUBEADP_SERVER_CA_FILE"));

        // Strictly denied operator tokens, root keys, and git credentials
        assert!(!policy.is_env_allowed("KUBEADP_API_TOKEN_FILE"));
        assert!(!policy.is_env_allowed("KUBEADP_API_TOKEN"));
        assert!(!policy.is_env_allowed("KUBEADP_JOBSET_ROOT_KEY_FILE"));
        assert!(!policy.is_env_allowed("KUBEADP_JOBSET_ROOT_KEY"));
        assert!(!policy.is_env_allowed("KUBEADP_GIT_TOKEN"));
        assert!(!policy.is_env_allowed("MY_OPERATOR_TOKEN_FILE"));
        assert!(!policy.is_env_allowed("SOME_ROOT_KEY_FILE"));

        // Wildcard in grants or extra env cannot override hard deny
        let with_wildcard =
            policy.with_extra_env_allow(&["KUBEADP_*".to_string(), "*_TOKEN_FILE".to_string()]);
        assert!(!with_wildcard.is_env_allowed("KUBEADP_API_TOKEN_FILE"));
        assert!(!with_wildcard.is_env_allowed("KUBEADP_GIT_CREDENTIALS"));
        assert!(!with_wildcard.is_env_allowed("FOO_TOKEN_FILE"));
    }

    #[test]
    fn test_a2a_inbox_token_is_allowed_but_operator_secrets_are_denied() {
        let policy = SandboxPolicy::default();
        // The A2A inbox token is the per-run bearer token the sandboxed inbox
        // receive side needs to reach the pod-local inbox HTTP API; it must
        // reach the sandbox (it is in the default env_allow and is NOT
        // hard-denied). The socket/dir/url siblings share the same fate.
        assert!(policy.is_env_allowed("KUBEADP_A2A_INBOX_TOKEN"));
        assert!(policy.is_env_allowed("KUBEADP_A2A_INBOX_DIR"));
        assert!(policy.is_env_allowed("KUBEADP_A2A_INBOX_URL"));
        assert!(policy.is_env_allowed("KUBEADP_A2A_LOCAL_SOCKET"));
        // The operator / root-key / git secrets must stay hard-denied, even
        // though they look similar (token-shaped names).
        assert!(!policy.is_env_allowed("KUBEADP_API_TOKEN"));
        assert!(!policy.is_env_allowed("KUBEADP_JOBSET_ROOT_KEY"));
        assert!(!policy.is_env_allowed("KUBEADP_GIT_TOKEN"));
        assert!(!policy.is_env_allowed("KUBEADP_REPO_SYNC_TOKEN"));
        assert!(!policy.is_env_allowed("AGENT_RUN_HINDSIGHT_API_KEY"));
    }

    #[test]
    fn session_policy_denies_hindsight_api_key_even_with_wildcard_grant_and_omits_url_and_state_root(
    ) {
        let grants = GrantsConfig {
            ro_paths: vec![],
            rw_paths: vec![],
            env: vec!["AGENT_RUN_*".to_string()],
        };
        let with_wildcard =
            SandboxPolicy::for_session("sess-1", Path::new("/tmp/workdir"), Some(grants));
        assert!(
            !with_wildcard.is_env_allowed("AGENT_RUN_HINDSIGHT_API_KEY"),
            "AGENT_RUN_HINDSIGHT_API_KEY must be hard-denied even under AGENT_RUN_* grant"
        );

        let default_session = SandboxPolicy::for_session("sess-2", Path::new("/tmp/workdir"), None);
        assert!(
            !default_session.is_env_allowed("AGENT_RUN_HINDSIGHT_URL"),
            "AGENT_RUN_HINDSIGHT_URL must not be in the default session allow list"
        );
        assert!(
            !default_session.is_env_allowed("AGENT_RUN_STATE_ROOT"),
            "AGENT_RUN_STATE_ROOT must not be in the default session allow list"
        );
    }

    #[test]
    fn test_with_program_ro_paths() {
        let base = SandboxPolicy::for_session("s-prog", Path::new("/tmp/work"), None);

        // Absolute path adds both the binary and its parent directory.
        let with_abs = base
            .clone()
            .with_program_ro_paths(Path::new("/mocks/opencode"));
        assert!(with_abs.ro.contains(&PathBuf::from("/mocks/opencode")));
        assert!(with_abs.ro.contains(&PathBuf::from("/mocks")));

        // Relative path is ignored.
        let with_rel = base.clone().with_program_ro_paths(Path::new("opencode"));
        assert_eq!(with_rel.ro, base.ro);

        // Root-level binary adds the binary but not "/".
        let with_root = base.clone().with_program_ro_paths(Path::new("/opencode"));
        assert!(with_root.ro.contains(&PathBuf::from("/opencode")));
        assert!(!with_root.ro.contains(&PathBuf::from("/")));
    }

    /// A linked job worktree: its admin dir under the private repo, whose
    /// `commondir` points back at the repo.
    fn one_command_fixture() -> tempfile::TempDir {
        let tmp = tempfile::tempdir().unwrap();
        let repo = tmp.path().join(".agent-repos").join("proj");
        let admin = repo.join("worktrees").join("job1");
        std::fs::create_dir_all(&admin).unwrap();
        // A real linked-worktree admin dir sits at `<repo>/worktrees/<id>`,
        // so its commondir points two levels up at the repository.
        std::fs::write(admin.join("commondir"), "../..\n").unwrap();
        std::fs::create_dir_all(repo.join("objects")).unwrap();
        std::fs::create_dir_all(repo.join("refs")).unwrap();
        let wt = tmp.path().join(".agent-jobs").join("proj").join("job1");
        std::fs::create_dir_all(&wt).unwrap();
        tmp
    }

    #[test]
    fn test_for_one_command_read_only_shape() {
        let tmp = one_command_fixture();
        let wt = tmp.path().join(".agent-jobs").join("proj").join("job1");
        let admin = tmp
            .path()
            .join(".agent-repos")
            .join("proj")
            .join("worktrees")
            .join("job1");
        let repo = tmp.path().join(".agent-repos").join("proj");

        let p = SandboxPolicy::for_one_command(&wt, Some(&admin), None);
        assert!(p.rw.is_empty(), "a read probe must grant nothing writable");
        assert!(p.shared_rw.is_empty());
        assert!(p.tmp.is_empty());
        assert_eq!(p.env_allow, vec!["PATH".to_string()]);
        assert_eq!(p.net, "relay");
        assert!(
            p.hide
                .iter()
                .any(|h| h.to_string_lossy().ends_with(".agent-jobs")),
            "the jobs root must be hidden: {:?}",
            p.hide
        );
        assert!(
            p.hide
                .iter()
                .any(|h| h.to_string_lossy().ends_with("sessions")),
            "the sessions root must be hidden: {:?}",
            p.hide
        );
        // The probed place itself stays readable through the hide...
        assert!(p.ro.contains(&wt));
        assert!(p.ro.contains(&admin));
        // ...and the common repository's git data (resolved through the
        // admin dir's commondir) is readable, because `git diff` in the
        // worktree resolves its objects, refs and config through it.
        let ro: Vec<String> =
            p.ro.iter()
                .map(|x| x.to_string_lossy().into_owned())
                .collect();
        for sub in ["objects", "refs", "config", "hooks", "info"] {
            assert!(
                ro.contains(&repo.join(sub).to_string_lossy().into_owned()),
                "the common repo's {sub} must be readable: {ro:?}"
            );
        }
    }

    #[test]
    fn test_for_one_command_plain_checkout_needs_no_common_dir() {
        // A session workdir (a plain checkout, `.git` IS the repo): the
        // common dir is the gitdir itself, so no extra grants appear.
        let tmp = one_command_fixture();
        let wt = tmp.path().join(".agent-jobs").join("proj").join("job1");
        let dotgit = wt.join(".git");
        std::fs::create_dir_all(&dotgit).unwrap();

        let p = SandboxPolicy::for_one_command(&wt, Some(&dotgit), None);
        let ro: Vec<PathBuf> = p.ro.clone();
        assert!(ro.contains(&wt));
        assert!(ro.contains(&dotgit));
        // Every ro entry is the default system paths, the place itself or
        // below it (plus nothing from the fixture's private repo, which has
        // no link here).
        let default_ro = SandboxPolicy::default().ro;
        for entry in &ro {
            assert!(
                entry == &wt || entry.starts_with(&dotgit) || default_ro.contains(entry),
                "unexpected ro grant {entry:?} for a plain checkout"
            );
        }
    }

    #[test]
    fn test_for_one_command_repair_shape() {
        let tmp = one_command_fixture();
        let wt = tmp.path().join(".agent-jobs").join("proj").join("job1");
        let admin = tmp
            .path()
            .join(".agent-repos")
            .join("proj")
            .join("worktrees")
            .join("job1");
        let repo = tmp.path().join(".agent-repos").join("proj");

        let p = SandboxPolicy::for_one_command(&wt, Some(&admin), Some(&repo));
        // The re-index `git reset` writes the index (admin dir) and may
        // update reflogs (repo logs); objects and refs stay writable as for
        // a job's own repository -- and the repo's config/hooks/info are
        // readable but never writable (a planted hook or filter can only
        // execute inside the sandbox, never be rewritten by the repair).
        assert!(p.rw.contains(&wt));
        assert!(p.rw.contains(&admin));
        assert!(p.rw.contains(&repo.join("objects")));
        assert!(p.rw.contains(&repo.join("refs")));
        assert!(p.rw.contains(&repo.join("logs")));
        for sub in ["config", "hooks", "info"] {
            assert!(p.ro.contains(&repo.join(sub)));
            assert!(!p.rw.contains(&repo.join(sub)));
        }
        assert!(!p.rw.contains(&repo.join("config")));
        assert_eq!(p.net, "relay");
        assert_eq!(p.env_allow, vec!["PATH".to_string()]);
    }

    #[test]
    fn test_for_one_command_missing_gitdir_grants_nothing_extra() {
        let tmp = one_command_fixture();
        let wt = tmp.path().join(".agent-jobs").join("proj").join("job1");
        let repo = tmp.path().join(".agent-repos").join("proj");
        let p = SandboxPolicy::for_one_command(&wt, None, None);
        assert!(p.ro.contains(&wt));
        // Without a resolvable gitdir nothing from the fixture's private
        // repository may be granted (the command fails cleanly inside the
        // sandbox with "not a git repository").
        let ro: Vec<String> =
            p.ro.iter()
                .map(|x| x.to_string_lossy().into_owned())
                .collect();
        assert!(
            ro.iter()
                .all(|s| !s.starts_with(repo.to_string_lossy().as_ref())),
            "no gitdir: the repository must not be granted: {ro:?}"
        );
    }
}
