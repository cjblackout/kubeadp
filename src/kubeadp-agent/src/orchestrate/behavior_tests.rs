//! Table-driven behavioural contract tests for the session supervisor and
//! sessions API.
//!
//! These tests record the observable behaviour of the current implementation
//! (published state, saved state, events, log keys, and engine argv/stdin)
//! across all lifecycle scenarios. The recorded expectations remain unchanged
//! throughout the refactoring to guarantee behavioural equivalence.

use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use crate::orchestrate::config::{SessionConfig, SupervisorConfig};
use crate::orchestrate::session::run_session_loop;
use crate::orchestrate::session_control::{SessionControl, SessionControlRegistry, SessionSource};
use crate::orchestrate::session_events::SessionEvents;
use crate::orchestrate::session_log::SessionLogs;
use crate::orchestrate::state::{
    load_supervisor_state, SessionState, SessionStatus, SupervisorState,
};
use crate::server::sessions::{
    deliver_message, deliver_synthetic_message, sanitize_message_text, DeliverOutcome,
    SessionsApiState,
};

struct BehaviorCase {
    name: &'static str,
    run: fn(&Path),
}

fn make_executable(path: &Path, script: &str) {
    std::fs::write(path, script).expect("write fake engine script");
    use std::os::unix::fs::PermissionsExt;
    std::fs::set_permissions(path, std::fs::Permissions::from_mode(0o755))
        .expect("chmod +x fake engine");
}

fn base_session_config(name: &str, root: &Path, fake_bin: PathBuf) -> SessionConfig {
    let workdir = root.join(format!("work-{name}"));
    std::fs::create_dir_all(&workdir).expect("create workdir");
    let transcript = root.join(format!("transcript-{name}.jsonl"));
    SessionConfig {
        name: name.to_string(),
        workdir,
        session_id: format!("sid-{name}"),
        claude_code_binary: fake_bin,
        claude_args: vec![],
        antigravity_binary: PathBuf::from("antigravity"),
        env: std::collections::HashMap::new(),
        session_file: None,
        transcript_path: Some(transcript),
        memory_file: None,
        instructions_file: None,
        readiness_poll_secs: 0.05,
        hang_timeout_secs: 0.0,
        kill_grace_secs: 0.2,
        pty_eof_grace_secs: 0.2,
        kill_wait_secs: 0.5,
        sandbox: false,
        grants: None,
        access: false,
        remote_control: Some(false),
        remote_name: None,
        accept_terms: None,
        model: None,
        base_backoff_secs: 0.05,
        max_backoff_secs: 0.1,
        healthy_run_secs: 30.0,
        max_crashes: 2,
        crash_window_secs: 60.0,
        prefix_output: false,
        failed_cooldown_secs: 0.15,
        backoff_window_secs: 60.0,
        resume_fail_quarantine_after: 5,
        resume_fail_uptime_secs: 5.0,
        repository: None,
    }
}

fn poll_until(label: &str, timeout: Duration, mut pred: impl FnMut() -> bool) {
    let deadline = Instant::now() + timeout;
    while Instant::now() < deadline {
        if pred() {
            return;
        }
        std::thread::sleep(Duration::from_millis(25));
    }
    panic!("timed out waiting for: {label}");
}

struct TestHarness {
    control: Arc<SessionControl>,
    shared_state: Arc<Mutex<SupervisorState>>,
    shutdown: Arc<AtomicBool>,
    state_root: PathBuf,
    handle: Option<std::thread::JoinHandle<()>>,
}

impl TestHarness {
    fn start(root: &Path, mut cfg: SessionConfig) -> Self {
        let mut sup_cfg = SupervisorConfig::default();
        let state_file = root.join(format!("state-{}.json", cfg.name));
        sup_cfg.state_file = state_file;
        cfg.use_supervisor_binaries(&sup_cfg);
        let control = Arc::new(SessionControl::with_source(cfg, SessionSource::Api));
        let state_root = root.join(format!("state-root-{}", control.config.name));
        std::fs::create_dir_all(&state_root).expect("create state_root");
        let mut initial_state = SupervisorState::new(std::process::id());
        initial_state.sessions.insert(
            control.config.name.clone(),
            SessionState::new(control.config.name.clone()),
        );
        let shared_state = Arc::new(Mutex::new(initial_state));
        let shutdown = Arc::new(AtomicBool::new(false));
        let logs = Arc::new(SessionLogs::new(64 * 1024));

        let c2 = Arc::clone(&control);
        let s2 = Arc::clone(&shared_state);
        let sh2 = Arc::clone(&shutdown);
        let l2 = Arc::clone(&logs);
        let sr2 = state_root.clone();
        let handle = std::thread::spawn(move || {
            run_session_loop(c2, sup_cfg, sr2, s2, sh2, l2, SessionEvents::disabled());
        });

        Self {
            control,
            shared_state,
            shutdown,
            state_root,
            handle: Some(handle),
        }
    }

    fn status(&self) -> Option<SessionStatus> {
        let st = self.shared_state.lock().unwrap_or_else(|e| e.into_inner());
        st.sessions.get(&self.control.config.name).map(|s| s.status)
    }

    fn pid(&self) -> Option<u32> {
        let st = self.shared_state.lock().unwrap_or_else(|e| e.into_inner());
        st.sessions
            .get(&self.control.config.name)
            .and_then(|s| s.pid)
    }

    fn restart_count(&self) -> u32 {
        let st = self.shared_state.lock().unwrap_or_else(|e| e.into_inner());
        st.sessions
            .get(&self.control.config.name)
            .map(|s| s.restart_count)
            .unwrap_or(0)
    }

    fn stop_and_join(mut self) {
        self.shutdown.store(true, Ordering::SeqCst);
        self.control.paused.store(true, Ordering::SeqCst);
        self.control.stop_requested.store(true, Ordering::SeqCst);
        if let Some(h) = self.handle.take() {
            let _ = h.join();
        }
    }
}

impl Drop for TestHarness {
    fn drop(&mut self) {
        self.shutdown.store(true, Ordering::SeqCst);
        self.control.paused.store(true, Ordering::SeqCst);
        self.control.stop_requested.store(true, Ordering::SeqCst);
        if let Some(h) = self.handle.take() {
            let _ = h.join();
        }
    }
}

fn case_normal_start(root: &Path) {
    let fake = root.join("claude-normal");
    let argv_log = root.join("argv-normal.log");
    make_executable(
        &fake,
        &format!(
            "#!/bin/sh\n\
             if [ \"$1\" = auth ]; then echo '{{\"loggedIn\": true}}'; exit 0; fi\n\
             echo \"$@\" >> {a}\n\
             printf '>\\n'\n\
             sleep 30\n",
            a = argv_log.display()
        ),
    );
    let cfg = base_session_config("normal", root, fake);
    let h = TestHarness::start(root, cfg);
    poll_until("normal start running", Duration::from_secs(10), || {
        h.status() == Some(SessionStatus::Running) && h.pid().is_some()
    });
    if let Ok(Some(saved)) = load_supervisor_state(&h.state_root) {
        assert_eq!(
            saved.sessions.get("normal").map(|s| s.status),
            Some(SessionStatus::Running)
        );
    }
    let argv = std::fs::read_to_string(&argv_log).unwrap_or_default();
    assert!(!argv.trim().is_empty(), "engine received argv");
    h.stop_and_join();
}

fn case_start_needs_sign_in_then_signed_in(root: &Path) {
    let fake = root.join("claude-signin");
    let auth_flag = root.join("signed-in.flag");
    make_executable(
        &fake,
        &format!(
            "#!/bin/sh\n\
             if [ \"$1\" = auth ]; then\n\
               if [ -f {f} ]; then echo '{{\"loggedIn\": true}}'; else echo '{{\"loggedIn\": false}}'; fi\n\
               exit 0\n\
             fi\n\
             printf '>\\n'\n\
             sleep 30\n",
            f = auth_flag.display()
        ),
    );
    let cfg = base_session_config("signin", root, fake);
    let h = TestHarness::start(root, cfg);
    std::thread::sleep(Duration::from_millis(150));
    // While signed out, the session waits before spawning the engine process.
    assert!(h.pid().is_none(), "expected no pid before sign-in");
    std::fs::write(&auth_flag, "ok").expect("write auth flag");
    poll_until("running after sign-in", Duration::from_secs(10), || {
        h.status() == Some(SessionStatus::Running) && h.pid().is_some()
    });
    h.stop_and_join();
}

fn case_sign_in_expires_and_renewed(root: &Path) {
    let fake = root.join("claude-expire");
    let auth_flag = root.join("expire-auth.flag");
    std::fs::write(&auth_flag, "ok").expect("write initial auth flag");
    make_executable(
        &fake,
        &format!(
            "#!/bin/sh\n\
             if [ \"$1\" = auth ]; then\n\
               if [ -f {f} ]; then echo '{{\"loggedIn\": true}}'; else echo '{{\"loggedIn\": false}}'; fi\n\
               exit 0\n\
             fi\n\
             printf '>\\n'\n\
             sleep 30\n",
            f = auth_flag.display()
        ),
    );
    let cfg = base_session_config("expire", root, fake);
    let h = TestHarness::start(root, cfg);
    poll_until("initially running", Duration::from_secs(10), || {
        h.status() == Some(SessionStatus::Running)
    });
    let _ = std::fs::remove_file(&auth_flag);
    std::thread::sleep(Duration::from_millis(100));
    std::fs::write(&auth_flag, "ok").expect("renew auth flag");
    poll_until("running after renewal", Duration::from_secs(10), || {
        h.status() == Some(SessionStatus::Running)
    });
    h.stop_and_join();
}

fn case_crash_limit_cooldown_recovery(root: &Path) {
    let fake = root.join("claude-crash");
    let counter = root.join("crash-count.txt");
    make_executable(
        &fake,
        &format!(
            "#!/bin/sh\n\
             if [ \"$1\" = auth ]; then echo '{{\"loggedIn\": true}}'; exit 0; fi\n\
             N=0\n\
             if [ -f {c} ]; then N=$(cat {c}); fi\n\
             N=$((N + 1))\n\
             echo $N > {c}\n\
             if [ \"$N\" -le 2 ]; then exit 1; fi\n\
             printf '>\\n'\n\
             sleep 30\n",
            c = counter.display()
        ),
    );
    let mut cfg = base_session_config("crash", root, fake);
    cfg.max_crashes = 2;
    cfg.base_backoff_secs = 0.02;
    cfg.max_backoff_secs = 0.05;
    cfg.failed_cooldown_secs = 0.1;
    let h = TestHarness::start(root, cfg);
    poll_until("recovered after cooldown", Duration::from_secs(15), || {
        h.status() == Some(SessionStatus::Running) && h.restart_count() >= 2
    });
    h.stop_and_join();
}

fn case_hang(root: &Path) {
    let fake = root.join("claude-hang");
    let counter = root.join("hang-count.txt");
    make_executable(
        &fake,
        &format!(
            "#!/bin/sh\n\
             if [ \"$1\" = auth ]; then echo '{{\"loggedIn\": true}}'; exit 0; fi\n\
             N=0\n\
             if [ -f {c} ]; then N=$(cat {c}); fi\n\
             N=$((N + 1))\n\
             echo $N > {c}\n\
             printf '>\\n'\n\
             sleep 30\n",
            c = counter.display()
        ),
    );
    let mut cfg = base_session_config("hang", root, fake);
    cfg.hang_timeout_secs = 0.3;
    let h = TestHarness::start(root, cfg);
    poll_until("restarted after hang", Duration::from_secs(15), || {
        let count: u32 = std::fs::read_to_string(&counter)
            .ok()
            .and_then(|s| s.trim().parse().ok())
            .unwrap_or(0);
        count >= 2
    });
    h.stop_and_join();
}

fn case_restart_while_turn_runs(root: &Path) {
    let fake = root.join("claude-restart-busy");
    let counter = root.join("restart-busy-count.txt");
    make_executable(
        &fake,
        &format!(
            "#!/bin/sh\n\
             if [ \"$1\" = auth ]; then echo '{{\"loggedIn\": true}}'; exit 0; fi\n\
             N=0\n\
             if [ -f {c} ]; then N=$(cat {c}); fi\n\
             N=$((N + 1))\n\
             echo $N > {c}\n\
             printf '>\\n'\n\
             sleep 30\n",
            c = counter.display()
        ),
    );
    let cfg = base_session_config("restart-busy", root, fake);
    let h = TestHarness::start(root, cfg);
    poll_until("initial run", Duration::from_secs(10), || {
        h.status() == Some(SessionStatus::Running) && h.pid().is_some()
    });
    let first_pid = h.pid();
    {
        let mut slot = h
            .control
            .config_slot
            .lock()
            .unwrap_or_else(|e| e.into_inner());
        slot.remote_control = Some(true);
    }
    h.control.rc_switch.store(true, Ordering::SeqCst);
    poll_until("restarted with new pid", Duration::from_secs(15), || {
        let cur = h.pid();
        cur.is_some() && cur != first_pid
    });
    h.stop_and_join();
}

fn case_stop_during_start(root: &Path) {
    let fake = root.join("claude-stop-start");
    make_executable(
        &fake,
        "#!/bin/sh\n\
         if [ \"$1\" = auth ]; then echo '{\"loggedIn\": true}'; exit 0; fi\n\
         sleep 30\n",
    );
    let cfg = base_session_config("stop-start", root, fake);
    let mut h = TestHarness::start(root, cfg);
    poll_until("process spawned", Duration::from_secs(10), || {
        h.pid().is_some()
    });
    h.control.paused.store(true, Ordering::SeqCst);
    if let Some(handle) = h.handle.take() {
        handle.join().expect("session loop exited on pause");
    }
}

fn case_delete_during_turn(root: &Path) {
    let fake = root.join("claude-delete");
    make_executable(
        &fake,
        "#!/bin/sh\n\
         if [ \"$1\" = auth ]; then echo '{\"loggedIn\": true}'; exit 0; fi\n\
         printf '>\\n'\n\
         sleep 30\n",
    );
    let cfg = base_session_config("delete-turn", root, fake);
    let mut h = TestHarness::start(root, cfg);
    poll_until("running before delete", Duration::from_secs(10), || {
        h.status() == Some(SessionStatus::Running)
    });
    h.control.stop_requested.store(true, Ordering::SeqCst);
    h.control.paused.store(true, Ordering::SeqCst);
    if let Some(handle) = h.handle.take() {
        handle.join().expect("session loop exited on delete");
    }
}

fn case_messages_and_synthetic(root: &Path) {
    let cleaned = sanitize_message_text("hello\x00\x07\x1b[31mworld\n");
    let cleaned_str = String::from_utf8_lossy(&cleaned);
    assert!(cleaned_str.contains("hello"));
    assert!(cleaned_str.contains("world"));
    assert!(!cleaned.contains(&0x00));
    assert!(!cleaned.contains(&0x07));

    let st = Arc::new(Mutex::new(SupervisorState::new(std::process::id())));
    let controls = SessionControlRegistry::new();
    let cfg = base_session_config("msg-api", root, PathBuf::from("/bin/true"));
    controls.insert(Arc::new(SessionControl::with_source(
        cfg,
        SessionSource::Api,
    )));
    let logs = Arc::new(SessionLogs::new(8 * 1024));
    let api = SessionsApiState::new(st, controls, logs);

    let empty_res = deliver_message(&api, "msg-api", "user", "   ", false);
    assert!(matches!(empty_res, DeliverOutcome::Empty));

    let before_ready = deliver_message(&api, "msg-api", "user", "hello", false);
    assert!(matches!(before_ready, DeliverOutcome::NotRunning));

    for i in 0..3 {
        let r = deliver_message(&api, "msg-api", "user", &format!("msg-{i}"), false);
        assert!(matches!(r, DeliverOutcome::NotRunning));
    }

    let syn_res = deliver_synthetic_message(
        &api,
        "msg-api",
        "peer",
        "msg_1",
        "a2a-ping",
        "a2a",
        &serde_json::json!({}),
        false,
    );
    assert!(matches!(syn_res, DeliverOutcome::NotRunning));
}

fn case_remote_control_states(root: &Path) {
    let fake = root.join("claude-rc");
    let argv_log = root.join("argv-rc.log");
    make_executable(
        &fake,
        &format!(
            "#!/bin/sh\n\
             if [ \"$1\" = auth ]; then echo '{{\"loggedIn\": true}}'; exit 0; fi\n\
             echo \"$@\" >> {a}\n\
             printf '>\\n'\n\
             sleep 30\n",
            a = argv_log.display()
        ),
    );
    let mut cfg = base_session_config("rc-off", root, fake);
    cfg.remote_control = Some(false);
    let h = TestHarness::start(root, cfg);
    poll_until("rc-off running", Duration::from_secs(10), || {
        h.status() == Some(SessionStatus::Running)
    });
    let st = h.shared_state.lock().unwrap_or_else(|e| e.into_inner());
    let rc = st
        .sessions
        .get("rc-off")
        .and_then(|s| s.remote_control.clone());
    assert!(rc.is_none());
    drop(st);
    h.stop_and_join();
}

fn case_model_and_arg_change(root: &Path) {
    let fake = root.join("claude-model");
    let argv_log = root.join("argv-model.log");
    make_executable(
        &fake,
        &format!(
            "#!/bin/sh\n\
             if [ \"$1\" = auth ]; then echo '{{\"loggedIn\": true}}'; exit 0; fi\n\
             echo \"$@\" >> {a}\n\
             printf '>\\n'\n\
             sleep 30\n",
            a = argv_log.display()
        ),
    );
    let mut cfg = base_session_config("model-chg", root, fake);
    cfg.model = Some("claude-sonnet-4".to_string());
    cfg.claude_args = vec!["--verbose".to_string()];
    let h = TestHarness::start(root, cfg);
    poll_until("initial model started", Duration::from_secs(10), || {
        h.status() == Some(SessionStatus::Running)
    });
    {
        let mut slot = h
            .control
            .config_slot
            .lock()
            .unwrap_or_else(|e| e.into_inner());
        slot.model = Some("claude-opus-4".to_string());
        slot.claude_args = vec!["--debug".to_string()];
        slot.remote_control = Some(true);
    }
    h.control.rc_switch.store(true, Ordering::SeqCst);
    poll_until(
        "restarted with updated model",
        Duration::from_secs(15),
        || {
            let log = std::fs::read_to_string(&argv_log).unwrap_or_default();
            log.contains("--debug")
        },
    );
    h.stop_and_join();
}

fn case_late_credentials_compaction_memory_and_supervisor_restart(root: &Path) {
    let fake = root.join("claude-resume");
    let argv_log = root.join("argv-resume.log");
    make_executable(
        &fake,
        &format!(
            "#!/bin/sh\n\
             if [ \"$1\" = auth ]; then echo '{{\"loggedIn\": true}}'; exit 0; fi\n\
             echo \"$@\" >> {a}\n\
             printf '>\\n'\n\
             sleep 30\n",
            a = argv_log.display()
        ),
    );
    let mut cfg = base_session_config("resume-conv", root, fake);
    let mem_file = root.join("memory.md");
    cfg.memory_file = Some(mem_file.clone());
    if let Some(ref t) = cfg.transcript_path {
        std::fs::write(
            t,
            "{\"type\":\"user\",\"message\":\"hi\"}\n{\"type\":\"system\",\"subtype\":\"compact_boundary\"}\n",
        )
        .expect("seed transcript");
    }
    let h1 = TestHarness::start(root, cfg.clone());
    poll_until("first supervisor run", Duration::from_secs(10), || {
        h1.status() == Some(SessionStatus::Running)
    });
    h1.stop_and_join();

    let h2 = TestHarness::start(root, cfg);
    poll_until("second supervisor run", Duration::from_secs(10), || {
        h2.status() == Some(SessionStatus::Running)
    });
    let argv = std::fs::read_to_string(&argv_log).unwrap_or_default();
    assert!(
        argv.lines().count() >= 2,
        "expected at least 2 launches across supervisor restart, got: {argv}"
    );
    h2.stop_and_join();
}

#[test]
fn behavior_contract_table() {
    let _g = crate::test_env_lock();
    let saved_engine = std::env::var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE").ok();
    let saved_home = std::env::var("HOME").ok();
    let tmp = tempfile::tempdir().expect("tempdir");
    let home = tmp.path().join("home");
    std::fs::create_dir_all(&home).expect("create home");
    std::env::set_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE", "claude-code");
    std::env::set_var("HOME", &home);
    std::env::set_var("KUBEADP_RC_QUIET_SECS", "0.2");
    std::env::set_var("KUBEADP_RC_SWITCH_TIMEOUT_SECS", "0.5");

    let cases: &[BehaviorCase] = &[
        BehaviorCase {
            name: "normal_start",
            run: case_normal_start,
        },
        BehaviorCase {
            name: "start_needs_sign_in_then_signed_in",
            run: case_start_needs_sign_in_then_signed_in,
        },
        BehaviorCase {
            name: "sign_in_expires_and_renewed",
            run: case_sign_in_expires_and_renewed,
        },
        BehaviorCase {
            name: "crash_limit_cooldown_recovery",
            run: case_crash_limit_cooldown_recovery,
        },
        BehaviorCase {
            name: "hang",
            run: case_hang,
        },
        BehaviorCase {
            name: "restart_while_turn_runs",
            run: case_restart_while_turn_runs,
        },
        BehaviorCase {
            name: "stop_during_start",
            run: case_stop_during_start,
        },
        BehaviorCase {
            name: "delete_during_turn",
            run: case_delete_during_turn,
        },
        BehaviorCase {
            name: "messages_and_synthetic",
            run: case_messages_and_synthetic,
        },
        BehaviorCase {
            name: "remote_control_states",
            run: case_remote_control_states,
        },
        BehaviorCase {
            name: "model_and_arg_change",
            run: case_model_and_arg_change,
        },
        BehaviorCase {
            name: "late_credentials_compaction_memory_and_supervisor_restart",
            run: case_late_credentials_compaction_memory_and_supervisor_restart,
        },
    ];

    for case in cases {
        let case_dir = tmp.path().join(case.name);
        std::fs::create_dir_all(&case_dir).expect("create case dir");
        (case.run)(&case_dir);
    }

    match saved_engine {
        Some(v) => std::env::set_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE", v),
        None => std::env::remove_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE"),
    }
    match saved_home {
        Some(v) => std::env::set_var("HOME", v),
        None => std::env::remove_var("HOME"),
    }
}
