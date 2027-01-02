---
title: Sessions
description: Create and attach to interactive Agent Sessions using the New Session form, browser terminal, or kubeadp-cli.
---

A Session (`AgentSession`) is a supervised interactive conversation attached to an Agent that hosts sessions. Use a Session when you want to steer an Agent live, inspect its reasoning turn by turn, or pair in a terminal instead of submitting a one-shot Job. Before you start, your namespace needs an Agent that hosts `sessions` with at least one attached Project. If you do not configure `spec.share`, only users with Kubernetes access to the Session can open the terminal.

## Create a Session

Use the **New Session** form in the console unless you manage Sessions declaratively in Git.

**Console**

1. Select your namespace in the **header** namespace selector.
2. Open **Sessions** in the sidebar and click the red + button.
3. Complete **Session**: **Display Name** (required), optional **Name** (derived if left empty), **Agent** (required, must host sessions), **Project** (required), **Repository** (shown when the Project has multiple repositories), **Branch** (optional Git ref), **Model** (required), and **Accept Terms of Service** (required; the form blocks creation unless checked).
4. Expand any **Optional Input** sections you need: **Contexts**, **Instructions**, **Skills**, **MCP Servers**, and **Credentials**.
5. Expand any **Optional Settings** sections you need:
   - **Engine** — **Remote Control** (hidden for OpenCode; default `On`), **Remote Control Name** (not supported by Antigravity), **Conversation ID** (existing engine conversation UUID), and **Command-Line Arguments**.
   - **Sandbox** — **Run in Sandbox** (default on; disabling hides the grant fields and gives access to the full Agent pod), **Read-Only Paths**, **Read-Write Paths**, and **Inherited Environment Variables**.
   - **Memory** — **Memory** (default inherited from project), **Save After Each Turn** (default inherited from project), **Automatic Retention** (default inherited from project), and **Tag**.
   - **Lifecycle** — **Create Suspended** (or **Suspended** when editing), **Crash Limit** (default `5`; `0`: unlimited), **Counted Within** (`60s`), **Failure Cooldown** (`300s`), **Output Timeout** (`0s`, disabled), **Termination Grace Period** (`5s`), and **Sign-In Check Interval** (`5s`).
   - **Access** — Kubernetes permissions for this Session's own ServiceAccount (default: none).
6. Click **Create** (or **Save Changes** when editing).

When creation succeeds, the console shows a toast (`Session "<name>" created`) and opens the Session on the Agent's session panel.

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

You see `agentsession.kubeadp.io/api-pairing created`. Both `agentRef` and `project` (plus repository and branch) are immutable; changing the **model**, **context**, or **command-line arguments** restarts the Session.

## Open the terminal

**Console:** Open **Sessions** (or the **Agent** detail page) and select the Session. `get` on `agentsessions/terminal` opens a read-only view; `update` lets you type.

**CLI:** Run `kubeadp-cli session attach api-pairing -n demo`. An active browser or CLI connection prevents standby auto-suspend.

## Session log

The **Log** tab of a Session and `kubeadp-cli session logs` show what happened to the Session: started, stopped or exited with the reason, turns with their duration, compaction, a start screen that waits for an answer, sign-in lost and restored, and Remote Control switched on or off. The log keeps the newest 2000 events and survives a restart of the Agent. It is deleted with the Session.

The output of the terminal is not part of the log; it is on the **Terminal** tab.

A message that is sent without the terminal (`kubeadp-cli session message`, `POST .../agentsessions/{name}/message`) may have at most 8192 bytes; a longer one is refused with `413` and the code `too_large`.

## Sign-in

A Session uses the engine sign-in of its Agent and has none of its own. One sign-in on the **Auth** tab of the Agent reaches every Session and Job. A Claude Code or Antigravity Session that is signed out restarts by itself once the Agent has a new sign-in, and continues its conversation. See [When credentials expire](../operator-guide/engines-and-models.md#when-credentials-expire).

## Session memory

Sessions do not recall Hindsight memory for themselves. When the Project has memory enabled, saving is on by default (`turnSync: false` turns it off): the Session records your prompt at turn start and saves it with the final answer at turn end, capped at one document every 10 minutes (rolling over past 64 KiB). The end of the Session saves the turns since the last document.

| `spec.hindsight` | Effect |
| --- | --- |
| `turnSync` | Saves after a turn. Default: on when memory is enabled. |
| `autoRetain` | Saves at the end of the Session what was not saved before. Default: the value of `turnSync`. With `turnSync: false` and `autoRetain: true` only the end saves. |
| `tag` | Tag of every saved document. Default: the tag of the Project, then of the Agent. |

The Session saves to the memory server of its Agent. Its condition `Memory` shows when turns are not saved; see [Memory](../operator-guide/memory.md).

## Changing the repository

`spec.repo`: a changed url keeps the old clone (on `RepositoryInSync`); a changed ref applies when nothing can be lost.

## Deleting a Session

Deleting a Session removes it from the daemon and deletes its folder. The access bindings, the run access token and the share link of the Session are taken away at the moment of the deletion, not when the object finally disappears.

While the Agent is suspended or its worker is unreachable, the daemon cannot confirm the removal. The Session then stays in phase `Pending` with the condition `Supervised=False` and reason `DeleteWaitingForAgent` until the Agent is back and has confirmed the deletion — the Console and `kubeadp-cli session list` show this state. Deleting the Agent releases its Sessions at once, without waiting; a Session whose Agent is gone is removed immediately.

```sh
kubectl delete agentsessions <name>
```

## Most-used settings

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
