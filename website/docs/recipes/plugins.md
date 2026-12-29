---
title: Plugins
description: Install npm-based OpenCode plugins on an Agent without adding npm to the agent image.
---

kubeadp installs OpenCode plugins with a `plugin-init` init container that runs `npm install` into a shared `/plugins` volume and registers each package in `/tools/opencode.json` as `file:///plugins/node_modules/<package>`. Use this recipe when you want OpenCode backend hooks or terminal UI extensions without adding `npm` to your Agent image. If you leave `spec.plugins` empty, OpenCode runs with its built-in capabilities only.

## Add plugins to an Agent

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: backend
  namespace: demo
spec:
  engine: opencode
  teamRef:
    name: platform
  projects:
    - name: web-app
  workspaceDir: /workspace
  plugins:
    - name: cc-safety-net@0.8.2
      target: server
    - name: "@aexol/opencode-tui@^1.0.0"
      target: tui
```

You can also declare shared `plugins` on a **Project** or **Template**; Agents inherit them automatically.

## Fields

| Field | Default | When to change it |
| --- | --- | --- |
| `name` | Required | npm package specifier (latest, pinned version, scoped package, or version range). |
| `target` | `server` | `server` loads backend hooks in `opencode serve`; `tui` loads terminal UI extensions in interactive sessions. |

## Limits

- `spec.plugins` applies to the **OpenCode** engine.
- Because `plugin-init` runs `npm install` at pod start, air-gapped clusters need an internal npm registry and proxy/CA settings configured on the Agent.

## Related pages

- [Skills, MCP servers, and credentials](../user-guide/skills-mcp-credentials.md) — add `SKILL.md` repositories and MCP servers.
- [Network](../operator-guide/network.md) — configure proxies and custom CA bundles for package registries.
- [Agents](../operator-guide/agents.md) — full Agent configuration.
