//! A2A mesh ServiceAccount token renewal and offline verification (M1).

#[cfg(feature = "a2a")]
use std::path::Path;
#[cfg(feature = "a2a")]
use std::path::PathBuf;
#[cfg(feature = "a2a")]
use std::time::Duration;
use std::time::{SystemTime, UNIX_EPOCH};

use anyhow::{anyhow, bail, Context, Result};
use ring::signature;
use serde::Deserialize;
#[cfg(feature = "a2a")]
use serde::Serialize;

/// Default renewal interval (~5 minutes for 10-minute TokenRequest tokens).
#[cfg(feature = "a2a")]
pub const DEFAULT_RENEWAL_INTERVAL: Duration = Duration::from_secs(300);

#[cfg(feature = "a2a")]
#[derive(Debug, Serialize)]
struct RenewTokenRequest<'a> {
    kind: &'a str,
    name: &'a str,
}

#[cfg(feature = "a2a")]
#[derive(Debug, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct RenewTokenResponse {
    pub token: String,
    pub expires_at: String,
    pub audience: String,
    pub subject: String,
}

#[derive(Debug, Clone, Deserialize)]
pub struct RevocationEpoch {
    pub subject: String,
    pub revoked_before_unix: u64,
}

#[derive(Debug, Clone, Deserialize)]
pub struct VerifiedPeerClaims {
    pub iss: String,
    pub sub: String,
    pub aud: AudienceClaim,
    pub exp: u64,
    #[serde(default)]
    pub iat: u64,
    #[serde(rename = "kubernetes.io")]
    pub kubernetes: Option<KubernetesClaim>,
}

#[derive(Debug, Clone, Deserialize)]
#[serde(untagged)]
pub enum AudienceClaim {
    Single(String),
    Multiple(Vec<String>),
}

impl AudienceClaim {
    pub fn contains(&self, expected: &str) -> bool {
        match self {
            AudienceClaim::Single(s) => s == expected,
            AudienceClaim::Multiple(v) => v.iter().any(|s| s == expected),
        }
    }
}

#[derive(Debug, Clone, Deserialize)]
pub struct KubernetesClaim {
    pub namespace: Option<String>,
    pub serviceaccount: Option<serde_json::Value>,
    pub pod: Option<serde_json::Value>,
    pub secret: Option<serde_json::Value>,
}

#[derive(Debug, Deserialize)]
struct JwtHeader {
    alg: String,
    kid: Option<String>,
}

#[derive(Debug, Deserialize)]
struct JwkSet {
    keys: Vec<Jwk>,
}

#[derive(Debug, Deserialize)]
struct Jwk {
    kty: String,
    kid: Option<String>,
    n: Option<String>,
    e: Option<String>,
    x: Option<String>,
    y: Option<String>,
    crv: Option<String>,
}

/// Atomically writes `contents` to `dest` via a sibling temporary file and rename.
#[cfg(feature = "a2a")]
pub fn write_atomic(dest: &Path, contents: &[u8]) -> Result<()> {
    if let Some(parent) = dest.parent() {
        std::fs::create_dir_all(parent)
            .with_context(|| format!("create parent dir for {}", dest.display()))?;
    }
    let tmp = dest.with_extension("tmp");
    std::fs::write(&tmp, contents).with_context(|| format!("write temp {}", tmp.display()))?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        std::fs::set_permissions(&tmp, std::fs::Permissions::from_mode(0o600))?;
    }
    std::fs::rename(&tmp, dest).with_context(|| format!("rename to {}", dest.display()))?;
    Ok(())
}

/// Calls the operator's `/api/v1/namespaces/{ns}/a2a/tokens/renew` endpoint using
/// the Agent's projected SA token and atomically writes the renewed token to `dest`.
#[cfg(feature = "a2a")]
pub async fn renew_principal_token(
    client: &reqwest::Client,
    operator_url: &str,
    agent_token_path: &Path,
    namespace: &str,
    kind: &str,
    name: &str,
    dest: &Path,
) -> Result<RenewTokenResponse> {
    let agent_token = std::fs::read_to_string(agent_token_path)
        .with_context(|| format!("read agent token {}", agent_token_path.display()))?;
    let agent_token = agent_token.trim();
    if agent_token.is_empty() {
        bail!("agent token file {} is empty", agent_token_path.display());
    }

    let url = format!(
        "{}/api/v1/namespaces/{}/a2a/tokens/renew",
        operator_url.trim_end_matches('/'),
        namespace
    );
    let resp = client
        .post(&url)
        .bearer_auth(agent_token)
        .json(&RenewTokenRequest { kind, name })
        .send()
        .await
        .with_context(|| format!("POST {url}"))?;

    if !resp.status().is_success() {
        let status = resp.status();
        bail!("renew token failed with HTTP {status}");
    }
    let body: RenewTokenResponse = resp.json().await.context("decode renew response")?;
    write_atomic(dest, body.token.as_bytes())?;
    Ok(body)
}

/// Spawns a background renewal loop that refreshes a principal's mesh token every ~5 minutes.
#[cfg(feature = "a2a")]
pub fn spawn_renewal_loop(
    client: reqwest::Client,
    operator_url: String,
    agent_token_path: PathBuf,
    namespace: String,
    kind: String,
    name: String,
    dest: PathBuf,
) -> tokio::task::JoinHandle<()> {
    tokio::spawn(async move {
        let mut interval = tokio::time::interval(DEFAULT_RENEWAL_INTERVAL);
        loop {
            interval.tick().await;
            if let Err(err) = renew_principal_token(
                &client,
                &operator_url,
                &agent_token_path,
                &namespace,
                &kind,
                &name,
                &dest,
            )
            .await
            {
                eprintln!("warn: failed to renew A2A mesh token ({kind}/{name}): {err}");
            }
        }
    })
}

/// Starts a background renewal loop for `kind` (`"session"` or `"job"`) and `name`
/// if `KUBEADP_A2A_OPERATOR_URL`, `KUBEADP_A2A_SA_TOKEN_FILE`, and `KUBEADP_NAMESPACE`
/// are configured. The caller should call `.abort()` on the returned handle when
/// the principal ends.
#[cfg(feature = "a2a")]
pub fn start_principal_renewal_if_configured(
    kind: &str,
    name: &str,
    dest: &Path,
) -> Option<tokio::task::JoinHandle<()>> {
    let operator_url = std::env::var("KUBEADP_A2A_OPERATOR_URL").ok()?;
    let token_file = std::env::var("KUBEADP_A2A_SA_TOKEN_FILE").ok()?;
    let namespace = std::env::var("KUBEADP_NAMESPACE").ok()?;
    if operator_url.trim().is_empty() || token_file.trim().is_empty() || namespace.trim().is_empty()
    {
        return None;
    }
    let client = reqwest::Client::new();
    Some(spawn_renewal_loop(
        client,
        operator_url,
        PathBuf::from(token_file),
        namespace.trim().to_string(),
        kind.to_string(),
        name.to_string(),
        dest.to_path_buf(),
    ))
}

/// RAII guard that aborts the principal's mesh-token renewal task when dropped.
#[cfg(feature = "a2a")]
pub struct MeshTokenRenewalGuard(Option<tokio::task::JoinHandle<()>>);

#[cfg(feature = "a2a")]
impl MeshTokenRenewalGuard {
    pub fn start(kind: &str, name: &str, dest: &Path) -> Self {
        Self(start_principal_renewal_if_configured(kind, name, dest))
    }

    pub fn is_active(&self) -> bool {
        self.0.is_some()
    }
}

#[cfg(feature = "a2a")]
impl Drop for MeshTokenRenewalGuard {
    fn drop(&mut self) {
        if let Some(handle) = self.0.take() {
            handle.abort();
        }
    }
}

/// Verifies a peer's Kubernetes ServiceAccount JWT offline against the mirrored
/// cluster OIDC issuer and JWKS, checking `iss`, `aud`, `exp`, `sub`, bound
/// object (`pod` or `secret`), signature, and the revocation epoch list.
pub fn verify_peer_token_offline(
    token: &str,
    expected_issuer: &str,
    expected_audience: &str,
    jwks_json: &str,
    revoked_epochs: &[RevocationEpoch],
    now_unix: Option<u64>,
) -> Result<VerifiedPeerClaims> {
    let parts: Vec<&str> = token.split('.').collect();
    if parts.len() != 3 {
        bail!("invalid JWT format");
    }
    let header_bytes = base64url_decode(parts[0]).context("decode JWT header")?;
    let payload_bytes = base64url_decode(parts[1]).context("decode JWT payload")?;
    let sig_bytes = base64url_decode(parts[2]).context("decode JWT signature")?;

    let header: JwtHeader = serde_json::from_slice(&header_bytes).context("parse JWT header")?;
    let claims: VerifiedPeerClaims =
        serde_json::from_slice(&payload_bytes).context("parse JWT claims")?;

    if claims.iss != expected_issuer {
        bail!("issuer mismatch");
    }
    if !claims.aud.contains(expected_audience) {
        bail!("audience mismatch");
    }
    let now = now_unix.unwrap_or_else(|| {
        SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map(|d| d.as_secs())
            .unwrap_or(0)
    });
    if claims.exp <= now {
        bail!("token expired");
    }
    if !claims.sub.starts_with("system:serviceaccount:") {
        bail!("subject is not a ServiceAccount");
    }
    let has_bound_object = claims
        .kubernetes
        .as_ref()
        .map(|k| k.pod.is_some() || k.secret.is_some())
        .unwrap_or(false);
    if !has_bound_object {
        bail!("token is missing pod/secret bound object claim");
    }

    for rev in revoked_epochs {
        if rev.subject == claims.sub && claims.iat <= rev.revoked_before_unix {
            bail!("token revoked by epoch");
        }
    }

    let jwks: JwkSet = serde_json::from_str(jwks_json).context("parse JWKS")?;
    let signed_input = format!("{}.{}", parts[0], parts[1]);
    let mut verified = false;
    for jwk in &jwks.keys {
        if let (Some(hkid), Some(jkid)) = (&header.kid, &jwk.kid) {
            if hkid != jkid {
                continue;
            }
        }
        if verify_jwk_signature(&header.alg, jwk, signed_input.as_bytes(), &sig_bytes) {
            verified = true;
            break;
        }
    }
    if !verified {
        bail!("JWT signature verification failed");
    }

    Ok(claims)
}

fn verify_jwk_signature(alg: &str, jwk: &Jwk, message: &[u8], sig: &[u8]) -> bool {
    match (alg, jwk.kty.as_str()) {
        ("RS256", "RSA") => {
            let (Some(n_b64), Some(e_b64)) = (&jwk.n, &jwk.e) else {
                return false;
            };
            let (Ok(n), Ok(e)) = (base64url_decode(n_b64), base64url_decode(e_b64)) else {
                return false;
            };
            let key = signature::RsaPublicKeyComponents { n: &n, e: &e };
            key.verify(&signature::RSA_PKCS1_2048_8192_SHA256, message, sig)
                .is_ok()
        }
        ("ES256", "EC") if jwk.crv.as_deref() == Some("P-256") => {
            let (Some(x_b64), Some(y_b64)) = (&jwk.x, &jwk.y) else {
                return false;
            };
            let (Ok(x), Ok(y)) = (base64url_decode(x_b64), base64url_decode(y_b64)) else {
                return false;
            };
            let mut uncompressed = Vec::with_capacity(1 + x.len() + y.len());
            uncompressed.push(0x04);
            uncompressed.extend_from_slice(&x);
            uncompressed.extend_from_slice(&y);
            let key = signature::UnparsedPublicKey::new(
                &signature::ECDSA_P256_SHA256_FIXED,
                &uncompressed,
            );
            key.verify(message, sig).is_ok()
        }
        ("EdDSA", "OKP") if jwk.crv.as_deref() == Some("Ed25519") => {
            let Some(x_b64) = &jwk.x else {
                return false;
            };
            let Ok(x) = base64url_decode(x_b64) else {
                return false;
            };
            let key = signature::UnparsedPublicKey::new(&signature::ED25519, &x);
            key.verify(message, sig).is_ok()
        }
        _ => false,
    }
}

fn base64url_decode(input: &str) -> Result<Vec<u8>> {
    let mut out = Vec::with_capacity(input.len() * 3 / 4);
    let mut buf: u32 = 0;
    let mut bits: u8 = 0;
    for b in input.bytes() {
        if b == b'=' {
            break;
        }
        let val = match b {
            b'A'..=b'Z' => b - b'A',
            b'a'..=b'z' => b - b'a' + 26,
            b'0'..=b'9' => b - b'0' + 52,
            b'-' => 62,
            b'_' => 63,
            _ => return Err(anyhow!("invalid base64url byte")),
        };
        buf = (buf << 6) | (val as u32);
        bits += 6;
        if bits >= 8 {
            bits -= 8;
            out.push((buf >> bits) as u8);
            buf &= (1 << bits) - 1;
        }
    }
    Ok(out)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[cfg(feature = "a2a")]
    #[tokio::test]
    async fn test_start_principal_renewal_uses_controller_env_names() {
        let dir = tempfile::tempdir().unwrap();
        let sa_token = dir.path().join("sa.token");
        std::fs::write(&sa_token, "mesh-sa-token").unwrap();
        let dest = dir.path().join("principal.token");

        std::env::set_var("KUBEADP_A2A_OPERATOR_URL", "http://127.0.0.1:2746");
        std::env::set_var("KUBEADP_A2A_SA_TOKEN_FILE", &sa_token);
        std::env::set_var("KUBEADP_NAMESPACE", "agents");

        let guard = MeshTokenRenewalGuard::start("job", "job-1", &dest);
        assert!(
            guard.is_active(),
            "renewal loop must start with controller env names"
        );
        drop(guard);

        std::env::remove_var("KUBEADP_A2A_OPERATOR_URL");
        std::env::remove_var("KUBEADP_A2A_SA_TOKEN_FILE");
        std::env::remove_var("KUBEADP_NAMESPACE");
    }

    #[test]
    fn test_verify_peer_token_offline_rejects_malformed() {
        let err = verify_peer_token_offline(
            "not.a.valid.jwt.here",
            "https://kubernetes.default.svc",
            "kubeadp-mesh",
            r#"{"keys":[]}"#,
            &[],
            Some(1_700_000_000),
        )
        .unwrap_err();
        assert!(err.to_string().contains("invalid JWT format"));
    }
}
