---
title: Workspace layout
description: Directory structure for Projects, repositories, Jobs, and Sessions inside an Agent workspace.
---

Every Project attached to an Agent has its own folder under `spec.workspaceDir`. Repositories are cloned once and shared across Jobs and Sessions through Git worktrees and object borrowing so disk usage stays bounded.

## Directory tree

```text
<workspaceDir>/
├── .roots/
│   └── <name>/.git                  # Single source of Git objects (written only by repo-sync)
├── .agent-repos/
│   └── <project>/<context>.git      # Bare mirror used to create Job worktrees
└── <project>/
    ├── contexts/
    │   └── <context>/               # Read-only checkout kept current by repo-sync
    ├── jobs/
    │   └── <id>/                    # Isolated Job worktree (branch job/<id>)
    └── sessions/
        └── <id>/                    # Session repository (branch session/<id>)
```

## Key rules

| Path or identifier | Behavior |
| --- | --- |
| `<project>/<context>` | Repository key used by the worker to identify a repository unambiguously across Projects. |
| Empty Project repository | A Project with no Git repositories receives an empty repository at `contexts/<project>`. When the Project later gets a repository of that name, `repo-sync` replaces the folder if it is untouched and keeps it otherwise. |
| `.roots/<name>/.git` | Written exclusively by `repo-sync`. Objects are never deleted, and Jobs and Sessions borrow from it. A borrower keeps the source's objects in `objects/info/alternates` and, at every start, makes its `shallow` file the union of its own boundary lines and the source's, written atomically — so a repository made before its source had a shallow boundary is repaired. |
| Job, Session, and fork IDs | 12 random hexadecimal characters. For a Session, `spec.sessionId` is the engine conversation UUID, not this 12-character ID. |
| Legacy links | Unique repository names keep symlinks under `<workspaceDir>/projects/<name>` so earlier runs keep their paths. |

## Isolation between runs

The `jobs/` and `sessions/` folders exist before the first run starts so the OS sandbox hides sibling worktrees from each run. Contexts with a `mountPath` are written as the first commit of the Job branch so they do not clutter the Job diff. To inspect files in a peer Job's worktree safely, use the read-only jobset commands described in [Follow a job](../user-guide/follow-a-job.md#inspect-files-of-peer-jobs).

## Related pages

- [Architecture](architecture.md) — how `repo-sync` and the Agent share the workspace.
- [Storage and cleanup](../operator-guide/storage-and-cleanup.md) — size PVCs and configure retention cleanup.
- [Contexts and instructions](../user-guide/contexts-and-instructions.md) — how `mountPath` contexts land in a worktree.
