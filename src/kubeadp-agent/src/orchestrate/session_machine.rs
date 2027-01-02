//! Pure state machine for a single supervised agent session.

use std::time::Instant;

use crate::orchestrate::state::SessionStatus;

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

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ApiCommand {
    Start,
    Stop,
    Restart,
    Delete,
    Message { text: String, synthetic: bool },
    SwitchRemoteControl { enabled: bool },
}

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

    pub fn step(&mut self, input: Input, now: Instant) -> Vec<Action> {
        let mut out = Vec::new();
        match input {
            Input::Signal => {
                self.stop_with("shutdown signal", true, &mut out);
            }
            Input::StartIteration => {
                self.go(Phase::Preparing, None, &mut out);
                out.push(Action::Save);
            }
            Input::EngineReady if self.phase == Phase::Preparing => {
                self.go(Phase::Starting, None, &mut out);
                out.push(Action::Spawn);
            }
            Input::EngineReady => {}
            Input::EngineUnavailable { reason } => {
                self.go(Phase::CoolingDown, Some(reason.clone()), &mut out);
                out.push(Action::RecordEvent {
                    event: "error".into(),
                    message: reason,
                });
                out.push(Action::Schedule {
                    after_secs: self.base_backoff_secs,
                });
                out.push(Action::Save);
            }
            Input::Spawned { pid } => {
                self.pid = Some(pid);
                self.last_output_at = Some(now);
                let next = if self.signed_in {
                    Phase::Ready
                } else {
                    Phase::NeedsSignIn
                };
                self.go(next, None, &mut out);
                out.push(Action::RecordEvent {
                    event: "started".into(),
                    message: format!("session process started (pid {pid})"),
                });
                out.push(Action::Save);
            }
            Input::SpawnFailed { reason } => {
                self.fail_or_backoff(Some(reason.clone()), Some(("error", reason)), &mut out);
            }
            Input::OutputLine { line } => {
                self.last_output_at = Some(now);
                if self.phase == Phase::Starting {
                    let next = if self.signed_in {
                        Phase::Ready
                    } else {
                        Phase::NeedsSignIn
                    };
                    self.go(next, None, &mut out);
                }
                if line.contains("compact_boundary") {
                    out.push(Action::RecordEvent {
                        event: "compacted".into(),
                        message: "conversation compacted".into(),
                    });
                }
            }
            Input::EngineEvent { kind, detail } => {
                self.last_output_at = Some(now);
                match kind.as_str() {
                    "turn_started" if self.phase == Phase::Ready => {
                        self.go(Phase::Busy, None, &mut out);
                    }
                    "turn_finished" => {
                        out.push(Action::MemoryFlush { final_flush: false });
                        if self.pending_restart || self.pending_rc_switch.is_some() {
                            self.pending_restart = false;
                            self.pending_rc_switch = None;
                            self.restart_with("deferred restart", &mut out);
                        } else if self.phase == Phase::Busy {
                            self.go(Phase::Ready, None, &mut out);
                        }
                    }
                    "compacted" => out.push(Action::RecordEvent {
                        event: "compacted".into(),
                        message: detail.unwrap_or_else(|| "compacted".into()),
                    }),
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
                    self.go(
                        Phase::NeedsSignIn,
                        Some("sign-in required".into()),
                        &mut out,
                    );
                    out.push(Action::Save);
                } else if renewed && self.phase == Phase::NeedsSignIn {
                    self.restart_with("sign-in renewed", &mut out);
                    out.push(Action::Save);
                }
            }
            Input::CredentialsDelivered | Input::SettingsChanged => {
                if self.phase == Phase::Ready {
                    self.restart_with("settings updated", &mut out);
                } else if self.phase == Phase::Busy {
                    self.pending_restart = true;
                }
            }
            Input::Timer => {
                let hung = self.hang_timeout_secs > 0.0
                    && matches!(self.phase, Phase::Ready | Phase::Busy)
                    && self.last_output_at.is_some_and(|t| {
                        now.saturating_duration_since(t).as_secs_f64() >= self.hang_timeout_secs
                    });
                if hung {
                    out.push(Action::RecordEvent {
                        event: "hang".into(),
                        message: "hang timeout exceeded".into(),
                    });
                    out.push(Action::Kill {
                        reason: "hang timeout".into(),
                    });
                } else if matches!(self.phase, Phase::CoolingDown | Phase::Failed) {
                    self.crash_count = 0;
                    self.go(Phase::Preparing, None, &mut out);
                }
            }
            Input::ApiCommand(cmd) => match cmd {
                ApiCommand::Stop => self.stop_with("stop requested", false, &mut out),
                ApiCommand::Delete => self.stop_with("session deleted", true, &mut out),
                ApiCommand::Start
                    if matches!(self.phase, Phase::Ended | Phase::Stopping | Phase::Failed) =>
                {
                    self.crash_count = 0;
                    self.go(Phase::Preparing, None, &mut out);
                    out.push(Action::Save);
                }
                ApiCommand::Start => {}
                ApiCommand::Restart => {
                    if self.phase == Phase::Busy {
                        self.pending_restart = true;
                    } else {
                        self.restart_with("restart requested", &mut out);
                    }
                }
                ApiCommand::SwitchRemoteControl { enabled } => {
                    if self.phase == Phase::Busy {
                        self.pending_rc_switch = Some(enabled);
                    } else {
                        self.restart_with(&format!("remote control -> {enabled}"), &mut out);
                    }
                }
                ApiCommand::Message { text, .. } => {
                    if matches!(self.phase, Phase::Ready | Phase::Busy) && !text.trim().is_empty() {
                        out.push(Action::Write {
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
                    self.go(Phase::Ended, reason, &mut out);
                    out.push(Action::MemoryFlush { final_flush: true });
                    out.push(Action::Save);
                } else if self.phase == Phase::Restarting {
                    self.go(Phase::Preparing, None, &mut out);
                    out.push(Action::Save);
                } else if code == Some(0) && uptime_secs >= 30.0 {
                    self.crash_count = 0;
                    self.go(Phase::CoolingDown, reason, &mut out);
                    out.push(Action::Schedule {
                        after_secs: self.base_backoff_secs,
                    });
                    out.push(Action::Save);
                } else {
                    self.fail_or_backoff(reason, None, &mut out);
                }
            }
        }
        out
    }

    fn go(&mut self, next: Phase, reason: Option<String>, out: &mut Vec<Action>) {
        if self.phase != next {
            self.phase = next;
            out.push(Action::Publish {
                status: next.as_status(),
                reason,
            });
        }
    }

    fn stop_with(&mut self, reason: &str, flush: bool, out: &mut Vec<Action>) {
        self.go(Phase::Stopping, None, out);
        if self.pid.is_some() {
            out.push(Action::Kill {
                reason: reason.into(),
            });
        }
        if flush {
            out.push(Action::MemoryFlush { final_flush: true });
        }
        out.push(Action::Save);
    }

    fn restart_with(&mut self, reason: &str, out: &mut Vec<Action>) {
        self.go(Phase::Restarting, None, out);
        if self.pid.is_some() {
            out.push(Action::Kill {
                reason: reason.into(),
            });
        }
    }

    fn fail_or_backoff(
        &mut self,
        reason: Option<String>,
        ev: Option<(&str, String)>,
        out: &mut Vec<Action>,
    ) {
        self.pid = None;
        self.crash_count = self.crash_count.saturating_add(1);
        let next = if self.crash_count >= self.max_crashes {
            Phase::Failed
        } else {
            Phase::CoolingDown
        };
        self.go(next, reason, out);
        if let Some((event, message)) = ev {
            out.push(Action::RecordEvent {
                event: event.into(),
                message,
            });
        }
        let after_secs = if next == Phase::Failed {
            self.failed_cooldown_secs
        } else {
            self.base_backoff_secs
        };
        out.push(Action::Schedule { after_secs });
        out.push(Action::Save);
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
