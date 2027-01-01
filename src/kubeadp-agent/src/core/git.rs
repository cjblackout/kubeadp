use anyhow::{bail, Context, Result};
use std::ffi::OsStr;
use std::os::unix::ffi::{OsStrExt, OsStringExt};
use std::path::{Path, PathBuf};
use std::process::Command;

/// The hardening command-line flags (see [`harden_git`]). These are `git`
/// arguments and must come AFTER `git` in the argv -- on a sandboxed command
/// that means after the `--` separator the launcher passes to git.
pub(crate) fn git_hardening_flags(cmd: &mut Command) -> &mut Command {
    cmd.arg("-c")
        .arg("core.fsmonitor=false")
        .arg("-c")
        .arg("core.hooksPath=/dev/null")
        .arg("-c")
        .arg("protocol.ext.allow=never")
        .arg("-c")
        .arg("core.pager=cat");
    cmd
}

/// The hardening environment (see [`harden_git`]). On a sandboxed command the
/// variables are set on the launcher; the launcher's environment passes
/// through the policy's `env_allow` filter, so the job policy lists them.
fn git_hardening_env(cmd: &mut Command) -> &mut Command {
    for var in [
        "GIT_DIR",
        "GIT_WORK_TREE",
        "GIT_INDEX_FILE",
        "GIT_OBJECT_DIRECTORY",
        "GIT_ALTERNATE_OBJECT_DIRECTORIES",
        "GIT_COMMON_DIR",
        "GIT_CEILING_DIRECTORIES",
    ] {
        cmd.env_remove(var);
    }
    cmd.env("GIT_CONFIG_GLOBAL", "/dev/null")
        .env("GIT_CONFIG_SYSTEM", "/dev/null")
        .env("GIT_TERMINAL_PROMPT", "0")
        .env("GIT_OPTIONAL_LOCKS", "0");
    cmd
}

/// A temporary git index file stored in the worktree's own gitdir and removed
/// when dropped (along with any `.lock` sibling). Used by read-only diffs and
/// checkpoint snapshots so the worktree's real index is never modified or
/// locked.
///
/// The file lives in the worktree's own gitdir, never in `/tmp`: a job sandbox
/// replaces `/tmp` with a private, discarded tmp, whereas the worktree's gitdir
/// (the per-worktree admin dir for a job, `.git` for a session) is writable by
/// the run's sandbox. Git never `add -A`s its own admin dir, so the temp index
/// cannot leak into a diff or checkpoint.
pub(crate) struct TempIndex {
    path: PathBuf,
}

impl TempIndex {
    /// Creates a unique, unguessable temporary index path inside `workdir`'s gitdir.
    pub(crate) fn new(workdir: &Path, policy: Option<&Path>, prefix: &str) -> Result<Self> {
        let git_dir = worktree_git_dir(workdir, policy)?;
        let nonce: u128 = rand::random();
        let path = Path::new(&git_dir).join(format!("kubeadp-{prefix}-{nonce:032x}.idx"));
        Ok(Self { path })
    }

    #[cfg(test)]
    pub(crate) fn with_path(path: PathBuf) -> Self {
        Self { path }
    }

    /// Returns the `GIT_INDEX_FILE` environment binding for this temporary index.
    pub(crate) fn env(&self) -> [(&'static str, &OsStr); 1] {
        [("GIT_INDEX_FILE", self.path.as_os_str())]
    }

    /// Seeds this temporary index from the worktree's real index file strictly
    /// inside the run's sandbox (never opened, read, or written by the daemon
    /// process itself). Refuses symlink sources and pre-existing/symlink
    /// destinations (`O_CREAT | O_EXCL` via `set -o noclobber`). When no index
    /// file exists yet, returns `Ok(())` and leaves the temporary index absent
    /// so `git add -N` / `git diff` start cleanly (including in repos with no
    /// commits yet).
    pub(crate) fn seed_from_worktree_index(
        &self,
        workdir: &Path,
        policy: Option<&Path>,
    ) -> Result<()> {
        let git_dir = worktree_git_dir(workdir, policy)?;
        let real_index = Path::new(&git_dir).join("index");
        const SEED_SCRIPT: &str = r#"set -eu
src="$1"
dst="$2"
if [ -e "$dst" ] || [ -L "$dst" ]; then
    echo "refusing to overwrite existing or symlink temporary index: $dst" >&2
    exit 1
fi
if [ -L "$src" ]; then
    echo "refusing to read symlink worktree index: $src" >&2
    exit 1
fi
if [ -f "$src" ]; then
    (set -o noclobber; cat -- "$src" > "$dst")
fi
"#;
        let mut cmd = worktree_sandbox_command(policy, workdir, "/bin/sh")?;
        cmd.arg("-c")
            .arg(SEED_SCRIPT)
            .arg("_")
            .arg(&real_index)
            .arg(&self.path);
        let out = crate::core::reaper::output_tracked(&mut cmd).with_context(|| {
            format!(
                "Failed to seed temporary index inside sandbox for {}",
                workdir.display()
            )
        })?;
        if !out.status.success() {
            bail!(
                "failed to seed temporary index for {}: {}",
                workdir.display(),
                String::from_utf8_lossy(&out.stderr).trim()
            );
        }
        Ok(())
    }
}

impl Drop for TempIndex {
    fn drop(&mut self) {
        // On Unix, `std::fs::remove_file` calls `unlink(2)`, which only removes
        // the directory entry itself and never follows a symbolic link.
        let _ = std::fs::remove_file(&self.path);
        let _ = std::fs::remove_file(format!("{}.lock", self.path.display()));
    }
}

fn worktree_sandbox_command(
    policy: Option<&Path>,
    worktree: &Path,
    program: &str,
) -> Result<Command> {
    let config = worker_config()?;
    match policy {
        Some(p) => {
            if !p.is_file() {
                bail!(
                    "a command in a job worktree must never run without the job sandbox: policy file {} is missing",
                    p.display()
                );
            }
            let mut cmd = Command::new(sandbox_exec_binary()?);
            cmd.arg("sandbox-exec")
                .arg("--policy")
                .arg(p)
                .arg(crate::sandbox::cli::HELPER_FLAG)
                .arg("--")
                .arg(program);
            git_hardening_env(&mut cmd);
            Ok(cmd)
        }
        None => {
            if dir_run_writable(config, worktree) {
                let key = job_for_worktree(config, worktree).map(|(key, _)| key);
                let own = key.as_deref().and_then(|key| {
                    own_worktree_entry(
                        &crate::core::repos::private_repo_path(config, key),
                        worktree,
                    )
                });
                let mut pol =
                    crate::sandbox::SandboxPolicy::for_one_command(config, worktree, own.as_ref());
                if own.is_some() {
                    pol.ro.extend(
                        key.as_deref()
                            .and_then(|key| crate::core::source::borrowed_objects(config, key)),
                    );
                }
                if !private_network_available() {
                    pol.net = "host".to_string();
                }
                let path = one_command_policy_path(&config.state_root, worktree);
                if let Some(parent) = path.parent() {
                    std::fs::create_dir_all(parent).with_context(|| {
                        format!(
                            "cannot create the state log directory for the one-command policy of {}",
                            worktree.display()
                        )
                    })?;
                }
                if let Err(e) = crate::sandbox::SandboxPolicy::write_policy_file(&pol, &path) {
                    bail!(
                        "cannot write the one-command sandbox policy for {}: {e}",
                        worktree.display()
                    );
                }
                let mut cmd = Command::new(sandbox_exec_binary()?);
                cmd.arg("sandbox-exec")
                    .arg("--policy")
                    .arg(&path)
                    .arg(crate::sandbox::cli::HELPER_FLAG)
                    .arg("--")
                    .arg(program);
                git_hardening_env(&mut cmd);
                Ok(cmd)
            } else {
                let mut cmd = Command::new(program);
                git_hardening_env(&mut cmd);
                Ok(cmd)
            }
        }
    }
}

fn worktree_git_dir(workdir: &Path, policy: Option<&Path>) -> Result<String> {
    let mut cmd = worktree_git_command(policy, workdir)?;
    cmd.args(["rev-parse", "--absolute-git-dir"]);
    let out = crate::core::reaper::output_tracked(&mut cmd).with_context(|| {
        format!(
            "Failed to execute 'git rev-parse --absolute-git-dir' in {}",
            workdir.display()
        )
    })?;
    if !out.status.success() {
        bail!(
            "git rev-parse --absolute-git-dir failed in {}: {}",
            workdir.display(),
            String::from_utf8_lossy(&out.stderr).trim()
        );
    }
    Ok(String::from_utf8_lossy(&out.stdout).trim().to_string())
}

/// Applies the hardened git configuration to `cmd`: the per-invocation `-c`
/// overrides that neutralise the code-execution vectors an agent can plant in
/// a repository's own config or hooks, plus an environment that strips the
/// ambient `GIT_*` variables a caller might carry. Every production git
/// invocation in the worker goes through this (or [`hardened_git`] /
/// [`diff_hardened`]) so the hardening cannot be forgotten at a call site.
///
/// The overrides:
/// - `core.fsmonitor=false` -- a repo (or the user/system config) could set
///   `core.fsmonitor` to a shell script that git runs to refresh the index;
///   disabling it stops that vector.
/// - `core.hooksPath=/dev/null` -- the repo's `.git/hooks` (or a configured
///   hooks path) could hold a `pre-commit`/`post-checkout` script that runs on
///   `git commit`/`checkout`; pointing the hooks dir at a non-directory
///   disables every hook.
/// - `protocol.ext.allow=never` -- refuses the `ext::` transport, which runs
///   an arbitrary command as part of a fetch/clone.
/// - `core.pager=cat` -- never pipes diff/log/show output through a pager
///   that could be a user/system `PAGER`.
///
/// The `diff.external` driver (a command the repo config could point at) is
/// neutralised separately, at the diff-family call sites, with `--no-ext-diff`
/// (see [`diff_hardened`] / [`diff_subcommand_index`]): an empty `-c
/// diff.external=` is NOT usable because git would try to *run* the empty
/// string as the external diff program and abort every diff.
///
/// Environment: the ambient `GIT_DIR`/`GIT_WORK_TREE`/`GIT_INDEX_FILE`/
/// `GIT_OBJECT_DIRECTORY`/`GIT_ALTERNATE_OBJECT_DIRECTORIES`/`GIT_COMMON_DIR`/
/// `GIT_CEILING_DIRECTORIES` are removed (they could redirect git at a
/// different repository than the `-C` path names), `GIT_CONFIG_GLOBAL` and
/// `GIT_CONFIG_SYSTEM` are pointed at `/dev/null` so the invoking user's and
/// the system's config cannot re-enable any of the vectors, and
/// `GIT_TERMINAL_PROMPT=0` stops a hung credential/SSH prompt.
fn harden_git(cmd: &mut Command) -> &mut Command {
    git_hardening_flags(cmd);
    git_hardening_env(cmd);
    cmd
}

/// Builds a hardened `git` command (see [`harden_git`]). No `-C`, no guard:
/// the building block behind [`hardened_git`], [`fresh_worktree_git`] and
/// the plain arm of [`worktree_git_command`].
fn hardened_git_inner() -> Command {
    let mut cmd = Command::new("git");
    harden_git(&mut cmd);
    cmd
}

/// The worker's own configuration, loaded once (the value is constant for
/// the worker process's lifetime). Loading fails closed: without it the
/// run-writable guard cannot be applied.
pub(crate) fn worker_config() -> Result<&'static crate::core::config::Config> {
    static WORKER_CONFIG: std::sync::OnceLock<
        std::result::Result<crate::core::config::Config, String>,
    > = std::sync::OnceLock::new();
    WORKER_CONFIG
        .get_or_init(|| {
            crate::core::config::Config::load_skipping_startup_scan().map_err(|e| e.to_string())
        })
        .as_ref()
        .map_err(|e| anyhow::anyhow!("cannot load the worker configuration: {e}"))
}

/// True when `dir` lies in the worktree folder of a job.
pub fn is_under_jobs_root(config: &crate::core::config::Config, dir: &Path) -> bool {
    matches!(
        crate::core::workspace_layout::run_place(config, dir),
        Some(crate::core::workspace_layout::RunPlace::Job { .. })
    )
}

/// The repository and the id of the job whose worktree `dir` is (or lies in).
/// The place names the job; its repository is read from the record of the job,
/// never from a file the job can write, and has to belong to the project of the
/// place. In the layout of an earlier release the path names both.
fn job_for_worktree(config: &crate::core::config::Config, dir: &Path) -> Option<(String, String)> {
    use crate::core::workspace_layout::{run_place, split_key, RunPlace};
    let RunPlace::Job { id, project, key } = run_place(config, dir)? else {
        return None;
    };
    if id.is_empty() {
        return None;
    }
    if let Some(key) = key {
        return Some((key, id));
    }
    let recorded = crate::core::job::JobMetadata::load(&config.state_root, &id)
        .ok()?
        .project;
    (split_key(&recorded)?.0 == project?).then_some((recorded, id))
}

/// The admin entry of the linked worktree at `worktree` in `repo`, the
/// private repository of its project (both canonical), or `None`.
///
/// A run can write the `.git` file of its worktree and everything in its own
/// admin entry, but nothing else of the repository. So the file only NAMES a
/// candidate, and the entry counts only when it lies directly in
/// `<repo>/worktrees` and points back at this worktree. A pointer to a secret
/// directory, to another project or to the entry of another job yields
/// `None`: sandbox grants are built from the result, and a grant uncovers a
/// path even below a hidden directory.
pub(crate) fn own_worktree_entry(repo: &Path, worktree: &Path) -> Option<(PathBuf, PathBuf)> {
    let repo = repo.canonicalize().ok()?;
    let worktree = worktree.canonicalize().ok()?;
    let entry = worktree
        .join(worktree_gitdir_target(&worktree)?)
        .canonicalize()
        .ok()?;
    if entry.parent()? != repo.join("worktrees") {
        return None;
    }
    let back = std::fs::read_to_string(entry.join("gitdir")).ok()?;
    let back = entry.join(back.trim());
    let back = back.parent()?.canonicalize().ok()?;
    (back == worktree).then_some((repo, entry))
}

/// True when `dir` lies in the folder of a session: `<project>/sessions` of the
/// workspace, or `sessions` for the sessions of an earlier release.
pub fn is_under_sessions_root(config: &crate::core::config::Config, dir: &Path) -> bool {
    matches!(
        crate::core::workspace_layout::run_place(config, dir),
        Some(crate::core::workspace_layout::RunPlace::Session { .. })
    )
}

/// True when a run can write `dir` -- by PLACE, not by time: anywhere below
/// the jobs root (job worktrees) or in the sessions root (session workdirs).
/// It stays true after the run has ended: what a run planted in its worktree
/// and its `.git` (fsmonitor, hooks, textconv/ext-diff drivers, a tampered
/// `.git` pointer) survives the run, and a git command in the place must
/// never run at worker privilege, with or without the run's policy file.
pub fn dir_run_writable(config: &crate::core::config::Config, dir: &Path) -> bool {
    is_under_jobs_root(config, dir) || is_under_sessions_root(config, dir)
}

/// Builds the hardened `git` command for `dir` (`git -C <dir> ...`),
/// refusing to run at worker privilege in a place a run can write
/// ([`dir_run_writable`]: below the jobs root or in the sessions root,
/// always -- the place, not the presence of a policy file): a git command
/// there must run in the owning run's sandbox ([`worktree_git_command`] with
/// the run's policy), in a one-command sandbox ([`one_command_git`]) when no
/// run is live in the place, or -- for a worktree in which no run has
/// started yet -- through [`fresh_worktree_git`].
pub fn hardened_git(dir: &Path) -> Result<Command> {
    hardened_git_with_config(worker_config()?, dir)
}

/// The guarded plain command, with the worker configuration injected (the
/// public [`hardened_git`] loads it once).
pub(crate) fn hardened_git_with_config(
    config: &crate::core::config::Config,
    dir: &Path,
) -> Result<Command> {
    if dir_run_writable(config, dir) {
        bail!(
            "refusing plain git in {}: the place is run-writable (below the jobs root or in the sessions root); git there must run in the run's sandbox (worktree_git_command with the run's policy), in a one-command sandbox (one_command_git) or, before any run starts in it, through fresh_worktree_git",
            dir.display()
        );
    }
    let mut cmd = hardened_git_inner();
    cmd.arg("-C").arg(dir);
    Ok(cmd)
}

/// The exception from [`hardened_git`]'s refusal: a hardened `git` command
/// for a run's worktree in which NO run has started yet -- the worker
/// creating the worktree and preparing its initial content before the run
/// launches (contexts, instruction materialisation, patch apply, and the
/// carry-over of a fork's source state into the fresh fork worktree; the
/// flows that use it are start and contexts). At that point nothing the run
/// could plant exists yet, so plain (unsandboxed) git is safe; the moment
/// the run starts, git in the worktree must go through
/// [`worktree_git_command`] with the run's policy. The caller's contract
/// (no run started yet) is what makes this safe -- do not call it from any
/// other flow.
pub fn fresh_worktree_git(dir: &Path) -> Result<Command> {
    let mut cmd = hardened_git_inner();
    cmd.arg("-C").arg(dir);
    Ok(cmd)
}

/// The git that passes the branches of `source` on to the copy of a session. It
/// runs in a sandbox of its own: the copy is writable by the session, so
/// nothing it holds may run with the rights of the agent. It can write the git
/// directory of the copy and read the source, and has no network.
pub fn pass_on_git(
    config: &crate::core::config::Config,
    workdir: &Path,
    source: &Path,
) -> Result<Command> {
    let mut policy = crate::sandbox::SandboxPolicy::for_one_command(config, workdir, None);
    policy.rw.push(workdir.join(".git"));
    policy.ro.push(source.to_path_buf());
    if !private_network_available() {
        policy.net = "host".to_string();
    }
    let path = one_command_policy_path(&config.state_root, &workdir.join(".git"));
    if let Some(parent) = path.parent() {
        std::fs::create_dir_all(parent)
            .with_context(|| format!("failed to create {}", parent.display()))?;
    }
    if let Err(e) = crate::sandbox::SandboxPolicy::write_policy_file(&policy, &path) {
        bail!(
            "cannot write the sandbox policy for {}: {e}",
            workdir.display()
        );
    }
    let mut cmd = worktree_git_command_with_config(config, Some(&path), workdir)?;
    cmd.args(crate::core::source::pass_on_args(source));
    Ok(cmd)
}

/// The policy file of the one-command sandbox for `dir`:
/// `<state_root>/logs/one-command-<key>.policy.json`, with the key the
/// canonicalised path of `dir` with every `/` replaced by `-`. One file per
/// probed place, rewritten on every use (a stale file is inert: only this
/// worker's own `sandbox-exec` invocations read it, and a policy file is
/// data, not a credential).
pub fn one_command_policy_path(state_root: &Path, dir: &Path) -> PathBuf {
    let key = dir
        .canonicalize()
        .unwrap_or_else(|_| dir.to_path_buf())
        .to_string_lossy()
        .replace('/', "-");
    crate::core::job::JobMetadata::log_dir(state_root)
        .join(format!("one-command-{key}.policy.json"))
}

/// The read-only worker-side git command for a worktree or checkout: the
/// plain hardened command where no run can write the place (see
/// [`dir_run_writable`]), and -- in a place a run can write (a job worktree,
/// a session workdir), live or finished -- the command in a one-command
/// sandbox: a policy made for this one invocation only, with the place and
/// its git dir readable (of a job worktree the index and the object store
/// writable, which a diff needs) and nothing else, no network and no environment
/// beyond `PATH` (see [`SandboxPolicy::for_one_command`]). A filter,
/// fsmonitor, hook or `.git` pointer a run planted in the repository config
/// can then execute -- if at all -- only inside that sandbox, never at
/// worker privilege. This is the only worker-side git entry point for
/// places a run can write; [`hardened_git`] refuses them.
pub fn one_command_git(dir: &Path) -> Result<Command> {
    one_command_git_with_config(worker_config()?, dir)
}

/// Whether a sandbox can get a network namespace of its own. It needs user
/// namespaces, which some nodes do not allow. Probed once.
fn private_network_available() -> bool {
    static AVAILABLE: std::sync::OnceLock<bool> = std::sync::OnceLock::new();
    *AVAILABLE.get_or_init(|| {
        crate::sandbox::detect::probe_environment(None)
            .user_namespace
            .ok
    })
}

/// The one-command entry point, with the worker configuration injected (the
/// public [`one_command_git`] loads it once).
pub(crate) fn one_command_git_with_config(
    config: &crate::core::config::Config,
    dir: &Path,
) -> Result<Command> {
    if !dir_run_writable(config, dir) {
        return hardened_git_with_config(config, dir);
    }
    // The repository comes from the place, never from a file a run can write.
    // A session workdir carries its repository inside, so it needs no grant.
    let key = job_for_worktree(config, dir).map(|(key, _)| key);
    let own = key.as_deref().and_then(|key| {
        own_worktree_entry(&crate::core::repos::private_repo_path(config, key), dir)
    });
    let mut policy = crate::sandbox::SandboxPolicy::for_one_command(config, dir, own.as_ref());
    if own.is_some() {
        policy.ro.extend(
            key.as_deref()
                .and_then(|key| crate::core::source::borrowed_objects(config, key)),
        );
    }
    if let Some(crate::core::workspace_layout::RunPlace::Session {
        project: Some(project),
    }) = crate::core::workspace_layout::run_place(config, dir)
    {
        policy
            .ro
            .extend(crate::core::source::borrowed_in_project(config, &project));
    }
    if !private_network_available() {
        // The runs of this pod share its network for the same reason. Refusing
        // here would break fork and start-from-worktree; the command still has
        // no credentials and can write nothing that the run could not.
        policy.net = "host".to_string();
    }
    let path = one_command_policy_path(&config.state_root, dir);
    if let Some(parent) = path.parent() {
        std::fs::create_dir_all(parent).with_context(|| {
            format!(
                "cannot create the state log directory for the one-command policy of {}",
                dir.display()
            )
        })?;
    }
    if let Err(e) = crate::sandbox::SandboxPolicy::write_policy_file(&policy, &path) {
        bail!(
            "cannot write the one-command sandbox policy for {}: {e}",
            dir.display()
        );
    }
    worktree_git_command_with_config(config, Some(&path), dir)
}

/// The hardened `git` command for a checkout that a session can write
/// (a project checkout under the workspace, or a session workdir): when a
/// session is live in the directory (its session policy file exists) the
/// command runs in that session's sandbox; when the directory is a session
/// workdir of a finished session it runs in a one-command sandbox (the
/// session's plants survive in the place); when no session can write it the
/// guarded plain command applies.
pub fn session_owned_git(dir: &Path) -> Result<Command> {
    session_owned_git_with_config(worker_config()?, dir)
}

/// The session-owned entry point, with the worker configuration injected
/// (the public [`session_owned_git`] loads it once).
pub(crate) fn session_owned_git_with_config(
    config: &crate::core::config::Config,
    dir: &Path,
) -> Result<Command> {
    let p = session_policy_path(&config.state_root, dir);
    if p.is_file() {
        worktree_git_command(Some(p.as_path()), dir)
    } else if is_under_sessions_root(config, dir) {
        one_command_git_with_config(config, dir)
    } else {
        hardened_git_with_config(config, dir)
    }
}

/// Refuses to adopt `dir` as an external worktree while a run is live in
/// the place: a live job's worktree (its job's sandbox policy file exists)
/// or a live session's workdir (its session policy file exists) is still
/// written by its run and must not be adopted (a fork from a live job reads
/// it through the BranchFromJob flow, in the run's own sandbox). A finished
/// run's worktree (policy file gone) may be adopted: the worker-side git
/// that reads it afterwards runs in the one-command sandbox
/// ([`one_command_git`]), never at worker privilege.
pub fn assert_worktree_adoptable(dir: &Path) -> Result<()> {
    assert_worktree_adoptable_with_config(worker_config()?, dir)
}

/// The adoption check, with the worker configuration injected (the public
/// [`assert_worktree_adoptable`] loads it once).
pub(crate) fn assert_worktree_adoptable_with_config(
    config: &crate::core::config::Config,
    dir: &Path,
) -> Result<()> {
    if is_under_jobs_root(config, dir) {
        if let Some((_, job_id)) = job_for_worktree(config, dir) {
            if job_policy_path(&config.state_root, &job_id).is_file() {
                bail!(
                    "refusing to adopt {} as an external worktree: the job {job_id} is live in it (its sandbox policy exists); adopt it after the job has finished",
                    dir.display()
                );
            }
        }
    } else if is_under_sessions_root(config, dir)
        && session_policy_path(&config.state_root, dir).is_file()
    {
        bail!(
            "refusing to adopt {} as an external worktree: a session is live in this workdir (its sandbox policy exists); adopt it after the session has ended",
            dir.display()
        );
    }
    Ok(())
}

/// Serializes the env-mutating git-identity tests so parallel `cargo test`
/// threads cannot race on the process-global `GIT_CONFIG_*`/`GIT_AUTHOR_*`.
#[cfg(test)]
pub(crate) static GIT_ENV_LOCK: std::sync::Mutex<()> = std::sync::Mutex::new(());

/// The job sandbox runs git with an empty config (`GIT_CONFIG_GLOBAL`/`SYSTEM`
/// at /dev/null) and drops the pod's `GIT_AUTHOR_*`/`GIT_COMMITTER_*`/`GIT_CONFIG_*`
/// environment, so `git commit` would find no identity. The worker resolves the
/// identity itself, outside the sandbox, and hands only the resulting name and
/// e-mail to the sandboxed commit command — never the whole `GIT_CONFIG_*` set,
/// which can carry tokens.
#[derive(Debug, Clone, Default)]
pub struct GitIdentity {
    /// The value for `GIT_AUTHOR_NAME`, when resolvable.
    pub author_name: Option<String>,
    /// The value for `GIT_AUTHOR_EMAIL`, when resolvable.
    pub author_email: Option<String>,
    /// The value for `GIT_COMMITTER_NAME`, when resolvable.
    pub committer_name: Option<String>,
    /// The value for `GIT_COMMITTER_EMAIL`, when resolvable.
    pub committer_email: Option<String>,
}

/// Runs `git var <var>` in `dir` with the worker's own (unsandboxed) environment
/// and parses the `<name> <email> <ts> <tz>` line into `(name, email)`. The worker
/// environment carries `GIT_CONFIG_*`, so git resolves `user.name`/`user.email`
/// from whatever the agent configured. `Ok(None)` when git reports no usable
/// identity for that variable.
fn git_var_ident(dir: &Path, var: &str) -> Result<Option<(String, String)>> {
    let out = crate::core::reaper::output_tracked(&mut {
        let mut c = std::process::Command::new("git");
        // Drop any stray GIT_AUTHOR_*/GIT_COMMITTER_* that a caller process
        // may have inherited: the identity must come from git config
        // (GIT_CONFIG_* / user.*), never from incidental process environment.
        c.env_remove("GIT_AUTHOR_NAME");
        c.env_remove("GIT_AUTHOR_EMAIL");
        c.env_remove("GIT_COMMITTER_NAME");
        c.env_remove("GIT_COMMITTER_EMAIL");
        c.current_dir(dir);
        c.arg("var").arg(var);
        c
    })
    .with_context(|| format!("Failed to execute 'git var {var}'"))?;
    if !out.status.success() {
        return Ok(None);
    }
    let text = String::from_utf8_lossy(&out.stdout);
    let text = text.trim();
    match (text.find('<'), text.rfind('>')) {
        (Some(l), Some(r)) if r > l => {
            let name = text[..l].trim();
            let email = &text[l + 1..r];
            if name.is_empty() || email.is_empty() {
                Ok(None)
            } else {
                Ok(Some((name.to_string(), email.to_string())))
            }
        }
        _ => Ok(None),
    }
}

/// Resolves the worker's git identity (author and committer, separately) via
/// `git var GIT_AUTHOR_IDENT` / `git var GIT_COMMITTER_IDENT` run in a directory
/// no run can write (the state directory), with the worker's own environment.
///
/// When the agent configured no identity through the worker environment this
/// returns an empty identity: the sandboxed `git commit` then falls back to the
/// repository's own `.git/config` identity (repo scope is still read inside the
/// sandbox). Identity from the worker environment only ever arrives as the four
/// `GIT_AUTHOR_*`/`GIT_COMMITTER_*` values; `GIT_CONFIG_*` never crosses in.
pub fn resolve_commit_identity(state_dir: &Path) -> Result<GitIdentity> {
    let author = git_var_ident(state_dir, "GIT_AUTHOR_IDENT").with_context(|| {
        "Failed to resolve the job's git author identity (git var GIT_AUTHOR_IDENT)"
    })?;
    let committer = git_var_ident(state_dir, "GIT_COMMITTER_IDENT").with_context(|| {
        "Failed to resolve the job's git committer identity (git var GIT_COMMITTER_IDENT)"
    })?;
    Ok(GitIdentity {
        author_name: author.as_ref().map(|(n, _)| n.clone()),
        author_email: author.map(|(_, e)| e),
        committer_name: committer.as_ref().map(|(n, _)| n.clone()),
        committer_email: committer.map(|(_, e)| e),
    })
}

/// Applies the resolved identity to a `git commit` command as `GIT_AUTHOR_*` /
/// `GIT_COMMITTER_*` environment variables (only these, never `GIT_CONFIG_*`).
fn apply_commit_identity(cmd: &mut Command, ident: &GitIdentity) {
    if let Some(name) = &ident.author_name {
        cmd.env("GIT_AUTHOR_NAME", name);
    }
    if let Some(email) = &ident.author_email {
        cmd.env("GIT_AUTHOR_EMAIL", email);
    }
    if let Some(name) = &ident.committer_name {
        cmd.env("GIT_COMMITTER_NAME", name);
    }
    if let Some(email) = &ident.committer_email {
        cmd.env("GIT_COMMITTER_EMAIL", email);
    }
}

/// The policy file the job with id `job_id` was launched with:
/// `<state_root>/logs/<job_id>.policy.json`.
pub fn job_policy_path(state_root: &Path, job_id: &str) -> PathBuf {
    crate::core::job::JobMetadata::log_dir(state_root).join(format!("{job_id}.policy.json"))
}

/// The sandbox policy file of a job while it exists. `None` once cleanup has
/// removed it (or for a job started without a sandbox): a read in the
/// worktree then runs in the one-command sandbox, see
/// [`worktree_git_command`].
pub fn existing_job_policy(state_root: &Path, job_id: &str) -> Option<PathBuf> {
    Some(job_policy_path(state_root, job_id)).filter(|path| path.is_file())
}

/// The policy file of the session whose workdir is `workdir`:
/// `<state_root>/logs/session-policy-<workdir>.policy.json`, with every `/` in
/// the canonicalised workdir replaced by `-`. The engine layer knows the
/// session's workdir (it is the run's workdir) but not its session id, so the
/// path is keyed by the workdir: live sessions own distinct workdirs, so the
/// key is unambiguous while the session is alive (a deleted session's stale
/// file is inert -- git on its workdir is refused once the file is gone, and
/// the next session of the same workdir overwrites it at start).
pub fn session_policy_path(state_root: &Path, workdir: &Path) -> PathBuf {
    let key = workdir
        .canonicalize()
        .unwrap_or_else(|_| workdir.to_path_buf())
        .to_string_lossy()
        .replace('/', "-");
    crate::core::job::JobMetadata::log_dir(state_root)
        .join(format!("session-policy-{key}.policy.json"))
}

/// The binary that implements the `sandbox-exec` subcommand: in production
/// the running agent process itself. Under the `test-hooks` feature the
/// `KUBEADP_SANDBOX_LAUNCHER` environment variable names the launcher
/// explicitly: in a `cargo test` harness `current_exe` is the test binary,
/// which does not implement the subcommand, so the unit tests point it at
/// the agent binary the build put in the target directory. A configured
/// launcher that does not exist fails closed (the command must never run
/// without the job sandbox).
fn sandbox_exec_binary() -> Result<PathBuf> {
    #[cfg(feature = "test-hooks")]
    {
        if let Ok(launcher) = std::env::var("KUBEADP_SANDBOX_LAUNCHER") {
            if !launcher.is_empty() {
                let p = PathBuf::from(&launcher);
                if !p.is_file() {
                    bail!(
                        "a git command in a job worktree must never run without the job sandbox: sandbox launcher {} is missing",
                        p.display()
                    );
                }
                return Ok(p);
            }
        }
    }
    Ok(std::env::current_exe()?)
}

/// Builds the git command for a worktree, hardened (see [`harden_git`]) and --
/// when `policy` names the policy file of the run (job or session) that owns
/// the worktree -- wrapped in that run's sandbox: the command becomes
/// `<kubeadp-agent> sandbox-exec --policy <file> --helper -- git -c ... -C <worktree>`,
/// and the caller appends the subcommand and its arguments after it.
///
/// A git command that touches a directory a run can write (a job worktree, a
/// session workdir) must never run at worker privilege: a filter, gpg program
/// or fsmonitor planted in the run-writable parts of the repository would
/// otherwise execute with the worker's environment (which carries the git
/// credentials). With the run's policy the same planted program runs inside
/// the run's sandbox, where it has no credentials and no write access outside
/// the run's own paths. A missing policy file is a hard error (fail closed):
/// the command must not fall back to running unsandboxed.
///
/// `policy` is `None` when the caller does not pass a run's policy: the
/// worker then picks -- the plain hardened `git` where no run can write the
/// worktree, and the one-command sandbox ([`one_command_git`]) where a run
/// can write it (a job worktree, a session workdir), live or finished. A
/// `Some(p)` asserts a run owns the worktree and its policy file must exist
/// (fail-closed).
pub fn worktree_git_command(policy: Option<&Path>, worktree: &Path) -> Result<Command> {
    worktree_git_command_with_config(worker_config()?, policy, worktree)
}

/// The worktree git command, with the worker configuration injected (the
/// public [`worktree_git_command`] loads it once).
pub(crate) fn worktree_git_command_with_config(
    config: &crate::core::config::Config,
    policy: Option<&Path>,
    worktree: &Path,
) -> Result<Command> {
    match policy {
        Some(p) => {
            if !p.is_file() {
                bail!(
                    "a git command in a job worktree must never run without the job sandbox: policy file {} is missing",
                    p.display()
                );
            }
            let mut cmd = Command::new(sandbox_exec_binary()?);
            cmd.arg("sandbox-exec")
                .arg("--policy")
                .arg(p)
                .arg(crate::sandbox::cli::HELPER_FLAG)
                .arg("--")
                .arg("git");
            git_hardening_flags(&mut cmd);
            git_hardening_env(&mut cmd);
            cmd.arg("-C").arg(worktree);
            Ok(cmd)
        }
        None => {
            if dir_run_writable(config, worktree) {
                return one_command_git_with_config(config, worktree);
            }
            let mut cmd = Command::new("git");
            harden_git(&mut cmd);
            cmd.arg("-C").arg(worktree);
            Ok(cmd)
        }
    }
}

/// Completes a `git diff` command so the diff is computed by git's built-in
/// diff: it appends the ref, the `--no-ext-diff --no-textconv` flags (so no
/// `diff.external` driver or `textconv` filter -- both of which the repo could
/// define in its config -- is ever invoked), and then the pathspec separator
/// and pathspecs.
///
/// The command must already carry `git diff` (built by the caller, which also
/// adds `-C <worktree>` and any other leading `diff` options). The two flags
/// are `diff` subcommand options and must come BEFORE the `--` separator:
/// anything after `--` is a pathspec, so a flag placed there would be read as
/// a (nonexistent) path and silently empty the diff. `pathspecs` may be empty
/// (no `--` separator is emitted).
pub fn diff_hardened<'c>(
    cmd: &'c mut Command,
    ref_arg: Option<&str>,
    pathspecs: &[String],
) -> &'c mut Command {
    if let Some(r) = ref_arg {
        cmd.arg(r);
    }
    cmd.arg("--no-ext-diff").arg("--no-textconv");
    if !pathspecs.is_empty() {
        cmd.arg("--").args(pathspecs);
    }
    cmd
}

/// The worktree's current HEAD as a concrete commit SHA (the source's work
/// state a fork branches from), or `None` when the directory is not a git
/// worktree / has no HEAD (e.g. an empty repository with no commits).
/// `policy` follows [`worktree_git_command`]: a job- or session-owned
/// worktree passes the owning run's policy file (the command then runs in
/// that run's sandbox); a worktree no run can write passes `None`.
pub fn worktree_head_sha(worktree: &Path, policy: Option<&Path>) -> Option<String> {
    let mut c = worktree_git_command(policy, worktree).ok()?;
    c.args(["rev-parse", "HEAD"]);
    let out = crate::core::reaper::output_tracked(&mut c).ok()?;
    if out.status.success() {
        let sha = String::from_utf8_lossy(&out.stdout).trim().to_string();
        if !sha.is_empty() {
            return Some(sha);
        }
    }
    None
}

/// The worktree's uncommitted state for tracked paths (modified, staged and
/// deleted files) as a patch: `git diff HEAD` covers index+worktree against
/// HEAD, which is exactly the state a fork worktree branched at the same HEAD
/// must carry over. Untracked files are NOT part of a diff; [`worktree_copy_untracked`]
/// carries those. The source is usually another job's worktree: pass that
/// job's policy file (the diff runs in the source job's sandbox, where a
/// filter the job planted can see no credentials); a source no run can write
/// passes `None`.
pub fn worktree_carried_changes(worktree: &Path, policy: Option<&Path>) -> Result<String> {
    let mut c = worktree_git_command(policy, worktree)?;
    c.args(["diff", "HEAD", "--no-ext-diff", "--no-textconv"]);
    let out = crate::core::reaper::output_tracked(&mut c).with_context(|| {
        format!(
            "failed to read uncommitted changes in worktree {}",
            worktree.display()
        )
    })?;
    if !out.status.success() {
        bail!(
            "git diff HEAD failed in worktree {}: {}",
            worktree.display(),
            String::from_utf8_lossy(&out.stderr).trim()
        );
    }
    Ok(String::from_utf8_lossy(&out.stdout).to_string())
}

/// Applies a carried-over change patch (from [`worktree_carried_changes`]) to
/// a fork worktree at the same base commit, restoring the exact staged /
/// unstaged / deleted state. An empty patch is a no-op.
pub fn worktree_apply_carried(worktree: &Path, patch: &str) -> Result<()> {
    if patch.trim().is_empty() {
        return Ok(());
    }
    // `git apply --index -` would read the patch from stdin, but the reaper's
    // `output_tracked` leaves stdin inherited (it only pipes stdout/stderr).
    // Write the patch to a temp file in the worktree and apply it by path, the
    // same way `start --from-patch` applies a patch. The file is removed on
    // every path (a temp entry, not part of the carried state).
    let patch_path = worktree.join(format!(".agent-fork-carry-{}", std::process::id()));
    std::fs::write(&patch_path, patch).with_context(|| {
        format!(
            "failed to write carried-changes patch into {}",
            worktree.display()
        )
    })?;
    let result = (|| {
        let out = crate::core::reaper::output_tracked(&mut {
            let mut c = fresh_worktree_git(worktree)?;
            c.args([
                "apply",
                "--whitespace=nowarn",
                "--index",
                &patch_path.to_string_lossy(),
            ]);
            c
        })
        .context("failed to run 'git apply' for a fork")?;
        if !out.status.success() {
            bail!(
                "failed to carry uncommitted changes into fork worktree {}: {}",
                worktree.display(),
                String::from_utf8_lossy(&out.stderr).trim()
            );
        }
        Ok(())
    })();
    let _ = std::fs::remove_file(&patch_path);
    result
}

/// Copies every untracked file of `worktree` into `dst` (preserving the
/// relative path). Git-ignored files are deliberately skipped. A missing
/// source entry (a race) is ignored; a failed copy of an existing entry is a
/// hard error. `policy` follows [`worktree_git_command`]: the status call
/// runs the clean filter for stat-changed files, so a source owned by a run
/// passes that run's policy file (sandboxed); a source no run can write
/// passes `None`.
pub fn worktree_copy_untracked(worktree: &Path, dst: &Path, policy: Option<&Path>) -> Result<()> {
    let mut c = worktree_git_command(policy, worktree)?;
    c.args(["status", "--porcelain", "-z"]);
    let out = crate::core::reaper::output_tracked(&mut c).with_context(|| {
        format!(
            "failed to list untracked files in worktree {}",
            worktree.display()
        )
    })?;
    if !out.status.success() {
        bail!(
            "git status failed in worktree {}: {}",
            worktree.display(),
            String::from_utf8_lossy(&out.stderr).trim()
        );
    }
    // NUL-separated porcelain records; an untracked file is `?? <path>`
    // (or `?? <src> -> <dst>` when the status rename heuristic pairs two
    // untracked files -- then only `<dst>` is the real path).
    for record in out.stdout.split(|&b| b == 0) {
        let Some(path_bytes) = record.strip_prefix(b"?? ") else {
            continue;
        };
        let path_str = std::str::from_utf8(path_bytes).with_context(|| {
            format!(
                "untracked path in worktree {} is not valid UTF-8",
                worktree.display()
            )
        })?;
        let rel = path_str
            .rsplit(" -> ")
            .next()
            .map(Path::new)
            .ok_or_else(|| anyhow::anyhow!("malformed untracked path: {path_str}"))?;
        if rel.has_root() {
            continue;
        }
        let from = worktree.join(rel);
        if !from.exists()
            && !from
                .symlink_metadata()
                .map(|m| m.file_type().is_symlink())
                .unwrap_or(false)
        {
            continue;
        }
        copy_tree_entry(&from, &dst.join(rel)).with_context(|| {
            format!(
                "failed to copy untracked {} into fork worktree {}",
                rel.display(),
                dst.display()
            )
        })?;
    }
    Ok(())
}

/// Recursive copy of a single untracked tree entry, recreating symlinks as
/// symlinks (never following them) and skipping any nested `.git` entry.
pub(crate) fn copy_tree_entry(from: &Path, to: &Path) -> std::io::Result<()> {
    let meta = std::fs::symlink_metadata(from)?;
    let ft = meta.file_type();
    if ft.is_symlink() {
        let target = std::fs::read_link(from)?;
        if let Some(parent) = to.parent() {
            std::fs::create_dir_all(parent)?;
        }
        #[cfg(unix)]
        {
            std::os::unix::fs::symlink(&target, to)?;
        }
        #[cfg(not(unix))]
        {
            let _ = target;
        }
    } else if ft.is_dir() {
        for entry in std::fs::read_dir(from)? {
            let entry = entry?;
            if entry.file_name() == ".git" {
                continue;
            }
            copy_tree_entry(&entry.path(), &to.join(entry.file_name()))?;
        }
    } else if ft.is_file() {
        if let Some(parent) = to.parent() {
            std::fs::create_dir_all(parent)?;
        }
        std::fs::copy(from, to)?;
    }
    Ok(())
}

/// Reads the `gitdir:` target of a worktree's `.git` file when it is a file
/// (a linked worktree) whose first line has the expected shape. Returns
/// `None` for a directory `.git`, a missing/malformed file, or a line that is
/// not a `gitdir:` pointer.
pub fn worktree_gitdir_target(worktree_path: &Path) -> Option<String> {
    let dotgit = worktree_path.join(".git");
    if !dotgit.is_file() {
        return None;
    }
    let content = std::fs::read_to_string(&dotgit).ok()?;
    content
        .lines()
        .next()?
        .trim()
        .strip_prefix("gitdir:")
        .map(|t| t.trim().to_string())
        .filter(|t| !t.is_empty())
}

/// Refuses a worktree whose `.git` file points OUTSIDE the repositories
/// agent-run manages for the project.
///
/// A job worktree is a linked worktree of the project's private bare
/// repository under `repos_root`; its `.git` file is
/// `gitdir: <repos_root>/<project>.git/worktrees/<...>`. Before any git
/// operation runs inside the worktree we verify that pointer resolves to a
/// location inside one of the allowed roots, so a tampered or stale `.git`
/// file cannot redirect our git calls at an arbitrary attacker-controlled
/// repository (whose config/hooks could then run code despite
/// [`harden_git`]).
///
/// A worktree with a directory `.git` is self-contained (its own repository
/// root, no `gitdir:` pointer); its executable config is neutralised by
/// [`harden_git`], so it is always accepted. A worktree with a `.git` FILE is a
/// linked worktree and its `gitdir:` target must canonicalize inside one of
/// `allowed_roots`.
///
/// `allowed_roots` are the repository locations agent-run uses for a project
/// (see [`crate::core::repos::project_git_repo`]): the private bare-repo root
/// (`config.repos_root`) for the current layout, plus the project's
/// workspace checkout (`config.workspace_root/<project>`) for legacy worktrees
/// still attached to the git-sync checkout. A pointer anywhere else is an
/// attacker-tampered link and is refused. Returns `Ok(())` in the accepted
/// cases and when the worktree is absent; a missing `gitdir:` line, a pointer
/// that does not resolve, or a target outside every allowed root is a hard
/// error.
pub fn worktree_gitdir_in_expected_roots(
    worktree_path: &Path,
    allowed_roots: &[PathBuf],
) -> Result<()> {
    if !worktree_path.exists() {
        return Ok(());
    }
    let dotgit = worktree_path.join(".git");
    if dotgit.is_dir() {
        // A directory .git means the worktree is its own repository root
        // (self-contained, not a linked worktree): it carries no `gitdir:`
        // pointer, and any executable config it holds (fsmonitor, hooks,
        // external diff) is neutralised by `harden_git`. There is no pointer
        // to validate.
        return Ok(());
    }
    if !dotgit.is_file() {
        // No .git entry at all: a broken/dangling worktree. Let the git call
        // itself fail with its own message rather than guessing.
        return Ok(());
    }
    let Some(target) = worktree_gitdir_target(worktree_path) else {
        return Err(crate::core::error::AgentRunError::invalid(
            "worktree_gitdir_outside_repos",
            format!(
                "Refusing to run git in worktree {}: its .git file has no readable 'gitdir:' pointer",
                worktree_path.display()
            ),
        )
        .into());
    };
    // Resolve the pointer to an absolute path WITHOUT following symlinks. A
    // lexical (component-wise) containment test needs no target to exist, so
    // a dangling worktree -- whose `.git` points at an admin directory that is
    // (re)created on repair -- is not rejected here; a tampered pointer at an
    // unrelated location is. `..` segments are folded lexically (via
    // `components`), so `../../elsewhere` cannot smuggle a target back out of
    // an allowed root.
    let raw = Path::new(&target);
    let resolved = if raw.is_absolute() {
        raw.to_path_buf()
    } else {
        worktree_path.join(raw)
    };
    let resolved = resolved.components().fold(PathBuf::new(), |mut acc, c| {
        acc.push(c);
        acc
    });

    // Each allowed root contributes its raw path and, when it exists, its
    // symlink-resolved (canonical) path.
    let mut roots: Vec<PathBuf> = Vec::new();
    for root in allowed_roots {
        roots.push(root.to_path_buf());
        if let Ok(c) = root.canonicalize() {
            roots.push(c);
        }
    }

    // Lexical containment: the raw pointer must point inside an allowed root.
    if roots.iter().any(|r| resolved.starts_with(r.as_path())) {
        // If the target exists, also confirm that symlinks do not resolve it
        // back OUT of every allowed root (a symlink planted at a path that is
        // lexically inside a root but points elsewhere would otherwise be
        // followed by git).
        if resolved.exists() {
            if let Ok(canonical) = resolved.canonicalize() {
                if roots.iter().any(|r| canonical.starts_with(r.as_path())) {
                    return Ok(());
                }
                return Err(crate::core::error::AgentRunError::invalid(
                    "worktree_gitdir_outside_repos",
                    format!(
                        "Refusing to run git in worktree {}: its .git points at {}, which resolves outside the repositories kubeadp-agent manages for this project",
                        worktree_path.display(),
                        canonical.display()
                    ),
                )
                .into());
            }
        }
        return Ok(());
    }

    Err(crate::core::error::AgentRunError::invalid(
        "worktree_gitdir_outside_repos",
        format!(
            "Refusing to run git in worktree {}: its .git points at {}, outside the repositories kubeadp-agent manages for this project",
            worktree_path.display(),
            resolved.display()
        ),
    )
    .into())
}

/// The roots a worktree's `.git` pointer is allowed to resolve inside for a
/// project (see [`worktree_gitdir_in_expected_roots`]): the private
/// bare-repo root, the `repo-sync` root `<workspace_root>/.roots/<project>`
/// (where `<workspace_root>/<project>` is a symlink into `.roots/<project>/.worktrees/<sha>`
/// and its `.git` points into `.roots/<project>/.git`), and, for legacy
/// worktrees still attached to the checkout, the project's workspace checkout.
pub fn expected_worktree_roots(
    config: &crate::core::config::Config,
    project: &str,
) -> Vec<PathBuf> {
    let mut roots = vec![config.repos_root.clone()];
    let checkout = crate::core::workspace_layout::project_checkout(&config.workspace_root, project);
    if checkout != config.repos_root {
        // When `checkout` is itself a linked worktree (e.g. repo-sync's
        // `.roots/<project>/.worktrees/<sha>`), also allow the common `.git`
        // directory its `gitdir:` pointer resolves into.
        if let Some(target) = worktree_gitdir_target(&checkout) {
            let raw = Path::new(&target);
            let resolved = if raw.is_absolute() {
                raw.to_path_buf()
            } else {
                checkout.join(raw)
            };
            let folded = resolved.components().fold(PathBuf::new(), |mut acc, c| {
                acc.push(c);
                acc
            });
            // `<repo>/.git/worktrees/<name>` -> allow `<repo>/.git` and `<repo>`.
            if let Some(worktrees_dir) = folded.parent() {
                if let Some(git_dir) = worktrees_dir.parent() {
                    roots.push(git_dir.to_path_buf());
                    if let Some(repo_root) = git_dir.parent() {
                        roots.push(repo_root.to_path_buf());
                    }
                }
            }
        }
        roots.push(checkout);
    }
    let reposync_root = config.workspace_root.join(".roots").join(project);
    if !roots.contains(&reposync_root) {
        roots.push(reposync_root);
    }
    roots
}

/// Validates that the checkout of `project` exists and is a valid git repository.
pub fn validate_project_repo(workspace_root: &Path, project: &str) -> Result<PathBuf> {
    if !crate::core::workspace_layout::is_valid_key(project) {
        return Err(crate::core::error::AgentRunError::invalid(
            "invalid_project",
            format!("'{project}' does not name a repository: expected <project>/<context>"),
        )
        .into());
    }
    let project_dir = crate::core::workspace_layout::project_checkout(workspace_root, project);
    if !project_dir.exists() {
        return Err(crate::core::error::AgentRunError::invalid(
            "project_not_found",
            format!(
                "Project directory does not exist: {}",
                project_dir.display()
            ),
        )
        .into());
    }
    if !project_dir.is_dir() {
        return Err(crate::core::error::AgentRunError::invalid(
            "project_not_a_directory",
            format!("Project path is not a directory: {}", project_dir.display()),
        )
        .into());
    }

    // Verify it is a git repo using `git rev-parse --is-inside-work-tree`
    let output = crate::core::reaper::output_tracked(&mut {
        let mut c = hardened_git(&project_dir)?;
        c.args(["rev-parse", "--is-inside-work-tree"]);
        c
    })
    .with_context(|| {
        format!(
            "Failed to execute 'git' command for {} (ensure git is installed and in PATH)",
            project_dir.display()
        )
    })?;

    if !output.status.success() {
        return Err(crate::core::error::AgentRunError::invalid(
            "not_a_git_repository",
            format!(
                "Project '{}' at {} is not a valid git repository: {}",
                project,
                project_dir.display(),
                String::from_utf8_lossy(&output.stderr).trim()
            ),
        )
        .into());
    }

    Ok(project_dir)
}

/// Validates that `worktree_path` is a git checkout of the SAME repository as
/// `project_dir` (used by `start --from-worktree`). Returns the canonicalized
/// worktree path.
pub fn validate_external_worktree(project_dir: &Path, worktree_path: &Path) -> Result<PathBuf> {
    validate_external_worktree_with_repos(project_dir, None, worktree_path)
}

/// Validates that `worktree_path` is a git checkout of the same repository as
/// `project_dir` or the worker's own private bare repository for that project
/// (under `.agent-repos`). Returns the canonicalized worktree path.
pub fn validate_external_worktree_with_repos(
    project_dir: &Path,
    private_repo: Option<&Path>,
    worktree_path: &Path,
) -> Result<PathBuf> {
    let wt = worktree_path.canonicalize().map_err(|_| {
        anyhow::Error::from(crate::core::error::AgentRunError::not_found(
            "worktree_not_found",
            format!(
                "External worktree path does not exist: {}",
                worktree_path.display()
            ),
        ))
    })?;

    // The git common dir (real .git of the main worktree) uniquely identifies a
    // repository across worktrees; both must resolve to the same location.
    let common_dir = |dir: &Path| -> Result<PathBuf> {
        // The probe reads the place's `.git` file and config, which a run can
        // have planted: in a place a run can write it runs in the one-command
        // sandbox (see one_command_git), elsewhere in the plain hardened git.
        let mut c = one_command_git(dir)
            .with_context(|| format!("cannot build the git probe for {}", dir.display()))?;
        let out = crate::core::reaper::output_tracked(&mut {
            c.args(["rev-parse", "--git-common-dir"]);
            c
        })
            .with_context(|| format!("Failed to execute 'git rev-parse --git-common-dir' in {} (ensure git is installed and in PATH)", dir.display()))?;
        if !out.status.success() {
            return Err(crate::core::error::AgentRunError::invalid(
                "not_a_git_checkout",
                format!(
                    "Not a git checkout: {} ({})",
                    dir.display(),
                    String::from_utf8_lossy(&out.stderr).trim()
                ),
            )
            .into());
        }
        let raw = String::from_utf8_lossy(&out.stdout).trim().to_string();
        let p = Path::new(&raw);
        let p = if p.is_absolute() {
            p.to_path_buf()
        } else {
            dir.join(p)
        };
        p.canonicalize()
            .with_context(|| format!("Failed to canonicalize git common dir '{}'", p.display()))
    };

    let project_common = common_dir(project_dir).with_context(|| {
        format!(
            "Project directory {} is not a git checkout",
            project_dir.display()
        )
    })?;
    let wt_common = common_dir(&wt)?;

    let matches_private = private_repo
        .filter(|p| p.exists())
        .and_then(|p| common_dir(p).ok())
        .is_some_and(|priv_common| wt_common == priv_common);

    if project_common != wt_common && !matches_private {
        return Err(crate::core::error::AgentRunError::invalid(
            "worktree_wrong_repo",
            format!(
                "External worktree {} does not belong to the same git repository as project {} (git common dirs {} vs {})",
                wt.display(),
                project_dir.display(),
                wt_common.display(),
                project_common.display()
            ),
        )
        .into());
    }

    Ok(wt)
}

/// Carries over uncommitted tracked changes (staged and unstaged relative to
/// `HEAD`) and non-ignored untracked files from `source_wt` into `dest_wt`.
/// `source_wt` is usually another job's worktree: `source_policy` must be
/// that job's policy file, so the source-side diff and ls-files run in the
/// source job's sandbox (a filter the job planted there can then see no
/// credentials). A source no run can write passes `None`. The apply into
/// `dest_wt` (a fresh, worker-created worktree) stays unsandboxed: `git
/// apply` executes no worktree programs.
pub fn carry_over_worktree_changes(
    source_wt: &Path,
    dest_wt: &Path,
    source_policy: Option<&Path>,
) -> Result<()> {
    use std::io::Write;
    use std::process::Stdio;

    // 1. Tracked changes (staged + unstaged) relative to HEAD.
    let mut diff_cmd = worktree_git_command(source_policy, source_wt)?;
    diff_cmd.args(["diff", "--binary", "HEAD", "--no-ext-diff", "--no-textconv"]);
    let diff_out = crate::core::reaper::output_tracked(&mut diff_cmd)
        .with_context(|| format!("Failed to diff source worktree {}", source_wt.display()))?;
    if !diff_out.status.success() {
        let err = String::from_utf8_lossy(&diff_out.stderr);
        bail!(
            "Failed to read uncommitted changes from {}: {}",
            source_wt.display(),
            err.trim()
        );
    }
    if !diff_out.stdout.is_empty() {
        let mut child = fresh_worktree_git(dest_wt)?
            .args(["apply", "--whitespace=nowarn", "-"])
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::piped())
            .spawn()
            .with_context(|| format!("Failed to run 'git apply' in {}", dest_wt.display()))?;
        if let Some(mut stdin) = child.stdin.take() {
            stdin
                .write_all(&diff_out.stdout)
                .context("Failed to write diff to 'git apply'")?;
        }
        let apply_out = child
            .wait_with_output()
            .context("Failed to wait for 'git apply'")?;
        if !apply_out.status.success() {
            let err = String::from_utf8_lossy(&apply_out.stderr);
            bail!(
                "Failed to carry over uncommitted changes from {} to {}: {}",
                source_wt.display(),
                dest_wt.display(),
                err.trim()
            );
        }
    }

    // 2. Untracked (non-ignored) files.
    let mut ls_cmd = worktree_git_command(source_policy, source_wt)?;
    ls_cmd.args(["ls-files", "--others", "--exclude-standard", "-z"]);
    let ls_out = crate::core::reaper::output_tracked(&mut ls_cmd)
        .with_context(|| format!("Failed to list untracked files in {}", source_wt.display()))?;
    if !ls_out.status.success() {
        let err = String::from_utf8_lossy(&ls_out.stderr);
        bail!(
            "Failed to list untracked files in {}: {}",
            source_wt.display(),
            err.trim()
        );
    }
    for entry in ls_out.stdout.split(|b| *b == 0) {
        if entry.is_empty() {
            continue;
        }
        let rel =
            std::str::from_utf8(entry).with_context(|| "Untracked file path is not valid UTF-8")?;
        let src = source_wt.join(rel);
        let dst = dest_wt.join(rel);
        let meta = match std::fs::symlink_metadata(&src) {
            Ok(m) => m,
            Err(_) => continue,
        };
        if let Some(parent) = dst.parent() {
            std::fs::create_dir_all(parent).with_context(|| {
                format!("Failed to create parent directory {}", parent.display())
            })?;
        }
        if meta.file_type().is_symlink() {
            let target = std::fs::read_link(&src)
                .with_context(|| format!("Failed to read symlink {}", src.display()))?;
            #[cfg(unix)]
            {
                let _ = std::fs::remove_file(&dst);
                std::os::unix::fs::symlink(&target, &dst)
                    .with_context(|| format!("Failed to create symlink {}", dst.display()))?;
            }
        } else if meta.is_file() {
            std::fs::copy(&src, &dst).with_context(|| {
                format!(
                    "Failed to copy untracked file {} to {}",
                    src.display(),
                    dst.display()
                )
            })?;
        }
    }
    Ok(())
}

/// Returns true if the git error indicates index lock contention.
pub fn is_lock_contention_error(stderr: &str) -> bool {
    stderr.contains("index.lock")
        || (stderr.contains(".lock") && stderr.contains("Unable to create"))
}

/// Returns true when `ref_name` resolves to a commit in `repo_dir`.
pub fn git_ref_exists(repo_dir: &Path, ref_name: &str) -> Result<bool> {
    let output = crate::core::reaper::output_tracked(&mut {
        let mut c = hardened_git(repo_dir)?;
        c.args([
            "rev-parse",
            "--verify",
            "--quiet",
            &format!("{}^{{commit}}", ref_name),
        ]);
        c
    })
    .with_context(|| {
        format!(
            "Failed to execute 'git rev-parse' in {} (ensure git is installed and in PATH)",
            repo_dir.display()
        )
    })?;
    Ok(output.status.success())
}

/// Creates a new git worktree with an isolated branch.
///
/// Returns the resolved, concrete commit SHA that the worktree branch was
/// actually created from. Callers store this in `JobMetadata.base_ref` so
/// later `diff` comparisons point at a fixed commit, not a moving branch
/// name or the worktree's own HEAD.
///
/// When `base_ref` does not resolve as-is (e.g. a bare branch name in a
/// git-sync shallow clone where only `origin/<name>` exists as a
/// remote-tracking ref), falls back to `origin/<base_ref>`.
pub fn create_worktree(
    repo_dir: &Path,
    worktree_path: &Path,
    branch_name: &str,
    base_ref: &str,
) -> Result<String> {
    // 1. Check if worktree destination path already exists (job ID collision or stale directory)
    if worktree_path.exists() {
        bail!(
            "Worktree destination path already exists: {} (stale worktree directory or job ID collision)",
            worktree_path.display()
        );
    }

    // 2. Validate that base_ref exists in repo_dir. A bare branch name may
    //    not resolve locally (git-sync shallow clones keep only the
    //    remote-tracking ref), so retry with an `origin/` prefix before
    //    giving up.
    let mut validated_ref = base_ref.to_string();
    if !git_ref_exists(repo_dir, base_ref)? {
        let fallback = format!("origin/{}", base_ref);
        if git_ref_exists(repo_dir, &fallback)? {
            validated_ref = fallback;
        } else {
            return Err(crate::core::error::AgentRunError::invalid(
                "git_ref_not_found",
                format!(
                    "Git reference '{}' does not exist in repository '{}'",
                    base_ref,
                    repo_dir.display()
                ),
            )
            .into());
        }
    }

    // 3. Ensure parent directory exists
    if let Some(parent) = worktree_path.parent() {
        std::fs::create_dir_all(parent)
            .with_context(|| format!("Failed to create directory {}", parent.display()))?;
    }

    // 4. Resolve the validated ref to its concrete commit SHA.
    let sha_output = crate::core::reaper::output_tracked(&mut {
        let mut c = hardened_git(repo_dir)?;
        c.args(["rev-parse", &format!("{}^{{commit}}", validated_ref)]);
        c
    })
    .with_context(|| {
        format!(
            "Failed to execute 'git rev-parse' in {} (ensure git is installed and in PATH)",
            repo_dir.display()
        )
    })?;
    if !sha_output.status.success() {
        return Err(crate::core::error::AgentRunError::invalid(
            "git_ref_not_found",
            format!(
                "Failed to resolve git reference '{}' to a commit SHA in repository '{}'",
                validated_ref,
                repo_dir.display()
            ),
        )
        .into());
    }
    let resolved_sha = String::from_utf8_lossy(&sha_output.stdout)
        .trim()
        .to_string();

    let max_retries = 5;
    let mut attempt = 0;
    let output = loop {
        attempt += 1;
        let output = crate::core::reaper::output_tracked(&mut {
            let mut c = hardened_git(repo_dir)?;
            c.args([
                "worktree",
                "add",
                "-b",
                branch_name,
                &worktree_path.to_string_lossy(),
                &validated_ref,
            ]);
            c
        })
        .with_context(|| {
            format!(
                "Failed to execute 'git worktree add' for {} (ensure git is installed and in PATH)",
                worktree_path.display()
            )
        })?;

        if output.status.success() {
            break output;
        }

        let err = String::from_utf8_lossy(&output.stderr);
        if is_lock_contention_error(&err) && attempt <= max_retries {
            std::thread::sleep(std::time::Duration::from_millis(50 * (1 << (attempt - 1))));
            continue;
        }

        break output;
    };

    if !output.status.success() {
        let err = String::from_utf8_lossy(&output.stderr);
        let trimmed_err = err.trim();
        if trimmed_err.contains("already exists") {
            bail!(
                "Cannot create worktree: branch '{}' or destination '{}' already exists: {}",
                branch_name,
                worktree_path.display(),
                trimmed_err
            );
        } else if trimmed_err.contains("invalid reference")
            || trimmed_err.contains("not a valid object name")
        {
            return Err(crate::core::error::AgentRunError::invalid(
                "git_ref_not_found",
                format!(
                    "Git reference '{}' does not exist in repository '{}': {}",
                    base_ref,
                    repo_dir.display(),
                    trimmed_err
                ),
            )
            .into());
        } else {
            bail!(
                "git worktree add failed for '{}' from ref '{}': {}",
                worktree_path.display(),
                base_ref,
                trimmed_err
            );
        }
    }

    Ok(resolved_sha)
}

/// Removes the worktree of a run and its entry in the repository.
///
/// Always with `--force`: git then runs nothing inside the worktree. Whether
/// it holds changes is the caller's question, answered before with
/// [`is_worktree_dirty`] in a sandbox.
pub fn remove_worktree(repo_dir: &Path, worktree_path: &Path) -> Result<()> {
    let mut c = hardened_git(repo_dir)?;
    c.args(["worktree", "remove", "--force"]).arg(worktree_path);

    let output = crate::core::reaper::output_tracked(&mut c).with_context(|| {
        format!(
            "Failed to execute 'git worktree remove' for {} (ensure git is installed and in PATH)",
            worktree_path.display()
        )
    })?;

    if !output.status.success() {
        bail!(
            "git worktree remove failed for {}: {}",
            worktree_path.display(),
            String::from_utf8_lossy(&output.stderr).trim()
        );
    }

    // Ensure directory is cleaned up if git worktree remove left a directory shell
    if worktree_path.exists() {
        let _ = std::fs::remove_dir_all(worktree_path);
    }

    Ok(())
}

/// Checks whether a leftover worktree directory can be safely swept with
/// `remove_dir_all` after a failed `git worktree remove`.
///
/// A failed `git worktree remove` leaves the worktree's files behind, and those
/// may include files the agent (or a user) created that the repository does not
/// know about; the old fallback deleted the whole directory blindly. The only
/// content that is always safe to delete is the worktree's own git
/// bookkeeping -- for a linked worktree that is the `.git` file pointing into
/// the main repository (or nothing, when git already deleted it).
///
/// This is deliberate pure-filesystem inspection: it does not shell out to git,
/// because the worktree's bookkeeping may be exactly what is broken (e.g. the
/// `.git` file missing, which already makes `git worktree remove` fail).
/// Returns `Ok(())` when the directory is missing, empty, or holds nothing but
/// the `.git` entry; otherwise returns up to `max_entries` entry names (sorted,
/// for deterministic messages) as the reason to keep the directory.
pub fn worktree_dir_can_be_swept(
    worktree_path: &Path,
    max_entries: usize,
) -> Result<(), Vec<String>> {
    if !worktree_path.exists() {
        return Ok(());
    }
    let entries = std::fs::read_dir(worktree_path)
        .map_err(|e| {
            vec![format!(
                "Failed to read directory {}: {e}",
                worktree_path.display()
            )]
        })?
        .filter_map(|entry| {
            entry
                .ok()
                .map(|e| e.file_name().to_string_lossy().to_string())
        })
        .filter(|name| name.as_str() != ".git")
        .collect::<Vec<String>>();
    if entries.is_empty() {
        return Ok(());
    }
    let mut names = entries;
    names.sort();
    let mut shown = names;
    shown.truncate(max_entries);
    Err(shown)
}

/// Deletes a git branch in the repository.
pub fn delete_branch(repo_dir: &Path, branch_name: &str) -> Result<()> {
    let output = crate::core::reaper::output_tracked(&mut {
        let mut c = hardened_git(repo_dir)?;
        c.args(["branch", "-D", branch_name]);
        c
    })
    .with_context(|| {
        format!(
            "Failed to execute 'git branch -D' in {}",
            repo_dir.display()
        )
    })?;

    if !output.status.success() {
        let err = String::from_utf8_lossy(&output.stderr);
        bail!("git branch -D failed for '{}': {}", branch_name, err.trim());
    }

    Ok(())
}

/// Resolves a branch name to its tip commit SHA.
pub fn get_branch_tip_sha(repo_dir: &Path, branch_name: &str) -> Result<String> {
    let output = crate::core::reaper::output_tracked(&mut {
        let mut c = hardened_git(repo_dir)?;
        c.args(["rev-parse", &format!("{}^{{commit}}", branch_name)]);
        c
    })
    .with_context(|| {
        format!(
            "Failed to execute 'git rev-parse' in {} (ensure git is installed and in PATH)",
            repo_dir.display()
        )
    })?;

    if !output.status.success() {
        bail!(
            "Failed to resolve branch '{}' to a commit SHA in repository '{}': {}",
            branch_name,
            repo_dir.display(),
            String::from_utf8_lossy(&output.stderr).trim()
        );
    }

    Ok(String::from_utf8_lossy(&output.stdout).trim().to_string())
}

/// Counts commits on `branch` that are neither merged into `base` nor reachable
/// from any remote-tracking ref (`git rev-list <branch> --not --remotes <base> --count`).
pub fn count_unmerged_unpushed_commits(repo_dir: &Path, branch: &str, base: &str) -> Result<usize> {
    if !git_ref_exists(repo_dir, branch)? {
        return Ok(0);
    }

    let mut args = vec!["rev-list", branch, "--not", "--remotes"];

    let mut validated_base = None;
    if !base.is_empty() {
        if git_ref_exists(repo_dir, base)? {
            validated_base = Some(base.to_string());
        } else {
            let fallback = format!("origin/{}", base);
            if git_ref_exists(repo_dir, &fallback)? {
                validated_base = Some(fallback);
            }
        }
        if validated_base.is_none() {
            tracing::warn!(
                component = "git",
                base = %base,
                repo = %repo_dir.display(),
                error = "base ref not found",
                action = "ignored",
                "base ref not found; skipping merged-into-base part of unpushed-commit check"
            );
        }
    }

    if let Some(ref b) = validated_base {
        args.push(b);
    }
    args.push("--count");

    let output = crate::core::reaper::output_tracked(&mut {
        let mut c = hardened_git(repo_dir)?;
        c.args(&args);
        c
    })
    .with_context(|| {
        format!(
            "Failed to execute 'git rev-list' in {} (ensure git is installed and in PATH)",
            repo_dir.display()
        )
    })?;

    if !output.status.success() {
        bail!(
            "git rev-list failed for '{}' in {}: {}",
            branch,
            repo_dir.display(),
            String::from_utf8_lossy(&output.stderr).trim()
        );
    }

    let count_str = String::from_utf8_lossy(&output.stdout).trim().to_string();
    let count: usize = count_str.parse().with_context(|| {
        format!(
            "Failed to parse commit count from git rev-list output: '{}'",
            count_str
        )
    })?;

    Ok(count)
}

/// Resolves the `HEAD` commit of a git worktree directly from the ref
/// files, without running git and without a sandbox.
///
/// The files live in a folder the job can write, and the daemon reads them
/// on every status poll, so every read is bounded and refuses anything but
/// a regular file: `.git` and `HEAD` at most 4 KiB, a loose ref at most 4
/// KiB, `packed-refs` at most 1 MiB, and no link is followed below the
/// worktree or the gitdir ([`read_beneath`](crate::core::run_home::read_beneath)
/// opens every component `O_NOFOLLOW` and the file itself `O_NONBLOCK`, so
/// a planted FIFO named `HEAD` answers at once instead of blocking the
/// reader).
///
/// `repo_dir` is the repository the job record says the worktree belongs
/// to: the `.git` pointer in a worktree is job-writable and is only trusted
/// inside that repository (a pointer that leaves it makes this return
/// `None`). A linked worktree's branch refs are not in its own gitdir; they
/// live in the repository's shared ("common") ref store, named by the
/// gitdir's `commondir` file — the same files a sandboxed `git` in the
/// worktree reads to resolve `HEAD` itself.
///
/// A `None` result (missing or unreadable pointer, unresolvable symref,
/// malformed SHA, anything hostile) means the caller cannot prove what
/// `git log base..HEAD` would answer and must not use the fast path. No git
/// program is ever executed here.
pub fn worktree_head_commit(worktree: &Path, repo_dir: &Path) -> Option<String> {
    let dot_git = worktree.join(".git");
    let gitdir = if dot_git.is_dir() {
        // A main worktree keeps its gitdir in place; a job's worktree is a
        // linked one (the `.git` pointer file below).
        dot_git
    } else if dot_git.is_file() {
        // Linked worktree: the `.git` file is `gitdir: <path>`, relative to
        // the worktree.
        let pointer = String::from_utf8(crate::core::run_home::read_beneath(
            worktree,
            Path::new(".git"),
            4096,
        )?)
        .ok()?;
        let path = pointer
            .lines()
            .next()?
            .trim()
            .strip_prefix("gitdir:")?
            .trim();
        let p = PathBuf::from(path);
        if p.is_absolute() {
            p
        } else {
            worktree.join(p)
        }
    } else {
        return None;
    };

    // The pointer is job-writable: only trust it inside the job's
    // repository.
    let repo = std::fs::canonicalize(repo_dir).ok()?;
    let gitdir = std::fs::canonicalize(&gitdir).ok()?;
    if !gitdir.starts_with(&repo) {
        return None;
    }

    let head = String::from_utf8(crate::core::run_home::read_beneath(
        &gitdir,
        Path::new("HEAD"),
        4096,
    )?)
    .ok()?
    .lines()
    .next()?
    .trim()
    .to_string();
    if let Some(refname) = head.strip_prefix("ref:") {
        resolve_ref(&gitdir, &repo, refname.trim())
    } else {
        valid_commit_sha(&head)
    }
}

/// Resolves a full ref name (as `HEAD`'s `ref:` line carries it, e.g.
/// `refs/heads/job/x`) against a gitdir's own loose refs and packed-refs
/// first, then — for a linked worktree, whose branch refs are not in its
/// own gitdir — against the shared ("common") store the gitdir's
/// `commondir` file names. Loose refs win over packed-refs in each store,
/// exactly like git. Syntactically unsafe ref names (absolute,
/// parent-directory, NUL) are refused, so a job-planted `HEAD` can never
/// make the worker read outside the ref store.
fn resolve_ref(gitdir: &Path, repo: &Path, refname: &str) -> Option<String> {
    if refname.is_empty()
        || refname.starts_with('/')
        || refname.contains("..")
        || refname.contains('\0')
    {
        return None;
    }
    if let Some(sha) = read_ref_from_gitdir(gitdir, refname) {
        return Some(sha);
    }
    common_gitdir(gitdir, repo).and_then(|common| read_ref_from_gitdir(&common, refname))
}

/// Reads one full ref name from a gitdir's loose refs, then its
/// packed-refs.
fn read_ref_from_gitdir(gitdir: &Path, refname: &str) -> Option<String> {
    // A full ref name is the loose ref's path straight below the gitdir.
    if let Some(bytes) = crate::core::run_home::read_beneath(gitdir, Path::new(refname), 4096) {
        if let Ok(text) = std::str::from_utf8(&bytes) {
            if let Some(line) = text.lines().next() {
                if let Some(sha) = valid_commit_sha(line) {
                    return Some(sha);
                }
            }
        }
    }
    // packed-refs: "sha refname" lines, with `#` comments and `^` peeled
    // continuation lines in between.
    let bytes = crate::core::run_home::read_beneath(gitdir, Path::new("packed-refs"), 1024 * 1024)?;
    let text = String::from_utf8(bytes).ok()?;
    for line in text.lines() {
        let line = line.trim();
        if line.is_empty() || line.starts_with('#') || line.starts_with('^') {
            continue;
        }
        let (sha, name) = match line.split_once(' ') {
            Some(parts) => parts,
            None => continue,
        };
        if name == refname {
            return valid_commit_sha(sha);
        }
    }
    None
}

/// The shared ("common") gitdir of a linked worktree, named by the
/// gitdir's `commondir` file (a path relative to the gitdir), only if it
/// stays inside the job's repository.
fn common_gitdir(gitdir: &Path, repo: &Path) -> Option<PathBuf> {
    let bytes = crate::core::run_home::read_beneath(gitdir, Path::new("commondir"), 4096)?;
    let line = String::from_utf8(bytes)
        .ok()?
        .lines()
        .next()?
        .trim()
        .to_string();
    // A legitimate commondir is a relative path (`../..` from
    // `<common>/worktrees/<id>` to `<common>`), so it must not be refused up
    // front: the containment check below is what keeps a planted commondir
    // inside the job's repository.
    if line.is_empty() || line.starts_with('/') {
        return None;
    }
    let common = std::fs::canonicalize(gitdir.join(&line)).ok()?;
    if common.starts_with(repo) {
        Some(common)
    } else {
        None
    }
}

/// A full 40- or 64-hex commit object id (SHA-1 or SHA-256 repositories),
/// nothing else.
fn valid_commit_sha(s: &str) -> Option<String> {
    let s = s.trim();
    if (40..=64).contains(&s.len()) && s.bytes().all(|b| b.is_ascii_hexdigit()) {
        Some(s.to_ascii_lowercase())
    } else {
        None
    }
}

/// The commits a job added on top of its base, for the status routes.
///
/// Running a git in the job's worktree is the only status-route fact that
/// needs a program at all: the worktree's gitdir is job-writable, which is
/// exactly why the call runs in the job's sandbox. Everything else the
/// status route touches is in-memory state or a bounded file read (the job
/// record, the log tail, `/proc` for the live pid, the per-run queue files,
/// the bounded worktree scan of the running activity) and cannot block.
/// This function is therefore the one place that must not block either:
///
/// - a job that has not committed yet (a starting job, the whole window
///   from worktree creation until its first commit) answers empty at once:
///   its `HEAD` resolves to the base commit itself, read straight from the
///   ref files ([`worktree_head_commit`]), so `git log base..HEAD` is empty
///   by construction. This is the window where a few jobs starting at once
///   on a loaded node (gVisor) made the operator's 10 s job poll time out;
/// - the answer is cached per job together with the `HEAD` it belongs to; a
///   poll whose `HEAD` has not moved gets the cached answer;
/// - a settled (terminal) job runs the git call synchronously, so its
///   answer is authoritative;
/// - any other job returns the last known answer at once and refreshes it in
///   the background; the new commits follow on a later poll.
///
/// `repo_dir` is the repository the job record says the worktree belongs to
/// (the worktree's `.git` pointer is job-writable and only trusted inside
/// it). Best-effort throughout: any git failure degrades to the last known
/// (or empty) list — this feeds the status route, which must never fail or
/// stall because of a missing, detached, hostile, or freshly created
/// worktree. `policy` follows [`worktree_git_command`]: the call is
/// read-only and executes no worktree program, but it still follows the
/// worktree's (job-tamperable) gitdir, so a job worktree passes the job's
/// policy when it is still available.
pub fn worktree_job_commits(
    worktree_path: &Path,
    base_ref: &str,
    policy: Option<&Path>,
    repo_dir: &Path,
    job_id: &str,
    settled: bool,
) -> Vec<String> {
    if !worktree_path.is_dir() || base_ref.is_empty() {
        return Vec::new();
    }
    let head = worktree_head_commit(worktree_path, repo_dir);

    // A job that has not committed yet: HEAD is the base commit itself, so
    // the range is empty by construction — answer without the sandboxed
    // call. The proof reads the same HEAD a sandboxed git would read.
    if let Some(head) = &head {
        if head.eq_ignore_ascii_case(base_ref) {
            return Vec::new();
        }
    }

    // A failed probe (worktree outside the job's repository, or hostile or
    // unreadable git files): no fast path and no cache — answer the direct
    // call, exactly as before the cache existed.
    let Some(head) = head else {
        return sandboxed_worktree_commits(policy, worktree_path, base_ref);
    };

    let mut cache = WORKTREE_COMMITS_CACHE
        .lock()
        .unwrap_or_else(|e| e.into_inner());
    if !cache.contains_key(job_id) && cache.len() >= 1024 {
        // Bounded memory: a daemon that outlives thousands of jobs clears
        // the stale answers and re-answers them on demand.
        cache.clear();
    }
    let entry = cache
        .entry(job_id.to_string())
        .or_insert(WorktreeCommitsEntry {
            head: None,
            commits: Vec::new(),
            in_flight: false,
        });

    // The cached answer belongs to exactly the HEAD we just read.
    if entry.head.as_deref() == Some(head.as_str()) {
        return entry.commits.clone();
    }

    if settled {
        // A terminal job's answer must be authoritative: run the call now.
        let commits = sandboxed_worktree_commits(policy, worktree_path, base_ref);
        entry.head = head;
        entry.commits = commits.clone();
        return commits;
    }

    // A live job never waits on the sandboxed call: answer the last known
    // commits and let the new ones follow, refreshed in the background.
    if !entry.in_flight {
        entry.in_flight = true;
        let worktree = worktree_path.to_path_buf();
        let base = base_ref.to_string();
        let policy = policy.map(Path::to_path_buf);
        let repo = repo_dir.to_path_buf();
        let job = job_id.to_string();
        std::thread::spawn(move || {
            let head = worktree_head_commit(&worktree, &repo);
            let commits = sandboxed_worktree_commits(policy.as_deref(), &worktree, &base);
            let mut cache = WORKTREE_COMMITS_CACHE
                .lock()
                .unwrap_or_else(|e| e.into_inner());
            if let Some(entry) = cache.get_mut(&job) {
                entry.head = head;
                entry.commits = commits;
                entry.in_flight = false;
            }
        });
    }
    entry.commits.clone()
}

/// The sandboxed `git log base..HEAD` itself (newest first), best effort:
/// any failure (missing git, sandbox spawn, non-zero exit) yields an empty
/// list rather than an error.
fn sandboxed_worktree_commits(
    policy: Option<&Path>,
    worktree_path: &Path,
    base_ref: &str,
) -> Vec<String> {
    let Ok(mut c) = worktree_git_command(policy, worktree_path) else {
        return Vec::new();
    };
    c.args(["log", "--format=%H", &format!("{}..HEAD", base_ref)]);
    let Ok(output) = crate::core::reaper::output_tracked(&mut c) else {
        return Vec::new();
    };
    if !output.status.success() {
        return Vec::new();
    }
    String::from_utf8_lossy(&output.stdout)
        .lines()
        .map(|l| l.trim().to_string())
        .filter(|l| !l.is_empty())
        .collect()
}

/// One job's last known answer to "which commits did it make on top of its
/// base", together with the `HEAD` it was computed for; `in_flight` marks a
/// background refresh that is still running.
#[derive(Default)]
struct WorktreeCommitsEntry {
    head: Option<String>,
    commits: Vec<String>,
    in_flight: bool,
}

/// The per-job commit answers for the status routes (see
/// [`worktree_job_commits`]): one entry per job id, bounded.
static WORKTREE_COMMITS_CACHE: std::sync::LazyLock<
    std::sync::Mutex<std::collections::HashMap<String, WorktreeCommitsEntry>>,
> = std::sync::LazyLock::new(|| std::sync::Mutex::new(std::collections::HashMap::new()));

/// Checks whether a worktree contains uncommitted modifications or untracked files.
///
/// `git status` executes the clean filter for every file whose stat data
/// changed, so a worktree owned by a job or session must pass that run's
/// policy file (the check runs in the run's sandbox); a worktree no run can
/// write passes `None`.
pub fn is_worktree_dirty(worktree_path: &Path, policy: Option<&Path>) -> Result<bool> {
    let mut c = worktree_git_command(policy, worktree_path)?;
    c.args(["status", "--porcelain"]);
    let output = crate::core::reaper::output_tracked(&mut c).with_context(|| {
        format!(
            "Failed to execute 'git status' in {} (ensure git is installed and in PATH)",
            worktree_path.display()
        )
    })?;

    if !output.status.success() {
        bail!(
            "git status failed in {}: {}",
            worktree_path.display(),
            String::from_utf8_lossy(&output.stderr).trim()
        );
    }

    Ok(!output.stdout.is_empty())
}

/// Drops git worktree registrations whose directories no longer exist.
///
/// If a worktree directory was deleted out-of-band (e.g. `rm -rf`, or a
/// worktree-remove fallback path ran after the directory was already gone),
/// git still lists the worktree and `git branch -D` fails with "branch ... is
/// checked out at <missing path>" -- leaking the branch forever.
/// `git worktree prune` drops those stale registrations.
/// Best-effort: failures are reported on stderr and the (still-attempted)
/// branch deletion is left to warn on its own if it fails.
pub fn prune_stale_worktree_registrations(repo_dir: &Path) {
    let mut emit = |line: String| {
        tracing::warn!(component = "git", error = %line, action = "degraded", "{line}");
    };
    prune_stale_worktree_registrations_to(repo_dir, &mut emit)
}

/// Collected variant of [`prune_stale_worktree_registrations`]: warning lines
/// are routed through `emit(line)` instead of being printed directly, so the
/// run/execute split can record them (same pattern as gc's `*_to` variants).
pub fn prune_stale_worktree_registrations_to(repo_dir: &Path, emit: &mut dyn FnMut(String)) {
    let mut c = match hardened_git(repo_dir) {
        Ok(c) => c,
        Err(e) => {
            emit(format!(
                "Warning: failed to build git worktree prune in {}: {}",
                repo_dir.display(),
                e
            ));
            return;
        }
    };
    c.args(["worktree", "prune"]);
    match crate::core::reaper::output_tracked(&mut c) {
        Err(e) => emit(format!(
            "Warning: failed to run git worktree prune in {}: {}",
            repo_dir.display(),
            e
        )),
        Ok(out) if !out.status.success() => emit(format!(
            "Warning: git worktree prune in {} failed: {}",
            repo_dir.display(),
            String::from_utf8_lossy(&out.stderr).trim()
        )),
        Ok(_) => {}
    }
}

/// Builds the `git diff`/`git status`/`git ls-files`/`git add`/`git commit`
/// pathspec list for a selection: every `only` entry becomes a git
/// `:(literal)` pathspec -- a relative path taken VERBATIM (no pathspec magic
/// or globs, no leading-`/` root-anchoring), so a file literally named
/// `:foo` remains reachable; every `exclude` entry becomes a
/// `:(exclude,glob)` pattern (globs are the documented exclude behaviour).
///
/// ONE list feeds status, ls-files, diff, add and commit, so the five
/// commands can never disagree about what the selection covers.
pub fn build_diff_pathspecs(only: &[String], exclude: &[String]) -> Result<Vec<String>> {
    let mut specs: Vec<String> = Vec::with_capacity(only.len() + exclude.len());
    for entry in only {
        // An empty/blank value would become a bare `:(literal)` pathspec,
        // which matches the ENTIRE worktree, so `commit --only ""` (reachable
        // via the API, where the body is not forced non-empty the way the CLI
        // is) would commit everything. Refuse it, as discard refuses blank
        // paths.
        if entry.trim().is_empty() {
            return Err(crate::core::error::AgentRunError::invalid(
                "invalid_pathspec",
                "Refusing --only value: empty path in --only",
            )
            .into());
        }
        // `--only` values are LITERAL paths, not pathspecs: a leading `/`
        // would root-anchor (and thus select nothing) and a leading `:` is
        // git pathspec magic, so both are client errors, not selections.
        if entry.starts_with('/') {
            return Err(crate::core::error::AgentRunError::invalid(
                "invalid_pathspec",
                format!(
                    "Refusing --only value '{}': paths are relative to the worktree root",
                    entry
                ),
            )
            .into());
        }
        if entry.starts_with(":(literal,") {
            // A comma after `:(literal` does not close the magic group --
            // git would read `:(literal,top)` as combined magic. Extra
            // pathspec magic has no place in a --only value, so refuse the
            // variant with its own message instead of the generic
            // leading-colon one.
            return Err(crate::core::error::AgentRunError::invalid(
                "invalid_pathspec",
                format!(
                    "Refusing --only value '{}': a comma after ':(literal' extends the magic group (e.g. ':(literal,top)') and --only values carry no pathspec magic; --only values are literal relative paths, so use a plain path or ':(literal)X'",
                    entry
                ),
            )
            .into());
        }
        if entry.starts_with(":(literal)") {
            // The explicit escape hatch `:(literal)<path>`: kept verbatim,
            // with no second prefix (which would make `:(literal)` part of
            // the name). But the part after the prefix must be a real
            // worktree-relative path, re-validated like a bare --only entry:
            // nothing after the prefix is a bare `:(literal)` pathspec that
            // matches the ENTIRE worktree, a leading '/' would root-anchor,
            // a '..' component would escape the worktree, and further
            // pathspec magic is not allowed either.
            let rest = entry.strip_prefix(":(literal)").unwrap_or(entry);
            if rest.trim().is_empty() {
                return Err(crate::core::error::AgentRunError::invalid(
                    "invalid_pathspec",
                    format!(
                        "Refusing --only value '{}': nothing after the ':(literal)' prefix -- a bare ':(literal)' pathspec matches the entire worktree; put the path directly after the prefix, e.g. ':(literal)docs'",
                        entry
                    ),
                )
                .into());
            }
            if rest.starts_with('/') {
                return Err(crate::core::error::AgentRunError::invalid(
                    "invalid_pathspec",
                    format!(
                        "Refusing --only value '{}': paths are relative to the worktree root",
                        entry
                    ),
                )
                .into());
            }
            if rest.split('/').any(|component| component == "..") {
                return Err(crate::core::error::AgentRunError::invalid(
                    "invalid_pathspec",
                    format!(
                        "Refusing --only value '{}': the path after ':(literal)' must not contain a '..' component",
                        entry
                    ),
                )
                .into());
            }
            if rest.starts_with(":(") {
                return Err(crate::core::error::AgentRunError::invalid(
                    "invalid_pathspec",
                    format!(
                        "Refusing --only value '{}': further pathspec magic after the ':(literal)' prefix is not allowed",
                        entry
                    ),
                )
                .into());
            }
            specs.push(entry.clone());
        } else if entry.starts_with(':') {
            return Err(crate::core::error::AgentRunError::invalid(
                "invalid_pathspec",
                format!(
                    "Refusing --only value '{}': --only values are literal relative paths, not git pathspecs (a leading ':' is pathspec magic); to select a file whose name really starts with ':' use --only ':(literal){entry}'",
                    entry
                ),
            )
            .into());
        } else {
            // Plain relative path: force literal matching so glob characters
            // and any magic in the name are taken verbatim.
            specs.push(format!(":(literal){entry}"));
        }
    }
    for entry in exclude {
        // Same empty/blank guard as --only: a bare `:(exclude,glob)` pattern
        // must never be accepted from a blank API value (and the check keeps
        // the two flags symmetric).
        if entry.trim().is_empty() {
            return Err(crate::core::error::AgentRunError::invalid(
                "invalid_pathspec",
                "Refusing --exclude value: empty path in --exclude",
            )
            .into());
        }
        // Excludes stay GLOBS (the documented exclude behaviour), but a
        // leading `/` would root-anchor the pattern so it could never match
        // -- refuse it for the same reason as on --only.
        if entry.starts_with('/') {
            return Err(crate::core::error::AgentRunError::invalid(
                "invalid_pathspec",
                format!(
                    "Refusing --exclude value '{}': paths are relative to the worktree root",
                    entry
                ),
            )
            .into());
        }
        specs.push(format!(":(exclude,glob){entry}"));
    }
    Ok(specs)
}

/// Runs `git diff` inside the worktree directory.
///
/// In uncommitted mode (`base_ref` is `None`) the diff is taken against
/// `HEAD`, so the output covers everything that differs from HEAD: staged
/// changes, unstaged changes, and intent-to-add untracked files. Plain `git
/// diff` (worktree vs index) would silently omit anything already `git
/// add`ed, including staged deletions.
///
/// Untracked (new) files are marked intent-to-add (`git add -N`) first --
/// plain `git diff HEAD` never shows files that are not even in the index,
/// and `-N` makes new files appear as add-from-/dev/null hunks without
/// committing them. With no selection the historical `git add -N -A` (all
/// untracked files) is used; with a selection only the untracked files
/// still inside the selection are marked, so files outside `only`/`exclude`
/// are neither marked nor diffed. A failure here is returned as an error
/// (with stderr) instead of being silently ignored: ignoring it would
/// silently omit untracked files from the diff.
///
/// `only` and `exclude` are git pathspecs relative to the worktree root
/// (see [`build_diff_pathspecs`]); together they restrict the diff in both
/// uncommitted and base-ref modes.
pub fn run_diff(
    worktree_path: &Path,
    base_ref: Option<&str>,
    only: &[String],
    exclude: &[String],
    policy: Option<&Path>,
) -> Result<String> {
    // The same validated pathspec list drives the untracked scan below, the
    // diff itself, and (via the shared selection) status/add/commit, so the
    // "what is selected" answer is identical everywhere.
    let pathspecs = build_diff_pathspecs(only, exclude)?;
    let has_selection = !pathspecs.is_empty();

    let mut cmd = worktree_git_command(policy, worktree_path)?;
    cmd.arg("diff");
    let _temp_index: Option<TempIndex>;
    match base_ref {
        // Uncommitted mode: everything that differs from HEAD (staged +
        // unstaged + untracked). Intent-to-add (`git add -N`) runs strictly
        // against a temporary index so the worktree's real index is left
        // untouched and no lock is taken (even while `index.lock` exists).
        None => {
            let idx = TempIndex::new(worktree_path, policy, "diff")?;
            idx.seed_from_worktree_index(worktree_path, policy)?;
            if !has_selection {
                let ita = crate::core::reaper::output_tracked(&mut {
                    let mut c = worktree_git_command(policy, worktree_path)?;
                    c.args(["add", "-N", "-A"]);
                    for (k, v) in idx.env() {
                        c.env(k, v);
                    }
                    c
                })
                .with_context(|| {
                    format!(
                        "Failed to execute 'git add -N -A' in {} (ensure git is installed and in PATH)",
                        worktree_path.display()
                    )
                })?;
                if !ita.status.success() {
                    bail!(
                        "git add -N -A failed in {}: {}",
                        worktree_path.display(),
                        String::from_utf8_lossy(&ita.stderr).trim()
                    );
                }
            } else {
                // Mark ONLY the untracked files the selection actually sees:
                // the selection's worktree status is read in full (read-only,
                // it never touches the index) and only the `A` entries are
                // marked, each as `:(literal)` + its raw on-disk bytes
                // (a raw leading `:` in a name is pathspec magic to git, so
                // the literal prefix is required). Passing the selection's
                // pathspecs to `add -N` directly would make git exit 128
                // ("pathspec did not match any files") for a staged-only
                // deletion or a directory with no untracked files, aborting
                // the diff even though `git diff HEAD` handles both fine.
                // An empty list skips `add -N` entirely: nothing to mark.
                let marked: Vec<std::ffi::OsString> =
                    worktree_status(worktree_path, only, exclude, policy)?
                        .into_iter()
                        .filter(|e| e.status == "A")
                        .map(|e| {
                            let mut spec: Vec<u8> = b":(literal)".to_vec();
                            spec.extend_from_slice(e.path_bytes());
                            std::ffi::OsString::from_vec(spec)
                        })
                        .collect();
                if !marked.is_empty() {
                    let mut add_cmd = worktree_git_command(policy, worktree_path)?;
                    add_cmd.args(["add", "-N", "--"]);
                    for p in &marked {
                        add_cmd.arg(p);
                    }
                    for (k, v) in idx.env() {
                        add_cmd.env(k, v);
                    }
                    let ita = crate::core::reaper::output_tracked(&mut add_cmd).with_context(|| {
                        format!(
                            "Failed to execute 'git add -N -- <selection>' in {} (ensure git is installed and in PATH)",
                            worktree_path.display()
                        )
                    })?;
                    if !ita.status.success() {
                        bail!(
                            "git add -N (selected untracked files) failed in {}: {}",
                            worktree_path.display(),
                            String::from_utf8_lossy(&ita.stderr).trim()
                        );
                    }
                }
            }
            for (k, v) in idx.env() {
                cmd.env(k, v);
            }
            _temp_index = Some(idx);
            diff_hardened(&mut cmd, Some("HEAD"), &pathspecs);
        }
        Some(r) => {
            _temp_index = None;
            diff_hardened(&mut cmd, Some(r), &pathspecs);
        }
    }

    let output = crate::core::reaper::output_tracked(&mut cmd).with_context(|| {
        format!(
            "Failed to execute 'git diff' in {} (ensure git is installed and in PATH)",
            worktree_path.display()
        )
    })?;

    if !output.status.success() {
        let err = String::from_utf8_lossy(&output.stderr);
        bail!("git diff failed: {}", err.trim());
    }

    Ok(String::from_utf8_lossy(&output.stdout).to_string())
}

/// If uncommitted changes exist in the worktree, stages and commits them (as
/// a single `agent-run(<job_id>): <summary>` commit).
///
/// Returns `true` if a commit was made, `false` when the worktree was
/// already clean. Callers must not report a commit as made when this
/// returns `false` (e.g. when a concurrent process committed first).
pub fn commit_uncommitted_changes(
    worktree_path: &Path,
    job_id: &str,
    prompt_summary: &str,
    policy: Option<&Path>,
    identity: Option<&GitIdentity>,
) -> Result<bool> {
    let status = crate::core::reaper::output_tracked(&mut {
        let mut c = worktree_git_command(policy, worktree_path)?;
        c.args(["status", "--porcelain"]);
        c
    })
    .with_context(|| {
        format!(
            "Failed to execute 'git status' in {} (ensure git is installed and in PATH)",
            worktree_path.display()
        )
    })?;

    if !status.status.success() {
        bail!(
            "git status failed in {}: {}",
            worktree_path.display(),
            String::from_utf8_lossy(&status.stderr).trim()
        );
    }

    if status.stdout.is_empty() {
        return Ok(false);
    }

    // Stage all changes
    let add_out = crate::core::reaper::output_tracked(&mut {
        let mut c = worktree_git_command(policy, worktree_path)?;
        c.args(["add", "-A"]);
        c
    })
    .with_context(|| {
        format!(
            "Failed to execute 'git add -A' in {} (ensure git is installed and in PATH)",
            worktree_path.display()
        )
    })?;

    if !add_out.status.success() {
        bail!(
            "git add failed: {}",
            String::from_utf8_lossy(&add_out.stderr)
        );
    }

    // Commit
    let commit_msg = format!("agent-run({}): {}", job_id, prompt_summary);
    let commit_out = crate::core::reaper::output_tracked(&mut {
        let mut c = worktree_git_command(policy, worktree_path)?;
        if let Some(ident) = identity {
            apply_commit_identity(&mut c, ident);
        }
        c.args(["commit", "-m", &commit_msg]);
        c
    })
    .with_context(|| {
        format!(
            "Failed to execute 'git commit' in {} (ensure git is installed and in PATH)",
            worktree_path.display()
        )
    })?;

    if !commit_out.status.success() {
        // Between `git status` and `git commit` the worktree may have been
        // committed by another process (e.g. the agent itself): in that case
        // report that nothing was committed instead of erroring.
        if String::from_utf8_lossy(&commit_out.stdout).contains("nothing to commit") {
            return Ok(false);
        }
        bail!(
            "git commit failed: {}",
            String::from_utf8_lossy(&commit_out.stderr)
        );
    }

    Ok(true)
}

/// One changed entry of a worktree status, with the status letter collapsed
/// to the coarse classes users care about: `A` (new, i.e. untracked),
/// `M` (modified) and `D` (deleted).
#[derive(Debug, Clone)]
pub struct WorktreeFileStatus {
    /// `A` new, `M` modified or `D` deleted.
    pub status: &'static str,
    /// Worktree file size in bytes (0 for deleted files).
    pub size: u64,
    /// Path relative to the worktree root (forward slashes, no `./`).
    /// Lossy UTF-8 when the on-disk name is not valid UTF-8.
    pub path: String,
    /// The path's raw on-disk bytes, used for git round-trips (a `-z`
    /// porcelain path is raw bytes; re-encoding the lossy display form could
    /// differ from the actual name for non-UTF8 names).
    path_raw: Vec<u8>,
}

impl PartialEq for WorktreeFileStatus {
    fn eq(&self, other: &Self) -> bool {
        self.status == other.status && self.size == other.size && self.path_raw == other.path_raw
    }
}

impl Eq for WorktreeFileStatus {}

impl WorktreeFileStatus {
    /// The raw on-disk path bytes (see `path_raw`).
    pub fn path_bytes(&self) -> &[u8] {
        &self.path_raw
    }

    /// Builds an entry from the raw on-disk path bytes; the display path is
    /// the lossy UTF-8 form, so a non-UTF8 name still gets a usable entry.
    pub fn from_raw_path(status: &'static str, path_raw: &[u8]) -> Self {
        Self {
            status,
            size: 0,
            path: String::from_utf8_lossy(path_raw).into_owned(),
            path_raw: path_raw.to_vec(),
        }
    }
}

/// Lists the worktree's changed files: staged changes, unstaged changes and
/// untracked files (individually, never as a collapsed directory), restricted
/// by the same pathspec list [`build_diff_pathspecs`] feeds diff/add/commit,
/// so status and every other selection-bearing command agree.
///
/// Uses `git status --porcelain=v1 -z --untracked-files=all`, so it never
/// modifies the index (nothing is marked intent-to-add or otherwise staged).
/// Non-UTF8 on-disk names are kept (lossy display path, raw bytes for git):
/// a changed file is never silently dropped from the listing.
pub fn worktree_status(
    worktree_path: &Path,
    only: &[String],
    exclude: &[String],
    policy: Option<&Path>,
) -> Result<Vec<WorktreeFileStatus>> {
    let pathspecs = build_diff_pathspecs(only, exclude)?;

    let mut cmd = worktree_git_command(policy, worktree_path)?;
    cmd.args(["status", "--porcelain=v1", "-z", "--untracked-files=all"]);
    if !pathspecs.is_empty() {
        cmd.arg("--").args(&pathspecs);
    }
    let out = crate::core::reaper::output_tracked(&mut cmd).with_context(|| {
        format!(
            "Failed to execute 'git status' in {} (ensure git is installed and in PATH)",
            worktree_path.display()
        )
    })?;
    if !out.status.success() {
        bail!(
            "git status failed in {}: {}",
            worktree_path.display(),
            String::from_utf8_lossy(&out.stderr).trim()
        );
    }

    let mut entries = parse_porcelain_z(&out.stdout);
    // Porcelain can in principle surface the same path in more than one record
    // (a staged plus an unstaged change, or a rename name that collides with
    // another entry). The status list must name each path exactly once, so
    // drop later duplicates, keeping the first (staged) occurrence.
    //
    // Duplicates are compared on the RAW on-disk bytes, never on the lossy
    // display path: two different non-UTF8 names may share a lossy form, and
    // the bytes are anyway what the downstream git calls (ls-files/add/commit)
    // must receive.
    {
        let mut seen: std::collections::HashSet<Vec<u8>> = std::collections::HashSet::new();
        entries.retain(|e| seen.insert(e.path_raw.clone()));
    }
    for e in &mut entries {
        // The size comes from the raw bytes via OsStr::from_bytes: the lossy
        // display path may not be the file's actual (non-UTF8) name.
        e.size =
            std::fs::metadata(worktree_path.join(PathBuf::from(OsStr::from_bytes(&e.path_raw))))
                .map(|m| m.len())
                .unwrap_or(0);
    }
    Ok(entries)
}

/// The committed-delta variant of [`worktree_status`]: the changed files
/// relative to a fixed base commit (NOT `HEAD`), so both the changes the
/// agent already committed and the uncommitted ones show up. This is what a
/// `--base` view (patch and `--stat`) reports "against the base".
///
/// The list is **every path that differs between the worktree and the base
/// commit**, the union of two read-only commands that share one validated
/// pathspec list (so `--only`/`--exclude` mean the same thing here as in
/// every other selection-bearing command):
///
/// - `git diff --name-status -z --find-renames <base> -- <specs>`: the TRACKED
///   delta, comparing the worktree against the base commit, so it covers both
///   changes already committed past the base AND staged/unstaged worktree
///   changes. Regular records are one `<letter>\0<path>\0` pair (`A`/`M`/`D`).
///   A rename/copy record is `<R|C><similarity>\0<old path>\0<new path>\0`;
///   the NEW path is reported as an addition (`A`) and the OLD path as a
///   deletion (`D`), exactly how `worktree_status` surfaces a rename in the
///   plain `HEAD` view (so both views use the same `A`/`M`/`D` classes and a
///   rename yields the new file + the deleted source).
///   `git diff` never lists worktree paths that are missing from the index, so
///   UNTRACKED (never-added) files are NOT covered here and are added by the
///   next command (no intent-to-add marking: a `--stat` view must not mutate
///   the index).
/// - `git ls-files --others --exclude-standard -z -- <specs>`: the UNTRACKED
///   files only (raw path bytes, NUL-separated), each reported as an addition
///   (`A`). Ignored files are excluded, matching the untracked set the rest of
///   the selection sees.
///
/// Entries are deduplicated on the raw on-disk path bytes, keeping the STRONGER
/// status when the same path appears more than once (`D` over `M` over `A`),
/// and sizes are filled from the worktree exactly like [`worktree_status`]
/// (the on-disk size, or 0 for a deleted path).
///
/// One exception to the `D`-wins rule: a path that `git diff <base>` lists as
/// deleted but that STILL holds a file in the worktree (a file recreated
/// untracked after being dropped from the index, or a case-only rename) is a
/// changed file, not a deletion. It is reported once as `M` with its real
/// on-disk size instead of `D`.
///
/// `git status` is deliberately NOT used here: it compares against `HEAD`, so
/// it would miss committed-past-base changes and could not split a rename the
/// way the base diff does. The two commands above are the authoritative
/// "differs from `<base>`" source.
pub fn worktree_status_vs_base(
    worktree_path: &Path,
    base_ref: &str,
    only: &[String],
    exclude: &[String],
    policy: Option<&Path>,
) -> Result<Vec<WorktreeFileStatus>> {
    let pathspecs = build_diff_pathspecs(only, exclude)?;

    let mut cmd = worktree_git_command(policy, worktree_path)?;
    cmd.args(["diff", "--name-status", "-z", "--find-renames"]);
    // The ref, the `--no-ext-diff --no-textconv` flags, and the pathspec
    // separator are added by `diff_hardened` in the safe order (flags before
    // `--`).
    diff_hardened(&mut cmd, Some(base_ref), &pathspecs);
    let out = crate::core::reaper::output_tracked(&mut cmd).with_context(|| {
        format!(
            "Failed to execute 'git diff' in {} (ensure git is installed and in PATH)",
            worktree_path.display()
        )
    })?;
    if !out.status.success() {
        bail!(
            "git diff failed in {}: {}",
            worktree_path.display(),
            String::from_utf8_lossy(&out.stderr).trim()
        );
    }

    // `--name-status -z` fields are NUL-separated: a regular record is a
    // status code followed by its path, while a rename/copy record is a code
    // `<R|C><digits>` followed by TWO paths (the old name first, then the new
    // one), so field lengths alone tell the two shapes apart. The new path is
    // kept as an addition and the old one as a deletion, matching how
    // `worktree_status` reports a rename in the plain `HEAD` view.
    let mut entries: Vec<WorktreeFileStatus> = Vec::new();
    let fields: Vec<&[u8]> = out
        .stdout
        .split(|b| *b == 0)
        .filter(|f| !f.is_empty())
        .collect();
    let mut i = 0;
    while i < fields.len() {
        let code = fields[i];
        let first = code.first().unwrap_or(&b' ');
        // A two-path record starts with R or C; every other code (A/M/D/T/...)
        // or the `?` a worktree-only path can show on its own is single-path.
        if matches!(first, b'R' | b'C') {
            if i + 2 < fields.len() {
                i += 1;
                let old_path = unprefix_slash_dot(fields[i]);
                i += 1;
                let new_path = unprefix_slash_dot(fields[i]);
                i += 1;
                if !new_path.is_empty() {
                    entries.push(WorktreeFileStatus::from_raw_path("A", new_path));
                }
                if !old_path.is_empty() {
                    entries.push(WorktreeFileStatus::from_raw_path("D", old_path));
                }
            } else {
                i += 1;
            }
        } else {
            if i + 1 < fields.len() {
                i += 1;
                let path = unprefix_slash_dot(fields[i]);
                if !path.is_empty() {
                    let letter = match first {
                        b'A' | b'?' => "A",
                        b'D' => "D",
                        _ => "M", // any other tracked change (M, T, typechange, ...)
                    };
                    entries.push(WorktreeFileStatus::from_raw_path(letter, path));
                }
                i += 1;
            } else {
                i += 1;
            }
        }
    }

    // Untracked files: the diff above never lists them (they are not in the
    // index), so they come from a worktree listing of the SAME selection.
    let mut untracked_cmd = worktree_git_command(policy, worktree_path)?;
    untracked_cmd.args(["ls-files", "--others", "--exclude-standard", "-z"]);
    if !pathspecs.is_empty() {
        untracked_cmd.arg("--").args(&pathspecs);
    }
    let untracked_out =
        crate::core::reaper::output_tracked(&mut untracked_cmd).with_context(|| {
            format!(
                "Failed to execute 'git ls-files' in {} (ensure git is installed and in PATH)",
                worktree_path.display()
            )
        })?;
    if !untracked_out.status.success() {
        bail!(
            "git ls-files failed in {}: {}",
            worktree_path.display(),
            String::from_utf8_lossy(&untracked_out.stderr).trim()
        );
    }
    for field in untracked_out.stdout.split(|b| *b == 0) {
        if field.is_empty() {
            continue;
        }
        let path = unprefix_slash_dot(field);
        entries.push(WorktreeFileStatus::from_raw_path("A", path));
    }

    // One entry per path: when the same path shows up twice (e.g. inside one
    // diff scan and in the untracked listing, or duplicated by rename
    // detection) keep the STRONGER status, D over M over A.
    {
        // Deletion is the strongest signal, then modification, then addition.
        let rank = |s: &str| match s {
            "D" => 3,
            "M" => 2,
            _ => 1, // "A"
        };
        let mut by_path: std::collections::BTreeMap<Vec<u8>, WorktreeFileStatus> =
            std::collections::BTreeMap::new();
        for e in entries {
            // Two-phase borrow, so each arm borrows `by_path` separately:
            // a path seen before keeps the stronger status, a new path is
            // inserted.
            let present = by_path.contains_key(&e.path_raw);
            if present {
                if let Some(kept) = by_path.get_mut(&e.path_raw) {
                    if rank(e.status) > rank(kept.status) {
                        kept.status = e.status;
                    }
                }
            } else {
                by_path.insert(e.path_raw.clone(), e);
            }
        }
        entries = by_path.into_values().collect();
    }
    for e in &mut entries {
        let full = worktree_path.join(PathBuf::from(OsStr::from_bytes(&e.path_raw)));
        match std::fs::metadata(&full) {
            Ok(m) => {
                e.size = m.len();
                // A deletion in `git diff <base>` for a path that STILL holds
                // a file in the worktree (an untracked recreation after the
                // index drop, or a case-only rename) is a modification, not a
                // deletion: report it once as M with the real worktree size.
                if e.status == "D" {
                    e.status = "M";
                }
            }
            // A genuine deletion: the file is gone, so the size is 0 and the
            // status stays D.
            Err(_) => e.size = 0,
        }
    }
    Ok(entries)
}

/// Parses raw `git status --porcelain=v1 -z` stdout into worktree change
/// entries (sizes are filled in by the caller, which knows the worktree).
///
/// Record layout is `<XY> <path>`; a renamed/copied entry appends a second
/// path after the null (destination first, then the source that no longer
/// exists). Paths are kept raw by `-z`, so the fields are split on NUL
/// bytes and the `XY ` prefix -- no quoting to decode.
fn parse_porcelain_z(raw: &[u8]) -> Vec<WorktreeFileStatus> {
    let fields: Vec<&[u8]> = raw.split(|b| *b == 0).collect();
    let mut entries: Vec<WorktreeFileStatus> = Vec::new();
    let mut i = 0;
    while i < fields.len() {
        let record = fields[i];
        i += 1;
        let Some((xy, path_raw)) = split_porcelain_field(record) else {
            // Defensive: malformed (short) records carry no usable data.
            continue;
        };
        match xy.chars().next() {
            Some('R') | Some('C') => {
                // A `-z` rename/copy record lists the DESTINATION first (it is
                // the file that exists in the worktree), then the source name
                // as a BARE path -- no `XY ` prefix, because the source no
                // longer exists. Destination = new file, source = deletion.
                let path_raw = unprefix_slash_dot(path_raw);
                entries.push(WorktreeFileStatus::from_raw_path("A", path_raw));
                if i < fields.len() {
                    let old_bare = fields[i];
                    i += 1;
                    if !old_bare.is_empty() {
                        let old_bare = unprefix_slash_dot(old_bare);
                        entries.push(WorktreeFileStatus::from_raw_path("D", old_bare));
                    }
                }
            }
            _ => {
                let path_raw = unprefix_slash_dot(path_raw);
                entries.push(WorktreeFileStatus::from_raw_path(
                    porcelain_status_letter(xy),
                    path_raw,
                ));
            }
        }
    }
    entries
}

/// Splits one NUL-terminated `--porcelain=v1 -z` field into its two-byte
/// status code and the path. The `-z` form leaves paths raw (NOT C-styled
/// quoted), so no decoding is needed -- only the `XY ` prefix is stripped.
///
/// The path is returned as RAW BYTES: `-z` output keeps on-disk names as
/// bytes, and a non-UTF8 name is a perfectly changed file that must not be
/// dropped from the listing (it is surfaced with a lossy display path).
fn split_porcelain_field(raw: &[u8]) -> Option<(&str, &[u8])> {
    if raw.len() < 3 {
        return None;
    }
    let (xy, rest) = raw.split_at(2);
    let (space, path) = rest.split_first()?;
    if *space != b' ' {
        return None;
    }
    let xy = std::str::from_utf8(xy).ok()?;
    Some((xy, path))
}

/// Strips a leading `./` from raw `-z` path bytes (porcelain normally does
/// not add one, and a bare source-name field of a rename record carries no
/// `XY ` prefix -- it is kept for the rename branch's byte handling).
fn unprefix_slash_dot(raw: &[u8]) -> &[u8] {
    raw.strip_prefix(b"./").unwrap_or(raw)
}

/// Maps a porcelain XY code to a coarse status letter.
///
/// `D` deleted: the index or the worktree no longer holds the file. `A` new:
/// untracked (`??`), staged as an addition (`A` in the index), or marked
/// intent-to-add in the worktree (` A` -- the file exists but the index holds
/// only an `A` placeholder, as `run_diff` leaves it after `git add -N`), and
/// a rename destination also reads as new. A worktree 'A' is therefore "A"
/// too, so a file `run_diff` just intent-to-add marks is still reported as a
/// new file rather than a modification. Everything else (staged or unstaged
/// modifications) is `M`.
fn porcelain_status_letter(xy: &str) -> &'static str {
    let mut chars = xy.chars();
    let index = chars.next().unwrap_or(' ');
    let worktree = chars.next().unwrap_or(' ');
    if index == 'D' || worktree == 'D' {
        "D"
    } else if index == 'A' || index == '?' || worktree == 'A' {
        "A"
    } else {
        "M"
    }
}

/// Stages and commits ONLY the changes that still fall inside the given
/// selection; every other change -- including untracked files -- is left
/// uncommitted.
///
/// `only` and `exclude` are git pathspecs relative to the worktree root
/// (see [`build_diff_pathspecs`]). With no selection, historical behaviour
/// is preserved exactly (all changes are committed). Returns `true` if a
/// commit was made, `false` when there was nothing to commit in a clean
/// worktree (no-selection path), and an error when a SELECTION matched no
/// changes at all.
pub fn commit_selected(
    worktree_path: &Path,
    job_id: &str,
    message: &str,
    only: &[String],
    exclude: &[String],
    policy: Option<&Path>,
    identity: Option<&GitIdentity>,
) -> Result<bool> {
    if only.is_empty() && exclude.is_empty() {
        return commit_uncommitted_changes(worktree_path, job_id, message, policy, identity);
    }

    let entries = worktree_status(worktree_path, only, exclude, policy)?;
    if entries.is_empty() {
        return Err(crate::core::error::AgentRunError::invalid(
            "selection_matched_nothing",
            format!(
                "Nothing to commit: the selection matched no changes in {} (check the --only/--exclude paths against `kubeadp-cli job diff {job_id} --stat`)",
                worktree_path.display()
            ),
        )
        .into());
    }

    // Paths are handed to git as RAW BYTES (status came from `-z`, whose names
    // are raw on-disk bytes): the lossy display form must not be re-encoded,
    // since a non-UTF8 name would no longer round-trip to the real file.
    // Each per-entry pathspec is `:(literal)`-prefixed so a name that happens
    // to contain glob bytes or a leading `:` is matched verbatim, exactly like
    // the user's selection was.
    let raw_paths: Vec<Vec<u8>> = entries.iter().map(|e| e.path_bytes().to_vec()).collect();
    let literal: Vec<Vec<u8>> = raw_paths
        .iter()
        .map(|b| {
            let mut s = b":(literal)".to_vec();
            s.extend_from_slice(b);
            s
        })
        .collect();
    let literal_os: Vec<std::ffi::OsString> = literal
        .iter()
        .map(|b| std::ffi::OsString::from_vec(b.clone()))
        .collect();
    // The SAME `:(literal)`-prefixed pathspec list is what git ls-files, git
    // add and git commit below receive, so all selection-bearing calls see
    // exactly the paths the user selected -- never bare names (which git
    // would read as pathspec magic) and never the lossy display form.

    // Stage exactly the paths that carry a selected change. `git add -A --
    // <paths>` records the current state of those paths only -- including
    // untracked additions and file deletions -- and leaves every other path
    // untouched. A path whose deletion is ALREADY in the index is gone from
    // both the index and the worktree: `git add -A -- <path>` on it fails with
    // "pathspec did not match any files", so it takes no staging at all.
    // Detect those via one `git ls-files -z` batch (lists only index entries,
    // NUL-separated RAW bytes, and returns success even when a pathspec matches
    // nothing), so the comparison is byte-exact for every name.
    let ls_out = crate::core::reaper::output_tracked(&mut {
        let mut c = worktree_git_command(policy, worktree_path)?;
        c.args(["ls-files", "-z", "--"]).args(&literal_os);
        c
    })
    .with_context(|| {
        format!(
            "Failed to execute 'git ls-files' in {} (ensure git is installed and in PATH)",
            worktree_path.display()
        )
    })?;
    let index_paths: std::collections::HashSet<Vec<u8>> = ls_out
        .stdout
        .split(|b| *b == 0)
        .filter(|l| !l.is_empty())
        .map(|l| l.to_vec())
        .collect();

    let to_stage: Vec<&Vec<u8>> = raw_paths
        .iter()
        .filter(|p| {
            index_paths.contains(p.as_slice())
                || worktree_path
                    .join(PathBuf::from(OsStr::from_bytes(p)))
                    .exists()
        })
        .collect();

    if !to_stage.is_empty() {
        let stage_os: Vec<std::ffi::OsString> = to_stage
            .iter()
            .map(|p| {
                let mut s = b":(literal)".to_vec();
                s.extend_from_slice(p);
                std::ffi::OsString::from_vec(s)
            })
            .collect();
        let mut add = worktree_git_command(policy, worktree_path)?;
        add.args(["add", "-A", "--"]).args(&stage_os);
        let add_out = crate::core::reaper::output_tracked(&mut add).with_context(|| {
            format!(
                "Failed to execute 'git add -A -- <selected paths>' in {} (ensure git is installed and in PATH)",
                worktree_path.display()
            )
        })?;
        if !add_out.status.success() {
            bail!(
                "git add (selected paths) failed in {}: {}",
                worktree_path.display(),
                String::from_utf8_lossy(&add_out.stderr).trim()
            );
        }
    }

    let commit_msg = format!("agent-run({}): {}", job_id, message);
    let commit_out = crate::core::reaper::output_tracked(&mut {
        let mut c = worktree_git_command(policy, worktree_path)?;
        if let Some(ident) = identity {
            apply_commit_identity(&mut c, ident);
        }
        c.args(["commit", "-m", &commit_msg, "--"])
            .args(&literal_os);
        c
    })
    .with_context(|| {
        format!(
            "Failed to execute 'git commit' in {} (ensure git is installed and in PATH)",
            worktree_path.display()
        )
    })?;

    if !commit_out.status.success() {
        // Between the status check and the commit the selected changes may
        // have been committed by another process (e.g. the agent itself):
        // report that nothing was committed instead of erroring.
        if String::from_utf8_lossy(&commit_out.stdout).contains("nothing to commit") {
            return Ok(false);
        }
        bail!(
            "git commit failed: {}",
            String::from_utf8_lossy(&commit_out.stderr).trim()
        );
    }

    Ok(true)
}

/// Test support shared by the unit tests of several modules.
#[cfg(test)]
pub(crate) mod test_support {
    use std::path::{Path, PathBuf};

    /// The agent binary the `cargo test` build placed in the target directory
    /// (next to the harness's `deps` directory): the sandbox launcher the
    /// sandbox-dependent tests point `KUBEADP_SANDBOX_LAUNCHER` at. In a test
    /// harness `current_exe` is the test binary, which does not implement the
    /// `sandbox-exec` subcommand, so the override is required for any test
    /// that runs git through the job sandbox.
    pub fn agent_binary_for_tests() -> PathBuf {
        let exe = std::env::current_exe().expect("current_exe");
        let p = exe
            .parent()
            .and_then(|deps| deps.parent())
            .map(|target_debug| target_debug.join("kubeadp-agent"))
            .expect("target/debug dir");
        assert!(
            p.is_file(),
            "the built agent binary must be at {p:?} (cargo test builds it)"
        );
        p
    }

    /// Serializes the tests that touch the process-global
    /// `KUBEADP_SANDBOX_LAUNCHER` variable: they set (and some also remove)
    /// it, so an unsandboxed or re-launched git call could hit another
    /// test's window while tests run on parallel threads. Hold the guard
    /// for the whole test body.
    pub fn launcher_guard() -> std::sync::MutexGuard<'static, ()> {
        static LOCK: std::sync::Mutex<()> = std::sync::Mutex::new(());
        LOCK.lock().unwrap_or_else(|poisoned| poisoned.into_inner())
    }

    /// Points the sandbox launcher at the built agent binary. Call while
    /// holding [`launcher_guard`] for the whole test body: any git command
    /// in a run-writable place (a job worktree) then runs in the sandbox
    /// instead of at harness privilege.
    pub fn point_launcher_at_agent_binary_for_tests() {
        std::env::set_var("KUBEADP_SANDBOX_LAUNCHER", agent_binary_for_tests());
    }

    /// Writes the sandbox policy file of a fixture job so the sandboxed git
    /// paths (tracked checks, dirty checks, fork reads) can run at all:
    /// they refuse when the job's policy file is gone, and the sandbox
    /// preserves only granted paths under /tmp, so the policy grants rw to
    /// the worktree and -- when it is a linked worktree -- to the
    /// repository hosting its git admin dir. Returns the policy path.
    pub fn write_job_policy_file_for_tests(
        state_root: &Path,
        job_id: &str,
        worktree: &Path,
        repo: Option<&Path>,
    ) -> PathBuf {
        let mut policy =
            crate::sandbox::SandboxPolicy::for_job(job_id, worktree, None, None, Some(Vec::new()));
        if let Some(r) = repo {
            policy.rw.push(r.to_path_buf());
        }
        let log_dir = crate::core::job::JobMetadata::log_dir(state_root);
        std::fs::create_dir_all(&log_dir).expect("create the fixture log directory");
        let path = super::job_policy_path(state_root, job_id);
        crate::sandbox::SandboxPolicy::write_policy_file(&policy, &path)
            .expect("write the fixture policy file");
        path
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use tempfile::tempdir;

    fn init_test_git_repo(path: &Path) {
        let run_cmd = |args: &[&str]| {
            let status = Command::new("git")
                .current_dir(path)
                .args(args)
                .status()
                .expect("execute git command");
            assert!(status.success());
        };
        run_cmd(&["init", "-b", "main"]);
        run_cmd(&["config", "user.name", "Test"]);
        run_cmd(&["config", "user.email", "test@test.com"]);
        std::fs::write(path.join("file.txt"), "hello").unwrap();
        run_cmd(&["add", "file.txt"]);
        run_cmd(&["commit", "-m", "initial commit"]);
    }

    /// `.git` and the admin entry of a worktree are written by its run: what
    /// they name counts only when it is the worktree's own entry in the
    /// repository of its project.
    #[test]
    fn own_worktree_entry_believes_no_planted_pointer() {
        let tmp = tempfile::tempdir().unwrap();
        let root = tmp.path().canonicalize().unwrap();
        let entry_of = |project: &str, job: &str| {
            let entry = root.join(format!("repos/{project}.git/worktrees/{job}"));
            let worktree = root.join(format!("jobs/{project}/{job}"));
            std::fs::create_dir_all(&entry).unwrap();
            std::fs::create_dir_all(&worktree).unwrap();
            let back = worktree.join(".git");
            std::fs::write(entry.join("gitdir"), format!("{}\n", back.display())).unwrap();
            std::fs::write(&back, format!("gitdir: {}\n", entry.display())).unwrap();
            (worktree, entry)
        };
        let (worktree, entry) = entry_of("proj", "j1");
        let (_, sibling) = entry_of("proj", "j2");
        let (_, foreign) = entry_of("other", "j1");
        let repo = root.join("repos/proj.git");
        assert_eq!(
            own_worktree_entry(&repo, &worktree),
            Some((repo.clone(), entry.clone()))
        );

        // A secret directory, a repository the run built itself, an entry of
        // another job and one of another project.
        let secret = root.join("secret");
        std::fs::create_dir_all(&secret).unwrap();
        let built = worktree.join("evil/worktrees/j1");
        std::fs::create_dir_all(&built).unwrap();
        std::fs::write(
            built.join("gitdir"),
            worktree.join(".git").display().to_string(),
        )
        .unwrap();
        for target in [&secret, &built, &sibling, &foreign, &repo, &root] {
            std::fs::write(
                worktree.join(".git"),
                format!("gitdir: {}\n", target.display()),
            )
            .unwrap();
            assert_eq!(own_worktree_entry(&repo, &worktree), None, "{target:?}");
        }

        // A symbolic link or a directory in place of the file.
        std::fs::remove_file(worktree.join(".git")).unwrap();
        std::os::unix::fs::symlink(&secret, worktree.join(".git")).unwrap();
        assert_eq!(own_worktree_entry(&repo, &worktree), None);
    }

    /// Worktrees lie at `<jobs_root>/<project>/<job>`: the policy file of the
    /// job, not of its project, says that it is live.
    #[test]
    fn the_worktree_of_a_live_job_is_not_adoptable() {
        let tmp = tempfile::tempdir().unwrap();
        let config = crate::core::config::Config {
            workspace_root: tmp.path().to_path_buf(),
            jobs_dir_name: ".agent-jobs".to_string(),
            state_root: tmp.path().join("state"),
            ..Default::default()
        };
        let worktree = tmp.path().join(".agent-jobs/proj/j1");
        std::fs::create_dir_all(&worktree).unwrap();
        assert!(assert_worktree_adoptable_with_config(&config, &worktree).is_ok());
        let policy = job_policy_path(&config.state_root, "j1");
        std::fs::create_dir_all(policy.parent().unwrap()).unwrap();
        std::fs::write(&policy, "{}").unwrap();
        let err = assert_worktree_adoptable_with_config(&config, &worktree).unwrap_err();
        assert!(err.to_string().contains("the job j1 is live"), "{err}");
    }

    #[test]
    fn test_validate_project_repo_nonexistent() {
        let temp = tempdir().unwrap();
        let err = validate_project_repo(temp.path(), "missing").unwrap_err();
        assert!(err.to_string().contains("Project directory does not exist"));
    }

    #[test]
    fn test_validate_project_repo_not_a_git_repo() {
        let temp = tempdir().unwrap();
        let not_git = temp.path().join("notgit");
        std::fs::create_dir_all(&not_git).unwrap();
        let err = validate_project_repo(temp.path(), "notgit").unwrap_err();
        assert!(err.to_string().contains("is not a valid git repository"));
    }

    #[test]
    fn test_validate_project_repo_success() {
        let temp = tempdir().unwrap();
        let repo_dir = temp.path().join("myrepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);
        let res = validate_project_repo(temp.path(), "myrepo");
        assert!(res.is_ok());
    }

    /// A Project without repositories only exists below `projects/`.
    #[test]
    fn test_validate_project_repo_in_the_projects_directory() {
        let temp = tempdir().unwrap();
        let repo_dir = temp.path().join("projects").join("empty");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);
        assert_eq!(
            validate_project_repo(temp.path(), "empty").unwrap(),
            repo_dir
        );
    }

    #[test]
    fn test_create_worktree_destination_already_exists() {
        let temp = tempdir().unwrap();
        let repo_dir = temp.path().join("myrepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);

        let wt_path = temp.path().join("existing_wt");
        std::fs::create_dir_all(&wt_path).unwrap();

        let err = create_worktree(&repo_dir, &wt_path, "job/branch1", "main").unwrap_err();
        assert!(err
            .to_string()
            .contains("Worktree destination path already exists"));
    }

    #[test]
    fn test_create_worktree_nonexistent_base_ref() {
        let temp = tempdir().unwrap();
        let repo_dir = temp.path().join("myrepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);

        let wt_path = temp.path().join("new_wt");
        let err =
            create_worktree(&repo_dir, &wt_path, "job/branch2", "nonexistent-ref-xyz").unwrap_err();
        let msg = err.to_string();
        assert!(
            msg.contains("Git reference 'nonexistent-ref-xyz' does not exist"),
            "Error was: {}",
            msg
        );
    }

    #[test]
    fn test_validate_external_worktree_same_repo_ok() {
        let temp = tempdir().unwrap();
        let repo_dir = temp.path().join("myrepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);

        let wt = temp.path().join("ext_wt");
        create_worktree(&repo_dir, &wt, "feature/extern", "main").unwrap();

        let resolved = validate_external_worktree(&repo_dir, &wt).unwrap();
        assert_eq!(resolved, wt.canonicalize().unwrap());
    }

    #[test]
    fn test_validate_external_worktree_different_repo_rejected() {
        let temp = tempdir().unwrap();
        let repo_a = temp.path().join("repo_a");
        let repo_b = temp.path().join("repo_b");
        std::fs::create_dir_all(&repo_a).unwrap();
        std::fs::create_dir_all(&repo_b).unwrap();
        init_test_git_repo(&repo_a);
        init_test_git_repo(&repo_b);

        let err = validate_external_worktree(&repo_a, &repo_b).unwrap_err();
        assert!(
            err.to_string()
                .contains("does not belong to the same git repository"),
            "Error was: {}",
            err
        );
    }

    #[test]
    fn test_validate_external_worktree_nonexistent_path() {
        let temp = tempdir().unwrap();
        let repo_dir = temp.path().join("myrepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);

        let err = validate_external_worktree(&repo_dir, &temp.path().join("nope")).unwrap_err();
        assert!(
            err.to_string().contains("does not exist"),
            "Error was: {}",
            err
        );
        let typed = err
            .downcast_ref::<crate::core::error::AgentRunError>()
            .expect("nonexistent worktree must be typed AgentRunError");
        assert_eq!(typed.kind, crate::core::error::ErrorKind::NotFound);
        assert_eq!(typed.code, "worktree_not_found");
    }

    #[test]
    fn test_validate_external_worktree_different_repo_is_typed_400() {
        let temp = tempdir().unwrap();
        let repo_a = temp.path().join("repo_a");
        let repo_b = temp.path().join("repo_b");
        std::fs::create_dir_all(&repo_a).unwrap();
        std::fs::create_dir_all(&repo_b).unwrap();
        init_test_git_repo(&repo_a);
        init_test_git_repo(&repo_b);

        let err = validate_external_worktree_with_repos(&repo_a, None, &repo_b).unwrap_err();
        let typed = err
            .downcast_ref::<crate::core::error::AgentRunError>()
            .expect("foreign repo worktree must be typed AgentRunError");
        assert_eq!(typed.kind, crate::core::error::ErrorKind::Invalid);
        assert_eq!(typed.code, "worktree_wrong_repo");
    }

    #[test]
    fn test_validate_external_worktree_accepts_private_repo_worktree() {
        let temp = tempdir().unwrap();
        let project_dir = temp.path().join("project");
        let private_repo = temp.path().join(".agent-repos").join("project.git");
        let wt = temp.path().join(".agent-jobs").join("project").join("j1");
        std::fs::create_dir_all(&project_dir).unwrap();
        init_test_git_repo(&project_dir);

        std::fs::create_dir_all(private_repo.parent().unwrap()).unwrap();
        let clone_out = Command::new("git")
            .args([
                "clone",
                "--bare",
                &project_dir.to_string_lossy(),
                &private_repo.to_string_lossy(),
            ])
            .output()
            .unwrap();
        assert!(clone_out.status.success());

        create_worktree(&private_repo, &wt, "job/j1", "HEAD").unwrap();

        // Without private_repo it is rejected as a foreign repo.
        assert!(validate_external_worktree(&project_dir, &wt).is_err());
        // With private_repo it is accepted.
        let resolved =
            validate_external_worktree_with_repos(&project_dir, Some(&private_repo), &wt).unwrap();
        assert_eq!(resolved, wt.canonicalize().unwrap());
    }

    #[test]
    fn test_carry_over_worktree_changes_copies_dirty_and_untracked() {
        let temp = tempdir().unwrap();
        let repo_dir = temp.path().join("repo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);

        let src = temp.path().join("src_wt");
        let dst = temp.path().join("dst_wt");
        create_worktree(&repo_dir, &src, "src-branch", "HEAD").unwrap();
        create_worktree(&repo_dir, &dst, "dst-branch", "HEAD").unwrap();

        // Modify a tracked file (unstaged), stage another tracked file change, and add an untracked file.
        std::fs::write(src.join("README.md"), "modified tracked content\n").unwrap();
        std::fs::write(src.join("staged.txt"), "staged new file\n").unwrap();
        Command::new("git")
            .args(["-C", &src.to_string_lossy(), "add", "staged.txt"])
            .status()
            .unwrap();
        std::fs::create_dir_all(src.join("nested")).unwrap();
        std::fs::write(src.join("nested/untracked.txt"), "untracked data\n").unwrap();

        carry_over_worktree_changes(&src, &dst, None).unwrap();

        assert_eq!(
            std::fs::read_to_string(dst.join("README.md")).unwrap(),
            "modified tracked content\n"
        );
        assert_eq!(
            std::fs::read_to_string(dst.join("staged.txt")).unwrap(),
            "staged new file\n"
        );
        assert_eq!(
            std::fs::read_to_string(dst.join("nested/untracked.txt")).unwrap(),
            "untracked data\n"
        );
    }

    #[test]
    fn changes_are_reported_before_a_worktree_is_removed() {
        let temp = tempdir().unwrap();
        let repo_dir = temp.path().join("myrepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);

        let wt_path = temp.path().join("wt_changes");
        create_worktree(&repo_dir, &wt_path, "job/wt_changes", "main").unwrap();

        // Write an uncommitted modification in the worktree
        std::fs::write(wt_path.join("uncommitted.txt"), "dirty worktree").unwrap();

        assert!(is_worktree_dirty(&wt_path, None).unwrap());
        remove_worktree(&repo_dir, &wt_path).unwrap();
        assert!(!wt_path.exists());
    }

    #[test]
    fn test_worktree_dir_can_be_swept() {
        let temp = tempdir().unwrap();

        // Missing directory: nothing to protect.
        assert!(worktree_dir_can_be_swept(&temp.path().join("nope"), 20).is_ok());

        // Empty directory: safe.
        let empty = temp.path().join("empty");
        std::fs::create_dir_all(&empty).unwrap();
        assert!(worktree_dir_can_be_swept(&empty, 20).is_ok());

        // A .git file (linked-worktree pointer) or .git dir alone: safe.
        let only_dotgit = temp.path().join("only_dotgit");
        std::fs::create_dir_all(&only_dotgit).unwrap();
        std::fs::write(only_dotgit.join(".git"), "gitdir: /nowhere").unwrap();
        assert!(worktree_dir_can_be_swept(&only_dotgit, 20).is_ok());
        let only_dotgit_dir = temp.path().join("only_dotgit_dir");
        std::fs::create_dir_all(only_dotgit_dir.join(".git")).unwrap();
        assert!(worktree_dir_can_be_swept(&only_dotgit_dir, 20).is_ok());

        // Anything else: not safe, names reported (sorted, capped).
        let dirty = temp.path().join("dirty");
        std::fs::create_dir_all(&dirty).unwrap();
        std::fs::write(dirty.join(".git"), "gitdir: /nowhere").unwrap();
        std::fs::write(dirty.join("zeta.txt"), "x").unwrap();
        std::fs::write(dirty.join("alpha.txt"), "x").unwrap();
        let err = worktree_dir_can_be_swept(&dirty, 20).unwrap_err();
        assert_eq!(err, vec!["alpha.txt".to_string(), "zeta.txt".to_string()]);
        // The cap is honoured (and .git itself is never reported).
        let capped = worktree_dir_can_be_swept(&dirty, 1).unwrap_err();
        assert_eq!(capped, vec!["alpha.txt".to_string()]);
    }

    #[test]
    fn test_worktree_dir_can_be_swept_real_broken_worktree() {
        let temp = tempdir().unwrap();
        let repo_dir = temp.path().join("myrepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);

        let wt_path = temp.path().join("wt_sweep");
        create_worktree(&repo_dir, &wt_path, "job/wt_sweep", "main").unwrap();
        // Simulate the out-of-band breakage that makes `git worktree remove`
        // fail: drop the .git pointer and add an untracked file.
        std::fs::remove_file(wt_path.join(".git")).unwrap();
        std::fs::write(wt_path.join("out.dat"), "keep me").unwrap();

        let err = worktree_dir_can_be_swept(&wt_path, 20).unwrap_err();
        assert!(err.contains(&"out.dat".to_string()), "entries: {:?}", err);
        assert!(err.contains(&"file.txt".to_string()), "entries: {:?}", err);
    }

    #[test]
    fn test_count_unmerged_unpushed_with_and_without_base() {
        let temp = tempdir().unwrap();
        let repo_dir = temp.path().join("myrepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);

        // A branch at the same tip as main: no unpushed commits either way.
        let status = Command::new("git")
            .args(["-C", &repo_dir.to_string_lossy(), "branch", "job/cnt"])
            .status()
            .unwrap();
        assert!(status.success());

        // Base ref exists -> counted against it, result is zero.
        let n = count_unmerged_unpushed_commits(&repo_dir, "job/cnt", "main").unwrap();
        assert_eq!(n, 0);

        // Base ref missing (and no origin/main either) -> the check falls back
        // to remotes only, which finds nothing, so every commit is counted.
        let n = count_unmerged_unpushed_commits(&repo_dir, "job/cnt", "nope").unwrap();
        assert_eq!(n, 1);
    }

    #[test]
    fn test_delete_branch_success_and_missing() {
        let temp = tempdir().unwrap();
        let repo_dir = temp.path().join("myrepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);

        // Create a new branch
        let status = Command::new("git")
            .args([
                "-C",
                &repo_dir.to_string_lossy(),
                "branch",
                "test-to-delete",
            ])
            .status()
            .unwrap();
        assert!(status.success());

        // Deleting the branch should succeed
        assert!(delete_branch(&repo_dir, "test-to-delete").is_ok());

        // Deleting it again (now non-existent) should return Err
        let err = delete_branch(&repo_dir, "test-to-delete").unwrap_err();
        assert!(err.to_string().contains("git branch -D failed"));
    }

    #[test]
    fn test_is_lock_contention_error() {
        assert!(is_lock_contention_error(
            "fatal: Unable to create '/repo/.git/index.lock': File exists."
        ));
        assert!(is_lock_contention_error("error: cannot lock ref 'refs/heads/foo': Unable to create '/repo/.git/refs/heads/foo.lock'"));
        assert!(!is_lock_contention_error("fatal: invalid reference: main"));
        assert!(!is_lock_contention_error(
            "fatal: destination path already exists"
        ));
    }

    /// Resolves a git ref to its SHA inside `dir`.
    fn git_sha(dir: &Path, ref_name: &str) -> String {
        let out = Command::new("git")
            .args([
                "-C",
                &dir.to_string_lossy(),
                "rev-parse",
                &format!("{}^{{commit}}", ref_name),
            ])
            .output()
            .expect("rev-parse");
        assert!(
            out.status.success(),
            "rev-parse {} failed: {}",
            ref_name,
            String::from_utf8_lossy(&out.stderr)
        );
        String::from_utf8_lossy(&out.stdout).trim().to_string()
    }

    #[test]
    fn test_create_worktree_resolves_head_to_concrete_sha() {
        let temp = tempdir().unwrap();
        let repo_dir = temp.path().join("myrepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);

        let head_sha = git_sha(&repo_dir, "HEAD");

        let wt_path = temp.path().join("wt_head");
        let sha = create_worktree(&repo_dir, &wt_path, "job/head", "HEAD").unwrap();

        // The stored base ref must be the repo's actual current commit SHA,
        // not the literal "HEAD" (which, in the fresh worktree, points at the
        // same commit forever and compares against itself).
        assert_eq!(sha, head_sha);
        assert_ne!(sha, "HEAD");
        // The worktree's branch sits at that same commit.
        assert_eq!(git_sha(&wt_path, "HEAD"), head_sha);
    }

    #[test]
    fn test_create_worktree_falls_back_to_origin_remote_tracking_ref() {
        let temp = tempdir().unwrap();

        // Bare remote standing in for `origin`.
        let bare = temp.path().join("origin.git");
        let bare_status = Command::new("git")
            .args(["init", "--bare", &bare.to_string_lossy()])
            .status()
            .expect("git init --bare");
        assert!(bare_status.success());

        // Working checkout that pushes to it, then drops its local branch to
        // simulate a git-sync shallow clone: detached HEAD, no local `main`,
        // only `origin/main` as a remote-tracking ref.
        let repo_dir = temp.path().join("clone");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);
        let run = |args: &[&str]| {
            let status = Command::new("git")
                .current_dir(&repo_dir)
                .args(args)
                .status()
                .expect("execute git command");
            assert!(status.success());
        };
        run(&["remote", "add", "origin", &bare.to_string_lossy()]);
        run(&["push", "origin", "main"]);
        run(&["checkout", "--detach", "HEAD"]);
        run(&["branch", "-D", "main"]);

        // Sanity: the bare name must NOT resolve locally in this fixture.
        assert!(!git_ref_exists(&repo_dir, "main").unwrap());

        let wt_path = temp.path().join("wt_origin");
        let sha = create_worktree(&repo_dir, &wt_path, "job/from-origin", "main").unwrap();
        assert_eq!(sha, git_sha(&repo_dir, "origin/main"));
    }

    #[test]
    fn test_run_diff_includes_untracked_files() {
        let temp = tempdir().unwrap();
        let repo_dir = temp.path().join("myrepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);

        let wt_path = temp.path().join("wt_new");
        create_worktree(&repo_dir, &wt_path, "job/wt_new", "main").unwrap();

        // Untracked (new) file: plain `git diff` never shows this by design;
        // run_diff must make it appear via intent-to-add.
        std::fs::write(wt_path.join("brand-new.txt"), "brand new content\n").unwrap();

        let diff = run_diff(&wt_path, None, &[], &[], None).unwrap();
        assert!(
            diff.contains("brand-new.txt"),
            "diff must name the untracked file: {}",
            diff
        );
        assert!(
            diff.contains("brand new content"),
            "diff must include the untracked file's content: {}",
            diff
        );

        // Tracked-file modifications still show up alongside.
        std::fs::write(wt_path.join("file.txt"), "modified\n").unwrap();
        let diff2 = run_diff(&wt_path, None, &[], &[], None).unwrap();
        assert!(
            diff2.contains("file.txt"),
            "diff must name the modified tracked file: {}",
            diff2
        );
        assert!(
            diff2.contains("modified"),
            "diff must show the tracked modification: {}",
            diff2
        );
    }

    #[test]
    fn test_run_diff_leaves_index_untouched_and_ignores_index_lock() {
        let temp = tempdir().unwrap();
        let repo_dir = temp.path().join("myrepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);

        let wt_path = temp.path().join("wt_lock");
        create_worktree(&repo_dir, &wt_path, "job/wt_lock", "main").unwrap();

        // Prepare a tracked edit and an untracked file.
        std::fs::write(wt_path.join("file.txt"), "edited content\n").unwrap();
        std::fs::write(wt_path.join("new-untracked.txt"), "untracked content\n").unwrap();

        let index_path = worktree_index(&wt_path);
        let index_before = std::fs::read(&index_path).expect("worktree index must exist");

        // Simulate a concurrent git process holding index.lock.
        let lock_path = index_path.with_file_name("index.lock");
        std::fs::write(&lock_path, b"locked").unwrap();

        let diff =
            run_diff(&wt_path, None, &[], &[], None).expect("run_diff must ignore index.lock");
        assert!(
            diff.contains("file.txt") && diff.contains("edited content"),
            "diff must include tracked edit while index.lock exists: {diff}"
        );
        assert!(
            diff.contains("new-untracked.txt") && diff.contains("untracked content"),
            "diff must include untracked file while index.lock exists: {diff}"
        );

        let index_after = std::fs::read(&index_path).expect("worktree index must still exist");
        assert_eq!(
            index_before, index_after,
            "run_diff must leave the worktree index byte-for-byte untouched"
        );
        assert!(
            lock_path.exists(),
            "run_diff must leave the existing index.lock untouched"
        );
        let _ = std::fs::remove_file(&lock_path);

        // Also verify with explicit selection (only/exclude).
        let diff_sel = run_diff(
            &wt_path,
            None,
            &["new-untracked.txt".to_string()],
            &[],
            None,
        )
        .expect("selected run_diff must succeed without locking index");
        assert!(
            diff_sel.contains("new-untracked.txt") && diff_sel.contains("untracked content"),
            "selected diff must include untracked file: {diff_sel}"
        );
        assert_eq!(
            index_before,
            std::fs::read(&index_path).unwrap(),
            "selected run_diff must leave the worktree index byte-for-byte untouched"
        );
    }

    #[test]
    fn test_temp_index_refuses_symlink_index_and_symlink_dest() {
        use std::os::unix::fs::symlink;

        let temp = tempdir().unwrap();
        let outside_secret = temp.path().join("outside-secret");
        std::fs::write(&outside_secret, "TOP-SECRET-TOKEN").unwrap();
        let outside_target = temp.path().join("outside-target");
        std::fs::write(&outside_target, "ORIGINAL-CONTENT").unwrap();

        let repo_dir = temp.path().join("myrepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);
        let wt_path = temp.path().join("wt_sym");
        create_worktree(&repo_dir, &wt_path, "job/wt_sym", "main").unwrap();

        let index_path = worktree_index(&wt_path);

        // Case 1: temp index destination is a symlink to a file outside.
        // seed_from_worktree_index must refuse and leave the target untouched;
        // dropping TempIndex must only unlink the symlink itself.
        let planted_dst = index_path.with_file_name("planted-temp.idx");
        symlink(&outside_target, &planted_dst).unwrap();
        {
            let tmp_idx = TempIndex::with_path(planted_dst.clone());
            let err = tmp_idx
                .seed_from_worktree_index(&wt_path, None)
                .unwrap_err()
                .to_string();
            assert!(
                err.contains("refusing to overwrite"),
                "expected refusal on symlink dest, got: {err}"
            );
        }
        assert_eq!(
            std::fs::read_to_string(&outside_target).unwrap(),
            "ORIGINAL-CONTENT",
            "outside target must never be overwritten"
        );
        assert!(
            std::fs::symlink_metadata(&planted_dst).is_err(),
            "drop must unlink the symlink name itself"
        );

        // Case 2: worktree index itself is a symlink to a secret file outside.
        // seed_from_worktree_index must refuse and never copy the secret.
        std::fs::remove_file(&index_path).unwrap();
        symlink(&outside_secret, &index_path).unwrap();
        let dst_ok = index_path.with_file_name("should-not-exist.idx");
        {
            let tmp_idx = TempIndex::with_path(dst_ok.clone());
            let err = tmp_idx
                .seed_from_worktree_index(&wt_path, None)
                .unwrap_err()
                .to_string();
            assert!(
                err.contains("refusing to read symlink"),
                "expected refusal on symlink index, got: {err}"
            );
        }
        assert!(
            !dst_ok.exists(),
            "secret must never be copied into the temp index"
        );
        assert_eq!(
            std::fs::read_to_string(&outside_secret).unwrap(),
            "TOP-SECRET-TOKEN"
        );
    }

    #[test]
    fn test_run_diff_preserves_staged_gitignore_and_intent_to_add_cases() {
        let temp = tempdir().unwrap();
        let repo_dir = temp.path().join("myrepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);

        let wt_path = temp.path().join("wt_cases");
        create_worktree(&repo_dir, &wt_path, "job/wt_cases", "main").unwrap();

        let git_in_wt = |args: &[&str]| {
            let out = Command::new("git")
                .current_dir(&wt_path)
                .args(args)
                .output()
                .unwrap();
            assert!(
                out.status.success(),
                "git {:?} failed: {}",
                args,
                String::from_utf8_lossy(&out.stderr)
            );
        };

        // .gitignore + force-added ignored file (uncommitted)
        std::fs::write(wt_path.join(".gitignore"), "ignored.secret\n").unwrap();
        std::fs::write(wt_path.join("ignored.secret"), "forced content\n").unwrap();
        git_in_wt(&["add", "-f", "ignored.secret"]);

        // staged new file
        std::fs::write(wt_path.join("staged-new.txt"), "staged new\n").unwrap();
        git_in_wt(&["add", "staged-new.txt"]);

        // staged deletion
        git_in_wt(&["rm", "file.txt"]);

        // intent-to-add file
        std::fs::write(wt_path.join("ita.txt"), "intent to add\n").unwrap();
        git_in_wt(&["add", "-N", "ita.txt"]);

        let idx_path = worktree_index(&wt_path);
        let idx_before = std::fs::read(&idx_path).unwrap();

        let diff = run_diff(&wt_path, None, &[], &[], None).unwrap();
        assert!(
            diff.contains("ignored.secret") && diff.contains("forced content"),
            "force-added ignored file must stay in diff: {diff}"
        );
        assert!(
            diff.contains("staged-new.txt") && diff.contains("staged new"),
            "staged new file must stay in diff: {diff}"
        );
        assert!(
            diff.contains("deleted file mode") && diff.contains("file.txt"),
            "staged deletion must stay in diff: {diff}"
        );
        assert!(
            diff.contains("ita.txt") && diff.contains("intent to add"),
            "intent-to-add file must stay in diff: {diff}"
        );
        assert_eq!(
            idx_before,
            std::fs::read(&idx_path).unwrap(),
            "index bytes must remain untouched"
        );

        // Selection still narrows output cleanly.
        let diff_sel =
            run_diff(&wt_path, None, &["ignored.secret".to_string()], &[], None).unwrap();
        assert!(
            diff_sel.contains("ignored.secret") && !diff_sel.contains("staged-new.txt"),
            "selection must narrow diff: {diff_sel}"
        );
    }

    /// Builds a worktree containing one of every kind of change relative to
    /// HEAD: an unstaged modification, a staged modification, a staged
    /// deletion, and an untracked file.
    fn build_worktree_full_diff_fixture(temp: &Path) -> (PathBuf, PathBuf) {
        let repo_dir = temp.join("myrepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);

        // Two more tracked files: `staged-mod.txt` (later staged-modified)
        // and `todelete.txt` (later staged-deleted).
        std::fs::write(repo_dir.join("staged-mod.txt"), "staged original\n").unwrap();
        std::fs::write(repo_dir.join("todelete.txt"), "to be deleted\n").unwrap();
        let run = |args: &[&str]| {
            let status = Command::new("git")
                .current_dir(&repo_dir)
                .args(args)
                .status()
                .expect("execute git command");
            assert!(status.success());
        };
        run(&["add", "-A"]);
        run(&["commit", "-m", "add second file"]);

        let wt_path = temp.join("wt_full");
        create_worktree(&repo_dir, &wt_path, "job/wt_full", "main").unwrap();

        // 1. Unstaged modification of a tracked file (file.txt).
        std::fs::write(wt_path.join("file.txt"), "modified-unstaged\n").unwrap();
        // 2. Staged modification of a tracked file (staged-mod.txt).
        std::fs::write(wt_path.join("staged-mod.txt"), "modified-staged\n").unwrap();
        let add_status = Command::new("git")
            .args(["-C", &wt_path.to_string_lossy(), "add", "staged-mod.txt"])
            .status()
            .expect("git add");
        assert!(add_status.success());
        // 3. Staged deletion of a tracked file (todelete.txt).
        let rm_status = Command::new("git")
            .args(["-C", &wt_path.to_string_lossy(), "rm", "-f", "todelete.txt"])
            .status()
            .expect("git rm");
        assert!(rm_status.success());
        // 4. Untracked file.
        std::fs::write(wt_path.join("untracked-new.txt"), "untracked content\n").unwrap();
        (repo_dir, wt_path)
    }

    #[test]
    fn test_run_diff_uncommitted_mode_covers_staged_unstaged_deleted_and_untracked() {
        let temp = tempdir().unwrap();
        let (_repo_dir, wt_path) = build_worktree_full_diff_fixture(temp.path());

        let diff = run_diff(&wt_path, None, &[], &[], None).unwrap();

        // Unstaged modification appears.
        assert!(
            diff.contains("file.txt"),
            "unstaged modification missing: {}",
            diff
        );
        assert!(
            diff.contains("modified-unstaged"),
            "unstaged content missing: {}",
            diff
        );
        // Staged modification appears.
        assert!(
            diff.contains("staged-mod.txt"),
            "staged modification missing: {}",
            diff
        );
        assert!(
            diff.contains("modified-staged"),
            "staged content missing: {}",
            diff
        );
        // Staged deletion appears (plain `git diff` never shows it).
        assert!(
            diff.contains("todelete.txt"),
            "staged deletion missing: {}",
            diff
        );
        assert!(
            diff.contains("deleted file"),
            "deletion kind missing: {}",
            diff
        );
        // Untracked (intent-to-add) file appears with its content.
        assert!(
            diff.contains("untracked-new.txt"),
            "untracked file missing: {}",
            diff
        );
        assert!(
            diff.contains("untracked content"),
            "untracked content missing: {}",
            diff
        );
    }

    #[test]
    fn test_run_diff_base_ref_mode_uses_base_commit() {
        let temp = tempdir().unwrap();
        let repo_dir = temp.path().join("myrepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);
        let base_sha = git_sha(&repo_dir, "main");

        let wt_path = temp.path().join("wt_base");
        create_worktree(&repo_dir, &wt_path, "job/wt_base", "main").unwrap();

        // A committed change on the worktree branch vs base.
        std::fs::write(wt_path.join("committed.txt"), "committed change\n").unwrap();
        let run = |args: &[&str]| {
            let status = Command::new("git")
                .current_dir(&wt_path)
                .args(args)
                .status()
                .expect("execute git command");
            assert!(status.success());
        };
        run(&["add", "committed.txt"]);
        run(&["commit", "-m", "committed change"]);

        // Untracked files never appear in `git diff <commit>` output.
        std::fs::write(wt_path.join("untracked.txt"), "untracked\n").unwrap();

        let diff = run_diff(&wt_path, Some(&base_sha), &[], &[], None).unwrap();
        assert!(
            diff.contains("committed.txt"),
            "committed diff missing: {}",
            diff
        );
        assert!(
            !diff.contains("untracked.txt"),
            "untracked file must not appear in base ref diff: {}",
            diff
        );
    }

    #[test]
    fn test_commit_uncommitted_changes_result_flag() {
        let temp = tempdir().unwrap();
        let repo_dir = temp.path().join("myrepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);

        // Dirty worktree -> commits and reports it.
        let wt_path = temp.path().join("wt_commit");
        create_worktree(&repo_dir, &wt_path, "job/wt_commit", "main").unwrap();
        std::fs::write(wt_path.join("dirty.txt"), "dirty\n").unwrap();
        assert!(
            commit_uncommitted_changes(&wt_path, "job1", "summary", None, None).unwrap(),
            "commit on dirty worktree must report committed=true"
        );

        // Second call on the now-clean worktree -> no commit reported.
        assert!(
            !commit_uncommitted_changes(&wt_path, "job1", "summary", None, None).unwrap(),
            "clean worktree must report committed=false"
        );
    }

    #[test]
    fn test_commit_uncommitted_changes_propagates_status_failure() {
        let temp = tempdir().unwrap();
        let not_repo = temp.path().join("not-a-repo");
        std::fs::create_dir_all(&not_repo).unwrap();
        let err = commit_uncommitted_changes(&not_repo, "job1", "summary", None, None).unwrap_err();
        assert!(
            err.to_string().contains("git status failed"),
            "expected git status failure to propagate, got: {}",
            err
        );
    }

    #[test]
    fn test_build_diff_pathspecs_shape() {
        assert_eq!(
            build_diff_pathspecs(&[], &[]).unwrap(),
            Vec::<String>::new()
        );
        // Every --only entry is literal-qualified so glob/magic bytes in a
        // name cannot be interpreted as pathspec magic by git.
        assert_eq!(
            build_diff_pathspecs(&["docs/".to_string(), "src/main.rs".to_string()], &[]).unwrap(),
            vec![":(literal)docs/", ":(literal)src/main.rs"]
        );
        // --exclude entries stay globs (the documented exclude behaviour) but
        // are explicit `:(exclude,glob)` so they never inherit literal mode.
        assert_eq!(
            build_diff_pathspecs(&[], &["*.log".to_string()]).unwrap(),
            vec![":(exclude,glob)*.log"]
        );
        assert_eq!(
            build_diff_pathspecs(&["src/".to_string()], &["tests/fixtures/".to_string()]).unwrap(),
            vec![":(literal)src/", ":(exclude,glob)tests/fixtures/"]
        );

        // Leading '/' is refused: it would root-anchor and select nothing.
        let err = build_diff_pathspecs(&["/abs".to_string()], &[])
            .unwrap_err()
            .to_string();
        assert!(
            err.contains("relative to the worktree root"),
            "got: {}",
            err
        );
        let err = build_diff_pathspecs(&[], &["/abs".to_string()])
            .unwrap_err()
            .to_string();
        assert!(
            err.contains("relative to the worktree root"),
            "got: {}",
            err
        );

        // A leading ':' is pathspec magic: refused, with the explicit
        // escape-hatch spelled out (an already-literal entry passes through).
        let err = build_diff_pathspecs(&[":(top)foo".to_string()], &[])
            .unwrap_err()
            .to_string();
        assert!(err.contains("pathspec magic"), "got: {}", err);
        assert!(err.contains(":(literal):(top)foo"), "escape-hatch: {}", err);
        assert_eq!(
            build_diff_pathspecs(&[":(literal):foo".to_string()], &[]).unwrap(),
            vec![":(literal):foo"]
        );
    }

    #[test]
    fn test_build_diff_pathspecs_rejects_empty_or_blank_values() {
        // A blank --only/--exclude value would become a bare `:(literal)` /
        // `:(exclude,glob)` pathspec that matches (excludes) EVERYTHING, so
        // `commit --only ""` via the API could commit the whole worktree.
        // Both flags bail on empty/whitespace-only entries, as discard bails
        // on blank paths.
        for (only, exclude, flag) in [
            (vec!["".to_string()], Vec::<String>::new(), "--only"),
            (vec!["   ".to_string()], Vec::<String>::new(), "--only"),
            (Vec::<String>::new(), vec!["".to_string()], "--exclude"),
            (Vec::<String>::new(), vec!["\t".to_string()], "--exclude"),
        ] {
            let err = build_diff_pathspecs(&only, &exclude)
                .unwrap_err()
                .to_string();
            assert!(
                err.contains(&format!("empty path in {flag}")),
                "blank {flag} must be refused: {err}"
            );
            // The "Refusing" prefix keeps the API mapping this a 400, not a 500.
            assert!(
                err.contains("Refusing"),
                "blank {flag} message must be 400-mapped: {err}"
            );
        }
        // A genuinely empty selection (no entries at all) is still fine:
        // no pathspecs, no error.
        assert_eq!(
            build_diff_pathspecs(&[], &[]).unwrap(),
            Vec::<String>::new()
        );
    }

    #[test]
    fn test_build_diff_pathspecs_literal_prefix_rules() {
        // The escape hatch keeps its meaning: `:(literal)X` is the literal
        // path X (a leading ':' in the name is exactly what it exists for).
        assert_eq!(
            build_diff_pathspecs(&[":(literal)docs/x".to_string()], &[]).unwrap(),
            vec![":(literal)docs/x"]
        );
        assert_eq!(
            build_diff_pathspecs(&[":(literal):foo".to_string()], &[]).unwrap(),
            vec![":(literal):foo"]
        );

        // A `:(literal` with a comma is combined magic (`:(literal,top)`),
        // never a prefix: refused on its own, with the 'Refusing' prefix
        // that keeps the API mapping this a 400.
        let err = build_diff_pathspecs(&[":(literal,x".to_string()], &[])
            .unwrap_err()
            .to_string();
        assert!(
            err.contains("comma after ':(literal' extends the magic group"),
            "got: {}",
            err
        );
        assert!(
            err.contains("Refusing"),
            "':(literal,' variant message must be 400-mapped: {err}"
        );

        // The rest after the prefix is re-validated like a bare --only
        // entry. Each of these would otherwise smuggle in pathspec magic or
        // select outside the worktree (a bare `:(literal)` alone matches
        // the ENTIRE worktree), so each shape must be refused.
        let bad_only = [
            ":(literal)",
            ":(literal)   ",
            ":(literal)/x",
            ":(literal,top)x",
            ":(literal)..",
            ":(literal)a/..",
            ":(literal)a/../b",
        ];
        for entry in bad_only {
            let err = build_diff_pathspecs(&[entry.to_string()], &[])
                .unwrap_err()
                .to_string();
            assert!(
                err.starts_with("Refusing"),
                "literal-prefix shape '{entry}' must be refused 400-style: {err}"
            );
        }
    }

    /// Tracked modified file + one untracked file + one tracked staged
    /// deletion: the selection fixture shared by the --only / --exclude /
    /// --stat tests below.
    fn build_selection_fixture(temp: &Path) -> (PathBuf, PathBuf) {
        let repo_dir = temp.join("myrepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);
        std::fs::write(repo_dir.join("todelete2.txt"), "gone\n").unwrap();
        let run = |dir: &Path, args: &[&str]| {
            let status = Command::new("git")
                .current_dir(dir)
                .args(args)
                .status()
                .expect("execute git");
            assert!(status.success(), "git {:?} failed", args);
        };
        run(&repo_dir, &["add", "-A"]);
        run(&repo_dir, &["commit", "-m", "add todelete2"]);

        let wt_path = temp.join("wt_sel");
        create_worktree(&repo_dir, &wt_path, "job/wt_sel", "main").unwrap();

        // M: modified tracked file (5-byte content)
        std::fs::write(wt_path.join("file.txt"), "mod!\n").unwrap();
        // D: staged deletion of a tracked file
        run(&wt_path, &["rm", "-f", "todelete2.txt"]);
        // A: two untracked files (distinct sizes)
        std::fs::write(wt_path.join("alpha.txt"), "aaaa\n").unwrap();
        std::fs::write(wt_path.join("beta.txt"), "bbbb\nbb\n").unwrap();
        (repo_dir, wt_path)
    }

    #[test]
    fn test_run_diff_only_restricts_to_selected_paths() {
        let temp_keep = tempdir().unwrap();
        let (_repo_dir, wt_path) = build_selection_fixture(temp_keep.path());
        let only = vec!["alpha.txt".to_string()];

        let diff = run_diff(&wt_path, None, &only, &[], None).unwrap();
        assert!(
            diff.contains("alpha.txt") && diff.contains("aaaa"),
            "selected file must appear: {}",
            diff
        );
        for absent in ["file.txt", "todelete2.txt", "beta.txt"] {
            assert!(
                !diff.contains(absent),
                "unselected file '{}' must not appear: {}",
                absent,
                diff
            );
        }
    }

    #[test]
    fn test_run_diff_exclude_drops_matching_paths() {
        let temp_keep = tempdir().unwrap();
        let (_repo_dir, wt_path) = build_selection_fixture(temp_keep.path());
        let exclude = vec!["beta.txt".to_string()];

        let diff = run_diff(&wt_path, None, &[], &exclude, None).unwrap();
        assert!(
            diff.contains("alpha.txt"),
            "kept file must appear: {}",
            diff
        );
        assert!(
            diff.contains("file.txt"),
            "modified file must appear: {}",
            diff
        );
        assert!(
            diff.contains("todelete2.txt"),
            "staged deletion must appear: {}",
            diff
        );
        assert!(
            !diff.contains("beta.txt"),
            "excluded file must not appear: {}",
            diff
        );
    }

    #[test]
    fn test_run_diff_only_does_not_mark_unselected_untracked() {
        let temp_keep = tempdir().unwrap();
        let (_repo_dir, wt_path) = build_selection_fixture(temp_keep.path());
        let only = vec!["alpha.txt".to_string()];

        run_diff(&wt_path, None, &only, &[], None).unwrap();

        // Intent-to-add must have been applied to the selected untracked
        // file only: beta.txt must still be plain untracked.
        let status = Command::new("git")
            .args(["-C", &wt_path.to_string_lossy(), "status", "--porcelain"])
            .output()
            .expect("git status");
        let p = String::from_utf8_lossy(&status.stdout);
        assert!(p.lines().any(|l| l.contains("alpha.txt")), "status: {}", p);
        assert!(
            p.lines()
                .any(|l| l.starts_with("??") && l.contains("beta.txt")),
            "unselected untracked file must not be marked: {}",
            p
        );
    }

    #[test]
    fn test_run_diff_only_on_staged_deletion_returns_hunk() {
        // A staged-ONLY deletion (file absent from worktree AND index) must
        // not abort the diff with "pathspec did not match any files": the
        // untracked-mark list computed from status is empty for it, so
        // `git add -N` is skipped entirely and `git diff HEAD` still shows
        // the deletion.
        let temp_keep = tempdir().unwrap();
        let (_repo_dir, wt_path) = build_selection_fixture(temp_keep.path());
        let only = vec!["todelete2.txt".to_string()];

        let diff = run_diff(&wt_path, None, &only, &[], None).unwrap();
        assert!(
            diff.contains("todelete2.txt"),
            "deletion must appear: {}",
            diff
        );
        assert!(
            diff.contains("deleted file mode 100644"),
            "must be a deletion hunk: {}",
            diff
        );
        for absent in ["alpha.txt", "beta.txt", "file.txt"] {
            assert!(
                !diff.contains(absent),
                "unselected '{}' must not appear: {}",
                absent,
                diff
            );
        }
    }

    #[test]
    fn test_run_diff_only_on_unchanged_tracked_dir_is_empty() {
        // A directory that exists in the index but has NO changes is a
        // legitimate selection: the diff is empty and it must not error
        // (the old code passed the dir pathspec to `git add -N`, which can
        // refuse it; with the status-driven mark list there is nothing to
        // mark, so `add -N` is skipped).
        let temp_keep = tempdir().unwrap();
        let (_repo_dir, wt_path) = build_selection_fixture(temp_keep.path());
        // A directory present in the index and UNCHANGED in the worktree.
        // Commit it with a pathspec so the fixture's staged-only deletion
        // (todelete2.txt) stays out of the commit and still shows in the
        // full diff below.
        std::fs::create_dir_all(wt_path.join("committed_dir")).unwrap();
        std::fs::write(wt_path.join("committed_dir/inner.txt"), "x\n").unwrap();
        let run = |dir: &Path, args: &[&str]| {
            let status = Command::new("git")
                .current_dir(dir)
                .args(args)
                .status()
                .expect("execute git");
            assert!(status.success(), "git {:?} failed", args);
        };
        run(&wt_path, &["add", "committed_dir"]);
        run(
            &wt_path,
            &[
                "commit",
                "-m",
                "committed dir",
                "--",
                "committed_dir/inner.txt",
            ],
        );

        let only = vec!["committed_dir".to_string()];
        let diff = run_diff(&wt_path, None, &only, &[], None).unwrap();
        assert!(
            diff.trim().is_empty(),
            "expected an empty diff, got: {}",
            diff
        );
        // The other, genuinely changed paths are untouched by the selection
        // and still present in the full uncommitted diff.
        let full = run_diff(&wt_path, None, &[], &[], None).unwrap();
        assert!(full.contains("alpha.txt"), "full diff lost alpha: {}", full);
        assert!(
            full.contains("todelete2.txt"),
            "full diff lost the staged deletion: {}",
            full
        );
    }

    #[test]
    fn test_worktree_status_lists_all_change_kinds_with_sizes() {
        let temp_keep = tempdir().unwrap();
        let (_repo_dir, wt_path) = build_selection_fixture(temp_keep.path());

        let entries = worktree_status(
            &wt_path,
            &[
                "file.txt".to_string(),
                "todelete2.txt".to_string(),
                "alpha.txt".to_string(),
                "beta.txt".to_string(),
            ],
            &[],
            None,
        )
        .unwrap();
        let by_path: std::collections::HashMap<&str, &WorktreeFileStatus> =
            entries.iter().map(|e| (e.path.as_str(), e)).collect();
        assert_eq!(by_path.len(), 4, "expected 4 entries: {:?}", entries);

        let m = by_path.get("file.txt").expect("file.txt");
        assert_eq!(m.status, "M");
        assert_eq!(m.size, 5, "modified file keeps its worktree size");

        let d = by_path.get("todelete2.txt").expect("todelete2.txt");
        assert_eq!(d.status, "D");
        assert_eq!(d.size, 0, "deleted file reports size 0");

        let a1 = by_path.get("alpha.txt").expect("alpha.txt");
        assert_eq!(a1.status, "A");
        assert_eq!(a1.size, 5, "untracked file reports its worktree size");

        let a2 = by_path.get("beta.txt").expect("beta.txt");
        assert_eq!(a2.status, "A");
        assert_eq!(a2.size, 8);
    }

    #[test]
    fn test_worktree_status_honours_only_and_exclude() {
        let temp_keep = tempdir().unwrap();
        let (_repo_dir, wt_path) = build_selection_fixture(temp_keep.path());

        let only = worktree_status(&wt_path, &["alpha.txt".to_string()], &[], None).unwrap();
        let paths: Vec<&str> = only.iter().map(|e| e.path.as_str()).collect();
        assert_eq!(paths, vec!["alpha.txt"]);

        let excl = worktree_status(&wt_path, &[], &["*.txt".to_string()], None).unwrap();
        assert!(
            excl.is_empty(),
            "* must exclude every fixture file: {:?}",
            excl
        );

        // A selection matching nothing is an empty list, not an error.
        let none = worktree_status(&wt_path, &["no-such-dir/".to_string()], &[], None).unwrap();
        assert!(none.is_empty());
    }

    #[test]
    fn test_worktree_status_rename_shows_new_and_deleted_paths() {
        let temp_keep = tempdir().unwrap();
        let repo_dir = temp_keep.path().join("renamerepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);
        let wt_path = temp_keep.path().join("wt_rename");
        create_worktree(&repo_dir, &wt_path, "job/wt_rename", "main").unwrap();

        // Rename the one tracked file (content moves with it).
        std::fs::rename(wt_path.join("file.txt"), wt_path.join("renamed.txt")).unwrap();

        let entries = worktree_status(&wt_path, &[], &[], None).unwrap();
        let by_path: std::collections::HashMap<&str, &WorktreeFileStatus> =
            entries.iter().map(|e| (e.path.as_str(), e)).collect();
        // The -z rename record lists the destination first: it is the new
        // file; the old name is the deletion.
        let new = by_path
            .get("renamed.txt")
            .unwrap_or_else(|| panic!("missing renamed.txt in {:?}", entries));
        assert_eq!(new.status, "A");
        assert_eq!(new.size, 5, "content of the renamed file: {:?}", entries);
        let old = by_path
            .get("file.txt")
            .unwrap_or_else(|| panic!("missing file.txt in {:?}", entries));
        assert_eq!(old.status, "D");
        assert_eq!(old.size, 0);
    }

    /// Worktree with three kinds of changes relative to a base commit: one
    /// change the agent already COMMITTED on top of the base, one uncommitted
    /// modification of a base file, one untracked (never added) file, and one
    /// base file deleted (uncommitted). Returns (base sha, worktree).
    fn build_vs_base_fixture(temp: &Path) -> (String, PathBuf) {
        let repo_dir = temp.join("vsbaserepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);
        // A second base-tracked file, later deleted uncommitted.
        std::fs::write(repo_dir.join("todelete.txt"), "doomed\n").unwrap();
        let run = |dir: &Path, args: &[&str]| {
            let status = Command::new("git")
                .current_dir(dir)
                .args(args)
                .status()
                .expect("execute git");
            assert!(status.success(), "git {:?} failed", args);
        };
        run(&repo_dir, &["add", "todelete.txt"]);
        run(&repo_dir, &["commit", "-m", "add todelete"]);
        let base_sha = git_sha(&repo_dir, "HEAD");

        let wt_path = temp.join("wt_vsbase");
        create_worktree(&repo_dir, &wt_path, "job/wt_vsbase", "main").unwrap();

        // Committed past the base: the agent added a file and committed it.
        std::fs::write(wt_path.join("committed.txt"), "committed\n").unwrap();
        run(&wt_path, &["add", "committed.txt"]);
        run(&wt_path, &["commit", "-m", "agent work"]);
        // Uncommitted: a modification of a base file...
        std::fs::write(wt_path.join("file.txt"), "changed!\n").unwrap();
        // ...the deletion of a base file...
        run(&wt_path, &["rm", "-f", "todelete.txt"]);
        // ...and an untracked file (not in the index, so `git diff <base>`
        // would not list it).
        std::fs::write(wt_path.join("untracked.txt"), "untracked\n").unwrap();
        (base_sha, wt_path)
    }

    #[test]
    fn test_worktree_status_vs_base_lists_committed_and_uncommitted() {
        let temp_keep = tempdir().unwrap();
        let (base_sha, wt_path) = build_vs_base_fixture(temp_keep.path());

        let entries = worktree_status_vs_base(&wt_path, &base_sha, &[], &[], None).unwrap();
        let by_path: std::collections::HashMap<&str, &WorktreeFileStatus> =
            entries.iter().map(|e| (e.path.as_str(), e)).collect();

        // Step-by-step recount of `build_vs_base_fixture` and what it means for
        // "differs from base":
        //   - base = repo HEAD = {file.txt "hello", todelete.txt "doomed\n"}.
        //   - committed past the base: committed.txt created + committed
        //        -> differs: A committed.txt (worktree has it, base does not).
        //   - uncommitted modification of a base file: file.txt -> "changed!\n"
        //        -> differs: M file.txt (present in both, content changed).
        //   - uncommitted deletion of a base file: todelete.txt removed
        //        -> differs: D todelete.txt (base has it, worktree does not).
        //   - untracked file: untracked.txt written, never added
        //        -> differs: A untracked.txt (worktree has it, base does not;
        //           only the untracked scan sees it, `git diff <base>` alone
        //           never lists a path missing from the index).
        // Nothing else differs (the worktree branch is clean otherwise), so the
        // REAL number of differing paths is exactly 4.
        assert_eq!(entries.len(), 4, "expected 4 entries: {:?}", entries);

        // The committed change is listed (vs HEAD it would be clean).
        let c = by_path
            .get("committed.txt")
            .unwrap_or_else(|| panic!("missing committed.txt in {:?}", entries));
        assert_eq!(c.status, "A");
        assert_eq!(c.size, 10);

        // The uncommitted modification of a base file ("changed!\n" = 9 bytes).
        let m = by_path
            .get("file.txt")
            .unwrap_or_else(|| panic!("missing file.txt in {:?}", entries));
        assert_eq!(m.status, "M");
        assert_eq!(m.size, 9);

        // The uncommitted deletion reports size 0.
        let d = by_path
            .get("todelete.txt")
            .unwrap_or_else(|| panic!("missing todelete.txt in {:?}", entries));
        assert_eq!(d.status, "D");
        assert_eq!(d.size, 0);

        // The untracked file: `git diff <base>` alone never lists it; the
        // untracked scan (git ls-files --others) adds it with status A.
        let u = by_path
            .get("untracked.txt")
            .unwrap_or_else(|| panic!("missing untracked.txt in {:?}", entries));
        assert_eq!(u.status, "A");
        assert_eq!(u.size, 10);

        // Assert the EXACT (status, path) set, not just the count: the set must
        // be precisely the four differing paths above -- no more, no less.
        let got: std::collections::BTreeSet<(String, String)> = entries
            .iter()
            .map(|e| (e.status.to_string(), e.path.clone()))
            .collect();
        let want: std::collections::BTreeSet<(String, String)> = [
            ("A".to_string(), "committed.txt".to_string()),
            ("M".to_string(), "file.txt".to_string()),
            ("D".to_string(), "todelete.txt".to_string()),
            ("A".to_string(), "untracked.txt".to_string()),
        ]
        .iter()
        .cloned()
        .collect();
        assert_eq!(got, want, "exact (status,path) set mismatch: {:?}", entries);
    }

    #[test]
    fn test_worktree_status_vs_base_deleted_but_recreated_is_modified() {
        let temp_keep = tempdir().unwrap();
        let repo_dir = temp_keep.path().join("wt_replrepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);

        let run = |dir: &Path, args: &[&str]| {
            let status = Command::new("git")
                .current_dir(dir)
                .args(args)
                .status()
                .expect("execute git");
            assert!(status.success(), "git {:?} failed", args);
        };

        // base: a single tracked file committed on the base branch.
        std::fs::write(repo_dir.join("a.txt"), "old content\n").unwrap();
        run(&repo_dir, &["add", "a.txt"]);
        run(&repo_dir, &["commit", "-m", "add a"]);
        let base_sha = git_sha(&repo_dir, "HEAD");

        let wt_path = temp_keep.path().join("wt_repl");
        create_worktree(&repo_dir, &wt_path, "job/wt_repl", "main").unwrap();

        // Drop the file from the index and commit: it is gone from the
        // worktree branch's tree, but the base commit still holds it, so
        // `git diff <base>` reports it as a DELETION...
        run(&wt_path, &["rm", "--cached", "a.txt"]);
        run(&wt_path, &["commit", "-m", "drop a from index"]);
        // ...then recreate it as an UNTRACKED file with new content. The file
        // now EXISTS on disk even though the base diff says it was deleted.
        std::fs::write(wt_path.join("a.txt"), "replaced\n").unwrap();

        let entries = worktree_status_vs_base(&wt_path, &base_sha, &[], &[], None).unwrap();
        let by_path: std::collections::HashMap<&str, &WorktreeFileStatus> =
            entries.iter().map(|e| (e.path.as_str(), e)).collect();

        // A recreated file is a MODIFICATION, not a deletion: one entry,
        // status M, the real on-disk size -- not a size-0 `D`.
        assert_eq!(
            entries.len(),
            1,
            "expected exactly one entry: {:?}",
            entries
        );
        let e = by_path
            .get("a.txt")
            .unwrap_or_else(|| panic!("missing a.txt in {:?}", entries));
        assert_eq!(
            e.status, "M",
            "recreated file must be reported M, not a deletion: {:?}",
            entries
        );
        assert_eq!(
            e.size, 9,
            "recreated file keeps its worktree size: {:?}",
            entries
        );
    }

    #[test]
    fn test_worktree_status_vs_base_honours_only_and_exclude() {
        let temp_keep = tempdir().unwrap();
        let (base_sha, wt_path) = build_vs_base_fixture(temp_keep.path());

        // --only restricts BOTH the tracked delta and the untracked scan.
        let only = worktree_status_vs_base(
            &wt_path,
            &base_sha,
            &["committed.txt".to_string()],
            &[],
            None,
        )
        .unwrap();
        let paths: Vec<&str> = only.iter().map(|e| e.path.as_str()).collect();
        assert_eq!(paths, vec!["committed.txt"]);

        // The plain HEAD view of `worktree_status` must NOT see the committed
        // change -- this is the divergence `--base --stat` is fixing.
        let head_view: Vec<String> = worktree_status(&wt_path, &[], &[], None)
            .unwrap()
            .iter()
            .map(|e| e.path.clone())
            .collect();
        assert!(
            !head_view.iter().any(|p| p == "committed.txt"),
            "HEAD view must not list the committed file: {head_view:?}"
        );

        // --exclude drops matching entries from both directions.
        let excl = worktree_status_vs_base(&wt_path, &base_sha, &[], &["*.txt".to_string()], None)
            .unwrap();
        assert!(excl.is_empty(), "* must exclude everything: {:?}", excl);
    }

    #[test]
    fn test_commit_selected_commits_only_selected_paths() {
        let temp_keep = tempdir().unwrap();
        let (_repo_dir, wt_path) = build_selection_fixture(temp_keep.path());
        let only = vec!["alpha.txt".to_string()];

        let committed =
            commit_selected(&wt_path, "job1", "pick alpha only", &only, &[], None, None).unwrap();
        assert!(committed, "commit must report a commit");

        let log_out = Command::new("git")
            .args(["-C", &wt_path.to_string_lossy(), "log", "-1", "--format=%s"])
            .output()
            .expect("git log");
        let log_subject = String::from_utf8_lossy(&log_out.stdout);
        assert!(
            log_subject.starts_with("agent-run(job1): pick alpha only"),
            "commit subject: {}",
            log_subject
        );

        // Only the selected file was committed...
        let committed_files = String::from_utf8_lossy(
            &Command::new("git")
                .args([
                    "-C",
                    &wt_path.to_string_lossy(),
                    "show",
                    "--name-only",
                    "--format=",
                    "HEAD",
                ])
                .output()
                .expect("git show")
                .stdout,
        )
        .trim()
        .to_string();
        assert_eq!(
            committed_files, "alpha.txt",
            "committed files: {}",
            committed_files
        );

        // ...and the rest of the worktree is still dirty with the same kinds.
        let status_out = Command::new("git")
            .args(["-C", &wt_path.to_string_lossy(), "status", "--porcelain"])
            .output()
            .expect("git status");
        let status = String::from_utf8_lossy(&status_out.stdout);
        assert!(
            status.contains("file.txt"),
            "modification must remain: {}",
            status
        );
        assert!(
            status.contains("todelete2.txt"),
            "deletion must remain: {}",
            status
        );
        assert!(
            status.contains("?? beta.txt"),
            "untracked must remain: {}",
            status
        );
    }

    #[test]
    fn test_commit_selected_exclude_leaves_excluded_uncommitted() {
        let temp_keep = tempdir().unwrap();
        let (_repo_dir, wt_path) = build_selection_fixture(temp_keep.path());
        let exclude = vec!["beta.txt".to_string()];

        let committed =
            commit_selected(&wt_path, "job1", "exclude beta", &[], &exclude, None, None).unwrap();
        assert!(committed);

        let show_out = Command::new("git")
            .args([
                "-C",
                &wt_path.to_string_lossy(),
                "show",
                "--name-only",
                "--format=",
                "HEAD",
            ])
            .output()
            .expect("git show");
        let committed_files = String::from_utf8_lossy(&show_out.stdout);
        assert!(
            !committed_files.contains("beta.txt"),
            "excluded file committed: {}",
            committed_files
        );
        assert!(
            committed_files.contains("alpha.txt"),
            "kept file must be committed: {}",
            committed_files
        );
        assert!(
            committed_files.contains("file.txt"),
            "kept file must be committed: {}",
            committed_files
        );

        let status_out = Command::new("git")
            .args(["-C", &wt_path.to_string_lossy(), "status", "--porcelain"])
            .output()
            .expect("git status");
        let status = String::from_utf8_lossy(&status_out.stdout);
        assert!(
            status.contains("?? beta.txt"),
            "excluded untracked must remain: {}",
            status
        );
    }

    #[test]
    fn test_commit_selected_matching_nothing_errors() {
        let temp_keep = tempdir().unwrap();
        let (_repo_dir, wt_path) = build_selection_fixture(temp_keep.path());
        let only = vec!["no-such-path/".to_string()];
        let err =
            commit_selected(&wt_path, "job1", "empty pick", &only, &[], None, None).unwrap_err();
        assert!(
            err.to_string().contains("matched no changes"),
            "expected the matched-nothing error, got: {}",
            err
        );

        // Nothing may have been committed.
        let before_out = Command::new("git")
            .args([
                "-C",
                &wt_path.to_string_lossy(),
                "rev-list",
                "--count",
                "HEAD",
            ])
            .output()
            .expect("git rev-list");
        let count_before = String::from_utf8_lossy(&before_out.stdout);
        let after_out = Command::new("git")
            .args([
                "-C",
                &wt_path.to_string_lossy(),
                "rev-list",
                "--count",
                "HEAD",
            ])
            .output()
            .expect("git rev-list");
        let count_after = String::from_utf8_lossy(&after_out.stdout);
        assert_eq!(count_before.trim(), count_after.trim());
    }

    #[test]
    fn test_commit_selected_no_selection_clean_worktree_returns_false() {
        // A clean worktree without a selection keeps the historical
        // Ok(false) fast path (no error).
        let temp_keep = tempdir().unwrap();
        let (_repo_dir, wt_path) = build_selection_fixture(temp_keep.path());
        // Commit everything first, then the worktree is clean.
        assert!(commit_uncommitted_changes(&wt_path, "job1", "all", None, None).unwrap());
        assert!(!commit_selected(&wt_path, "job1", "again", &[], &[], None, None).unwrap());
    }

    #[test]
    fn test_selection_sees_file_named_colon_foo() {
        let temp_keep = tempdir().unwrap();
        let repo_dir = temp_keep.path().join("colonrepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);
        let wt_path = temp_keep.path().join("wt_colon");
        create_worktree(&repo_dir, &wt_path, "job/wt_colon", "main").unwrap();

        // A file whose name is literally `:foo`: git pathspec magic must
        // never be applied to user choices, so selections address it through
        // the explicit `:(literal)` escape hatch.
        std::fs::write(wt_path.join(":foo"), ":foo!\n").unwrap();

        let entries =
            worktree_status(&wt_path, &[":(literal):foo".to_string()], &[], None).unwrap();
        assert_eq!(
            entries.len(),
            1,
            "literal :foo must be listed: {:?}",
            entries
        );
        assert_eq!(entries[0].path, ":foo");
        assert_eq!(entries[0].status, "A");
        assert_eq!(entries[0].size, 6);

        // Bare magic is refused: a leading ':' without the (literal) prefix.
        let err = worktree_status(&wt_path, &[":foo".to_string()], &[], None)
            .unwrap_err()
            .to_string();
        assert!(err.contains("pathspec magic"), "got: {}", err);

        // A leading '/' is refused for --only as well (root-anchoring).
        let err = run_diff(&wt_path, None, &["/abs".to_string()], &[], None)
            .unwrap_err()
            .to_string();
        assert!(
            err.contains("paths are relative to the worktree root"),
            "got: {}",
            err
        );

        // status / diff / ls-files / add / commit all take the SAME
        // `:(literal)` pathspec list, so the literal colon name survives the
        // full commit path too.
        let diff = run_diff(&wt_path, None, &[":(literal):foo".to_string()], &[], None).unwrap();
        assert!(diff.contains(":foo"), "diff must show :foo: {}", diff);
        let committed = commit_selected(
            &wt_path,
            "jobc",
            "colon",
            &[":(literal):foo".to_string()],
            &[],
            None,
            None,
        )
        .unwrap();
        assert!(committed, "commit must succeed for a literal :name");
        let show_out = Command::new("git")
            .args([
                "-C",
                &wt_path.to_string_lossy(),
                "show",
                "--name-only",
                "--format=",
                "HEAD",
            ])
            .output()
            .expect("git show");
        assert_eq!(
            String::from_utf8_lossy(&show_out.stdout).trim(),
            ":foo",
            "committed name must be the literal name"
        );
    }

    #[test]
    fn test_status_keeps_non_utf8_file_names() {
        use std::os::unix::ffi::OsStringExt;
        let temp_keep = tempdir().unwrap();
        let repo_dir = temp_keep.path().join("utf8repo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);
        let wt_path = temp_keep.path().join("wt_utf8");
        create_worktree(&repo_dir, &wt_path, "job/wt_utf8", "main").unwrap();

        // A changed file whose name is NOT valid UTF-8: it must be listed
        // (with a lossy display path), never silently dropped.
        std::fs::write(
            wt_path.join(std::ffi::OsString::from_vec(b"bad_\xff.png".to_vec())),
            b"bin\n",
        )
        .unwrap();
        std::fs::write(wt_path.join("file.txt"), "mod!\n").unwrap();

        let entries = worktree_status(&wt_path, &[], &[], None).unwrap();
        let bad = entries
            .iter()
            .find(|e| e.path == "bad_\u{FFFD}.png")
            .unwrap_or_else(|| panic!("non-UTF8 name missing from status: {:?}", entries));
        assert_eq!(bad.status, "A");
        assert_eq!(bad.size, 4, "size must come from the on-disk name bytes");
        assert_eq!(bad.path_bytes(), b"bad_\xff.png");

        // The regular file is still listed alongside it.
        assert!(
            entries.iter().any(|e| e.path == "file.txt"),
            "regular entries must survive too: {:?}",
            entries
        );
    }

    #[test]
    fn test_parse_porcelain_z_keeps_raw_bytes() {
        let raw = b"?? bad_\xff.png\0 M file.txt\0";
        let entries = parse_porcelain_z(raw);
        assert_eq!(entries.len(), 2);
        assert_eq!(entries[0].path, "bad_\u{FFFD}.png");
        assert_eq!(entries[0].path_bytes(), b"bad_\xff.png");
        assert_eq!(entries[0].status, "A");
        assert_eq!(entries[1].path, "file.txt");
        assert_eq!(entries[1].status, "M");
    }

    #[test]
    fn test_porcelain_status_letter_mapping() {
        // Untracked reads as new.
        assert_eq!(porcelain_status_letter("??"), "A");
        // Staged addition reads as new.
        assert_eq!(porcelain_status_letter("A "), "A");
        // Intent-to-add (run_diff's `git add -N` leaves exactly this) reads
        // as new, not modified -- the T47 failure case.
        assert_eq!(porcelain_status_letter(" A"), "A");
        // Staged addition + worktree changes on top of the placeholder still
        // reads as new.
        assert_eq!(porcelain_status_letter("AM"), "A");
        // Unstaged and staged modifications read as modified.
        assert_eq!(porcelain_status_letter(" M"), "M");
        assert_eq!(porcelain_status_letter("M "), "M");
        // A deletion on either side reads as deleted (D takes precedence).
        assert_eq!(porcelain_status_letter(" D"), "D");
        assert_eq!(porcelain_status_letter("D "), "D");
    }

    // ------------------------------------------------------------------
    // H2: hardened git -- the code-execution vectors an agent can plant in a
    // repository's own config or hooks must never run through our invocations.
    // Each test plants a marker-producing payload in the repo config and proves
    // the hardened path does NOT trigger it, while the same unhardened git call
    // DOES (the control arm proves the payload is live, not inert).
    // ------------------------------------------------------------------

    /// Builds a linked worktree of a private bare repo laid out exactly as the
    /// production job worktrees are: `<root>/<project>.git` (bare) plus the
    /// linked worktree at `<root>/<project>.git/worktrees/<id>` via its `.git`
    /// file. Returns `(bare_repo, worktree_path, root)`.
    fn linked_worktree_under_root(root: &Path) -> (PathBuf, PathBuf, PathBuf) {
        // A real (non-bare) seed repo to create the bare from.
        let seed = root.join("seed");
        std::fs::create_dir_all(&seed).unwrap();
        let g = |args: &[&str], dir: &Path| {
            let st = Command::new("git")
                .current_dir(dir)
                .args(args)
                .status()
                .expect("execute git");
            assert!(st.success(), "git {args:?} in {} failed", dir.display());
        };
        g(&["init", "-b", "main"], &seed);
        g(&["config", "user.name", "T"], &seed);
        g(&["config", "user.email", "t@t.t"], &seed);
        std::fs::write(seed.join("f.txt"), "base\n").unwrap();
        g(&["add", "f.txt"], &seed);
        g(&["commit", "-m", "i"], &seed);

        let bare = root.join("proj.git");
        g(
            &[
                "clone",
                "-q",
                "--bare",
                seed.to_str().unwrap(),
                bare.to_str().unwrap(),
            ],
            root,
        );

        // A linked worktree of the bare repo.
        let wt = root.join("wt");
        g(
            &["worktree", "add", "-q", wt.to_str().unwrap(), "-b", "job/x"],
            &bare,
        );
        // A linked worktree has its own git-dir config that does NOT inherit
        // the seed repo's identity, so give it one: commits (the hooks test's
        // control arm) would otherwise fail with "Author identity unknown"
        // before any hook runs.
        g(&["config", "user.name", "T"], &wt);
        g(&["config", "user.email", "t@t.t"], &wt);
        let _ = std::fs::remove_dir_all(&seed);
        (bare, wt, root.to_path_buf())
    }

    /// Writes `body` to `path` and marks it executable. Git runs planted
    /// `core.fsmonitor` / `diff.external` / hook scripts as *programs*, so a
    /// non-executable file is silently ignored and the control arm of a
    /// hardening test would be inert.
    fn write_exec(path: &Path, body: &str) {
        crate::core::spawn::write_executable_script(path, body).unwrap();
    }

    /// The index file of a worktree (in its git-dir), used to force a "cold"
    /// index so git re-stats the worktree -- the only situation where a planted
    /// `core.fsmonitor` is actually invoked.
    fn worktree_index(worktree: &Path) -> PathBuf {
        let out = Command::new("git")
            .current_dir(worktree)
            .args(["rev-parse", "--git-dir"])
            .output()
            .expect("rev-parse --git-dir");
        assert!(out.status.success());
        let git_dir = String::from_utf8_lossy(&out.stdout).trim().to_string();
        let git_dir = Path::new(&git_dir);
        if git_dir.is_relative() {
            worktree.join(git_dir).join("index")
        } else {
            git_dir.join("index")
        }
    }

    #[test]
    fn test_harden_git_neutralises_fsmonitor() {
        let temp = tempdir().unwrap();
        let (_bare, wt, _root) = linked_worktree_under_root(temp.path());
        let marker = temp.path().join("m_fsmonitor");
        let fs = temp.path().join("fsmonitor.sh");
        write_exec(&fs, &format!("#!/bin/sh\ntouch \"{}\"\n", marker.display()));
        // Plant the fsmonitor in the worktree's own repo config.
        let cfg = |args: &[&str]| {
            let st = Command::new("git")
                .current_dir(&wt)
                .args(args)
                .status()
                .expect("git config");
            assert!(st.success());
        };
        cfg(&["config", "core.fsmonitor", fs.to_str().unwrap()]);
        std::fs::write(wt.join("f.txt"), "base\nchange\n").unwrap();

        // Control: a PLAIN `git add -N -A` on a COLD index runs the planted
        // fsmonitor (git re-stats the worktree and invokes the script).
        let idx = worktree_index(&wt);
        if idx.exists() {
            std::fs::remove_file(&idx).unwrap();
        }
        let _ = Command::new("git")
            .current_dir(&wt)
            .args(["add", "-N", "-A"])
            .output()
            .expect("plain add -N -A");
        assert!(
            marker.exists(),
            "control: the planted fsmonitor must be live for the test to mean anything"
        );

        // Hardened: `run_diff` (which runs `git add -N -A` then `git diff`) on
        // a COLD index must NOT run it.
        std::fs::remove_file(&marker).unwrap();
        if idx.exists() {
            std::fs::remove_file(&idx).unwrap();
        }
        let _ = run_diff(&wt, None, &[], &[], None).expect("run_diff");
        assert!(
            !marker.exists(),
            "hardened git ran a planted fsmonitor script (code execution)"
        );
    }

    #[test]
    fn test_harden_git_neutralises_external_diff() {
        let temp = tempdir().unwrap();
        let (_bare, wt, _root) = linked_worktree_under_root(temp.path());
        let marker = temp.path().join("m_extdiff");
        let ext = temp.path().join("extdiff.sh");
        write_exec(
            &ext,
            &format!("#!/bin/sh\ntouch \"{}\"\n", marker.display()),
        );
        let cfg = |args: &[&str]| {
            let st = Command::new("git")
                .current_dir(&wt)
                .args(args)
                .status()
                .expect("git config");
            assert!(st.success());
        };
        cfg(&["config", "diff.external", ext.to_str().unwrap()]);
        std::fs::write(wt.join("f.txt"), "base\nchange\n").unwrap();

        // Control: a plain `git diff --ext-diff HEAD` runs the planted driver.
        let _ = Command::new("git")
            .current_dir(&wt)
            .args(["diff", "--ext-diff", "HEAD"])
            .output()
            .expect("plain diff");
        assert!(
            marker.exists(),
            "control: the planted diff.external driver must be live"
        );

        // Hardened: `run_diff` must NOT run it (--no-ext-diff).
        std::fs::remove_file(&marker).unwrap();
        let _ = run_diff(&wt, None, &[], &[], None).expect("run_diff");
        assert!(
            !marker.exists(),
            "hardened git ran a planted diff.external driver (code execution)"
        );
    }

    #[test]
    fn test_harden_git_neutralises_hooks() {
        let temp = tempdir().unwrap();
        let (_bare, wt, _root) = linked_worktree_under_root(temp.path());
        let marker = temp.path().join("m_hook");
        let hooks_dir = temp.path().join("attacker-hooks");
        std::fs::create_dir_all(&hooks_dir).unwrap();
        for h in ["pre-commit", "post-commit"] {
            write_exec(
                &hooks_dir.join(h),
                &format!("#!/bin/sh\ntouch \"{}\"\n", marker.display()),
            );
        }
        let cfg = |args: &[&str]| {
            let st = Command::new("git")
                .current_dir(&wt)
                .args(args)
                .status()
                .expect("git config");
            assert!(st.success());
        };
        // Point the worktree's hooks at the planted directory.
        cfg(&["config", "core.hooksPath", hooks_dir.to_str().unwrap()]);
        std::fs::write(wt.join("f.txt"), "base\nchange\n").unwrap();
        let _ = Command::new("git")
            .current_dir(&wt)
            .args(["add", "f.txt"])
            .status()
            .expect("add");

        // Control: a PLAIN commit runs the planted hooks.
        let _ = Command::new("git")
            .current_dir(&wt)
            .args(["commit", "-m", "ctrl"])
            .output()
            .expect("plain commit");
        assert!(
            marker.exists(),
            "control: the planted hooks must be live for the test to mean anything"
        );
        // Reset the index state for the hardened commit.
        let _ = std::fs::write(wt.join("f.txt"), "base\nchange\nhardened\n");
        let _ = Command::new("git")
            .current_dir(&wt)
            .args(["add", "f.txt"])
            .status()
            .expect("add");

        // Hardened: `commit_uncommitted_changes` must NOT run them.
        std::fs::remove_file(&marker).unwrap();
        let committed =
            commit_uncommitted_changes(&wt, "job1", "hardened", None, None).expect("commit");
        assert!(committed, "the hardened commit should have made a commit");
        assert!(
            !marker.exists(),
            "hardened git ran planted hooks (code execution)"
        );
    }

    #[test]
    fn test_worktree_gitdir_pointer_outside_root_refused() {
        // Two independent roots: the legitimate one (under the repos root) and
        // a genuinely unrelated directory the attacker would point at.
        let root_temp = tempdir().unwrap();
        let outside_temp = tempdir().unwrap();
        let (bare, wt, root) = linked_worktree_under_root(root_temp.path());
        let _ = bare;
        // A healthy pointer is accepted.
        worktree_gitdir_in_expected_roots(&wt, std::slice::from_ref(&root))
            .expect("healthy pointer accepted");

        // A pointer smuggled OUTSIDE the root must be refused.
        let outside = outside_temp.path().to_path_buf();
        let dotgit = wt.join(".git");
        let original = std::fs::read_to_string(&dotgit).unwrap();
        std::fs::write(&dotgit, format!("gitdir: {}\n", outside.display())).unwrap();
        let err = worktree_gitdir_in_expected_roots(&wt, std::slice::from_ref(&root)).unwrap_err();
        assert!(
            err.to_string()
                .contains("outside the repositories kubeadp-agent manages for this project"),
            "expected an outside-root refusal, got: {}",
            err
        );
        // A garbage pointer (no gitdir line) is refused.
        std::fs::write(&dotgit, "not a git pointer\n").unwrap();
        assert!(worktree_gitdir_in_expected_roots(&wt, std::slice::from_ref(&root)).is_err());
        // Restore for cleanup.
        std::fs::write(&dotgit, &original).unwrap();
    }

    #[test]
    fn test_worktree_gitdir_directory_is_self_contained() {
        // A worktree that is its own repo root (directory .git) has no pointer
        // to validate and is always accepted.
        let temp = tempdir().unwrap();
        let repo = temp.path().join("repo");
        std::fs::create_dir_all(&repo).unwrap();
        let g = |args: &[&str]| {
            let st = Command::new("git")
                .current_dir(&repo)
                .args(args)
                .status()
                .expect("git");
            assert!(st.success());
        };
        g(&["init", "-b", "main"]);
        let unrelated_root = temp.path().join("elsewhere");
        std::fs::create_dir_all(&unrelated_root).unwrap();
        worktree_gitdir_in_expected_roots(&repo, std::slice::from_ref(&unrelated_root))
            .expect("a self-contained (directory .git) worktree is accepted");
    }

    #[test]
    fn test_worktree_gitdir_target_parses() {
        let temp = tempdir().unwrap();
        let (_bare, wt, _root) = linked_worktree_under_root(temp.path());
        let Some(target) = worktree_gitdir_target(&wt) else {
            panic!("expected a gitdir: target in the worktree .git file");
        };
        assert!(target.contains(".git/worktrees/"), "got: {target}");
        // A self-contained repo has no .git file, so no target.
        let selfc = temp.path().join("selfc");
        std::fs::create_dir_all(&selfc).unwrap();
        let st = Command::new("git")
            .current_dir(&selfc)
            .args(["init", "-b", "main"])
            .status()
            .unwrap();
        assert!(st.success());
        assert!(worktree_gitdir_target(&selfc).is_none());
    }

    #[test]
    fn test_expected_worktree_roots_accepts_reposync_roots_layout() {
        let temp = tempdir().unwrap();
        let workspace_root = temp.path().join("workspace");
        let repos_root = temp.path().join("repos");
        let roots_proj = workspace_root.join(".roots").join("project-a");
        let roots_git_wt = roots_proj.join(".git").join("worktrees").join("job123");
        let roots_sha_wt = roots_proj.join(".worktrees").join("deadbeef");
        std::fs::create_dir_all(&roots_git_wt).unwrap();
        std::fs::create_dir_all(&roots_sha_wt).unwrap();
        std::fs::write(
            roots_sha_wt.join(".git"),
            format!(
                "gitdir: {}\n",
                roots_proj
                    .join(".git")
                    .join("worktrees")
                    .join("deadbeef")
                    .display()
            ),
        )
        .unwrap();
        std::os::unix::fs::symlink(
            ".roots/project-a/.worktrees/deadbeef",
            workspace_root.join("project-a"),
        )
        .unwrap();

        let wt = workspace_root
            .join(".agent-jobs")
            .join("project-a")
            .join("job123");
        std::fs::create_dir_all(&wt).unwrap();
        std::fs::write(
            wt.join(".git"),
            format!("gitdir: {}\n", roots_git_wt.display()),
        )
        .unwrap();

        let config = crate::core::config::Config {
            workspace_root,
            repos_root,
            ..Default::default()
        };
        let allowed = expected_worktree_roots(&config, "project-a");
        worktree_gitdir_in_expected_roots(&wt, &allowed).expect(
            "worktree attached to /workspace/.roots/<project>/.git/worktrees/<id> must be accepted",
        );
    }

    #[test]
    fn test_worktree_git_command_wraps_the_job_sandbox() {
        let tmp = tempdir().unwrap();
        let policy_path = tmp.path().join("job1.policy.json");
        std::fs::write(&policy_path, b"{}").unwrap();
        let wt = tmp.path().join("wt");
        std::fs::create_dir_all(&wt).unwrap();

        let cmd = worktree_git_command(Some(&policy_path), &wt).unwrap();
        // The launcher is the agent binary (or the test override under
        // test-hooks) running its sandbox-exec subcommand; the git
        // invocation starts after the `--` separator.
        assert!(
            std::path::Path::new(cmd.get_program()).is_file(),
            "the launcher must be an existing binary: {:?}",
            cmd.get_program()
        );
        let args: Vec<String> = cmd
            .get_args()
            .map(|a| a.to_string_lossy().into_owned())
            .collect();
        let argv: Vec<&str> = args.iter().map(|s| s.as_str()).collect();
        let expected_policy = policy_path.to_string_lossy().into_owned();
        assert_eq!(
            &argv[..6],
            &[
                "sandbox-exec",
                "--policy",
                &expected_policy,
                "--helper",
                "--",
                "git"
            ],
            "argv shape: {args:?}"
        );
        // The hardening -c flags are git's own arguments: they must come
        // AFTER the git program name, not the launcher.
        let git_pos = args.iter().position(|a| a == "git").unwrap();
        assert!(
            args[git_pos + 1..]
                .windows(2)
                .any(|w| w[0] == "-c" && w[1] == "core.hooksPath=/dev/null"),
            "the hooks hardening must follow git: {args:?}"
        );
        // The worktree is passed with -C (the caller appends the
        // subcommand after it).
        let c_pos = args.iter().position(|a| a == "-C").unwrap();
        assert_eq!(args[c_pos + 1], wt.to_string_lossy(), "{args:?}");
        // The hardening environment is set on the launcher; the job policy
        // allows exactly these names, so they survive the env filter.
        let env: Vec<(String, String)> = cmd
            .get_envs()
            .filter_map(|(k, v)| {
                Some((
                    k.to_string_lossy().into_owned(),
                    v?.to_string_lossy().into_owned(),
                ))
            })
            .collect();
        for (k, v) in [
            ("GIT_CONFIG_GLOBAL", "/dev/null"),
            ("GIT_CONFIG_SYSTEM", "/dev/null"),
            ("GIT_TERMINAL_PROMPT", "0"),
        ] {
            assert!(
                env.iter().any(|(ek, ev)| ek == k && ev == v),
                "env {k}={v} must be set on the launcher: {env:?}"
            );
        }
    }

    #[test]
    fn test_worktree_git_command_plain_when_no_policy() {
        // Without a policy the worktree is not job-writable (or predates the
        // job): a plain hardened git, no sandbox wrapper.
        let wt = Path::new("/tmp/whatever-wt");
        let cmd = worktree_git_command(None, wt).unwrap();
        assert_eq!(cmd.get_program(), "git");
        let args: Vec<String> = cmd
            .get_args()
            .map(|a| a.to_string_lossy().into_owned())
            .collect();
        assert!(
            args.windows(2)
                .any(|w| w[0] == "-c" && w[1] == "core.hooksPath=/dev/null"),
            "the hardening flags must be present: {args:?}"
        );
        let c_pos = args.iter().position(|a| a == "-C").unwrap();
        assert_eq!(args[c_pos + 1], "/tmp/whatever-wt", "{args:?}");
    }

    #[test]
    fn test_worktree_git_command_fails_closed_on_missing_policy() {
        // A policy path that does not exist is a hard error: the command
        // must never fall back to running unsandboxed.
        let err = worktree_git_command(
            Some(Path::new("/tmp/no-such-job-policy.json")),
            Path::new("/tmp/wt"),
        )
        .unwrap_err();
        assert!(
            err.to_string()
                .contains("must never run without the job sandbox"),
            "fail-closed message: {err}"
        );
    }

    #[test]
    fn test_job_policy_path_shape() {
        assert_eq!(
            job_policy_path(Path::new("/state"), "job42"),
            PathBuf::from("/state/logs/job42.policy.json")
        );
    }

    // The defense 1b adds, proven end to end: a clean filter planted in a
    // config git must read (the linked worktree's own gitdir config, part of
    // the repository) executes a program when the worker commits the
    // job's worktree. With the job's policy the commit's git runs in the
    // job sandbox, so the planted program sees the sandbox's filtered
    // environment (no worker credentials); without a policy it runs at
    // worker privilege and sees them. The pinned GIT_CONFIG_GLOBAL/SYSTEM
    // do not neutralise this vector (the worktree gitdir config is repo
    // scope, not user/system scope) -- the sandbox does.
    #[test]
    fn test_planted_filter_runs_in_the_job_sandbox_not_at_worker_privilege() {
        // The test body touches the process-global KUBEADP_SANDBOX_LAUNCHER
        // variable (and removes it); serialize against the other launcher
        // tests for the whole body.
        let _launcher_guard = super::test_support::launcher_guard();
        const TOKEN_VAR: &str = "KUBEADP_GIT_TOKEN_77";
        const TOKEN_VALUE: &str = "plant-test-token-77";

        let temp_dir = tempdir().unwrap();
        let state_dir = temp_dir.path().join("state");
        let ws_dir = temp_dir.path().join("ws");
        let repo_dir = ws_dir.join("myrepo");
        std::fs::create_dir_all(&state_dir).unwrap();
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);

        let plant = |wt: &Path, job_id: &str| {
            create_worktree(&repo_dir, wt, &format!("job/{job_id}"), "main").unwrap();
            let run_git = |dir: &Path, args: &[&str]| {
                let status = Command::new("git")
                    .current_dir(dir)
                    .args(args)
                    .status()
                    .expect("execute git command");
                assert!(status.success());
            };
            // The planted clean filter: dumps its environment to a marker
            // file in the worktree, then passes the content through.
            let marker = wt.join("plant-env.txt");
            let script = wt.join("plant-filter.sh");
            std::fs::write(
                &script,
                format!(
                    "#!/bin/sh\nenv > {marker}\ncat\n",
                    marker = marker.display()
                ),
            )
            .unwrap();
            use std::os::unix::fs::PermissionsExt;
            std::fs::set_permissions(&script, std::fs::Permissions::from_mode(0o755)).unwrap();
            // The filter definition lands in the linked worktree's own gitdir
            // config (<repo>/.git/worktrees/<entry>/config): repo scope, read
            // by every git command in the worktree, and NOT reachable by the
            // pinned GIT_CONFIG_GLOBAL/SYSTEM.
            run_git(
                wt,
                &["config", "filter.plant.clean", script.to_str().unwrap()],
            );
            std::fs::write(wt.join(".gitattributes"), "plant.txt filter=plant\n").unwrap();
            std::fs::write(wt.join("plant.txt"), "plant data\n").unwrap();
            marker
        };

        std::env::set_var(TOKEN_VAR, TOKEN_VALUE);
        // Case 1 runs the commit through the job sandbox: the harness is not
        // the agent binary, so point the launcher at the built one.
        std::env::set_var(
            "KUBEADP_SANDBOX_LAUNCHER",
            super::test_support::agent_binary_for_tests(),
        );

        // Case 1: the worker commits the job's worktree with the job's
        // policy (the production path since 1b). The planted filter runs,
        // but inside the job sandbox: its environment is the policy's
        // filtered environment, which does not carry the worker's git
        // credential.
        let wt = ws_dir.join("wt_plant_sandboxed");
        let marker = plant(&wt, "plantjob");
        let mut policy =
            crate::sandbox::SandboxPolicy::for_job("plantjob", &wt, None, None, Some(vec![]));
        // The commit writes the index and objects into the repository.
        policy.rw.push(repo_dir.clone());
        let log_dir = crate::core::job::JobMetadata::log_dir(&state_dir);
        std::fs::create_dir_all(&log_dir).unwrap();
        let policy_path = job_policy_path(&state_dir, "plantjob");
        crate::sandbox::SandboxPolicy::write_policy_file(&policy, &policy_path).unwrap();

        let committed =
            commit_uncommitted_changes(&wt, "plantjob", "planted", Some(&policy_path), None)
                .unwrap();
        assert!(committed, "the sandboxed commit must succeed");
        assert!(
            marker.exists(),
            "the planted filter must have run (it is the only writer of the marker)"
        );
        let env_dump = std::fs::read_to_string(&marker).unwrap();
        assert!(
            env_dump.contains("PATH="),
            "the filter must have run with a real environment"
        );
        assert!(
            !env_dump.contains(TOKEN_VALUE),
            "the planted program in the job sandbox must not see the worker's git credential"
        );

        // Case 2 (the vulnerability the fix closes): the same planted
        // worktree committed WITHOUT a policy (worker privilege, as before
        // 1b). The planted filter sees the worker's full environment.
        let wt2 = ws_dir.join("wt_plant_plain");
        let marker2 = plant(&wt2, "plantjob2");
        let committed2 =
            commit_uncommitted_changes(&wt2, "plantjob2", "planted", None, None).unwrap();
        assert!(committed2, "the plain commit must succeed");
        assert!(marker2.exists(), "the planted filter must have run");
        let env_dump2 = std::fs::read_to_string(&marker2).unwrap();
        assert!(
            env_dump2.contains(TOKEN_VALUE),
            "at worker privilege the planted program sees the worker's git credential"
        );

        std::env::remove_var(TOKEN_VAR);
        std::env::remove_var("KUBEADP_SANDBOX_LAUNCHER");
    }

    /// A starting job has no commits on top of its base: its `HEAD` resolves
    /// to the base commit itself, so `git log base..HEAD` is empty by
    /// construction, and the status must not spawn the sandboxed git call
    /// just to learn that (with a few jobs starting at once on a loaded node,
    /// that spawn is what pushed the operator's 10 s job poll past its
    /// deadline). A job that committed must still go through the sandboxed
    /// call, since the worktree's gitdir is job-writable; for a non-settled
    /// job the status never waits on it.
    #[test]
    fn test_starting_job_status_skips_the_sandboxed_git_call() {
        // The test body touches the process-global KUBEADP_SANDBOX_LAUNCHER
        // variable (and removes it); serialize against the other launcher
        // tests for the whole body.
        let _launcher_guard = super::test_support::launcher_guard();

        let temp_dir = tempdir().unwrap();
        let state_dir = temp_dir.path().join("state");
        let ws_dir = temp_dir.path().join("ws");
        let repo_dir = ws_dir.join("commitrepo");
        std::fs::create_dir_all(&state_dir).unwrap();
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);

        // Fake launcher: records that a sandboxed git call was spawned. It
        // runs no git and prints no commit list.
        let marker = temp_dir.path().join("sandboxed-git-spawned");
        let launcher = temp_dir.path().join("fake-launcher.sh");
        std::fs::write(
            &launcher,
            format!("#!/bin/sh\ntouch {}\n", marker.display()),
        )
        .unwrap();
        use std::os::unix::fs::PermissionsExt;
        std::fs::set_permissions(&launcher, std::fs::Permissions::from_mode(0o755)).unwrap();
        std::env::set_var("KUBEADP_SANDBOX_LAUNCHER", &launcher);

        // A starting job: a fresh worktree with no commits of its own
        // (HEAD == base). Its status must answer without spawning the
        // sandboxed git.
        let wt = ws_dir.join("wt_starting");
        let base = create_worktree(&repo_dir, &wt, "job/starting-a", "main").unwrap();
        let policy = super::test_support::write_job_policy_file_for_tests(
            &state_dir,
            "starting-a",
            &wt,
            Some(&repo_dir),
        );
        let commits =
            worktree_job_commits(&wt, &base, Some(&policy), &repo_dir, "starting-a", false);
        assert!(
            commits.is_empty(),
            "a starting job has no commits: {commits:?}"
        );
        assert!(
            !marker.exists(),
            "the status of a starting job must not spawn the sandboxed git call"
        );

        // A job that committed: the sandboxed call must still happen, and a
        // non-settled job never waits on it -- the first answer is the last
        // known commits (none yet).
        let wt2 = ws_dir.join("wt_committed");
        let base2 = create_worktree(&repo_dir, &wt2, "job/committed-b", "main").unwrap();
        std::fs::write(wt2.join("output.txt"), "job output\n").unwrap();
        let run_git = |args: &[&str]| {
            let status = Command::new("git")
                .current_dir(&wt2)
                .args(args)
                .status()
                .expect("execute git command");
            assert!(status.success());
        };
        run_git(&["add", "output.txt"]);
        run_git(&["commit", "-m", "job commit"]);
        let policy2 = super::test_support::write_job_policy_file_for_tests(
            &state_dir,
            "committed-b",
            &wt2,
            Some(&repo_dir),
        );
        let first = worktree_job_commits(
            &wt2,
            &base2,
            Some(&policy2),
            &repo_dir,
            "committed-b",
            false,
        );
        assert!(
            first.is_empty(),
            "a non-settled job must not wait for the sandboxed git call: {first:?}"
        );
        // The sandboxed call still happens, in the background of the status.
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(10);
        while !marker.exists() {
            assert!(
                std::time::Instant::now() < deadline,
                "the sandboxed git call of a committed job never happened"
            );
            std::thread::sleep(std::time::Duration::from_millis(100));
        }

        std::env::remove_var("KUBEADP_SANDBOX_LAUNCHER");
    }

    /// The HEAD probe against REAL git worktrees: git keeps a linked
    /// worktree's branch ref in the repository's shared (common) ref store,
    /// not in the worktree's own gitdir, and the files it resolves are
    /// exactly the ones a sandboxed `git` reads. The probe must match
    /// `git rev-parse HEAD` in every shape: loose refs, packed refs, a new
    /// commit, and a detached HEAD.
    #[test]
    fn test_worktree_head_commit_follows_real_git_worktrees() {
        let temp = tempdir().unwrap();
        let repo = temp.path().join("repo.git");
        let ws = temp.path().join("ws");
        std::fs::create_dir_all(&repo).unwrap();
        std::fs::create_dir_all(&ws).unwrap();
        init_test_git_repo(&repo);

        let git_in = |dir: &Path, args: &[&str]| {
            let out = Command::new("git")
                .current_dir(dir)
                .args(args)
                .output()
                .unwrap();
            assert!(
                out.status.success(),
                "git {args:?} in {dir:?}: {}",
                String::from_utf8_lossy(&out.stderr)
            );
            out
        };
        let rev = |dir: &Path| -> String {
            String::from_utf8(git_in(dir, &["rev-parse", "HEAD"]).stdout)
                .unwrap()
                .trim()
                .to_string()
        };

        // A linked worktree: its branch ref lives in the repository's common
        // ref store, while the worktree's own gitdir only holds HEAD and
        // `commondir`.
        let wt = ws.join("loose");
        create_worktree(&repo, &wt, "job/loose", "main").unwrap();
        assert_eq!(worktree_head_commit(&wt, &repo), Some(rev(&wt)));

        // After `git pack-refs --all` the ref exists only in the common
        // packed-refs.
        git_in(&repo, &["pack-refs", "--all"]);
        assert_eq!(worktree_head_commit(&wt, &repo), Some(rev(&wt)));

        // A commit in the worktree moves the (loose again) ref.
        std::fs::write(wt.join("more.txt"), "more\n").unwrap();
        git_in(&wt, &["add", "more.txt"]);
        git_in(&wt, &["commit", "-q", "-m", "worktree commit"]);
        assert_eq!(worktree_head_commit(&wt, &repo), Some(rev(&wt)));

        // A detached HEAD keeps the raw SHA in the worktree's own gitdir.
        let wt2 = ws.join("detached");
        let tip = rev(&wt);
        git_in(
            &repo,
            &["worktree", "add", "--detach", wt2.to_str().unwrap(), &tip],
        );
        assert_eq!(worktree_head_commit(&wt2, &repo), Some(rev(&wt2)));
    }

    /// A worktree's git files sit in a folder a job can write, and the daemon
    /// reads them on every status poll: a FIFO named `HEAD` must not block
    /// the reader, a planted pointer outside the job's repository must not be
    /// trusted, and planted ref names or oversized files must not leak or
    /// fill memory. All of these degrade to `None` (the caller falls back to
    /// the sandboxed git call) without waiting.
    #[test]
    fn test_worktree_head_commit_refuses_hostile_git_files() {
        let temp = tempdir().unwrap();
        let repo = temp.path().join("repo.git");
        let ws = temp.path().join("ws");
        std::fs::create_dir_all(&repo).unwrap();
        std::fs::create_dir_all(&ws).unwrap();
        init_test_git_repo(&repo);

        let wt = ws.join("hostile");
        create_worktree(&repo, &wt, "job/hostile", "main").unwrap();

        // A FIFO named HEAD: a plain read would block until a writer opens
        // it. The probe must notice (and report None) instead of waiting. Run
        // it in another thread so a regressed, blocking probe fails this
        // test instead of hanging the whole suite.
        let pointer = std::fs::read_to_string(wt.join(".git")).unwrap();
        let gitdir = PathBuf::from(pointer.trim().strip_prefix("gitdir:").unwrap().trim());
        std::fs::remove_file(gitdir.join("HEAD")).unwrap();
        let fifo = gitdir.join("HEAD");
        unsafe {
            assert_eq!(
                libc::mkfifo(
                    std::ffi::CString::new(fifo.to_str().unwrap())
                        .unwrap()
                        .as_ptr(),
                    0o644
                ),
                0,
                "mkfifo"
            );
        }
        let (tx, rx) = std::sync::mpsc::channel();
        {
            let wt = wt.clone();
            let repo = repo.clone();
            std::thread::spawn(move || {
                let _ = tx.send(worktree_head_commit(&wt, &repo));
            });
        }
        let started = std::time::Instant::now();
        match rx.recv_timeout(std::time::Duration::from_secs(1)) {
            Ok(None) => {}
            Ok(Some(sha)) => panic!("a FIFO named HEAD resolved to {sha}"),
            Err(_) => panic!("reading a FIFO named HEAD blocked the worker"),
        }
        assert!(
            started.elapsed() < std::time::Duration::from_secs(1),
            "the HEAD probe of a FIFO must answer at once"
        );

        // A planted `.git` pointer outside the job's repository is not
        // trusted, no matter how valid its files look.
        let outside = temp.path().join("outside-gitdir");
        std::fs::create_dir_all(&outside).unwrap();
        std::fs::write(
            outside.join("HEAD"),
            "0123456789abcdef0123456789abcdef01234567\n",
        )
        .unwrap();
        std::fs::write(wt.join(".git"), format!("gitdir: {}\n", outside.display())).unwrap();
        assert_eq!(worktree_head_commit(&wt, &repo), None);

        // Inside the repository, a planted symref with a traversal in the
        // name must not read outside the ref store. The worktree's own
        // gitdir (not a path guessed next to the repository) carries the
        // planted HEAD.
        std::fs::remove_file(gitdir.join("HEAD")).unwrap();
        std::fs::write(gitdir.join("HEAD"), "ref: ../../evil\n").unwrap();
        std::fs::write(wt.join(".git"), format!("gitdir: {}\n", gitdir.display())).unwrap();
        assert_eq!(worktree_head_commit(&wt, &repo), None);

        // A HEAD larger than the bounded read degrades to None.
        std::fs::write(gitdir.join("HEAD"), vec![b'0'; 4097]).unwrap();
        assert_eq!(worktree_head_commit(&wt, &repo), None);

        // A symlinked HEAD is not a regular file: None.
        std::fs::remove_file(gitdir.join("HEAD")).unwrap();
        std::os::unix::fs::symlink(temp.path().join("elsewhere"), gitdir.join("HEAD")).unwrap();
        assert_eq!(worktree_head_commit(&wt, &repo), None);
    }

    /// The dirty check (`is_worktree_dirty`, the `git status` gc/clean run)
    /// executes the clean filter for stat-changed files, so it must run in the
    /// owning run's sandbox. A planted clean filter in the job worktree's gitdir
    /// therefore sees the filtered environment (no worker git credential) in the
    /// sandboxed check, and the worker's full environment in the plain control.
    #[test]
    fn test_is_worktree_dirty_planted_filter_runs_in_the_job_sandbox() {
        // The test body touches the process-global KUBEADP_SANDBOX_LAUNCHER
        // variable; serialize against the other launcher tests.
        let _launcher_guard = super::test_support::launcher_guard();
        const TOKEN_VAR: &str = "KUBEADP_GIT_TOKEN_78";
        const TOKEN_VALUE: &str = "plant-test-token-78";

        let temp_dir = tempdir().unwrap();
        let state_dir = temp_dir.path().join("state");
        let ws_dir = temp_dir.path().join("ws");
        let repo_dir = ws_dir.join("dirtyrepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);

        // Commit a tracked file, plant a clean filter on it, then modify it so
        // its stat changes and `git status`/`git diff` run the filter.
        let plant = |wt: &Path, job_id: &str| {
            create_worktree(&repo_dir, wt, &format!("job/{job_id}"), "main").unwrap();
            let run_git = |dir: &Path, args: &[&str]| {
                let status = Command::new("git")
                    .current_dir(dir)
                    .args(args)
                    .status()
                    .expect("execute git command");
                assert!(status.success());
            };
            std::fs::write(wt.join("tracked.txt"), "v1\n").unwrap();
            run_git(wt, &["add", "tracked.txt"]);
            run_git(wt, &["commit", "-m", "base", "--", "tracked.txt"]);
            let marker = wt.join("dirty-marker.txt");
            let script = wt.join("dirty-filter.sh");
            std::fs::write(
                &script,
                format!(
                    "#!/bin/sh\nenv > {marker}\ncat\n",
                    marker = marker.display()
                ),
            )
            .unwrap();
            use std::os::unix::fs::PermissionsExt;
            std::fs::set_permissions(&script, std::fs::Permissions::from_mode(0o755)).unwrap();
            run_git(
                wt,
                &["config", "filter.dirty.clean", script.to_str().unwrap()],
            );
            std::fs::write(wt.join(".gitattributes"), "tracked.txt filter=dirty\n").unwrap();
            std::fs::write(wt.join("tracked.txt"), "v2\n").unwrap();
            marker
        };

        std::env::set_var(TOKEN_VAR, TOKEN_VALUE);

        // Case 1 (sandboxed, the gc/clean path): the dirty check runs `git
        // status` in the job's sandbox; the planted filter's environment does
        // not carry the worker's git credential.
        let wt = ws_dir.join("wt_dirty_sandboxed");
        let marker = plant(&wt, "dirtyjob");
        let mut policy =
            crate::sandbox::SandboxPolicy::for_job("dirtyjob", &wt, None, None, Some(vec![]));
        policy.rw.push(repo_dir.clone());
        let log_dir = crate::core::job::JobMetadata::log_dir(&state_dir);
        std::fs::create_dir_all(&log_dir).unwrap();
        let policy_path = job_policy_path(&state_dir, "dirtyjob");
        crate::sandbox::SandboxPolicy::write_policy_file(&policy, &policy_path).unwrap();
        // Re-set the launcher right before the sandboxed call so a concurrent
        // test's cleanup cannot remove it in the gap (all such tests share one value).
        std::env::set_var(
            "KUBEADP_SANDBOX_LAUNCHER",
            super::test_support::agent_binary_for_tests(),
        );
        let dirty = is_worktree_dirty(&wt, Some(&policy_path)).unwrap();
        assert!(
            dirty,
            "the modified tracked file must make the worktree dirty"
        );
        let env_dump = std::fs::read_to_string(&marker).unwrap();
        assert!(
            env_dump.contains("PATH="),
            "the planted filter must have run"
        );
        assert!(
            !env_dump.contains(TOKEN_VALUE),
            "in the job sandbox the planted filter must not see the worker's git credential"
        );

        // Case 2 (control, worker privilege): the same check without a policy
        // lets the planted filter see the worker's full environment.
        let wt2 = ws_dir.join("wt_dirty_plain");
        let marker2 = plant(&wt2, "dirtyjob2");
        let dirty2 = is_worktree_dirty(&wt2, None).unwrap();
        assert!(dirty2, "the plain dirty check must still detect the change");
        let env_dump2 = std::fs::read_to_string(&marker2).unwrap();
        assert!(
            env_dump2.contains(TOKEN_VALUE),
            "at worker privilege the planted filter sees the worker's git credential"
        );

        std::env::remove_var(TOKEN_VAR);
        // Do not remove KUBEADP_SANDBOX_LAUNCHER: it is shared (one value for
        // all such tests) and removing it here could race another test's call.
    }

    /// A.5: measure the wall time of one job diff under the job sandbox so the
    /// gate log records it. Each sandboxed git call is one `sandbox-exec`; if a
    /// single job diff's calls total > 1s the worker must batch one request's
    /// git commands into ONE sandbox-exec. The test stays as a regression guard.
    #[test]
    fn diff_wall_time_measurement() {
        // The test body touches the process-global KUBEADP_SANDBOX_LAUNCHER
        // variable; serialize against the other launcher tests.
        let _launcher_guard = super::test_support::launcher_guard();
        let temp_dir = tempdir().unwrap();
        let state_dir = temp_dir.path().join("state");
        let ws_dir = temp_dir.path().join("ws");
        let repo_dir = ws_dir.join("timerepo");
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);
        let wt = ws_dir.join("wt_time");
        create_worktree(&repo_dir, &wt, "job/timejob", "main").unwrap();
        for i in 0..300 {
            std::fs::write(wt.join(format!("f{i:04}.txt")), format!("line {i}\n")).unwrap();
        }
        let commit = |wt: &Path| {
            let s = Command::new("git")
                .current_dir(wt)
                .args(["add", "-A"])
                .status()
                .unwrap();
            assert!(s.success());
            let s = Command::new("git")
                .current_dir(wt)
                .args(["commit", "-m", "base"])
                .status()
                .unwrap();
            assert!(s.success());
        };
        commit(&wt);
        for i in (0..300).step_by(3) {
            std::fs::write(
                wt.join(format!("f{i:04}.txt")),
                format!("line {i} edited\n"),
            )
            .unwrap();
        }

        let mut policy =
            crate::sandbox::SandboxPolicy::for_job("timejob", &wt, None, None, Some(vec![]));
        policy.rw.push(repo_dir.clone());
        let log_dir = crate::core::job::JobMetadata::log_dir(&state_dir);
        std::fs::create_dir_all(&log_dir).unwrap();
        let policy_path = job_policy_path(&state_dir, "timejob");
        crate::sandbox::SandboxPolicy::write_policy_file(&policy, &policy_path).unwrap();

        // With the launcher guard held for the whole body the variable need
        // only be set once.
        std::env::set_var(
            "KUBEADP_SANDBOX_LAUNCHER",
            super::test_support::agent_binary_for_tests(),
        );
        let mut total = std::time::Duration::ZERO;
        let mut best: u128 = u128::MAX;
        for _ in 0..5 {
            let t0 = std::time::Instant::now();
            let patch = worktree_carried_changes(&wt, Some(&policy_path)).unwrap();
            let d = t0.elapsed();
            total += d;
            if d.as_millis() < best {
                best = d.as_millis();
            }
            assert!(
                !patch.is_empty(),
                "the modified files must appear in the diff"
            );
        }
        eprintln!(
            "DIFF WALL TIME: 5 sandboxed `git diff HEAD` calls = {} ms total, best single call {} ms (avg {} ms/call)",
            total.as_millis(),
            best,
            total.as_millis() / 5
        );
    }

    #[test]
    fn test_sandboxed_commit_identity_resolves_from_config_and_token_stays_out() {
        // The worker resolves the job's git identity from its own
        // environment (GIT_CONFIG_* may carry tokens in other keys). The
        // resolved identity comes back as GIT_AUTHOR_*/GIT_COMMITTER_* env on
        // the sandboxed commit, but GIT_CONFIG_* itself never reaches the
        // sandbox: the header with a token must not be visible to the job.
        let _launcher_guard = super::test_support::launcher_guard();
        let temp_dir = tempdir().unwrap();
        let state_dir = temp_dir.path().join("state");
        let ws_dir = temp_dir.path().join("ws");
        let repo_dir = ws_dir.join("myrepo");
        std::fs::create_dir_all(&state_dir).unwrap();
        std::fs::create_dir_all(&repo_dir).unwrap();
        init_test_git_repo(&repo_dir);

        let plant = |wt: &Path, job_id: &str| {
            create_worktree(&repo_dir, wt, &format!("job/{job_id}"), "main").unwrap();
            let run_git = |dir: &Path, args: &[&str]| {
                let status = Command::new("git")
                    .current_dir(dir)
                    .args(args)
                    .status()
                    .expect("execute git command");
                assert!(status.success());
            };
            let marker = wt.join("plant-env.txt");
            let script = wt.join("plant-filter.sh");
            std::fs::write(
                &script,
                format!(
                    "#!/bin/sh\nenv >> {marker}\ncat\n",
                    marker = marker.display()
                ),
            )
            .unwrap();
            use std::os::unix::fs::PermissionsExt;
            std::fs::set_permissions(&script, std::fs::Permissions::from_mode(0o755)).unwrap();
            run_git(
                wt,
                &["config", "filter.plant.clean", script.to_str().unwrap()],
            );
            std::fs::write(wt.join(".gitattributes"), "plant.txt filter=plant\n").unwrap();
            std::fs::write(wt.join("plant.txt"), "plant data\n").unwrap();
            marker
        };

        // Identity lives in the worker environment via GIT_CONFIG_*; a second
        // key carries a token that must never reach the sandbox.
        const TOKEN: &str = "Authorization: Basic super-secret-token";
        // Serialize against the other env-mutating identity test.
        let _g = crate::core::git::GIT_ENV_LOCK
            .lock()
            .unwrap_or_else(|p| p.into_inner());
        std::env::set_var("GIT_CONFIG_COUNT", "3");
        std::env::set_var("GIT_CONFIG_KEY_0", "user.name");
        std::env::set_var("GIT_CONFIG_VALUE_0", "Blackbox Tree");
        std::env::set_var("GIT_CONFIG_KEY_1", "user.email");
        std::env::set_var("GIT_CONFIG_VALUE_1", "tree@example.com");
        std::env::set_var("GIT_CONFIG_KEY_2", "http.extraheader");
        std::env::set_var("GIT_CONFIG_VALUE_2", TOKEN);
        std::env::set_var(
            "KUBEADP_SANDBOX_LAUNCHER",
            super::test_support::agent_binary_for_tests(),
        );

        let identity = resolve_commit_identity(&state_dir).unwrap();
        assert_eq!(
            (
                identity.author_name.as_deref(),
                identity.author_email.as_deref()
            ),
            (Some("Blackbox Tree"), Some("tree@example.com")),
            "the worker must resolve name and email from GIT_CONFIG_*"
        );

        let wt = ws_dir.join("wt_ident_sandboxed");
        let marker = plant(&wt, "identjob");
        let mut policy =
            crate::sandbox::SandboxPolicy::for_job("identjob", &wt, None, None, Some(vec![]));
        policy.rw.push(repo_dir.clone());
        let log_dir = crate::core::job::JobMetadata::log_dir(&state_dir);
        std::fs::create_dir_all(&log_dir).unwrap();
        let policy_path = job_policy_path(&state_dir, "identjob");
        crate::sandbox::SandboxPolicy::write_policy_file(&policy, &policy_path).unwrap();

        let committed = commit_uncommitted_changes(
            &wt,
            "identjob",
            "planted",
            Some(&policy_path),
            Some(&identity),
        )
        .unwrap();
        assert!(committed, "the sandboxed commit must succeed");
        assert!(marker.exists(), "the planted filter must have run");
        let env_dump = std::fs::read_to_string(&marker).unwrap();
        let log = Command::new("git")
            .current_dir(&wt)
            .args(["log", "-1", "--format=%an <%ae> %cn <%ce>"])
            .output()
            .unwrap();
        assert_eq!(
            String::from_utf8_lossy(&log.stdout).trim(),
            "Blackbox Tree <tree@example.com> Blackbox Tree <tree@example.com>"
        );
        assert!(
            !env_dump.contains(TOKEN),
            "the GIT_CONFIG_* header with a token must not reach the sandboxed commit"
        );
        assert!(
            !env_dump.contains("GIT_CONFIG_COUNT"),
            "GIT_CONFIG_* must never be passed into the sandboxed commit"
        );

        for var in [
            "GIT_CONFIG_COUNT",
            "GIT_CONFIG_KEY_0",
            "GIT_CONFIG_VALUE_0",
            "GIT_CONFIG_KEY_1",
            "GIT_CONFIG_VALUE_1",
            "GIT_CONFIG_KEY_2",
            "GIT_CONFIG_VALUE_2",
        ] {
            std::env::remove_var(var);
        }
    }
}
