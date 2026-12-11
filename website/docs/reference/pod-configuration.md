---
title: "Pod configuration"
sidebar_position: 3
slug: /features/pod-configuration
description: Security context, scheduling, extra ports, environment variables, and system containers for Agent pods.
---

# Pod configuration

The `podSpec` field customizes the Pod that runs an Agent: security context, scheduling, additional ports, extra environment variables and per-container-type overrides. This page covers each area with working examples.

## Table of contents

- [Pod security](#pod-security)
- [Advanced pod settings](#advanced-pod-settings)
- [Extra ports](#extra-ports)
- [Extra environment variables](#extra-environment-variables)
- [Per-container-type overrides](#per-container-type-overrides)
- [Merge strategy with AgentTemplate](#merge-strategy-with-agenttemplate)

## Pod security

kubeadp applies a restricted security context by default to all agent containers, following the Kubernetes Pod Security Standards (Restricted profile).

### Default security context

When no `securityContext` is specified in `podSpec`, the controller applies these defaults to all containers (init containers and the worker container):

- `allowPrivilegeEscalation: false`
- `capabilities: drop: ["ALL"]`
- `seccompProfile: type: RuntimeDefault`

These defaults align with the Kubernetes Restricted Pod Security Standard and are suitable for most workloads.

### Custom container security context

Override the default security context for tighter or workload-specific settings using `podSpec.securityContext`:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: hardened-agent
spec:
  profile: "Security-hardened agent with strict container settings"
  executorImage: ghcr.io/cjblackout/kubeadp-devbox:latest
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  podSpec:
    securityContext:
      runAsNonRoot: true
      allowPrivilegeEscalation: false
      readOnlyRootFilesystem: true
      capabilities:
        drop:
          - ALL
      seccompProfile:
        type: RuntimeDefault
```

:::note
When using `readOnlyRootFilesystem: true`, ensure the agent image supports it. You may need to use `emptyDir` volumes for writable paths (for example `/tmp`, `/home/agent`).
:::

### Pod-level security context

Use `podSpec.podSecurityContext` to configure security attributes that apply to the entire Pod (all containers):

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: uid-agent
spec:
  profile: "Agent running as specific user and group"
  executorImage: ghcr.io/cjblackout/kubeadp-devbox:latest
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  podSpec:
    podSecurityContext:
      runAsUser: 1000
      runAsGroup: 1000
      fsGroup: 1000
```

`podSecurityContext` is useful for:

- Enforcing a specific UID/GID for all containers
- Setting `fsGroup` for shared volume permissions
- Meeting namespace-level Pod Security Admission requirements

## Advanced pod settings

Configure advanced Pod settings using `podSpec`:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: advanced-agent
spec:
  profile: "Advanced agent with gVisor isolation and GPU scheduling"
  executorImage: ghcr.io/cjblackout/kubeadp-devbox:latest
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  podSpec:
    # Labels for NetworkPolicy, monitoring, etc.
    labels:
      network-policy: agent-restricted
    # Enhanced isolation with gVisor or Kata
    runtimeClassName: gvisor
    # Scheduling configuration
    scheduling:
      nodeSelector:
        node-type: ai-workload
      tolerations:
        - key: "dedicated"
          operator: "Equal"
          value: "ai-workload"
          effect: "NoSchedule"
```

## Extra ports

Expose additional ports on the Agent's Service and Deployment using `extraPorts`. This is useful for [Docker-in-Docker](../guides/docker-in-docker.md) scenarios where containers inside the agent need to be accessible from outside — for example, web application UIs, VS Code server, or database ports.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: dev-agent
spec:
  profile: "Development agent with extra port exposure"
  executorImage: ghcr.io/cjblackout/kubeadp-devbox:latest
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  port: 4096
  extraPorts:
    - name: webapp
      port: 3000
    - name: vscode
      port: 8080
    - name: postgres
      port: 5432
      protocol: TCP
```

Each extra port is added to both the Deployment's container ports and the Agent's ClusterIP Service. Access them via:

```bash
# Port-forward individual ports
kubectl port-forward svc/dev-agent 3000:3000 8080:8080

# Open in browser
# http://localhost:3000 (webapp)
# http://localhost:8080 (vscode)
```

`extraPorts` can also be defined on an `AgentTemplate`. When an Agent references a template, the Agent's `extraPorts` replaces the template's list (same merge strategy as `credentials` and `contexts`).

## Extra environment variables

Inject custom environment variables into agent pod containers using `podSpec.extraEnv` (all containers) or `podSpec.systemContainers` (per-container-type targeting).

### Global extra env (all containers)

`podSpec.extraEnv` injects env vars into **every container** in the pod — all init containers and the executor container. These are appended after controller-managed env vars, so they can override controller defaults when necessary.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: corp-agent
spec:
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  podSpec:
    extraEnv:
      # Plain value
      - name: CORPORATE_REGISTRY
        value: registry.corp.example.com
      # From a Secret key
      - name: NPM_TOKEN
        valueFrom:
          secretKeyRef:
            name: npm-credentials
            key: token
      # From a ConfigMap key
      - name: ENVIRONMENT
        valueFrom:
          configMapKeyRef:
            name: cluster-config
            key: environment
```

### Variables for the job process: extraEnv and envAllow

An environment variable set with `podSpec.extraEnv` is in the **worker's** environment. A job runs in a sandbox that starts from a filtered environment, so the variable only reaches the job process when its name is on the sandbox allow-list as well.

Since this release the names of the variables you set with `podSpec.extraEnv` are added to the sandbox allow-list **automatically** — you no longer need to repeat them in `worker.sandbox.envAllow`:

```yaml
spec:
  podSpec:
    extraEnv:
      - name: A2A_PEERS
        value: orchestrator.team.svc
```

Use `worker.sandbox.envAllow` only for names that are **not** set as pod environment variables on the Agent, for example variables injected by some other mechanism (a secret store, an admission webhook or an `envFrom` shorthand for many sibling agents):

```yaml
spec:
  podSpec:
    extraEnv:
      - name: A2A_PEERS
        value: orchestrator.team.svc
  worker:
    sandbox:
      envAllow: [SOMETHING_ELSE]   # names or trailing-star patterns such as MY_*
```

`OPENCODE_*`, the names of `credentials` with an `env` and the proxy variables of `spec.proxy` are allowed without listing them. Variables whose names or values match the kubeadp-internal secret allow-list (for example `KUBEADP_API_TOKEN*`, `KUBEADP_GIT_*`, opencode passwords, or values pointing at kubeadp's own token files) are never passed to jobs, even when set through `podSpec.extraEnv`. Git tokens of Git contexts are never passed to jobs. The job's `HOME` is not the pod's: with `persistence.sessions` it is `/data/sessions/home` on the sessions volume and without it `/tmp` (ephemeral), so tools that read configuration from `$HOME` (or from a variable such as `VJA_CONFIGDIR`) need the variable above or a file in the project.

## Per-container-type overrides

`podSpec.systemContainers` provides fine-grained control over specific kubeadp-managed containers. Use this when you need different env vars or volume mounts on specific container types.

Available container targets:

| Field | Container | Role |
|-------|-----------|------|
| `openCodeInit` | `kubeadp-init` | Copies `kubeadp-agent`, `kubeadp-cli` and `opencode` from `kubeadpImage` to `/tools` |
| `contextInit` | `context-init` | Copies ConfigMap content into workspace |
| `gitInit` | `git-init-*` | Clones Git repositories (all git-init containers) |
| `repoSync` | `repo-sync` | Init container and sidecar that clone and periodically sync Git contexts |
| `pluginInit` | `plugin-init` | Installs OpenCode plugins via npm |

### OpenShift SCC compatibility fix

On OpenShift with `restricted-v2` SCC, containers run with random UIDs that have no writable home directory in `/etc/passwd`. This caused `git-init` containers to crash with `"failed to setup authentication: exit status 255"` when trying to write `~/.gitconfig`.

kubeadp automatically sets `HOME=/tmp` and `SHELL=/bin/bash` on `git-init` and `repo-sync` containers (the same fix already applied to the executor container since v0.1.0).

If you are running an older version or a custom system image, apply the fix via `podSpec.systemContainers`:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: AgentTemplate
metadata:
  name: ocp-base
spec:
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  podSpec:
    systemContainers:
      gitInit:
        extraEnv:
          - name: HOME
            value: /tmp
      repoSync:
        extraEnv:
          - name: HOME
            value: /tmp
```

### Passwd entry for the job user

kubeadp sets `HOME` and `SHELL` on the worker and job containers for random-UID compatibility (see above), but it deliberately does **not** inject an entry into `/etc/passwd`: the job sandbox mounts `/etc` read-only and the processes run as a non-root UID, so a missing entry cannot be fixed at runtime. Tools that need to resolve the current user — `ssh`, `git` over SSH, `getent passwd`, `id` in some images, or any process that calls `getpwuid` — fail when the UID the pod runs as has no passwd entry.

Every executor image must therefore ship a passwd entry for the UID the pod runs as. The first-party images already do:

```dockerfile
# devbox (agents/devbox/Dockerfile)
RUN useradd --no-create-home --uid 1000 --gid 0 --home-dir /tmp --shell /bin/bash agent \
    && getent passwd 1000
```

For a custom executor image, add the equivalent line for the UID your pods run as and verify it with `getent passwd <uid>`. When your image bakes an entry for one UID, pin the pod to that UID with `podSpec.podSecurityContext` so the entry always matches:

```yaml
spec:
  executorImage: registry.example.com/my-executor:latest
  podSpec:
    podSecurityContext:
      runAsUser: 1000
      runAsGroup: 0
```

### Mounting corporate CA bundles into Git containers

If your GitLab/GitHub uses a private CA that is not covered by `caBundle` (for example a different CA per container type), mount it specifically into git containers:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: corp-git-agent
spec:
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  podSpec:
    extraVolumes:
      - name: corp-ca
        configMap:
          name: corp-ca-bundle
          items:
            - key: ca-certificates.crt
              path: tls.crt
    systemContainers:
      gitInit:
        extraEnv:
          - name: HOME
            value: /tmp
          - name: GIT_SSL_CAINFO
            value: /etc/ssl/corp/tls.crt
        extraVolumeMounts:
          - name: corp-ca
            mountPath: /etc/ssl/corp
            readOnly: true
      repoSync:
        extraEnv:
          - name: HOME
            value: /tmp
          - name: GIT_SSL_CAINFO
            value: /etc/ssl/corp/tls.crt
        extraVolumeMounts:
          - name: corp-ca
            mountPath: /etc/ssl/corp
            readOnly: true
    # Also mount on the executor if needed
    extraVolumeMounts:
      - name: corp-ca
        mountPath: /etc/ssl/corp
        readOnly: true
```

### Private npm registry for plugin init

Inject npm authentication only into the `plugin-init` container without exposing it to the executor:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: plugin-agent
spec:
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  plugins:
    - name: "@corp/opencode-plugin@1.0.0"
  podSpec:
    systemContainers:
      pluginInit:
        extraEnv:
          - name: NPM_TOKEN
            valueFrom:
              secretKeyRef:
                name: npm-credentials
                key: token
          - name: NPM_CONFIG_REGISTRY
            value: https://npm.corp.example.com
```

## Merge strategy with AgentTemplate

`extraEnv` and `systemContainers` live inside `podSpec`, which follows the same merge strategy as all other `podSpec` fields: **Agent wins entirely if it defines a `podSpec`**. If only the template defines `podSpec`, those values are inherited.

```yaml
# Template defines base systemContainers
apiVersion: kubeadp.io/v1alpha1
kind: AgentTemplate
metadata:
  name: ocp-base
spec:
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  podSpec:
    systemContainers:
      gitInit:
        extraEnv:
          - name: HOME
            value: /tmp

---
# Agent inherits the template's podSpec (including systemContainers)
# because Agent has no podSpec of its own
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: my-agent
spec:
  templateRef:
    name: ocp-base
  # No podSpec here — template's podSpec is inherited in full

---
# Agent overrides podSpec entirely — must repeat systemContainers if needed
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: my-agent-custom
spec:
  templateRef:
    name: ocp-base
  podSpec:
    resources:
      limits:
        memory: "8Gi"
    # Must re-declare systemContainers if template's values are still needed
    systemContainers:
      gitInit:
        extraEnv:
          - name: HOME
            value: /tmp
```
