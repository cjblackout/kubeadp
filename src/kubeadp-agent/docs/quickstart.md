# Quickstart

This document provides a sequential walkthrough of executing an agent task from start to completion using the kubeadp-cli CLI.

## Prerequisites
- Executable `kubeadp-cli` client binary.
- Network access to the kubeadp server (`export KUBEADP_SERVER="https://kubeadp.example.org"`, or log in with `kubeadp-cli auth login`).
- Authenticated engine credentials on the server instance (for the default job engine `antigravity`, credentials under `/home/agent/.gemini/antigravity-cli`).

## Execution Workflow
### 1. Job Launch
Submit a task targeting a repository project under the workspace root:
```bash
kubeadp-cli job start --model <model> project-a "Update documentation links"
```
Output:
```text
Creating git worktree at /workspace/project-a/jobs/a1b2c3d4e5f6 on branch 'job/a1b2c3d4e5f6' (from 'HEAD')...
Memory: recall on, retain on, bank project-a
Job 'a1b2c3d4e5f6' started in background.
  PID:      1042
  Worktree: /workspace/project-a/jobs/a1b2c3d4e5f6
  Log:      /home/agent/.agent-run/logs/a1b2c3d4e5f6.log
Run 'kubeadp-cli job status a1b2c3d4e5f6' or 'kubeadp-cli job tail a1b2c3d4e5f6' to monitor.
```

### 2. Status Inspection
Inspect execution state and elapsed runtime:
```bash
kubeadp-cli job status a1b2c3d4e5f6
```
Output:
```text
Job ID:       a1b2c3d4e5f6
Project:      project-a
Status:       running
Elapsed:      15s
Worktree:     /workspace/project-a/jobs/a1b2c3d4e5f6
Branch:       job/a1b2c3d4e5f6
Base Ref:     <commit-sha>
PID:          1042
Model:        <model-id>
Effort:       <low|medium|high>
Conversation: <antigravity-conversation-uuid>
Memory:       recall on, retain on, bank project-a
Prompt:       <prompt text>
```
`Model`, `Effort` and `Conversation` are printed only when recorded for the job.

### 3. Log Following and Waiting
Follow log output live until a terminal state is reached:
```bash
kubeadp-cli job tail a1b2c3d4e5f6
```
Alternatively, block synchronously until completion:
```bash
kubeadp-cli job wait a1b2c3d4e5f6 --timeout 15m
```

### 4. Agent Response Retrieval
Retrieve the final structured result text:
```bash
kubeadp-cli job result a1b2c3d4e5f6
```

### 5. Worktree Modifications
Review changes within the job worktree:
```bash
kubeadp-cli job diff a1b2c3d4e5f6 --stat
```
Output (Git status code, size in bytes, path):
```text
M  21688  docs/DOCS.md
A  14739  docs/cli-reference.md
```

### 6. Commit Creation
Create a Git commit inside the job worktree:
```bash
kubeadp-cli job commit a1b2c3d4e5f6 -m "docs: update documentation links"
```

### 7. Patch Export
Export committed changes to a local patch file on the client host:
```bash
kubeadp-cli job export a1b2c3d4e5f6 --out ./update.patch
```
Output:
```text
  Wrote ./update.patch  (1 commit(s), 1 file(s), +1 -1, 412 B)
```
Apply locally: `git am ./update.patch && git push origin HEAD`.

### 8. Resource Reclamation
Remove the worktree, branch, and metadata row on the server:
```bash
kubeadp-cli job clean a1b2c3d4e5f6
```
