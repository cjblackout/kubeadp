---
title: Dashboard
description: Find your way around the kubeadp web console, header controls, sidebar sections, and empty views.
---

The kubeadp web console gives you one place to start Jobs, open interactive Sessions, schedule Cron Jobs, inspect Agents, and review results without running `kubectl`. Open it whenever you want to track live work or fill out a guided form instead of writing YAML. If you prefer the terminal, you can perform the same actions with `kubeadp-cli` or `kubectl`.

![Dashboard of the console with the sidebar, job counts and agent readiness](/img/console/dashboard.jpg)

## Sidebar navigation

The sidebar groups every page into four sections below **Dashboard**.

| Section | Item | What you do there |
| --- | --- | --- |
| Work | **Jobs** | List, filter, create, and inspect Jobs. |
| Work | **Cron Jobs** | Schedule recurring Jobs, suspend them, or run one immediately. |
| Work | **Sessions** | Open live interactive Sessions and manage share links. |
| Agents | **Agents** | Inspect Agents, their readiness, models, quota, and hosted workloads. |
| Agents | **Templates** | Browse and manage reusable Agent Templates. |
| Agents | **Messaging** | View messaging rules, principals, and the audit log. |
| Organisation | **Projects** | Manage shared repositories, contexts, skills, MCP servers, and credentials. |
| Organisation | **Teams** | Inspect Teams, **Members**, and **Session Hosts**. |
| System | **Roles** | View and edit Kubernetes `Role` and `ClusterRole` permissions. |
| System | **Configuration** | Inspect or change cluster-wide `KubeadpConfig` defaults. |
| System | **Logs** | View control-plane logs (shown only if your role permits reading system logs). |

At the **bottom of the sidebar**, the console shows the **theme switch** (**system**, **light**, or **dark**, saved in your browser) and the current **version**.

## Header controls

The top **header** holds the global controls that apply across every page:

- **Namespace selector** scopes every list and count card to one namespace or **All Namespaces**.
- **Search** (`Ctrl+K`) opens a quick search dialog across resources.
- **Running jobs count** shows how many Jobs are currently `Running` in the selected scope.
- List pages show the red + button (`Create`) to open the creation form (or a menu when a page offers several resource types).

## Dashboard overview

The **Dashboard** home page summarizes the namespace selected in the header. It displays total counts for `Running`, `Queued`, `Completed`, and `Failed` Jobs across the whole selection (not just recent entries), along with recent Jobs, Agent readiness and suspension status, and a Teams summary showing total Teams, valid Teams, and running Jobs.

The dashboard refreshes every 5 seconds while Jobs are `Running`, `Queued`, or `Pending`, and every 30 seconds when idle.

## Permissions and empty views

Every request is checked against your Kubernetes permissions. Items you cannot access do not appear, and controls such as **Logs** or the red + button stay hidden when your role does not grant them. If a request is forbidden, the console shows an error banner; see [Permissions](../operator-guide/permissions.md) to request access.

## Related pages

- [Jobs](jobs.md) — start a Job with the **New Job** form or `kubectl`.
- [Follow a job](follow-a-job.md) — inspect states, transcripts, diffs, files, and logs.
- [Results](results.md) — turn a finished Job's diff into commits, exports, or a pull request.
- [Problems](problems.md) — understand common error messages and banners.
