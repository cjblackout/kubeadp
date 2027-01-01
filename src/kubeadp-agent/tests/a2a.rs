//! Feature-gated integration tests for the A2A module (`--features a2a`).
#![cfg(feature = "a2a")]

use a2a::TaskState;
use axum::body::Body;
use axum::http::{HeaderMap, Request, StatusCode};
use axum::Router;
use kubeadp_agent::core::a2a::{
    a2a_router, constant_time_eq, map_job_status, A2aModel, A2aTask, AuthVerifier, TaskBackend,
    WELL_KNOWN_AGENT_CARD_PATH,
};
use kubeadp_agent::core::job::JobStatus;
use std::collections::HashMap;
use std::sync::{Arc, Mutex};
use tower::ServiceExt;

/// An in-memory fake backend used by the binding tests.
struct FakeBackend {
    tasks: Mutex<HashMap<String, A2aTask>>,
}

impl FakeBackend {
    fn with(tasks: Vec<A2aTask>) -> Arc<Self> {
        Arc::new(Self {
            tasks: Mutex::new(tasks.into_iter().map(|t| (t.id.clone(), t)).collect()),
        })
    }
}

impl TaskBackend for FakeBackend {
    fn get_task(&self, task_id: &str) -> Result<A2aTask, kubeadp_agent::core::a2a::A2AError> {
        self.tasks
            .lock()
            .unwrap()
            .get(task_id)
            .cloned()
            .ok_or_else(|| kubeadp_agent::core::a2a::A2AError::task_not_found(task_id))
    }

    fn list_tasks(
        &self,
        context_id: Option<&str>,
        state: Option<&TaskState>,
    ) -> Result<Vec<A2aTask>, kubeadp_agent::core::a2a::A2AError> {
        Ok(self
            .tasks
            .lock()
            .unwrap()
            .values()
            .filter(|t| context_id.is_none_or(|c| t.context_id.as_deref() == Some(c)))
            .filter(|t| state.is_none_or(|s| &t.state == s))
            .cloned()
            .collect())
    }

    fn cancel_task(&self, task_id: &str) -> Result<A2aTask, kubeadp_agent::core::a2a::A2AError> {
        let mut guard = self.tasks.lock().unwrap();
        let task = guard
            .get_mut(task_id)
            .ok_or_else(|| kubeadp_agent::core::a2a::A2AError::task_not_found(task_id))?;
        if task.state.is_terminal() {
            return Err(kubeadp_agent::core::a2a::A2AError::task_not_cancelable(
                task_id,
            ));
        }
        task.state = TaskState::Canceled;
        Ok(task.clone())
    }
}

fn test_model() -> A2aModel {
    A2aModel {
        name: "test-agent".to_string(),
        description: "A test agent".to_string(),
        version: "1.0.0".to_string(),
        skills: vec![],
        url: "http://localhost:8080".to_string(),
    }
}

fn verifier_ok() -> AuthVerifier {
    Arc::new(|headers: &HeaderMap| {
        headers
            .get("authorization")
            .and_then(|v| v.to_str().ok())
            .is_some_and(|v| {
                v.strip_prefix("Bearer ")
                    .is_some_and(|t| constant_time_eq(t.as_bytes(), b"good-token"))
            })
    })
}

fn test_router(backend: Arc<dyn TaskBackend>, auth: Option<AuthVerifier>) -> Router {
    a2a_router(test_model(), backend, None, auth)
}

async fn body_string(body: Body) -> String {
    let bytes = http_body_util::BodyExt::collect(body)
        .await
        .expect("body")
        .to_bytes();
    String::from_utf8_lossy(&bytes).to_string()
}

fn get(uri: &str) -> Request<Body> {
    Request::builder()
        .uri(uri)
        .body(Body::empty())
        .expect("request")
}

fn get_auth(uri: &str) -> Request<Body> {
    Request::builder()
        .uri(uri)
        .header("authorization", "Bearer good-token")
        .body(Body::empty())
        .expect("request")
}

fn post_auth(uri: &str, body: &str) -> Request<Body> {
    Request::builder()
        .method("POST")
        .uri(uri)
        .header("authorization", "Bearer good-token")
        .header("a2a-version", "1.0")
        .header("content-type", "application/json")
        .body(Body::from(body.to_string()))
        .expect("request")
}

// ---------------------------------------------------------------------------
// Agent card
// ---------------------------------------------------------------------------

#[tokio::test]
async fn card_is_served_without_auth_and_has_expected_content() {
    let backend: Arc<dyn TaskBackend> = FakeBackend::with(vec![]);
    let app = test_router(backend, Some(verifier_ok()));

    let res = app
        .clone()
        .oneshot(get(WELL_KNOWN_AGENT_CARD_PATH))
        .await
        .unwrap();
    assert_eq!(res.status(), StatusCode::OK);
    let value: serde_json::Value =
        serde_json::from_str(&body_string(res.into_body()).await).unwrap();

    assert_eq!(value["name"], "test-agent");
    assert_eq!(value["description"], "A test agent");
    assert_eq!(value["version"], "1.0.0");
    // capabilities.streaming = true
    assert_eq!(value["capabilities"]["streaming"], true);
    // skills = the model's skill list (the test model carries none; the
    // role-specific skill list is covered in core/a2a/card.rs tests).
    let skills = value["skills"].as_array().unwrap();
    assert_eq!(skills.len(), 0);
    // securitySchemes carries a bearer scheme (nested under the SDK's
    // httpAuthSecurityScheme discriminator, matching the A2A wire shape).
    assert_eq!(
        value["securitySchemes"]["bearer"]["httpAuthSecurityScheme"]["scheme"],
        "bearer"
    );
    // supportedInterfaces advertises the HTTP+JSON (REST) binding
    assert_eq!(
        value["supportedInterfaces"][0]["url"],
        "http://localhost:8080"
    );
    assert_eq!(
        value["supportedInterfaces"][0]["protocolBinding"],
        "HTTP+JSON"
    );
    assert_eq!(value["supportedInterfaces"].as_array().unwrap().len(), 1);
}

#[tokio::test]
async fn card_requires_no_token_even_when_auth_configured() {
    let backend: Arc<dyn TaskBackend> = FakeBackend::with(vec![]);
    let app = test_router(backend, Some(verifier_ok()));
    let res = app.oneshot(get(WELL_KNOWN_AGENT_CARD_PATH)).await.unwrap();
    assert_eq!(res.status(), StatusCode::OK);
}

// ---------------------------------------------------------------------------
// Auth runs before body validation: unauthenticated requests answer 401 on
// every protected route (even with an empty/invalid body), never the body's
// own validation error.
// ---------------------------------------------------------------------------

fn unauth(uri: &str, method: &str, body: &str) -> Request<Body> {
    Request::builder()
        .method(method)
        .uri(uri)
        .header("content-type", "application/json")
        .body(Body::from(body.to_string()))
        .expect("request")
}

async fn assert_unauthenticated(app: &Router, uri: &str, method: &str, body: &str) {
    let res = app
        .clone()
        .oneshot(unauth(uri, method, body))
        .await
        .unwrap();
    assert_eq!(
        res.status(),
        StatusCode::UNAUTHORIZED,
        "{method} {uri} (body {body:?})"
    );
    assert_eq!(
        res.headers()
            .get("www-authenticate")
            .and_then(|v| v.to_str().ok()),
        Some("Bearer"),
        "{method} {uri}"
    );
    let value: serde_json::Value =
        serde_json::from_str(&body_string(res.into_body()).await).unwrap();
    assert_eq!(
        value["error"]["status"], "UNAUTHENTICATED",
        "{method} {uri}"
    );
}

#[tokio::test]
async fn unauthenticated_message_send_answers_401_not_body_validation() {
    // A POST /message:send with an EMPTY body addresses no task/context; the
    // OLD behaviour validated the body first and answered 400
    // "message must address a task or context". Authentication must run first:
    // an unauthenticated request answers 401 regardless of the body.
    let backend: Arc<dyn TaskBackend> = FakeBackend::with(vec![]);
    let app = test_router(backend, Some(verifier_ok()));
    assert_unauthenticated(&app, "/message:send", "POST", "").await;
    assert_unauthenticated(&app, "/message:send", "POST", "{}").await;
}

#[tokio::test]
async fn unauthenticated_get_tasks_and_get_task_answer_401() {
    let task = A2aTask {
        id: "t1".to_string(),
        context_id: Some("c1".to_string()),
        state: TaskState::Working,
        status_message: None,
        error: None,
        artifacts: None,
    };
    let backend: Arc<dyn TaskBackend> = FakeBackend::with(vec![task]);
    let app = test_router(backend, Some(verifier_ok()));
    assert_unauthenticated(&app, "/tasks", "GET", "").await;
    assert_unauthenticated(&app, "/tasks/t1", "GET", "").await;
}

// ---------------------------------------------------------------------------
// Auth on the non-card routes
// ---------------------------------------------------------------------------

#[tokio::test]
async fn protected_routes_require_bearer_token() {
    let task = A2aTask {
        id: "t1".to_string(),
        context_id: Some("c1".to_string()),
        state: TaskState::Completed,
        status_message: None,
        error: None,
        artifacts: None,
    };
    let backend: Arc<dyn TaskBackend> = FakeBackend::with(vec![task]);
    let app = test_router(backend, Some(verifier_ok()));

    // JSON-RPC /rpc is not mounted; unauthenticated, the auth layer answers
    // 401 before routing (no path probing).
    let req = Request::builder()
        .method("POST")
        .uri("/rpc")
        .header("content-type", "application/json")
        .body(Body::from(
            r#"{"jsonrpc":"2.0","id":1,"method":"GetTask","params":{"id":"t1"}}"#.to_string(),
        ))
        .unwrap();
    let res = app.clone().oneshot(req).await.unwrap();
    assert_eq!(res.status(), StatusCode::UNAUTHORIZED);

    // No auth header on a REST route -> HTTP 401 UNAUTHENTICATED (the A2A
    // problem+json envelope, per the A2A HTTP+JSON binding).
    let res = app.clone().oneshot(get("/tasks")).await.unwrap();
    assert_eq!(res.status(), StatusCode::UNAUTHORIZED);
    let challenge = res
        .headers()
        .get("www-authenticate")
        .and_then(|v| v.to_str().ok())
        .map(str::to_owned);
    let value: serde_json::Value =
        serde_json::from_str(&body_string(res.into_body()).await).unwrap();
    assert_eq!(value["error"]["status"], "UNAUTHENTICATED");
    // The A2A binding requires a WWW-Authenticate: Bearer challenge.
    assert_eq!(challenge.as_deref(), Some("Bearer"));

    // Wrong token -> same 401 rejection.
    let req = Request::builder()
        .uri("/tasks")
        .header("authorization", "Bearer wrong-token")
        .body(Body::empty())
        .unwrap();
    let res = app.clone().oneshot(req).await.unwrap();
    assert_eq!(res.status(), StatusCode::UNAUTHORIZED);

    // Correct token -> 200.
    let res = app.clone().oneshot(get_auth("/tasks")).await.unwrap();
    assert_eq!(res.status(), StatusCode::OK);
}

// ---------------------------------------------------------------------------
// GetTask / ListTasks / CancelTask through REST binding
// ---------------------------------------------------------------------------

#[tokio::test]
async fn get_task_through_rest() {
    let task = A2aTask {
        id: "t1".to_string(),
        context_id: Some("c1".to_string()),
        state: TaskState::Completed,
        status_message: Some("done".to_string()),
        error: None,
        artifacts: None,
    };
    let backend: Arc<dyn TaskBackend> = FakeBackend::with(vec![task]);
    let app = test_router(backend, Some(verifier_ok()));

    // REST GET /tasks/<id>
    let res = app.clone().oneshot(get_auth("/tasks/t1")).await.unwrap();
    assert_eq!(res.status(), StatusCode::OK);
    let v: serde_json::Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
    assert_eq!(v["id"], "t1");
    assert_eq!(v["contextId"], "c1");
    assert_eq!(v["status"]["state"], "TASK_STATE_COMPLETED");
}

#[tokio::test]
async fn list_tasks_through_rest_with_filters() {
    let tasks = vec![
        A2aTask {
            id: "t1".to_string(),
            context_id: Some("c1".to_string()),
            state: TaskState::Completed,
            status_message: None,
            error: None,
            artifacts: None,
        },
        A2aTask {
            id: "t2".to_string(),
            context_id: Some("c2".to_string()),
            state: TaskState::Working,
            status_message: None,
            error: None,
            artifacts: None,
        },
    ];
    let backend: Arc<dyn TaskBackend> = FakeBackend::with(tasks);
    let app = test_router(backend, Some(verifier_ok()));

    // REST GET /tasks?contextId=c1
    let res = app
        .clone()
        .oneshot(get_auth("/tasks?contextId=c1"))
        .await
        .unwrap();
    assert_eq!(res.status(), StatusCode::OK);
    let v: serde_json::Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
    let list = v["tasks"].as_array().unwrap();
    assert_eq!(list.len(), 1);
    assert_eq!(list[0]["id"], "t1");
    assert_eq!(v["totalSize"], 1);

    // REST GET /tasks?status=TASK_STATE_WORKING (SDK uses canonical TaskState
    // names; the old bindings accepted the lowercase short names)
    let res = app
        .clone()
        .oneshot(get_auth("/tasks?status=TASK_STATE_WORKING"))
        .await
        .unwrap();
    let v: serde_json::Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
    let list = v["tasks"].as_array().unwrap();
    assert_eq!(list.len(), 1);
    assert_eq!(list[0]["id"], "t2");
}

#[tokio::test]
async fn list_tasks_pagination_and_stable_ordering() {
    let tasks: Vec<A2aTask> = (0..15)
        .rev()
        .map(|i| A2aTask {
            id: format!("task-{:02}", i),
            context_id: Some("ctx".to_string()),
            state: TaskState::Working,
            status_message: None,
            error: None,
            artifacts: None,
        })
        .collect();
    let backend: Arc<dyn TaskBackend> = FakeBackend::with(tasks);
    let app = test_router(backend, Some(verifier_ok()));

    // Page 1: pageSize=5
    let res = app
        .clone()
        .oneshot(get_auth("/tasks?pageSize=5"))
        .await
        .unwrap();
    assert_eq!(res.status(), StatusCode::OK);
    let v: serde_json::Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
    let list = v["tasks"].as_array().unwrap();
    assert_eq!(list.len(), 5);
    // Stable sorted order by id: task-00 .. task-04
    assert_eq!(list[0]["id"], "task-00");
    assert_eq!(list[4]["id"], "task-04");
    assert_eq!(v["nextPageToken"], "5");
    assert_eq!(v["totalSize"], 15);

    // Page 2: with pageToken=5
    let res = app
        .clone()
        .oneshot(get_auth("/tasks?pageSize=5&pageToken=5"))
        .await
        .unwrap();
    assert_eq!(res.status(), StatusCode::OK);
    let v: serde_json::Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
    let list = v["tasks"].as_array().unwrap();
    assert_eq!(list.len(), 5);
    assert_eq!(list[0]["id"], "task-05");
    assert_eq!(list[4]["id"], "task-09");
    assert_eq!(v["nextPageToken"], "10");

    // Page 3: with pageToken=10
    let res = app
        .clone()
        .oneshot(get_auth("/tasks?pageSize=5&pageToken=10"))
        .await
        .unwrap();
    assert_eq!(res.status(), StatusCode::OK);
    let v: serde_json::Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
    let list = v["tasks"].as_array().unwrap();
    assert_eq!(list.len(), 5);
    assert_eq!(list[0]["id"], "task-10");
    assert_eq!(list[4]["id"], "task-14");
    assert_eq!(v["nextPageToken"], "");

    // Invalid pageToken offset out of bounds -> error
    let res = app
        .clone()
        .oneshot(get_auth("/tasks?pageSize=5&pageToken=99"))
        .await
        .unwrap();
    assert_eq!(res.status(), StatusCode::BAD_REQUEST);
}

#[tokio::test]
async fn cancel_task_through_rest() {
    let tasks = vec![
        A2aTask {
            id: "t1".to_string(),
            context_id: Some("c1".to_string()),
            state: TaskState::Working,
            status_message: None,
            error: None,
            artifacts: None,
        },
        A2aTask {
            id: "t2".to_string(),
            context_id: Some("c2".to_string()),
            state: TaskState::Completed,
            status_message: None,
            error: None,
            artifacts: None,
        },
    ];
    let backend: Arc<dyn TaskBackend> = FakeBackend::with(tasks);
    let app = test_router(backend, Some(verifier_ok()));

    // REST POST /tasks/t1:cancel
    let res = app
        .clone()
        .oneshot(post_auth("/tasks/t1:cancel", ""))
        .await
        .unwrap();
    assert_eq!(res.status(), StatusCode::OK);
    let v: serde_json::Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
    assert_eq!(v["status"]["state"], "TASK_STATE_CANCELED");

    // Cancel again (already canceled) -> taskNotCancelable (400), never 404.
    let res = app
        .clone()
        .oneshot(post_auth("/tasks/t1:cancel", ""))
        .await
        .unwrap();
    assert_eq!(res.status(), StatusCode::BAD_REQUEST);
    let v: serde_json::Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
    assert_eq!(v["error"]["details"][0]["reason"], "TASK_NOT_CANCELABLE");

    // REST legacy POST /tasks/t1/cancel (already canceled) -> taskNotCancelable.
    let res = app
        .clone()
        .oneshot(post_auth("/tasks/t1/cancel", ""))
        .await
        .unwrap();
    assert_eq!(res.status(), StatusCode::BAD_REQUEST);
    let v: serde_json::Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
    assert_eq!(v["error"]["details"][0]["reason"], "TASK_NOT_CANCELABLE");

    // REST cancel on a completed task -> TaskNotCancelable error
    let res = app
        .clone()
        .oneshot(post_auth("/tasks/t2:cancel", ""))
        .await
        .unwrap();
    assert_eq!(res.status(), StatusCode::BAD_REQUEST);
    let v: serde_json::Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
    assert_eq!(v["error"]["details"][0]["reason"], "TASK_NOT_CANCELABLE");
}

// ---------------------------------------------------------------------------
// Unknown task -> A2A TaskNotFound (404 for REST, code in JSON-RPC)
// ---------------------------------------------------------------------------

#[tokio::test]
async fn unknown_task_returns_task_not_found() {
    let backend: Arc<dyn TaskBackend> = FakeBackend::with(vec![]);
    let app = test_router(backend, Some(verifier_ok()));

    // REST: 404 with the A2A error code.
    let res = app.clone().oneshot(get_auth("/tasks/nope")).await.unwrap();
    assert_eq!(res.status(), StatusCode::NOT_FOUND);
    let v: serde_json::Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
    // SDK REST envelope: error.details[0].reason is the A2A error code.
    assert_eq!(v["error"]["details"][0]["reason"], "TASK_NOT_FOUND");
    assert_eq!(v["error"]["status"], "NOT_FOUND");
}

// ---------------------------------------------------------------------------
// Unsupported-method tests (SDK-wire behaviour; never 404, never 501)
// ---------------------------------------------------------------------------

#[tokio::test]
async fn send_message_rest_is_unsupported_when_no_sink() {
    let backend: Arc<dyn TaskBackend> = FakeBackend::with(vec![]);
    let app = test_router(backend, Some(verifier_ok()));

    // REST -> the SDK maps UNSUPPORTED_OPERATION to HTTP 400 with the A2A
    // problem+json envelope.
    let res = app
        .clone()
        .oneshot(post_auth("/message:send", "{}"))
        .await
        .unwrap();
    assert_eq!(res.status(), StatusCode::BAD_REQUEST);
    let v: serde_json::Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
    let reason = v["error"]["details"][0]["reason"].as_str().unwrap_or("");
    assert_eq!(reason, "UNSUPPORTED_OPERATION");
}

#[tokio::test]
async fn subscribe_streaming_push_and_extended_card_answer_sdk_codes() {
    let backend: Arc<dyn TaskBackend> = FakeBackend::with(vec![]);
    let app = test_router(backend, Some(verifier_ok()));

    // The SDK REST binding serves all these paths; the capability is absent,
    // so each answers HTTP 400 with the A2A problem+json envelope carrying the
    // matching ErrorInfo reason in details[0].reason.
    let cases: Vec<(&str, &str, &str)> = vec![
        // (REST path, HTTP method, expected ErrorInfo reason)
        ("/message:stream", "POST", "UNSUPPORTED_OPERATION"),
        ("/message/send", "POST", "UNSUPPORTED_OPERATION"),
        ("/message/stream", "POST", "UNSUPPORTED_OPERATION"),
        (
            "/extendedAgentCard",
            "GET",
            "EXTENDED_AGENT_CARD_NOT_CONFIGURED",
        ),
        (
            "/agent-card/extended",
            "GET",
            "EXTENDED_AGENT_CARD_NOT_CONFIGURED",
        ),
        ("/tasks/t1/subscribe", "GET", "UNSUPPORTED_OPERATION"),
        ("/tasks/t1/subscribe", "POST", "UNSUPPORTED_OPERATION"),
        (
            "/tasks/t1/pushNotificationConfigs",
            "GET",
            "PUSH_NOTIFICATION_NOT_SUPPORTED",
        ),
        (
            "/tasks/t1/pushNotificationConfigs",
            "POST",
            "PUSH_NOTIFICATION_NOT_SUPPORTED",
        ),
    ];
    for (path, method, reason) in cases {
        let body = match method {
            "POST" => r#"{}"#,
            _ => "",
        };
        let req = Request::builder()
            .method(method)
            .uri(path)
            .header("authorization", "Bearer good-token")
            .header("content-type", "application/json")
            .body(Body::from(body))
            .unwrap();
        let res = app.clone().oneshot(req).await.unwrap();
        assert_eq!(res.status(), StatusCode::BAD_REQUEST, "path {path}");
        let v: serde_json::Value =
            serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        let got = v["error"]["details"][0]["reason"].as_str().unwrap_or("");
        assert_eq!(got, reason, "path {path}");
    }
}

// ---------------------------------------------------------------------------
// State mapping table
// ---------------------------------------------------------------------------

#[test]
fn job_status_to_a2a_state_mapping_table() {
    let cases: Vec<(JobStatus, TaskState)> = vec![
        (JobStatus::Running, TaskState::Working),
        (JobStatus::Done, TaskState::Completed),
        (JobStatus::Failed, TaskState::Failed),
        (JobStatus::Incomplete, TaskState::Failed),
        (JobStatus::QuotaExhausted, TaskState::Failed),
        (JobStatus::SelfTerminated, TaskState::Canceled),
        (JobStatus::Killed, TaskState::Canceled),
        (JobStatus::Interrupted, TaskState::InputRequired),
    ];
    for (job, expected) in cases {
        assert_eq!(map_job_status(job), expected, "mapping {job:?}");
    }
}
