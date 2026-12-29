---
title: Contexts and instructions
description: Attach Git repositories, files, URLs, ConfigMaps, and instructions to Projects, Jobs, and Sessions.
---

Contexts and instructions give an Agent repositories, background documentation, schemas, and working rules. On a **Project**, **Contexts of type `Git` are the repositories of the Project**—every Job and Session attached to that Project works against them. If you define no contexts on a Job or Session, it inherits the Project's contexts; a same-named entry on the run wins.

## Context types

This table lists the context types you can attach and when to pick each one.

| Type | Source | Typical use |
| --- | --- | --- |
| `Git` | HTTPS/Git repository (with optional `path`, `ref`, `depth`, `secretRef`) | Project repositories, or extra external specs and libraries mounted into a Job. |
| `Text` | Inline text in YAML or the console | Short rules or conventions that fit in a few lines. |
| `ConfigMap` | Key or entire ConfigMap | Shared team docs or checklists managed in Kubernetes. |
| `URL` | Remote HTTP/HTTPS URL | OpenAPI schemas or live documentation fetched at start. |
| `Runtime` | Platform-generated prompt | Explain the kubeadp runtime environment to the Agent. |

For reusable `SKILL.md` directories, use the **Skills** section instead (see [Skills, MCP servers, and credentials](skills-mcp-credentials.md)).

## Add contexts in the console

Use the **New Project** form (select your namespace in the **header**, open **Projects**, and click the red + button) for shared repositories and contexts. Its sections are:

- **Project** and **Contexts** (add `Git` contexts here to register the Project's repositories).
- **Optional Input**: **Instructions**, **Skills**, **MCP Servers**, **Credentials**, and **Plugins**.
- **Optional Settings**: **Sandbox** and **Memory**.

For a single run, expand **Contexts** or **Instructions** inside **New Job**. When saved, the context appears in the resource's detail view and is attached before the Agent starts.

## Add contexts to a Job with YAML

- With a `mountPath` (relative to the Job's worktree), the content is placed in the worktree and written as the first commit of the Job branch so it stays out of the Job diff.
- Without a `mountPath`, the content is appended to the Job's instructions.
- A `URL` context without a `mountPath` is written to `.kubeadp/contexts/<name>` and noted in the instructions.
- A `Git` context on a Job requires an HTTPS URL and a `mountPath`.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: api-client
  namespace: demo
spec:
  agentRef:
    name: backend
  project: web-app
  model: opencode/big-pickle
  description: Generate typed client methods from the attached OpenAPI schema.
  contexts:
    - name: conventions
      type: Text
      text: Use conventional commits and keep error messages explicit.
    - name: api-spec
      type: URL
      mountPath: docs/openapi.yaml
      url:
        source: https://example.org/openapi.yaml
```

## Instructions

Instructions give standing guidance to an Agent or run:

- **Global instructions** come from an Agent's sessions ConfigMap (`global.md` and `session-<name>.md` mounted at `/etc/kubeadp-agent/instructions`). The Agent's `InstructionsLoaded` condition reports whether the worker loaded them (`Loaded`, `NotConfigured`, or `Missing`).
- **Project, Agent, and Job instructions** select a ConfigMap key holding markdown instructions. A Job's `spec.instructions` is appended after Agent and Project instructions.

## Limits and rules

- A Job cannot combine `contexts` with `fromWorktree` pointing at another Job's worktree.
- A Job may only reference Secrets that belong to its Agent.
- A context that cannot be resolved fails the Job with condition reason `ContextError`.
- Inline credentials in a Git repository URL are refused; always use `secretRef`.

## Related pages

- [Skills, MCP servers, and credentials](skills-mcp-credentials.md) — add reusable skills, tool servers, and per-run secrets.
- [Projects and teams](../operator-guide/projects-and-teams.md) — manage shared Project repositories and contexts.
- [Jobs](jobs.md) — start Jobs with contexts and other inputs.
