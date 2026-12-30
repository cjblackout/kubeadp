//! `GET /api/v1/capabilities` (design E1).
//!
//! The handler walks [`crate::engine::EngineRegistry::enabled_ids()`] and
//! returns each engine's effective (post-`EmulatingEngine`, E4) capability
//! table. It is built purely from the static [`crate::engine::capability::ENDPOINTS`]
//! table plus each engine's `capabilities()` report and never reaches a live
//! engine process.
//!
//! The route is registered in [`crate::server::router_with_rc`] (behind
//! the same bearer layer as every other `/api/v1` route), carrying the engine
//! registry as an axum `Extension<Arc<EngineRegistry>>`. `router_with_rc`
//! supplies an empty registry by default; the engine-aware entry point
//! [`crate::server::router_with_engines`] lets the role entry points
//! pass their configured registry through (E3/E5). Like the rest of E1,
//! nothing routes through the engine trait yet: with no engines registered
//! the endpoint returns an empty list.

use axum::extract::Extension;
use axum::response::{IntoResponse, Response};
use axum::Json;
use serde_json::{json, Value};
use std::sync::Arc;

use crate::engine::EngineRegistry;

/// The response shape: `{"capabilities": [CapabilityTable, ...]}` keyed by
/// engine (unique per engine+transport). Deterministic: registry ids are
/// returned sorted and each engine's table is a `BTreeMap`.
pub fn capabilities_json(registry: &EngineRegistry) -> Value {
    capabilities_json_with_features(registry, &[])
}

/// Same as [`capabilities_json`], adding `"features"` when `features` is non-empty.
pub fn capabilities_json_with_features(registry: &EngineRegistry, features: &[&str]) -> Value {
    let tables: Vec<Value> = registry
        .enabled_ids()
        .iter()
        .filter_map(|id| {
            let table = registry.capability_table(id)?;
            let interactive_login = registry
                .engine(id)
                .map(|e| e.supports_auth())
                .unwrap_or(false);
            let mut val = serde_json::to_value(&table).ok()?;
            if let Some(obj) = val.as_object_mut() {
                obj.insert("interactive_login".to_string(), json!(interactive_login));
            }
            Some(val)
        })
        .collect();
    let mut all: Vec<&str> = features.to_vec();
    for feature in [
        "quota.v2",
        "a2a.mesh",
        "job.contexts",
        "access.token",
        "access.server_token",
        "run.credentials",
        "run.settings",
    ] {
        if !all.contains(&feature) {
            all.push(feature);
        }
    }
    json!({ "capabilities": tables, "features": all })
}

/// `GET /api/v1/capabilities` handler (engine-gated: the route is registered
/// only when the crate builds with the `engine` feature).
pub async fn capabilities_handler(
    config: Option<Extension<Arc<crate::core::config::Config>>>,
    Extension(registry): Extension<Arc<EngineRegistry>>,
    sessions: Option<Extension<Arc<crate::server::sessions::SessionsApiState>>>,
) -> Response {
    let features: &[&str] = if sessions.is_some() {
        // The orchestrator/session role: it can apply and attach sessions AND
        // (since HTTP server-routed delivery) receive messages on those
        // sessions (the server POSTs to `/api/v1/a2a/deliver`).
        &[
            "sessions.apply",
            "session.attach",
            "a2a.deliver",
            "session.remote_control",
            "session.model",
            "session.repository",
            "workspace.projects",
        ]
    } else {
        &["a2a.deliver", "workspace.projects"]
    };
    let mut payload = capabilities_json_with_features(&registry, features);
    if let (Some(obj), Some(Extension(cfg))) = (payload.as_object_mut(), config) {
        obj.insert("boot_id".to_string(), serde_json::json!(cfg.boot_id));
    }
    Json(payload).into_response()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn features_included_only_when_non_empty() {
        let reg = EngineRegistry::new();
        let worker_val = capabilities_json_with_features(&reg, &[]);
        let worker_features = worker_val["features"].as_array().unwrap();
        assert!(worker_features.iter().any(|v| v == "quota.v2"));
        assert!(!worker_features.iter().any(|v| v == "sessions.apply"));

        let orch_val = capabilities_json_with_features(&reg, &["sessions.apply"]);
        let features = orch_val["features"].as_array().unwrap();
        assert!(features.iter().any(|v| v == "quota.v2"));
        assert!(features.iter().any(|v| v == "sessions.apply"));
    }
}
