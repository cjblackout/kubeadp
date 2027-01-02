// Copyright Contributors to the kubeadp project

//! The ssh client configuration of a run: a user-owned, read-only copy.
//!
//! A sandbox backend that remaps the run's user (a user namespace with the
//! run's uid mapped 1:1) shows the run every file owned by root as owned by
//! uid 65534. OpenSSH accepts a system configuration only from root or from
//! the calling user, so in such a sandbox every `ssh` call fails with
//! "Bad owner or permissions" on `/etc/ssh/ssh_config` and
//! `/etc/ssh/ssh_config.d`.
//!
//! The sandbox therefore shows the run a copy of the ssh client
//! configuration that belongs to the run: only the client files (the
//! `ssh_config` file and the files of `ssh_config.d`), taken from what the
//! pod has at the start of the run (symlinks are followed, so a mounted
//! configuration shows its files), placed at the original paths, owned by
//! the run's user (mode 0644 for the files, 0755 for the directories) and
//! read-only for the run. The copy is made at every start of a run, so a
//! changed mount appears at the next start.
//!
//! sshd files, host keys and private keys are never copied. A source file
//! that cannot be read is skipped with one warning naming the file, and the
//! run starts without it: a missing or broken ssh configuration must never
//! fail the run.
//!
//! Backends where ssh accepts the original files (no user remapping) are
//! left as they are.

use std::fs;
use std::os::unix::fs::{MetadataExt, PermissionsExt};
use std::path::{Path, PathBuf};

/// The directory that holds the ssh client configuration of the pod.
pub const SSH_CLIENT_DIR: &str = "/etc/ssh";
/// The ssh client configuration file, below [SSH_CLIENT_DIR].
pub const SSH_CLIENT_CONFIG: &str = "ssh_config";
/// The directory of ssh client configuration snippets, below [SSH_CLIENT_DIR].
pub const SSH_CLIENT_CONFIG_D: &str = "ssh_config.d";

/// Whether a file name below the ssh configuration directory names a key or
/// a daemon file: a host key (`ssh_host_*`, with or without the `.pub`
/// suffix), an sshd file (`sshd_*`), a private key (`*_key`, `*.key`, or an
/// `id_*` name that is not a `.conf` snippet). Such files are never copied
/// to a run.
pub fn is_key_like_name(name: &str) -> bool {
    if name.starts_with("ssh_host_") || name.starts_with("sshd_") {
        return true;
    }
    if name.ends_with("_key") || name.ends_with(".key") {
        return true;
    }
    name.starts_with("id_") && !name.ends_with(".conf")
}

/// Whether `path` exists and is a regular file (a symlink is followed to its
/// target; a broken symlink is not a file).
pub fn is_regular_file(path: &Path) -> bool {
    fs::metadata(path).map(|m| m.is_file()).unwrap_or(false)
}

/// Whether OpenSSH refuses the configuration in `ssh_dir` for this process: it
/// accepts files of root and of the calling user only.
pub fn refused_by_openssh(ssh_dir: &Path) -> bool {
    let euid = unsafe { libc::geteuid() };
    let foreign = |path: PathBuf| fs::metadata(path).is_ok_and(|m| m.uid() != 0 && m.uid() != euid);
    foreign(ssh_dir.join(SSH_CLIENT_CONFIG)) || foreign(ssh_dir.join(SSH_CLIENT_CONFIG_D))
}

/// Whether `path` exists and is a directory (a symlink is followed to its
/// target).
pub fn is_dir(path: &Path) -> bool {
    fs::metadata(path).map(|m| m.is_dir()).unwrap_or(false)
}

/// Copies the ssh client configuration from `ssh_dir` (for example
/// `/etc/ssh`) into `stage`: the `ssh_config` file and the regular files of
/// `ssh_config.d`, by content (symlinks are followed, so a mounted
/// configuration shows its files). The copies are regular files owned by the
/// caller, which is the run's user: mode 0644 for the files, 0755 for the
/// directories.
///
/// Only client configuration is copied: key-like names are never copied. A
/// source file that cannot be read is skipped with one warning naming the
/// file, and the run starts without it (for `ssh_config`, an empty copy is
/// written in its place: an empty ssh configuration is valid, and the bind
/// of the copy keeps the unreadable original out of the run). The function
/// never fails: a missing or broken ssh configuration must never fail the
/// run.
pub fn copy_client_config(ssh_dir: &Path, stage: &Path) {
    if let Err(e) = fs::create_dir_all(stage) {
        super::note(&format!(
            "kubeadp-agent sandbox warning: cannot create the ssh configuration stage {stage:?}: {e}; \
             the run starts with the pod ssh configuration"
        ));
        return;
    }
    let _ = fs::set_permissions(stage, fs::Permissions::from_mode(0o755));

    // The ssh_config file: the content of the file it points at (a symlink
    // is followed). A file that exists but cannot be read (mode 000, a
    // broken symlink, ...) is replaced by an empty copy: the run starts
    // without it, and the bind of the copy hides the unreadable original.
    let config = ssh_dir.join(SSH_CLIENT_CONFIG);
    if fs::symlink_metadata(&config).is_ok() {
        let dst = stage.join(SSH_CLIENT_CONFIG);
        match fs::read(&config) {
            Ok(content) => {
                if let Err(e) = write_copy(&dst, &content) {
                    super::note(&format!(
                        "kubeadp-agent sandbox warning: cannot write the ssh configuration copy {dst:?}: {e}; \
                         the run starts without it"
                    ));
                }
            }
            Err(e) => {
                super::note(&format!(
                    "kubeadp-agent sandbox warning: cannot read {config:?}: {e}; the run starts without it"
                ));
                if let Err(e) = write_copy(&dst, b"") {
                    super::note(&format!(
                        "kubeadp-agent sandbox warning: cannot write the ssh configuration copy {dst:?}: {e}; \
                         the run starts without it"
                    ));
                }
            }
        }
    }

    // The ssh_config.d snippets: only regular files (a symlink is followed to
    // its target), in a stable order, skipping the key-like names. The stage
    // directory is created even when it stays empty: bound over the original
    // directory it keeps its unreadable entries out of the run too.
    let snippets = ssh_dir.join(SSH_CLIENT_CONFIG_D);
    if is_dir(&snippets) {
        let dst = stage.join(SSH_CLIENT_CONFIG_D);
        if fs::create_dir_all(&dst).is_err() {
            super::note(&format!(
                "kubeadp-agent sandbox warning: cannot create the ssh configuration snippet stage {dst:?}; \
                 the run starts with the pod ssh configuration"
            ));
            return;
        }
        let _ = fs::set_permissions(&dst, fs::Permissions::from_mode(0o755));
        let entries = match fs::read_dir(&snippets) {
            Ok(rd) => rd
                .filter_map(|e| e.ok().map(|e| e.path()))
                .collect::<Vec<_>>(),
            Err(e) => {
                super::note(&format!(
                    "kubeadp-agent sandbox warning: cannot read {snippets:?}: {e}; the run starts without it"
                ));
                return;
            }
        };
        let mut entries = entries;
        entries.sort();
        for entry in entries {
            let Some(name) = entry.file_name().and_then(|n| n.to_str()) else {
                continue;
            };
            if is_key_like_name(name) {
                continue;
            }
            if is_regular_file(&entry) {
                match fs::read(&entry) {
                    Ok(content) => {
                        let dst = dst.join(name);
                        if let Err(e) = write_copy(&dst, &content) {
                            super::note(&format!(
                                "kubeadp-agent sandbox warning: cannot write the ssh configuration copy {dst:?}: {e}; \
                                 the run starts without it"
                            ));
                        }
                    }
                    Err(e) => {
                        super::note(&format!(
                            "kubeadp-agent sandbox warning: cannot read {entry:?}: {e}; the run starts without it"
                        ));
                    }
                }
                continue;
            }
            // Present but not a readable file (a broken symlink, a
            // subdirectory, ...): the run starts without it. The directory
            // bind of the stage keeps the original entry out of the run.
            if fs::symlink_metadata(&entry).is_ok() {
                super::note(&format!(
                    "kubeadp-agent sandbox warning: cannot read {entry:?}: not a readable file; the run starts without it"
                ));
            }
        }
    }
}

/// Stages a user-owned copy of the pod's ssh client configuration for a run
/// and returns the (source, destination) bind pairs that expose it at the
/// original paths, together with the guard keeping the staging directory alive
/// (the bind sources live on it). Returns `None` when the pod has no `/etc/ssh`
/// to copy, when the stage cannot be created, or when no original path matches
/// a copy (nothing to replace). The staging is lenient: a failure to copy never
/// fails the run (matching [`copy_client_config`]).
///
/// The stage lives under `/var/tmp` (a directory every container image
/// provides) rather than `/tmp`: the sandbox overmounts `/tmp` with a fresh
/// tmpfs before the config binds are applied, so a stage sourced from `/tmp`
/// would resolve to the empty tmpfs and the binds would fail.
pub fn ssh_pairs_for_run() -> Option<(tempfile::TempDir, Vec<(PathBuf, PathBuf)>)> {
    if !is_dir(Path::new(SSH_CLIENT_DIR)) {
        return None;
    }
    let stage = match tempfile::Builder::new()
        .prefix("kubeadp-ssh-")
        .tempdir_in(Path::new("/var/tmp"))
    {
        Ok(d) => d,
        Err(e) => {
            super::note(&format!(
                "kubeadp-agent sandbox warning: cannot create the ssh configuration stage: {e}; \
                 the run starts with the pod ssh configuration"
            ));
            return None;
        }
    };
    copy_client_config(Path::new(SSH_CLIENT_DIR), stage.path());
    let pairs = exposed_pairs(stage.path(), Path::new(SSH_CLIENT_DIR));
    if pairs.is_empty() {
        return None;
    }
    Some((stage, pairs))
}

/// The (source, destination) pairs that must be bound so that the run sees
/// the copies at the original paths: the `ssh_config` file and the
/// `ssh_config.d` directory, each only when the stage copy exists and the
/// original in `ssh_dir` exists with the same kind (a file for the file, a
/// directory for the directory). A missing original means there is nothing
/// to replace.
pub fn exposed_pairs(stage: &Path, ssh_dir: &Path) -> Vec<(PathBuf, PathBuf)> {
    let mut out = Vec::new();
    let file_src = stage.join(SSH_CLIENT_CONFIG);
    let file_dst = ssh_dir.join(SSH_CLIENT_CONFIG);
    if is_regular_file(&file_src) && is_regular_file(&file_dst) {
        out.push((file_src, file_dst));
    }
    let dir_src = stage.join(SSH_CLIENT_CONFIG_D);
    let dir_dst = ssh_dir.join(SSH_CLIENT_CONFIG_D);
    if is_dir(&dir_src) && is_dir(&dir_dst) {
        out.push((dir_src, dir_dst));
    }
    out
}

/// Writes `content` to `path` as a regular file with mode 0644 (the owner is
/// the caller, the run's user). Returns `Err` on failure; the caller warns.
fn write_copy(path: &Path, content: &[u8]) -> Result<(), std::io::Error> {
    use std::io::Write;
    let mut file = fs::OpenOptions::new()
        .write(true)
        .create(true)
        .truncate(true)
        .open(path)?;
    file.write_all(content)?;
    file.set_permissions(fs::Permissions::from_mode(0o644))?;
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    /// Builds a source ssh directory: an `ssh_config` file (plain, behind a
    /// symlink, or a broken symlink) and an `ssh_config.d` directory with the
    /// given entries; a `<link>` entry is a symlink to a file created next to
    /// it (a mounted configuration shows its files as links), a `<broken>`
    /// entry a broken symlink.
    fn make_ssh_dir(dir: &Path, config: Option<&str>, entries: &[(&str, &str)]) {
        fs::create_dir_all(dir).unwrap();
        if let Some(content) = config {
            let dst = dir.join(SSH_CLIENT_CONFIG);
            match content {
                "<broken>" => {
                    std::os::unix::fs::symlink(dir.join("nowhere"), &dst).unwrap();
                }
                _ => {
                    // Behind a symlink, as a mounted configuration: the copy
                    // must show the file, not the link.
                    let target = dir.join("real-ssh-config");
                    fs::write(&target, content).unwrap();
                    std::os::unix::fs::symlink(&target, &dst).unwrap();
                }
            }
        }
        let snippets = dir.join(SSH_CLIENT_CONFIG_D);
        fs::create_dir_all(&snippets).unwrap();
        for (name, content) in entries {
            let dst = snippets.join(name);
            match *content {
                "<broken>" => {
                    std::os::unix::fs::symlink(dst.with_file_name("nowhere"), &dst).unwrap();
                }
                "<link>" => {
                    let target = dir.join(format!("real-{name}"));
                    fs::write(&target, format!("content of {name}")).unwrap();
                    std::os::unix::fs::symlink(&target, &dst).unwrap();
                }
                _ => {
                    fs::write(&dst, content).unwrap();
                }
            }
        }
    }

    #[test]
    fn test_key_like_names() {
        assert!(is_key_like_name("ssh_host_ed25519_key"));
        assert!(is_key_like_name("ssh_host_ed25519_key.pub"));
        assert!(is_key_like_name("sshd_config"));
        assert!(is_key_like_name("id_ed25519_key"));
        assert!(is_key_like_name("deploy.key"));
        assert!(is_key_like_name("id_ed25519"));
        assert!(!is_key_like_name("hydra.conf"));
        assert!(!is_key_like_name("known_hosts"));
        assert!(!is_key_like_name("ssh_config"));
        assert!(!is_key_like_name("id_ed25519.conf"));
        assert!(!is_key_like_name("identity.conf"));
    }

    #[test]
    fn test_copies_config_and_snippets_by_content() {
        let src = tempfile::tempdir().unwrap();
        let stage = tempfile::tempdir().unwrap().path().join("stage");
        make_ssh_dir(
            src.path(),
            Some("Include /etc/ssh/ssh_config.d/*.conf\n"),
            &[
                ("hydra.conf", "AddressFamily inet6\n"),
                ("zz-plain.conf", "plain\n"),
                ("aa-linked.conf", "<link>"),
            ],
        );
        copy_client_config(src.path(), &stage);

        // The config arrives as a plain file with the content of the file its
        // symlink pointed at.
        let config = stage.join(SSH_CLIENT_CONFIG);
        assert!(config.is_file(), "no plain ssh_config copy: {config:?}");
        assert_eq!(
            fs::read_to_string(&config).unwrap(),
            "Include /etc/ssh/ssh_config.d/*.conf\n"
        );
        let m = fs::metadata(&config).unwrap();
        assert_eq!(m.mode() & 0o777, 0o644, "the ssh_config copy must be 0644");
        assert_eq!(
            m.uid(),
            unsafe { libc::geteuid() },
            "the copy must belong to the run's user"
        );

        // The snippets arrive with their own content (the symlinked one
        // follows its target); the target files are not part of the stage.
        let snippets = stage.join(SSH_CLIENT_CONFIG_D);
        assert!(snippets.is_dir());
        assert_eq!(
            fs::metadata(&snippets).unwrap().mode() & 0o777,
            0o755,
            "the snippet directory must be 0755"
        );
        assert_eq!(
            fs::read_to_string(snippets.join("hydra.conf")).unwrap(),
            "AddressFamily inet6\n"
        );
        assert_eq!(
            fs::read_to_string(snippets.join("zz-plain.conf")).unwrap(),
            "plain\n"
        );
        assert_eq!(
            fs::read_to_string(snippets.join("aa-linked.conf")).unwrap(),
            "content of aa-linked.conf"
        );
        assert!(!stage.join("real-aa-linked.conf").exists());
    }

    #[test]
    fn test_never_copies_key_like_files() {
        let src = tempfile::tempdir().unwrap();
        let stage = tempfile::tempdir().unwrap().path().join("stage");
        make_ssh_dir(
            src.path(),
            Some("c\n"),
            &[
                ("hydra.conf", "ok\n"),
                ("ssh_host_ed25519_key", "PRIVATE"),
                ("ssh_host_ed25519_key.pub", "PUB"),
                ("sshd_config", "DAEMON"),
                ("id_ed25519_key", "PRIVATE"),
                ("id_ed25519", "PRIVATE"),
                ("deploy.key", "PRIVATE"),
                ("id_ed25519.conf", "snippet, not a key\n"),
            ],
        );
        copy_client_config(src.path(), &stage);
        let snippets = stage.join(SSH_CLIENT_CONFIG_D);
        let mut names: Vec<String> = fs::read_dir(&snippets)
            .unwrap()
            .filter_map(|e| e.ok().map(|e| e.file_name().to_string_lossy().into_owned()))
            .collect();
        names.sort();
        assert_eq!(
            names,
            vec!["hydra.conf", "id_ed25519.conf"],
            "only client configuration may be copied: {names:?}"
        );
    }

    #[test]
    fn test_unreadable_sources_start_the_run_without_them() {
        let src = tempfile::tempdir().unwrap();
        let stage = tempfile::tempdir().unwrap().path().join("stage");
        // An unreadable regular file needs a non-root caller to fail: skip
        // that part under root (root reads mode 000 files too).
        let non_root = unsafe { libc::geteuid() } != 0;
        let cfg = src.path().join(SSH_CLIENT_CONFIG);
        if non_root {
            fs::write(&cfg, "secret\n").unwrap();
            fs::set_permissions(&cfg, fs::Permissions::from_mode(0o000)).unwrap();
        } else {
            fs::write(&cfg, "secret\n").unwrap();
        }
        make_ssh_dir(
            src.path(),
            None, // the config file is set up above
            &[("secret.conf", "<broken>"), ("hidden.conf", "x\n")],
        );
        if non_root {
            fs::write(
                src.path().join(SSH_CLIENT_CONFIG_D).join("hidden.conf"),
                "secret\n",
            )
            .unwrap();
            fs::set_permissions(
                src.path().join(SSH_CLIENT_CONFIG_D).join("hidden.conf"),
                fs::Permissions::from_mode(0o000),
            )
            .unwrap();
        }
        copy_client_config(src.path(), &stage);

        if non_root {
            // The unreadable ssh_config is replaced by an empty copy: the run
            // starts without it, and the bind of the copy hides the original.
            assert_eq!(
                fs::read_to_string(stage.join(SSH_CLIENT_CONFIG)).unwrap(),
                "",
                "an unreadable ssh_config must be replaced by an empty copy"
            );
            assert!(!stage.join(SSH_CLIENT_CONFIG_D).join("hidden.conf").exists());
        }
        // The broken symlink is skipped in every case (the directory bind of
        // the stage keeps it out of the run).
        assert!(!stage.join(SSH_CLIENT_CONFIG_D).join("secret.conf").exists());
    }

    #[test]
    fn test_broken_config_symlink_gets_an_empty_copy() {
        let src = tempfile::tempdir().unwrap();
        let stage = tempfile::tempdir().unwrap().path().join("stage");
        make_ssh_dir(src.path(), Some("<broken>"), &[]);
        copy_client_config(src.path(), &stage);
        assert_eq!(
            fs::read_to_string(stage.join(SSH_CLIENT_CONFIG)).unwrap(),
            "",
            "a broken ssh_config symlink is unreadable: an empty copy hides it"
        );
    }

    #[test]
    fn test_missing_sources_cannot_fail() {
        let src = tempfile::tempdir().unwrap(); // an empty directory: no ssh at all
        let stage = tempfile::tempdir().unwrap().path().join("stage");
        copy_client_config(src.path(), &stage);
        assert!(stage.is_dir(), "the stage is created");
        assert!(!stage.join(SSH_CLIENT_CONFIG).exists());
        assert!(!stage.join(SSH_CLIENT_CONFIG_D).exists());

        let absent = src.path().join("definitely-absent");
        copy_client_config(&absent, &stage.join("other"));
        assert!(stage.join("other").is_dir());
    }

    #[test]
    fn test_exposed_pairs_need_the_stage_copy_and_the_original() {
        let work = tempfile::tempdir().unwrap();
        let stage = work.path().join("stage");
        let pod = work.path().join("pod-etc-ssh");

        // Nothing on either side: no pairs.
        fs::create_dir_all(&stage).unwrap();
        assert!(exposed_pairs(&stage, &pod).is_empty());

        // A stage copy without the original: no pair (never create targets).
        fs::write(stage.join(SSH_CLIENT_CONFIG), "x").unwrap();
        assert!(exposed_pairs(&stage, &pod).is_empty());

        // Both sides, matching kinds: both pairs.
        fs::create_dir_all(pod.join(SSH_CLIENT_CONFIG_D)).unwrap();
        fs::write(pod.join(SSH_CLIENT_CONFIG), "c").unwrap();
        fs::create_dir_all(stage.join(SSH_CLIENT_CONFIG_D)).unwrap();
        fs::write(stage.join(SSH_CLIENT_CONFIG), "c").unwrap();
        let pairs = exposed_pairs(&stage, &pod);
        assert_eq!(
            pairs,
            vec![
                (stage.join(SSH_CLIENT_CONFIG), pod.join(SSH_CLIENT_CONFIG)),
                (
                    stage.join(SSH_CLIENT_CONFIG_D),
                    pod.join(SSH_CLIENT_CONFIG_D)
                ),
            ],
            "the file pair precedes the directory pair: {pairs:?}"
        );

        // A file where the stage has a directory: no pair for it.
        let pod2 = work.path().join("pod2-etc-ssh");
        fs::create_dir_all(&pod2).unwrap();
        fs::write(pod2.join(SSH_CLIENT_CONFIG), "c").unwrap();
        fs::write(pod2.join(SSH_CLIENT_CONFIG_D), "a file, not a directory").unwrap();
        assert_eq!(
            exposed_pairs(&stage, &pod2),
            vec![(stage.join(SSH_CLIENT_CONFIG), pod2.join(SSH_CLIENT_CONFIG))]
        );
    }
}
