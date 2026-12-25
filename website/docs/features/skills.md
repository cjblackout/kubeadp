# Skills

Skills are reusable AI agent capabilities defined as SKILL.md files (Markdown with YAML frontmatter).

Skills are semantically different from Contexts:
- **Contexts** provide knowledge ("what the agent knows")
- **Skills** provide capabilities ("what the agent can do")

## Two Ways to Use Skills

kubeadp supports two complementary approaches for loading skills:

| Approach | How | Best for |
|----------|-----|----------|
| **File-based (workspace)** | Place skills in your project repo's `.opencode/skills/` or `.agents/skills/` directory | Team-owned skills that live alongside your code |
| **CRD `skills[]` field** | Reference external Git repositories in a Project, Job, Cron Job or Agent Session spec | Shared/public skills from other repositories |

### File-based skills (workspace directory)

If your project repository already contains skills in the standard OpenCode directory structure, they are **automatically discovered** when OpenCode starts — no additional CRD configuration needed. This works identically to running OpenCode locally.

For example, the [kubeadp-agent](https://github.com/example/kubeadp-agent) repository has skills defined at `.opencode/skills/`:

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

A Project's repositories are checked out into the Agent workspace, so skills
shipped in the standard `.opencode/skills/` directory are discovered
automatically when OpenCode starts — no extra CRD configuration needed:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: web-app
spec:
  displayName: Web App
  description: The web application repository
  repos:
    - name: web-app
      git:
        repository: https://github.com/example/web-app.git
        ref: main
      baseBranch: main
```

The project's repository is synced into the workspace, so its `.opencode/skills/`
directory ends up where skill discovery expects it. All standard OpenCode
configurations (`.opencode/`, `.agents/`, `AGENTS.md`, etc.) work the same way.

### External skills (CRD `skills[]` field)

For skills maintained in **separate repositories** — such as community skills, organization-wide shared skills, or third-party skill collections — use the `skills[]` field of a Project, Job, Cron Job or Agent Session. For every run, the worker clones the repositories and makes the skills available to the engine.

Both approaches work side by side. You can have project-local skills in your workspace **and** reference external skills via the CRD — they are all available to the agent.

## Basic Usage

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: team-project
spec:
  displayName: Team Project
  skills:
  - name: official-skills
    git:
      repository: https://github.com/anthropics/skills.git
      ref: main
      path: skills/
      names:
      - frontend-design
      - webapp-testing
```

Every run of an attached Agent gets the Project's skills; a Job or Agent Session can add its own `skills[]` entries, which win over same-named Project entries.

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

1. For every run, the worker clones each skill Git repository into the run's workspace
2. The skills live below the repository's `git.path` and are exposed to the engine's skill discovery
3. The engine discovers SKILL.md files and makes them available as slash commands

## Skills on a Project

Skills defined on a Project are available to every run of an attached Agent:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: team-project
spec:
  displayName: Team Project
  skills:
  - name: org-standards
    git:
      repository: https://github.com/my-org/standards-skills.git
```

## Field Reference

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `name` | string | (required) | Unique identifier for this skill source |
| `git.repository` | string | (required) | Git URL (https:// or http://) |
| `git.ref` | string | HEAD | Branch, tag, or commit SHA |
| `git.path` | string | (root) | Base directory in repo where skills are located |
| `git.names` | []string | (all) | Specific skill directories to include |
| `git.depth` | int | 1 | Clone depth (1=shallow, 0=full) |
| `git.recurseSubmodules` | bool | false | Clone submodules recursively |
| `git.secretRef.name` | string | - | Secret for Git authentication |
