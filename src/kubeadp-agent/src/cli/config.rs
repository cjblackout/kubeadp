//! CLI configuration and context management (`~/.config/kubeadp/config.toml`).

use anyhow::{anyhow, Context, Result};
use serde::{Deserialize, Serialize};
use std::collections::BTreeMap;
use std::fs;
use std::path::{Path, PathBuf};

/// Auth method configured for a CLI context.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize, Default)]
#[serde(rename_all = "lowercase")]
pub enum AuthMethod {
    #[default]
    Token,
    Kubeconfig,
    Oidc,
    None,
}

/// A named operator server context.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct ContextEntry {
    pub server: String,
    #[serde(default = "default_namespace")]
    pub namespace: String,
    #[serde(default)]
    pub auth_method: AuthMethod,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub ca_bundle: Option<String>,
    /// File the bearer token is read from at every call. The token itself is
    /// never part of the configuration.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub token_file: Option<PathBuf>,
}

fn default_namespace() -> String {
    "default".to_string()
}

/// Persisted CLI configuration.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct CliConfig {
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub current_context: Option<String>,
    #[serde(default)]
    pub contexts: BTreeMap<String, ContextEntry>,
}

/// Resolve the config file path (`KUBEADP_CLI_CONFIG` or `~/.config/kubeadp/config.toml`).
pub fn config_path() -> Result<PathBuf> {
    if let Ok(p) = std::env::var("KUBEADP_CLI_CONFIG") {
        if !p.trim().is_empty() {
            return Ok(PathBuf::from(p));
        }
    }
    let base =
        dirs::config_dir().ok_or_else(|| anyhow!("could not determine user config directory"))?;
    Ok(base.join("kubeadp").join("config.toml"))
}

impl CliConfig {
    /// Load config from `path`, returning an empty default if it does not exist.
    pub fn load_from(path: &Path) -> Result<Self> {
        if !path.exists() {
            return Ok(Self::default());
        }
        let raw = fs::read_to_string(path)
            .with_context(|| format!("failed to read config {}", path.display()))?;
        let cfg: Self = toml::from_str(&raw)
            .with_context(|| format!("failed to parse config {}", path.display()))?;
        Ok(cfg)
    }

    /// Save config to `path` with `0600` permissions on Unix.
    pub fn save_to(&self, path: &Path) -> Result<()> {
        if let Some(parent) = path.parent() {
            fs::create_dir_all(parent)
                .with_context(|| format!("failed to create {}", parent.display()))?;
        }
        let body = toml::to_string_pretty(self).context("failed to serialize config")?;
        fs::write(path, body)
            .with_context(|| format!("failed to write config {}", path.display()))?;
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let perms = fs::Permissions::from_mode(0o600);
            fs::set_permissions(path, perms)
                .with_context(|| format!("failed to chmod 0600 {}", path.display()))?;
        }
        Ok(())
    }

    pub fn active_context(&self) -> Option<(&str, &ContextEntry)> {
        let name = self.current_context.as_deref()?;
        self.contexts.get(name).map(|c| (name, c))
    }

    pub fn add_or_update(&mut self, name: String, entry: ContextEntry, set_current: bool) {
        self.contexts.insert(name.clone(), entry);
        if set_current || self.current_context.is_none() {
            self.current_context = Some(name);
        }
    }

    pub fn use_context(&mut self, name: &str) -> Result<()> {
        if !self.contexts.contains_key(name) {
            return Err(anyhow!("context '{}' not found", name));
        }
        self.current_context = Some(name.to_string());
        Ok(())
    }

    pub fn delete_context(&mut self, name: &str) -> Result<()> {
        if self.contexts.remove(name).is_none() {
            return Err(anyhow!("context '{}' not found", name));
        }
        if self.current_context.as_deref() == Some(name) {
            self.current_context = self.contexts.keys().next().cloned();
        }
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use tempfile::TempDir;

    #[test]
    fn roundtrip_and_context_crud() {
        let dir = TempDir::new().unwrap();
        let path = dir.path().join("config.toml");

        let mut cfg = CliConfig::load_from(&path).unwrap();
        assert!(cfg.contexts.is_empty());

        cfg.add_or_update(
            "dev".to_string(),
            ContextEntry {
                server: "https://op.example.test:2746".to_string(),
                namespace: "team-a".to_string(),
                auth_method: AuthMethod::Token,
                ca_bundle: None,
                token_file: None,
            },
            true,
        );
        cfg.add_or_update(
            "prod".to_string(),
            ContextEntry {
                server: "https://prod.example.test:2746".to_string(),
                namespace: "default".to_string(),
                auth_method: AuthMethod::Kubeconfig,
                ca_bundle: Some("/etc/ssl/ca.crt".to_string()),
                token_file: Some("/home/user/token".into()),
            },
            false,
        );
        cfg.save_to(&path).unwrap();

        let loaded = CliConfig::load_from(&path).unwrap();
        assert_eq!(loaded.current_context.as_deref(), Some("dev"));
        assert_eq!(loaded.contexts.len(), 2);
        assert_eq!(
            loaded.contexts["prod"].token_file.as_deref(),
            Some(Path::new("/home/user/token"))
        );

        let mut loaded = loaded;
        loaded.use_context("prod").unwrap();
        assert_eq!(loaded.current_context.as_deref(), Some("prod"));
        assert!(loaded.use_context("missing").is_err());

        loaded.delete_context("prod").unwrap();
        assert_eq!(loaded.current_context.as_deref(), Some("dev"));
    }
}
