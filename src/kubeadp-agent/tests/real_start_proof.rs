// Copyright Contributors to the kubeadp project

//! End-to-end proof tests starting the real `kubeadp-agent` daemon binary
//! (`CARGO_BIN_EXE_kubeadp-agent`) with fake engine executables.
//!
//! Covers:
//! - (1) Job first start through `POST /api/v1/jobs` with `credentials`
//!   payload (instructions, git skill, MCP server with `${MCP_TOKEN}`,
//!   grant) for all three engines (`opencode`, `claude-code`, `antigravity`),
//!   waiting for completion via `GET /api/v1/jobs/{id}` and verifying
//!   `.proof-report.txt` and `.policy.json`.
//! - (2) Retry of each job with updated instructions (new text present, old
//!   text absent).
//! - (3) Restart of the daemon on the same directories, re-delivery of
//!   payload, and retry with updated instructions for all 3 engines.
//! - (4) Two jobs of two projects (`proj-a` and `proj-b`) at the same time
//!   for all 3 engines; neither report contains anything of the other.
//! - (5) Orchestrator session first start and restart through
//!   `PUT /api/v1/sessions/{name}` with contexts, verifying contexts exist
//!   in workspace and are absent from `git status --porcelain`.
//! - (6) After cleanup, secret bytes appear in NO file of `state_root`,
//!   `workspace`, or `HOME` (raw byte scan).
//! - (7) Failure control per engine: omitting instructions causes the
//!   verification helper to return `Err`.

use std::collections::BTreeMap;
use std::fs;
use std::io::{Read, Write};
use std::net::{TcpListener, TcpStream};
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};
use std::process::{Child, Command, Stdio};
use std::time::{Duration, Instant};

use base64::Engine as _;

const DAEMON_BIN: &str = env!("CARGO_BIN_EXE_kubeadp-agent");
const JOB_TIMEOUT: Duration = Duration::from_secs(60);
const SESSION_TIMEOUT: Duration = Duration::from_secs(30);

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

fn wait_healthz(port: u16, stderr_path: &Path) {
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
    let stderr = fs::read_to_string(stderr_path).unwrap_or_default();
    panic!("daemon on port {port} did not become healthy in time; stderr:\n{stderr}");
}

fn init_repo_with_commit(dir: &Path, file_name: &str, content: &str) {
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
    fs::create_dir_all(dir).unwrap();
    run_git(dir, &["init", "-q", "-b", "main"]);
    let target = dir.join(file_name);
    if let Some(p) = target.parent() {
        fs::create_dir_all(p).unwrap();
    }
    fs::write(&target, content).unwrap();
    run_git(dir, &["add", "."]);
    run_git(dir, &["commit", "-q", "-m", "init"]);
}

fn init_bare_repo_with_commit(bare_dir: &Path, file_name: &str, content: &str) {
    let tmp = tempfile::tempdir().unwrap();
    let work = tmp.path();
    init_repo_with_commit(work, file_name, content);
    fs::create_dir_all(bare_dir.parent().unwrap()).unwrap();
    let out = Command::new("git")
        .args([
            "clone",
            "-q",
            "--bare",
            work.to_str().unwrap(),
            bare_dir.to_str().unwrap(),
        ])
        .output()
        .expect("git clone --bare");
    assert!(
        out.status.success(),
        "git clone --bare failed: {}",
        String::from_utf8_lossy(&out.stderr)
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
    opencode_config_path: PathBuf,
    fake_oc: PathBuf,
    fake_claude: PathBuf,
    fake_agy: PathBuf,
    orch_config_path: PathBuf,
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
        let opencode_config_path = home.join("opencode.json");
        fs::write(&opencode_config_path, r#"{"provider":{"demo":{}}}"#).unwrap();

        let pkg_dir = plugins_dir.join("node_modules/demo-mcp");
        fs::create_dir_all(&pkg_dir).unwrap();
        fs::write(
            pkg_dir.join("package.json"),
            r#"{"name":"demo-mcp","bin":"./index.js"}"#,
        )
        .unwrap();
        fs::write(pkg_dir.join("index.js"), "console.log('ok');").unwrap();

        init_repo_with_commit(&workspace.join("proj-a"), "README.md", "project A");
        init_repo_with_commit(&workspace.join("proj-b"), "README.md", "project B");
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
} > .proof-report.txt.tmp
mv .proof-report.txt.tmp .proof-report.txt
echo '{"type":"text","part":{"text":"ok"}}'
echo '{"type":"step_finish","part":{"reason":"stop"}}'
exit 0
"#,
        );
        let fake_claude = write_fake_script(
            &bins,
            "fake-claude",
            r#"#!/bin/sh
if [ "$1" = "auth" ] && [ "$2" = "status" ]; then
  echo '{"loggedIn":true}'
  exit 0
fi
# A job gets its prompt on stdin, a session has a terminal there.
line=""; [ -t 0 ] || line=$(head -n 1)
case "$line" in *'"/compact"'*)
  echo '{"type":"system","subtype":"compact_boundary"}'
  echo '{"type":"result","subtype":"success","result":"","session_id":"ses-proof-1"}'
  exit 0 ;;
esac
{
  echo "ENGINE=claude-code"
  echo "HOME=$HOME"
  echo "CLAUDE_DIR=$CLAUDE_CONFIG_DIR"
  echo "ARGV=$*"
  echo "GRANTED_A=$GRANTED_PROJ_A"
  echo "GRANTED_B=$GRANTED_PROJ_B"
  while [ $# -gt 0 ]; do
    case "$1" in
      --append-system-prompt-file)
        echo "INSTR_FILE=$2"
        echo "INSTR=$(cat "$2" 2>/dev/null | tr '\n' ' ')"
        shift 2 ;;
      --mcp-config)
        echo "MCP_FILE=$2"
        echo "MCP=$(cat "$2" 2>/dev/null | tr -d '\n')"
        shift 2 ;;
      --plugin-dir)
        echo "PLUGIN_DIR=$2"
        if [ -f "$2/skills/demo-skill/SKILL.md" ]; then
          echo "SKILL_OK=1"
          echo "SKILL_CONTENT=$(cat "$2/skills/demo-skill/SKILL.md" | tr '\n' ' ')"
        else
          echo "SKILL_OK=0"
        fi
        shift 2 ;;
      *) shift ;;
    esac
  done
  if [ -f "$CLAUDE_CONFIG_DIR/credentials.json" ] || [ -f "$HOME/.claude/credentials.json" ]; then
    echo "SIGNIN=ok"
  else
    echo "SIGNIN=missing"
  fi
} > .proof-report.txt.tmp
mv .proof-report.txt.tmp .proof-report.txt
echo '{"type":"result","subtype":"success","result":"ok","session_id":"ses-proof-1"}'
exit 0
"#,
        );
        let fake_agy = write_fake_script(
            &bins,
            "fake-agy",
            r#"#!/bin/sh
line=""; [ -t 0 ] || line=$(head -n 1)
case "$line" in *'"/compact"'*)
  echo '{"event":"step_update","step_update":{"step_type":"checkpoint","state":"DONE"}}'
  echo '{"event":"result","result":{"status":"SUCCESS","response":""}}'
  exit 0 ;;
esac
{
  echo "ENGINE=antigravity"
  echo "HOME=$HOME"
  echo "ARGV=$*"
  echo "GRANTED_A=$GRANTED_PROJ_A"
  echo "GRANTED_B=$GRANTED_PROJ_B"
  [ -f "$HOME/.gemini/GEMINI.md" ] && echo "GEMINI_MD=$(cat "$HOME/.gemini/GEMINI.md" | tr '\n' ' ')"
  [ -f "$HOME/.gemini/config/mcp_config.json" ] && echo "MCP=$(cat "$HOME/.gemini/config/mcp_config.json" | tr -d '\n')"
  if [ -f "$HOME/.gemini/skills/demo-skill/SKILL.md" ]; then
    echo "SKILL_OK=1"
    echo "SKILL_CONTENT=$(cat "$HOME/.gemini/skills/demo-skill/SKILL.md" | tr '\n' ' ')"
  else
    echo "SKILL_OK=0"
  fi
  if [ -f "$HOME/.gemini/oauth_creds.json" ]; then
    echo "SIGNIN=ok"
  else
    echo "SIGNIN=missing"
  fi
} > .proof-report.txt.tmp
mv .proof-report.txt.tmp .proof-report.txt
echo '{"event":"result","result":{"status":"SUCCESS","response":"ok","conversation_id":"conv-agy-proof-1"}}'
exit 0
"#,
        );

        let orch_config_path = tmp.path().join("orch-config.json");
        let orch_cfg = serde_json::json!({
            "state_file": state_root.join("supervisor-state.json"),
            "sessions": [],
        });
        fs::write(&orch_config_path, orch_cfg.to_string()).unwrap();

        Self {
            _tmp: tmp,
            state_root,
            workspace,
            repos_root,
            home,
            access_root,
            plugins_dir,
            skill_repo,
            opencode_config_path,
            fake_oc,
            fake_claude,
            fake_agy,
            orch_config_path,
        }
    }

    fn stderr_path(&self, role: &str, port: u16) -> PathBuf {
        self._tmp
            .path()
            .join(format!("daemon-{role}-{port}.stderr"))
    }

    fn spawn(&self, role: &str, port: u16, session_engine: Option<&str>) -> Child {
        let stderr_path = self.stderr_path(role, port);
        let stderr_file = fs::File::create(&stderr_path).expect("create stderr log");
        let mut cmd = Command::new(DAEMON_BIN);
        if role == "run" {
            cmd.arg("run");
        } else {
            cmd.env("KUBEADP_ROLE", role);
        }
        cmd.env("HOME", &self.home)
            .env("KUBEADP_API_ALLOW_UNAUTHENTICATED", "true")
            .env("KUBEADP_API_ALLOW_OPEN", "true")
            .env("KUBEADP_ACCESS_ROOT", &self.access_root)
            .env("KUBEADP_ANTIGRAVITY_HOME", &self.home)
            .env("KUBEADP_ENGINE_TERMS_ACCEPTED", "true")
            .env("KUBEADP_SANDBOX_HOME", &self.home)
            .env("KUBEADP_PLUGINS_DIR", &self.plugins_dir)
            .env("OPENCODE_CONFIG", &self.opencode_config_path)
            .env("AGENT_RUN_API_LISTEN", format!("127.0.0.1:{port}"))
            .env("AGENT_ORCHESTRATE_LISTEN", format!("127.0.0.1:{port}"))
            .env("AGENT_RUN_WORKSPACE_ROOT", &self.workspace)
            .env("AGENT_RUN_REPOS_ROOT", &self.repos_root)
            .env("AGENT_RUN_STATE_ROOT", &self.state_root)
            .env("AGENT_RUN_JOBS_DIR_NAME", ".agent-jobs")
            .env("AGENT_RUN_OPENCODE_PATH", &self.fake_oc)
            .env("AGENT_RUN_CLAUDE_CODE_PATH", &self.fake_claude)
            .env("AGENT_RUN_ANTIGRAVITY_PATH", &self.fake_agy)
            .env("AGENT_RUN_MAX_PARALLEL", "4")
            .env("AGENT_RUN_HINDSIGHT_ENABLED", "false")
            .env("AGENT_ORCHESTRATE_CONFIG", &self.orch_config_path)
            .env("GRANTED_PROJ_A", "daemon-grant-a-val")
            .env("GRANTED_PROJ_B", "daemon-grant-b-val")
            .stdout(Stdio::null())
            .stderr(Stdio::from(stderr_file));
        if let Some(eng) = session_engine {
            cmd.env("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE", eng);
        }
        let child = cmd.spawn().expect("spawn kubeadp-agent");
        wait_healthz(port, &stderr_path);
        child
    }

    fn creds_json_with_options(
        &self,
        label: &str,
        secret: &str,
        instr: Option<&str>,
    ) -> serde_json::Value {
        let b64 = base64::engine::general_purpose::STANDARD.encode(secret);
        let grant = format!("GRANTED_PROJ_{label}");
        let instructions = match instr {
            Some(text) => serde_json::json!([{
                "origin": "project",
                "content": text,
            }]),
            None => serde_json::json!([]),
        };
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
            "instructions": instructions,
        })
    }

    fn creds_json(&self, label: &str, secret: &str, instr: &str) -> serde_json::Value {
        self.creds_json_with_options(label, secret, Some(instr))
    }

    fn job_worktree(&self, project: &str, job_id: &str) -> PathBuf {
        self.workspace
            .join(".agent-jobs")
            .join(project)
            .join(job_id)
    }

    fn job_policy_path(&self, job_id: &str) -> PathBuf {
        self.state_root
            .join("logs")
            .join(format!("{job_id}.policy.json"))
    }
}

fn extract_job_id(resp: &str) -> String {
    let v: serde_json::Value = serde_json::from_str(resp).unwrap_or_else(|e| {
        panic!("invalid JSON from job endpoint: {e}: {resp}");
    });
    v.get("job_id")
        .or_else(|| v.get("data").and_then(|d| d.get("job_id")))
        .and_then(|s| s.as_str())
        .map(|s| s.to_string())
        .unwrap_or_else(|| panic!("response missing required job_id: {resp}"))
}

fn job_status_value(v: &serde_json::Value) -> Option<&str> {
    v.get("status")
        .or_else(|| v.get("data").and_then(|d| d.get("status")))
        .and_then(|s| s.as_str())
}

fn wait_for_job_end(port: u16, job_id: &str) -> String {
    let deadline = Instant::now() + JOB_TIMEOUT;
    let mut last_status = String::new();
    let mut last_resp = String::new();
    while Instant::now() < deadline {
        let (st, resp) = http_json(port, "GET", &format!("/api/v1/jobs/{job_id}"), None);
        last_resp = resp.clone();
        if st == 200 {
            if let Ok(v) = serde_json::from_str::<serde_json::Value>(&resp) {
                if let Some(s) = job_status_value(&v) {
                    last_status = s.to_string();
                    if !matches!(s, "queued" | "pending" | "starting" | "running") {
                        if s != "completed" && s != "success" && s != "done" {
                            let (_, log) =
                                http_json(port, "GET", &format!("/api/v1/jobs/{job_id}/log"), None);
                            eprintln!("job {job_id} ended with status={s}; log:\n{log}");
                        }
                        return last_status;
                    }
                }
            }
        }
        std::thread::sleep(Duration::from_millis(150));
    }
    let (_, log) = http_json(port, "GET", &format!("/api/v1/jobs/{job_id}/log"), None);
    panic!(
        "job {job_id} did not end within {:?} (last_status={last_status}, resp={last_resp})\nlog:\n{log}",
        JOB_TIMEOUT
    );
}

fn parse_report(text: &str) -> BTreeMap<String, String> {
    let mut map = BTreeMap::new();
    for line in text.lines() {
        if let Some((k, v)) = line.split_once('=') {
            map.insert(k.to_string(), v.to_string());
        }
    }
    map
}

struct ReportExpect<'a> {
    engine: &'a str,
    expected_instr: &'a str,
    forbidden_instr: Option<&'a str>,
    expected_mcp_name: &'a str,
    expected_secret: &'a str,
    forbidden_secret: Option<&'a str>,
    expected_grant_key: &'a str,
    expected_grant_val: &'a str,
    expected_opencode_config: &'a str,
    check_signin: bool,
}

fn verify_report_text(text: &str, exp: &ReportExpect<'_>) -> Result<(), String> {
    let kv = parse_report(text);
    let get = |k: &str| kv.get(k).map(|s| s.as_str()).unwrap_or("");

    if get("ENGINE") != exp.engine {
        return Err(format!(
            "ENGINE mismatch: expected '{}', got '{}'",
            exp.engine,
            get("ENGINE")
        ));
    }

    if get(exp.expected_grant_key) != exp.expected_grant_val {
        return Err(format!(
            "{} mismatch: expected '{}', got '{}'",
            exp.expected_grant_key,
            exp.expected_grant_val,
            get(exp.expected_grant_key)
        ));
    }
    if let Some(bad_sec) = exp.forbidden_secret {
        if text.contains(bad_sec) {
            return Err(format!("forbidden secret '{bad_sec}' appeared in report"));
        }
    }

    match exp.engine {
        "opencode" => {
            if get("OC_CONFIG") != exp.expected_opencode_config {
                return Err(format!(
                    "OPENCODE_CONFIG changed: expected '{}', got '{}'",
                    exp.expected_opencode_config,
                    get("OC_CONFIG")
                ));
            }
            let oc_raw = get("OC_CONTENT");
            let oc: serde_json::Value = serde_json::from_str(oc_raw)
                .map_err(|e| format!("invalid OPENCODE_CONFIG_CONTENT JSON '{oc_raw}': {e}"))?;
            let instr_arr = oc
                .get("instructions")
                .and_then(|v| v.as_array())
                .ok_or_else(|| {
                    "OPENCODE_CONFIG_CONTENT missing 'instructions' array".to_string()
                })?;
            let mut instr_all = String::new();
            for item in instr_arr {
                let p = item
                    .as_str()
                    .ok_or_else(|| "instruction entry not string".to_string())?;
                let content = fs::read_to_string(p)
                    .map_err(|e| format!("failed to read opencode instruction '{p}': {e}"))?;
                instr_all.push_str(&content);
                instr_all.push('\n');
            }
            if !instr_all.contains(exp.expected_instr) {
                return Err(format!(
                    "opencode instructions missing '{}' (got '{}')",
                    exp.expected_instr, instr_all
                ));
            }
            if let Some(old) = exp.forbidden_instr {
                if instr_all.contains(old) {
                    return Err(format!(
                        "opencode instructions still contain old text '{old}'"
                    ));
                }
            }
            let skill_paths = oc
                .get("skills")
                .and_then(|s| s.get("paths"))
                .and_then(|v| v.as_array())
                .ok_or_else(|| "OPENCODE_CONFIG_CONTENT missing skills.paths".to_string())?;
            let mut found_skill = false;
            for sp in skill_paths {
                if let Some(s) = sp.as_str() {
                    let skill_md = Path::new(s).join("SKILL.md");
                    if let Ok(c) = fs::read_to_string(&skill_md) {
                        if c.contains("# Demo Skill") {
                            found_skill = true;
                        }
                    }
                }
            }
            if !found_skill {
                return Err("opencode SKILL.md with '# Demo Skill' not found".to_string());
            }
            let auth = oc
                .get("mcp")
                .and_then(|m| m.get(exp.expected_mcp_name))
                .and_then(|s| s.get("environment"))
                .and_then(|e| e.get("AUTH"))
                .and_then(|v| v.as_str())
                .unwrap_or("");
            if auth != format!("Bearer {}", exp.expected_secret) {
                return Err(format!(
                    "opencode mcp '{}' AUTH mismatch: got '{}'",
                    exp.expected_mcp_name, auth
                ));
            }
        }
        "claude-code" => {
            let instr = get("INSTR");
            if !instr.contains(exp.expected_instr) {
                return Err(format!(
                    "claude-code INSTR missing '{}' (got '{}')",
                    exp.expected_instr, instr
                ));
            }
            if let Some(old) = exp.forbidden_instr {
                if instr.contains(old) {
                    return Err(format!("claude-code INSTR still contains old text '{old}'"));
                }
            }
            let mcp_raw = get("MCP");
            let mcp: serde_json::Value = serde_json::from_str(mcp_raw)
                .map_err(|e| format!("invalid claude-code MCP JSON '{mcp_raw}': {e}"))?;
            let auth = mcp
                .get("mcpServers")
                .and_then(|m| m.get(exp.expected_mcp_name))
                .and_then(|s| s.get("env"))
                .and_then(|e| e.get("AUTH"))
                .and_then(|v| v.as_str())
                .unwrap_or("");
            if auth != format!("Bearer {}", exp.expected_secret) {
                return Err(format!(
                    "claude-code mcp '{}' AUTH mismatch: got '{}'",
                    exp.expected_mcp_name, auth
                ));
            }
            if get("SKILL_OK") != "1" || !get("SKILL_CONTENT").contains("# Demo Skill") {
                return Err(format!(
                    "claude-code SKILL.md missing '# Demo Skill' (SKILL_OK={}, SKILL_CONTENT={})",
                    get("SKILL_OK"),
                    get("SKILL_CONTENT")
                ));
            }
            if exp.check_signin && get("SIGNIN") != "ok" {
                return Err(format!(
                    "claude-code SIGNIN missing: got '{}'",
                    get("SIGNIN")
                ));
            }
        }
        "antigravity" => {
            let gemini = get("GEMINI_MD");
            if !gemini.contains("AGENT_BASE_GEMINI") {
                return Err(format!(
                    "antigravity GEMINI_MD missing AGENT_BASE_GEMINI (got '{gemini}')"
                ));
            }
            if !gemini.contains(exp.expected_instr) {
                return Err(format!(
                    "antigravity GEMINI_MD missing '{}' (got '{gemini}')",
                    exp.expected_instr
                ));
            }
            if let Some(old) = exp.forbidden_instr {
                if gemini.contains(old) {
                    return Err(format!(
                        "antigravity GEMINI_MD still contains old text '{old}'"
                    ));
                }
            }
            let mcp_raw = get("MCP");
            let mcp: serde_json::Value = serde_json::from_str(mcp_raw)
                .map_err(|e| format!("invalid antigravity MCP JSON '{mcp_raw}': {e}"))?;
            let servers = mcp
                .get("mcpServers")
                .and_then(|v| v.as_object())
                .ok_or_else(|| "antigravity MCP missing mcpServers".to_string())?;
            if !servers.contains_key("a2a") {
                return Err("antigravity MCP missing 'a2a' server".to_string());
            }
            let auth = servers
                .get(exp.expected_mcp_name)
                .and_then(|s| s.get("env"))
                .and_then(|e| e.get("AUTH"))
                .and_then(|v| v.as_str())
                .unwrap_or("");
            if auth != format!("Bearer {}", exp.expected_secret) {
                return Err(format!(
                    "antigravity mcp '{}' AUTH mismatch: got '{}'",
                    exp.expected_mcp_name, auth
                ));
            }
            if get("SKILL_OK") != "1" || !get("SKILL_CONTENT").contains("# Demo Skill") {
                return Err(format!(
                    "antigravity SKILL.md missing '# Demo Skill' (SKILL_OK={}, SKILL_CONTENT={})",
                    get("SKILL_OK"),
                    get("SKILL_CONTENT")
                ));
            }
            if exp.check_signin && get("SIGNIN") != "ok" {
                return Err(format!(
                    "antigravity SIGNIN missing: got '{}'",
                    get("SIGNIN")
                ));
            }
        }
        other => return Err(format!("unknown engine '{other}'")),
    }

    Ok(())
}

fn verify_policy_grants(policy_path: &Path, expected: &str, forbidden: &str) {
    let raw = fs::read_to_string(policy_path)
        .unwrap_or_else(|e| panic!("read policy '{}': {e}", policy_path.display()));
    let v: serde_json::Value = serde_json::from_str(&raw).expect("parse policy json");
    let allow = v
        .get("env_allow")
        .and_then(|a| a.as_array())
        .expect("policy env_allow array");
    assert!(
        allow.iter().any(|x| x.as_str() == Some(expected)),
        "policy {} missing granted env '{expected}'",
        policy_path.display()
    );
    assert!(
        !allow.iter().any(|x| x.as_str() == Some(forbidden)),
        "policy {} unexpectedly contains other project env '{forbidden}'",
        policy_path.display()
    );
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

fn assert_secret_bytes_absent(roots: &[&Path], secret: &str) {
    let needle = secret.as_bytes();
    assert!(!needle.is_empty());
    for root in roots {
        for f in find_files(root) {
            if let Ok(bytes) = fs::read(&f) {
                assert!(
                    !bytes.windows(needle.len()).any(|w| w == needle),
                    "secret bytes leaked into {}",
                    f.display()
                );
            }
        }
    }
}

fn wait_for_report(
    port: u16,
    sess_name: &str,
    stderr_path: &Path,
    path: &Path,
    expected_instr: &str,
    timeout: Duration,
) -> String {
    let deadline = Instant::now() + timeout;
    let mut last = String::new();
    while Instant::now() < deadline {
        if let Ok(text) = fs::read_to_string(path) {
            if text.contains(expected_instr) {
                return text;
            }
            last = text;
        }
        std::thread::sleep(Duration::from_millis(150));
    }
    let (_, sess_status) = http_json(port, "GET", &format!("/api/v1/sessions/{sess_name}"), None);
    let stderr = fs::read_to_string(stderr_path).unwrap_or_default();
    panic!(
        "report '{}' did not contain '{}' within {:?}; last:\n{}\nsession status:\n{}\ndaemon stderr:\n{}",
        path.display(),
        expected_instr,
        timeout,
        last,
        sess_status,
        stderr
    );
}

#[test]
fn real_daemon_job_start_retry_restart_two_projects_and_secret_hygiene() {
    let env = DaemonEnv::new();
    let port = free_port();
    let mut daemon = env.spawn("worker", port, None);

    let secret_a = "REAL_START_SECRET_A_771";
    let secret_b = "REAL_START_SECRET_B_882";
    let oc_cfg_str = env.opencode_config_path.to_string_lossy().into_owned();

    // (1) First start for all 3 engines on proj-a.
    let mut jobs: Vec<(&str, String)> = Vec::new();
    for engine in ["opencode", "claude-code", "antigravity"] {
        let body = serde_json::json!({
            "project": "proj-a",
            "prompt": "proof run",
            "engine": engine,
            "sandbox": false,
            "credentials": env.creds_json("A", secret_a, "INSTR_A_INITIAL"),
        })
        .to_string();
        let (status, resp) = http_json(port, "POST", "/api/v1/jobs", Some(&body));
        assert!(
            status == 200 || status == 201 || status == 202,
            "POST /api/v1/jobs ({engine}) -> {status}: {resp}"
        );
        let jid = extract_job_id(&resp);
        let end_status = wait_for_job_end(port, &jid);
        assert!(
            matches!(end_status.as_str(), "completed" | "success" | "done"),
            "job {jid} ({engine}) ended with unexpected status '{end_status}'"
        );
        let report_path = env.job_worktree("proj-a", &jid).join(".proof-report.txt");
        let report = fs::read_to_string(&report_path)
            .unwrap_or_else(|e| panic!("read {}: {e}", report_path.display()));
        verify_report_text(
            &report,
            &ReportExpect {
                engine,
                expected_instr: "INSTR_A_INITIAL",
                forbidden_instr: None,
                expected_mcp_name: "srv-A",
                expected_secret: secret_a,
                forbidden_secret: Some(secret_b),
                expected_grant_key: "GRANTED_A",
                expected_grant_val: "daemon-grant-a-val",
                expected_opencode_config: &oc_cfg_str,
                check_signin: true,
            },
        )
        .unwrap_or_else(|e| panic!("step 1 ({engine}) failed: {e}\nreport:\n{report}"));
        verify_policy_grants(
            &env.job_policy_path(&jid),
            "GRANTED_PROJ_A",
            "GRANTED_PROJ_B",
        );
        println!("PROOF PASS step=1 engine={engine} job={jid}");
        jobs.push((engine, jid));
    }

    // (2) Retry each job with changed instructions.
    for (engine, jid) in &jobs {
        let retry_body = serde_json::json!({
            "job_id": jid,
            "prompt": "retry run",
            "credentials": env.creds_json("A", secret_a, "INSTR_A_RETRY_V2"),
        })
        .to_string();
        let (st, resp) = http_json(
            port,
            "POST",
            &format!("/api/v1/jobs/{jid}/retry"),
            Some(&retry_body),
        );
        assert!(
            (200..300).contains(&st),
            "POST /api/v1/jobs/{jid}/retry ({engine}) -> {st}: {resp}"
        );
        let end_status = wait_for_job_end(port, jid);
        assert!(
            matches!(end_status.as_str(), "completed" | "success" | "done"),
            "retry job {jid} ({engine}) ended with unexpected status '{end_status}'"
        );
        let report_path = env.job_worktree("proj-a", jid).join(".proof-report.txt");
        let report = fs::read_to_string(&report_path)
            .unwrap_or_else(|e| panic!("read {}: {e}", report_path.display()));
        verify_report_text(
            &report,
            &ReportExpect {
                engine,
                expected_instr: "INSTR_A_RETRY_V2",
                forbidden_instr: Some("INSTR_A_INITIAL"),
                expected_mcp_name: "srv-A",
                expected_secret: secret_a,
                forbidden_secret: Some(secret_b),
                expected_grant_key: "GRANTED_A",
                expected_grant_val: "daemon-grant-a-val",
                expected_opencode_config: &oc_cfg_str,
                check_signin: true,
            },
        )
        .unwrap_or_else(|e| panic!("step 2 ({engine}) failed: {e}\nreport:\n{report}"));
        println!("PROOF PASS step=2 engine={engine} job={jid}");
    }

    // (3) Restart daemon cleanly on the same dirs, re-deliver payload, and retry.
    let _ = daemon.kill();
    let _ = daemon.wait();
    let port2 = free_port();
    let mut daemon2 = env.spawn("worker", port2, None);

    for (engine, jid) in &jobs {
        let retry_body = serde_json::json!({
            "job_id": jid,
            "prompt": "post-restart retry",
            "credentials": env.creds_json("A", secret_a, "INSTR_A_RESTART_V3"),
        })
        .to_string();
        let (st, resp) = http_json(
            port2,
            "POST",
            &format!("/api/v1/jobs/{jid}/retry"),
            Some(&retry_body),
        );
        assert!(
            (200..300).contains(&st),
            "post-restart retry ({engine}) -> {st}: {resp}"
        );
        let end_status = wait_for_job_end(port2, jid);
        assert!(
            matches!(end_status.as_str(), "completed" | "success" | "done"),
            "post-restart job {jid} ({engine}) ended with unexpected status '{end_status}'"
        );
        let report_path = env.job_worktree("proj-a", jid).join(".proof-report.txt");
        let report = fs::read_to_string(&report_path)
            .unwrap_or_else(|e| panic!("read {}: {e}", report_path.display()));
        verify_report_text(
            &report,
            &ReportExpect {
                engine,
                expected_instr: "INSTR_A_RESTART_V3",
                forbidden_instr: Some("INSTR_A_RETRY_V2"),
                expected_mcp_name: "srv-A",
                expected_secret: secret_a,
                forbidden_secret: Some(secret_b),
                expected_grant_key: "GRANTED_A",
                expected_grant_val: "daemon-grant-a-val",
                expected_opencode_config: &oc_cfg_str,
                check_signin: true,
            },
        )
        .unwrap_or_else(|e| panic!("step 3 ({engine}) failed: {e}\nreport:\n{report}"));
        println!("PROOF PASS step=3 engine={engine} job={jid}");
    }

    // (4) Two projects (proj-a, proj-b) at the same time for all 3 engines.
    let mut pair_ids = Vec::new();
    for engine in ["opencode", "claude-code", "antigravity"] {
        let body_a = serde_json::json!({
            "project": "proj-a",
            "prompt": "concurrent A",
            "engine": engine,
            "sandbox": false,
            "credentials": env.creds_json("A", secret_a, "INSTR_CONC_A"),
        })
        .to_string();
        let body_b = serde_json::json!({
            "project": "proj-b",
            "prompt": "concurrent B",
            "engine": engine,
            "sandbox": false,
            "credentials": env.creds_json("B", secret_b, "INSTR_CONC_B"),
        })
        .to_string();
        let (sa, ra) = http_json(port2, "POST", "/api/v1/jobs", Some(&body_a));
        let (sb, rb) = http_json(port2, "POST", "/api/v1/jobs", Some(&body_b));
        assert!((200..300).contains(&sa), "conc A ({engine}) -> {sa}: {ra}");
        assert!((200..300).contains(&sb), "conc B ({engine}) -> {sb}: {rb}");
        let jid_a = extract_job_id(&ra);
        let jid_b = extract_job_id(&rb);
        let st_a = wait_for_job_end(port2, &jid_a);
        let st_b = wait_for_job_end(port2, &jid_b);
        assert!(matches!(st_a.as_str(), "completed" | "success" | "done"));
        assert!(matches!(st_b.as_str(), "completed" | "success" | "done"));
        let rep_a =
            fs::read_to_string(env.job_worktree("proj-a", &jid_a).join(".proof-report.txt"))
                .unwrap();
        let rep_b =
            fs::read_to_string(env.job_worktree("proj-b", &jid_b).join(".proof-report.txt"))
                .unwrap();
        verify_report_text(
            &rep_a,
            &ReportExpect {
                engine,
                expected_instr: "INSTR_CONC_A",
                forbidden_instr: Some("INSTR_CONC_B"),
                expected_mcp_name: "srv-A",
                expected_secret: secret_a,
                forbidden_secret: Some(secret_b),
                expected_grant_key: "GRANTED_A",
                expected_grant_val: "daemon-grant-a-val",
                expected_opencode_config: &oc_cfg_str,
                check_signin: true,
            },
        )
        .unwrap_or_else(|e| panic!("step 4 A ({engine}) failed: {e}\nreport:\n{rep_a}"));
        verify_policy_grants(
            &env.job_policy_path(&jid_a),
            "GRANTED_PROJ_A",
            "GRANTED_PROJ_B",
        );
        verify_report_text(
            &rep_b,
            &ReportExpect {
                engine,
                expected_instr: "INSTR_CONC_B",
                forbidden_instr: Some("INSTR_CONC_A"),
                expected_mcp_name: "srv-B",
                expected_secret: secret_b,
                forbidden_secret: Some(secret_a),
                expected_grant_key: "GRANTED_B",
                expected_grant_val: "daemon-grant-b-val",
                expected_opencode_config: &oc_cfg_str,
                check_signin: true,
            },
        )
        .unwrap_or_else(|e| panic!("step 4 B ({engine}) failed: {e}\nreport:\n{rep_b}"));
        verify_policy_grants(
            &env.job_policy_path(&jid_b),
            "GRANTED_PROJ_B",
            "GRANTED_PROJ_A",
        );
        println!("PROOF PASS step=4 engine={engine} job_a={jid_a} job_b={jid_b}");
        pair_ids.push(jid_a);
        pair_ids.push(jid_b);
    }

    // (7) Failure control per engine: omit instructions in a test-only payload copy.
    for engine in ["opencode", "claude-code", "antigravity"] {
        let body = serde_json::json!({
            "project": "proj-a",
            "prompt": "failure control",
            "engine": engine,
            "sandbox": false,
            "credentials": env.creds_json_with_options("A", secret_a, None),
        })
        .to_string();
        let (st, resp) = http_json(port2, "POST", "/api/v1/jobs", Some(&body));
        assert!(
            (200..300).contains(&st),
            "control ({engine}) -> {st}: {resp}"
        );
        let jid = extract_job_id(&resp);
        let end_status = wait_for_job_end(port2, &jid);
        assert!(matches!(
            end_status.as_str(),
            "completed" | "success" | "done"
        ));
        let report =
            fs::read_to_string(env.job_worktree("proj-a", &jid).join(".proof-report.txt")).unwrap();
        let res = verify_report_text(
            &report,
            &ReportExpect {
                engine,
                expected_instr: "INSTR_MUST_BE_MISSING",
                forbidden_instr: None,
                expected_mcp_name: "srv-A",
                expected_secret: secret_a,
                forbidden_secret: Some(secret_b),
                expected_grant_key: "GRANTED_A",
                expected_grant_val: "daemon-grant-a-val",
                expected_opencode_config: &oc_cfg_str,
                check_signin: true,
            },
        );
        assert!(
            res.is_err(),
            "step 7 failure control ({engine}) unexpectedly passed!"
        );
        println!(
            "PROOF PASS step=7 engine={engine} control_err={}",
            res.unwrap_err()
        );
        pair_ids.push(jid);
    }

    // (6) Cleanup and byte-level secret scan.
    for (_, jid) in &jobs {
        let _ = fs::remove_file(env.job_worktree("proj-a", jid).join(".proof-report.txt"));
        let _ = http_json(
            port2,
            "DELETE",
            &format!("/api/v1/jobs/{jid}/credentials"),
            None,
        );
    }
    for jid in &pair_ids {
        let _ = fs::remove_file(env.job_worktree("proj-a", jid).join(".proof-report.txt"));
        let _ = fs::remove_file(env.job_worktree("proj-b", jid).join(".proof-report.txt"));
        let _ = http_json(
            port2,
            "DELETE",
            &format!("/api/v1/jobs/{jid}/credentials"),
            None,
        );
    }
    let _ = daemon2.kill();
    let _ = daemon2.wait();

    assert_secret_bytes_absent(&[&env.state_root, &env.workspace, &env.home], secret_a);
    assert_secret_bytes_absent(&[&env.state_root, &env.workspace, &env.home], secret_b);
    println!("PROOF PASS step=6 secret_bytes_absent");
}

#[test]
fn real_daemon_session_start_restart_and_contexts_not_in_git_status() {
    let env = DaemonEnv::new();
    let secret_s = "REAL_SESSION_SECRET_S_993";
    let oc_cfg_str = env.opencode_config_path.to_string_lossy().into_owned();

    // (5) Orchestrator session first start + restart for claude-code and antigravity.
    for engine in ["claude-code", "antigravity"] {
        let sess_name = format!("proof-{engine}");
        let workdir = env.workspace.join(format!("sess-{engine}"));
        init_repo_with_commit(&workdir, "README.md", "session repo");

        let port = free_port();
        let mut daemon = env.spawn("orchestrator", port, Some(engine));
        let binary = match engine {
            "antigravity" => &env.fake_agy,
            _ => &env.fake_claude,
        };
        let apply_body = serde_json::json!({
            "name": sess_name,
            "workdir": workdir,
            "session_id": format!("sid-{engine}"),
            "sandbox": false,
            "claude_code_binary": binary,
            "antigravity_binary": binary,
            "claude_args": [],
            "credentials": env.creds_json("A", secret_s, "INSTR_SESS_V1"),
            "contexts": {
                "files": [{
                    "path": ".proof-context.txt",
                    "content": "SESSION_CONTEXT_VALUE",
                }],
            },
        })
        .to_string();

        let (st, resp) = http_json(
            port,
            "PUT",
            &format!("/api/v1/sessions/{sess_name}"),
            Some(&apply_body),
        );
        assert!(
            (200..300).contains(&st),
            "PUT /api/v1/sessions/{sess_name} ({engine}) -> {st}: {resp}"
        );

        let report_path = workdir.join(".proof-report.txt");
        let report = wait_for_report(
            port,
            &sess_name,
            &env.stderr_path("orchestrator", port),
            &report_path,
            "INSTR_SESS_V1",
            SESSION_TIMEOUT,
        );
        verify_report_text(
            &report,
            &ReportExpect {
                engine,
                expected_instr: "INSTR_SESS_V1",
                forbidden_instr: None,
                expected_mcp_name: "srv-A",
                expected_secret: secret_s,
                forbidden_secret: None,
                expected_grant_key: "GRANTED_A",
                expected_grant_val: "daemon-grant-a-val",
                expected_opencode_config: &oc_cfg_str,
                check_signin: true,
            },
        )
        .unwrap_or_else(|e| panic!("step 5 start ({engine}) failed: {e}\nreport:\n{report}"));

        let ctx_path = workdir.join(".proof-context.txt");
        assert_eq!(
            fs::read_to_string(&ctx_path).unwrap_or_default(),
            "SESSION_CONTEXT_VALUE",
            "session context missing for {engine}"
        );
        let git_status = Command::new("git")
            .current_dir(&workdir)
            .args(["status", "--porcelain"])
            .output()
            .expect("git status");
        let status_out = String::from_utf8_lossy(&git_status.stdout);
        assert!(
            !status_out.contains(".proof-context.txt"),
            "session context appeared in git status for {engine}: {status_out}"
        );
        println!("PROOF PASS step=5-start engine={engine}");

        // Restart daemon on same dirs and re-apply with updated instructions.
        let _ = daemon.kill();
        let _ = daemon.wait();
        let port2 = free_port();
        let mut daemon2 = env.spawn("orchestrator", port2, Some(engine));

        let apply_body2 = serde_json::json!({
            "name": sess_name,
            "workdir": workdir,
            "session_id": format!("sid-{engine}"),
            "sandbox": false,
            "claude_code_binary": binary,
            "antigravity_binary": binary,
            "claude_args": [],
            "credentials": env.creds_json("A", secret_s, "INSTR_SESS_V2"),
            "contexts": {
                "files": [{
                    "path": ".proof-context.txt",
                    "content": "SESSION_CONTEXT_VALUE",
                }],
            },
        })
        .to_string();
        let (st2, resp2) = http_json(
            port2,
            "PUT",
            &format!("/api/v1/sessions/{sess_name}"),
            Some(&apply_body2),
        );
        assert!(
            (200..300).contains(&st2),
            "restart PUT /api/v1/sessions/{sess_name} ({engine}) -> {st2}: {resp2}"
        );
        let report2 = wait_for_report(
            port2,
            &sess_name,
            &env.stderr_path("orchestrator", port2),
            &report_path,
            "INSTR_SESS_V2",
            SESSION_TIMEOUT,
        );
        verify_report_text(
            &report2,
            &ReportExpect {
                engine,
                expected_instr: "INSTR_SESS_V2",
                forbidden_instr: Some("INSTR_SESS_V1"),
                expected_mcp_name: "srv-A",
                expected_secret: secret_s,
                forbidden_secret: None,
                expected_grant_key: "GRANTED_A",
                expected_grant_val: "daemon-grant-a-val",
                expected_opencode_config: &oc_cfg_str,
                check_signin: true,
            },
        )
        .unwrap_or_else(|e| panic!("step 5 restart ({engine}) failed: {e}\nreport:\n{report2}"));
        println!("PROOF PASS step=5-restart engine={engine}");

        let _ = fs::remove_file(&report_path);
        let _ = http_json(
            port2,
            "DELETE",
            &format!("/api/v1/sessions/{sess_name}"),
            None,
        );
        let _ = daemon2.kill();
        let _ = daemon2.wait();
    }

    assert_secret_bytes_absent(&[&env.state_root, &env.workspace, &env.home], secret_s);
    println!("PROOF PASS step=6-session secret_bytes_absent");
}

/// One agent hosts jobs and sessions: a running job is ended at shutdown and
/// continues after the restart, an applied session comes back, and a message
/// reaches the run it names.
#[test]
fn agent_with_jobs_and_sessions_continues_both_after_a_restart() {
    let env = DaemonEnv::new();
    let starts = env.state_root.join("job-starts");
    let hold = env.state_root.join("hold");
    fs::write(&hold, "").unwrap();
    write_fake_script(
        env.fake_oc.parent().unwrap(),
        "fake-opencode",
        &format!(
            r#"#!/bin/sh
[ "$1" = "run" ] || exit 0
echo $$ >> "{starts}"
[ -f "{hold}" ] && exec sleep 300
echo '{{"type":"text","part":{{"text":"ok"}}}}'
echo '{{"type":"step_finish","part":{{"reason":"stop"}}}}'
exit 0
"#,
            starts = starts.display(),
            hold = hold.display(),
        ),
    );
    let started = || {
        fs::read_to_string(&starts)
            .unwrap_or_default()
            .lines()
            .count()
    };

    let port = free_port();
    let mut daemon = env.spawn("run", port, Some("claude-code"));
    let workdir = env.workspace.join("sess-both");
    init_repo_with_commit(&workdir, "README.md", "session repo");
    let session = serde_json::json!({
        "name": "both",
        "workdir": workdir,
        "session_id": "sid-both",
        "sandbox": false,
        "claude_code_binary": env.fake_claude,
        "claude_args": [],
    })
    .to_string();
    let (st, resp) = http_json(port, "PUT", "/api/v1/sessions/both", Some(&session));
    assert!((200..300).contains(&st), "apply session -> {st}: {resp}");

    let job = serde_json::json!({
        "project": "proj-a",
        "prompt": "long run",
        "engine": "opencode",
        "sandbox": false,
    })
    .to_string();
    let (st, resp) = http_json(port, "POST", "/api/v1/jobs", Some(&job));
    assert!((200..300).contains(&st), "start job -> {st}: {resp}");
    let job_id = extract_job_id(&resp);
    let deadline = Instant::now() + JOB_TIMEOUT;
    while started() == 0 {
        assert!(Instant::now() < deadline, "the job did not start");
        std::thread::sleep(Duration::from_millis(100));
    }

    let deliver = |kind: &str, name: &str| {
        let body = serde_json::json!({
            "messageId": format!("m-{kind}-{name}"),
            "from": {"namespace": "ns", "agent": "peer", "kind": "job", "name": "j1"},
            "to": {"kind": kind, "name": name},
            "text": "hello",
        })
        .to_string();
        http_json(port, "POST", "/api/v1/a2a/deliver", Some(&body))
    };
    assert_eq!(deliver("session", "both").0, 200);
    assert_eq!(deliver("job", &job_id).0, 200);
    let (st, resp) = deliver("job", "both");
    assert_eq!(st, 404, "a session is not a job: {resp}");
    assert!(resp.contains("no such job"), "{resp}");
    let (st, resp) = deliver("session", &job_id);
    assert_eq!(st, 404, "a job is not a session: {resp}");
    assert!(resp.contains("no such session"), "{resp}");

    // SAFETY: the pid is this test's own child.
    unsafe {
        libc::kill(daemon.id() as libc::pid_t, libc::SIGTERM);
    }
    let deadline = Instant::now() + Duration::from_secs(90);
    while daemon.try_wait().unwrap().is_none() {
        assert!(Instant::now() < deadline, "the daemon did not end");
        std::thread::sleep(Duration::from_millis(100));
    }

    // A pod takes all its processes with it.
    let pid: libc::pid_t = fs::read_to_string(&starts)
        .unwrap()
        .trim()
        .parse()
        .expect("one start of the job");
    // SAFETY: the pid is the job process this test started.
    unsafe {
        libc::kill(pid, libc::SIGKILL);
    }
    fs::remove_file(&hold).unwrap();
    let before = started();
    let port2 = free_port();
    let mut daemon2 = env.spawn("run", port2, Some("claude-code"));
    let end = wait_for_job_end(port2, &job_id);
    let stderr = fs::read_to_string(env.stderr_path("run", port2)).unwrap_or_default();
    assert_eq!(end, "done", "daemon stderr:\n{stderr}");
    assert!(
        started() > before,
        "the job was not continued; daemon stderr:\n{stderr}"
    );
    let (st, resp) = http_json(port2, "GET", "/api/v1/sessions/both", None);
    assert_eq!(st, 200, "the session is gone: {resp}");
    let _ = daemon2.kill();
    let _ = daemon2.wait();
}
