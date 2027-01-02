---
title: Sandbox and pod security
description: "Configure pod security contexts, gVisor/seccomp, and understand what the per-run sandbox isolates and allows."
sidebar_position: 11
---

# Sandbox and pod security

kubeadp isolates workloads at two layers: Kubernetes pod security for the Agent pod itself, and a sandbox per run that restricts what a Job or AgentSession sees inside the pod. Every Job runs in this sandbox; it cannot be turned off, and no Job starts when it is unavailable. Sessions run in it by default. A session with `sandbox: false` works as the user of the Agent and can read the files of other runs, so turn it off only on an Agent that hosts nothing else.

## What the sandbox protects and what it does not

Sandboxed runs get a private `/tmp` and `HOME` and see only read-only system roots (`/usr`, `/lib`, `/bin`, `/sbin`, `/etc`, `/opt/tools`, and on OpenCode Agents the prebaked dependency tree `/opt/opencode-deps`), context mounts, `/skills`, `/plugins`, `/tools`, their own worktree, the home of the Agent (read-only, except for shared caches), and their own per-run credential or access directory (`0700`/`0600`).

The `/opt/opencode-deps` grant is what makes the OpenCode first start fast: the worker links the config dir's `node_modules` into the tree the agent image ships instead of copying it, so the engine resolves `@opencode/plugin` from it without a first-start install, and an updated image reaches the Agent without a reinstall. A read-only path that does not exist on the node (the tree on images that do not ship it) is skipped with a note and does not fail the start.

Inside a sandboxed run:

- Programs cannot mount filesystems, create namespaces, trace other processes, or use `bpf`, `io_uring`, kernel keys, or kernel modules.
- Processes run without Linux capabilities, capped at `4096` processes/threads per user and `65536` open files per process.
- Tools that require their own sandbox or tracing (`strace`, debuggers, `unshare`, `bwrap`, rootless containers) do not work inside a run.
- Git host tokens are never added to the sandbox environment allow-list.

The sandbox does not restrict the network: a run reaches whatever the Agent pod reaches. Limit it with a NetworkPolicy (see [Network](./network.md)). The sandbox is also **not** a VM boundary; use `runtimeClassName: gvisor` or separate Agent pods per team when you need stronger kernel isolation.

The setting named `sandbox` means different things for the two:

| Workload | Sandbox of kubeadp | What the field `sandbox` changes | Default of the field |
| --- | --- | --- | --- |
| Job | Always on | `Job.spec.sandbox` or `KubeadpConfig.spec.jobDefaults.sandbox` adds the sandbox of the engine itself (Antigravity) inside the one of kubeadp | `false` |
| AgentSession | On unless turned off | `AgentSession.spec.sandbox` or `Agent.spec.sessions.supervisor.defaultSandbox` turns the sandbox of kubeadp on or off | `true` |

## The ssh client configuration

A sandboxed run maps its user 1:1 into its own user namespace, so root-owned system files appear to belong to another user. OpenSSH accepts system configuration only from root or from the calling user, and would refuse the configuration of the pod with "Bad owner or permissions". The sandbox therefore shows the run a read-only copy owned by the user of the run in place of the original (`/etc/ssh/ssh_config` and `/etc/ssh/ssh_config.d`), made fresh at every start of the run.

- Only client configuration is copied: host keys, private keys, and daemon configuration are never shown to a run.
- Configuration mounted into the Agent pod (for example a ConfigMap volume at `/etc/ssh/ssh_config.d`) appears in the run as plain files, and a changed mount appears at the next start of the run.
- A run cannot change the copy.
- A source file that cannot be read does not stop the run: the run starts without it, and the warning names the file.

## Configure pod security and gVisor

Controller, server, and tracker-bridge pods run hardened by default (`runAsNonRoot: true`, `allowPrivilegeEscalation: false`, `readOnlyRootFilesystem: true`, `capabilities.drop: [ALL]`, `seccompProfile.type: RuntimeDefault`).

On gVisor (`runsc` with OCI seccomp enabled), `RuntimeDefault` blocks the user namespaces the sandbox needs, causing `SandboxReady=False`. Set `seccompProfile.type: Unconfined` and repeat `allowPrivilegeEscalation: false` and `capabilities.drop: ["ALL"]`, because `securityContext` replaces the default as a whole:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: gvisor-agent
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  podSpec:
    runtimeClassName: gvisor
    securityContext:
      allowPrivilegeEscalation: false
      capabilities:
        drop: ["ALL"]
      seccompProfile:
        type: Unconfined
```

After applying, verify `SandboxReady=True` on the Agent. Extra mounts outside visible roots (especially under `/tmp`) and non-allow-listed environment variables are reported on `MountsVisible=False`.

## Kata Containers

Set `podSpec.runtimeClassName` to the RuntimeClass of Kata on your cluster. Each Agent pod then runs in its own virtual machine. The CPU and memory limits of the pod are the size of this machine: with a CPU limit of less than `1`, its start can take longer than Kata waits (10 seconds). The pod then stays in `ContainerCreating`, and its events contain the text "failed to connect to Vsock". Use a CPU limit of at least `1` and a memory limit that fits the engine, for example `1Gi`.

## Common `podSpec` settings

| Setting | Default | Situation to change it |
| --- | --- | --- |
| `podSpec.resources` | Unset (memory `1Gi` request / `4Gi` limit; no CPU default) | Prevent noisy-neighbor OOM kills or CPU throttling during builds. |
| `podSpec.runtimeClassName` | Unset (cluster default runtime) | Add stronger isolation (`gvisor`) for Agent pods. |
| `podSpec.securityContext` | Unset (`allowPrivilegeEscalation: false`, drop `ALL`, `RuntimeDefault` seccomp) | Adjust container `runAsUser`, capabilities, or gVisor `seccompProfile`. |
| `podSpec.podSecurityContext` | Unset | Set pod-level `fsGroup`, `runAsNonRoot`, or `seccompProfile`. |
| `podSpec.scheduling` | Unset (default scheduler placement) | Place Agents on dedicated nodes using `nodeSelector`, `tolerations`, or `affinity`. |
| `podSpec.extraVolumes` / `extraVolumeMounts` | Empty (controller mounts only) | Mount extra tools or caches (check `MountsVisible`). |
| `podSpec.extraEnv` | Empty (controller env only) | Pass non-secret configuration variables into the Agent container. |
| `podSpec.systemContainers` | Unset (default init/sidecar config) | Tune `extraEnv` or `extraVolumeMounts` on `contextInit`, `repoSync`, or `pluginInit`. |

## Limits

- `podSpec` scalar blocks (`resources`, `runtimeClassName`, `securityContext`, `podSecurityContext`, `lifecycle`, `affinity`) take the first non-nil block (`Agent > Template > KubeadpConfig`).

## Related pages

- [Templates and defaults](./templates-and-defaults.md)
- [Run access](./run-access.md)
- [Docker in Docker](../recipes/docker-in-docker.md)
- [Conditions and reasons](../reference/conditions-and-reasons.md)
