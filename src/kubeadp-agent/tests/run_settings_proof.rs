// Copyright Contributors to the kubeadp project

//! Proof tests for per-run settings materialization across all three engines
//! (`opencode`, `claude-code`, `antigravity`).
//!
//! Each engine runs a fake executable that reads ONLY where the real engine
//! looks (environment, CLI options, and `$HOME`) and prints a JSON report of:
//! - instructions
//! - skills
//! - mcp servers (including the agent's existing `a2a` server)
//! - granted environment
//! - sign-in / provider preservation
//! - secret-free persistent state & worktree after cleanup

use std::collections::BTreeMap;
use std::fs;
use std::os::unix::fs::PermissionsExt;
use std::path::Path;
use std::process::Command;

use base64::Engine as _;
use kubeadp_agent::core::run_creds::{
    install_job_creds, job_creds_dir, load_job_env, load_job_settings, remove_job_creds_and_marks,
    RunCredEntry, RunCredsPayload, RunGrantsPayload, RunInstructionEntry, RunMCPServerEntry,
};
use kubeadp_agent::core::run_settings::{materialize_run_settings, merge_claude_cli_args};

fn write_fake_engine(dir: &Path, name: &str, body: &str) -> std::path::PathBuf {
    let p = dir.join(name);
    fs::write(&p, body).unwrap();
    fs::set_permissions(&p, fs::Permissions::from_mode(0o755)).unwrap();
    p
}

fn make_fake_npm_mcp(plugins_dir: &Path, pkg: &str) {
    let pkg_dir = plugins_dir.join("node_modules").join(pkg);
    fs::create_dir_all(&pkg_dir).unwrap();
    fs::write(
        pkg_dir.join("package.json"),
        format!(r#"{{"name":"{pkg}","bin":"./index.js"}}"#),
    )
    .unwrap();
    fs::write(pkg_dir.join("index.js"), "console.log('ok');").unwrap();
}

fn build_payload(label: &str, secret_val: &str, pkg: &str) -> RunCredsPayload {
    let mut env = BTreeMap::new();
    env.insert("AUTH_HEADER".into(), "Bearer ${MCP_TOKEN}".into());
    RunCredsPayload {
        items: vec![RunCredEntry {
            name: "mcp-tok".into(),
            env: "MCP_TOKEN".into(),
            mount_path: String::new(),
            file_mode: None,
            value_b64: Some(base64::engine::general_purpose::STANDARD.encode(secret_val)),
            files_b64: BTreeMap::new(),
        }],
        grants: Some(RunGrantsPayload {
            ro_paths: vec![],
            rw_paths: vec![],
            env: vec![format!("PROJ_{label}_FLAG")],
        }),
        skills: vec![],
        mcp_servers: vec![RunMCPServerEntry {
            name: format!("srv-{label}"),
            package: pkg.into(),
            args: vec![],
            env,
        }],
        instructions: vec![RunInstructionEntry {
            origin: "project".into(),
            content: format!("Rules for project {label}"),
        }],
    }
}

fn assert_no_secret_in_tree(root: &Path, secret: &str) {
    if !root.exists() {
        return;
    }
    for ent in walkdir_files(root) {
        if let Ok(text) = fs::read_to_string(&ent) {
            assert!(
                !text.contains(secret),
                "secret leaked into persistent path {}",
                ent.display()
            );
        }
    }
}

fn walkdir_files(root: &Path) -> Vec<std::path::PathBuf> {
    let mut out = Vec::new();
    let Ok(rd) = fs::read_dir(root) else {
        return out;
    };
    for ent in rd.flatten() {
        let p = ent.path();
        if p.is_dir() {
            out.extend(walkdir_files(&p));
        } else {
            out.push(p);
        }
    }
    out
}

#[test]
fn proof_all_three_engines_first_start_retry_restart_and_two_projects() {
    let tmp = tempfile::tempdir().unwrap();
    let access_root = tmp.path().join("access-tmpfs");
    let state_root = tmp.path().join("state");
    let worktree_a = tmp.path().join("wt-a");
    let worktree_b = tmp.path().join("wt-b");
    let base_home = tmp.path().join("base-home");
    let plugins_dir = tmp.path().join("plugins");
    let bins = tmp.path().join("bins");
    fs::create_dir_all(&worktree_a).unwrap();
    fs::create_dir_all(&worktree_b).unwrap();
    fs::create_dir_all(&bins).unwrap();
    fs::create_dir_all(base_home.join(".gemini/config")).unwrap();
    fs::create_dir_all(base_home.join(".gemini/antigravity-cli/conversations")).unwrap();
    fs::create_dir_all(base_home.join(".claude")).unwrap();
    fs::write(base_home.join(".gemini/oauth_creds.json"), r#"{"ok":true}"#).unwrap();
    fs::write(
        base_home.join(".gemini/antigravity-cli/conversations/conv-1.db"),
        "conv-data",
    )
    .unwrap();
    fs::write(
        base_home.join(".gemini/config/mcp_config.json"),
        r#"{"mcpServers":{"a2a":{"command":"kubeadp-agent","args":["mcp-a2a"]}}}"#,
    )
    .unwrap();
    fs::write(base_home.join(".gemini/GEMINI.md"), "Agent GEMINI base").unwrap();
    fs::write(
        base_home.join(".claude/credentials.json"),
        r#"{"tok":"ok"}"#,
    )
    .unwrap();
    make_fake_npm_mcp(&plugins_dir, "demo-mcp");

    let prev_access = std::env::var("KUBEADP_ACCESS_ROOT").ok();
    let prev_plugins = std::env::var("KUBEADP_PLUGINS_DIR").ok();
    std::env::set_var("KUBEADP_ACCESS_ROOT", &access_root);
    std::env::set_var("KUBEADP_PLUGINS_DIR", &plugins_dir);

    let fake_oc = write_fake_engine(
        &bins,
        "fake-opencode",
        r#"#!/bin/sh
echo "OC_CONFIG=$OPENCODE_CONFIG"
echo "OC_CONTENT=$OPENCODE_CONFIG_CONTENT"
echo "ENV_A=$PROJ_A_FLAG"
echo "ENV_B=$PROJ_B_FLAG"
"#,
    );
    let fake_claude = write_fake_engine(
        &bins,
        "fake-claude",
        r#"#!/bin/sh
echo "CLAUDE_DIR=$CLAUDE_CONFIG_DIR"
echo "ARGV=$*"
while [ $# -gt 0 ]; do
  case "$1" in
    --append-system-prompt-file) echo "INSTR=$(cat "$2")"; shift 2 ;;
    --mcp-config) echo "MCP=$(cat "$2")"; shift 2 ;;
    *) shift ;;
  esac
done
[ -f "$CLAUDE_CONFIG_DIR/credentials.json" ] && echo "SIGNIN=ok"
"#,
    );
    let fake_agy = write_fake_engine(
        &bins,
        "fake-agy",
        r#"#!/bin/sh
echo "GEMINI_MD=$(cat "$HOME/.gemini/GEMINI.md")"
echo "MCP=$(cat "$HOME/.gemini/config/mcp_config.json")"
[ -f "$HOME/.gemini/oauth_creds.json" ] && echo "SIGNIN=ok"
[ -f "$HOME/.gemini/antigravity-cli/conversations/conv-1.db" ] && echo "CONV=ok"
echo "writable" > "$HOME/.agy-write-test" && echo "HOME_RW=ok"
"#,
    );

    let secret_a = "SECRET_PROJ_A_XYZ_999";
    let secret_b = "SECRET_PROJ_B_XYZ_888";

    for phase in ["first_start", "retry", "restart"] {
        install_job_creds(
            &state_root,
            "job-a",
            &build_payload("A", secret_a, "demo-mcp"),
        )
        .unwrap();
        install_job_creds(
            &state_root,
            "job-b",
            &build_payload("B", secret_b, "demo-mcp"),
        )
        .unwrap();

        let creds_a = job_creds_dir("job-a").unwrap();
        let creds_b = job_creds_dir("job-b").unwrap();
        let env_a = load_job_env("job-a");
        let env_b = load_job_env("job-b");
        let settings_a = load_job_settings("job-a").expect("settings a");
        let settings_b = load_job_settings("job-b").expect("settings b");

        // 1. OpenCode: OPENCODE_CONFIG untouched, OPENCODE_CONFIG_CONTENT merged.
        let base_oc_content = r#"{"provider":{"demo":{"enabled":true}}}"#;
        let ma_oc = materialize_run_settings(
            "opencode",
            &creds_a,
            &base_home,
            &settings_a,
            &env_a,
            Some(base_oc_content),
        )
        .unwrap();
        let mb_oc = materialize_run_settings(
            "opencode",
            &creds_b,
            &base_home,
            &settings_b,
            &env_b,
            Some(base_oc_content),
        )
        .unwrap();
        let mut cmd_a = Command::new(&fake_oc);
        cmd_a
            .env("OPENCODE_CONFIG", "/tools/opencode.json")
            .env("PROJ_A_FLAG", "yes-a");
        for (k, v) in &ma_oc.env {
            cmd_a.env(k, v);
        }
        let out_a = String::from_utf8(cmd_a.output().unwrap().stdout).unwrap();
        assert!(
            out_a.contains("OC_CONFIG=/tools/opencode.json"),
            "{phase}: {out_a}"
        );
        assert!(out_a.contains("\"provider\""), "{phase}: {out_a}");
        assert!(
            out_a.contains("srv-A") && !out_a.contains("srv-B"),
            "{phase}: {out_a}"
        );
        assert!(
            out_a.contains(secret_a) && !out_a.contains(secret_b),
            "{phase}: {out_a}"
        );

        let mut cmd_b = Command::new(&fake_oc);
        cmd_b
            .env("OPENCODE_CONFIG", "/tools/opencode.json")
            .env("PROJ_B_FLAG", "yes-b");
        for (k, v) in &mb_oc.env {
            cmd_b.env(k, v);
        }
        let out_b = String::from_utf8(cmd_b.output().unwrap().stdout).unwrap();
        assert!(
            out_b.contains("srv-B") && !out_b.contains("srv-A"),
            "{phase}: {out_b}"
        );

        // 2. Claude Code: CLAUDE_CONFIG_DIR preserved, flags merged, no inline prompt text.
        let ma_cl = materialize_run_settings(
            "claude-code",
            &creds_a,
            &base_home,
            &settings_a,
            &env_a,
            None,
        )
        .unwrap();
        let mut argv = vec!["--append-system-prompt".into(), "Agent prompt".into()];
        merge_claude_cli_args(&mut argv, &ma_cl.args);
        let out_cl = String::from_utf8(
            Command::new(&fake_claude)
                .env("CLAUDE_CONFIG_DIR", base_home.join(".claude"))
                .args(&argv)
                .output()
                .unwrap()
                .stdout,
        )
        .unwrap();
        assert!(out_cl.contains("SIGNIN=ok"), "{phase}: {out_cl}");
        assert!(
            out_cl.contains("Agent prompt") && out_cl.contains("Rules for project A"),
            "{phase}: {out_cl}"
        );
        assert!(
            out_cl.contains("srv-A") && !out_cl.contains("srv-B"),
            "{phase}: {out_cl}"
        );
        assert!(
            !argv.iter().any(|a| a == "--append-system-prompt"),
            "{phase}: {argv:?}"
        );

        // 3. Antigravity: HOME writable, sign-in + conv + a2a preserved, run merged.
        let ma_ag = materialize_run_settings(
            "antigravity",
            &creds_a,
            &base_home,
            &settings_a,
            &env_a,
            None,
        )
        .unwrap();
        let mut cmd_ag = Command::new(&fake_agy);
        for (k, v) in &ma_ag.env {
            cmd_ag.env(k, v);
        }
        let out_ag = String::from_utf8(cmd_ag.output().unwrap().stdout).unwrap();
        assert!(out_ag.contains("SIGNIN=ok"), "{phase}: {out_ag}");
        assert!(out_ag.contains("CONV=ok"), "{phase}: {out_ag}");
        assert!(out_ag.contains("HOME_RW=ok"), "{phase}: {out_ag}");
        assert!(out_ag.contains("\"a2a\""), "{phase}: {out_ag}");
        assert!(
            out_ag.contains("srv-A") && !out_ag.contains("srv-B"),
            "{phase}: {out_ag}"
        );
        assert!(
            out_ag.contains("Agent GEMINI base") && out_ag.contains("Rules for project A"),
            "{phase}: {out_ag}"
        );
    }

    // Cleanup and verify zero secret leakage into persistent state or worktrees.
    remove_job_creds_and_marks(&state_root, "job-a");
    remove_job_creds_and_marks(&state_root, "job-b");
    assert_no_secret_in_tree(&state_root, secret_a);
    assert_no_secret_in_tree(&state_root, secret_b);
    assert_no_secret_in_tree(&worktree_a, secret_a);
    assert_no_secret_in_tree(&worktree_b, secret_b);

    match prev_access {
        Some(v) => std::env::set_var("KUBEADP_ACCESS_ROOT", v),
        None => std::env::remove_var("KUBEADP_ACCESS_ROOT"),
    }
    match prev_plugins {
        Some(v) => std::env::set_var("KUBEADP_PLUGINS_DIR", v),
        None => std::env::remove_var("KUBEADP_PLUGINS_DIR"),
    }
}
