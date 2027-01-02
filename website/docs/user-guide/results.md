---
title: Results
description: Turn a finished Job's diff into commits, patches, archives, follow-up forks, or a pull request.
---

After a Job finishes, its changes live on its isolated branch (`job/<id>`) inside the Agent's workspace. Use this workflow to inspect what changed, export it accurately (including file deletions), and move it into a pull request. If you delete the Job before exporting or pushing, its worktree and uncommitted edits are removed unless you retained the worker job.

## 1. Review the diff and files

Open the **Diff** tab on the Job detail page (or run `kubeadp-cli job diff <job> -n <ns>`). Check the **Files** tab to inspect full files, and run **Delete Untracked Files** from **Actions** if the Agent left scratch files behind. To request an automated second check before committing, click **Review** in **Actions**, which starts a new Job tagged with `kubeadp.io/reviewed-from`. The review reads the folder of this Job; the sandbox does not let it change a file.

## 2. Choose how to take the changes out

Use **patch export** (`format=patch` or `kubeadp-cli job diff`) unless you specifically want a tar archive of changed files.

| Method | Git history included? | Handles deleted files? | When to use it |
| --- | --- | --- | --- |
| **Patch** (`?format=patch` or `job diff`) | Yes (`git format-patch`) / No (unified diff) | Yes (`git am` / `git apply`) | Best way to apply changes cleanly to a local clone and open a pull request. |
| **Tar archive** (console **Export**, default `?format=tar`) | No (changed files only) | No — lists them in `.agent-run-deleted` | Quick snapshot download when you do not need Git commits or automatic deletions. |
| **Commit** | Yes (inside worktree) | Yes | Save uncommitted edits on the Job's `job/<id>` branch before continuing. |
| **Fork** | Yes (new Job) | Yes | Explore an alternative approach without changing this Job's worktree. |

## 3. Apply changes locally and open a pull request

**Recommended (preserves deletions and commits):**

```bash
git checkout -b fix/pagination
kubeadp-cli job diff fix-pagination -n demo > fix-pagination.patch
git apply fix-pagination.patch
git status
git add -A && git commit -m "fix: handle pagination edge case"
git push -u origin fix/pagination
```

Or use the server patch export endpoint (`GET /api/v1/namespaces/demo/jobs/fix-pagination/export?format=patch`) and apply it with `git am` to keep the Job's commits.

**Using console Export (tar archive):**

1. On the Job detail page, open **Actions** and click **Export** (if uncommitted changes exist, enter a commit message and click **Commit and Export**).
2. Extract `<name>.tar.gz` into a new branch of your local clone.
3. If the archive contains `.agent-run-deleted`, delete every path listed inside it manually, then remove `.agent-run-deleted` before committing.

## 4. Push directly with a Git credential

To let a Job push its own branch, attach either an HTTPS token Secret (`username` + `password` keys) or an SSH private key Secret (`ssh-privatekey`) as a per-run credential. Never embed tokens inside Git URLs.

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: repo-push-token
  namespace: demo
type: Opaque
stringData:
  password: YOUR_SCOPED_PAT
---
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: web-app
  namespace: demo
spec:
  contexts:
    - name: api
      type: Git
      git:
        repository: https://github.com/example/api.git
        secretRef:
          name: repo-push-token
  credentials:
    - name: git-push-token
      env: GITHUB_TOKEN
      secretRef:
        name: repo-push-token
        key: password
```

In your Job prompt (or a **Retry** / **Message**), ask explicitly:

> Commit your changes on branch `job/<id>`, push it to `origin` using `$GITHUB_TOKEN` (do not push to `main`), and report the pushed branch name.

:::warning Scope push tokens narrowly
Give Agents a token limited to the target repository and branch permissions needed for pull requests. Never commit tokens into the worktree.
:::

## Permissions needed

Your Kubernetes role needs these rights on `kubeadp.io` to review and export results:

| Action | Verb | Resource / subresource |
| --- | --- | --- |
| View diff (`job diff` / **Diff** tab) | `get` | `jobs/diff` |
| Download patch or tar archive (**Export**) | `get` | `jobs/export` |
| Commit changes (**Commit** or **Commit and Export**) | `update` | `jobs/commit` |
| Delete untracked files | `update` | `jobs/discard` |
| Create a review Job (**Review**) | `update` | `jobs/review` |
| Fork into a new Job (**Fork**) | `update` | `jobs/fork` |

## Related pages

- [Follow a job](follow-a-job.md) — confirm worker status and read the **Diff** and **Files** tabs.
- [Job actions](job-actions.md) — full reference for **Commit**, **Export**, **Fork**, **Review**, and **Delete Untracked Files**.
- [Skills, MCP servers, and credentials](skills-mcp-credentials.md) — attach per-run credentials safely.
