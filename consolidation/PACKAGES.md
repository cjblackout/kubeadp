# Packages

Wave 1 runs in parallel; each package owns its files alone.

| Package | Agent | Files owned | New form |
|---|---|---|---|
| rust-a2a | agy-worker | `src/kubeadp-agent/src/worker/a2a.rs`, `src/kubeadp-agent/src/orchestrate/a2a.rs`, new `src/run/a2a.rs`, `src/run/mod.rs`, the delivery glue in `daemon.rs` | one message path for jobs and sessions; start from `consolidation/design-a/examples/round2/rust-a2a-deliver.rs`, `rust-a2a-tests.rs` |
| rust-engines | agy-worker | `src/kubeadp-agent/src/engine/**`, the log, usage and error parsing in `src/core/job.rs` | one event type, everything derived once, one thin adapter per engine; start from `consolidation/design-b/examples/round2/rust_engines.rs` |
| rust-sandbox | agy-worker | `src/kubeadp-agent/src/sandbox/{backend_gvisor,backend_kata,backend_runc}*.rs`, new `sandbox/oci.rs` | one builder of the OCI specification; policy, seccomp and relay unchanged |
| go-server | deepseek-v4-1-flash | `internal/server/**` | one route table with rights; streaming proxy for agent requests; one generic object handler; start from `consolidation/design-b/examples/round2/go_handlers_proxy.go` |
| go-runs | deepseek-v4-1-flash | `internal/controller/{job_*,agentsession_*,orchestrator*}.go` with their tests | one reconcile path with two adapters; start from `consolidation/design-a/examples/round2/go-run-reconcile.go`, `go-job-state-tests.go` |
| console-kinds | deepseek-v4-1-flash | `ui/src/pages/**`, `ui/src/components/**` except `pod/` | one description per kind for lists, details, create and edit pages; start from `consolidation/design-b/examples/round2/ui_agent_kind.tsx` |
| go-pod | qwen-3-8-27b | `internal/controller/{pod_builder,server_builder,access_token,run_creds,context_processor,skill_processor}*.go` | one agent pod builder, one delivery of run secrets |
| rust-shims | qwen-3-8-27b | `src/kubeadp-agent/src/{worker/entry,orchestrate/entry,orchestrate/lib,core/migrations,worker/server}.rs`, `src/bin/**` | one entry; `worker` and `orchestrator` become aliases of `run` |
| crds-docs | qwen-3-8-27b | `deploy/crds/**`, `docs/**`, `website/docs/**`, `Makefile`, `hack/**` | one CRD directory, one text per topic, links from the old places |
| suites-map | saia-glm-5-3-flash | none, writes `consolidation/packages/suites-map.md` | for each of the 680 stress cases, 20 e2e cases and 28 console cases of the system suite: the journey that covers all its checks, or the new journey it becomes, or what is missing in the harness to express it |

Wave 2, after the merge of wave 1: rust-lifecycle (`run/` start, retry, monitor, session driver), rust-server (one router with OpenAPI output), go-client (generated client), rust-cli (commands from the route table), go-agent (`agent_controller.go`, `worker_sync.go`, rest of the controller), go-tests, rust-tests, console-client (`api/client.ts`, forms, hooks), console-tests, suites (move the cases, then delete the old harnesses).
