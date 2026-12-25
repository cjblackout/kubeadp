---
title: Engine setup
description: "Configure headless first-start settings and administrator terms declarations for Antigravity, Claude Code, and OpenCode."
sidebar_position: 21
---

## Why engines need setup

Agents run without anyone at a terminal. An engine that pauses at a first-start screen, theme prompt, folder trust dialog, or terms notice stalls the session or job until it times out.

kubeadp separates technical prompts from legal choices. Technical prompts have safe, non-interactive answers. Legal terms and data-sharing choices are always declared by the administrator—kubeadp never accepts them for you.

## Interactive startup screens by engine

The table below summarizes the screens observed in empty home directories across the three supported engines.

| Engine | Mode | Prompt | Supported answer | Type |
| --- | --- | --- | --- | --- |
| Antigravity (1.6.1) | Session | Sign-in | Provisioned credentials (`agy login` by administrator) | Credential |
| Antigravity (1.6.1) | Session | Color scheme | Settings file (`colorScheme`) | Technical |
| Antigravity (1.6.1) | Session | Terms of Service and Data Use | Declare `engineTerms` on the Agent or template; state file `~/.gemini/antigravity-cli/cache/onboarding.json` | Legal |
| Antigravity (1.6.1) | Session | Folder trust | Settings key `trustedWorkspaces` | Technical |
| Antigravity (1.6.1) | Session / Job | Permission mode | `--dangerously-skip-permissions` or `--mode accept-edits` | Technical |
| Antigravity (1.6.1) | Job | Sign-in | Provisioned credentials | Credential |
| Claude Code (2.1.353) | Session | First start and theme | `~/.claude.json` (`hasCompletedOnboarding`, `theme`, `lastOnboardingVersion`) | Technical |
| Claude Code (2.1.353) | Session / Job | Telemetry and updates | `DISABLE_TELEMETRY=1`, `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`, `DISABLE_AUTOUPDATER=1` | Technical |
| Claude Code (2.1.353) | Session | Folder trust | `~/.claude.json` (`projects.<dir>.hasTrustDialogAccepted`) | Technical |
| Claude Code (2.1.353) | Session / Job | Permission mode | `~/.claude.json` (`bypassPermissionsModeAccepted`), `~/.claude/settings.json` (`skipDangerousModePermissionPrompt`, `permissions.defaultMode`), or flags | Technical |
| Claude Code (2.1.353) | Session / Job | Sign-in | Provisioned credentials | Credential |
| Claude Code (2.1.353) | Session / Job | MCP server approval | `--strict-mcp-config`, `--mcp-config`, `--permission-prompts none` (print mode) | Technical |
| OpenCode (v2.5.1) | Session | First start | Opens directly and writes `.local/state/opencode/latest/tui/highlights.json` | Technical |
| OpenCode (v2.5.1) | Session / Job | Update notice | `OPENCODE_DISABLE_AUTOUPDATE=1` or `autoupdate: false` | Technical |
| OpenCode (v2.5.1) | Session / Job | Permission mode | `--auto` flag | Technical |
| OpenCode (v2.5.1) | Job | Provider and model | Provisioned provider credentials and model configuration | Credential |

:::note Antigravity onboarding cache
Antigravity stores onboarding flags in `~/.gemini/antigravity-cli/cache/onboarding.json` (`onboardingComplete`, `consumerOnboardingComplete`, `enterpriseOnboardingComplete`). Review the [Antigravity Terms of Service](https://antigravity.google/terms) and [Privacy Policy](https://policies.google.com/privacy) before declaring acceptance.
:::

## Declare engine terms

Set `engineTerms` on an Agent or AgentTemplate to declare that you accepted the engine's legal terms and to choose the data-sharing setting. Values on the Agent override values inherited from the AgentTemplate.

Both fields default to `false`. kubeadp never sets `accepted` to `true` on its own.

### Antigravity

Use `engineTerms` on an Antigravity Agent or AgentTemplate after reviewing the terms:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: antigravity-worker
spec:
  teamRef:
    name: platform
  projects:
    - name: default
  engine: antigravity
  engineTerms:
    accepted: true
    dataSharing: false
```

In the console, the **Terms Accepted** and **Data Sharing** switches appear on the Agent and AgentTemplate forms whenever the effective engine is Antigravity.

### Claude Code

Claude Code does not present a separate legal terms dialog on a fresh start in the tested version, so you do not need to set `engineTerms`:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: claude-worker
spec:
  teamRef:
    name: platform
  projects:
    - name: default
  engine: claude-code
```

### OpenCode

OpenCode does not present a legal terms or data-sharing dialog on a fresh start in the tested version:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: opencode-worker
spec:
  teamRef:
    name: platform
  projects:
    - name: default
  engine: opencode
```

## Monitor setup status

When the agent reports its setup state, the operator mirrors it to the `EngineSetupRequired` condition on the Agent:

| Reported state | Condition status | Reason | Meaning |
| --- | --- | --- | --- |
| `ready` | `False` | `Ready` | Setup is complete and the engine can start headlessly. |
| `required` | `True` | `SetupRequired` | Administrator action is required before sessions or jobs can start. |
| `blocked` | `True` | `SetupBlocked` | The engine stopped at an unrecognized interactive screen. |
| *(omitted)* | *(removed)* | — | Older agent version does not report setup state. |

When `EngineSetupRequired` is `True`, the console highlights it in the alert banner on the Agent detail page and in the Conditions panel.
