---
title: Configure sign-in
description: "Authenticate dashboard and API callers with Kubernetes bearer tokens or an external OIDC provider such as Authelia or Keycloak."
sidebar_position: 3
---

# Configure sign-in

Authentication is enabled by default (`server.auth.enabled: true`) so every request to the dashboard and REST API must prove its identity before Kubernetes RBAC is evaluated. Use external OIDC for human users in a browser and Kubernetes bearer tokens for automation and `kubeadp-cli`. If you disable authentication, every caller that can reach the server acts with the server ServiceAccount's permissions.

> **Warning:** Leave `server.auth.enabled: true` in shared clusters. Only disable login behind an authenticating reverse proxy or VPN that enforces your own access control.

## Enable OIDC login (Authelia example)

The server verifies the provider's ID tokens itself (signature, issuer, audience, and expiry), so the Kubernetes API server does not need to trust the OIDC provider. Users are impersonated with mandatory prefixes (`oidc:` by default) so a token can never claim `system:masters` or another built-in identity.

1. Register a client in your OIDC provider. In Authelia, configure a public PKCE client (or omit `public: true` and set `client_secret` for a confidential client):

   ```yaml
   identity_providers:
     oidc:
       clients:
         - client_id: kubeadp
           client_name: kubeadp dashboard
           public: true
           authorization_policy: two_factor
           redirect_uris: ['https://dashboard.example.org/auth/callback']
           scopes: [openid, profile, email, groups, offline_access]
           grant_types: [authorization_code, refresh_token]
           response_types: [code]
           token_endpoint_auth_method: none
   ```

2. Create the signing Secret in `kubeadp-system`. Include `client-secret` if your client is confidential:

   ```bash
   kubectl create secret generic kubeadp-oidc -n kubeadp-system \
     --from-literal=cookie-secret="$(openssl rand -base64 32)"
   ```

   You see `secret/kubeadp-oidc created`. To rotate cookie keys without logging everyone out, supply comma-separated keys with the newest key first.

3. Configure Helm values and upgrade:

   ```yaml
   server:
     auth:
       enabled: true
       oidc:
         enabled: true
         issuer: https://auth.example.org
         clientId: kubeadp
         redirectUrl: https://dashboard.example.org/auth/callback
         requiredGroups: [kubeadp-users]
         secretName: kubeadp-oidc
   ```

4. Bind Kubernetes RBAC to the prefixed group (for example `oidc:admins`; see [Configure permissions](./permissions.md)).

5. Open the dashboard URL. The browser redirects to your identity provider and returns to `/auth/callback` signed in.

## Common OIDC settings

The table below answers which OIDC values to change to match your identity provider and security policy.

| Value | Default | Situation to change it |
| --- | --- | --- |
| `server.auth.oidc.discoveryUrl` | `""` | Fetch discovery over an in-cluster Service while keeping the public `issuer` value unchanged. |
| `server.auth.oidc.scopes` | `[profile, email, groups, offline_access]` | Adjust if your provider uses different scope names (if `offline_access` is refused, the server retries once without it). |
| `server.auth.oidc.usernameClaim` | `preferred_username` | Match your provider claim (for example `email`); dotted paths are supported. |
| `server.auth.oidc.groupsClaim` | `groups` | Match your provider claim (for example `realm_access.roles` in Keycloak). |
| `server.auth.oidc.usernamePrefix` | `"oidc:"` | Change only to avoid colliding with existing RBAC subjects (empty, `system:`, or `kube` prefixes are refused). |
| `server.auth.oidc.groupsPrefix` | `"oidc:"` | Change only to avoid colliding with existing RBAC groups. |
| `server.auth.oidc.allowedGroups` | `[]` | Limit which raw groups are copied from the token when users belong to many unrelated groups. |
| `server.auth.oidc.requiredGroups` | `[]` | Reject login (`403`) unless the user holds at least one listed raw group. |
| `server.auth.oidc.requiredClaims` | `{}` | Enforce `claim: value` pairs (for example Google Workspace `hd: example.org`). |
| `server.auth.oidc.extraAudiences` | `[]` | Accept bearer tokens issued to additional clients (such as a CLI plugin). |
| `server.auth.oidc.sessionLifetime` | `12h` | Shorten or lengthen the absolute login lifetime; refreshes never extend it. |
| `server.auth.oidc.caSecretName` | `""` | Name a Secret (key `ca.crt`) when the issuer uses a private CA. |

## Session behavior and provider outages

Tokens are stored in encrypted `HttpOnly` cookies, and state-changing requests require the `X-Requested-With` CSRF header sent by the UI. If the OIDC provider becomes temporarily unreachable during a refresh, the server keeps the cookies, returns `503` with `code: identity_provider_unavailable` and `Retry-After`, and retries with backoff from `5s` to `60s`. Only an explicit grant refusal (such as `invalid_grant`) ends the session with `401`.

The redirect URL must use `https://` (`http://` is allowed only for `localhost`) and end in `/auth/callback`. Login, callback, and refresh endpoints are rate-limited to `30` requests per minute per client IP (`1000` overall).

## Limits

- `usernamePrefix` and `groupsPrefix` are mandatory and cannot start with `system:` or `kube`.
- Google does not emit a `groups` claim; use `requiredClaims` (such as `hd`) and bind RBAC to users.
- Bearer tokens (`Authorization: Bearer <token>`) work alongside OIDC for scripts and `kubeadp-cli`.

## Related pages

- [Configure permissions](./permissions.md)
- [Run access](./run-access.md)
- [Network](./network.md)
- [Helm values reference](../reference/helm-values.md)
