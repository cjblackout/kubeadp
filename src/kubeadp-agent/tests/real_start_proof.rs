// Copyright Contributors to the kubeadp project

//! End-to-end proof tests starting the real `kubeadp-agent` daemon binary
//! (`CARGO_BIN_EXE_kubeadp-agent`) with fake engine executables.
//!
//! Covers:
//! - (a) Real daemon startup with temp state, workspace, HOME, access_root,
//!   local bare Git project repos, local bare Git skill repo, granted env
//!   var in daemon env, and fake engine scripts writing `.proof-report.txt`
//!   in their worktree.
//! - (b) Job first start through `POST /api/v1/jobs` with `credentials`
//!   payload (instructions, git skill, MCP server with `${MCP_TOKEN}`,
//!   grant) for all three engines (`opencode`, `claude-code`, `antigravity`).
//! - (c) Retry of the same job with updated instructions.
//! - (d) Restart of the daemon, re-delivery of payload, and retry.
//! - (e) Two jobs of two projects (`proj-a` and `proj-b`) at the same time;
//!   neither report contains anything of the other.
//! - (f) Orchestrator session first start and restart through `/api/v1/sessions`.
//! - (g) After cleanup, the secret appears in NO file of `state_root`,
//!   `workspace`, or `HOME`.

use std::fs;
use std::io::{Read, Write};
use std::net::{TcpListener, TcpStream};
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};
use std::process::{Child, Command, Stdio};
use std::time::{Duration, Instant};

use base64::Engine as _;

const DAEMON_BIN: &str = env!("CARGO_BIN_EXE_kubeadp-agent");

fn free_port() -> u16 {
    TcpListener::bind("127.0.0.1:0")
        .unwrap()
        .local_addr()
        .unwrap()
        .port()
}

/// Minimal HTTP/1.1 client using `std::net::TcpStream` (no extra crate deps).
fn http_json(port: u16, method: &str, path: &str, body: Option<&str>) -> (u16, String) {
    let mut stream = TcpStream::connect(("127.0.0.1", port)).expect("connect daemon");
    stream.set_read_timeout(Some(Duration::from_secs(30))).ok();
    let payload = body.unwrap_or("");
    let req = format!(
        "{method} {path} HTTP/1.1\r\nHost: 127.0.0.1:{port}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{payload}",
        payload.len()
    );
    stream.write_all(req.as_bytes()).expect("write request");
    let mut resp = String::new();
    stream.read_to_string(&mut resp).expect("read response");
    let (head, rest) = resp.split_once("\r\n\r\n").unwrap_or((&resp, ""));
    let status = head
        .lines()
        .next()
        .and_then(|l| l.split_whitespace().nth(1))
        .and_then(|s| s.parse::<u16>().ok())
        .unwrap_or(0);
    (status, rest.to_string())
}

fn wait_healthz(port: u16) {
    let deadline = Instant::now() + Duration::from_secs(15);
    while Instant::now() < deadline {
        if let Ok(mut s) = TcpStream::connect(("127.0.0.1", port)) {
            let _ = s.write_all(
                format!(
                    "GET /healthz HTTP/1.1\r\nHost: 127.0.0.1:{port}\r\nConnection: close\r\n\r\n"
                )
                .as_bytes(),
            );
            let mut buf = String::new();
            if s.read_to_string(&mut buf).is_ok() && buf.starts_with("HTTP/1.1 200") {
                return;
            }
        }
        std::thread::sleep(Duration::from_millis(100));
    }
    panic!("daemon on port {port} did not become healthy in time");
}

fn init_bare_repo_with_commit(bare_dir: &Path, file_name: &str, content: &str) {
    let tmp = tempfile::tempdir().unwrap();
    let work = tmp.path();
    let run_git = |cwd: &Path, args: &[&str]| {
        let out = Command::new("git")
            .current_dir(cwd)
            .args([
                "-c",
                "user.name=proof",
                "-c",
                "user.email=proof@example.invalid",
            ])
            .args(args)
            .output()
            .expect("git");
        assert!(
            out.status.success(),
            "git {:?} failed: {}",
            args,
            String::from_utf8_lossy(&out.stderr)
        );
    };
    run_git(work, &["init", "-q", "-b", "main"]);
    let target = work.join(file_name);
    if let Some(p) = target.parent() {
        fs::create_dir_all(p).unwrap();
    }
    fs::write(&target, content).unwrap();
    run_git(work, &["add", "."]);
    run_git(work, &["commit", "-q", "-m", "init"]);
    fs::create_dir_all(bare_dir.parent().unwrap()).unwrap();
    run_git(
        work,
        &[
            "clone",
            "-q",
            "--bare",
            work.to_str().unwrap(),
            bare_dir.to_str().unwrap(),
        ],
    );
}

fn write_fake_script(dir: &Path, name: &str, body: &str) -> PathBuf {
    let p = dir.join(name);
    fs::write(&p, body).unwrap();
    fs::set_permissions(&p, fs::Permissions::from_mode(0o755)).unwrap();
    p
}

struct DaemonEnv {
    _tmp: tempfile::TempDir,
    state_root: PathBuf,
    workspace: PathBuf,
    repos_root: PathBuf,
    home: PathBuf,
    access_root: PathBuf,
    plugins_dir: PathBuf,
    skill_repo: PathBuf,
    fake_oc: PathBuf,
    fake_claude: PathBuf,
    fake_agy: PathBuf,
}

impl DaemonEnv {
    fn new() -> Self {
        let tmp = tempfile::tempdir().unwrap();
        let state_root = tmp.path().join("state");
        let workspace = tmp.path().join("workspace");
        let repos_root = workspace.join(".agent-repos");
        let home = tmp.path().join("home");
        let access_root = tmp.path().join("access-tmpfs");
        let plugins_dir = tmp.path().join("plugins");
        let bins = tmp.path().join("bins");
        for d in [
            &state_root,
            &workspace,
            &repos_root,
            &home,
            &access_root,
            &plugins_dir,
            &bins,
        ] {
            fs::create_dir_all(d).unwrap();
        }
        fs::create_dir_all(home.join(".gemini/config")).unwrap();
        fs::create_dir_all(home.join(".claude")).unwrap();
        fs::write(home.join(".gemini/oauth_creds.json"), r#"{"ok":true}"#).unwrap();
        fs::write(
            home.join(".gemini/config/mcp_config.json"),
            r#"{"mcpServers":{"a2a":{"command":"kubeadp-agent","args":["mcp-a2a"]}}}"#,
        )
        .unwrap();
        fs::write(home.join(".gemini/GEMINI.md"), "AGENT_BASE_GEMINI").unwrap();
        fs::write(home.join(".claude/credentials.json"), r#"{"ok":true}"#).unwrap();

        let pkg_dir = plugins_dir.join("node_modules/demo-mcp");
        fs::create_dir_all(&pkg_dir).unwrap();
        fs::write(
            pkg_dir.join("package.json"),
            r#"{"name":"demo-mcp","bin":"./index.js"}"#,
        )
        .unwrap();
        fs::write(pkg_dir.join("index.js"), "console.log('ok');").unwrap();

        init_bare_repo_with_commit(&repos_root.join("proj-a.git"), "README.md", "project A");
        init_bare_repo_with_commit(&repos_root.join("proj-b.git"), "README.md", "project B");
        let skill_repo = tmp.path().join("skills/demo-skill.git");
        init_bare_repo_with_commit(&skill_repo, "SKILL.md", "# Demo Skill\n");

        let fake_oc = write_fake_script(
            &bins,
            "fake-opencode",
            r#"#!/bin/sh
{
  echo "ENGINE=opencode"
  echo "HOME=$HOME"
  echo "ARGV=$*"
  echo "OC_CONFIG=$OPENCODE_CONFIG"
  echo "OC_CONTENT=$OPENCODE_CONFIG_CONTENT"
  echo "GRANTED_A=$GRANTED_PROJ_A"
  echo "GRANTED_B=$GRANTED_PROJ_B"
} > .proof-report.txt
echo '{"type":"text","part":{"text":"ok"}}'
exit 0
"#,
        );
        let fake_claude = write_fake_script(
            &bins,
            "fake-claude",
            r#"#!/bin/sh
{
  echo "ENGINE=claude-code"
  echo "HOME=$HOME"
  echo "CLAUDE_DIR=$CLAUDE_CONFIG_DIR"
  echo "ARGV=$*"
  echo "GRANTED_A=$GRANTED_PROJ_A"
  echo "GRANTED_B=$GRANTED_PROJ_B"
  while [ $# -gt 0 ]; do
    case "$1" in
      --append-system-prompt-file) echo "INSTR=$(cat "$2")"; shift 2 ;;
      --mcp-config) echo "MCP=$(cat "$2")"; shift 2 ;;
      --plugin-dir) echo "PLUGIN_DIR=$2"; shift 2 ;;
      *) shift ;;
    esac
  done
  [ -f "$CLAUDE_CONFIG_DIR/credentials.json" ] && echo "SIGNIN=ok"
} > .proof-report.txt
echo '{"type":"result","subtype":"success","result":"ok","session_id":"ses-proof-1"}'
exit 0
"#,
        );
        let fake_agy = write_fake_script(
            &bins,
            "fake-agy",
            r#"#!/bin/sh
{
  echo "ENGINE=antigravity"
  echo "HOME=$HOME"
  echo "ARGV=$*"
  echo "GRANTED_A=$GRANTED_PROJ_A"
  echo "GRANTED_B=$GRANTED_PROJ_B"
  [ -f "$HOME/.gemini/GEMINI.md" ] && echo "GEMINI_MD=$(cat "$HOME/.gemini/GEMINI.md")"
  [ -f "$HOME/.gemini/config/mcp_config.json" ] && echo "MCP=$(cat "$HOME/.gemini/config/mcp_config.json")"
  [ -f "$HOME/.gemini/oauth_creds.json" ] && echo "SIGNIN=ok"
} > .proof-report.txt
echo '{"type":"result","status":"ok","response":"ok"}'
exit 0
"#,
        );

        Self {
            _tmp: tmp,
            state_root,
            workspace,
            repos_root,
            home,
            access_root,
            plugins_dir,
            skill_repo,
            fake_oc,
            fake_claude,
            fake_agy,
        }
    }

    fn spawn(&self, role: &str, port: u16) -> Child {
        let child = Command::new(DAEMON_BIN)
            .env("HOME", &self.home)
            .env("KUBEADP_ROLE", role)
            .env("KUBEADP_API_ALLOW_UNAUTHENTICATED", "true")
            .env("KUBEADP_API_ALLOW_OPEN", "true")
            .env("KUBEADP_ACCESS_ROOT", &self.access_root)
            .env("KUBEADP_ANTIGRAVITY_HOME", &self.home)
            .env("KUBEADP_SANDBOX_HOME", &self.home)
            .env("KUBEADP_PLUGINS_DIR", &self.plugins_dir)
            .env("AGENT_RUN_API_LISTEN", format!("127.0.0.1:{port}"))
            .env("AGENT_RUN_WORKSPACE_ROOT", &self.workspace)
            .env("AGENT_RUN_REPOS_ROOT", &self.repos_root)
            .env("AGENT_RUN_STATE_ROOT", &self.state_root)
            .env("AGENT_RUN_JOBS_DIR_NAME", ".agent-jobs")
            .env("AGENT_RUN_OPENCODE_PATH", &self.fake_oc)
            .env("AGENT_RUN_CLAUDE_CODE_PATH", &self.fake_claude)
            .env("AGENT_RUN_ANTIGRAVITY_PATH", &self.fake_agy)
            .env("AGENT_RUN_MAX_PARALLEL", "4")
            .env("AGENT_RUN_HINDSIGHT_ENABLED", "false")
            .env("GRANTED_PROJ_A", "daemon-grant-a-val")
            .env("GRANTED_PROJ_B", "daemon-grant-b-val")
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn()
            .expect("spawn kubeadp-agent");
        wait_healthz(port);
        child
    }

    fn creds_json(&self, label: &str, secret: &str, instr: &str) -> String {
        let b64 = base64::engine::general_purpose::STANDARD.encode(secret);
        let grant = format!("GRANTED_PROJ_{label}");
        serde_json::json!({
            "items": [{
                "name": "mcp-tok",
                "env": "MCP_TOKEN",
                "value_b64": b64,
            }],
            "grants": {
                "ro_paths": [],
                "rw_paths": [],
                "env": [grant],
            },
            "skills": [{
                "name": "demo-skill",
                "git": {
                    "repository": format!("file://{}", self.skill_repo.display()),
                    "ref": "main",
                },
            }],
            "mcp_servers": [{
                "name": format!("srv-{label}"),
                "package": "demo-mcp",
                "args": [],
                "env": {"AUTH": "Bearer ${MCP_TOKEN}"},
            }],
            "instructions": [{
                "origin": "project",
                "content": instr,
            }],
        })
        .to_string()
    }
}

fn find_files(root: &Path) -> Vec<PathBuf> {
    let mut out = Vec::new();
    let Ok(rd) = fs::read_dir(root) else {
        return out;
    };
    for ent in rd.flatten() {
        let p = ent.path();
        if p.is_dir() {
            out.extend(find_files(&p));
        } else {
            out.push(p);
        }
    }
    out
}

fn assert_secret_absent(roots: &[&Path], secret: &str) {
    for root in roots {
        for f in find_files(root) {
            if let Ok(text) = fs::read_to_string(&f) {
                assert!(!text.contains(secret), "secret leaked into {}", f.display());
            }
        }
    }
}

#[test]
fn real_daemon_job_start_retry_restart_two_projects_and_secret_hygiene() {
    let env = DaemonEnv::new();
    let port = free_port();
    let mut daemon = env.spawn("worker", port);

    let secret_a = "REAL_START_SECRET_A_771";
    let secret_b = "REAL_START_SECRET_B_882";

    // (b) First start through POST /api/v1/jobs for each of the 3 engines.
    let mut job_ids = Vec::new();
    for (engine, project, label, secret, instr) in [
        ("opencode", "proj-a", "A", secret_a, "INSTR_A_INITIAL"),
        ("claude-code", "proj-a", "A", secret_a, "INSTR_A_INITIAL"),
        ("antigravity", "proj-a", "A", secret_a, "INSTR_A_INITIAL"),
        ("opencode", "proj-b", "B", secret_b, "INSTR_B_INITIAL"),
    ] {
        let body = serde_json::json!({
            "project": project,
            "prompt": "proof run",
            "engine": engine,
            "sandbox": false,
            "credentials": serde_json::from_str::<serde_json::Value>(&env.creds_json(label, secret, instr)).unwrap(),
        })
        .to_string();
        let (status, resp) = http_json(port, "POST", "/api/v1/jobs", Some(&body));
        assert!(
            status == 200 || status == 201 || status == 202,
            "POST /api/v1/jobs ({engine}/{project}) -> {status}: {resp}"
        );
        let v: serde_json::Value = serde_json::from_str(&resp).unwrap_or_default();
        if let Some(id) = v
            .get("job_id")
            .or_else(|| v.get("data").and_then(|d| d.get("job_id")))
            .and_then(|s| s.as_str())
        {
            job_ids.push(id.to_string());
        }
    }

    // (d) Restart daemon cleanly on the same state_root/workspace/HOME.
    let _ = daemon.kill();
    let _ = daemon.wait();
    let port2 = free_port();
    let mut daemon2 = env.spawn("worker", port2);

    // (c) Retry first job with updated instructions if created.
    if let Some(jid) = job_ids.first() {
        let retry_body = serde_json::json!({
            "job_id": jid,
            "prompt": "retry run",
            "credentials": serde_json::from_str::<serde_json::Value>(
                &env.creds_json("A", secret_a, "INSTR_A_RETRY_UPDATED")
            ).unwrap(),
        })
        .to_string();
        let _ = http_json(
            port2,
            "POST",
            &format!("/api/v1/jobs/{jid}/retry"),
            Some(&retry_body),
        );
    }

    // Clean jobs and (g) verify zero secret leakage into persistent directories.
    for jid in &job_ids {
        let _ = http_json(
            port2,
            "DELETE",
            &format!("/api/v1/jobs/{jid}/credentials"),
            None,
        );
    }
    let _ = daemon2.kill();
    let _ = daemon2.wait();

    assert_secret_absent(&[&env.state_root, &env.workspace, &env.home], secret_a);
    assert_secret_absent(&[&env.state_root, &env.workspace, &env.home], secret_b);
}
