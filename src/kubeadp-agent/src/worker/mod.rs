//! `worker`: the HTTP API server that executes kubeadp-agent jobs remotely
//! (former `agent-run-api` modules, except its `main`).

pub mod antigravity_home;
pub mod antigravity_plugin;
pub mod entry;
pub mod mcp_servers;
pub mod opencode_config;
#[cfg(feature = "engine")]
pub mod queue_supervisor;
pub mod recovery;
pub mod server;

#[cfg(feature = "a2a")]
pub mod a2a;
