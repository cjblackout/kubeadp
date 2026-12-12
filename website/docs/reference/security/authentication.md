---
sidebar_position: 2
title: Authentication
description: How users sign in to the dashboard with bearer tokens or an external OIDC provider, and how to turn login off.
slug: /security/authentication
---

# Authentication

Dashboard and API authentication is enabled by default (`server.auth.enabled: true` in the Helm chart). Users authenticate either with a Kubernetes bearer token or, when `server.auth.oidc` is enabled, with an ID token of an external OIDC provider that the server verifies itself.

- [Login with an external OIDC provider](#login-with-an-external-oidc-provider)
- [Turning login off](#turning-login-off)

## Login with an external OIDC provider

The dashboard can sign users in with an OIDC provider that the Kubernetes API server does not know. The server verifies the provider's ID tokens itself (signature, issuer, audience, expiry) and maps the claims to a Kubernetes user and groups that it impersonates, so Kubernetes RBAC and the per-capability checks (`jobs/kill`, ...) apply to real people. ServiceAccount tokens keep working next to it.

Every impersonated name carries a mandatory prefix (`oidc:` by default; a prefix that is empty or starts with `system:` or `kube` is refused), so a token can never claim a built-in identity such as `system:masters`.

**Authelia client** (public client with PKCE, or confidential with a secret):

```yaml
identity_providers:
  oidc:
    clients:
      - client_id: kubeadp
        client_name: kubeadp dashboard
        public: true                     # PKCE; use client_secret instead for a confidential client
        authorization_policy: two_factor
        redirect_uris: ['https://dashboard.example.com/auth/callback']
        scopes: [openid, profile, email, groups, offline_access]
        grant_types: [authorization_code, refresh_token]
        response_types: [code]
        token_endpoint_auth_method: none
```

**Chart values:**

```yaml
server:
  auth:
    enabled: true
    oidc:
      enabled: true
      issuer: https://auth.example.com
      clientId: kubeadp
      redirectUrl: https://dashboard.example.com/auth/callback
      allowedGroups: [admins, dev]      # optional: only these groups are taken from the token
      secretName: kubeadp-oidc          # Secret with cookie-secret (>= 32 random bytes) and optional client-secret
      # caSecretName: issuer-ca         # Secret with ca.crt when the issuer uses a private CA
```

**RBAC** for the signed-in users (names are prefixed):

```yaml
kind: ClusterRoleBinding
metadata: {name: kubeadp-admins}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: kubeadp-admin}   # see rbac.examples.enabled
subjects: [{kind: Group, name: "oidc:admins", apiGroup: rbac.authorization.k8s.io}]
```

**Impersonation.** The server's ServiceAccount needs `impersonate` on users and groups. The prefix guarantees the names it asks for are `oidc:*`; to also restrict it in RBAC, limit `resourceNames` of the `groups` rule to the prefixed groups you use (`oidc:admins`, ...).

**How the login works.** The browser goes to `/auth/login`; the server runs the authorization-code flow with PKCE and state/nonce against the issuer (so the issuer needs no CORS setup and may be external). It keeps the refresh token in an encrypted HttpOnly cookie and the ID token in an HttpOnly `kubeadp_session` cookie: page scripts never hold a token. API requests authenticate with that cookie; requests that change state must also carry `X-Requested-With` (CSRF), which the UI adds. The UI refreshes the session shortly before the ID token expires (`/auth/refresh`); the refresh chain ends at `sessionLifetime` (default 12h) even if the provider would keep refreshing. A token too large for a cookie (many groups) is handed to the page in the URL fragment instead and the UI keeps it itself. Logout (`/auth/logout`) clears the cookies and sends the browser to the provider's end-session endpoint with `id_token_hint` and `post_logout_redirect_uri`. If the issuer is unreachable at startup the server still starts and retries discovery. Bearer tokens (ServiceAccount tokens, or an ID token of the provider sent as `Authorization: Bearer`, for example by a CLI) keep working.

### Claim mapping and access control

- `usernameClaim` / `groupsClaim` accept dotted paths (Keycloak roles: `realm_access.roles`); groups may be a list or a comma/space separated string. With `usernameClaim: email` the email must be verified unless `allowUnverifiedEmail`.
- `allowedGroups` limits which groups are taken from the token; `requiredGroups` and `requiredClaims` refuse the login (403) for users who do not match.
- `extraAudiences` accepts tokens issued to other clients of the same provider (a token for several audiences must name an accepted `azp`).
- `authParams` adds authorization request parameters (`prompt: login`, `acr_values`, `max_age`).
- `usernamePrefix` / `groupsPrefix` are mandatory; every impersonated name carries them.

### Operations

The cookie key may be several comma separated keys (newest first): cookies sealed with an older key still open, so keys can be rotated without logging everyone out. `/auth/login`, `/auth/callback` and `/auth/refresh` are rate limited (30 per minute per client address, 1000 overall). Logins, refusals and failures are logged (never tokens). The redirect URL must be https (http only for localhost) and end in `/auth/callback`.

### Provider notes

- **Keycloak**: add a Group Membership mapper (full path off, add to ID token) or use `realm_access.roles`; allow `offline_access` for refresh. A user or client that may not have offline tokens is not locked out: when the provider refuses the scope, the server retries the login once without it and remembers that for the browser, so the session then lasts as long as the provider's SSO session. When the server reaches Keycloak on an in-cluster address set `discoveryUrl` (the document's issuer must still equal `issuer`).
- **Authelia**: scopes `openid profile email groups offline_access`.
- **Entra ID and Okta**: use the group/role claim your tenant emits (Entra sends group object IDs and may omit the claim for users in many groups).
- **Google**: emits no groups claim; use `requiredClaims` such as `hd` and bind RBAC to users.

### Flags

`kubeadp server` flags: `--oidc-issuer`, `--oidc-discovery-url`, `--oidc-client-id`, `--oidc-redirect-url`, `--oidc-scopes`, `--oidc-username-claim`, `--oidc-groups-claim`, `--oidc-username-prefix`, `--oidc-groups-prefix`, `--oidc-allowed-groups`, `--oidc-required-groups`, `--oidc-required-claim`, `--oidc-extra-audiences`, `--oidc-allow-unverified-email`, `--oidc-auth-param`, `--oidc-session-lifetime`, `--oidc-post-logout-redirect-url`, `--oidc-ca-file`.

Secrets come from the environment: `KUBEADP_OIDC_COOKIE_SECRET`, `KUBEADP_OIDC_CLIENT_SECRET`.

## Turning login off

To turn login off completely:

```yaml
server:
  auth:
    enabled: false
```

When `server.auth.enabled` is `false` (or `server.auth.allowAnonymous` is `true`), the server skips token/OIDC verification and `SubjectAccessReview` checks, and every handler executes using the server ServiceAccount's own permissions. The dashboard hides the sign-in screen and the Sign out button, and displays a non-dismissible warning banner.

> **WARNING:** Every client that can reach the server acts with the server ServiceAccount's full permissions. Only disable login when the dashboard is protected by your own access control, such as a VPN, Tailscale/WireGuard, or an authenticating reverse proxy (for example OAuth2 Proxy or Authelia forward-auth).

### ServiceAccount token automount

Agent server pods and job pods set `automountServiceAccountToken: false` by default when neither the `Agent` nor its `AgentTemplate` explicitly sets `spec.serviceAccountName`.

Inside an Agent pod the worker API is bound to loopback; the harness each Agent runs (Antigravity, Claude Code or OpenCode) is started by the worker and also serves on loopback, so neither is reachable from outside the pod except through the authenticated worker API.
