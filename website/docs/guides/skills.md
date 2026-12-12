---
slug: /features/skills
sidebar_position: 2
title: Skills
description: Load reusable agent capabilities from SKILL.md files, in your workspace or from external Git repositories
---

# Skills

Skills are reusable agent capabilities defined as `SKILL.md` files (Markdown with YAML front matter). kubeadp lets you bundle skills into an Agent: from the project repository, and from external Git repositories referenced in the Agent spec.

Skills are semantically different from Contexts:
- **Contexts** provide knowledge ("what the agent knows")
- **Skills** provide capabilities ("what the agent can do")

## Engine support

The two approaches below are wired through OpenCode's skill discovery. The other engines have no CRD-level skill field, so you make skills available to them by adding the relevant instruction files to the repository the harness reads:

| Engine | CRD `skills[]` field | Built-in discovery format |
|--------|----------------------|---------------------------|
| OpenCode | Injected into the harness `skills.paths` config | `.opencode/skills/` or `.agents/skills/` directories in the repository |
| Claude Code | Not wired | Instructions loaded from `CLAUDE.md` files |
| Antigravity | Not wired | Instructions loaded from `AGENTS.md` files |

For Claude Code and Antigravity, any repository content you want the harness to treat as a capability belongs in the instruction files the engine loads — the platform does not transform `SKILL.md` files for those engines.

## Two Ways to Use Skills

| Approach | How | Best for |
|----------|-----|----------|
| **File-based (workspace)** | Place skills in your project repo's `.opencode/skills/` or `.agents/skills/` directory (OpenCode engine) | Team-owned skills that live alongside your code |
| **CRD `skills[]` field** | Reference external Git repositories in the Agent spec (OpenCode engine) | Shared/public skills from other repositories |

### File-based skills (workspace directory)

If your project repository already contains skills in the OpenCode directory structure, they are **automatically discovered** when an OpenCode-engine Agent starts — no additional CRD configuration needed.

For example, a repository checked out via a [Git context](contexts.md) may define skills at `.opencode/skills/`:

```
kubeadp-agent/
└── .opencode/
    └── skills/
        ├── github-respond/SKILL.md
        ├── opencode-update/SKILL.md
        ├── pr-review/SKILL.md
        ├── slack-respond/SKILL.md
        └── tiny-refactor/SKILL.md
```

Mount the repo to your workspace root via a Git context, and all skills are loaded automatically:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: my-agent
spec:
  workspaceDir: /workspace
  contexts:
  - name: my-project
    type: Git
    git:
      repository: https://github.com/my-org/api-agent.git
      ref: main
    mountPath: .    # mounts to /workspace
```

Since the repo is mounted at the workspace root (`/workspace`), the `.opencode/skills/` directory ends up at `/workspace/.opencode/skills/` — exactly where the OpenCode harness expects it.

### External skills (CRD `skills[]` field)

For skills maintained in **separate repositories** — such as community skills, organization-wide shared skills, or third-party skill collections — use the `skills[]` field in the Agent spec. The controller clones these repositories and injects them into the OpenCode harness's skill discovery paths. This field is OpenCode-specific; see [Engine support](#engine-support).

Both approaches work side by side. You can have project-local skills in your workspace **and** reference external skills via the CRD — they are all available to the harness.

## Basic Usage

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: skilled-agent
spec:
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  skills:
  - name: official-skills
    git:
      repository: https://github.com/my-org/agent-skills.git
      ref: main
      path: skills/
      names:
      - frontend-design
      - webapp-testing
```

## Select Specific Skills

Use the `names` field to include only specific skills from a repository. If omitted, all skills under `path` are included:

```yaml
skills:
- name: team-skills
  git:
    repository: https://github.com/my-org/ai-skills.git
    path: engineering/
    names:
    - code-review
    - testing-strategy
```

## Private Repositories

Use `secretRef` for authentication (same Secret format as Git contexts):

```yaml
skills:
- name: internal-skills
  git:
    repository: https://github.com/my-org/private-skills.git
    ref: v2.0.0
    secretRef:
      name: github-pat
```

## How It Works

1. The controller clones skill Git repositories via `git-init` init containers
2. Skills are mounted at `/skills/{source-name}/` in the Agent pod
3. The controller auto-injects `skills.paths` into the OpenCode harness config
4. OpenCode discovers `SKILL.md` files and makes them available to the Agent as capabilities

## Skills in Templates

Skills can be defined in AgentTemplates and inherited by Agents. Agent-level skills replace template-level skills (same merge strategy as contexts):

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: AgentTemplate
metadata:
  name: base-template
spec:
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  skills:
  - name: org-standards
    git:
      repository: https://github.com/my-org/standards-skills.git
```

## Field Reference

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `name` | string | (required) | Unique identifier for this skill source |
| `git.repository` | string | (required) | Git URL (https://, http://, or git@) |
| `git.ref` | string | HEAD | Branch, tag, or commit SHA |
| `git.path` | string | (root) | Base directory in repo where skills are located |
| `git.names` | []string | (all) | Specific skill directories to include |
| `git.depth` | int | 1 | Clone depth (1=shallow, 0=full) |
| `git.recurseSubmodules` | bool | false | Clone submodules recursively |
| `git.secretRef.name` | string | - | Secret for Git authentication |
