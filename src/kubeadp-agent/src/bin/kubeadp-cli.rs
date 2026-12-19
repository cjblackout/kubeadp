//! kubeadp-cli: unified CLI binary for kubeadp.
//!
//! Supports worker-plane sub-menus (`job`, `quota`, `worker`), config/context
//! management (`config`), auth (`auth`), and cluster-plane read verbs
//! (`get`, `describe`, `list`).

use clap::Parser;
use std::process::exit;

use kubeadp_agent::cli::kubeadp_cli::KubeadpCli;

fn main() {
    let cli = KubeadpCli::parse();
    if let Err(err) = cli.execute() {
        eprintln!("Error: {:#}", err);
        exit(1);
    }
}
