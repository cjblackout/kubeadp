# Git Sync (repo-sync)

Git contexts are cloned when the Agent pod starts and, with `sync.enabled`, kept current while it runs. This enables GitOps workflows where pushing to Git updates what the Agent sees, without restarting the pod.

## How it works

- An init container (`git-init`) clones every Git context before the server starts.
- A `repo-sync` sidecar (`kubeadp-agent repo-sync --loop`) then fetches each repository on its own period and updates the checkout in place. There is no `git-sync` container.
- The controller renders the sidecar's configuration from the Agent's Git contexts into the ConfigMap `<agent>-repo-sync`, mounted at `/etc/kubeadp-agent/repo-sync.toml`. When the configuration changes, the pod template hash changes and the Deployment rolls.
- The Git token comes from the context's `secretRef` (exposed to the sidecar as `KUBEADP_REPO_SYNC_TOKEN`); the sidecar only reads, it never pushes.
- Contexts with `sync.enabled: false` are refreshed once a day.

## Configuration

```yaml
spec:
  contexts:
  - name: team-prompts
    type: Git
    git:
      repository: https://github.com/org/prompts.git
      ref: main
      sync:
        enabled: true
        interval: 5m        # default 5m, minimum 30s
        policy: HotReload   # default
    mountPath: prompts/
```

| Field | Meaning |
|-------|---------|
| `sync.enabled` | Fetch periodically while the pod runs |
| `sync.interval` | Fetch period (default 5m, minimum 30s) |
| `sync.policy` | `HotReload` (default). `Rollout` is accepted for compatibility with older manifests and behaves the same |

Environment and volume overrides for the sidecar are set under `podSpec.systemContainers.repoSync` (see [Pod configuration](pod-configuration.md)).

## Orchestrator Agents

An orchestrator Agent (`spec.role: orchestrator`) uses the same sidecar for the repositories of its sessions; see [Agent roles](agent-roles.md).
