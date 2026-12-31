//! Session implementation of [`RunTarget`] for A2A task and message delivery.

use std::path::PathBuf;
use std::sync::atomic::Ordering;
use std::sync::{Arc, Mutex, MutexGuard};
use std::time::Instant;

use a2a::{A2AError as SdkA2AError, TaskState};

use crate::core::a2a::delivery::{ApplyOutcome, LadderConfig, LadderStep};
use crate::core::a2a::inbox::{inbox_dir_for, QueuedMessage};
use crate::core::a2a::inject::join_framed;
use crate::core::a2a::sink::AgentSink;
use crate::core::a2a::{A2AError, A2aTask};
use crate::orchestrate::session_control::set_paused;
use crate::orchestrate::sessions_api::{
    deliver_message, deliver_synthetic_message, DeliverOutcome, SessionsApiState,
};
use crate::orchestrate::state::{SessionState, SessionStatus};
use crate::run::a2a::{overlay_task_state, DeliveryCheck, RunSlot, RunTarget};

fn lock<T>(m: &Mutex<T>) -> MutexGuard<'_, T> {
    m.lock().unwrap_or_else(|e| e.into_inner())
}

/// Maps a [`SessionStatus`] and paused flag to A2A [`TaskState`].
pub fn map_session_status(status: SessionStatus, paused: bool) -> TaskState {
    match status {
        SessionStatus::Starting
        | SessionStatus::Restarting
        | SessionStatus::Running
        | SessionStatus::Backoff => TaskState::Working,
        SessionStatus::Stopped if paused => TaskState::Canceled,
        SessionStatus::Stopped => TaskState::Completed,
        SessionStatus::Failed | SessionStatus::StartBlocked => TaskState::Failed,
    }
}

/// Derives a stable opencode synthetic message id (`msg_` + sanitized id).
fn sanitize_synthetic_id(id: &str) -> String {
    let s: String = id
        .chars()
        .filter(|c| c.is_ascii_alphanumeric() || matches!(c, '_' | '-'))
        .collect();
    if s.is_empty() {
        "a2a".into()
    } else {
        s
    }
}

/// [`RunTarget`] backed by the supervisor's session state and PTY/serve API.
pub struct SessionTarget {
    api: Arc<SessionsApiState>,
    inbox_root: PathBuf,
    ladder: LadderConfig,
}

impl SessionTarget {
    pub fn new(api: Arc<SessionsApiState>, inbox_root: PathBuf, ladder: LadderConfig) -> Self {
        Self {
            api,
            inbox_root,
            ladder,
        }
    }

    fn is_session(&self, name: &str) -> bool {
        self.api.controls.contains_key(name)
            || lock(&self.api.supervisor_state).sessions.contains_key(name)
    }

    fn to_task(&self, s: &SessionState) -> A2aTask {
        let paused = self
            .api
            .controls
            .get(&s.name)
            .is_some_and(|c| c.paused.load(Ordering::SeqCst));
        let msg = s
            .last_health_result
            .clone()
            .or_else(|| s.last_exit_reason.clone());
        let err = (s.status == SessionStatus::Failed)
            .then(|| s.last_exit_reason.clone())
            .flatten();
        overlay_task_state(
            &s.name,
            &self.inbox_dir(&s.name),
            map_session_status(s.status, paused),
            msg,
            err,
            vec![],
        )
    }

    fn deliver_synthetic(&self, session: &str, m: &QueuedMessage) -> bool {
        let id = format!("msg_{}", sanitize_synthetic_id(&m.message_id));
        let desc = format!("A2A from {} (hop {})", m.sender, m.hop);
        let md = serde_json::json!({
            "source": "a2a",
            "sender": m.sender,
            "message_id": m.message_id,
            "hop": m.hop,
        });
        let r = deliver_synthetic_message(
            &self.api, session, &m.sender, &id, &m.framed, &desc, &md, false,
        );
        matches!(r, DeliverOutcome::Accepted { .. })
    }
}

impl AgentSink for SessionTarget {
    fn ladder_config(&self) -> LadderConfig {
        self.ladder
    }

    fn inbox_dir(&self, id: &str) -> PathBuf {
        inbox_dir_for(&self.inbox_root, id)
    }

    fn unclaimed_step(&self) -> LadderStep {
        LadderStep::Queued
    }

    fn undeliverable(&self, id: &str) -> Option<String> {
        (!self.is_session(id))
            .then(|| format!("A2A message not delivered: session '{id}' no longer exists"))
    }

    fn is_idle(&self, id: &str) -> bool {
        lock(&self.api.supervisor_state)
            .sessions
            .get(id)
            .is_some_and(|s| s.status == SessionStatus::Running)
    }

    fn apply_idle_turn(&self, id: &str, claimed: &[QueuedMessage]) -> ApplyOutcome {
        let engine = lock(&self.api.supervisor_state)
            .sessions
            .get(id)
            .and_then(|s| s.engine.clone());
        let ok = match engine.as_deref() {
            Some("opencode") => claimed.iter().all(|m| self.deliver_synthetic(id, m)),
            // Claude sessions are woken by the asyncRewake waiter (`a2a-wait`); never paste as user input.
            Some("claude-code") => return ApplyOutcome::Held,
            _ => matches!(
                deliver_message(
                    &self.api,
                    id,
                    &claimed[0].sender,
                    &join_framed(claimed),
                    false
                ),
                DeliverOutcome::Accepted { .. }
            ),
        };
        if ok {
            ApplyOutcome::Applied
        } else {
            ApplyOutcome::Held
        }
    }

    fn apply_interrupt(&self, id: &str, claimed: &[QueuedMessage]) -> ApplyOutcome {
        self.apply_idle_turn(id, claimed)
    }
}

impl RunTarget for SessionTarget {
    fn kind(&self) -> &'static str {
        "session"
    }

    fn inbox_root(&self) -> PathBuf {
        self.inbox_root.clone()
    }

    fn contains(&self, id: &str) -> bool {
        self.is_session(id)
    }

    fn get_task(&self, id: &str) -> Result<A2aTask, A2AError> {
        let s = lock(&self.api.supervisor_state)
            .sessions
            .get(id)
            .cloned()
            .ok_or_else(|| A2AError::task_not_found(id))?;
        Ok(self.to_task(&s))
    }

    fn list_tasks(
        &self,
        ctx: Option<&str>,
        st: Option<&TaskState>,
    ) -> Result<Vec<A2aTask>, A2AError> {
        let rows: Vec<_> = lock(&self.api.supervisor_state)
            .sessions
            .values()
            .cloned()
            .collect();
        let mut out: Vec<_> = rows
            .iter()
            .map(|s| self.to_task(s))
            .filter(|t| {
                ctx.is_none_or(|c| t.context_id.as_deref() == Some(c))
                    && st.is_none_or(|sf| &t.state == sf)
            })
            .collect();
        out.sort_by(|a, b| a.id.cmp(&b.id));
        Ok(out)
    }

    fn cancel_task(&self, id: &str) -> Result<A2aTask, A2AError> {
        let ctrl = self
            .api
            .controls
            .get(id)
            .ok_or_else(|| A2AError::task_not_found(id))?;
        set_paused(&ctrl, true);
        let mut st = lock(&self.api.supervisor_state);
        let s = st
            .sessions
            .get_mut(id)
            .ok_or_else(|| A2AError::task_not_found(id))?;
        if s.status != SessionStatus::Failed {
            s.status = SessionStatus::Stopped;
        }
        let s = s.clone();
        drop(st);
        Ok(self.to_task(&s))
    }

    fn check_delivery(
        &self,
        id: &str,
        sender: &str,
        _msg_id: &str,
        _interrupt: bool,
        _slot: &RunSlot,
    ) -> Result<DeliveryCheck, SdkA2AError> {
        if !lock(&self.api.supervisor_state).sessions.contains_key(id) {
            return Err(SdkA2AError::task_not_found(id));
        }
        if lock(&self.api.message_limits)
            .record(id, sender, Instant::now())
            .is_some()
        {
            return Err(SdkA2AError::invalid_params(
                "session message budget exhausted",
            ));
        }
        Ok(DeliveryCheck::Accept)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::a2a::inbox::{now_unix, Inbox};
    use crate::core::a2a::{
        a2a_router, role_skills, A2aModel, AuthVerifier, DeliveryMeta, TaskBackend,
        ROLE_ORCHESTRATOR, WELL_KNOWN_AGENT_CARD_PATH,
    };
    use crate::orchestrate::config::SessionConfig;
    use crate::orchestrate::session_control::{SessionControl, SessionControlRegistry};
    use crate::orchestrate::session_log::SessionLogs;
    use crate::orchestrate::sessions_api;
    use crate::orchestrate::state::SupervisorState;
    use crate::run::a2a::tests::post_json;
    use crate::run::a2a::{deliver_router, RunA2A};
    use axum::body::Body;
    use axum::http::{HeaderMap, Request, StatusCode};
    use http_body_util::BodyExt;
    use std::io::Write;
    use std::time::Duration;
    use tempfile::TempDir;
    use tower::ServiceExt;

    fn test_session_cfg(name: &str) -> SessionConfig {
        SessionConfig {
            name: name.into(),
            workdir: PathBuf::from("/tmp"),
            session_id: "s1".into(),
            claude_code_binary: PathBuf::from("/bin/true"),
            claude_args: vec![],
            antigravity_binary: PathBuf::from("antigravity"),
            env: Default::default(),
            session_file: None,
            memory_file: None,
            instructions_file: None,
            readiness_poll_secs: 1.0,
            hang_timeout_secs: 0.0,
            kill_grace_secs: 1.0,
            pty_eof_grace_secs: 1.0,
            kill_wait_secs: 2.0,
            sandbox: true,
            grants: None,
            access: false,
            remote_control: None,
            remote_name: None,
            accept_terms: None,
            model: None,
            base_backoff_secs: 1.0,
            max_backoff_secs: 10.0,
            healthy_run_secs: 30.0,
            max_crashes: 3,
            crash_window_secs: 60.0,
            prefix_output: true,
            transcript_path: None,
            failed_cooldown_secs: 1.0,
            backoff_window_secs: 60.0,
            resume_fail_quarantine_after: 3,
            resume_fail_uptime_secs: 60.0,
            repository: None,
        }
    }

    type SessionFixture = (
        Arc<RunA2A>,
        Arc<SessionTarget>,
        Arc<SessionsApiState>,
        Option<Arc<SessionControl>>,
    );

    struct SessionSeed<'a> {
        name: &'a str,
        status: SessionStatus,
        reason: Option<&'a str>,
        engine: Option<&'a str>,
        with_ctrl: bool,
    }

    fn build_session_a2a(
        root: PathBuf,
        rows: &[SessionSeed<'_>],
        ladder: LadderConfig,
    ) -> SessionFixture {
        let mut st = SupervisorState::new(100);
        let controls = SessionControlRegistry::new();
        let mut first_ctrl = None;
        for row in rows {
            let mut s = SessionState::new(row.name.into());
            s.status = row.status;
            s.last_exit_reason = row.reason.map(str::to_string);
            s.engine = row.engine.map(str::to_string);
            st.sessions.insert(row.name.into(), s);
            if row.with_ctrl {
                let c = Arc::new(SessionControl::new(test_session_cfg(row.name)));
                controls.insert(Arc::clone(&c));
                first_ctrl.get_or_insert(c);
            }
        }
        let api = SessionsApiState::new(
            Arc::new(Mutex::new(st)),
            controls,
            Arc::new(SessionLogs::from_env()),
        );
        let t = Arc::new(SessionTarget::new(Arc::clone(&api), root, ladder));
        let a2a = Arc::new(RunA2A::new(
            vec![Arc::clone(&t) as Arc<dyn RunTarget>],
            "an orchestrator",
        ));
        (a2a, t, api, first_ctrl)
    }

    fn make_session_a2a(
        root: PathBuf,
        ladder: LadderConfig,
    ) -> (Arc<RunA2A>, Arc<SessionTarget>, Arc<SessionsApiState>) {
        let (a2a, t, api, _) = build_session_a2a(
            root,
            &[
                SessionSeed {
                    name: "sess-1",
                    status: SessionStatus::Running,
                    reason: None,
                    engine: None,
                    with_ctrl: true,
                },
                SessionSeed {
                    name: "sess-2",
                    status: SessionStatus::Failed,
                    reason: Some("crashed"),
                    engine: None,
                    with_ctrl: false,
                },
                SessionSeed {
                    name: "sess-3",
                    status: SessionStatus::Stopped,
                    reason: None,
                    engine: None,
                    with_ctrl: false,
                },
            ],
            ladder,
        );
        (a2a, t, api)
    }

    fn single_session_a2a(
        root: PathBuf,
        name: &str,
        status: SessionStatus,
        engine: Option<&str>,
        with_ctrl: bool,
        ladder: LadderConfig,
    ) -> (
        Arc<RunA2A>,
        Arc<SessionsApiState>,
        Option<Arc<SessionControl>>,
    ) {
        let (a2a, _, api, ctrl) = build_session_a2a(
            root,
            &[SessionSeed {
                name,
                status,
                reason: None,
                engine,
                with_ctrl,
            }],
            ladder,
        );
        (a2a, api, ctrl)
    }

    #[test]
    fn test_map_session_status() {
        for (st, paused, want) in [
            (SessionStatus::Starting, false, TaskState::Working),
            (SessionStatus::Restarting, false, TaskState::Working),
            (SessionStatus::Running, false, TaskState::Working),
            (SessionStatus::Backoff, false, TaskState::Working),
            (SessionStatus::Stopped, false, TaskState::Completed),
            (SessionStatus::Stopped, true, TaskState::Canceled),
            (SessionStatus::Failed, false, TaskState::Failed),
            (SessionStatus::Failed, true, TaskState::Failed),
            (SessionStatus::StartBlocked, false, TaskState::Failed),
        ] {
            assert_eq!(map_session_status(st, paused), want, "{st:?}/{paused}");
        }
    }

    #[test]
    fn session_backend_get_list_cancel_and_claude_idle() {
        let tmp = TempDir::new().unwrap();
        let (a2a, target, api) = make_session_a2a(tmp.path().into(), LadderConfig::default());
        assert_eq!(a2a.get_task("sess-1").unwrap().state, TaskState::Working);
        let t2 = a2a.get_task("sess-2").unwrap();
        assert_eq!(
            (t2.state, t2.error.as_deref()),
            (TaskState::Failed, Some("crashed"))
        );
        assert_eq!(
            a2a.get_task("nonexistent").unwrap_err().code,
            "taskNotFound"
        );
        assert_eq!(
            a2a.list_tasks(None, None)
                .unwrap()
                .iter()
                .map(|t| t.id.as_str())
                .collect::<Vec<_>>(),
            vec!["sess-1", "sess-2", "sess-3"]
        );
        assert_eq!(a2a.list_tasks(Some("sess-1"), None).unwrap().len(), 1);
        assert_eq!(
            a2a.list_tasks(None, Some(&TaskState::Working))
                .unwrap()
                .len(),
            1
        );
        assert_eq!(
            a2a.list_tasks(None, Some(&TaskState::Failed)).unwrap()[0].id,
            "sess-2"
        );
        let mut cs = SessionState::new("sess-claude".into());
        cs.status = SessionStatus::Running;
        cs.engine = Some("claude-code".into());
        lock(&api.supervisor_state)
            .sessions
            .insert("sess-claude".into(), cs);
        let claimed = [QueuedMessage {
            message_id: "m-c".into(),
            sender: "peer".into(),
            hop: 1,
            context_id: None,
            task_id: None,
            framed: "hi".into(),
            queued_at: now_unix(),
        }];
        assert!(target.is_idle("sess-claude"));
        assert_eq!(
            target.apply_idle_turn("sess-claude", &claimed),
            ApplyOutcome::Held
        );
        assert_eq!(target.unclaimed_step(), LadderStep::Queued);
        assert_eq!(a2a.cancel_task("unknown").unwrap_err().code, "taskNotFound");
        assert_eq!(
            a2a.cancel_task("sess-1").unwrap().state,
            TaskState::Canceled
        );
        assert!(api
            .controls
            .get("sess-1")
            .unwrap()
            .paused
            .load(Ordering::SeqCst));
        assert_eq!(
            lock(&api.supervisor_state).sessions["sess-1"].status,
            SessionStatus::Stopped
        );
    }

    #[tokio::test]
    async fn session_http_card_auth_and_shared_rate_limiter() {
        let tmp = TempDir::new().unwrap();
        let (a2a, _, api) = make_session_a2a(tmp.path().into(), LadderConfig::default());
        let pty = crate::orchestrate::pty::Pty::open().unwrap();
        lock(&api.controls.get("sess-1").unwrap().pty_input).put(pty.master);
        let model = A2aModel {
            name: "kubeadp-agent-orchestrator-test-1".into(),
            description: "orchestrator".into(),
            version: "0.1.0".into(),
            skills: role_skills(ROLE_ORCHESTRATOR),
            url: "http://127.0.0.1:8002".into(),
        };
        let app = a2a_router(
            model.clone(),
            Arc::clone(&a2a) as Arc<dyn TaskBackend>,
            Some(a2a.message_sink()),
            None,
        );
        let res = app
            .clone()
            .oneshot(
                Request::builder()
                    .uri(WELL_KNOWN_AGENT_CARD_PATH)
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        let card: serde_json::Value =
            serde_json::from_slice(&res.into_body().collect().await.unwrap().to_bytes()).unwrap();
        assert_eq!(
            (card["name"].as_str(), card["skills"][0]["id"].as_str()),
            (
                Some("kubeadp-agent-orchestrator-test-1"),
                Some("session-message")
            )
        );
        assert_eq!(
            post_json(&app, "/tasks/sess-1:cancel", "{}").await.1["status"]["state"],
            "TASK_STATE_CANCELED"
        );
        let send = |id: u32| {
            format!(
                r#"{{"message":{{"messageId":"m{id}","taskId":"sess-1","role":"ROLE_USER","parts":[{{"text":"hello"}}],"metadata":{{"a2a.sender":"noisy","a2a.hop":1}}}}}}"#
            )
        };
        assert_eq!(
            post_json(&app, "/message:send", &send(1)).await.0,
            StatusCode::OK
        );
        assert_eq!(lock(&api.message_limits).uses("sess-1", "noisy"), 1);
        {
            let mut lim = lock(&api.message_limits);
            while lim.uses("sess-1", "noisy") < sessions_api::MESSAGE_RATE_MAX {
                lim.record("sess-1", "noisy", Instant::now());
            }
        }
        let (st, body) = post_json(&app, "/message:send", &send(2)).await;
        assert_eq!(st, StatusCode::BAD_REQUEST);
        assert!(body.to_string().contains("budget exhausted"));
        let auth: AuthVerifier = Arc::new(|h: &HeaderMap| {
            h.get(axum::http::header::AUTHORIZATION)
                .and_then(|v| v.to_str().ok())
                == Some("Bearer test-secret")
        });
        let authed = a2a_router(
            model,
            Arc::clone(&a2a) as Arc<dyn TaskBackend>,
            Some(a2a.message_sink()),
            Some(auth),
        );
        assert_eq!(
            authed
                .clone()
                .oneshot(
                    Request::builder()
                        .uri(WELL_KNOWN_AGENT_CARD_PATH)
                        .body(Body::empty())
                        .unwrap()
                )
                .await
                .unwrap()
                .status(),
            StatusCode::OK
        );
        let unauth = authed
            .clone()
            .oneshot(
                Request::builder()
                    .uri("/tasks")
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(
            (
                unauth.status(),
                unauth
                    .headers()
                    .get(axum::http::header::WWW_AUTHENTICATE)
                    .and_then(|v| v.to_str().ok())
            ),
            (StatusCode::UNAUTHORIZED, Some("Bearer"))
        );
        assert_eq!(
            authed
                .oneshot(
                    Request::builder()
                        .uri("/tasks")
                        .header("authorization", "Bearer test-secret")
                        .body(Body::empty())
                        .unwrap()
                )
                .await
                .unwrap()
                .status(),
            StatusCode::OK
        );
    }

    #[test]
    fn sink_backend_to_session_hook_sees_the_message() {
        let tmp = TempDir::new().unwrap();
        let root = tmp.path().join("state-root");
        let root_s = root.to_string_lossy().into_owned();
        let (inbox, dir) =
            crate::core::a2a::testenv::with_env(&[("AGENT_RUN_STATE_ROOT", Some(&root_s))], || {
                let (a2a, _, _) = single_session_a2a(
                    root.clone(),
                    "project-a",
                    SessionStatus::Running,
                    None,
                    false,
                    LadderConfig::default(),
                );
                a2a.message_sink()
                    .deliver("project-a", "peer-agent", "hello from the sink", "msg-1")
                    .unwrap();
                let dir = inbox_dir_for(&root, "project-a");
                let inbox = Inbox::new(&dir);
                assert_eq!(inbox.pending().len(), 1);
                (inbox, dir)
            });
        let dir_s = dir.to_string_lossy().into_owned();
        let rc = crate::core::a2a::testenv::with_env(
            &[(crate::core::a2a::inbox::INBOX_ENV, Some(&dir_s))],
            || crate::core::a2a::inject::run_a2a_hook(&["PostToolUse".into()]),
        );
        assert_eq!(
            (rc, inbox.injected("msg-1"), inbox.pending().is_empty()),
            (0, true, true)
        );
    }

    #[test]
    fn interrupt_stays_queued_and_delivers_when_session_ready() {
        let tmp = TempDir::new().unwrap();
        let root = tmp.path().join("state-root");
        let (a2a, _, _) = single_session_a2a(
            root.clone(),
            "project-a",
            SessionStatus::Running,
            None,
            false,
            LadderConfig::default(),
        );
        let int = DeliveryMeta {
            hop: 0,
            interrupt: true,
            ..Default::default()
        };
        a2a.message_sink()
            .deliver_with_meta("project-a", "peer", "urgent", "msg-1", int.clone())
            .unwrap();
        let inbox = Inbox::new(inbox_dir_for(&root, "project-a"));
        assert!(!inbox.injected("msg-1") && inbox.uninjected_count() == 1);
        let tmp2 = TempDir::new().unwrap();
        let root2 = tmp2.path().join("state-root");
        let ladder = LadderConfig {
            ack_secs: 3600,
            force_secs: 7200,
            ttl_secs: 14400,
        };
        let (a2a2, api2, ctrl) = single_session_a2a(
            root2.clone(),
            "project-a",
            SessionStatus::Starting,
            None,
            true,
            ladder,
        );
        a2a2.message_sink()
            .deliver_with_meta("project-a", "peer", "urgent-2", "msg-int-1", int)
            .unwrap();
        let pty = crate::orchestrate::pty::Pty::open().unwrap();
        lock(&ctrl.as_ref().unwrap().pty_input).put(pty.master);
        lock(&api2.supervisor_state)
            .sessions
            .get_mut("project-a")
            .unwrap()
            .status = SessionStatus::Running;
        let inbox2 = Inbox::new(inbox_dir_for(&root2, "project-a"));
        let deadline = Instant::now() + Duration::from_secs(3);
        while !inbox2.injected("msg-int-1") && Instant::now() < deadline {
            std::thread::sleep(Duration::from_millis(50));
        }
        lock(&ctrl.unwrap().pty_input).take();
        assert!(inbox2.injected("msg-int-1"));
    }

    #[test]
    fn sanitize_synthetic_id_keeps_safe_chars_and_never_yields_empty() {
        assert_eq!(sanitize_synthetic_id("abc-123_XYZ"), "abc-123_XYZ");
        assert_eq!(sanitize_synthetic_id("a b/c:dé"), "abcd");
        assert_eq!(sanitize_synthetic_id("///"), "a2a");
    }

    struct MockServe {
        port: u16,
        seen: Arc<Mutex<Vec<(String, String)>>>,
    }
    impl MockServe {
        fn new() -> Self {
            let listener = std::net::TcpListener::bind((std::net::Ipv4Addr::LOCALHOST, 0)).unwrap();
            let port = listener.local_addr().unwrap().port();
            let seen = Arc::new(Mutex::new(Vec::new()));
            let seen_c = Arc::clone(&seen);
            std::thread::spawn(move || {
                use std::io::{BufRead, Read};
                for stream in listener.incoming().flatten() {
                    let mut r = std::io::BufReader::new(stream.try_clone().unwrap());
                    let mut line = String::new();
                    let _ = r.read_line(&mut line);
                    let mut len = 0usize;
                    loop {
                        let mut h = String::new();
                        if r.read_line(&mut h).unwrap_or(0) == 0 || h == "\r\n" {
                            break;
                        }
                        if let Some(v) = h.to_ascii_lowercase().strip_prefix("content-length:") {
                            len = v.trim().parse().unwrap_or(0);
                        }
                    }
                    let mut body = vec![0u8; len];
                    let _ = r.read_exact(&mut body);
                    let body = String::from_utf8_lossy(&body).into_owned();
                    lock(&seen_c).push((line.clone(), body.clone()));
                    let path = line.split_whitespace().nth(1).unwrap_or("");
                    let resp = if path.ends_with("/synthetic") {
                        format!(r#"{{"data":{{"type":"synthetic","payload":{body}}}}}"#)
                    } else if path == "/api/session/active" {
                        "{}".into()
                    } else {
                        r#"{"data":{"id":"ses_test1"}}"#.into()
                    };
                    let mut w = stream;
                    let _ = write!(w, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{resp}", resp.len());
                }
            });
            Self { port, seen }
        }
    }

    #[test]
    fn opencode_session_synthetic_and_cold_serve_cases() {
        let tmp = TempDir::new().unwrap();
        let root = tmp.path().join("state-root");
        let mock = MockServe::new();
        crate::engine::opencode::serve::write_state(
            &crate::engine::opencode::serve::state_path(&root, "opencode-sess"),
            &crate::engine::opencode::serve::ServeState {
                port: mock.port,
                session_id: Some("ses_test1".into()),
                ready: true,
                password: None,
            },
        )
        .unwrap();
        let root_s = root.to_string_lossy().into_owned();
        let _env = crate::core::a2a::testenv::Guard::set(&[
            ("AGENT_RUN_STATE_ROOT", Some(&root_s)),
            ("AGENT_RUN_WORKSPACE_ROOT", Some(&root_s)),
        ]);
        let ladder = LadderConfig {
            ack_secs: 3600,
            force_secs: 7200,
            ttl_secs: 14400,
        };
        let (a2a, _, ctrl) = single_session_a2a(
            root.clone(),
            "opencode-sess",
            SessionStatus::Running,
            Some("opencode"),
            true,
            ladder,
        );
        lock(&ctrl.unwrap().pty_input).put(3);
        let int = DeliveryMeta {
            hop: 1,
            interrupt: true,
            ..Default::default()
        };
        a2a.message_sink()
            .deliver_with_meta("opencode-sess", "peer-a", "first", "m-1", int.clone())
            .unwrap();
        a2a.message_sink()
            .deliver_with_meta("opencode-sess", "peer-a", "second", "m-2", int.clone())
            .unwrap();
        let inbox = Inbox::new(inbox_dir_for(&root, "opencode-sess"));
        let deadline = Instant::now() + Duration::from_secs(3);
        while (!inbox.injected("m-1") || !inbox.injected("m-2")) && Instant::now() < deadline {
            std::thread::sleep(Duration::from_millis(50));
        }
        assert!(inbox.injected("m-1") && inbox.injected("m-2"));
        let reqs = lock(&mock.seen).clone();
        assert!(!reqs.iter().any(|(l, _)| l.contains("/prompt")));
        let syn: Vec<_> = reqs
            .iter()
            .filter(|(l, _)| l.contains("/synthetic"))
            .collect();
        assert_eq!(syn.len(), 2);
        let v1: serde_json::Value = serde_json::from_str(&syn[0].1).unwrap();
        assert_eq!(
            (
                v1["id"].as_str(),
                v1["description"].as_str(),
                v1["text"].as_str()
            ),
            (
                Some("msg_m-1"),
                Some("A2A from peer-a (hop 1)"),
                Some("first")
            )
        );
        let (cold, _, _) = single_session_a2a(
            root.clone(),
            "opencode-cold",
            SessionStatus::Running,
            Some("opencode"),
            true,
            ladder,
        );
        cold.message_sink()
            .deliver_with_meta("opencode-cold", "peer-a", "cold", "m-cold-1", int)
            .unwrap();
        std::thread::sleep(Duration::from_millis(150));
        let ci = Inbox::new(inbox_dir_for(&root, "opencode-cold"));
        assert!(!ci.injected("m-cold-1") && ci.uninjected_count() == 1);
    }

    #[tokio::test]
    async fn test_session_server_routed_deliver() {
        let tmp = TempDir::new().unwrap();
        let root = tmp.path().join("state-root");
        let (a2a, _, _) = single_session_a2a(
            root.clone(),
            "sess-1",
            SessionStatus::Running,
            None,
            false,
            LadderConfig::default(),
        );
        let app = deliver_router(a2a);
        let m1 = r#"{"messageId":"m-1","from":{"namespace":"default","agent":"ag-1","kind":"job","name":"job-1"},"to":{"namespace":"default","agent":"orch-a","kind":"session","name":"sess-1"},"contextId":"ctx-1","text":"hello","hop":0}"#;
        let (st, body) = post_json(&app, "/api/v1/a2a/deliver", m1).await;
        assert_eq!(
            (st, body["delivered"].as_bool()),
            (StatusCode::OK, Some(true))
        );
        let inbox = Inbox::new(inbox_dir_for(&root, "sess-1"));
        assert_eq!(
            (inbox.pending().len(), inbox.pending()[0].sender.as_str()),
            (1, "default/ag-1/job/job-1")
        );
        assert_eq!(
            post_json(&app, "/api/v1/a2a/deliver", m1).await.0,
            StatusCode::OK
        );
        assert_eq!(inbox.pending().len(), 1);
        for payload in [
            r#"{"messageId":"m-miss","from":{"kind":"job","name":"job-1"},"to":{"kind":"session","name":"no-such-session"},"text":"hi","hop":0}"#,
            r#"{"messageId":"m-job","from":{"kind":"session","name":"s-1"},"to":{"kind":"job","name":"job-1"},"text":"hi","hop":0}"#,
        ] {
            let (st, body) = post_json(&app, "/api/v1/a2a/deliver", payload).await;
            assert_eq!(
                (st, body["code"].as_str()),
                (StatusCode::NOT_FOUND, Some("unknown_target"))
            );
        }
    }
}
