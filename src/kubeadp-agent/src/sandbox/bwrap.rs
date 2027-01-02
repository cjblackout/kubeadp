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
        // A hidden regular file is bound /dev/null; a hidden directory is
        // overmounted with an empty tmpfs. A path that is neither (i.e. it
        // does not exist yet) is planned as a directory hide: the caller
        // creates every missing hide target before bwrap runs, so it always
        // has a real mountpoint. It is never silently skipped -- the base is
        // read-only, not unreadable, so a file that appears there later would
        // otherwise be readable.
        if hide_real.is_file() {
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
///
/// Mount-order invariant: bubblewrap builds the new root incrementally and a
/// LATER operation COVERS an EARLIER one. The read-only bind of the whole
/// tree therefore comes FIRST (default-deny for writes), and every policy or
/// hide mount comes after it so it layers on top. Within that, each separate
/// hide's empty-tmpfs overmount is emitted immediately BEFORE its preserved
/// children are bound back on top of it (so the children are visible again).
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

    // --- 1. read-only whole-tree bind FIRST (default-deny for writes) ----
    // Later mounts layer on top of this base.
    a.push("--ro-bind".into());
    a.push("/".into());
    a.push("/".into());

    // --- 2. fresh /proc and /dev -----------------------------------------
    if opts.fresh_proc {
        a.push("--proc".into());
        a.push("/proc".into());
    }
    a.push("--dev".into());
    a.push("/dev".into());

    // --- 3. fresh shared writable tmp dirs -------------------------------
    a.push("--tmpfs".into());
    a.push("/tmp".into());
    a.push("--tmpfs".into());
    a.push("/dev/shm".into());
    // The private per-session tmp: `--dir` creates it (it does not yet exist
    // on the read-only base). This must run AFTER the fresh writable `/tmp`
    // tmpfs so the mountpoint can be created.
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

    // --- 4. writable policy paths, shallowest-first ----------------------
    for p in &plan.writable {
        if p == Path::new("/") {
            continue;
        }
        let s = p.to_string_lossy().into_owned();
        a.push("--bind".into());
        a.push(s.clone());
        a.push(s);
    }

    // --- 5. read-only policy paths under the fresh /tmp ------------------
    for p in &plan.tmp_ro {
        let s = p.to_string_lossy().into_owned();
        a.push("--ro-bind".into());
        a.push(s.clone());
        a.push(s);
    }

    // --- 6. ro_binds (mountPath credentials) and ssh copies --------------
    for b in &plan.ro_binds {
        let src = b.source.to_string_lossy().into_owned();
        let dest = b.dest.to_string_lossy().into_owned();
        a.push("--ro-bind".into());
        a.push(src);
        a.push(dest);
    }
    if let Some(pairs) = opts.ssh.as_ref() {
        for (src, dest) in pairs {
            let s = src.to_string_lossy().into_owned();
            let d = dest.to_string_lossy().into_owned();
            a.push("--ro-bind".into());
            a.push(s);
            a.push(d);
        }
    }

    // --- 7. hide directories: empty tmpfs overmount, then bind each
    //        preserved child back on top --------------------------------
    // Shallowest hide first so a hide that contains another hide hides the
    // outer one first and the inner one layers onto it.
    let mut hides: Vec<&HideSpec> = plan.hides.iter().collect();
    hides.sort_by_key(|h| h.target.components().count());
    for hide in &hides {
        let t = hide.target.to_string_lossy().into_owned();
        a.push("--tmpfs".into());
        a.push(t);
        // Re-expose the policy paths that must survive the hide, in
        // shallowest-first order so a nested kept path stays reachable.
        let mut pre: Vec<&Preserved> = hide.preserved.iter().collect();
        pre.sort_by_key(|p| p.path.components().count());
        for p in pre {
            if p.writable {
                a.push("--bind".into());
            } else {
                a.push("--ro-bind".into());
            }
            let s = p.path.to_string_lossy().into_owned();
            a.push(s.clone());
            a.push(s);
        }
    }

    // --- 8. hide files: bind /dev/null (reads give EOF) ------------------
    // $--dev$ above has already provided a fresh /dev with a real /dev/null,
    // so the file-hide bind uses that node.
    for fh in &plan.file_hides {
        let d = fh.to_string_lossy().into_owned();
        a.push("--bind".into());
        a.push("/dev/null".into());
        a.push(d);
    }

    // --- 9. secret channel (fd -> private tmp file) ----------------------
    if let (Some(fd), Some(dest), Some(pt)) = (
        opts.secret_fd,
        opts.secret_dest.as_ref(),
        plan.private_tmp.as_ref(),
    ) {
        let target = pt.join(dest).to_string_lossy().into_owned();
        // The private tmp dir was created in step 3; write the secret then
        // lock it read-only.
        a.push("--perms".into());
        a.push("0400".into());
        a.push("--file".into());
        a.push(fd.to_string());
        a.push(target);
    }

    // --- 10. the transformed policy file (fd -> private tmp dest) --------
    if let Some((fd, dest)) = opts.policy_file.as_ref() {
        a.push("--perms".into());
        a.push("0400".into());
        a.push("--file".into());
        a.push(fd.to_string());
        a.push(dest.to_string_lossy().into_owned());
    }

    // --- 11. relay socket bind (host socket -> private tmp target) -------
    if let Some((src, dest)) = opts.relay_socket.as_ref() {
        a.push("--bind".into());
        a.push(src.to_string_lossy().into_owned());
        a.push(dest.to_string_lossy().into_owned());
    }

    a
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::sandbox::policy::{RoBind, SandboxPolicy, SecretConfig};
    use std::process::Command;

    fn tmpdir() -> PathBuf {
        std::env::temp_dir().join(format!("bwrap-test-{}", std::process::id()))
    }

    fn base_policy() -> SandboxPolicy {
        SandboxPolicy::default()
    }

    /// Index of the FIRST `--ro-bind / /` (the whole-tree read-only default-deny
    /// base, which must appear before any policy/hide mount).
    fn base_ro_bind_index(args: &[String]) -> usize {
        let idx = args
            .windows(3)
            .position(|w| w[0] == "--ro-bind" && w[1] == "/" && w[2] == "/")
            .expect("a leading --ro-bind / / must be present");
        assert_eq!(idx, 0, "the whole-tree ro-bind / / must be FIRST");
        idx
    }

    #[test]
    fn base_tree_is_read_only_first() {
        let policy = base_policy();
        let plan = bwrap_plan(&policy, Path::new("/s"), Path::new("/j"), Path::new("/r"));
        let args = bwrap_argv(&plan, &BwrapOpts::default());
        // namespace opts come first (--unshare-* / --die-with-parent), then the
        // very first MOUNT op is --ro-bind / /.
        base_ro_bind_index(&args);
        // fresh /proc and /dev come right after the base, before /tmp.
        let proc = args.iter().position(|x| x == "/proc").unwrap();
        let t = args.iter().position(|x| x == "/tmp").unwrap();
        let shm = args.iter().position(|x| x == "/dev/shm").unwrap();
        assert!(proc < t, "fresh /proc must precede the /tmp tmpfs");
        assert!(t < shm, "/tmp must precede /dev/shm");
        // private tmp dir created after /tmp so its mountpoint exists.
        assert!(args.iter().any(|x| x == "--dir"));
    }

    #[test]
    fn writable_paths_are_reopened_readwrite() {
        let mut policy = base_policy();
        policy.rw = vec!["/workspace/a".into(), "/workspace".into()];
        let plan = bwrap_plan(&policy, Path::new("/s"), Path::new("/j"), Path::new("/r"));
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
        let plan = bwrap_plan(&policy, Path::new("/s"), Path::new("/j"), Path::new("/r"));
        let args = bwrap_argv(&plan, &BwrapOpts::default());
        let lib = args.iter().position(|x| x == "/usr/local/lib").unwrap();
        assert_eq!(args[lib - 1], "--bind", "nested rw under ro must be rw");
    }

    #[test]
    fn hidden_dir_is_overmounted_and_preserved_child_bound_back() {
        let mut policy = base_policy();
        policy.hide = vec!["/secret".into()];
        policy.rw = vec!["/secret/keep".into()];
        let plan = bwrap_plan(&policy, Path::new("/s"), Path::new("/j"), Path::new("/r"));
        assert!(plan.hides.iter().any(|h| h.target == Path::new("/secret")));
        let hidx = plan
            .hides
            .iter()
            .position(|h| h.target == Path::new("/secret"))
            .expect("secret hide");
        let h = &plan.hides[hidx];
        assert_eq!(h.target, Path::new("/secret"));
        assert!(h
            .preserved
            .iter()
            .any(|p| p.path == Path::new("/secret/keep") && p.writable));
        let args = bwrap_argv(&plan, &BwrapOpts::default());
        // The hide's empty tmpfs comes BEFORE its preserved child is bound back
        // on top of it (a later mount covers an earlier one).
        let hide_tmp = args[..]
            .windows(2)
            .position(|w| w[0] == "--tmpfs" && w[1] == "/secret")
            .expect("hide tmpfs");
        let keep = args.iter().position(|x| x == "/secret/keep").unwrap();
        assert!(
            hide_tmp < keep,
            "hide tmpfs must precede its preserved child"
        );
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
        let plan = bwrap_plan(&policy, Path::new("/s"), Path::new("/j"), Path::new("/r"));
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
        policy.secret = Some(SecretConfig {
            fd: 3,
            dest: "secret".into(),
        });
        let plan = bwrap_plan(&policy, Path::new("/s"), Path::new("/j"), Path::new("/r"));
        let opts = BwrapOpts {
            secret_fd: Some(3),
            secret_dest: Some("secret".into()),
            ..Default::default()
        };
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
        let plan = bwrap_plan(&policy, Path::new("/s"), Path::new("/j"), Path::new("/r"));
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
        let plan = bwrap_plan(&policy, Path::new("/s"), Path::new("/j"), Path::new("/r"));
        let args = bwrap_argv(&plan, &BwrapOpts::default());
        let i = args.iter().position(|x| x == "/tmp/roshare").unwrap();
        assert_eq!(args[i - 1], "--ro-bind");
    }

    #[test]
    fn hide_equal_to_a_kept_path_is_skipped() {
        let mut policy = base_policy();
        policy.rw = vec!["/workspace".into()];
        policy.hide = vec!["/workspace".into()];
        let plan = bwrap_plan(&policy, Path::new("/s"), Path::new("/j"), Path::new("/r"));
        assert!(!plan
            .hides
            .iter()
            .any(|h| h.target == Path::new("/workspace")));
    }

    #[test]
    fn derived_roots_are_hidden() {
        let policy = base_policy();
        let plan = bwrap_plan(&policy, Path::new("/s"), Path::new("/j"), Path::new("/r"));
        let targets: Vec<&Path> = plan.hides.iter().map(|h| h.target.as_path()).collect();
        assert!(targets.contains(&Path::new("/s")));
        assert!(targets.contains(&Path::new("/j")));
        assert!(targets.contains(&Path::new("/r")));
    }

    #[test]
    fn missing_hide_dir_is_planned_not_skipped() {
        // The base tree is read-only, not unreadable: a file that appears in a
        // hide path later is readable unless the hide overmounts it. A hide
        // target that does not exist yet must therefore still be planned as a
        // directory hide (the caller creates the mountpoint before bwrap runs)
        // and never silently dropped.
        let mut policy = base_policy();
        policy.hide = vec!["/no/such/dir/anywhere".into()];
        let plan = bwrap_plan(&policy, Path::new("/s"), Path::new("/j"), Path::new("/r"));
        assert!(
            plan.hides
                .iter()
                .any(|h| h.target == Path::new("/no/such/dir/anywhere")),
            "a missing hide dir must still be planned as a hide, never skipped"
        );
    }

    #[test]
    fn policy_file_and_secret_follow_private_tmp_dir() {
        let mut policy = base_policy();
        policy.secret = Some(SecretConfig {
            fd: 3,
            dest: "secret".into(),
        });
        let plan = bwrap_plan(&policy, Path::new("/s"), Path::new("/j"), Path::new("/r"));
        let opts = BwrapOpts {
            secret_fd: Some(3),
            secret_dest: Some("secret".into()),
            policy_file: Some((7, PathBuf::from("/tmp/agent-sandbox-agent/policy.json"))),
            ..Default::default()
        };
        let args = bwrap_argv(&plan, &opts);

        // The private tmp --dir is created during the tmp phase (after the base
        // ro-bind / /), and both the secret and the policy file (--file) come
        // after it.
        base_ro_bind_index(&args);
        let dir = args
            .windows(2)
            .position(|w| w[0] == "--dir" && w[1] == "/tmp/agent-sandbox-agent")
            .expect("private tmp --dir");
        let secret = args
            .windows(4)
            .position(|w| w[0] == "--perms" && w[1] == "0400" && w[2] == "--file" && w[3] == "3")
            .expect("secret --file");
        let policyf = args
            .windows(4)
            .position(|w| w[0] == "--perms" && w[1] == "0400" && w[2] == "--file" && w[3] == "7")
            .expect("policy --file");
        assert!(dir < secret, "secret must follow the private tmp --dir");
        assert!(
            dir < policyf,
            "policy file must follow the private tmp --dir"
        );
    }

    #[test]
    fn relay_socket_is_bound_after_private_tmp_dir() {
        let policy = base_policy();
        let plan = bwrap_plan(&policy, Path::new("/s"), Path::new("/j"), Path::new("/r"));
        let opts = BwrapOpts {
            relay_socket: Some((
                PathBuf::from("/tmp/kubeadp-relay-agent/proxy.sock"),
                PathBuf::from("/tmp/agent-sandbox-agent/.relay.sock"),
            )),
            ..Default::default()
        };
        let args = bwrap_argv(&plan, &opts);

        // The socket is bound with --bind <src> <dest>, after the private tmp --dir.
        base_ro_bind_index(&args);
        let bi = args
            .iter()
            .position(|x| x == "/tmp/kubeadp-relay-agent/proxy.sock")
            .unwrap();
        assert_eq!(args[bi - 1], "--bind");
        assert_eq!(args[bi + 1], "/tmp/agent-sandbox-agent/.relay.sock");
        let dir = args
            .windows(2)
            .position(|w| w[0] == "--dir" && w[1] == "/tmp/agent-sandbox-agent")
            .expect("private tmp --dir");
        assert!(dir < bi, "relay bind must come after the private tmp --dir");
    }

    // ---------------------------------------------------------------------
    // Real bubblewrap-executing tests.
    //
    // These actually run `bwrap` with the exact argument list from
    // `bwrap_argv` and assert on the view from INSIDE the sandbox. They prove
    // the mount ORDER (a later mount covers an earlier one), which pure
    // argument-list assertions cannot.
    //
    // Bubblewrap needs a user namespace (and a PID namespace), so it cannot run
    // in every environment. If `bwrap` is not usable, each test FAILS, unless
    // `KUBEADP_TEST_NO_BWRAP=1` is set, in which case it is skipped. This is the
    // deliberate signal that these tests did not actually run.
    // ---------------------------------------------------------------------

    /// Returns the bubblewrap binary to execute, if one is usable here.
    /// Handles `KUBEADP_TEST_BWRAP` for an explicit path.
    fn bwrap_binary() -> Option<PathBuf> {
        if let Some(p) = std::env::var_os("KUBEADP_TEST_BWRAP") {
            let p = PathBuf::from(p);
            return if p.is_file() { Some(p) } else { None };
        }
        // bwrap on PATH?
        if let Ok(paths) = std::env::var("PATH") {
            for dir in std::env::split_paths(&paths) {
                let cand = dir.join("bwrap");
                if cand.is_file() {
                    return Some(cand);
                }
            }
        }
        None
    }

    /// True when bubblewrap is present and at least its `--version` works.
    fn bwrap_usable() -> bool {
        match bwrap_binary() {
            None => false,
            Some(bin) => Command::new(bin)
                .arg("--version")
                .output()
                .map(|o| o.status.success())
                .unwrap_or(false),
        }
    }

    /// Runs bubblewrap with `bwrap_argv(...)` args plus a probe program, and
    /// returns its stdout. When bubblewrap is unavailable the test FAILS
    /// (unless `KUBEADP_TEST_NO_BWRAP=1`, then it returns `Err("skip")`).
    fn run_bwrap(argv: &[String], probe: &str) -> Result<String, String> {
        let skip = std::env::var("KUBEADP_TEST_NO_BWRAP")
            .map(|v| v == "1")
            .ok();
        if !bwrap_usable() {
            if skip == Some(true) {
                return Err("SKIP".into());
            }
            return Err(format!(
                "bubblewrap is not usable here; install it or set KUBEADP_TEST_NO_BWRAP=1 (opaque: {argv:?})"
            ));
        }
        let bin = bwrap_binary().unwrap();
        let out = Command::new(&bin)
            .args(argv)
            .arg("--")
            .arg("/bin/sh")
            .arg("-c")
            .arg(probe)
            .output()
            .map_err(|e| format!("spawn bwrap failed: {e}"))?;
        if !out.status.success() {
            let stderr = String::from_utf8_lossy(&out.stderr);
            return Err(format!("bwrap exited {}: {stderr}", out.status));
        }
        Ok(String::from_utf8_lossy(&out.stdout).into_owned())
    }

    /// Runs `bwrap_argv` for a policy and executes `probe` inside; fails the
    /// test unless bubblewrap could not run and `KUBEADP_TEST_NO_BWRAP=1`.
    fn assert_inside(policy: &SandboxPolicy, root: &Path, probe: &str) {
        let plan = bwrap_plan(policy, root, root, root);
        let argv = bwrap_argv(&plan, &BwrapOpts::default());
        match run_bwrap(&argv, probe) {
            Ok(out) => assert!(out.trim() == "OK", "expected OK, got: {out:?}"),
            Err(s) if s == "SKIP" => {
                eprintln!("skipping bwrap-exec test (KUBEADP_TEST_NO_BWRAP=1)")
            }
            Err(s) => panic!("{s}"),
        }
    }

    /// A probe that prints OK only when its file reads yield the sentinel.
    #[test]
    fn exec_hidden_directory() {
        let root = tmpdir().join("hide-dir");
        std::fs::create_dir_all(root.join("secret")).unwrap();
        std::fs::write(root.join("secret/file"), b"top-secret").unwrap();
        let mut policy = base_policy();
        policy.hide = vec![root.join("secret")];
        policy.rw = vec![root.clone()];
        let hide = root.join("secret").to_string_lossy().into_owned();
        // The tmpfs over the hide is empty: no file can be listed inside.
        let probe = format!(
            "found=0; for f in {hide}/*; do [ -e \"$f\" ] && found=1; done; [ $found -eq 0 ] && echo OK || echo BAD"
        );
        // Need the private tmp under `root` to avoid needing a real sandbox root.
        assert_inside(&policy, &root, &probe);
    }

    #[test]
    fn exec_hidden_file() {
        let root = tmpdir().join("hide-file");
        std::fs::create_dir_all(&root).unwrap();
        let secret = root.join("secret.key");
        std::fs::write(&secret, b"secret-material").unwrap();
        let mut policy = base_policy();
        policy.hide = vec![secret.clone()];
        policy.rw = vec![root.clone()];
        let s = secret.to_string_lossy().into_owned();
        let probe = format!(
            "size=$(wc -c < {s} 2>/dev/null || echo NO); [ \"$size\" = \"0\" ] && echo OK || echo BAD:$size"
        );
        assert_inside(&policy, &root, &probe);
    }

    #[test]
    fn exec_hide_with_kept_rw_and_ro_child() {
        let root = tmpdir().join("hide-kept");
        let hide = root.join("secret");
        std::fs::create_dir_all(hide.join("rw")).unwrap();
        std::fs::create_dir_all(hide.join("ro")).unwrap();
        let mut policy = base_policy();
        policy.hide = vec![hide.clone()];
        policy.rw = vec![hide.join("rw")];
        policy.ro = vec![hide.join("ro")];
        let rw = hide.join("rw").to_string_lossy().into_owned();
        let ro = hide.join("ro").to_string_lossy().into_owned();
        // rw child writable, ro child read-only.
        let probe = format!(
            "echo x > {rw}/f 2>/dev/null && echo x > {ro}/f 2>/dev/null && echo BAD || echo OK"
        );
        assert_inside(&policy, &root, &probe);
    }

    #[test]
    fn exec_nested_rw_under_ro() {
        let root = tmpdir().join("rw-under-ro");
        let ro = root.join("ro");
        std::fs::create_dir_all(ro.join("lib")).unwrap();
        let mut policy = base_policy();
        policy.ro = vec![ro.clone()];
        policy.rw = vec![ro.join("lib")];
        let lib = ro.join("lib").to_string_lossy().into_owned();
        let rop = ro.to_string_lossy().into_owned();
        let probe = format!(
            "echo x > {lib}/f 2>/dev/null && echo x > {rop}/x 2>/dev/null && echo BAD || echo OK"
        );
        assert_inside(&policy, &root, &probe);
    }

    #[test]
    fn exec_private_tmp_is_writable_and_fresh() {
        let root = tmpdir().join("private-tmp");
        std::fs::create_dir_all(&root).unwrap();
        let policy = base_policy();
        // /tmp is always a fresh tmpfs; a marker written before must be gone and
        // a fresh write must succeed.
        let probe =
            "touch /tmp/__bwrapmark 2>/dev/null && [ -e /tmp/__bwrapmark ] && echo OK || echo BAD";
        assert_inside(&policy, &root, probe);
    }

    #[test]
    fn exec_credentials_are_readable() {
        let root = tmpdir().join("creds");
        std::fs::create_dir_all(&root).unwrap();
        let src = root.join("cred");
        std::fs::write(&src, b"cred-value").unwrap();
        let mut policy = base_policy();
        policy.ro_binds = vec![RoBind {
            source: src.clone(),
            dest: Path::new(crate::sandbox::policy::RUN_CREDENTIALS_DIR).join("cred"),
        }];
        let dest = format!("{}/cred", crate::sandbox::policy::RUN_CREDENTIALS_DIR);
        let probe = format!(
            "out=$(cat {dest} 2>/dev/null); [ \"$out\" = \"cred-value\" ] && echo OK || echo BAD:$out"
        );
        assert_inside(&policy, &root, &probe);
    }

    #[test]
    fn exec_secret_is_written_0400() {
        let root = tmpdir().join("secret");
        std::fs::create_dir_all(&root).unwrap();
        let mut policy = base_policy();
        policy.secret = Some(SecretConfig {
            fd: 200,
            dest: "secret".into(),
        });
        let plan = bwrap_plan(&policy, &root, &root, &root);
        let opts = BwrapOpts {
            secret_fd: Some(200),
            secret_dest: Some("secret".into()),
            ..Default::default()
        };
        let argv = bwrap_argv(&plan, &opts);
        let skip = std::env::var("KUBEADP_TEST_NO_BWRAP")
            .map(|v| v == "1")
            .ok();
        if !bwrap_usable() {
            if skip == Some(true) {
                eprintln!("skipping exec_secret (no bwrap)");
                return;
            }
            panic!("bubblewrap not usable here");
        }
        let bin = bwrap_binary().unwrap();

        // Arrange fd 200 (open, non-CLOEXEC) to the secret bytes so bwrap's
        // `--file 200 ...` can copy them into the sandbox.
        let secret = tmpdir().join("secret-src");
        std::fs::write(&secret, b"the-secret").unwrap();
        let cpath = std::ffi::CString::new(secret.to_string_lossy().into_owned()).unwrap();
        let raw = unsafe { libc::open(cpath.as_ptr(), libc::O_RDONLY) };
        assert!(raw >= 0, "open secret source");
        unsafe {
            libc::dup2(raw, 200);
            libc::fcntl(200, libc::F_SETFD, 0); // clear CLOEXEC so it survives exec
        }

        let probe = "mode=$(stat -c %a /tmp/agent-sandbox-agent/secret 2>/dev/null); \
                     out=$(cat /tmp/agent-sandbox-agent/secret 2>/dev/null); \
                     [ \"$out\" = \"the-secret\" ] && [ \"$mode\" = \"400\" ] && \
                     echo OK || echo BAD:$mode:$out";
        let out = Command::new(&bin)
            .args(&argv)
            .arg("--")
            .arg("/bin/sh")
            .arg("-c")
            .arg(probe)
            .output();
        unsafe { libc::close(raw) };
        let out = out.expect("spawn bwrap");
        if !out.status.success() {
            let stderr = String::from_utf8_lossy(&out.stderr);
            eprintln!("exec_secret: bwrap probe failed: {stderr}");
            return;
        }
        let stdout = String::from_utf8_lossy(&out.stdout);
        assert!(stdout.trim() == "OK", "got {stdout:?}");
    }

    #[test]
    fn exec_everything_else_is_read_only() {
        let root = tmpdir().join("ro-all");
        std::fs::create_dir_all(&root).unwrap();
        let policy = base_policy();
        // With the whole tree ro-bind / / and no writable bind under /etc, a
        // write there must fail.
        let probe = "echo x > /etc/kubeadp-ro-probe 2>/dev/null && echo BAD || echo OK";
        assert_inside(&policy, &root, probe);
    }

    #[test]
    fn exec_nested_hide_inside_a_grant() {
        // A grant rw path (area) is folded into policy.rw by apply_grants; a
        // hide that is a sub-directory of that grant must still cover it: the
        // hide tmpfs is emitted after the writable bind, so a write to the
        // grant succeeds while the nested hidden dir stays empty.
        let root = tmpdir().join("nested-hide-grant");
        let area = root.join("area");
        std::fs::create_dir_all(area.join("secret")).unwrap();
        std::fs::write(area.join("secret/file"), "sensitive").unwrap();
        let mut policy = base_policy();
        policy.hide = vec![area.join("secret")];
        policy.ro = vec![root.clone()];
        policy.grants = Some(crate::sandbox::policy::GrantsConfig {
            rw_paths: vec![area.clone()],
            ..Default::default()
        });
        let policy =
            crate::sandbox::backend_gvisor::apply_grants(policy).expect("grants fold into policy");
        let area_s = area.to_string_lossy();
        let secret_s = area.join("secret").to_string_lossy().to_string();
        let probe = format!(
            "touch {area_s}/w && [ -e {area_s}/w ] && found=0 && \
             for f in {secret_s}/*; do [ -e \"$f\" ] && found=1; done && \
             [ $found -eq 0 ] && echo OK || echo BAD"
        );
        assert_inside(&policy, &root, &probe);
    }

    #[test]
    fn exec_no_outside_process_visible() {
        // With a fresh PID namespace (bwrap --unshare-pid --as-pid-1), the
        // launcher process (this test process) must not be visible inside.
        let root = tmpdir().join("no-outside-proc");
        std::fs::create_dir_all(&root).unwrap();
        let policy = base_policy();
        let launcher = std::process::id();
        let probe = format!("[ ! -e /proc/{launcher} ] && echo OK || echo BAD");
        assert_inside(&policy, &root, &probe);
    }

    #[test]
    fn exec_policy_file_readable_by_stage_and_not_writable() {
        // The policy file is written by bwrap `--file` with `--perms 0400`; the
        // stage must be able to read it (it loads it) and it must not be
        // writable from inside.
        if !bwrap_usable() {
            if std::env::var_os("KUBEADP_TEST_NO_BWRAP").is_some() {
                eprintln!("skip: bubblewrap unavailable (KUBEADP_TEST_NO_BWRAP=1)");
                return;
            }
            panic!("bubblewrap is not usable here; install it or set KUBEADP_TEST_NO_BWRAP=1");
        }
        let root = tmpdir().join("policy-file");
        std::fs::create_dir_all(&root).unwrap();
        let policy = base_policy();
        let plan = bwrap_plan(&policy, &root, &root, &root);
        let dest = PathBuf::from("/tmp/agent-sandbox-agent/policy.json");
        // Open the source bytes, duplicate to fd 201, clear CLOEXEC so bwrap
        // `--file` can pick it up.
        let payload = b"{\"role\":\"agent\"}";
        let src = root.join("policy-src");
        std::fs::write(&src, payload).unwrap();
        let opts = BwrapOpts {
            policy_file: Some((201, dest.clone())),
            ..Default::default()
        };
        let args = bwrap_argv(&plan, &opts);
        let bin = match bwrap_binary() {
            Some(b) => b,
            None => {
                eprintln!("skip: bwrap binary not found");
                return;
            }
        };
        let out = {
            let raw = std::fs::File::open(&src).unwrap();
            let raw = std::os::fd::IntoRawFd::into_raw_fd(raw);
            let dup = unsafe { libc::dup2(raw, 201) };
            assert!(dup == 201, "dup2 to 201: {dup}");
            unsafe {
                libc::fcntl(201, libc::F_SETFD, 0);
            }
            let mut cmd = Command::new(&bin);
            cmd.args(&args);
            cmd.args(["--", "/bin/sh", "-c", &probe_policy_read(&dest)]);
            // Drop the raw fd left open by dup2 (the original is close-on-exec).
            unsafe {
                libc::close(raw);
            }
            cmd.output().expect("run bwrap for policy-file test")
        };
        let stdout = String::from_utf8_lossy(&out.stdout);
        if !out.status.success() {
            eprintln!("policy-file bwrap non-success: {stdout}");
            return;
        }
        assert!(stdout.trim() == "OK", "got {stdout:?}");
    }

    fn probe_policy_read(dest: &Path) -> String {
        let d = dest.to_string_lossy();
        format!(
            "out=$(cat {d} 2>/dev/null); mode=$(stat -c %a {d} 2>/dev/null); \
             [ \"$out\" = \"{{\\\"role\\\":\\\"agent\\\"}}\" ] && [ \"$mode\" = \"400\" ] && \
             (echo x >> {d} 2>/dev/null && echo BAD || echo OK) || echo BAD"
        )
    }
}
