//! Credential resolution for `kubeadp-cli`.
//!
//! Resolution order (first match wins, never merged):
//! 1. `--token` flag
//! 2. `KUBEADP_TOKEN` environment variable
//! 3. `KUBEADP_TOKEN_FILE` environment variable (agent projected token)
//! 4. Kubeconfig credential (`KUBEADP_KUBECONFIG`, `KUBECONFIG`, `~/.kube/config`)
//! 5. None (only valid against an auth-disabled operator server)

use anyhow::{anyhow, Context, Result};
use serde_json::Value;
use std::fs;
use std::path::{Path, PathBuf};
use std::process::Command;

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum TokenSource {
    Flag,
    Env,
    TokenFile(PathBuf),
    KubeconfigToken(PathBuf),
    KubeconfigExec(PathBuf),
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ResolvedToken {
    pub token: String,
    pub source: TokenSource,
}

/// Resolve a bearer token using the documented precedence.
pub fn resolve_bearer_token(flag_token: Option<&str>) -> Result<Option<ResolvedToken>> {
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

    if let Ok(path) = std::env::var("KUBEADP_TOKEN_FILE") {
        let path = path.trim();
        if !path.is_empty() {
            let p = PathBuf::from(path);
            let raw = fs::read_to_string(&p)
                .with_context(|| format!("failed to read KUBEADP_TOKEN_FILE {}", p.display()))?;
            let t = raw.trim().to_string();
            if t.is_empty() {
                return Err(anyhow!("KUBEADP_TOKEN_FILE {} is empty", p.display()));
            }
            return Ok(Some(ResolvedToken {
                token: t,
                source: TokenSource::TokenFile(p),
            }));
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

    if raw.trim_start().starts_with('{') {
        let val: Value = serde_json::from_str(&raw)
            .with_context(|| format!("failed to parse JSON kubeconfig {}", path.display()))?;
        return extract_from_json_kubeconfig(&val, path);
    }

    extract_from_yaml_kubeconfig(&raw, path)
}

fn extract_from_json_kubeconfig(val: &Value, path: &Path) -> Result<Option<ResolvedToken>> {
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
        let token = run_exec_credential(cmd, &args)?;
        return Ok(Some(ResolvedToken {
            token,
            source: TokenSource::KubeconfigExec(path.to_path_buf()),
        }));
    }

    Ok(None)
}

fn extract_from_yaml_kubeconfig(raw: &str, path: &Path) -> Result<Option<ResolvedToken>> {
    // Lightweight extraction for standard YAML kubeconfig `users:` entries.
    let mut in_users = false;
    let mut exec_cmd: Option<String> = None;
    let mut exec_args: Vec<String> = Vec::new();
    let mut in_exec = false;
    let mut in_args = false;

    for line in raw.lines() {
        let trimmed = line.trim();
        if trimmed.is_empty() || trimmed.starts_with('#') {
            continue;
        }
        if !line.starts_with(' ') && !line.starts_with('-') {
            in_users = trimmed.starts_with("users:");
            in_exec = false;
            in_args = false;
            continue;
        }
        if !in_users {
            continue;
        }
        if let Some(rest) = trimmed.strip_prefix("token:") {
            let tok = unquote(rest.trim());
            if !tok.is_empty() {
                return Ok(Some(ResolvedToken {
                    token: tok,
                    source: TokenSource::KubeconfigToken(path.to_path_buf()),
                }));
            }
        } else if trimmed == "exec:" {
            in_exec = true;
            in_args = false;
        } else if in_exec && trimmed.starts_with("command:") {
            exec_cmd = Some(unquote(trimmed["command:".len()..].trim()));
            in_args = false;
        } else if in_exec && trimmed == "args:" {
            in_args = true;
        } else if in_exec && in_args {
            if let Some(arg) = trimmed.strip_prefix('-') {
                exec_args.push(unquote(arg.trim()));
            } else {
                in_args = false;
            }
        }
    }

    if let Some(cmd) = exec_cmd {
        let token = run_exec_credential(&cmd, &exec_args)?;
        return Ok(Some(ResolvedToken {
            token,
            source: TokenSource::KubeconfigExec(path.to_path_buf()),
        }));
    }

    Ok(None)
}

fn unquote(s: &str) -> String {
    let s = s.trim();
    if s.len() >= 2
        && ((s.starts_with('"') && s.ends_with('"')) || (s.starts_with('\'') && s.ends_with('\'')))
    {
        s[1..s.len() - 1].to_string()
    } else {
        s.to_string()
    }
}

fn run_exec_credential(cmd: &str, args: &[String]) -> Result<String> {
    let out = Command::new(cmd)
        .args(args)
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
        let resolved = resolve_bearer_token(Some("flag-tok")).unwrap().unwrap();
        assert_eq!(resolved.token, "flag-tok");
        assert_eq!(resolved.source, TokenSource::Flag);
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
}
