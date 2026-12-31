//! Pseudoterminal pairs for interactive children (sessions, sign-in flows).

use std::ffi::CStr;
use std::io::{Error, Result};
use std::os::fd::{AsRawFd, FromRawFd, OwnedFd};
use std::os::unix::fs::OpenOptionsExt;

/// Allocates a pseudoterminal and returns `(master, slave)`.
///
/// Both descriptors are close-on-exec from the moment they exist: another
/// thread may start a program at any time, and a flag set afterwards would
/// leave a window in which that program inherits this terminal.
pub fn open_pty() -> Result<(OwnedFd, OwnedFd)> {
    // SAFETY: `posix_openpt` returns a fresh, owned fd or -1.
    let raw = unsafe { libc::posix_openpt(libc::O_RDWR | libc::O_NOCTTY | libc::O_CLOEXEC) };
    if raw < 0 {
        return Err(Error::last_os_error());
    }
    // SAFETY: `raw` is a valid fd that nothing else owns.
    let master = unsafe { OwnedFd::from_raw_fd(raw) };
    // SAFETY: `master` is a valid, owned fd.
    if unsafe { libc::grantpt(raw) } != 0 || unsafe { libc::unlockpt(raw) } != 0 {
        return Err(Error::last_os_error());
    }
    let mut name: [libc::c_char; 128] = [0; 128];
    // SAFETY: the buffer is writable for its whole length.
    let rc = unsafe { libc::ptsname_r(master.as_raw_fd(), name.as_mut_ptr(), name.len()) };
    if rc != 0 {
        return Err(Error::from_raw_os_error(rc));
    }
    // SAFETY: `ptsname_r` succeeded, so the buffer holds a NUL-terminated string.
    let path = unsafe { CStr::from_ptr(name.as_ptr()) }.to_string_lossy();
    // The standard library opens every file close-on-exec.
    let slave = std::fs::OpenOptions::new()
        .read(true)
        .write(true)
        .custom_flags(libc::O_NOCTTY)
        .open(&*path)
        .map_err(|e| Error::new(e.kind(), format!("could not open {path}: {e}")))?;
    Ok((master, OwnedFd::from(slave)))
}
