# Documentation Audit — `website/docs` & `docs` (`rest` Area)

Covers all **60** markdown files in `website/docs/` and `docs/` (base commit `a220c3d21153`). Non-markdown files in `docs/`: `docs/images/*.png` (4 PNGs) and `docs/images/print-logos.sh`.

## 1. Page Inventory

| File | Lines | Topic (H1) | Overlapping Pages (same topic) |
|---|---:|---|---|
| `docs/adr-a2a-mesh-control-plane.md` | 387 | ADR: A2A Mesh Control Plane (kubeadp-agent jobset messaging redesign) | `docs/adr-operator-daemon-contract.md`, `docs/adr-team-cr-features.md`, `docs/agent-images.md`, `docs/manual-testing.md` (+16 more) |
| `docs/adr-operator-daemon-contract.md` | 102 | ADR: Operator–Daemon Contract | `docs/adr-a2a-mesh-control-plane.md`, `docs/adr-team-cr-features.md`, `docs/agent-images.md`, `docs/manual-testing.md` (+16 more) |
| `docs/adr-team-cr-features.md` | 30 | ADR: Team CR and Config-Driven Feature Model | `docs/adr-a2a-mesh-control-plane.md`, `docs/adr-operator-daemon-contract.md`, `docs/agent-images.md`, `docs/manual-testing.md` (+15 more) |
| `docs/agent-images.md` | 110 | Agent Images | `docs/adr-a2a-mesh-control-plane.md`, `docs/adr-operator-daemon-contract.md`, `docs/adr-team-cr-features.md`, `docs/dependencies.md` (+30 more) |
| `docs/dependencies.md` | 97 | Build Dependencies | `docs/agent-images.md`, `docs/go-upgrade-sop.md`, `docs/releasing.md`, `website/docs/operations/releasing.md` (+6 more) |
| `docs/deployment.md` | 217 | Deployment Guide for KubeADP | `docs/upgrading.md`, `website/docs/architecture.md`, `website/docs/cli.md`, `website/docs/features/agent-configuration.md` (+13 more) |
| `docs/fork.md` | 19 | kubeadp | `website/docs/operations/upgrading.md` |
| `docs/go-upgrade-sop.md` | 83 | Go Version Upgrade SOP | `docs/dependencies.md`, `docs/manual-testing.md`, `docs/releasing.md`, `docs/upgrading.md` (+10 more) |
| `docs/manual-testing.md` | 220 | Manual Testing Guide | `docs/adr-a2a-mesh-control-plane.md`, `docs/adr-operator-daemon-contract.md`, `docs/adr-team-cr-features.md`, `docs/agent-images.md` (+28 more) |
| `docs/releasing.md` | 230 | Release SOP (Standard Operating Procedure) | `docs/adr-operator-daemon-contract.md`, `docs/agent-images.md`, `docs/dependencies.md`, `docs/go-upgrade-sop.md` (+21 more) |
| `docs/troubleshooting.md` | 337 | Troubleshooting Guide | `docs/adr-a2a-mesh-control-plane.md`, `docs/adr-operator-daemon-contract.md`, `docs/adr-team-cr-features.md`, `docs/agent-images.md` (+17 more) |
| `docs/ui-testing.md` | 503 | UI Automated Testing | `docs/agent-images.md`, `docs/manual-testing.md`, `docs/releasing.md`, `docs/troubleshooting.md` (+20 more) |
| `docs/upgrading.md` | 177 | Upgrade SOP (Standard Operating Procedure) | `docs/adr-a2a-mesh-control-plane.md`, `docs/adr-operator-daemon-contract.md`, `docs/adr-team-cr-features.md`, `docs/agent-images.md` (+22 more) |
| `website/docs/architecture.md` | 769 | Architecture & API Design | `docs/agent-images.md`, `docs/deployment.md`, `docs/ui-testing.md`, `docs/upgrading.md` (+25 more) |
| `website/docs/cli.md` | 91 | kubeadp-cli | `docs/adr-a2a-mesh-control-plane.md`, `docs/adr-operator-daemon-contract.md`, `docs/adr-team-cr-features.md`, `docs/agent-images.md` (+34 more) |
| `website/docs/features.md` | 77 | features | `docs/adr-a2a-mesh-control-plane.md`, `docs/troubleshooting.md`, `website/docs/features/agent-roles.md`, `website/docs/features/job-actions.md` (+6 more) |
| `website/docs/features/agent-configuration.md` | 425 | Agent Configuration | `docs/agent-images.md`, `docs/deployment.md`, `docs/ui-testing.md`, `docs/upgrading.md` (+23 more) |
| `website/docs/features/agent-roles.md` | 214 | Agent Roles and Sessions | `docs/adr-a2a-mesh-control-plane.md`, `docs/adr-team-cr-features.md`, `docs/deployment.md`, `docs/manual-testing.md` (+19 more) |
| `website/docs/features/agent-templates.md` | 130 | Agent Templates | `website/docs/features/plugins.md`, `website/docs/features/pod-configuration.md`, `website/docs/operations/upgrading-2026.12.2.md`, `website/docs/setting-up-agent.md` (+1 more) |
| `website/docs/features/compaction.md` | 112 | Compaction | `docs/agent-images.md`, `docs/ui-testing.md`, `website/docs/architecture.md`, `website/docs/cli.md` (+17 more) |
| `website/docs/features/concurrency-quota.md` | 270 | Concurrency & Quota | `docs/troubleshooting.md`, `website/docs/cli.md`, `website/docs/operations/troubleshooting.md`, `website/docs/operations/upgrading.md` (+1 more) |
| `website/docs/features/context-system.md` | 179 | Flexible Context System | `docs/adr-a2a-mesh-control-plane.md`, `docs/adr-operator-daemon-contract.md`, `docs/adr-team-cr-features.md`, `docs/agent-images.md` (+9 more) |
| `website/docs/features/cronjob.md` | 137 | CronJob (Scheduled Execution) | `docs/manual-testing.md`, `website/docs/architecture.md`, `website/docs/features/job-cleanup.md`, `website/docs/features/job-timeout.md` (+2 more) |
| `website/docs/features/engine-setup.md` | 91 | engine-setup | — |
| `website/docs/features/enterprise.md` | 180 | Enterprise (Proxy, CA, Registry) | `docs/agent-images.md`, `docs/deployment.md`, `docs/ui-testing.md`, `website/docs/architecture.md` (+17 more) |
| `website/docs/features/git-auto-sync.md` | 63 | Git Sync (repo-sync) | `docs/agent-images.md`, `docs/deployment.md`, `docs/ui-testing.md`, `website/docs/architecture.md` (+21 more) |
| `website/docs/features/index.md` | 45 | Features | — |
| `website/docs/features/job-actions.md` | 170 | Job Actions & Worker Parity | `docs/adr-operator-daemon-contract.md`, `docs/manual-testing.md`, `docs/releasing.md`, `website/docs/cli.md` (+8 more) |
| `website/docs/features/job-cleanup.md` | 68 | Job Cleanup | `docs/agent-images.md`, `docs/ui-testing.md`, `website/docs/architecture.md`, `website/docs/cli.md` (+17 more) |
| `website/docs/features/job-session.md` | 84 | Job Session Integration | `docs/deployment.md`, `website/docs/architecture.md`, `website/docs/cli.md`, `website/docs/features/agent-configuration.md` (+8 more) |
| `website/docs/features/job-stop.md` | 50 | Job Stop | — |
| `website/docs/features/job-timeout.md` | 66 | Job Timeout | `website/docs/architecture.md`, `website/docs/features/cronjob.md`, `website/docs/features/job-cleanup.md` |
| `website/docs/features/live-agents.md` | 182 | Live Agents | `docs/adr-team-cr-features.md`, `docs/manual-testing.md`, `website/docs/features/agent-roles.md`, `website/docs/features/teams.md` (+5 more) |
| `website/docs/features/logs.md` | 95 | Logs | `docs/troubleshooting.md`, `docs/upgrading.md`, `website/docs/operations/troubleshooting.md`, `website/docs/operations/upgrading.md` |
| `website/docs/features/multi-ai.md` | 50 | Multi-AI Support | — |
| `website/docs/features/observability.md` | 325 | OpenTelemetry Observability | `docs/agent-images.md`, `docs/deployment.md`, `docs/ui-testing.md`, `docs/upgrading.md` (+19 more) |
| `website/docs/features/persistence.md` | 269 | Persistence & Lifecycle | `docs/agent-images.md`, `docs/manual-testing.md`, `docs/ui-testing.md`, `website/docs/architecture.md` (+18 more) |
| `website/docs/features/plugins.md` | 165 | Plugins | `website/docs/features/agent-templates.md`, `website/docs/features/pod-configuration.md`, `website/docs/operations/upgrading-2026.12.2.md`, `website/docs/setting-up-agent.md` (+1 more) |
| `website/docs/features/pod-configuration.md` | 421 | Pod Configuration | `docs/adr-a2a-mesh-control-plane.md`, `docs/adr-operator-daemon-contract.md`, `docs/adr-team-cr-features.md`, `docs/agent-images.md` (+27 more) |
| `website/docs/features/projects.md` | 71 | Projects | `docs/go-upgrade-sop.md`, `docs/manual-testing.md`, `docs/releasing.md`, `docs/upgrading.md` (+7 more) |
| `website/docs/features/session-terminal.md` | 67 | Session Terminal | `docs/adr-operator-daemon-contract.md`, `docs/deployment.md`, `docs/manual-testing.md`, `docs/releasing.md` (+14 more) |
| `website/docs/features/share-link.md` | 156 | Session Share Link | `docs/adr-a2a-mesh-control-plane.md`, `docs/adr-operator-daemon-contract.md`, `docs/agent-images.md`, `docs/deployment.md` (+27 more) |
| `website/docs/features/skills.md` | 150 | Skills | `docs/go-upgrade-sop.md`, `docs/manual-testing.md`, `docs/releasing.md`, `docs/upgrading.md` (+7 more) |
| `website/docs/features/task-tracker.md` | 101 | Task Tracker Bridge | `docs/agent-images.md`, `docs/ui-testing.md`, `website/docs/architecture.md`, `website/docs/cli.md` (+15 more) |
| `website/docs/features/teams.md` | 127 | Teams | `docs/adr-team-cr-features.md`, `docs/manual-testing.md`, `website/docs/features/agent-roles.md`, `website/docs/features/live-agents.md` (+5 more) |
| `website/docs/getting-started.md` | 181 | Getting Started | `docs/adr-a2a-mesh-control-plane.md`, `docs/adr-operator-daemon-contract.md`, `docs/adr-team-cr-features.md`, `docs/agent-images.md` (+29 more) |
| `website/docs/operations/releasing.md` | 236 | Release SOP (Standard Operating Procedure) | `docs/adr-operator-daemon-contract.md`, `docs/agent-images.md`, `docs/dependencies.md`, `docs/go-upgrade-sop.md` (+21 more) |
| `website/docs/operations/state-truth.md` | 40 | state-truth | — |
| `website/docs/operations/troubleshooting.md` | 382 | Troubleshooting Guide | `docs/adr-a2a-mesh-control-plane.md`, `docs/adr-operator-daemon-contract.md`, `docs/adr-team-cr-features.md`, `docs/agent-images.md` (+17 more) |
| `website/docs/operations/upgrading-2026.12.1.md` | 64 | Upgrading to 2026.12.1 | `docs/adr-team-cr-features.md`, `docs/agent-images.md`, `docs/dependencies.md`, `docs/go-upgrade-sop.md` (+15 more) |
| `website/docs/operations/upgrading-2026.12.2.md` | 518 | Upgrading to 2026.12.2 | `docs/adr-a2a-mesh-control-plane.md`, `docs/adr-operator-daemon-contract.md`, `docs/adr-team-cr-features.md`, `docs/agent-images.md` (+37 more) |
| `website/docs/operations/upgrading.md` | 369 | Upgrade SOP (Standard Operating Procedure) | `docs/agent-images.md`, `docs/dependencies.md`, `docs/deployment.md`, `docs/fork.md` (+31 more) |
| `website/docs/roadmap.md` | 82 | Roadmap | `docs/adr-a2a-mesh-control-plane.md`, `website/docs/features.md`, `website/docs/features/agent-roles.md`, `website/docs/security.md` |
| `website/docs/security.md` | 815 | Security | `docs/adr-a2a-mesh-control-plane.md`, `docs/adr-operator-daemon-contract.md`, `docs/adr-team-cr-features.md`, `docs/agent-images.md` (+38 more) |
| `website/docs/setting-up-agent.md` | 588 | Setting Up an Agent | `docs/adr-a2a-mesh-control-plane.md`, `docs/adr-operator-daemon-contract.md`, `docs/adr-team-cr-features.md`, `docs/agent-images.md` (+41 more) |
| `website/docs/use-cases/agent-plugins.md` | 263 | Agent Plugins | `docs/adr-a2a-mesh-control-plane.md`, `docs/agent-images.md`, `docs/releasing.md`, `docs/ui-testing.md` (+23 more) |
| `website/docs/use-cases/agent-share-link.md` | 145 | Sharing Agent Session Terminals | `docs/adr-a2a-mesh-control-plane.md`, `docs/adr-team-cr-features.md`, `docs/agent-images.md`, `docs/deployment.md` (+28 more) |
| `website/docs/use-cases/docker-in-docker.md` | 377 | Docker in Docker (DinD) | `docs/adr-operator-daemon-contract.md`, `docs/agent-images.md`, `docs/dependencies.md`, `docs/go-upgrade-sop.md` (+27 more) |
| `website/docs/use-cases/index.md` | 8 | Use Cases | — |
| `website/docs/use-cases/vscode-in-browser.md` | 174 | VS Code in Browser | `docs/agent-images.md`, `docs/dependencies.md`, `docs/deployment.md`, `docs/releasing.md` (+24 more) |

## 2. Potential Contradictions With Current Code (67 hits)

Filtered to exclude lines that explicitly mark a feature as removed, deprecated, formerly named, or replaced. Each row should be reviewed when consolidating docs:

| Doc File | Line | Pattern | Snippet | Code / Spec Reference |
|---|---:|---|---|---|
| `docs/adr-a2a-mesh-control-plane.md` | 1 | jobset (removed in 2026.12.1/2) | # ADR: A2A Mesh Control Plane (kubeadp-agent jobset messaging redesign) | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 6 | jobset (removed in 2026.12.1/2) | lives in `src/kubeadp-agent/SPEC.md` §7 (Jobset Messaging / A2A Mesh), §10.2, | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 12 | jobset (removed in 2026.12.1/2) | a **shared root key** with HMAC-derived per-jobset secrets and member proofs: | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 15 | jobset (removed in 2026.12.1/2) | (`/etc/kubeadp-agent/jobset-root-key`, from the shared Secret | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 16 | peerGroup (legacy name) | `kubeadp-group-<peerGroup>`). | `api/v1alpha1/ (replaced by teamRef)` |
| `docs/adr-a2a-mesh-control-plane.md` | 16 | kubeadp-group- shared secret (removed) | `kubeadp-group-<peerGroup>`). | `AGENTS.md (per-Agent <agent>-kubeadp secret only)` |
| `docs/adr-a2a-mesh-control-plane.md` | 18 | jobset (removed in 2026.12.1/2) | `{agent_id, jobsets: [{jobset_id, epoch, secret, member_proof}]}`; proofs are | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 21 | jobset (removed in 2026.12.1/2) | job presents a creator proof; a per-jobset row is created on the hosting pod. | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 23 | jobset (removed in 2026.12.1/2) | static `A2A_PEERS` registry; `GET /a2a/agents` lists the agents of a jobset | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 40 | jobset (removed in 2026.12.1/2) | Any pod holding the root key can derive the creator proof of a jobset it | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 44 | jobset (removed in 2026.12.1/2) | to whom or perform which action; authorization is binary "shares a jobset" | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 63 | jobset (removed in 2026.12.1/2) | identity authority, directory, policy decision point (PDP), jobset registry | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 88 | jobset (removed in 2026.12.1/2) | - Each **mesh job** (a job started into a jobset under the mesh) gets a | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 97 | jobset (removed in 2026.12.1/2) | - No `jti`, `scope` or `jobset` claims in the token: the token identifies the | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 123 | jobset (removed in 2026.12.1/2) | - **Membership**: the operator is the jobset registry. A daemon learns | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 124 | jobset (removed in 2026.12.1/2) | membership from the pushed bundle. Jobset **join at start** is authorised by | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 126 | jobset (removed in 2026.12.1/2) | `POST /a2a/v1/jobsets/{id}/members` with the starter's own token; the | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 133 | jobset (removed in 2026.12.1/2) | member on the **revocation list in bundles**; messages of an ended jobset | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 135 | jobset (removed in 2026.12.1/2) | - **Daemon tables become caches**: `jobset` / `jobset_member` on the daemon are | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 164 | jobset (removed in 2026.12.1/2) | `jobset` claims, delegated object binding). It was **superseded by the pure | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 192 | jobset (removed in 2026.12.1/2) | express jobset membership or policy actions such as `interrupt`. The mesh | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 270 | jobset (removed in 2026.12.1/2) | Message authentication between daemons is unchanged (jobset HMAC headers) | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 274 | jobset (removed in 2026.12.1/2) | - **M4 — jobset registry:** Jobset CRD; operator-managed membership; join at | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 275 | jobset (removed in 2026.12.1/2) | start authorisation (`POST /a2a/v1/jobsets/{id}/members`, bundle delta pushed | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 276 | jobset (removed in 2026.12.1/2) | synchronously, fail closed on timeout); end/revoke push; daemon `jobset` / | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 313 | jobset (removed in 2026.12.1/2) | Secret's `jobset-root-key` and shared `api-token` contents. | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 327 | jobset (removed in 2026.12.1/2) | token. It can derive secrets and member proofs for *any* jobset in the group, | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 328 | jobset (removed in 2026.12.1/2) | fabricate creator proofs, and read/modify the group's jobsets — it can talk | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 348 | jobset (removed in 2026.12.1/2) | jobset at start, but the operator checks `sub == creator` and the policy | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-a2a-mesh-control-plane.md` | 350 | jobset (removed in 2026.12.1/2) | others to jobsets it is not authorised for, cannot fabricate creator proofs | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-operator-daemon-contract.md` | 29 | jobset (removed in 2026.12.1/2) | - **Jobsets**: operator-side end with epoch bumping. | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-operator-daemon-contract.md` | 39 | jobset (removed in 2026.12.1/2) | **Route coverage is enforced by CI, not convention.** The Rust test suite emits the daemon's route table to `s | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-team-cr-features.md` | 7 | jobset (removed in 2026.12.1/2) | Previously, agent collaboration used `Agent.spec.peerGroup` (an optional string) and a shared Secret `kubeadp- | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `docs/adr-team-cr-features.md` | 7 | peerGroup (legacy name) | Previously, agent collaboration used `Agent.spec.peerGroup` (an optional string) and a shared Secret `kubeadp- | `api/v1alpha1/ (replaced by teamRef)` |
| `docs/adr-team-cr-features.md` | 7 | kubeadp-group- shared secret (removed) | Previously, agent collaboration used `Agent.spec.peerGroup` (an optional string) and a shared Secret `kubeadp- | `AGENTS.md (per-Agent <agent>-kubeadp secret only)` |
| `docs/upgrading.md` | 46 | orchestrator.instructions (alias of sessions) | (if .spec.orchestrator.instructions.sessionsFrom != null then "orchestrator.instructions.sessionsFrom" else em | `AGENTS.md (spec.orchestrator deprecated alias of spec.sessions)` |
| `docs/upgrading.md` | 161 | git-sync sidecar (replaced by repo-sync) | / v0.2.0-fork.8 / Yes (breaking) / `Task` became `Job` and `CronTask` became `CronJob` (kinds, REST, RBAC reso | `internal/controller/repo_sync.go (uses kubeadp-agent repo-sync)` |
| `website/docs/features.md` | 22 | jobset (removed in 2026.12.1/2) | ## Jobset Peer File Sharing | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `website/docs/features.md` | 24 | jobset (removed in 2026.12.1/2) | Members of the same jobset (orchestrator sessions and worker jobs, on the same worker or across agents) can in | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `website/docs/features.md` | 29 | jobset (removed in 2026.12.1/2) | - **CLI**: `kubeadp-cli job files <job_id>` and `kubeadp-cli job cat <job_id> --path <path>` work from any job | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `website/docs/features.md` | 30 | jobset (removed in 2026.12.1/2) | - **REST**: the worker serves the same data per job — `GET /api/v1/jobs/{id}/files?path=&depth=`, `GET /api/v1 | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `website/docs/features/git-auto-sync.md` | 44 | git-sync sidecar (replaced by repo-sync) | A Git context with `secretRef` authenticates over HTTPS with a token: the Secret needs the key `password` (a p | `internal/controller/repo_sync.go (uses kubeadp-agent repo-sync)` |
| `website/docs/features/job-actions.md` | 18 | jobset (removed in 2026.12.1/2) | / `--jobset` / `spec.jobset` / `jobset_id` / | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `website/docs/features/teams.md` | 54 | jobset (removed in 2026.12.1/2) | effective runtime behavior of the mesh (shared credentials, A2A authentication, jobset | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `website/docs/operations/upgrading-2026.12.1.md` | 23 | peerGroup (legacy name) | - Remove any `spec.peerGroup` field from `Agent` manifests. | `api/v1alpha1/ (replaced by teamRef)` |
| `website/docs/operations/upgrading-2026.12.1.md` | 46 | peerGroup (legacy name) | Rolling back directly from `2026.12.1` to `0.2.0-fork.24` via `helm rollback` is **not** automatically safe be | `api/v1alpha1/ (replaced by teamRef)` |
| `website/docs/operations/upgrading-2026.12.1.md` | 51 | peerGroup (legacy name) | 2. Restore `Agent.spec.peerGroup` if your agents relied on it. | `api/v1alpha1/ (replaced by teamRef)` |
| `website/docs/operations/upgrading-2026.12.2.md` | 39 | AgentSession.spec.engine (removed) | Jobs accept the terms of their engine. A session accepts them with `AgentSession.spec.acceptTerms`, which is m | `AGENTS.md (AgentSession.spec.engine removed)` |
| `website/docs/operations/upgrading-2026.12.2.md` | 53 | orchestrator.instructions (alias of sessions) | / `spec.orchestrator.instructions.sessionsFrom` / `AgentSession.spec.instructions` / | `AGENTS.md (spec.orchestrator deprecated alias of spec.sessions)` |
| `website/docs/operations/upgrading-2026.12.2.md` | 63 | orchestrator.instructions (alias of sessions) | / select(.spec.contexts or .spec.skills or .spec.worker.sandbox or .spec.worker.remoteControl or .spec.orchest | `AGENTS.md (spec.orchestrator deprecated alias of spec.sessions)` |
| `website/docs/operations/upgrading.md` | 26 | KubeOpenCode (old product name) | ## Migrating from the kubeopencode.io releases (fork.14 to fork.21) to kubeadp.io (breaking) | `SPEC.md §1.3 (renamed to kubeadp)` |
| `website/docs/operations/upgrading.md` | 28 | KubeOpenCode (old product name) | This release renames every public name from `kubeopencode` to `kubeadp`. The old and the new API group do not  | `SPEC.md §1.3 (renamed to kubeadp)` |
| `website/docs/operations/upgrading.md` | 32 | KubeOpenCode (old product name) | / API group `kubeopencode.io` / `kubeadp.io` / | `SPEC.md §1.3 (renamed to kubeadp)` |
| `website/docs/operations/upgrading.md` | 33 | KubeOpenCode (old product name) | / Kind `KubeOpenCodeConfig` (resource `kubeopencodeconfigs`) / `KubeadpConfig` (`kubeadpconfigs`) / | `SPEC.md §1.3 (renamed to kubeadp)` |
| `website/docs/operations/upgrading.md` | 34 | KubeOpenCode (old product name) | / Namespace `kubeopencode-system`, release `kubeopencode` / `kubeadp-system`, release `kubeadp` / | `SPEC.md §1.3 (renamed to kubeadp)` |
| `website/docs/operations/upgrading.md` | 35 | KubeOpenCode (old product name) | / Labels, annotations, finalizers `kubeopencode.io/...` (`stop`, `retry`, `retry-prompt`, `worker-job`, `retai | `SPEC.md §1.3 (renamed to kubeadp)` |
| `website/docs/operations/upgrading.md` | 36 | KubeOpenCode (old product name) | / Images `ghcr.io/kubeopencode/kubeopencode`, `...-agent-kubeadp-agent` / `ghcr.io/cjblackout/kubeadp`, `ghcr. | `SPEC.md §1.3 (renamed to kubeadp)` |
| `website/docs/operations/upgrading.md` | 37 | KubeOpenCode (old product name) | / ClusterRoles `kubeopencode-*` / `kubeadp-*` (bind your users and OIDC groups again) / | `SPEC.md §1.3 (renamed to kubeadp)` |
| `website/docs/operations/upgrading.md` | 38 | KubeOpenCode (old product name) | / Helm values `kubeopencodeConfig` / `kubeadpConfig` / | `SPEC.md §1.3 (renamed to kubeadp)` |
| `website/docs/operations/upgrading.md` | 42 | KubeOpenCode (old product name) | 1. **Back up** every object of the old group: `kubectl get agents.kubeopencode.io,agenttemplates.kubeopencode. | `SPEC.md §1.3 (renamed to kubeadp)` |
| `website/docs/operations/upgrading.md` | 43 | KubeOpenCode (old product name) | 2. **Convert the manifests** you keep in Git: replace `kubeopencode.io` by `kubeadp.io`, `KubeOpenCodeConfig`  | `SPEC.md §1.3 (renamed to kubeadp)` |
| `website/docs/operations/upgrading.md` | 44 | KubeOpenCode (old product name) | 3. **Install the new release next to the old one**: apply the CRDs of this release (`charts/kubeadp/crds`) and | `SPEC.md §1.3 (renamed to kubeadp)` |
| `website/docs/operations/upgrading.md` | 46 | KubeOpenCode (old product name) | 5. **Cut over**: stop running Jobs of the old group (annotate `kubeopencode.io/stop=true`; add `kubeopencode.i | `SPEC.md §1.3 (renamed to kubeadp)` |
| `website/docs/operations/upgrading.md` | 128 | AgentSession.spec.engine (removed) | `spec.engine` is gone from the AgentSession CRD. A session always runs with the engine of the Agent it referen | `AGENTS.md (AgentSession.spec.engine removed)` |
| `website/docs/operations/upgrading.md` | 166 | orchestrator.instructions (alias of sessions) | - Orchestrator global instructions (`orchestrator.instructions.global`) and per-session instruction keys are m | `AGENTS.md (spec.orchestrator deprecated alias of spec.sessions)` |
| `website/docs/security.md` | 518 | jobset (removed in 2026.12.1/2) | - **Jobset peer file reads**: members of the same jobset may read-only inspect each other's job worktrees via  | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |
| `website/docs/security.md` | 522 | jobset (removed in 2026.12.1/2) | - A secret file that the policy hides (the API token and the jobset root key) is replaced inside the job's san | `src/kubeadp-agent/SPEC.md:69 (jobset removed)` |

## 3. Key Verified Structural Contradictions

- `SPEC.md:83` says `projects` defaults to `[{name: default}]`, while `AGENTS.md` (Core Concepts §7) states `spec.projects` is required with `MinItems 1` and no default.
- `docs/{releasing,upgrading,troubleshooting}.md` duplicate `website/docs/operations/{releasing,upgrading,troubleshooting}.md` (see `duplicates.md`).
- `website/docs/features/{share-link,plugins}.md` overlap `website/docs/use-cases/agent-{share-link,plugins}.md`.
- `consolidation/rest/approval.md` row 6 previously misattributed CI to `tests/system/ui/`; verified fixed in commit `815bbadb` against `.github/workflows/dashboard-suite.yml`.

