# Target design

The goal is the same product with far less code, by a better design. **No feature is removed.** Every setting, form field, route, command, flag, config key, environment name, metric, condition, event, engine, sandbox type and test case stays, and objects, volumes and databases of release 2026.12.1 load without manual steps. Less code by dropping one of these is a failure.

## Two ideas
1. **One run.** A job and a session are the same thing: a run of an engine in a sandbox with workspace, credentials, memory, inbox, transcript and state. A job has one prompt and an end; a session has a terminal and no end. One supervisor, one message path, one reconcile path. Job and AgentSession keep their CRDs and routes and are views on it.
2. **Thin edges.** Behaviour lives in one layer, the others pass it on. An engine turns its output into one event type and accepts one set of commands; transcript, log, usage, quota, status, todo and result are computed once from the events. The server streams agent requests through after the rights check. The route table is the one source of routes, rights, Go client and command line. The console draws lists, details and forms from one description per kind; special widgets stay.

## Owners
| Concept | Owner | Replaces |
|---|---|---|
| Life cycle of a run (start, retry, stop, recover, monitor) | Rust `run/` | `core/runner.rs`, `core/commands/{start,retry,kill}.rs`, the shared parts of `orchestrate/session.rs` |
| Message delivery to runs | Rust `run/a2a.rs` | `worker/a2a.rs`, `orchestrate/a2a.rs` |
| Engine events and everything derived from them | Rust `engine/` core with one adapter per engine | `engine/{mod,capability,emulate}.rs`, the shared parts of the three engines, log and usage parsing in `core/job.rs` |
| Sandbox specification | Rust `sandbox/oci.rs` | the copies in the gVisor and Kata backends; `policy.rs`, `seccomp.rs`, `relay` stay as they are |
| Agent HTTP API | one router in Rust `server/` that also writes the OpenAPI file | the second router; hand-written `internal/kubeadp` client and command wrappers of the command line |
| Reconcile of runs | Go `RunReconciler` with a job and a session adapter | the common steps of the job and session controllers |
| Agent pod | one Go pod builder | `pod_builder.go`, `server_builder.go` |
| Operator routes and rights | one Go route table | route list in `server.go` plus rule list in `authz.go` |
| Kubernetes objects over REST | one generic Go handler with a hook per kind | the create, read, update, delete copies per kind |
| Lists, details, forms | one description per kind in the console | page, create page, edit page and form per kind |
| Cluster tests | the journeys harness (Python) | `tests/stress`, `e2e`; every case is kept |

## What stays although a design wanted to drop it
- `spec.orchestrator` of 2026.12.1 objects: read in one place, translated to `spec.sessions`.
- The commands `kubeadp-agent worker` and `kubeadp-agent orchestrator`: aliases of `run` with the matching hosts.
- The `/api/v1/runs/...` routes and the `permissions` routes: entries of the route table that share the handler of the job routes.
- Dedicated form controls for every pod, security, storage, quota and sign-in setting. No YAML field instead of a control.
- All three sandbox types and all three engines.
