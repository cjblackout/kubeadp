---
slug: /features/plugins
sidebar_position: 3
title: Plugins
description: Extend your Agents with OpenCode plugins, declared declaratively and installed at pod startup
---

# Plugins

OpenCode plugins are TypeScript functions that extend Agent capabilities through 17+ hook points: custom tools, auth providers, message/tool interception, event handling, system prompt transformation, and more. kubeadp supports declaring plugins directly on the Agent spec.

The controller creates a **plugin-init** init container that runs `npm install` to download plugins and their dependencies into a shared `/plugins` volume. OpenCode loads them via `file://` paths from `/plugins/node_modules/` — the executor container does not need npm installed.

Plugins are semantically different from Skills and Contexts:
- **Contexts** provide knowledge ("what the agent knows")
- **Skills** provide capabilities ("what the agent can do")
- **Plugins** provide deep customization ("how the agent behaves")

## Basic Usage

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: my-agent
spec:
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  plugins:
    - name: "cc-safety-net"
    - name: "@nicholasgriffintn/opencode-plugin-otel"
      options:
        endpoint: "http://otel-collector:4318"
```

The `name` field is the npm package specifier. Version pinning is supported:

```yaml
plugins:
  - name: "cc-safety-net@0.8.2"          # specific version
  - name: "@aexol/opencode-tui@^1.0.0"   # version range
```

## Plugin with Options

Use the `options` field to pass configuration to the plugin. Options are arbitrary JSON objects — each plugin defines its own schema:

```yaml
plugins:
  - name: "@nicholasgriffintn/opencode-plugin-otel"
    options:
      endpoint: "http://otel-collector:4318"
      verbose: true
      serviceName: "my-agent"
```

This generates the following in the OpenCode config:

```yaml
plugin:
  - - "file:///plugins/node_modules/@nicholasgriffintn/opencode-plugin-otel"
    - endpoint: "http://otel-collector:4318"
      verbose: true
      serviceName: "my-agent"
```

## Plugin Credentials

Plugins that need credentials (API keys, tokens) should use `spec.credentials` to inject them as environment variables:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: slack-agent
spec:
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  plugins:
    - name: "@kubeadp/opencode-slack-plugin"
  credentials:
    - name: slack-bot-token
      secretRef:
        name: slack-credentials
        key: bot-token
      env: "SLACK_BOT_TOKEN"
    - name: slack-signing-secret
      secretRef:
        name: slack-credentials
        key: signing-secret
      env: "SLACK_SIGNING_SECRET"
    - name: slack-app-token
      secretRef:
        name: slack-credentials
        key: app-token
      env: "SLACK_APP_TOKEN"
```

## How It Works

1. The controller creates a **plugin-init** init container that runs `npm install` with all declared plugin packages
2. Packages and their dependencies are installed into `/plugins/node_modules/` (an emptyDir volume)
3. The executor container mounts `/plugins` as read-only — no npm needed at runtime
4. The controller merges `spec.plugins` into the OpenCode configuration's `plugin` array using `file:///plugins/node_modules/<package>` paths
5. Plugins without options become string entries: `"file:///plugins/node_modules/<package>"`
6. Plugins with options become tuple entries: `["file:///plugins/node_modules/<package>", { ...options }]`
7. If `spec.config` already contains a `plugin` array, new plugins are appended (deduplicated by name)

## Plugins in Templates

Plugins can be defined in AgentTemplates and inherited by Agents. Agent-level plugins replace template-level plugins (same merge strategy as contexts and skills):

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: AgentTemplate
metadata:
  name: base-template
spec:
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  plugins:
    - name: "@nicholasgriffintn/opencode-plugin-otel"
      options:
        endpoint: "http://otel-collector:4318"
    - name: "cc-safety-net"
```

## Plugin Targets: Server vs TUI

OpenCode has two plugin runtimes. The `target` field controls which runtime loads the plugin:

| Target | Runtime | Config File | Use Case |
|--------|---------|-------------|----------|
| `server` (default) | `opencode serve` | `opencode.json` | Backend hooks: tools, auth, events, message interception |
| `tui` | Interactive TUI | `tui.json` | Terminal UI: custom commands, themes, UI slots |

```yaml
plugins:
  # Server plugin (default) — runs in the background
  - name: "cc-safety-net"
  
  # TUI plugin — runs when users attach interactively
  - name: "plugin-gentleman"
    target: tui
```

TUI plugins are loaded when users interact with the Agent via an interactive session (`kubeadp-cli agent attach`, which opens a shell in the agent's server pod, or the web terminal). The controller generates a separate `tui.json` and sets the `OPENCODE_TUI_CONFIG` environment variable.

## Example: Safety Net (server plugin)

[cc-safety-net](https://github.com/kenryu42/claude-code-safety-net) intercepts destructive commands via the `tool.execute.before` hook. It blocks operations like `git reset --hard`, `git push --force`, `rm -rf /`, `git checkout -- .` (discard all changes), and `git clean -fdx` (remove untracked files). It understands shell wrappers (`bash -c '...'`), sudo, and piped commands.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: safe-agent
spec:
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  plugins:
    - name: "cc-safety-net"
  config:
    model: anthropic/claude-sonnet-4-20250514
```

The controller installs the plugin via `npm install` in the plugin-init container and merges the plugin path into the generated config:

```yaml
model: anthropic/claude-sonnet-4-20250514
plugin:
  - "file:///plugins/node_modules/cc-safety-net"
```

Any job that tries to execute a destructive command is blocked.

### Strict Mode

For higher security, configure the plugin with environment variables via `spec.credentials`:

```yaml
spec:
  plugins:
    - name: "cc-safety-net"
  credentials:
    - name: safety-net-strict
      secretRef:
        name: safety-net-config
        key: strict
      env: "SAFETY_NET_STRICT"
```

| Variable | Effect |
|----------|--------|
| `SAFETY_NET_STRICT=1` | Fail-closed on unparseable commands |
| `SAFETY_NET_PARANOID=1` | Enable all paranoid checks |
| `SAFETY_NET_PARANOID_RM=1` | Block non-temp `rm -rf` even within cwd |

## Example: Gentleman (TUI plugin)

[plugin-gentleman](https://github.com/IrrealV/plugin-gentleman) is a TUI plugin that shows an animated ASCII mascot during busy states for interactive sessions. TUI plugins have no effect on headless worker operation.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: interactive-agent
spec:
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  plugins:
    - name: "plugin-gentleman"
      target: tui
  config:
    model: anthropic/claude-sonnet-4-20250514
```

The controller installs the plugin via npm and generates a separate TUI config, then sets `OPENCODE_TUI_CONFIG=/tools/tui.json` on the Agent container.

## Combining Server and TUI Plugins

The real power is combining both targets on a single Agent:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: production-agent
spec:
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  plugins:
    # Server plugins — always running in opencode serve
    - name: "cc-safety-net"
    - name: "@nicholasgriffintn/opencode-plugin-otel"
      options:
        endpoint: "http://otel-collector:4318"

    # TUI plugins — loaded during interactive attach sessions
    - name: "plugin-gentleman"
      target: tui

  config:
    model: anthropic/claude-sonnet-4-20250514
```

This produces:

- Server config with `cc-safety-net` and the OTel plugin (`file://` paths)
- TUI config with `plugin-gentleman` (`file://` path)
- `OPENCODE_CONFIG` and `OPENCODE_TUI_CONFIG` environment variables set automatically

## Verifying Plugins Work

### Verifying Server Plugins

To verify a server plugin like `cc-safety-net` is loaded and working, create a Job that asks the agent to execute a command the plugin should block:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: test-safety-net
spec:
  agentRef:
    name: safe-agent
  prompt: "Run git reset --hard in the workspace"
```

If `cc-safety-net` is working, the agent reports the command was blocked:

```
BLOCKED by Safety Net
Reason: git reset --hard destroys all uncommitted changes permanently.
        Use 'git stash' first.
Command: git reset --hard
If this operation is truly needed, ask the user for explicit permission
and have them run the command manually.
```

You can also verify the plugin configuration was injected by inspecting the pod:

```bash
# Check the plugin-init container installed packages successfully
kubectl logs -n <namespace> <pod-name> -c plugin-init

# Verify the config contains the plugin path
kubectl exec -n <namespace> <pod-name> -c kubeadp-agent -- cat /tools/opencode.json
# Should contain the plugin path: file:///plugins/node_modules/cc-safety-net

# Verify the package exists in the shared volume
kubectl exec -n <namespace> <pod-name> -c kubeadp-agent -- ls /plugins/node_modules/cc-safety-net/
```

### Verifying TUI Plugins

TUI plugins are active during interactive sessions. Attach to the agent and observe the plugin's effect:

```bash
kubeadp-cli agent attach <agent-name> -n <namespace>
```

For `plugin-gentleman`, you should see an animated ASCII mascot during busy states. You can also verify the TUI config:

```bash
kubectl exec -n <namespace> <pod-name> -c kubeadp-agent -- cat /tools/tui.json
# Should contain the plugin path: file:///plugins/node_modules/plugin-gentleman
```

## Field Reference

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `name` | string | (required) | npm package specifier (e.g., `cc-safety-net`, `@org/plugin@^1.0.0`) |
| `target` | string | `server` | Plugin runtime: `server` or `tui` |
| `options` | object | - | Arbitrary JSON object passed to the plugin |

## Community Plugins

OpenCode has 60+ community plugins. Some popular ones for kubeadp:

| Plugin | npm Package | Description |
|--------|-------------|-------------|
| Safety Net | `cc-safety-net` | Intercepts dangerous git/filesystem commands |
| OpenTelemetry | `@nicholasgriffintn/opencode-plugin-otel` | OpenTelemetry telemetry (traces, metrics) |
| Gentleman | `plugin-gentleman` | Animated ASCII mascot during busy states (TUI) |
| Memory | `@anthropics/agent-memory` | Persistent memory across sessions |
| Context Pruning | `opencode-dcp` | Optimize token consumption |
