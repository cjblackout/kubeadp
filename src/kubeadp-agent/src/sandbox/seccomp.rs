// Copyright Contributors to the kubeadp project

//! Kernel-side limits of a run, applied right before its program starts and
//! inherited by everything it starts: a system call filter, no capabilities to
//! regain and a bound on processes and open files.
//!
//! The filter refuses what no engine or build tool needs and what sandbox
//! escapes are made of. It is the same on every backend, because all of them
//! start the program through [`super::exec::exec_target`]; the namespaces and
//! mounts of the sandbox itself are finished by then.

use std::collections::BTreeMap;
use std::io;

use seccompiler::{
    apply_filter, BpfProgram, SeccompAction, SeccompCmpArgLen, SeccompCmpOp, SeccompCondition,
    SeccompFilter, SeccompRule, TargetArch,
};

#[cfg(target_arch = "x86_64")]
const ARCH: TargetArch = TargetArch::x86_64;
#[cfg(target_arch = "aarch64")]
const ARCH: TargetArch = TargetArch::aarch64;

/// Missing in `libc` for aarch64 with musl.
#[cfg(target_arch = "aarch64")]
const SYS_KEXEC_FILE_LOAD: libc::c_long = 294;
#[cfg(not(target_arch = "aarch64"))]
const SYS_KEXEC_FILE_LOAD: libc::c_long = libc::SYS_kexec_file_load;

/// The type of the first argument of `setrlimit`.
#[cfg(target_env = "musl")]
type LimitName = libc::c_int;
#[cfg(not(target_env = "musl"))]
type LimitName = libc::__rlimit_resource_t;

/// Refused with `EPERM`, whatever the arguments are.
const REFUSED: &[libc::c_long] = &[
    // Mounts and namespaces.
    libc::SYS_mount,
    libc::SYS_umount2,
    libc::SYS_pivot_root,
    libc::SYS_open_tree,
    libc::SYS_move_mount,
    libc::SYS_fsopen,
    libc::SYS_fsconfig,
    libc::SYS_fsmount,
    libc::SYS_fspick,
    libc::SYS_mount_setattr,
    libc::SYS_setns,
    // Other processes.
    libc::SYS_ptrace,
    libc::SYS_process_vm_readv,
    libc::SYS_process_vm_writev,
    libc::SYS_pidfd_getfd,
    // Kernel interfaces with a large attack surface.
    libc::SYS_bpf,
    libc::SYS_perf_event_open,
    libc::SYS_userfaultfd,
    libc::SYS_io_uring_setup,
    libc::SYS_io_uring_enter,
    libc::SYS_io_uring_register,
    // Keys of the kernel are not separated by namespaces.
    libc::SYS_keyctl,
    libc::SYS_add_key,
    libc::SYS_request_key,
    // The machine itself.
    libc::SYS_kexec_load,
    SYS_KEXEC_FILE_LOAD,
    libc::SYS_init_module,
    libc::SYS_finit_module,
    libc::SYS_delete_module,
    libc::SYS_open_by_handle_at,
    libc::SYS_reboot,
    libc::SYS_swapon,
    libc::SYS_swapoff,
    libc::SYS_acct,
    libc::SYS_syslog,
];

/// Namespaces of `clone` and `unshare`.
const NAMESPACES: &[libc::c_int] = &[
    libc::CLONE_NEWNS,
    libc::CLONE_NEWCGROUP,
    libc::CLONE_NEWUTS,
    libc::CLONE_NEWIPC,
    libc::CLONE_NEWUSER,
    libc::CLONE_NEWPID,
    libc::CLONE_NEWNET,
];
/// Only for `unshare`: in `clone` this bit belongs to the exit signal.
const CLONE_NEWTIME: libc::c_int = 0x80;

/// Processes and threads. A parallel build of a large project stays far below.
const MAX_PROCESSES: libc::rlim_t = 4096;
const MAX_OPEN_FILES: libc::rlim_t = 65536;

/// The numbers under which a system call can be reached. On x86_64 the x32
/// calls pass the architecture check of the filter; some have their own number.
fn numbers(call: libc::c_long) -> Vec<i64> {
    #[cfg(target_arch = "x86_64")]
    {
        const X32: i64 = 0x4000_0000;
        let own = match call {
            libc::SYS_ptrace => Some(521),
            libc::SYS_kexec_load => Some(528),
            libc::SYS_process_vm_readv => Some(539),
            libc::SYS_process_vm_writev => Some(540),
            _ => None,
        };
        [Some(call), Some(call | X32), own.map(|n| n | X32)]
            .into_iter()
            .flatten()
            .collect()
    }
    #[cfg(not(target_arch = "x86_64"))]
    vec![call]
}

/// One rule per flag: a call matches when its first argument has any of them.
fn any_flag(flags: impl IntoIterator<Item = libc::c_int>) -> Result<Vec<SeccompRule>, String> {
    flags
        .into_iter()
        .map(|flag| {
            let flag = u64::from(flag.unsigned_abs());
            SeccompCondition::new(
                0,
                SeccompCmpArgLen::Qword,
                SeccompCmpOp::MaskedEq(flag),
                flag,
            )
            .and_then(|condition| SeccompRule::new(vec![condition]))
            .map_err(|e| e.to_string())
        })
        .collect()
}

fn program(
    rules: BTreeMap<i64, Vec<SeccompRule>>,
    errno: libc::c_int,
) -> Result<BpfProgram, String> {
    SeccompFilter::new(
        rules,
        SeccompAction::Allow,
        SeccompAction::Errno(errno.unsigned_abs()),
        ARCH,
    )
    .and_then(BpfProgram::try_from)
    .map_err(|e| e.to_string())
}

/// Builds the filters. A filter has one error number, hence two of them.
fn filters() -> Result<Vec<BpfProgram>, String> {
    let mut refused = BTreeMap::new();
    for call in REFUSED {
        for number in numbers(*call) {
            refused.insert(number, Vec::new());
        }
    }
    for number in numbers(libc::SYS_clone) {
        refused.insert(number, any_flag(NAMESPACES.iter().copied())?);
    }
    for number in numbers(libc::SYS_unshare) {
        refused.insert(
            number,
            any_flag(NAMESPACES.iter().copied().chain([CLONE_NEWTIME]))?,
        );
    }
    // The flags of clone3 are in memory, where a filter cannot look. "Unknown
    // system call" makes the C libraries use clone instead.
    let unknown = numbers(libc::SYS_clone3)
        .into_iter()
        .map(|number| (number, Vec::new()))
        .collect();
    Ok(vec![
        program(refused, libc::EPERM)?,
        program(unknown, libc::ENOSYS)?,
    ])
}

/// Empties the capability bounding set, so that no program can bring a
/// capability back. Without the right to do so there is none to lose.
fn drop_capabilities() {
    unsafe {
        libc::prctl(
            libc::PR_CAP_AMBIENT,
            libc::PR_CAP_AMBIENT_CLEAR_ALL,
            0,
            0,
            0,
        );
        for capability in 0..64 {
            if libc::prctl(libc::PR_CAPBSET_READ, capability, 0, 0, 0) == 1 {
                libc::prctl(libc::PR_CAPBSET_DROP, capability, 0, 0, 0);
            }
        }
    }
}

/// Lowers a limit of the process; a lower one that exists stays.
fn limit(resource: LimitName, max: libc::rlim_t) -> io::Result<()> {
    let mut current = libc::rlimit {
        rlim_cur: 0,
        rlim_max: 0,
    };
    if unsafe { libc::getrlimit(resource, &mut current) } != 0 {
        return Err(io::Error::last_os_error());
    }
    let wanted = libc::rlimit {
        rlim_cur: current.rlim_cur.min(max),
        rlim_max: current.rlim_max.min(max),
    };
    if unsafe { libc::setrlimit(resource, &wanted) } != 0 {
        return Err(io::Error::last_os_error());
    }
    Ok(())
}

/// Restricts the calling process for good. To be called last, right before the
/// program of the run starts. An error means that the run must not start.
pub fn restrict_process() -> Result<(), String> {
    limit(libc::RLIMIT_NPROC, MAX_PROCESSES).map_err(|e| format!("process limit: {e}"))?;
    limit(libc::RLIMIT_NOFILE, MAX_OPEN_FILES).map_err(|e| format!("open file limit: {e}"))?;
    drop_capabilities();
    for filter in filters()? {
        apply_filter(&filter).map_err(|e| format!("system call filter: {e}"))?;
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::os::unix::process::CommandExt;
    use std::process::Command;

    const PROBE: &str = "sandbox::seccomp::tests::probe_inside_a_restricted_process";
    const PROBE_ENV: &str = "KUBEADP_TEST_SECCOMP_PROBE";

    fn errno_of(call: libc::c_long, args: [libc::c_long; 3]) -> i32 {
        let result = unsafe { libc::syscall(call, args[0], args[1], args[2]) };
        if result < 0 {
            io::Error::last_os_error().raw_os_error().unwrap_or(0)
        } else {
            0
        }
    }

    /// Not a test of its own: runs in the process the next test starts.
    #[test]
    fn probe_inside_a_restricted_process() {
        if std::env::var_os(PROBE_ENV).is_none() {
            return;
        }
        for call in REFUSED {
            assert_eq!(errno_of(*call, [-1, 0, 0]), libc::EPERM, "call {call}");
        }
        for flag in NAMESPACES.iter().chain(&[CLONE_NEWTIME]) {
            let args = [libc::c_long::from(*flag), 0, 0];
            assert_eq!(errno_of(libc::SYS_unshare, args), libc::EPERM);
        }
        let with_user_namespace = libc::c_long::from(libc::CLONE_NEWUSER | libc::SIGCHLD);
        assert_eq!(
            errno_of(libc::SYS_clone, [with_user_namespace, 0, 0]),
            libc::EPERM
        );
        assert_eq!(errno_of(libc::SYS_clone3, [0, 0, 0]), libc::ENOSYS);
        #[cfg(target_arch = "x86_64")]
        for call in [libc::SYS_mount | 0x4000_0000, 521 | 0x4000_0000] {
            // A kernel without x32 may answer before the filter does.
            let answer = errno_of(call, [-1, 0, 0]);
            assert!(
                [libc::EPERM, libc::ENOSYS].contains(&answer),
                "x32 call {call}: {answer}"
            );
        }

        // What every engine and build needs still works.
        assert_eq!(std::thread::spawn(|| 7).join().unwrap(), 7);
        let shell = Command::new("sh")
            .args(["-c", "(echo one; echo two) | wc -l"])
            .output()
            .unwrap();
        assert_eq!(String::from_utf8_lossy(&shell.stdout).trim(), "2");

        for (resource, max) in [
            (libc::RLIMIT_NPROC, MAX_PROCESSES),
            (libc::RLIMIT_NOFILE, MAX_OPEN_FILES),
        ] {
            let mut now = libc::rlimit {
                rlim_cur: 0,
                rlim_max: 0,
            };
            assert_eq!(unsafe { libc::getrlimit(resource, &mut now) }, 0);
            assert!(now.rlim_max <= max);
        }
        println!("probe finished");
    }

    #[test]
    fn a_restricted_process_can_work_but_not_break_out() {
        let mut probe = Command::new(std::env::current_exe().unwrap());
        probe
            .args(["--exact", PROBE, "--nocapture", "--test-threads=1"])
            .env(PROBE_ENV, "1");
        unsafe {
            probe.pre_exec(|| restrict_process().map_err(io::Error::other));
        }
        let output = probe.output().unwrap();
        let text = format!(
            "{}{}",
            String::from_utf8_lossy(&output.stdout),
            String::from_utf8_lossy(&output.stderr)
        );
        assert!(output.status.success(), "{text}");
        assert!(text.contains("probe finished"), "{text}");
    }
}
