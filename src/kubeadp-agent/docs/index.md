# kubeadp-agent Documentation

This document outlines the architecture, components, navigation structure, and terminology of the kubeadp-agent system (the `src/kubeadp-agent` package).

kubeadp-agent provides background execution of coding agents (antigravity, claude, opencode) inside isolated Git worktrees against local repositories. The architecture decouples client invocation from server execution over an HTTP API, providing job isolation, process supervision, and status inspection. The same package ships an orchestrator role that supervises interactive agent sessions.

## Components

| Module | Role | Binary |
| :--- | :--- | :--- |
| `core` | Shared execution engine, Git worktree manager, SQLite state repository, and axum HTTP server | None (library) |
| `cli` | Command-line HTTP client shim | `kubeadp-cli` |
| `worker` | Background job execution API daemon | `kubeadp-agent` (role `worker`) |
| `orchestrate` | Interactive session supervisor and management API | `kubeadp-agent` (role `orchestrator`) |
| `engine` | Pluggable engine layer (`Engine` trait, capability registry, emulation layer) | None (library) |
| `sandbox` | Container-level process sandboxing | `kubeadp-agent sandbox-exec` / `sandbox-probe` |

## Documentation Map

| Page | Target audience | Content |
| :--- | :--- | :--- |
| [quickstart.md](quickstart.md) | Users | End-to-end command walkthrough from job launch to patch export |
| [installation.md](installation.md) | Operators, Developers | Build instructions, container images, and Kubernetes deployment |
| [architecture.md](architecture.md) | Systems engineers | Process supervision, job state machine, worktrees, and Hindsight |
| [cli-reference.md](cli-reference.md) | Users, Script authors | Command syntax, arguments, options, exit codes, and examples |
| [api-reference.md](api-reference.md) | Integration engineers | HTTP endpoints, wire schemas, SSE events, and error taxonomy |
| [configuration.md](configuration.md) | Operators | Settings, precedence hierarchy, defaults, and proxy configuration |
| [operations.md](operations.md) | Operators | Health monitoring, retention policies, garbage collection, and recovery |
| [security.md](security.md) | Security engineers | Threat boundaries, network policies, credential storage, and sandboxing |
| [limitations.md](limitations.md) | Architects, Users | Verified architectural constraints and workarounds |
| [troubleshooting.md](troubleshooting.md) | Operators, Users | Diagnostic table, error codes, and operational recovery procedures |
| [development.md](development.md) | Contributors | Source layout, test harnesses, and documentation contracts |

## Terminology

- **Job**: A single execution attempt of an agent engine identified by an 12-character hexadecimal string, tracking prompt text, process metadata, engine, and lifecycle status.
- **Engine**: The agent implementation a job or session runs on (`antigravity`, `claude`, `opencode`). `antigravity` is the default for jobs; sessions always run on their Agent's configured engine.
- **Worktree**: A linked Git worktree created under `<workspace_root>/<jobs_dir_name>/<project>/<job_id>` (default `<workspace_root>/.agent-jobs/<project>/<job_id>`) dedicated to an individual job.
- **Projects**: Repository checkouts live under `<workspace_root>/projects/<name>`; the worker hosts job worktrees from the per-project private bare repositories.
- **Server**: The `kubeadp-agent` daemon (role `worker` for jobs, role `orchestrator` for sessions) executing agent jobs, managing the SQLite state database, and supervising processes.
- **Client**: The `kubeadp-cli` command-line utility dispatching requests to the server over HTTP.
