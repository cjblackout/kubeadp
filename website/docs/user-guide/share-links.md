---
title: Share links
description: Share a read-only or interactive browser terminal link for a Session without Kubernetes credentials.
---

A share link exposes a standalone browser terminal for an `AgentSession` at `/s/{token}` (share links exist only on **Sessions**, not on **Agents** or **Jobs**). Use it when you want a reviewer or teammate without Kubernetes access to watch a Session—or type into it if you allow interaction. If sharing is left disabled, only authenticated users with terminal permissions can open the Session.

To view a share link's status you need `get` on `agentsessions/share`; to create, change, or delete one you need `update` on `agentsessions/share`.

Keep **Link Permission** set to **View** (`readOnly: true`, the default) unless recipients actively need to type commands into the terminal.

## Enable a share link

**Console**

1. Open **Sessions** and click the share button (**Share Link**) on the Session row or detail page to open the **Share Session** dialog.
2. Choose **Link Permission**: **View** (read-only) or **View and Input** (opens a warning confirmation dialog requiring **Allow Input**).
3. Choose **Validity**: **1 Hour**, **1 Day** (default for new links), **7 Days**, **30 Days**, or **No Limit**. When editing an existing link, **Unchanged** keeps its current expiry.
4. Optionally add IP addresses or CIDR ranges under **Allowed Addresses** using **Add Address** (default: any address).
5. Click **Create Link** (or **Save Settings** when updating an active link).

After creation, the dialog shows the **Link** field with the generated URL, a status line (**Active** or **Pending** plus the expiry time or `no expiry`), and a **Copy Link** button. Click **Delete Link** to revoke the URL immediately; a new link always gets a different address.

**CLI**

```bash
kubeadp-cli session share api-pairing -n demo
kubeadp-cli session unshare api-pairing -n demo
```

`session share` prints the share URL; `session unshare` revokes it immediately.

**kubectl**

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: api-pairing
  namespace: demo
spec:
  agentRef:
    name: orchestrator
  project: web-app
  model: anthropic/claude-sonnet-4-5
  acceptTerms: true
  share:
    enabled: true
    readOnly: true
    expiresAt: "2026-12-31T23:59:59Z"
    allowedIPs:
      - 203.0.113.0/24
```

When enabled, kubeadp generates a random token and stores it in a Secret named `<session-name>-share`.

## Settings

| Setting | Default | When to change it |
| --- | --- | --- |
| `spec.share.enabled` | `false` | You want to expose `/s/{token}` for a Session. |
| `spec.share.readOnly` | `true` | You trust recipients to type into the live terminal (`false` / **View and Input**). |
| `spec.share.expiresAt` | No expiry (CLI/YAML); `1 Day` (console dialog) | The link should stop working automatically at a set RFC 3339 timestamp. |
| `spec.share.allowedIPs` | Any IP | Access should be restricted to specific office or VPN CIDR ranges. |

:::warning Share links bypass console login
The `/s/{token}` endpoint is served outside authentication middleware. Treat the URL like a password, keep **View** (`readOnly: true`), set a validity limit, and delete the link when finished.
:::

## Related pages

- [Sessions](sessions.md) — create and attach to interactive Sessions.
- [Command line](command-line.md) — manage share links with `kubeadp-cli`.
- [Security model](../concepts/security-model.md) — how tokens and external access are handled.
