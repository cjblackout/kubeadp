---
title: Upgrade to 2026.12.2
description: "Step-by-step operator checklist to upgrade kubeadp from 2026.12.1 to 2026.12.2 without losing settings or data."
---

# Upgrading to 2026.12.2

This checklist walks through upgrading an existing kubeadp `2026.12.1` cluster to `2026.12.2` in the exact order required so removed fields are copied before the new CRDs drop them. `2026.12.1` is the oldest supported starting version; upgrade older installations to `2026.12.1` first. For full old-vs-new details on every topic, see [Changes in 2026.12.2](./upgrade-2026.12.2-changes.md).

The commands install `2026.12.4`, the latest hotfix of `2026.12.2`: upgrade from `2026.12.1` directly to it. The hotfix needs one more step: the console lists only roles with the label `kubeadp.io/role=true`, so label the existing ones that belong there ([Run access](./run-access.md)).

> **Warning:** Contexts, skills, and MCP servers on Agents and templates, `worker.sandbox` allow-lists, and `worker.defaultEngine` are dropped by the API server when the object is written after applying the new CRDs. Complete **Before the CRDs** first.

## 1. Before the CRDs

Run the preflight check of the new version first. It only reads, and it lists each object that needs one of the steps below with the field, the consequence and the remedy. Errors stop the upgrade, warnings do not.

```bash
docker run --rm -u "$(id -u)" -v "$HOME/.kube/config:/kubeconfig:ro" -e KUBECONFIG=/kubeconfig ghcr.io/cjblackout/kubeadp:2026.12.4 preflight
```

The chart runs the same check as a hook on every `helm upgrade`. By then the new CRDs are applied and most removed fields are no longer readable, so do not rely on the hook alone. The check does not cover steps 1, 2, 9, 10 (except reserved Project names) and 12.

1. **Back up the sessions volume before OpenCode 2.6.7 starts.** The first start upgrades each Agent's session database and cannot be reversed. See [OpenCode 2.6.7](./upgrade-2026.12.2-changes.md#opencode-267) and [Backup and restore](./backup-and-restore.md).
2. **Save all kubeadp objects and your Helm values file.** Some settings can only be written to their new place after the CRDs are applied; this file is where you read them from then.

   ```bash
   kubectl get agents,agenttemplates,projects,teams,agentsessions,cronjobs.kubeadp.io,a2apolicies,kubeadpconfigs -A -o yaml > kubeadp-2026.12.1.yaml
   ```

3. **Find Agents and templates setting `worker.defaultEngine` without `spec.engine`**, and `KubeadpConfig/cluster` setting `workerDefaults.defaultEngine` without `agentDefaults.engine`. See [Removed and moved fields](./upgrade-2026.12.2-changes.md#removed-and-moved-fields).

   ```bash
   kubectl get agents -A -o json | jq -r '.items[] | select((.spec.engine == null or .spec.engine == "") and (.spec.worker.defaultEngine != null and .spec.worker.defaultEngine != "")) | "\(.metadata.namespace)/\(.metadata.name) -> set spec.engine: \(.spec.worker.defaultEngine)"'
   kubectl get agenttemplates -A -o json | jq -r '.items[] | select((.spec.engine == null or .spec.engine == "") and (.spec.worker.defaultEngine != null and .spec.worker.defaultEngine != "")) | "\(.metadata.namespace)/\(.metadata.name) -> set spec.engine: \(.spec.worker.defaultEngine)"'
   kubectl get kubeadpconfig cluster -o json | jq -r 'select((.spec.agentDefaults.engine == null or .spec.agentDefaults.engine == "") and (.spec.workerDefaults.defaultEngine != null and .spec.workerDefaults.defaultEngine != "")) | "\(.metadata.name) -> set spec.agentDefaults.engine: \(.spec.workerDefaults.defaultEngine)"'
   ```

4. **Set `spec.engine` on every listed Agent and template** before applying the CRDs. `KubeadpConfig` gets `spec.agentDefaults.engine` in step 3, because `2026.12.1` does not know that field.
5. **Find Agents and templates with settings moved to Projects, Sessions, or Jobs** (`contexts`, `skills`, `worker.sandbox`, `worker.remoteControl`, `orchestrator.instructions.sessionsFrom`). See [Settings moved to Projects, Sessions, and Jobs](./upgrade-2026.12.2-changes.md#settings-moved-to-projects-sessions-and-jobs).

   ```bash
   kubectl get agents,agenttemplates -A -o json | jq -r '.items[] | select(.spec.contexts or .spec.skills or .spec.worker.sandbox or .spec.worker.remoteControl or .spec.orchestrator.instructions.sessionsFrom) | [.kind, .metadata.namespace, .metadata.name] | @tsv'
   ```

   Copy `contexts`, `skills`, and `credentials` that are not the sign-in of the engine to the `Project` now; `2026.12.1` already has these fields there. Note the allow-lists of `worker.sandbox` and the MCP servers of `spec.config`: their new fields exist only after the CRDs are applied (step 3).

6. **Find `Project` objects with a Git context that has `sync` or `secretRef`.** Only `Project.spec.repos` is sent to the Agent pod's `repo-sync`. After upgrading to `2026.12.4`, a `Project` with a Git context whose `secretRef` no repository under `spec.repos` uses for the same host reports `Valid=False` with reason `GitSecretUnresolved`; `sync` on such a context gives `GitSyncIgnored`. On `2026.12.2` without the hotfix it reports `Valid=True`, and every run fails with `the Agent has no Git repository on this host with Secret "<name>"; a job uses only credentials of its Agent`.

   ```bash
   kubectl get projects.kubeadp.io -A -o json | jq -r '.items[] | . as $p | (.spec.contexts // [])[] | select(.type == "Git" and (.git.sync.enabled == true or .git.secretRef != null)) | "\($p.metadata.namespace)/\($p.metadata.name)\t\(.name)\t\(.git.repository)"'
   ```

   Move each listed `git` block into `Project.spec.repos[]` (with `name` and `git`) **before** restarting Agents.

7. **Check CronJobs without `spec.model`**, and add `spec.model` to each. See [Mandatory model](./upgrade-2026.12.2-changes.md#the-model-is-mandatory).

   ```bash
   kubectl get cronjobs.kubeadp.io -A -o json | jq -r '.items[] | select(.spec.jobTemplate.spec.model | not) | [.metadata.namespace, .metadata.name] | @tsv'
   ```

8. **Find `AgentSession` objects with `spec.grants.serviceAccount: true`.** See [Sessions no longer get the Agent account](./upgrade-2026.12.2-changes.md#sessions-no-longer-get-the-account-of-the-agent).

   ```bash
   kubectl get agentsessions -A -o json | jq -r '.items[] | select(.spec.grants.serviceAccount == true) | [.metadata.namespace, .metadata.name] | @tsv'
   ```

9. **Check Agents using a template while setting `spec.engine`**, and ensure each template has `spec.engine` set and no unintended `teamRef` restriction. See [Agent templates](./upgrade-2026.12.2-changes.md#agent-templates-are-types-of-agents).

   ```bash
   kubectl get agents -A -o json | jq -r '.items[] | select(.spec.templateRef and .spec.engine) | [.metadata.namespace, .metadata.name, .spec.engine, .spec.templateRef.name] | @tsv'
   ```

10. **Search instruction files, prompts, and scripts for `/workspace/<repository>`** and replace with `/workspace/<project>/contexts/<repository>`. Replace repository names in `spec.project` with the `Project` object name, and rename any `Project` named `projects` or `sessions`. See [Workspace folders](./upgrade-2026.12.2-changes.md#folders-of-the-workspace).
11. **Delete finished Jobs that still carry `spec.templateRef` and no `spec.agentRef`.** Active template Jobs should be migrated to an Agent. See [Jobs no longer use `templateRef`](./upgrade-2026.12.2-changes.md#jobs-no-longer-use-templateref).

    ```bash
    kubectl get jobs.kubeadp.io -A -o json | jq -r '.items[] | select(.spec.templateRef != null and (.spec.agentRef == null or .spec.agentRef.name == "")) | [.metadata.namespace, .metadata.name, .status.phase] | @tsv'
    ```
12. **Find all objects still using any removed or moved field** (legacy image, command, `webTerminal`, `share`, `jobsDirName`, `reposRoot`, `defaultBaseBranch`, `legacySessionPrefix`, `claudeConfigDir`). See [Find objects using removed fields](./upgrade-2026.12.2-changes.md#find-objects-using-removed-fields).

## 2. Apply the 2026.12.2 CRDs

Helm does not upgrade CRDs automatically. `--force-conflicts` is required because the initial Helm install owns the CRDs.

```bash
helm show crds oci://ghcr.io/cjblackout/helm-charts/kubeadp --version 2026.12.4 \
  | kubectl apply --server-side --force-conflicts -f -
```

Each `customresourcedefinition.apiextensions.k8s.io/...` line reports success.

## 3. Update manifests and Helm values

Do the first two before `helm upgrade`, so that no Agent starts with the wrong engine or without its access.

1. Set `spec.agentDefaults.engine` on `KubeadpConfig/cluster` if step 1 listed it.
2. Write the settings saved in step 1 to their new fields: `worker.sandbox.roPaths` to `Project.spec.grants.roPaths`, `worker.sandbox.envAllow` to `Project.spec.grants.env`, and MCP servers to `Project.spec.mcpServers` (or the same fields of a single `AgentSession` or `Job`).
3. Move any inline credentials out of `https://user:password@...` URLs in Git repositories, URL contexts, and skills into `secretRef`. The API server refuses embedded URL credentials.
4. Remove `spec.executorImage` from Agents/templates and `agent.executorImage` (plus `--default-executor-image` / `KUBEADP_DEFAULT_EXECUTOR_IMAGE`) from Helm values. Rebuild custom tools `FROM ghcr.io/cjblackout/kubeadp-agent:2026.12.2` and reference them via `spec.kubeadpImage`. See [Removed `executorImage`](./upgrade-2026.12.2-changes.md#executorimage-removed).
5. Remove `spec.serviceAccountName` from Agents/templates and retarget existing `RoleBinding` subjects to `kubeadp-agent-<name>`. See [Removed `serviceAccountName`](./upgrade-2026.12.2-changes.md#serviceaccountname-removed).
6. Replace `AgentSession.spec.grants.serviceAccount` and `grants.team` with `spec.access`. See [Sessions no longer get the Agent account](./upgrade-2026.12.2-changes.md#sessions-no-longer-get-the-account-of-the-agent).
7. Remove `podSpec.systemContainers.openCodeInit` and `gitInit` (remaining keys: `contextInit`, `repoSync`, `pluginInit`).
8. Remove `AgentSession.spec.hindsight.autoRecall` and move any removed memory bank overrides to `Project.spec.hindsight.bank`. See [Memory bank](./upgrade-2026.12.2-changes.md#the-memory-bank-is-the-bank-of-the-project) and [Sessions no longer recall memory](./upgrade-2026.12.2-changes.md#sessions-no-longer-recall-memory).
9. Remove trimmed `Team` fields (`spec.suspend`, `spec.defaults`, `spec.a2a.maxMessageBytes`, `spec.a2a.rateLimit`). See [Team fields trimmed](./upgrade-2026.12.2-changes.md#team-fields-trimmed).
10. Move `spec.orchestrator` to `spec.sessions` (never set both on the same object). See [`spec.role` and `spec.orchestrator`](./upgrade-2026.12.2-changes.md#specrole-replaced-by-spechosts).
11. Remove `spec.grants.rwPaths: [/workspace]` from `AgentSession` manifests when recreating them, and recreate `spec.repo` sessions without `spec.repo` if they should use the Project repository.
12. Add `model` to every entry of `tracker.config.agents` in your Helm values if you use the tracker bridge.
13. On clusters with a custom ServiceAccount issuer (such as EKS or GKE), set `controller.access.apiAudiences` in Helm values. See [Run access](./upgrade-2026.12.2-changes.md#run-access-specaccess).

## 4. Upgrade the Helm release

```bash
helm upgrade kubeadp oci://ghcr.io/cjblackout/helm-charts/kubeadp \
  --version 2026.12.4 \
  --namespace kubeadp-system \
  --skip-crds -f values.yaml
```

Helm prints `STATUS: deployed` after the preflight hook passes.

## 5. Afterwards

1. **Restart Agent deployments** if any pods still run under a legacy ServiceAccount (`kubectl rollout restart deployment/<agent>-server`). Until restarted, their A2A mesh requests are refused.
2. **Verify deployments and conditions:**

   ```bash
   kubectl rollout status deployment -n kubeadp-system
   kubectl get agents -A
   ```

   `kubectl get agents -A` prints `READY` from `status.ready` (`true` when the deployment and worker are ready). A healthy active Agent reports these conditions:

   | Condition | Status | Reason |
   | --- | --- | --- |
   | `Ready` | `True` | follows `status.ready` |
   | `ServerReady` | `True` | `DeploymentReady` |
   | `ServerHealthy` | `True` | `DeploymentHealthy` |
   | `WorkerReachable` | `True` | worker reachable |
   | `Suspended` | `False` | `Active` |
   | `TemplateValid` | `True` (only when `spec.templateRef` is set) | `Valid` |

   - On `2026.12.2` without the hotfix, the `Ready` condition may be missing or stay `False` (`InitFailed`) after an init container failed once; the column `READY` is right there.
   - Check that no Agent reports `EngineValid=False` (`EngineChanged`), `TemplateValid=False`, or `DeprecatedOrchestrator=True`.
   - Check `Project` `Valid` conditions (`Valid=False` with `GitSecretUnresolved` means a Git context uses a `secretRef` that no `spec.repos` entry covers for the same host):

   ```bash
   kubectl get projects.kubeadp.io -A -o jsonpath='{range .items[*]}{.metadata.namespace}{"/"}{.metadata.name}{"\t"}{range .status.conditions[?(@.type=="Valid")]}{.status}{"\t"}{.reason}{end}{"\n"}{end}'
   ```

3. **Delete the removed `Registry` CRD** (this deletes all `Registry` objects):

   ```bash
   kubectl delete crd registries.kubeadp.io
   ```

4. **Delete leftover `default` Projects** that no Agent references:

   ```bash
   kubectl get projects.kubeadp.io -A -o json | jq -r '.items[] | select(.metadata.name == "default" and .spec.description == "Created for Agents without a Project") | [.metadata.namespace, .metadata.name] | @tsv'
   ```

5. **Clean up unused 2026.12.1 checkouts in `/workspace/.roots`** only after confirming no worktrees point outside them:

   ```bash
   kubectl -n <namespace> exec deploy/<agent>-server -c repo-sync -- sh -c '
     for r in /workspace/.roots/*; do
       grep -q "root = \"$r\"" /etc/kubeadp-agent/repo-sync.toml && continue
       echo "unused: $r"; git -C "$r" worktree list
     done'
   # for a listed folder that has no worktrees outside of it:
   kubectl -n <namespace> exec deploy/<agent>-server -c kubeadp-agent -- rm -rf /workspace/.roots/<name>
   ```

6. **Update automation to server-only `kubeadp-cli` commands** (`--agent <agent> job start ...` instead of `--remote http://127.0.0.1:4096 ...`). See [`kubeadp-cli` server-only commands](./upgrade-2026.12.2-changes.md#kubeadp-cli-server-only-commands).

## Argo CD and other GitOps tools

See [GitOps with Argo CD](../recipes/gitops-argo-cd.md) for the base setup.

### Order for separate applications

Pause auto-sync on all kubeadp applications before upgrading, then sync in this order:

| Order | Application / step | Notes |
| --- | --- | --- |
| 1 | Pre-CRD backup and migration | Complete section 1 before any CRD update. |
| 2 | CRDs application | Apply with `ServerSideApply=true`. Wait until all CRDs are established. |
| 3 | Object manifests application | Sync updated `KubeadpConfig`, `Team`, `Project`, `AgentTemplate`, `Agent`, `CronJob`, and `A2APolicy` manifests. |
| 4 | Operator (Helm chart) application | Run after the CRD application has synced. |

- Helm does not upgrade CRDs during `helm upgrade`; use server-side apply for the CRD application.
- The chart preflight hook (`helm.sh/hook: pre-install,pre-upgrade`, weights `-5` and `0`) runs as a `PreSync` hook of the operator application. With separate applications, preflight runs **after** the CRD application has synced and checks that `teams.kubeadp.io` and `a2apolicies.kubeadp.io` exist, `agents.kubeadp.io` has `spec.teamRef`, and every `Agent` references an existing `Team`.

### Stale `managedFields` from client-side apply

Objects first written with client-side apply keep `managedFields` entries with `operation: Update`. After the new CRDs drop removed fields, server-side diff and apply fail in two ways:

| Symptom | Cause |
| --- | --- |
| Server-side diff fails with `field not declared in schema` (for example `.spec.role`); app goes `Unknown` | Stale field list in `metadata.managedFields` |
| Removed fields stay on the object and fail validation (for example `spec.sessions` and `spec.orchestrator` both set) | Old `Update` field manager still owns fields dropped from Git |

Find affected objects (checks only `operation: Update` entries without a `subresource` whose `fieldsV1` lists a `spec` field removed in `2026.12.2`, see [Changes in 2026.12.2](./upgrade-2026.12.2-changes.md)). `--show-managed-fields` is required because `kubectl get` hides `metadata.managedFields` by default:

```bash
# Confirm the output includes managedFields (must be > 0 when Agents exist)
kubectl get agents -A --show-managed-fields -o json | jq '[.items[] | select((.metadata.managedFields // []) | length > 0)] | length'

kubectl get agents,agenttemplates,kubeadpconfigs,agentsessions,jobs.kubeadp.io,cronjobs.kubeadp.io,teams -A --show-managed-fields -o json | jq -r '
  def has_spec_field($f; $path):
    reduce ($path | split("."))[] as $k ($f["f:spec"]; if type == "object" then .["f:" + $k] else null end) != null;
  {
    "Agent": ["role","contexts","skills","executorImage","serviceAccountName","agentImage","attachImage","command","webTerminal","share","worker.defaultModel","worker.defaultEngine","worker.maxParallel","worker.jobsDirName","worker.reposRoot","worker.defaultBaseBranch","worker.sandbox","worker.remoteControl","worker.hindsight.bank","orchestrator.adoption","orchestrator.webTerminal","orchestrator.instructions.sessionsFrom","orchestrator.supervisor.legacySessionPrefix","orchestrator.supervisor.claudeConfigDir","podSpec.systemContainers.openCodeInit","podSpec.systemContainers.gitInit","quota.provider.onStale"],
    "AgentTemplate": ["role","contexts","skills","executorImage","serviceAccountName","agentImage","attachImage","command","webTerminal","worker.defaultModel","worker.defaultEngine","worker.maxParallel","worker.jobsDirName","worker.reposRoot","worker.defaultBaseBranch","worker.sandbox","worker.remoteControl","worker.hindsight.bank","orchestrator.adoption","orchestrator.webTerminal","orchestrator.instructions.sessionsFrom","orchestrator.supervisor.legacySessionPrefix","orchestrator.supervisor.claudeConfigDir","podSpec.systemContainers.openCodeInit","podSpec.systemContainers.gitInit","quota.provider.onStale"],
    "KubeadpConfig": ["workerDefaults.defaultModel","workerDefaults.defaultEngine","workerDefaults.maxParallel","workerDefaults.jobsDirName","workerDefaults.reposRoot","workerDefaults.defaultBaseBranch","workerDefaults.hindsight.bank","jobDefaults.model","jobDefaults.hindsight.bank"],
    "AgentSession": ["grants.serviceAccount","grants.team","hindsight.bank","hindsight.autoRecall"],
    "Job": ["templateRef","hindsight.bank"],
    "CronJob": ["jobTemplate.spec.hindsight.bank"],
    "Team": ["suspend","defaults","a2a.maxMessageBytes","a2a.rateLimit"]
  } as $removed
  | .items[]
  | . as $obj
  | ($removed[$obj.kind] // []) as $fields
  | [
      ($obj.metadata.managedFields // [])[]
      | select(.operation == "Update" and ((.subresource // "") == ""))
      | .fieldsV1 as $f
      | .manager as $m
      | $fields[]
      | select(has_spec_field($f; .))
      | "\($m):spec.\(.)"
    ]
  | select(length > 0)
  | "\($obj.kind)\t\($obj.metadata.namespace // "-")/\($obj.metadata.name)\t\(unique | join(","))"
'
```

Repair each listed object in order of least damage:

```bash
# 1. Back up the object (including managedFields) before changing anything
kubectl get <kind>/<name> -n <namespace> --show-managed-fields -o yaml > <kind>-<name>.yaml

# 2. Clear stale managedFields (keeps metadata, finalizers, and tracking annotations), then sync again
kubectl patch <kind>/<name> -n <namespace> --type=json \
  -p '[{"op":"replace","path":"/metadata/managedFields","value":[{}]}]'
```

After syncing again, check whether removed or conflicting fields are still present: run `kubectl get <kind>/<name> -n <namespace> -o yaml` and confirm the sync reports no validation or `field not declared in schema` error. **Only** if removed or conflicting fields remain on the object, replace `/spec`:

```bash
# 3. Only if step 2 left removed or conflicting fields: replace /spec with the spec rendered from Git
kubectl patch <kind>/<name> -n <namespace> --type=json \
  -p "[{\"op\":\"replace\",\"path\":\"/spec\",\"value\":$(yq -o=json '.spec' manifest.yaml)}]"
```

> **Warning:** Each step overwrites different data:
> - Replacing `/metadata/managedFields` drops field-ownership tracking; the next server-side apply reclaims the fields declared in Git.
> - Replacing `/spec` **overwrites the entire `.spec`** with `manifest.yaml` and deletes any `.spec` fields missing from that file (including live changes made outside Git). It preserves `metadata.finalizers`, `metadata.annotations` (including Argo CD tracking annotations), and `status`.
> - Syncing once with Argo CD `Replace=true` replaces the entire resource object, not only `/spec`.

## Related pages

- [Changes in 2026.12.2](./upgrade-2026.12.2-changes.md)
- [Upgrade kubeadp](./upgrade.md)
- [Backup and restore](./backup-and-restore.md)
