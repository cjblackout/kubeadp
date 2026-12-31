//! kubeadp-cli: server-only CLI binary for kubeadp.

use clap::Parser;
use std::process::exit;

use kubeadp_agent::cli::kubeadp_cli::{CliExit, KubeadpCli};

fn main() {
    let cli = KubeadpCli::parse();
    if let Err(err) = cli.execute() {
        if let Some(code) = err.downcast_ref::<CliExit>() {
            exit(code.0);
        }
        eprintln!("Error: {:#}", err);
        exit(1);
    }
}
