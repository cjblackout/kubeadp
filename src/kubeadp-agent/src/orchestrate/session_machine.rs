//! Pure state machine for a single supervised agent session.
//!
//! `Session::step` performs no I/O, clock reads, process spawning, or logging.
//! It transitions `Phase` on each `Input` and returns `Vec<Action>` for the
//! imperative runner to execute.

use std::time::Instant;

use crate::orchestrate::state::SessionStatus;

/// Lifecycle phase of a supervised session.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Phase {
    Preparing,
    Starting,
    NeedsSignIn,
    Ready,
    Busy,
    Restarting,
    CoolingDown,
    Stopping,
    Ended,
    Failed,
}

impl Phase {
    /// Maps the internal phase to the published API status.
    pub fn as_status(self) -> SessionStatus {
        match self {
            Phase::Preparing | Phase::Starting | Phase::Restarting => SessionStatus::Starting,
            Phase::NeedsSignIn | Phase::Ready | Phase::Busy => SessionStatus::Running,
            Phase::CoolingDown => SessionStatus::Backoff,
            Phase::Stopping | Phase::Ended => SessionStatus::Stopped,
            Phase::Failed => SessionStatus::Failed,
        }
    }
}

/// Control commands arriving from the sessions REST API.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ApiCommand {
    Start,
    Stop,
    Restart,
    Delete,
    Message { text: String, synthetic: bool },
    SwitchRemoteControl { enabled: bool },
}

/// Every event that can drive the session state machine.
#[derive(Debug, Clone, PartialEq)]
pub enum Input {
    StartIteration,
    EngineReady,
    EngineUnavailable {
        reason: String,
    },
    Spawned {
        pid: u32,
    },
    SpawnFailed {
        reason: String,
    },
    OutputLine {
        line: String,
    },
    ProcessExit {
        code: Option<i32>,
        reason: Option<String>,
        uptime_secs: f64,
    },
    Timer,
    ApiCommand(ApiCommand),
    SignInChanged {
        signed_in: bool,
        generation: u64,
    },
    CredentialsDelivered,
    SettingsChanged,
    EngineEvent {
        kind: String,
        detail: Option<String>,
    },
    Signal,
}

/// Side effects emitted by `Session::step` for the runner to execute.
#[derive(Debug, Clone, PartialEq)]
pub enum Action {
    Spawn,
    Write {
        data: Vec<u8>,
    },
    Kill {
        reason: String,
    },
    Save,
    Publish {
        status: SessionStatus,
        reason: Option<String>,
    },
    Schedule {
        after_secs: f64,
    },
    Log {
        message: String,
    },
    RecordEvent {
        event: String,
        message: String,
    },
    MemoryFlush {
        final_flush: bool,
    },
}

/// Pure session state grouped by concern.
#[derive(Debug, Clone)]
pub struct Session {
    pub phase: Phase,
    pub pid: Option<u32>,
    pub restart_count: u32,
    pub crash_count: u32,
    pub max_crashes: u32,
    pub signed_in: bool,
    pub sign_in_gen: u64,
    pub pending_restart: bool,
    pub pending_rc_switch: Option<bool>,
    pub last_output_at: Option<Instant>,
    pub hang_timeout_secs: f64,
    pub failed_cooldown_secs: f64,
    pub base_backoff_secs: f64,
}

impl Session {
    pub fn new(
        max_crashes: u32,
        hang_timeout_secs: f64,
        failed_cooldown_secs: f64,
        base_backoff_secs: f64,
    ) -> Self {
        Self {
            phase: Phase::Preparing,
            pid: None,
            restart_count: 0,
            crash_count: 0,
            max_crashes: max_crashes.max(1),
            signed_in: true,
            sign_in_gen: 0,
            pending_restart: false,
            pending_rc_switch: None,
            last_output_at: None,
            hang_timeout_secs,
            failed_cooldown_secs,
            base_backoff_secs,
        }
    }

    /// Pure state transition function: no I/O, clock reads, or side effects.
    pub fn step(&mut self, input: Input, now: Instant) -> Vec<Action> {
        let mut actions = Vec::new();
        match input {
            Input::Signal => {
                self.transition(Phase::Stopping, None, &mut actions);
                if self.pid.is_some() {
                    actions.push(Action::Kill {
                        reason: "shutdown signal".to_string(),
                    });
                }
                actions.push(Action::MemoryFlush { final_flush: true });
                actions.push(Action::Save);
            }
            Input::StartIteration => {
                self.transition(Phase::Preparing, None, &mut actions);
                actions.push(Action::Save);
            }
            Input::EngineReady => {
                if self.phase == Phase::Preparing {
                    self.transition(Phase::Starting, None, &mut actions);
                    actions.push(Action::Spawn);
                }
            }
            Input::EngineUnavailable { reason } => {
                self.transition(Phase::CoolingDown, Some(reason.clone()), &mut actions);
                actions.push(Action::RecordEvent {
                    event: "error".to_string(),
                    message: reason,
                });
                actions.push(Action::Schedule {
                    after_secs: self.base_backoff_secs,
                });
                actions.push(Action::Save);
            }
            Input::Spawned { pid } => {
                self.pid = Some(pid);
                self.last_output_at = Some(now);
                let next = if self.signed_in {
                    Phase::Ready
                } else {
                    Phase::NeedsSignIn
                };
                self.transition(next, None, &mut actions);
                actions.push(Action::RecordEvent {
                    event: "started".to_string(),
                    message: format!("session process started (pid {pid})"),
                });
                actions.push(Action::Save);
            }
            Input::SpawnFailed { reason } => {
                self.pid = None;
                self.crash_count = self.crash_count.saturating_add(1);
                let next = if self.crash_count >= self.max_crashes {
                    Phase::Failed
                } else {
                    Phase::CoolingDown
                };
                self.transition(next, Some(reason.clone()), &mut actions);
                actions.push(Action::RecordEvent {
                    event: "error".to_string(),
                    message: reason,
                });
                let delay = if next == Phase::Failed {
                    self.failed_cooldown_secs
                } else {
                    self.base_backoff_secs
                };
                actions.push(Action::Schedule { after_secs: delay });
                actions.push(Action::Save);
            }
            Input::OutputLine { line } => {
                self.last_output_at = Some(now);
                if self.phase == Phase::Starting {
                    let next = if self.signed_in {
                        Phase::Ready
                    } else {
                        Phase::NeedsSignIn
                    };
                    self.transition(next, None, &mut actions);
                }
                if line.contains("compact_boundary") {
                    actions.push(Action::RecordEvent {
                        event: "compacted".to_string(),
                        message: "conversation compacted".to_string(),
                    });
                }
            }
            Input::EngineEvent { kind, detail } => {
                self.last_output_at = Some(now);
                match kind.as_str() {
                    "turn_started" => {
                        if self.phase == Phase::Ready {
                            self.transition(Phase::Busy, None, &mut actions);
                        }
                    }
                    "turn_finished" => {
                        actions.push(Action::MemoryFlush { final_flush: false });
                        if self.pending_restart || self.pending_rc_switch.is_some() {
                            self.pending_restart = false;
                            self.pending_rc_switch = None;
                            self.transition(Phase::Restarting, None, &mut actions);
                            actions.push(Action::Kill {
                                reason: "deferred restart".to_string(),
                            });
                        } else if self.phase == Phase::Busy {
                            self.transition(Phase::Ready, None, &mut actions);
                        }
                    }
                    "compacted" => {
                        actions.push(Action::RecordEvent {
                            event: "compacted".to_string(),
                            message: detail.unwrap_or_else(|| "compacted".to_string()),
                        });
                    }
                    _ => {}
                }
            }
            Input::SignInChanged {
                signed_in,
                generation,
            } => {
                let renewed = !self.signed_in && signed_in && generation > self.sign_in_gen;
                self.signed_in = signed_in;
                self.sign_in_gen = generation;
                if !signed_in && matches!(self.phase, Phase::Ready | Phase::Busy) {
                    self.transition(
                        Phase::NeedsSignIn,
                        Some("sign-in required".into()),
                        &mut actions,
                    );
                    actions.push(Action::Save);
                } else if renewed && self.phase == Phase::NeedsSignIn {
                    self.transition(Phase::Restarting, None, &mut actions);
                    if self.pid.is_some() {
                        actions.push(Action::Kill {
                            reason: "sign-in renewed".to_string(),
                        });
                    }
                    actions.push(Action::Save);
                }
            }
            Input::CredentialsDelivered | Input::SettingsChanged => {
                if self.phase == Phase::Ready {
                    self.transition(Phase::Restarting, None, &mut actions);
                    if self.pid.is_some() {
                        actions.push(Action::Kill {
                            reason: "settings updated".to_string(),
                        });
                    }
                } else if self.phase == Phase::Busy {
                    self.pending_restart = true;
                }
            }
            Input::Timer => {
                if self.hang_timeout_secs > 0.0
                    && matches!(self.phase, Phase::Ready | Phase::Busy)
                    && self.last_output_at.is_some_and(|t| {
                        now.saturating_duration_since(t).as_secs_f64() >= self.hang_timeout_secs
                    })
                {
                    actions.push(Action::RecordEvent {
                        event: "hang".to_string(),
                        message: "hang timeout exceeded".to_string(),
                    });
                    actions.push(Action::Kill {
                        reason: "hang timeout".to_string(),
                    });
                } else if matches!(self.phase, Phase::CoolingDown | Phase::Failed) {
                    self.crash_count = 0;
                    self.transition(Phase::Preparing, None, &mut actions);
                }
            }
            Input::ApiCommand(cmd) => match cmd {
                ApiCommand::Stop => {
                    self.transition(Phase::Stopping, None, &mut actions);
                    if self.pid.is_some() {
                        actions.push(Action::Kill {
                            reason: "stop requested".to_string(),
                        });
                    }
                    actions.push(Action::Save);
                }
                ApiCommand::Delete => {
                    self.transition(Phase::Stopping, None, &mut actions);
                    if self.pid.is_some() {
                        actions.push(Action::Kill {
                            reason: "session deleted".to_string(),
                        });
                    }
                    actions.push(Action::MemoryFlush { final_flush: true });
                    actions.push(Action::Save);
                }
                ApiCommand::Start => {
                    if matches!(self.phase, Phase::Ended | Phase::Stopping | Phase::Failed) {
                        self.crash_count = 0;
                        self.transition(Phase::Preparing, None, &mut actions);
                        actions.push(Action::Save);
                    }
                }
                ApiCommand::Restart => {
                    if self.phase == Phase::Busy {
                        self.pending_restart = true;
                    } else {
                        self.transition(Phase::Restarting, None, &mut actions);
                        if self.pid.is_some() {
                            actions.push(Action::Kill {
                                reason: "restart requested".to_string(),
                            });
                        }
                    }
                }
                ApiCommand::SwitchRemoteControl { enabled } => {
                    if self.phase == Phase::Busy {
                        self.pending_rc_switch = Some(enabled);
                    } else {
                        self.transition(Phase::Restarting, None, &mut actions);
                        if self.pid.is_some() {
                            actions.push(Action::Kill {
                                reason: format!("remote control -> {enabled}"),
                            });
                        }
                    }
                }
                ApiCommand::Message { text, .. } => {
                    if matches!(self.phase, Phase::Ready | Phase::Busy) && !text.trim().is_empty() {
                        actions.push(Action::Write {
                            data: text.into_bytes(),
                        });
                    }
                }
            },
            Input::ProcessExit {
                code,
                reason,
                uptime_secs,
            } => {
                self.pid = None;
                self.restart_count = self.restart_count.saturating_add(1);
                if self.phase == Phase::Stopping {
                    self.transition(Phase::Ended, reason, &mut actions);
                    actions.push(Action::MemoryFlush { final_flush: true });
                    actions.push(Action::Save);
                } else if self.phase == Phase::Restarting {
                    self.transition(Phase::Preparing, None, &mut actions);
                    actions.push(Action::Save);
                } else if code == Some(0) && uptime_secs >= 30.0 {
                    self.crash_count = 0;
                    self.transition(Phase::CoolingDown, reason, &mut actions);
                    actions.push(Action::Schedule {
                        after_secs: self.base_backoff_secs,
                    });
                    actions.push(Action::Save);
                } else {
                    self.crash_count = self.crash_count.saturating_add(1);
                    let next = if self.crash_count >= self.max_crashes {
                        Phase::Failed
                    } else {
                        Phase::CoolingDown
                    };
                    self.transition(next, reason, &mut actions);
                    let delay = if next == Phase::Failed {
                        self.failed_cooldown_secs
                    } else {
                        self.base_backoff_secs
                    };
                    actions.push(Action::Schedule { after_secs: delay });
                    actions.push(Action::Save);
                }
            }
        }
        actions
    }

    fn transition(&mut self, next: Phase, reason: Option<String>, actions: &mut Vec<Action>) {
        if self.phase != next {
            self.phase = next;
            actions.push(Action::Publish {
                status: next.as_status(),
                reason,
            });
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn normal_lifecycle_and_deferred_restart() {
        let now = Instant::now();
        let mut s = Session::new(3, 10.0, 60.0, 1.0);
        assert_eq!(s.phase, Phase::Preparing);

        let a = s.step(Input::EngineReady, now);
        assert_eq!(s.phase, Phase::Starting);
        assert!(a.contains(&Action::Spawn));

        let _ = s.step(Input::Spawned { pid: 42 }, now);
        assert_eq!(s.phase, Phase::Ready);

        let _ = s.step(
            Input::EngineEvent {
                kind: "turn_started".into(),
                detail: None,
            },
            now,
        );
        assert_eq!(s.phase, Phase::Busy);

        // Restart while busy is deferred until turn_finished.
        let a = s.step(Input::ApiCommand(ApiCommand::Restart), now);
        assert_eq!(s.phase, Phase::Busy);
        assert!(a.is_empty());

        let a = s.step(
            Input::EngineEvent {
                kind: "turn_finished".into(),
                detail: None,
            },
            now,
        );
        assert_eq!(s.phase, Phase::Restarting);
        assert!(a.iter().any(|x| matches!(x, Action::Kill { .. })));
    }

    #[test]
    fn crash_limit_enters_failed_and_timer_recovers() {
        let now = Instant::now();
        let mut s = Session::new(2, 0.0, 30.0, 1.0);
        let _ = s.step(Input::EngineReady, now);
        let _ = s.step(Input::Spawned { pid: 1 }, now);
        let _ = s.step(
            Input::ProcessExit {
                code: Some(1),
                reason: Some("crash 1".into()),
                uptime_secs: 1.0,
            },
            now,
        );
        assert_eq!(s.phase, Phase::CoolingDown);

        let _ = s.step(Input::Timer, now);
        let _ = s.step(Input::EngineReady, now);
        let _ = s.step(Input::Spawned { pid: 2 }, now);
        let _ = s.step(
            Input::ProcessExit {
                code: Some(1),
                reason: Some("crash 2".into()),
                uptime_secs: 1.0,
            },
            now,
        );
        let _ = s.step(
            Input::ProcessExit {
                code: Some(1),
                reason: Some("crash 3".into()),
                uptime_secs: 1.0,
            },
            now,
        );
        assert_eq!(s.phase, Phase::Failed);

        let _ = s.step(Input::Timer, now);
        assert_eq!(s.phase, Phase::Preparing);
    }

    #[test]
    fn sign_in_expiry_and_renewal() {
        let now = Instant::now();
        let mut s = Session::new(3, 0.0, 30.0, 1.0);
        let _ = s.step(Input::EngineReady, now);
        let _ = s.step(Input::Spawned { pid: 7 }, now);
        assert_eq!(s.phase, Phase::Ready);

        let _ = s.step(
            Input::SignInChanged {
                signed_in: false,
                generation: 1,
            },
            now,
        );
        assert_eq!(s.phase, Phase::NeedsSignIn);

        let a = s.step(
            Input::SignInChanged {
                signed_in: true,
                generation: 2,
            },
            now,
        );
        assert_eq!(s.phase, Phase::Restarting);
        assert!(a.iter().any(|x| matches!(x, Action::Kill { .. })));
    }
}
