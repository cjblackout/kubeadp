---
title: Engine setup
description: "Configure headless first-start settings, terms of service and data sharing for Antigravity, Claude Code, and OpenCode."
sidebar_position: 21
---

## Why engines need setup

Agents run without anyone at a terminal. An engine that pauses at a first-start screen, theme prompt, folder trust dialog, or terms notice stalls the session or job until it times out.

kubeadp separates technical prompts from legal choices. Technical prompts have safe, non-interactive answers. Jobs accept the terms of their engine, a session accepts them with `spec.acceptTerms` (default `true`). Data sharing is off unless you switch it on.

## Interactive startup screens by engine

The table below summarizes the screens observed in empty home directories across the three supported engines. In the `kubeadp-agent` container image (`docker/kubeadp-agent/Dockerfile`), OpenCode is pinned to `2.6.7` (with `@opencode/plugin@2.6.7` prebaked in `/opt/opencode-deps` so first start skips the npm install), while Claude Code and Antigravity are installed from their upstream installers (`2.1.353` and `1.6.1` were tested in this environment).

| Engine | Mode | Prompt | Supported answer | Type |
| --- | --- | --- | --- | --- |
| Antigravity (1.6.1; image installs latest) | Session | Sign-in | Provisioned credentials (`agy login` by administrator) | Credential |
| Antigravity (1.6.1; image installs latest) | Session | Color scheme | Settings file (`colorScheme`) | Technical |
| Antigravity (1.6.1; image installs latest) | Session | Terms of Service and Data Use | Accepted by jobs, and by sessions with `spec.acceptTerms`; state file `~/.gemini/antigravity-cli/cache/onboarding.json` | Legal |
| Antigravity (1.6.1; image installs latest) | Session | Folder trust | Settings key `trustedWorkspaces` | Technical |
| Antigravity (1.6.1; image installs latest) | Session / Job | Permission mode | `--dangerously-skip-permissions` or `--mode accept-edits` | Technical |
| Antigravity (1.6.1; image installs latest) | Job | Sign-in | Provisioned credentials | Credential |
| Claude Code (2.1.353; image installs latest) | Session | First start and theme | `~/.claude.json` (`hasCompletedOnboarding`, `theme`, `lastOnboardingVersion`) | Technical |
| Claude Code (2.1.353; image installs latest) | Session / Job | Telemetry and updates | `DISABLE_TELEMETRY=1`, `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`, `DISABLE_AUTOUPDATER=1` | Technical |
| Claude Code (2.1.353; image installs latest) | Session | Folder trust | `~/.claude.json` (`projects.<dir>.hasTrustDialogAccepted`) | Technical |
| Claude Code (2.1.353; image installs latest) | Session / Job | Permission mode | `~/.claude.json` (`bypassPermissionsModeAccepted`), `~/.claude/settings.json` (`skipDangerousModePermissionPrompt`, `permissions.defaultMode`), or flags | Technical |
| Claude Code (2.1.353; image installs latest) | Session / Job | Sign-in | Provisioned credentials | Credential |
| Claude Code (2.1.353; image installs latest) | Session / Job | MCP server approval | `--strict-mcp-config`, `--mcp-config`, `--permission-prompts none` (print mode) | Technical |
| OpenCode (image pins 2.6.7; tested v2.5.1) | Session | First start | Opens directly and writes `.local/state/opencode/latest/tui/highlights.json`; image prebakes `@opencode/plugin@2.6.7` into `/opt/opencode-deps` | Technical |
| OpenCode (image pins 2.6.7; tested v2.5.1) | Session / Job | Update notice | `OPENCODE_DISABLE_AUTOUPDATE=1` or `autoupdate: false` | Technical |
| OpenCode (image pins 2.6.7; tested v2.5.1) | Session / Job | Permission mode | `--auto` flag | Technical |
| OpenCode (image pins 2.6.7; tested v2.5.1) | Job | Provider and model | Provisioned provider credentials and model configuration | Credential |

:::note Antigravity onboarding cache
Antigravity stores onboarding flags in `~/.gemini/antigravity-cli/cache/onboarding.json` (`onboardingComplete`, `consumerOnboardingComplete`, `enterpriseOnboardingComplete`). `dataSharing` is written as `enableTelemetry` in `~/.gemini/antigravity-cli/settings.json`; without `engineTerms` a missing key becomes `false`. Settings of the Google account itself are not changed. Review the [Antigravity Terms of Service](https://antigravity.google/terms) and [Privacy Policy](https://policies.google.com/privacy).
:::

## Terms of service

A job has nobody who could answer a screen, so it always accepts the terms of its engine. A session accepts them with `spec.acceptTerms`. The field is mandatory and `true` by default; in the console it is the checkbox **Accept Terms of Service**. With `false`, an Antigravity session does not start and reports `EngineSetupRequired`. Claude Code and OpenCode show no terms screen of their own.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: release-retro
spec:
  agentRef:
    name: antigravity
  project: web-app
  model: opencode/big-pickle
  acceptTerms: true
```

## Data sharing

`engineTerms.dataSharing` on an Agent or AgentTemplate allows Antigravity to share usage data with its provider. It is `false` by default; the value of the Agent wins over the template.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: antigravity
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  engine: antigravity
  engineTerms:
    dataSharing: false
```

## Monitor setup status

When the agent reports its setup state, the operator mirrors it to the `EngineSetupRequired` condition on the Agent:

| Reported state | Condition status | Reason | Meaning |
| --- | --- | --- | --- |
| `ready` | `False` | `Ready` | Setup is complete and the engine can start headlessly. |
| `required` | `True` | `SetupRequired` | A session did not accept the terms. |
| `blocked` | `True` | `SetupBlocked` | The engine stopped at an unrecognized interactive screen. |
| *(omitted)* | *(removed)* | — | Older agent version does not report setup state. |

When `EngineSetupRequired` is `True`, the console highlights it in the alert banner on the Agent detail page and in the Conditions panel.

## Unknown startup screens

A session whose engine still shows a start screen 60 seconds after its start changes to `start_blocked`. Claude Code tells itself when it is past its start screens; for Antigravity and OpenCode a selection menu in the terminal counts. The last lines of the terminal, without control characters and secrets, are recorded in the session status, logged once and reported on the Agent (condition `EngineSetupRequired`, reason `SetupBlocked`). The session returns to `running` as soon as the screen is answered.
