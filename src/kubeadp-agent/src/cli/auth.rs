//! Credential resolution for `kubeadp-cli`.
//!
//! Resolution order (first match wins, never merged):
//! 1. `--token` flag
//! 2. `KUBEADP_TOKEN` environment variable
//! 3. `KUBEADP_TOKEN_FILE` environment variable (agent projected token)
//! 4. Token file of the active context (`auth login --token-file`), when the server is the one of the context
//! 5. Kubeconfig credential (`KUBEADP_KUBECONFIG`, `KUBECONFIG`, `~/.kube/config`):
//!    `token`, then `tokenFile` (the per-run credential the operator
//!    materializes next to the run's kubeconfig), then an `exec` plugin
//! 6. None (only valid against an auth-disabled operator server)

use anyhow::{anyhow, Context, Result};
use serde_json::Value;
use std::fs;
use std::path::{Path, PathBuf};
use std::process::Command;

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum TokenSource {
    Flag,
    Env,
    EnvFile(PathBuf),
    ContextTokenFile(PathBuf),
    TokenFile(PathBuf),
    KubeconfigToken(PathBuf),
    KubeconfigExec(PathBuf),
}

impl std::fmt::Display for TokenSource {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            Self::Flag => write!(f, "--token"),
            Self::Env => write!(f, "KUBEADP_TOKEN"),
            Self::EnvFile(p) => write!(
                f,
                "{} ({})",
                crate::core::access_token::SERVER_TOKEN_ENV,
                p.display()
            ),
            Self::ContextTokenFile(p) => write!(f, "context token_file ({})", p.display()),
            Self::TokenFile(p) => write!(f, "kubeconfig tokenFile ({})", p.display()),
            Self::KubeconfigToken(p) => write!(f, "kubeconfig token ({})", p.display()),
            Self::KubeconfigExec(p) => write!(f, "kubeconfig exec ({})", p.display()),
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ResolvedToken {
    pub token: String,
    pub source: TokenSource,
}

fn read_token_file(path: PathBuf, what: &str) -> Result<ResolvedToken> {
    let raw = fs::read_to_string(&path)
        .with_context(|| format!("failed to read {what} {}", path.display()))?;
    let token = raw.trim().to_string();
    if token.is_empty() {
        return Err(anyhow!("{what} {} is empty", path.display()));
    }
    Ok(ResolvedToken {
        token,
        source: TokenSource::TokenFile(path),
    })
}

/// Resolve a bearer token using the documented precedence. `flag_server` is the
/// server named outside the context (`--server`, `KUBEADP_SERVER`): the token
/// of a context is only sent to the server of that context.
pub fn resolve_bearer_token(
    flag_token: Option<&str>,
    flag_server: Option<&str>,
) -> Result<Option<ResolvedToken>> {
    if let Some(t) = flag_token.map(str::trim).filter(|s| !s.is_empty()) {
        return Ok(Some(ResolvedToken {
            token: t.to_string(),
            source: TokenSource::Flag,
        }));
    }

    if let Ok(t) = std::env::var("KUBEADP_TOKEN") {
        let t = t.trim().to_string();
        if !t.is_empty() {
            return Ok(Some(ResolvedToken {
                token: t,
                source: TokenSource::Env,
            }));
        }
    }

    if let Ok(path) = std::env::var(crate::core::access_token::SERVER_TOKEN_ENV) {
        let path = path.trim();
        if !path.is_empty() {
            let mut resolved = read_token_file(
                PathBuf::from(path),
                crate::core::access_token::SERVER_TOKEN_ENV,
            )?;
            resolved.source = TokenSource::EnvFile(PathBuf::from(path));
            return Ok(Some(resolved));
        }
    }

    if flag_server.is_none() {
        let cfg = super::config::CliConfig::load_from(&super::config::config_path()?)?;
        if let Some(path) = cfg.active_context().and_then(|(_, c)| c.token_file.clone()) {
            let mut resolved = read_token_file(path.clone(), "the token file of the context")?;
            resolved.source = TokenSource::ContextTokenFile(path);
            return Ok(Some(resolved));
        }
    }

    if let Some(kc_path) = find_kubeconfig_path() {
        if let Some(resolved) = read_kubeconfig_credential(&kc_path)? {
            return Ok(Some(resolved));
        }
    }

    Ok(None)
}

fn find_kubeconfig_path() -> Option<PathBuf> {
    for var in ["KUBEADP_KUBECONFIG", "KUBECONFIG"] {
        if let Ok(val) = std::env::var(var) {
            if let Some(first) = val.split(':').map(str::trim).find(|s| !s.is_empty()) {
                let p = PathBuf::from(first);
                if p.exists() {
                    return Some(p);
                }
            }
        }
    }
    let home = dirs::home_dir()?;
    let default = home.join(".kube").join("config");
    default.exists().then_some(default)
}

/// Read a bearer token or exec-plugin credential from a JSON or YAML kubeconfig.
pub fn read_kubeconfig_credential(path: &Path) -> Result<Option<ResolvedToken>> {
    let raw = fs::read_to_string(path)
        .with_context(|| format!("failed to read kubeconfig {}", path.display()))?;

    // JSON is YAML too, so one parser reads both forms.
    let val: Value = serde_yaml_ng::from_str(&raw)
        .with_context(|| format!("failed to parse kubeconfig {}", path.display()))?;
    credential_of_current_user(&val, path)
}

fn credential_of_current_user(val: &Value, path: &Path) -> Result<Option<ResolvedToken>> {
    let current_ctx = val
        .get("current-context")
        .and_then(Value::as_str)
        .unwrap_or_default();

    let user_name = val
        .get("contexts")
        .and_then(Value::as_array)
        .and_then(|arr| {
            arr.iter()
                .find(|c| c.get("name").and_then(Value::as_str) == Some(current_ctx))
        })
        .and_then(|c| c.get("context")?.get("user")?.as_str())
        .or_else(|| val.get("users")?.as_array()?.first()?.get("name")?.as_str());

    let Some(user_name) = user_name else {
        return Ok(None);
    };

    let Some(user_obj) = val
        .get("users")
        .and_then(Value::as_array)
        .and_then(|arr| {
            arr.iter()
                .find(|u| u.get("name").and_then(Value::as_str) == Some(user_name))
        })
        .and_then(|u| u.get("user"))
    else {
        return Ok(None);
    };

    if let Some(tok) = user_obj.get("token").and_then(Value::as_str) {
        let tok = tok.trim();
        if !tok.is_empty() {
            return Ok(Some(ResolvedToken {
                token: tok.to_string(),
                source: TokenSource::KubeconfigToken(path.to_path_buf()),
            }));
        }
    }

    // `tokenFile` is how the operator's per-run kubeconfig names the run's
    // token: the file sits in the run's private access directory and is
    // re-read on every use, so a renewed token needs no restart. A missing
    // or empty file fails closed like any other unreadable credential.
    if let Some(file) = user_obj.get("tokenFile").and_then(Value::as_str) {
        let file = file.trim();
        if !file.is_empty() {
            return Ok(Some(read_token_file(
                PathBuf::from(file),
                "the kubeconfig tokenFile",
            )?));
        }
    }

    if let Some(exec) = user_obj.get("exec") {
        let cmd = exec
            .get("command")
            .and_then(Value::as_str)
            .ok_or_else(|| anyhow!("kubeconfig exec block missing command"))?;
        let args: Vec<String> = exec
            .get("args")
            .and_then(Value::as_array)
            .map(|a| {
                a.iter()
                    .filter_map(Value::as_str)
                    .map(ToString::to_string)
                    .collect()
            })
            .unwrap_or_default();
        let env: Vec<(&str, &str)> = exec
            .get("env")
            .and_then(Value::as_array)
            .map(|a| {
                a.iter()
                    .filter_map(|e| Some((e.get("name")?.as_str()?, e.get("value")?.as_str()?)))
                    .collect()
            })
            .unwrap_or_default();
        let token = run_exec_credential(cmd, &args, &env)?;
        return Ok(Some(ResolvedToken {
            token,
            source: TokenSource::KubeconfigExec(path.to_path_buf()),
        }));
    }

    Ok(None)
}

fn run_exec_credential(cmd: &str, args: &[String], env: &[(&str, &str)]) -> Result<String> {
    let out = Command::new(cmd)
        .args(args)
        .envs(env.iter().copied())
        .output()
        .with_context(|| format!("failed to execute kubeconfig credential plugin '{}'", cmd))?;
    if !out.status.success() {
        let stderr = String::from_utf8_lossy(&out.stderr);
        return Err(anyhow!(
            "kubeconfig exec plugin '{}' exited {}: {}",
            cmd,
            out.status,
            stderr.trim()
        ));
    }
    let val: Value = serde_json::from_slice(&out.stdout)
        .context("kubeconfig exec plugin did not return valid ExecCredential JSON")?;
    let token = val
        .get("status")
        .and_then(|s| s.get("token"))
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .ok_or_else(|| anyhow!("ExecCredential JSON missing status.token"))?;
    Ok(token.to_string())
}

#[cfg(test)]
mod tests {
    use super::*;
    use tempfile::TempDir;

    #[test]
    fn flag_takes_precedence_over_env() {
        let resolved = resolve_bearer_token(Some("flag-tok"), None)
            .unwrap()
            .unwrap();
        assert_eq!(resolved.token, "flag-tok");
        assert_eq!(resolved.source, TokenSource::Flag);
    }

    #[test]
    fn a_token_file_is_read_trimmed_and_must_not_be_empty() {
        let dir = TempDir::new().unwrap();
        let path = dir.path().join("token");
        fs::write(&path, "tok-1\n").unwrap();
        let resolved = read_token_file(path.clone(), "the token file").unwrap();
        assert_eq!(resolved.token, "tok-1");
        assert_eq!(resolved.source, TokenSource::TokenFile(path.clone()));
        fs::write(&path, "\n").unwrap();
        assert!(read_token_file(path, "the token file").is_err());
    }

    #[test]
    fn reads_json_kubeconfig_token_and_exec() {
        let dir = TempDir::new().unwrap();
        let kc_tok = dir.path().join("kc-tok.json");
        fs::write(
            &kc_tok,
            r#"{
                "current-context": "dev",
                "contexts": [{"name": "dev", "context": {"user": "alice"}}],
                "users": [{"name": "alice", "user": {"token": "kc-secret-123"}}]
            }"#,
        )
        .unwrap();

        let res = read_kubeconfig_credential(&kc_tok).unwrap().unwrap();
        assert_eq!(res.token, "kc-secret-123");
        assert_eq!(res.source, TokenSource::KubeconfigToken(kc_tok));

        let kc_exec = dir.path().join("kc-exec.json");
        fs::write(
            &kc_exec,
            r#"{
                "current-context": "dev",
                "contexts": [{"name": "dev", "context": {"user": "bob"}}],
                "users": [{"name": "bob", "user": {"exec": {"command": "sh", "args": ["-c", "printf '{\"status\":{\"token\":\"exec-tok-456\"}}'"]}}}]
            }"#,
        )
        .unwrap();

        let res = read_kubeconfig_credential(&kc_exec).unwrap().unwrap();
        assert_eq!(res.token, "exec-tok-456");
        assert_eq!(res.source, TokenSource::KubeconfigExec(kc_exec));
    }

    #[test]
    fn reads_kubeconfig_token_file() {
        let dir = TempDir::new().unwrap();
        let tok_file = dir.path().join("token");
        fs::write(&tok_file, "run-tok-789\n").unwrap();
        let kc = dir.path().join("config");
        fs::write(
            &kc,
            format!(
                r#"{{
                    "current-context": "run",
                    "contexts": [{{"name": "run", "context": {{"user": "run"}}}}],
                    "users": [{{"name": "run", "user": {{"tokenFile": "{}"}}}}]
                }}"#,
                tok_file.display()
            ),
        )
        .unwrap();

        let res = read_kubeconfig_credential(&kc).unwrap().unwrap();
        assert_eq!(res.token, "run-tok-789");
        assert_eq!(res.source, TokenSource::TokenFile(tok_file));
    }

    #[test]
    fn kubeconfig_token_file_fails_closed_when_missing_or_empty() {
        let dir = TempDir::new().unwrap();
        let missing = dir.path().join("absent");
        let kc = dir.path().join("config");
        let with_file = |file: String| {
            fs::write(
                &kc,
                format!(
                    r#"{{
                        "current-context": "run",
                        "contexts": [{{"name": "run", "context": {{"user": "run"}}}}],
                        "users": [{{"name": "run", "user": {{"tokenFile": "{file}"}}}}]
                    }}"#
                ),
            )
            .unwrap();
            read_kubeconfig_credential(&kc)
        };
        assert!(with_file(missing.display().to_string()).is_err());
        let empty = dir.path().join("empty");
        fs::write(&empty, " \n").unwrap();
        assert!(with_file(empty.display().to_string()).is_err());
    }

    #[test]
    fn kubeconfig_credential_order_is_token_then_token_file_then_exec() {
        let dir = TempDir::new().unwrap();
        let tok_file = dir.path().join("token");
        fs::write(&tok_file, "file-tok").unwrap();
        let kc = dir.path().join("config");
        let write_user = |user: &str| {
            fs::write(
                &kc,
                format!(
                    r#"{{
                        "current-context": "run",
                        "contexts": [{{"name": "run", "context": {{"user": "run"}}}}],
                        "users": [{{"name": "run", "user": {user}}}]
                    }}"#
                ),
            )
            .unwrap();
            read_kubeconfig_credential(&kc).unwrap().unwrap()
        };
        // A literal token wins over tokenFile and exec alike.
        let res = write_user(&format!(
            r#"{{"token": "literal-tok", "tokenFile": "{}", "exec": {{"command": "true"}}}}"#,
            tok_file.display()
        ));
        assert_eq!(res.token, "literal-tok");
        assert!(matches!(res.source, TokenSource::KubeconfigToken(_)));
        // tokenFile wins over exec.
        let res = write_user(&format!(
            r#"{{"tokenFile": "{}", "exec": {{"command": "sh", "args": ["-c", "printf '{{\"status\":{{\"token\":\"exec-tok\"}}}}'"]}}}}"#,
            tok_file.display()
        ));
        assert_eq!(res.token, "file-tok");
        assert_eq!(res.source, TokenSource::TokenFile(tok_file));
    }

    #[test]
    fn yaml_kubeconfig_uses_the_user_of_the_current_context() {
        let dir = TempDir::new().unwrap();
        let kc = dir.path().join("config");
        let write = |current: &str| {
            fs::write(
                &kc,
                format!(
                    r#"apiVersion: v1
current-context: {current}
contexts:
- name: a
  context: {{cluster: c, user: alice}}
- name: b
  context:
    cluster: c
    user: bob
- name: c
  context: {{cluster: c, user: carol}}
users:
- name: alice
  user:
    token: alice-token
- name: bob
  user:
    token: "bob-token" # quoted
- name: carol
  user:
    exec:
      command: sh
      args:
      - -c
      - |
        printf '{{"status":{{"token":"%s"}}}}' "$WHO"
      env:
      - name: WHO
        value: carol-token
"#
                ),
            )
            .unwrap();
            read_kubeconfig_credential(&kc).unwrap().unwrap().token
        };
        assert_eq!(write("a"), "alice-token");
        assert_eq!(write("b"), "bob-token");
        assert_eq!(write("c"), "carol-token");
    }

    #[test]
    fn token_source_names_every_source_accurately() {
        assert_eq!(TokenSource::Flag.to_string(), "--token");
        assert_eq!(TokenSource::Env.to_string(), "KUBEADP_TOKEN");
        assert_eq!(
            TokenSource::EnvFile(PathBuf::from("/run/tok")).to_string(),
            "KUBEADP_TOKEN_FILE (/run/tok)"
        );
        assert_eq!(
            TokenSource::ContextTokenFile(PathBuf::from("/home/u/tok")).to_string(),
            "context token_file (/home/u/tok)"
        );
        assert_eq!(
            TokenSource::TokenFile(PathBuf::from("/kc/tok")).to_string(),
            "kubeconfig tokenFile (/kc/tok)"
        );
        assert_eq!(
            TokenSource::KubeconfigToken(PathBuf::from("/kc/config")).to_string(),
            "kubeconfig token (/kc/config)"
        );
        assert_eq!(
            TokenSource::KubeconfigExec(PathBuf::from("/kc/config")).to_string(),
            "kubeconfig exec (/kc/config)"
        );
    }

    #[test]
    fn resolve_bearer_token_distinguishes_env_and_env_file() {
        let _guard = crate::test_env_lock();
        let dir = TempDir::new().unwrap();
        let tok_file = dir.path().join("env-token");
        fs::write(&tok_file, "from-env-file\n").unwrap();

        let prev_tok = std::env::var_os("KUBEADP_TOKEN");
        let prev_file = std::env::var_os(crate::core::access_token::SERVER_TOKEN_ENV);

        std::env::set_var("KUBEADP_TOKEN", "from-env");
        std::env::remove_var(crate::core::access_token::SERVER_TOKEN_ENV);
        let res = resolve_bearer_token(None, Some("http://unused"))
            .unwrap()
            .unwrap();
        assert_eq!(res.source, TokenSource::Env);
        assert_eq!(res.source.to_string(), "KUBEADP_TOKEN");

        std::env::remove_var("KUBEADP_TOKEN");
        std::env::set_var(crate::core::access_token::SERVER_TOKEN_ENV, &tok_file);
        let res = resolve_bearer_token(None, Some("http://unused"))
            .unwrap()
            .unwrap();
        assert_eq!(res.source, TokenSource::EnvFile(tok_file.clone()));
        assert_eq!(
            res.source.to_string(),
            format!("KUBEADP_TOKEN_FILE ({})", tok_file.display())
        );

        match prev_tok {
            Some(v) => std::env::set_var("KUBEADP_TOKEN", v),
            None => std::env::remove_var("KUBEADP_TOKEN"),
        }
        match prev_file {
            Some(v) => std::env::set_var(crate::core::access_token::SERVER_TOKEN_ENV, v),
            None => std::env::remove_var(crate::core::access_token::SERVER_TOKEN_ENV),
        }
    }
}
