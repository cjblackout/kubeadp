---
title: Sessions
description: Create and attach to interactive Agent Sessions using the New Session form, browser terminal, or kubeadp-cli.
---

A Session (`AgentSession`) is a supervised interactive conversation attached to an Agent that hosts sessions. Use a Session when you want to steer an Agent live, inspect its reasoning turn by turn, or pair in a terminal instead of submitting a one-shot Job. If you do not configure `spec.share`, only users with Kubernetes access to the Session can open the terminal.

## Create a Session

Use the **New Session** form in the console unless you manage Sessions declaratively in Git.

**Console**

1. Select your namespace in the **header** namespace selector.
2. Open **Sessions** in the sidebar and click the red + button.
3. Complete the **Session** section: **Display Name**, **Agent** (must host sessions), **Project**, optional **Repository** (shown when needed), **Model**, and **Accept Terms of Service**.
4. Expand any **Optional Input** sections you need: **Contexts**, **Instructions**, **Skills**, **MCP Servers**, and **Credentials**.
5. Expand any **Optional Settings** sections you need:
   - **Engine** — **Remote Control**, **Remote Control Name**, **Conversation ID**, and **Command-Line Arguments**.
   - **Sandbox** — **Run in Sandbox** and the allowed read-only/read-write paths.
   - **Memory** — **Memory**, **Save After Each Turn**, **Automatic Retention**, and **Tag**.
   - **Lifecycle** — **Create Suspended** (or **Suspended** when editing) and **Crash Limit** (`0`: unlimited).
   - **Access** — Kubernetes permissions for this Session's own ServiceAccount.
6. Submit the form.

When creation succeeds, the Session appears in **Sessions** and opens directly on the Agent's session panel.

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
  repository: api
  model: anthropic/claude-sonnet-4-5
  acceptTerms: true
```

```bash
kubectl apply -f api-pairing.yaml
```

You see `agentsession.kubeadp.io/api-pairing created`. Both `agentRef` and `project` are immutable; changing `model` restarts the Session.

## Open the terminal

**Console:** Open **Sessions** (or the **Agent** detail page) and select the Session. `get` on `agentsessions/terminal` opens a read-only view; `update` lets you type.

**CLI:** Run `kubeadp-cli session attach api-pairing -n demo`. An active browser or CLI connection prevents standby auto-suspend via a heartbeat annotation on the Agent.

## Session memory

Sessions do not recall Hindsight memory for themselves. When the Project has memory enabled, saving is on by default (`turnSync: false` turns it off): the Session records your prompt at turn start and saves it with the final answer at turn end, capped at one document every 10 minutes (rolling over past 64 KiB).

## Most-used settings

This table lists the Session settings changed most often and the situation for each.

| Setting | Default | When to change it |
| --- | --- | --- |
| `spec.displayName` | Object name | You want a readable title independent of the Kubernetes object name. |
| `spec.repository` | Project's only repo | Your Project has more than one repository (otherwise stays `Pending` with `RepositoryRequired`). |
| `spec.baseBranch` | Repo `baseBranch` | The Session branch must start from a different branch than the Project default. |
| `spec.acceptTerms` | `true` | You need to withhold terms acceptance on an Antigravity Session (holds the Session with `EngineSetupRequired`). |
| `spec.remoteControl` | `true` (Claude Code, Antigravity), off (OpenCode) | You want to disable native remote-control pairing for a supported engine. |
| `spec.sessionId` | Derived from `status.id` | You want to resume a specific engine conversation UUID. |
| `spec.claudeArgs` | `--dangerously-skip-permissions` | You need extra or stricter command-line arguments for the engine. |
| `spec.share` | Disabled | Someone without Kubernetes credentials needs to view or type into the terminal (see [Share links](share-links.md)). |

For every field, see the [AgentSession resource reference](../reference/resources/agentsession.md).

## Related pages

- [Share links](share-links.md) — give read-only or interactive browser access without Kubernetes credentials.
- [Command line](command-line.md) — attach, list, share, and unshare Sessions from `kubeadp-cli`.
- [Agents](../operator-guide/agents.md) — enable session hosting and standby mode.
