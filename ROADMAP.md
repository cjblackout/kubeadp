# Roadmap

This file tracks the plans of this fork (`cjblackout/kubeadp`). Implemented items are summarised; the remaining
specifications follow. User documentation lives in `website/docs`.

## Implemented

### Per-job worktrees and per-job memory (was section 1)

A job runs in its own git worktree of a *project* on the Agent's persistent volume, created by the
`kubeadp-agent` worker (not by the controller; the controller never needs `pods/exec`). Job spec fields select the
project, git ref, model and effort, and the Hindsight bank (`spec.hindsight`); the worktree, diff, files and
conversation are available through the Job (REST and UI) and are cleaned up when the Job is deleted (finalizer on
the Job, `kubeopencode.io/retain-worker-job` keeps them). See [Job actions](website/docs/features/job-actions.md)
and [Architecture](website/docs/architecture.md).

### Supervisor (orchestrator) deployment and UI (was section 2)

An Agent with `spec.role: orchestrator` runs the supervisor for interactive sessions; `AgentSession` declares a
session; the controller manages the Deployment, repo-sync sidecar, Services, volumes and the generated supervisor
configuration, and the dashboard has Sessions pages. See [Agent roles](website/docs/features/agent-roles.md).

### Job model, access control and login

- A Job is one worker job (`status.jobId`, `status.worker`), with attach, declarative `actionRequests` and a
  finalizer-based lifecycle.
- The REST API is authorized per capability (default-deny route table, Kubernetes RBAC, example ClusterRoles).
- The dashboard signs users in with a Kubernetes token or an external OIDC provider verified by the server.

## Planned

### 3. Separate container runtime for Agent pods and Job pods

Status: specified, not started. Estimated effort: 1-1.5 working days.

#### 3.1 Goal

The container runtime (Kubernetes `RuntimeClass`, for example `gvisor`, `kata`, `runc`)
can be configured separately for the two kinds of pods KubeOpenCode creates, and on both
CRDs:

- the **Agent server pod** (the persistent opencode server, created from the Agent), and
- the **Job pod** (the short-lived `opencode run --attach` pod, or the whole run in
  Pod mode), which a Job can additionally override for itself.

#### 3.2 Current behaviour

- `Agent.spec.podSpec.runtimeClassName` is the only runtime setting. It is applied to
  **both** the Agent server Deployment (`internal/controller/server_builder.go`) and the
  Job pods of that Agent (`internal/controller/pod_builder.go`), merged from the
  AgentTemplate by `template_merge.go` (`firstNonNilPtr`).
- `Job.spec` has no pod or runtime settings at all.
- Consequence: a sandboxed server (for example gVisor, where `apt-get` as root is safe) forces
  the same runtime on the attach pods, which need no sandbox, and a Job cannot ask for a
  stronger or weaker runtime than its Agent.

#### 3.3 API changes

`AgentSpec` (and `AgentTemplateSpec`, with the same merge rules):

```yaml
spec:
  podSpec:                       # unchanged: applies to the server pod, and is the
    runtimeClassName: gvisor     # fallback for Job pods when jobPodSpec sets none
  jobPodSpec:                   # NEW, optional: overrides for the Job pods of this Agent
    runtimeClassName: ""         # "" (explicit empty) = cluster default runtime, absent = inherit
    # further fields can follow the same shape later (scheduling, resources); in this
    # change only runtimeClassName is introduced
```

`JobSpec`:

```yaml
spec:
  runtimeClassName: kata         # NEW, optional: runtime of this Job's pod
```

Resolution order for a Job pod: `Job.spec.runtimeClassName` > `Agent.spec.jobPodSpec.runtimeClassName`
(after template merge) > `Agent.spec.podSpec.runtimeClassName` > unset (cluster default).
The server pod uses `Agent.spec.podSpec.runtimeClassName` as today, so existing manifests
behave exactly as before (backward compatible: no new field means no change).

An **empty string** means "use the cluster default runtime" (no `runtimeClassName` on the
pod) and must be distinguishable from "not set" (pointer semantics), so a Job can opt out
of the Agent's runtime.

#### 3.4 Controller changes

- `pod_builder.go`: compute the effective runtime class with the resolution order above and
  set `PodSpec.RuntimeClassName` (nil for the empty string).
- `server_builder.go`: unchanged apart from reading the field through the same helper.
- `template_merge.go`: merge `jobPodSpec.runtimeClassName` like the other scalar pointer
  fields (Agent over template).
- CRD regeneration (`make manifests`), deepcopy, and the chart CRDs (`charts/kubeadp/crds`)
  are part of the change; deployment manifests pick them up through the new tag.

#### 3.5 Validation and safety

- The controller does not verify that the `RuntimeClass` exists; the scheduler reports the
  failure on the pod. The Job status gets a clear condition when pod creation fails with a
  runtime error (`RuntimeClass "x" not found`), instead of staying silent.
- An optional chart setting `controller.allowedRuntimeClasses` (list) restricts what a
  **Job** may request (empty = no restriction); a Job asking for another class is rejected
  at reconcile time with a `Failed` condition. This keeps Job authors from choosing a
  weaker runtime than the cluster policy allows. Agents are configured by operators and are
  not restricted by this list.
- No change to the privilege boundary: choosing a runtime class does not grant any
  Kubernetes API rights.

#### 3.6 Tests

- Unit tests for the resolution order (all combinations including the explicit empty
  string), template merge, and the pod/server builders.
- envtest: a Job overriding the runtime; a Job rejected by `allowedRuntimeClasses`.
- CRD/openapi check that old manifests without the new fields still validate and render
  identical pods (golden comparison against the current output).
- Live: server pod stays on `gvisor` while a Job pod runs with the default
  runtime on the same Agent; verify with `kubectl get pod -o jsonpath='{.spec.runtimeClassName}'`.

#### 3.7 Rollout

1. Types, CRDs, resolution helper and builders with tests.
2. Chart value `controller.allowedRuntimeClasses` and docs.
3. Build, bump the deployment pins, optionally set `jobPodSpec` for the agents (a deployment
   might use gVisor for the servers while attach pods could use the default runtime).

### 4. Vikunja integration: link, steer, write back

Controller-side parts of the "Vikunja job events reach their assignees" design (the `vikunja-bridge` service may live here next to the supervisor chart; decision open). Vikunja is the work tracker; KubeOpenCode Jobs are the units of work it drives.

- **Link:** Job annotation `example.com/vikunja-job-id` (and optional `example.com/vikunja-project-id`). The controller keeps no Vikunja state; the bridge resolves job id to Job.
- **Steer a running Job:** `kubeopencode steer <job> "<text>"` and the controller/bridge call `POST /session/<status.session.id>/prompt_async` on the agent server pod (port 4096). Verified on opencode 1.19.4: a message sent while the session is busy is queued and picked up at the next step; the run is not killed. If the session is idle the message starts a new turn; if the Job is finished, a new Job with the same description plus the update is created.
- **Create from assignment:** a Vikunja job assigned to an agent's bot user and without a live Job becomes a Job (agent chosen by the bot user, description = job description, annotation set). RBAC: create/get Jobs in the agents namespace only.
- **Write back:** Job phase transitions (`Running`, `Completed`, `Failed`, stall) become a Vikunja comment plus a label (`in-progress`, `review`, `failed`) through the agent's own API token; the supervisor closes the job after verifying.
- **Safety:** only allowlisted Vikunja authors can cause a delivery; Vikunja text is data, delivered as a plain labelled turn; events authored by the receiving bot are dropped.
- **Effort:** 2 to 3 days on top of the bridge (annotation, steer command and endpoint, Job creation, write-back).
