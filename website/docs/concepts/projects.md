---
slug: /features/projects
sidebar_position: 8
title: Projects
description: Namespaced bundles of shared configuration every Agent belongs to
---

A **Project** is a namespaced bundle of shared Agent configuration: a display name, Git repositories, contexts, skills, plugins, credentials and ExternalSecrets. Every Agent belongs to at least one project (default: `default`, which is auto-created).

## What a project bundles

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: frontend
  namespace: agents
spec:
  displayName: Frontend Agents
  repositories:
    - https://github.com/org/web.git
  contexts:
    - name: web
      type: Git
      git: {repository: https://github.com/org/web.git, ref: main}
  skills:
    - {url: https://github.com/org/skills.git, paths: [frontend/SKILL.md]}
  plugins:
    - {name: @org/plugin, version: latest}
  credentials:
    - {host: github.com, secretRef: {name: github-creds}}
```

Agents reference the project with `spec.projects` (`MinItems: 1`, default `default`), and the project's configuration is **prepended** to the Agent's own: the Agent-configurator merges the project's contexts, skills, plugins, credentials and ExternalSecrets into the Agent's configuration before the Agent's own items.

## Workspace layout

Agent workspaces keep repository checkouts under `<workspaceDir>/projects/`. The default project repository is `<workspaceDir>/projects/workspace`, created once by the server on first start (empty initial commit on `main`). When exactly one Git-context repository lives below the workspace directory, a Job resolves its project from it; with several repositories, name the project explicitly.

## Controller behaviour

The project controller maintains the project's status only: it sets the `Valid` condition. The Agent controller performs the injection of the project configuration into each referencing Agent (prepended, as above).

## Deleting a project

Deleting a project does not delete its referenced resources; Agents that reference a deleted project lose the injected configuration and their status reports the missing project. Point the Agent at an existing project before you delete one it uses.
