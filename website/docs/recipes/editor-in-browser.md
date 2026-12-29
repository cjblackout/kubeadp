---
title: Editor in the browser
description: Run code-server (VS Code) inside an Agent pod and expose it with extraPorts.
---

To inspect and edit an Agent's workspace from a browser, install `code-server` in a custom `kubeadp-agent` image and expose its port with `spec.extraPorts`.

## 1. Build a custom image with code-server

```dockerfile
FROM ghcr.io/cjblackout/kubeadp-agent:2026.12.2

USER root
RUN curl -fsSL https://code-server.dev/install.sh | sh

RUN cat > /usr/local/bin/start-code-server.sh << 'EOF'
#!/bin/bash
if ! pgrep -x code-server > /dev/null 2>&1; then
  code-server \
    --bind-addr 0.0.0.0:8080 \
    --auth none \
    --disable-telemetry \
    --disable-workspace-trust \
    --user-data-dir /tmp/.vscode-server \
    &>/tmp/code-server.log &
fi
EOF
RUN chmod +x /usr/local/bin/start-code-server.sh \
    && echo 'export PATH="/tools:$PATH"' > /etc/profile.d/tools-path.sh \
    && echo '/usr/local/bin/start-code-server.sh' >> /etc/bash.bashrc

USER 1000:0
WORKDIR /workspace
```

:::warning Access and workspace visibility
`code-server` runs as the Agent user (`1000:0`), so it can read and edit **all** worktrees and repositories inside `/workspace`. With `--auth none`, anyone who can reach port `8080` on the Service or pod gets full access without a password. Keep it behind `kubectl port-forward` or strict `NetworkPolicy`, or use `--auth password` with `PASSWORD` injected from a Secret via `spec.credentials`.
:::

## 2. Expose the port on the Agent

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: dev-editor
  namespace: demo
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  kubeadpImage: registry.example.org/kubeadp-agent-vscode:2026.12.2
  workspaceDir: /workspace
  port: 4096
  extraPorts:
    - name: vscode
      port: 8080
```

## 3. Start the editor and open it

Because the script is hooked into `/etc/bash.bashrc`, `code-server` starts the first time you open a shell in the Agent pod:

```bash
kubeadp-cli agent attach dev-editor -n demo
```

Then forward the port and open `http://localhost:8080` in your browser:

```bash
kubectl port-forward -n demo svc/dev-editor 8080:8080
```

## Related pages

- [Agents](../operator-guide/agents.md) — custom images and extra ports.
- [Skills, MCP servers, and credentials](../user-guide/skills-mcp-credentials.md) — inject `PASSWORD` from a Secret.
