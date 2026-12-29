# Operations

This document covers operational health diagnostics, retention policies, state recovery, resource management, and deployment maintenance for kubeadp-cli.

## Health and Capacity Inspection

- `kubeadp-cli agent info <agent>`: Inspects server runtime status, active configuration values, disk space on `/workspace` and state roots, memory allocation, and toolchain versions.
- `kubeadp-cli agent projects <agent>`: Displays repository projects under `/workspace`, showing current tracking branch, HEAD commit hash, and active/total job counts.
- `kubeadp-cli agent quota <agent>`: Reads quota snapshots and policy admission decision from the kubeadp server (`GET /api/v1/namespaces/{ns}/agents/{agent}/quota`). Use `kubeadp-cli agent quota-refresh <agent>` to refresh snapshots on demand.
- `kubeadp-cli agent models <agent>`: Queries the underlying engine binary to verify model availability and system aliases.

## Logs and State Management

- **Logs**: Captured in `<state_root>/logs/<job_id>.log`. By default, logs for terminal non-`Done` jobs are preserved indefinitely for post-mortem auditing.
- **State database**: `<state_root>/state.sqlite` persists job metadata across daemon restarts. Backups can be taken live while in WAL mode (`sqlite3 state.sqlite ".backup state-backup.sqlite"`).

## Retention and Cleanup Policies

- **Explicit removal (`kubeadp-cli job clean <id>`)**:
  - Deletes `<workspace_root>/<project>/jobs/<id>`, drops branch `job/<id>`, and deletes the SQLite row.
  - Refusal: Refuses deletion if the job is `Running` or contains uncommitted modifications/untracked files, unless `--force` is supplied.
  - Kept-worktree rule: If `git worktree remove` fails and non-git files remain, the directory is preserved, a warning is emitted with manual `rm -rf` instructions, and the database record remains intact.
  - Log retention: Retains `<id>.log` unless `--purge-log` is specified.
- **Garbage collection (`kubeadp-cli agent gc <agent>`)**:
  - Scans terminal jobs older than `--older-than` (default 14 days).
  - Skips dirty worktrees without force.
  - Preserves logs of non-`Done` jobs unless `--purge-logs` is explicitly passed.
  - Supports `--dry-run` to preview deletions and `--max-jobs <N>` to cap total retained historical jobs (minimum retention floor of 24 hours).

## Folders That Must Not Be Edited

- `/workspace/.roots` is the source of the history of every job and session. Deleting it, or running `git gc --prune=now` in it, breaks their repositories. repo-sync repairs a damaged one in place.
- `/workspace/.agent-repos` holds the commits of the jobs.

A session whose repository is borrowed from a lost source works again after repo-sync has fetched it; own commits are not affected.

## Recovery Procedures

- **Server restart during active jobs**:
  The server re-evaluates PIDs against `/proc/<pid>/stat` start times on startup. Jobs whose recorded process is gone transition to `SelfTerminated` or `Failed` upon the next status computation; worktrees remain intact for subsequent `retry`.
- **Orphaned worktrees and branches**:
  If a job row was removed without worktree cleanup, prune Git bookkeeping:
  ```bash
  rm -rf /workspace/<project>/jobs/<job_id>
  git -C /workspace/.agent-repos/<project>/<context>.git worktree prune
  git -C /workspace/.agent-repos/<project>/<context>.git branch -D job/<job_id>
  ```
- **Hung or self-terminated jobs**:
  1. Terminate unresponsive execution: `kubeadp-cli job kill <job_id>`. Sends SIGTERM, followed by SIGKILL if the process fails to exit within 5 seconds.
   2. Resume execution: `kubeadp-cli job retry <job_id> --prompt "Continue execution"`. Relaunches the engine in the existing worktree with incremented `retry_count`.

## Disk and Resource Considerations

- **Kata VM memory**: The Kata VM RAM backing the server resides in the host node's `/dev/shm`. The memory limit in the worker manifest is set to 4Gi to avoid filling `/dev/shm` on nodes hosting multiple sandboxes.
- **Disk growth**: Long-running test builds or uncleaned worktrees consume space on `/workspace` (50Gi PVC). Regularly run `kubeadp-cli agent gc <agent> --older-than 7d` to prune unneeded worktrees.

## Monitoring Signals

- Track active jobs against `AGENT_RUN_MAX_PARALLEL` capacity.
- Monitor log files for quota exhaustion warnings (`quota-exhausted` state).
- Running jobs idle longer than `AGENT_RUN_STALL_MINUTES` (default 20m) with zero active child processes are marked `possibly_stalled` in status output.

## Server Upgrade and Rollback

Deployments use `strategy: Recreate` due to ReadWriteOnce volume attachments:
1. Update the container image in the worker manifest.
2. Allow up to 60 seconds (`terminationGracePeriodSeconds`) for `AGENT_RUN_SHUTDOWN_GRACE` (default 25s) to signal active `antigravity` processes to persist conversation state before the pod terminates.
3. Verify new pod startup with `kubeadp-cli agent info <agent>`.

