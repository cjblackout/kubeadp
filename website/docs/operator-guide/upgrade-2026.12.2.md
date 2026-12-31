---
title: Upgrade to 2026.12.2
description: "Step-by-step operator checklist to upgrade kubeadp from 2026.12.1 to 2026.12.2 without losing settings or data."
---

# Upgrading to 2026.12.2

This checklist walks through upgrading an existing kubeadp `2026.12.1` cluster to `2026.12.2` in the exact order required so removed fields are copied before the new CRDs drop them. `2026.12.1` is the oldest supported starting version; upgrade older installations to `2026.12.1` first. For full old-vs-new details on every topic, see [Changes in 2026.12.2](./upgrade-2026.12.2-changes.md).

> **Warning:** Contexts, skills, and MCP servers on Agents and templates, `worker.sandbox` allow-lists, and `worker.defaultEngine` are dropped by the API server when the object is written after applying the new CRDs. Complete **Before the CRDs** first.

## 1. Before the CRDs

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

6. **Check CronJobs without `spec.model`**, and add `spec.model` to each. See [Mandatory model](./upgrade-2026.12.2-changes.md#the-model-is-mandatory).

   ```bash
   kubectl get cronjobs.kubeadp.io -A -o json | jq -r '.items[] | select(.spec.jobTemplate.spec.model | not) | [.metadata.namespace, .metadata.name] | @tsv'
   ```

7. **Find `AgentSession` objects with `spec.grants.serviceAccount: true`.** See [Sessions no longer get the Agent account](./upgrade-2026.12.2-changes.md#sessions-no-longer-get-the-account-of-the-agent).

   ```bash
   kubectl get agentsessions -A -o json | jq -r '.items[] | select(.spec.grants.serviceAccount == true) | [.metadata.namespace, .metadata.name] | @tsv'
   ```

8. **Check Agents using a template while setting `spec.engine`**, and ensure each template has `spec.engine` set and no unintended `teamRef` restriction. See [Agent templates](./upgrade-2026.12.2-changes.md#agent-templates-are-types-of-agents).

   ```bash
   kubectl get agents -A -o json | jq -r '.items[] | select(.spec.templateRef and .spec.engine) | [.metadata.namespace, .metadata.name, .spec.engine, .spec.templateRef.name] | @tsv'
   ```

9. **Search instruction files, prompts, and scripts for `/workspace/<repository>`** and replace with `/workspace/<project>/contexts/<repository>`. Replace repository names in `spec.project` with the `Project` object name, and rename any `Project` named `projects` or `sessions`. See [Workspace folders](./upgrade-2026.12.2-changes.md#folders-of-the-workspace).
10. **Delete finished Jobs that still carry `spec.templateRef` and no `spec.agentRef`.** Active template Jobs should be migrated to an Agent. See [Jobs no longer use `templateRef`](./upgrade-2026.12.2-changes.md#jobs-no-longer-use-templateref).

    ```bash
    kubectl get jobs.kubeadp.io -A -o json | jq -r '.items[] | select(.spec.templateRef != null and (.spec.agentRef == null or .spec.agentRef.name == "")) | [.metadata.namespace, .metadata.name, .status.phase] | @tsv'
    ```
11. **Find all objects still using any removed or moved field** (legacy image, command, `webTerminal`, `share`, `jobsDirName`, `reposRoot`, `defaultBaseBranch`, `legacySessionPrefix`, `claudeConfigDir`). See [Find objects using removed fields](./upgrade-2026.12.2-changes.md#find-objects-using-removed-fields).

## 2. Apply the 2026.12.2 CRDs

Helm does not upgrade CRDs automatically. `--force-conflicts` is required because the initial Helm install owns the CRDs.

```bash
helm show crds oci://ghcr.io/cjblackout/helm-charts/kubeadp --version 2026.12.2 \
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
  --version 2026.12.2 \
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

   Every controller, server, and active Agent reports `Ready=True` and `WorkerReachable=True`. Check that no Agent reports `EngineValid=False` (`EngineChanged`), `TemplateValid=False`, or `DeprecatedOrchestrator=True`.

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

## Related pages

- [Changes in 2026.12.2](./upgrade-2026.12.2-changes.md)
- [Upgrade kubeadp](./upgrade.md)
- [Backup and restore](./backup-and-restore.md)
