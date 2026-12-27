# Persistence & Lifecycle

## Persistence

By default, Agents use ephemeral storage ([EmptyDir](https://kubernetes.io/docs/concepts/storage/volumes/#emptydir) volumes). EmptyDir is a temporary volume that Kubernetes provides automatically — no configuration required. When the server pod restarts (due to crashes, node drains, or upgrades), all EmptyDir data is lost.

Persistence replaces EmptyDir with [PersistentVolumeClaims (PVCs)](https://kubernetes.io/docs/concepts/storage/persistent-volumes/), so data survives pod restarts. Session and workspace persistence are configured independently. See [Live Agents](live-agents.md) for the full overview.

:::info Kubernetes Storage Concepts
Kubernetes storage has three layers:

| Layer | What It Is | Who Manages It |
|-------|-----------|----------------|
| **StorageClass** | Defines *how* storage is provisioned (e.g., AWS EBS, GCP Persistent Disk, local-path). | Cluster administrator |
| **PersistentVolume (PV)** | An actual block of storage in your cluster. | Created automatically by the StorageClass (dynamic provisioning) |
| **PersistentVolumeClaim (PVC)** | A request for storage — "I need 10Gi of disk". | Created automatically by the kubeadp controller |

**You only need to configure `persistence` in your Agent spec.** The controller creates PVCs automatically, and Kubernetes provisions the underlying storage via your cluster's StorageClass.
:::

### Configuration

Add `persistence` to your Agent spec:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: persistent-agent
spec:
  kubeadpImage: ghcr.io/cjblackout/kubeadp-agent:latest
  workspaceDir: /workspace
  teamRef:
    name: platform
  projects:
    - name: web-app
  port: 4096
  persistence:
    sessions:
      size: "2Gi"               # default: 1Gi
    workspace:
      size: "20Gi"              # default: 10Gi
```

Both fields are optional — you can persist sessions only, workspace only, or both.

### Specifying a StorageClass

By default, PVCs use your cluster's default StorageClass. To use a specific StorageClass (e.g., a faster SSD tier):

```yaml
spec:
  persistence:
    sessions:
      storageClassName: "fast-ssd"
      size: "2Gi"
    workspace:
      storageClassName: "fast-ssd"
      size: "50Gi"
```

To check which StorageClasses are available on your cluster:

```bash
kubectl get storageclass
```

The one marked `(default)` is used when `storageClassName` is omitted.

### How It Works

**Without persistence (default):**
- Workspace directory uses an EmptyDir volume — available immediately, no setup needed
- Session data (SQLite DB) lives inside the container's ephemeral storage
- Pod restart = data lost, git repos re-cloned by init containers

**Session persistence** (`persistence.sessions`):
- The controller creates a PVC named `{agent-name}-server-sessions` and mounts it at `/data/sessions`
- The worker keeps all of its state on that volume — its configuration, SQLite state database, job metadata and logs, the A2A inbox and the engine's own data (`HOME` points at `/data/sessions/home`)
- Conversation history and worker state survive pod restarts

**Workspace persistence** (`persistence.workspace`):
- The controller replaces the workspace EmptyDir with a PVC named `{agent-name}-server-workspace`
- Git-cloned repos, AI-modified files, and in-progress work survive pod restarts
- repo-sync skips cloning when the repository already exists on the PVC

### PVC Lifecycle

- PVCs are **created automatically** by the controller when persistence is configured — you never need to create them manually
- Each PVC has an `OwnerReference` pointing to the Agent
- When the Agent is deleted, its PVCs are automatically garbage-collected by Kubernetes
- To retain data after Agent deletion, configure the StorageClass with `reclaimPolicy: Retain`
- PVC specs are immutable after creation; to change size or storage class, delete and recreate the Agent

### Deletion behavior and per-volume `deletionPolicy`

Each volume (`spec.persistence.sessions.deletionPolicy` and
`spec.persistence.workspace.deletionPolicy`, on both `Agent` and `AgentTemplate`) controls
whether its PVC is deleted with the Agent. The deprecated top-level
`spec.persistence.deletionPolicy` remains valid as a fallback for any volume that does not set
its own policy. The default is `Delete`:

- `deletionPolicy: Delete` (default) — the PVC carries the Agent as its controller owner and
  is garbage-collected when the Agent is deleted.
- `deletionPolicy: Retain` — the PVC carries no owner reference and survives Agent deletion with
  its data intact. When such an Agent is deleted, the controller emits a `VolumesRetained`
  event naming the retained claims.

Deleting an Agent also uses a controller finalizer to order the teardown: the server pod (and
the worker inside it) is ended first, so running Jobs observe their worker disappear and
converge through the normal Job state machine; the finalizer is released only once no pod of
that Agent exists anymore (so the owner-reference garbage collection of the remaining owned
ConfigMaps, Secrets and ServiceAccounts happens only after the pod is gone). An upper bound —
the pod termination grace period plus 60 seconds — releases the finalizer with a warning event
(`AgentDeletionDeadline`) even if a dead node keeps the pod around, so a crashed node can never
block the Agent's deletion forever.

#### The finalizer and operator uninstallation

The deletion finalizer lives on the `Agent` objects in your cluster, not on the operator. If you
uninstall the operator while Agents still exist, the finalizer remains on those Agents. Because
no controller is running to execute the cleanup and remove it, later `kubectl delete` (or a
reinstall-then-delete) of such an Agent will hang in `Terminating` until the finalizer is
manually removed. Follow the standard ordering: **delete the Agents first, then uninstall the
operator.** If you run into Agents stuck in `Terminating` after an uninstall, remove the
`kubeadp.io/agent` finalizer by hand (for example with `kubectl patch agent <name> -p
'{"metadata":{"finalizers":[]}}' --type=merge`), after confirming you understand that doing so
skips the controller's teardown ordering.

#### A new Agent of the same name takes over retained claims

`persistence.deletionPolicy: Retain` leaves the PVCs in the namespace with their data but no
owner reference. If you later create a new Agent with the same name, the controller adopts those
retained claims for it: since they carry the Agent's labels (`app.kubernetes.io/instance` /
`kubeadp.io/agent`), the operator makes the new Agent the owner (or, under Retain,
keeps them owner-less) and reuses their storage — the previous Agent's session and workspace
data is picked back up. Be aware that this also means a recreated Agent mounts the retained data
of its predecessor of the same name.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: keep-my-data
spec:
  workspaceDir: /workspace
  teamRef:
    name: platform
  projects:
    - name: web-app
  persistence:
    deletionPolicy: Retain
    sessions:
      size: "1Gi"
    workspace:
      size: "10Gi"
```

### What a Repository Needs on the Volume

| Part | Size |
| --- | --- |
| History (`.roots`), once per repository of a Project | the history at the configured depth, all branches |
| Files in `contexts/` | one checkout |
| Every session or job | one checkout and its own commits; the history is not stored again |

`git.depth` of the repository limits the history. A session or job can fetch older commits itself.

### Keeping Volumes Small

A local volume does not enforce its requested size, so a full volume can fill the disk of its node. The worker therefore cleans up by itself, shortly after its start and then every 6 hours:

- finished jobs older than `spec.worker.gcMaxAgeDays` (default 14) with their logs, data and worktree, except jobs with uncommitted or unpushed work,
- data and logs of jobs that no longer exist,
- log files of the engines of the same age. Sign-in files, settings and conversations stay.

`gcMaxAgeDays: 0` switches this off. `kubeadp-cli worker gc` runs the same cleanup at once.

The worker measures both volumes every hour. `status.worker.storage` shows the used and the requested size and the use per engine, and the condition `StorageBounded` becomes `False` with a warning event when a volume holds more than it requested. The Agent page shows the same numbers.

### Limitations

- Sessions and workspace can be configured independently (one, both, or neither)

## Suspend/Resume

Agents can be suspended to save compute resources. `spec.suspend` is the single switch — both humans and the controller operate on it.

### Manual Suspend

Set `spec.suspend: true` to scale the Deployment to 0 replicas. PVCs and Service are retained.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: suspendable-agent
spec:
  workspaceDir: /workspace
  teamRef:
    name: platform
  projects:
    - name: web-app
  suspend: true    # scales deployment to 0
  persistence:
    sessions:
      size: "1Gi"
```

- Jobs targeting a suspended agent enter `Queued` phase with reason `AgentSuspended`
- Set `suspend: false` to resume — queued jobs start automatically
- API: `POST /api/v1/namespaces/{ns}/agents/{name}/suspend` and `.../resume`
- Cannot suspend while jobs are running (API returns 409 Conflict)

### Updates Wait for Running Jobs

A changed image, resource setting, configuration or credential replaces the Agent's pod. While jobs run on an Agent the controller holds that update back, so they are not interrupted (even when the Agent also hosts sessions):

- The Agent shows the condition `UpdatePending` (reason `JobsRunning`), and new Jobs stay `Queued` with reason `UpdatePending` so that the wait ends.
- The update goes ahead when the last job has finished, or after `spec.updatePolicy.maxWait` (default `60m`; `0s` never waits). Jobs still running then are interrupted and continue in the new pod.
- **Update Now** on the Agent page, `POST /api/v1/namespaces/{ns}/agents/{name}/update-now`, or the annotation `kubeadp.io/update-now` applies it at once.

```yaml
spec:
  updatePolicy:
    maxWait: "30m"
```

Suspend and resume, and pods that are not running, never wait.

### Standby (Automatic Suspend/Resume)

Configure `spec.standby` for automatic lifecycle management. The controller manages `spec.suspend` automatically — suspending after idle timeout and resuming when new Jobs arrive.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: auto-scaling-agent
spec:
  workspaceDir: /workspace
  teamRef:
    name: platform
  projects:
    - name: web-app
  standby:
    idleTimeout: "30m"    # auto-suspend after 30 minutes with no jobs
  persistence:
    sessions:
      size: "1Gi"
    workspace:
      size: "10Gi"
```

**How it works:**

1. Agent starts running normally
2. All Jobs complete and no active connections → idle timer starts (`status.idleSince` is set)
3. After 30 minutes with no new Jobs and no active connections → controller sets `spec.suspend = true` → Deployment scales to 0
4. New Job arrives → controller sets `spec.suspend = false` → Deployment scales back to 1
5. Agent becomes ready (~30-60s cold start) → queued Job executes

**Connection-aware idle detection:** The standby system considers both active Jobs and active user connections (web terminal, `kubeadp-cli agent attach`). While a user is connected, the idle timer is deferred — your interactive session won't be interrupted by auto-suspend. Connection activity is tracked via the `kubeadp.io/last-connection-active` annotation, updated every 60 seconds by the web terminal handler and CLI.

**Manual override:** Even with standby configured, you can still manually suspend/resume. The controller will resume automatically when new Jobs arrive.

**Condition reasons:**
- `Suspended: True, reason: UserRequested` — suspended (no standby configured)
- `Suspended: True, reason: Standby` — suspended with standby configured
- `Suspended: False, reason: Active` — running normally
- `StandbyConfigWarning: True, reason: IdleTimeoutTooShort` — `idleTimeout` is less than 2 minutes (connection heartbeat staleness is automatically degraded)

**Best used with `persistence`**: PVCs survive restarts, so session history and workspace files don't need to be re-initialized on resume.

### UI

The Agent detail page shows a **Suspend/Resume** button, and the agents list shows a "Suspended" badge. When standby is configured, the detail page shows the standby configuration and current idle duration.
