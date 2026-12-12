//! `cli`: the remote CLI client modules for the `kubeadp-cli` binary (former
//! `agent-run-cli` modules, except its `main`).

pub mod auth;
pub mod cli_def;
pub mod client;
pub mod cluster;
pub mod config;
pub mod events_cli;
pub mod kubeadp_cli;
pub mod terminal;

pub use cli_def::*;
