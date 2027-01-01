// Copyright Contributors to the kubeadp project

//! Bubblewrap mount plan (consolidation).
//!
//! Builds the `bwrap(1)` command line that produces, inside a user namespace,
//! the same isolation the sandbox used to build by hand: the whole pod
//! filesystem visible read-only (default-deny for writes), per-policy writable
//! paths re-opened read-write, hidden directories overmounted by empty tmpfs
//! and hidden files replaced by `/dev/null`, a fresh shared `/tmp` and
//! `/dev/shm`, and read-only bind mounts for `ro_binds`.
//!
//! The plan is computed as a pure function of the policy and the derived roots
//! (no syscalls), so it is unit-testable hermetically; the argv builder turns a
//! plan into the exact `bwrap` argument list in mount order. The launcher then
//! execs that list with the in-namespace second stage as the program.

use std::path::{Path, PathBuf};

use super::policy::{RoBind, SandboxPolicy};

/// A read-only source -> destination bind (`mountPath` per-run credentials).
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct RoBindSpec {
    pub source: PathBuf,
    pub dest: PathBuf,
}

/// A hidden directory and the policy paths that must stay visible through the
/// empty-tmpfs overmount (its rw / shared_rw / ro children).
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct HideSpec {
    pub target: PathBuf,
    /// Paths (host paths) that are re-bound under `target` after the overmount.
    pub preserved: Vec<Preserved>,
}

/// A single path kept visible through a hide, with its access mode.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Preserved {
    pub path: PathBuf,
    pub writable: bool,
}

/// The pure, derived mount decisions for one sandbox run.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct BwrapPlan {
    /// The private tmp path (fresh tmpfs when it is not `/`), if any.
    pub private_tmp: Option<PathBuf>,
    /// Every writable policy path (rw + shared_rw), deduped shallowest-first,
    /// excluding `/tmp` itself and any path under a hide (those are bound back
    /// by the hide, not here).
    pub writable: Vec<PathBuf>,
    /// Read-only policy paths that live under the (fresh) shared `/tmp` and so
    /// must be re-exposed read-only after `/tmp` is overmounted.
    pub tmp_ro: Vec<PathBuf>,
    /// Explicit read-only source -> dest binds.
    pub ro_binds: Vec<RoBindSpec>,
    /// Hidden directories (empty tmpfs overmount) with preserved children.
    pub hides: Vec<HideSpec>,
    /// Hidden regular files / symlinks-to-files, replaced by a `/dev/null` bind.
    pub file_hides: Vec<PathBuf>,
}

/// Namespace and feature options for starting bwrap for this run.
#[derive(Debug, Clone)]
pub struct BwrapOpts {
    /// Unshare a new user namespace (only when the launcher has not already).
    pub unshare_user: bool,
    pub unshare_pid: bool,
    pub unshare_ipc: bool,
    pub unshare_uts: bool,
    pub unshare_net: bool,
    /// Mount a fresh `/proc` (userns backends only; Kata refuses a fresh proc).
    pub fresh_proc: bool,
    /// Duplicate contents of this fd into the private tmp as the secret
    /// (bwrap's `--file`); `None` writes no secret.
    pub secret_fd: Option<i32>,
    /// Destination of the secret, relative to the private tmp (eg `secret`).
    pub secret_dest: Option<String>,
    /// Bind user-owned copies of the ssh client config over the originals.
    pub ssh: Option<Vec<(PathBuf, PathBuf)>>,
    /// Write the contents of this fd into the sandbox at `dest` (bwrap's
    /// `--file`, mode 0400): the transformed policy file handed to the in-sandbox
    /// second stage. Emitted in the secret phase, after the private tmp `--dir`,
    /// so a `dest` under the private tmp persists after the final `--ro-bind / /`.
    pub policy_file: Option<(i32, PathBuf)>,
    /// Bind the host-side relay socket (or any host path) to `dest` inside the
    /// sandbox (bwrap's `--bind`), after the private tmp `--dir` has created the
    /// target and before the final `--ro-bind / /`.
    pub relay_socket: Option<(PathBuf, PathBuf)>,
}

impl Default for BwrapOpts {
    fn default() -> Self {
        Self {
            unshare_user: true,
            unshare_pid: true,
            unshare_ipc: true,
            unshare_uts: true,
            unshare_net: false,
            fresh_proc: true,
            secret_fd: None,
            secret_dest: None,
            ssh: None,
            policy_file: None,
            relay_socket: None,
        }
    }
}

/// The private tmpfs size/mode option used for `/tmp` and the private tmp.
pub const AGENT_TMP_OPTS: &str = "size=64m,mode=0700";
/// The private `/dev/shm` tmpfs options.
pub const SHM_PRIVATE_OPTS: &str = "size=64m,mode=0700";
/// The fresh tmpfs placed over the per-run `mountPath` credentials directory.
pub const RUN_CREDENTIALS_TMP_OPTS: &str = "size=64k,mode=0755";

/// Returns true when `path` is strictly under any of `hide` targets (normalized
/// targets, so lengths match the computed hide set).
fn under_any_hide(path: &Path, hides: &[HideSpec]) -> bool {
    hides
        .iter()
        .any(|h| path.starts_with(&h.target) && path != h.target && path != Path::new("/"))
}

/// Computes the pure mount plan from the policy and the derived roots.
///
/// Mirrors the invariants of the hand-built plan: a hidden path that is also a
/// policy path the agent must keep (rw / shared_rw / ro) is not hidden; paths
/// preserved through a hide keep their writable/read-only mode; nested writable
/// paths are re-opened shallowest-first.
pub fn bwrap_plan(
    policy: &SandboxPolicy,
    state_root: &Path,
    jobs_root: &Path,
    repos_root: &Path,
) -> BwrapPlan {
    let private_tmp = policy.private_tmp_path();
    let norm = |p: &Path| policy.normalize_policy_path(p, private_tmp.as_deref());

    // 1. Every writable policy path (rw + shared_rw), normalized and deduped.
    let writable_sources: std::collections::HashSet<PathBuf> = policy
        .rw
        .iter()
        .chain(policy.shared_rw.iter())
        .map(|p| norm(p))
        .collect();

    // 2. Hides: policy hide + derived roots, each with its preserved children.
    let mut hide_targets: Vec<PathBuf> = policy.hide.clone();
    for cand in [state_root, jobs_root, repos_root] {
        if !hide_targets.iter().any(|h| h == cand) {
            hide_targets.push(cand.to_path_buf());
        }
    }
    let mut hides: Vec<HideSpec> = Vec::new();
    let mut file_hides: Vec<PathBuf> = Vec::new();
    for hide in &hide_targets {
        let hide_real = norm(hide);
        let equals_hide = policy
            .rw
            .iter()
            .chain(policy.shared_rw.iter())
            .chain(policy.ro.iter())
            .any(|p| norm(p) == hide_real);
        if equals_hide {
            continue;
        }
        // Distinguish a hidden regular file (bind /dev/null) from a directory
        // (overmount with empty tmpfs). A path that does not exist is treated as
        // a directory (bwrap creates the mountpoint).
        let is_file = hide_real.is_file();
        if is_file {
            file_hides.push(hide_real.clone());
            continue;
        }
        let mut preserved: Vec<Preserved> = Vec::new();
        let mut seen = std::collections::HashSet::new();
        // Stable order: rw, then shared_rw, then ro.
        for p in policy
            .rw
            .iter()
            .chain(policy.shared_rw.iter())
            .chain(policy.ro.iter())
        {
            let real = norm(p);
            if let Ok(rel) = real.strip_prefix(&hide_real) {
                if !rel.as_os_str().is_empty() && seen.insert(real.clone()) {
                    let writable = writable_sources.contains(&real);
                    preserved.push(Preserved {
                        path: real.clone(),
                        writable,
                    });
                }
            }
        }
        hides.push(HideSpec {
            target: hide_real.clone(),
            preserved,
        });
    }

    // 3. The writable re-open list: rw + shared_rw, excluding /tmp itself and
    //    any path under a hide (the hide preserves those).
    let mut writable: Vec<PathBuf> = Vec::new();
    for p in policy.rw.iter().chain(policy.shared_rw.iter()) {
        let r = norm(p);
        if r == Path::new("/tmp") || writable.contains(&r) {
            continue;
        }
        writable.push(r);
    }
    writable.sort_by_key(|p| p.components().count());
    writable.retain(|p| !under_any_hide(p, &hides));

    // 4. Read-only policy paths under the fresh /tmp that must be re-exposed.
    let mut tmp_ro: Vec<PathBuf> = Vec::new();
    for p in policy.ro.iter() {
        let r = norm(p);
        if r == Path::new("/tmp") || r == Path::new("/") {
            continue;
        }
        if r.starts_with(Path::new("/tmp"))
            && private_tmp.as_ref() != Some(&r)
            && !tmp_ro.contains(&r)
        {
            tmp_ro.push(r);
        }
    }
    tmp_ro.sort();
    tmp_ro.retain(|p| !under_any_hide(p, &hides));

    // 5. ro_binds, normalized to the spec form this module emits.
    let ro_binds: Vec<RoBindSpec> = policy
        .ro_binds
        .iter()
        .map(|b: &RoBind| RoBindSpec {
            source: b.source.clone(),
            dest: b.dest.clone(),
        })
        .collect();

    BwrapPlan {
        private_tmp,
        writable,
        tmp_ro,
        ro_binds,
        hides,
        file_hides,
    }
}

/// Builds the full `bwrap` argument list (without the trailing program)
/// from a plan and start options, in mount order.
pub fn bwrap_argv(plan: &BwrapPlan, opts: &BwrapOpts) -> Vec<String> {
    let mut a: Vec<String> = Vec::new();

    // --- namespace setup ------------------------------------------------
    if opts.unshare_user {
        a.push("--unshare-user".into());
    }
    if opts.unshare_pid {
        a.push("--unshare-pid".into());
        // With --unshare-pid the exec'd program becomes PID 1 in the new PID
        // namespace directly (bwrap does not fork its own init), while a
        // separate monitor process reaps it and propagates its exit status.
        a.push("--as-pid-1".into());
    }
    if opts.unshare_ipc {
        a.push("--unshare-ipc".into());
    }
    if opts.unshare_uts {
        a.push("--unshare-uts".into());
    }
    if opts.unshare_net {
        a.push("--unshare-net".into());
    }
    a.push("--die-with-parent".into());

    // --- fresh mounts that may create directories while the root is writable
    a.push("--tmpfs".into());
    a.push("/tmp".into());
    a.push("--tmpfs".into());
    a.push("/dev/shm".into());
    if let Some(pt) = plan.private_tmp.as_ref() {
        if pt != Path::new("/tmp") {
            a.push("--perms".into());
            a.push("0700".into());
            a.push("--dir".into());
            a.push(pt.to_string_lossy().into_owned());
        }
    }
    // The per-run mountPath credentials directory gets a fresh, small tmpfs.
    let needs_credentials = plan
        .ro_binds
        .iter()
        .any(|b| b.dest.starts_with(super::policy::RUN_CREDENTIALS_DIR));
    if needs_credentials {
        a.push("--tmpfs".into());
        a.push(super::policy::RUN_CREDENTIALS_DIR.into());
    }

    // --- re-expose the preserved children of each hide -------------------
    // (before the whole-tree read-only lock so the binds mount read-write)
    for hide in &plan.hides {
        for pre in &hide.preserved {
            if pre.writable {
                a.push("--bind".into());
            } else {
                a.push("--ro-bind".into());
            }
            let s = pre.path.to_string_lossy().into_owned();
            a.push(s.clone());
            a.push(s);
        }
    }

    // --- writable policy paths, shallowest-first -------------------------
    for p in &plan.writable {
        if p == Path::new("/") {
            continue;
        }
        let s = p.to_string_lossy().into_owned();
        a.push("--bind".into());
        a.push(s.clone());
        a.push(s);
    }

    // --- read-only policy paths under the fresh /tmp ---------------------
    for p in &plan.tmp_ro {
        let s = p.to_string_lossy().into_owned();
        a.push("--ro-bind".into());
        a.push(s.clone());
        a.push(s);
    }

    // --- ro_binds (mountPath credentials) --------------------------------
    for b in &plan.ro_binds {
        let src = b.source.to_string_lossy().into_owned();
        let dest = b.dest.to_string_lossy().into_owned();
        a.push("--ro-bind".into());
        a.push(src);
        a.push(dest);
    }

    // --- ssh client config user-owned copies -----------------------------
    if let Some(pairs) = opts.ssh.as_ref() {
        for (src, dest) in pairs {
            let s = src.to_string_lossy().into_owned();
            let d = dest.to_string_lossy().into_owned();
            a.push("--ro-bind".into());
            a.push(s);
            a.push(d);
        }
    }

    // --- hide directories: empty tmpfs overmount -------------------------
    for hide in &plan.hides {
        let t = hide.target.to_string_lossy().into_owned();
        a.push("--tmpfs".into());
        a.push(t);
    }

    // --- hide files: bind /dev/null (reads give EOF) ---------------------
    for fh in &plan.file_hides {
        let d = fh.to_string_lossy().into_owned();
        a.push("--bind".into());
        a.push("/dev/null".into());
        a.push(d);
    }

    // --- secret channel (fd -> private tmp file) -------------------------
    if let (Some(fd), Some(dest), Some(pt)) = (
        opts.secret_fd,
        opts.secret_dest.as_ref(),
        plan.private_tmp.as_ref(),
    ) {
        let target = pt.join(dest).to_string_lossy().into_owned();
        // The private tmp dir was created above; write the secret then lock it.
        a.push("--perms".into());
        a.push("0400".into());
        a.push("--file".into());
        a.push(fd.to_string());
        a.push(target);
    }

    // --- the transformed policy file (fd -> private tmp dest) ------------
    // Emitted in the same phase as the secret: after the private tmp `--dir`
    // (so the target under the private tmp exists) and before the fresh
    // --proc/--dev and the final `--ro-bind / /`. The private tmp dir is its
    // own mount point, so the file written here persists.
    if let Some((fd, dest)) = opts.policy_file.as_ref() {
        a.push("--perms".into());
        a.push("0400".into());
        a.push("--file".into());
        a.push(fd.to_string());
        a.push(dest.to_string_lossy().into_owned());
    }

    // --- relay socket bind (host socket -> private tmp target) -----------
    // Placed after the `--dir <private_tmp>` so the target under the private
    // tmp exists, and before the final `--ro-bind / /`.
    if let Some((src, dest)) = opts.relay_socket.as_ref() {
        a.push("--bind".into());
        a.push(src.to_string_lossy().into_owned());
        a.push(dest.to_string_lossy().into_owned());
    }

    // --- fresh /proc and /dev --------------------------------------------
    if opts.fresh_proc {
        a.push("--proc".into());
        a.push("/proc".into());
    }
    a.push("--dev".into());
    a.push("/dev".into());

    // --- lock the whole tree read-only LAST ------------------------------
    // Every mount made above is a separate mount and stays as-is; this single
    // read-only bind of `/` makes every path without its own mount read-only,
    // i.e. the default-deny for writes.
    a.push("--ro-bind".into());
    a.push("/".into());
    a.push("/".into());

    a
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::sandbox::policy::SandboxPolicy;

    fn tmpdir() -> PathBuf {
        std::env::temp_dir().join(format!("bwrap-test-{}", std::process::id()))
    }

    fn base_policy() -> SandboxPolicy {
        SandboxPolicy::default()
    }

    #[test]
    fn fresh_tmp_and_shm_are_mounted() {
        let policy = base_policy();
        let plan = bwrap_plan(
            &policy,
            &Path::new("/s"),
            &Path::new("/j"),
            &Path::new("/r"),
        );
        let args = bwrap_argv(&plan, &BwrapOpts::default());
        let pos = |s: &str| args.iter().position(|x| x == s);
        assert!(pos("--tmpfs").is_some());
        assert!(pos("/tmp") < pos("/dev/shm"));
        // private tmp dir created
        assert!(args.iter().any(|x| x == "--dir"));
        // whole tree locked read-only last
        let rb = pos("--ro-bind").unwrap();
        assert!(rb > args.iter().position(|x| x == "/").unwrap());
    }

    #[test]
    fn writable_paths_are_reopened_readwrite() {
        let mut policy = base_policy();
        policy.rw = vec!["/workspace/a".into(), "/workspace".into()];
        let plan = bwrap_plan(
            &policy,
            &Path::new("/s"),
            &Path::new("/j"),
            &Path::new("/r"),
        );
        let args = bwrap_argv(&plan, &BwrapOpts::default());
        // shallowest first: /workspace before /workspace/a
        let ws = args.iter().position(|x| x == "/workspace").unwrap();
        let a = args.iter().position(|x| x == "/workspace/a").unwrap();
        assert!(ws < a);
        // each appears as --bind ... dest
        assert_eq!(args[ws - 1], "--bind");
        assert_eq!(args[a - 1], "--bind");
    }

    #[test]
    fn nested_rw_under_ro_is_reopened() {
        let mut policy = base_policy();
        policy.ro = vec!["/usr".into()];
        policy.rw = vec!["/usr/local/lib".into()];
        let plan = bwrap_plan(
            &policy,
            &Path::new("/s"),
            &Path::new("/j"),
            &Path::new("/r"),
        );
        let args = bwrap_argv(&plan, &BwrapOpts::default());
        let lib = args.iter().position(|x| x == "/usr/local/lib").unwrap();
        assert_eq!(args[lib - 1], "--bind", "nested rw under ro must be rw");
    }

    #[test]
    fn hidden_dir_is_overmounted_and_preserved_child_bound_back() {
        let mut policy = base_policy();
        policy.hide = vec!["/secret".into()];
        policy.rw = vec!["/secret/keep".into()];
        let plan = bwrap_plan(
            &policy,
            &Path::new("/s"),
            &Path::new("/j"),
            &Path::new("/r"),
        );
        assert_eq!(plan.hides.len(), 1);
        let h = &plan.hides[0];
        assert_eq!(h.target, Path::new("/secret"));
        assert!(h
            .preserved
            .iter()
            .any(|p| p.path == Path::new("/secret/keep") && p.writable));
        let args = bwrap_argv(&plan, &BwrapOpts::default());
        // preserved bound BEFORE the hide tmpfs, and hide tmpfs present
        let keep = args.iter().position(|x| x == "/secret/keep").unwrap();
        let hide_tmp = args[..]
            .windows(2)
            .position(|w| w[0] == "--tmpfs" && w[1] == "/secret")
            .unwrap();
        assert!(keep < hide_tmp);
    }

    #[test]
    fn hidden_file_is_replaced_by_dev_null() {
        let mut policy = base_policy();
        policy.hide = vec!["/etc/secret.key".into()];
        // create the file so it is recognised as a file
        let path = tmpdir().join("hidden-file");
        std::fs::create_dir_all(tmpdir()).unwrap();
        std::fs::write(&path, b"x").unwrap();
        policy.hide = vec![path.clone()];
        let plan = bwrap_plan(
            &policy,
            &Path::new("/s"),
            &Path::new("/j"),
            &Path::new("/r"),
        );
        assert!(plan.file_hides.iter().any(|f| f == &path));
        let args = bwrap_argv(&plan, &BwrapOpts::default());
        let pos = args
            .iter()
            .position(|x| x == &path.to_string_lossy().into_owned())
            .unwrap();
        assert_eq!(args[pos - 2], "--bind");
        assert_eq!(args[pos - 1], "/dev/null");
    }

    #[test]
    fn secret_uses_file_flag_with_0400() {
        let mut policy = base_policy();
        policy.secret = Some(crate::sandbox::policy::SecretConfig {
            fd: 3,
            dest: "secret".into(),
        });
        let plan = bwrap_plan(
            &policy,
            &Path::new("/s"),
            &Path::new("/j"),
            &Path::new("/r"),
        );
        let mut opts = BwrapOpts::default();
        opts.secret_fd = Some(3);
        opts.secret_dest = Some("secret".into());
        let args = bwrap_argv(&plan, &opts);
        let fi = args.iter().position(|x| x == "--file").unwrap();
        assert_eq!(args[fi - 2], "--perms");
        assert_eq!(args[fi - 1], "0400");
        assert_eq!(args[fi + 1], "3");
        assert_eq!(args[fi + 2], "/tmp/agent-sandbox-agent/secret");
    }

    #[test]
    fn ro_binds_become_ro_binds() {
        let mut policy = base_policy();
        policy.ro_binds = vec![RoBind {
            source: "/host/cred".into(),
            dest: "/etc/kubeadp-run/cred".into(),
        }];
        let plan = bwrap_plan(
            &policy,
            &Path::new("/s"),
            &Path::new("/j"),
            &Path::new("/r"),
        );
        let args = bwrap_argv(&plan, &BwrapOpts::default());
        let i = args.iter().position(|x| x == "/host/cred").unwrap();
        assert_eq!(args[i - 1], "--ro-bind");
        assert_eq!(args[i + 1], "/etc/kubeadp-run/cred");
        // credentials tmpfs emitted
        assert!(args
            .iter()
            .any(|x| x == crate::sandbox::policy::RUN_CREDENTIALS_DIR));
    }

    #[test]
    fn ro_path_under_tmp_is_re_exposed_read_only() {
        let mut policy = base_policy();
        policy.ro = vec!["/tmp/roshare".into()];
        let plan = bwrap_plan(
            &policy,
            &Path::new("/s"),
            &Path::new("/j"),
            &Path::new("/r"),
        );
        let args = bwrap_argv(&plan, &BwrapOpts::default());
        let i = args.iter().position(|x| x == "/tmp/roshare").unwrap();
        assert_eq!(args[i - 1], "--ro-bind");
    }

    #[test]
    fn hide_equal_to_a_kept_path_is_skipped() {
        let mut policy = base_policy();
        policy.rw = vec!["/workspace".into()];
        policy.hide = vec!["/workspace".into()];
        let plan = bwrap_plan(
            &policy,
            &Path::new("/s"),
            &Path::new("/j"),
            &Path::new("/r"),
        );
        assert!(!plan
            .hides
            .iter()
            .any(|h| h.target == Path::new("/workspace")));
    }

    #[test]
    fn derived_roots_are_hidden() {
        let policy = base_policy();
        let plan = bwrap_plan(
            &policy,
            &Path::new("/s"),
            &Path::new("/j"),
            &Path::new("/r"),
        );
        let targets: Vec<&Path> = plan.hides.iter().map(|h| h.target.as_path()).collect();
        assert!(targets.contains(&Path::new("/s")));
        assert!(targets.contains(&Path::new("/j")));
        assert!(targets.contains(&Path::new("/r")));
    }

    /// Index of the final `--ro-bind / /` (the whole-tree read-only lock).
    fn final_ro_bind_index(args: &[String]) -> usize {
        args.windows(3)
            .position(|w| w[0] == "--ro-bind" && w[1] == "/" && w[2] == "/")
            .expect("a final --ro-bind / / must be present")
    }

    #[test]
    fn policy_file_is_emitted_between_private_tmp_dir_and_final_ro_bind() {
        let policy = base_policy();
        let plan = bwrap_plan(
            &policy,
            &Path::new("/s"),
            &Path::new("/j"),
            &Path::new("/r"),
        );
        let mut opts = BwrapOpts::default();
        opts.policy_file = Some((7, PathBuf::from("/tmp/agent-sandbox-agent/policy.json")));
        let args = bwrap_argv(&plan, &opts);

        // The policy file is written with --perms 0400 --file <fd> <dest>.
        let fi = args.iter().position(|x| x == "--file").unwrap();
        assert_eq!(args[fi - 2], "--perms");
        assert_eq!(args[fi - 1], "0400");
        assert_eq!(args[fi + 1], "7");
        assert_eq!(args[fi + 2], "/tmp/agent-sandbox-agent/policy.json");

        // ... after the private tmp --dir ...
        let dir = args
            .windows(2)
            .position(|w| w[0] == "--dir" && w[1] == "/tmp/agent-sandbox-agent")
            .expect("private tmp --dir");
        assert!(
            dir < fi,
            "policy file must come after the private tmp --dir"
        );
        // ... and before the final --ro-bind / /.
        let fin = final_ro_bind_index(&args);
        assert!(
            fi < fin,
            "policy file must come before the final ro-bind / /"
        );
    }

    #[test]
    fn relay_socket_is_emitted_between_private_tmp_dir_and_final_ro_bind() {
        let policy = base_policy();
        let plan = bwrap_plan(
            &policy,
            &Path::new("/s"),
            &Path::new("/j"),
            &Path::new("/r"),
        );
        let mut opts = BwrapOpts::default();
        opts.relay_socket = Some((
            PathBuf::from("/tmp/kubeadp-relay-agent/proxy.sock"),
            PathBuf::from("/tmp/agent-sandbox-agent/.relay.sock"),
        ));
        let args = bwrap_argv(&plan, &opts);

        // The socket is bound with --bind <src> <dest>.
        let bi = args
            .iter()
            .position(|x| x == "/tmp/kubeadp-relay-agent/proxy.sock")
            .unwrap();
        assert_eq!(args[bi - 1], "--bind");
        assert_eq!(args[bi + 1], "/tmp/agent-sandbox-agent/.relay.sock");

        // ... after the private tmp --dir ...
        let dir = args
            .windows(2)
            .position(|w| w[0] == "--dir" && w[1] == "/tmp/agent-sandbox-agent")
            .expect("private tmp --dir");
        assert!(dir < bi, "relay bind must come after the private tmp --dir");
        // ... and before the final --ro-bind / /.
        let fin = final_ro_bind_index(&args);
        assert!(
            bi < fin,
            "relay bind must come before the final ro-bind / /"
        );
    }
}
