---
title: Engines and models
description: "Sign in Antigravity, Claude Code, and OpenCode through the console Auth tab or Secrets, manage terms, data sharing, and models."
sidebar_position: 7
---

# Engines and models

Every Agent runs one execution engine set with `spec.engine` (`opencode`, `antigravity`, or `claude-code`). Jobs and AgentSessions inherit the engine of their Agent, so you create separate Agents when you want to offer multiple engines. Without credentials, an Agent starts but cannot run model calls until you sign it in.

## Supported engines

| Engine | `spec.engine` | Methods in the **Auth** tab | Sign-in from a Secret |
| --- | --- | --- | --- |
| OpenCode | `opencode` (default) | Per provider: API key or the login of the provider | The variable of the provider, for example `ANTHROPIC_API_KEY`, `OPENAI_API_KEY` |
| Claude Code | `claude-code` | OAuth (Claude Subscription), OAuth (Anthropic Console), API Key | `CLAUDE_CODE_OAUTH_TOKEN`, created with `claude setup-token` |
| Antigravity | `antigravity` | OAuth (Google), API Key (Gemini) | Not available: sign in on the **Auth** tab |

Every kubeadp release contains one fixed version of each engine, named in its [release notes](https://github.com/cjblackout/kubeadp/releases). The engines do not update themselves; a new version comes with a new agent image.

OpenCode also takes its own configuration in `spec.config` or `spec.configRef`, for example for a model server of your own.

## Sign in through the console

Use the **Auth** tab for Antigravity, for a personal subscription, or to try an engine quickly. The sign-in is stored in the `sessions` volume of the Agent, so enable [persistence](./storage-and-cleanup.md) first: without it, the sign-in is lost with the next pod.

1. Open **Agents**, select the Agent and open the **Auth** tab.
2. Choose the provider and the method.
3. With an API key: paste the key and save.
4. With OAuth: start the sign-in, open the link, sign in at the provider, copy the code you are given and submit it on the tab.
5. The provider is now shown as signed in; `status.worker.auth` of the Agent reports the same. If a sign-in was interrupted, cancel it and start again. A refused code ends the sign-in: start it again and use the new link.

## Sign in with a Kubernetes Secret

Use a Secret when Agents are managed in Git or created often. It works for OpenCode and Claude Code.

1. Create a Secret in the Agent's namespace containing the API key:

   ```bash
   kubectl create secret generic ai-credentials -n platform \
     --from-literal=ANTHROPIC_API_KEY=sk-ant-...
   ```

   You see `secret/ai-credentials created`.

2. Attach it with `spec.credentials` on the `Agent` (or `AgentTemplate`):

   ```yaml
   apiVersion: kubeadp.io/v1alpha1
   kind: Agent
   metadata:
     name: my-agent
     namespace: platform
   spec:
     teamRef:
       name: platform
     projects:
       - name: web-app
     engine: opencode
     credentials:
       - name: provider-key
         env: ANTHROPIC_API_KEY
         secretRef:
           name: ai-credentials
           key: ANTHROPIC_API_KEY
   ```

For **Claude Code**, generate a token with `claude setup-token`, store it in a Secret under key `CLAUDE_CODE_OAUTH_TOKEN`, and reference it the same way with `env: CLAUDE_CODE_OAUTH_TOKEN`.

Never place API keys inline in `spec.config`. For your own OpenAI-compatible server, see [Use your own model server](../recipes/own-model-server.md).

## When credentials expire

Every Agent has a single sign-in per engine; Sessions and Jobs hold only copies of it. A daemon-level sync loop keeps the Agent's sign-in and all running Sessions and Jobs aligned within a few seconds without reading unchanged files. A failed renewal, empty file, expired copy, or transient read error never overwrites or removes the Agent's sign-in.

An expired access token accompanied by a valid refresh token is normal — an idle engine renews it on its next request and is not restarted. If several Sessions renew at the same time, the newest valid renewal wins and every other Session receives it.

When a Session records a structured authentication error (or the Agent has no sign-in at all), the Session reports `EngineSignedOut=True` (`NotSignedIn`) and shows a **Signed out** badge in the console. After you sign in again on the **Auth** tab of the Agent, a signed-out Claude Code Session restarts by itself once it is idle and resumes its conversation when one of these is true:

- It recorded an authentication error.
- Its Remote Control went off after it was on and stayed off for 30 seconds. A Session nobody writes to records no error when it loses its sign-in, so its state can stay healthy until then.

A Session restarts at most once per new sign-in. Healthy Sessions and Sessions that renewed themselves are not restarted. An Antigravity Session waits at the sign-in screen of the program while the Agent is signed out. It is reported as signed out and restarts by itself once the Agent has a sign-in.

Signing out on the **Auth** tab removes the sign-in from the Agent and from all of its Session and Job copies.

## How models appear in the model list

Each running Agent queries its engine for available models and publishes them to `status.worker.models`, which populates the dashboard model picker and `kubeadp-cli agent models <agent>`. Every new `Job`, `CronJob` template, and `AgentSession` requires `spec.model`. Custom models configured in OpenCode `spec.config` appear after the Agent restarts with the updated config.

## Terms of service and data sharing

Jobs always accept their engine's terms automatically because no user is present. Sessions use `AgentSession.spec.acceptTerms` (default `true`); setting `false` on an Antigravity session blocks startup with `EngineSetupRequired=True` (`SetupRequired`). Usage data sharing is off by default; set `spec.engineTerms.dataSharing: true` on an Agent or template to enable Antigravity telemetry.

If an engine stalls at an unrecognized interactive screen for 60 seconds, the session enters `start_blocked` and the Agent sets `EngineSetupRequired=True` (`SetupBlocked`).

## Compaction

Long conversations are summarized automatically. Which settings each engine supports is described in [Compaction](./compaction.md).

## Limits

- Engine selection applies to the whole Agent; Jobs and AgentSessions cannot switch engines.
- `spec.config` and `spec.configRef` are mutually exclusive after template merging.

## Related pages

- [Manage Agents](./agents.md)
- [Templates and defaults](./templates-and-defaults.md)
- [Conditions and reasons](../reference/conditions-and-reasons.md)
- [Use your own model server](../recipes/own-model-server.md)
