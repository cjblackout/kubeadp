// Copyright Contributors to the kubeadp project

//! Compactions that run before a retry starts.
//!
//! An engine may need minutes for a compaction, so the retry is answered when
//! the attempt is claimed and the rest happens on a thread of the agent. This
//! registry is what the rest of the agent knows about that time: the job is
//! alive and busy although it has no process, and a kill or a pause ends the
//! compaction instead of a process.

use std::cell::RefCell;
use std::collections::HashMap;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, LazyLock, Mutex, MutexGuard};
use std::time::{Duration, Instant};

/// The attempts that are compacting now, each with its stop flag.
static COMPACTING: LazyLock<Mutex<HashMap<String, Arc<AtomicBool>>>> =
    LazyLock::new(Mutex::default);

thread_local! {
    static OWN: RefCell<Option<String>> = const { RefCell::new(None) };
}

/// How long a stop waits for the program of the compaction to end.
const STOP_LIMIT: Duration = Duration::from_secs(10);

fn compacting() -> MutexGuard<'static, HashMap<String, Arc<AtomicBool>>> {
    COMPACTING.lock().unwrap_or_else(|e| e.into_inner())
}

/// A claimed attempt from the claim until its program is started. The caller
/// holds the conversation writer mark of the job for longer than this value.
pub struct RetryCompaction {
    job_id: String,
    stop: Arc<AtomicBool>,
}

impl RetryCompaction {
    pub fn begin(job_id: &str) -> Self {
        // Keeps the job `running` without a process.
        crate::core::job::register_active_start(job_id);
        let stop = Arc::<AtomicBool>::default();
        compacting().insert(job_id.to_string(), Arc::clone(&stop));
        Self {
            job_id: job_id.to_string(),
            stop,
        }
    }

    pub fn stopped(&self) -> bool {
        self.stop.load(Ordering::SeqCst)
    }

    /// Ends the time in which the attempt can be stopped here. Returns `false`
    /// when it was stopped before: then nothing may be started.
    pub fn finish(&self) -> bool {
        let mut map = compacting();
        map.remove(&self.job_id);
        !self.stopped()
    }

    /// Runs the compaction of this attempt on the current thread.
    pub fn run<T>(&self, compact: impl FnOnce() -> T) -> T {
        OWN.set(Some(self.job_id.clone()));
        let result = compact();
        OWN.set(None);
        result
    }
}

impl Drop for RetryCompaction {
    fn drop(&mut self) {
        compacting().remove(&self.job_id);
        crate::core::job::unregister_active_start(&self.job_id);
    }
}

/// Whether the job is compacting before a retry.
pub fn is_compacting(job_id: &str) -> bool {
    compacting()
        .get(job_id)
        .is_some_and(|stop| !stop.load(Ordering::SeqCst))
}

/// Whether the current thread compacts this job before a retry. The attempt has
/// claimed the job and its conversation for it, so neither is in the way.
pub fn is_own(job_id: &str) -> bool {
    OWN.with_borrow(|own| own.as_deref() == Some(job_id))
}

/// The stop flag of the job's compaction; one that is never set without one.
pub fn stop_flag(job_id: &str) -> Arc<AtomicBool> {
    compacting().get(job_id).cloned().unwrap_or_default()
}

/// Stops the compaction before a retry and waits for the end of its program.
/// Returns `false` when the job is not compacting.
pub fn stop(job_id: &str) -> bool {
    match compacting().get(job_id) {
        Some(stop) => stop.store(true, Ordering::SeqCst),
        None => return false,
    }
    let end = Instant::now() + STOP_LIMIT;
    while crate::core::job::is_conversation_written(job_id) && Instant::now() < end {
        std::thread::sleep(Duration::from_millis(20));
    }
    true
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_stop_wins_only_before_the_attempt_goes_on() {
        let attempt = RetryCompaction::begin("compacting-stop");
        assert!(is_compacting("compacting-stop"));
        assert!(stop("compacting-stop"));
        assert!(!is_compacting("compacting-stop"));
        assert!(stop_flag("compacting-stop").load(Ordering::SeqCst));
        assert!(!attempt.finish(), "a stopped attempt must not start");
        drop(attempt);

        let attempt = RetryCompaction::begin("compacting-stop");
        assert!(attempt.finish());
        assert!(
            !stop("compacting-stop"),
            "a started attempt is ended by its process"
        );
        assert!(crate::core::job::is_active_start("compacting-stop"));
        drop(attempt);
        assert!(!crate::core::job::is_active_start("compacting-stop"));
    }

    #[test]
    fn only_the_thread_of_the_compaction_owns_it() {
        let attempt = RetryCompaction::begin("compacting-own");
        assert!(!is_own("compacting-own"));
        attempt.run(|| {
            assert!(is_own("compacting-own"));
            assert!(!is_own("compacting-other"));
            std::thread::spawn(|| assert!(!is_own("compacting-own")))
                .join()
                .unwrap();
        });
        assert!(!is_own("compacting-own"));
    }
}
