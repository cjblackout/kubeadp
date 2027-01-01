# Coverage area: agents (Agent, AgentTemplate, KubeadpConfig, quota), events, metrics, load (J17)

This is the ledger for the **agents** area of the single stress test. A point counts
only when a **case that passes on the deployed test cluster** proves it with
`ctx.prove` / `ctx.observe`. The full list of points and present tests is
`tests/system/catalogue.py` (12,601 points, 1,527 present cases) — points come
from the code (`coverage.py` universe) plus the "scenarios of use" of
`tests/system/model/scenario_lines.py`. This document lists, for every open point of
the area, the journey + case + assertion that proves it. Present journeys come
first — most points are already carried by them and only have to run. Where no
case exists yet, the point is marked **OPEN** and a new case is written in a
later round.

Area scope (from the task):
- CRDs: `Agent`, `AgentTemplate`, `KubeadpConfig` (agent + worker defaults), and
  quota (per-agent `spec.quota` and its provider block).
- **All** events and **all** metrics.
- The load journey `J17` including failures in the middle of the work (faults
  are scripted as `f_*` scenarios in `tests/system/mocks/scenarios.py`, proven
  by the `J602` journey).

Kinds and how a point is proven here:
- `crd_field` / `crd_default` / `crd_rule`: a created object's field or default
  read back and asserted (`ctx.prove('crd_field', ...)` / `prove('crd')`), and a
  rule proven by the refusal it triggers.
- `condition`: `ctx.prove_condition('agent', type, status, reason, observed)`
  (or `observe.prove_outcome`, which calls `prove_condition`).
- `event` / `metric`: `observe.prove_outcome(...)` over a recorded event list /
  `snapshot_metrics(...)`, or a direct `ctx.prove('event'|'metric', ...)`.
- `transition` / `transition_pair`: `ctx.observe(...)` from-state -> to-state.

## 1. CRD validation rules (crd_rule)

Every `Agent`, `AgentTemplate`, `KubeadpConfig` and `spec.quota` rule is proven
by the table-driven refusal journey **J16** (`journeys/j16_refusals.py`), which
generates a valid and an invalid value for each rule at run time and asserts the
API server refusal. Per the model README this replaces the 183 legacy `crds`
cases. No new case is needed; J16 already proves all ~1,004 rules across the
area when it runs.

## 2. CRD defaults (crd_default)

Defaults for `Agent`, `AgentTemplate` and `KubeadpConfig` (agentDefaults +
workerDefaults) are proven by:
- `journeys/j564_agent_defaults.py` — Agent defaults.
- `journeys/j565_agentsession_defaults.py`, `j566_job_cronjob_defaults.py`,
  `j567_project_defaults.py` — sibling default journeys.
- `journeys/j79_agent_config_workflow.py`, `j506_agent_config.py`,
  `j55_config.py`, `j74_kubeadpconfig_real.py` — KubeadpConfig defaults
  (agent/worker defaults) applied to a created Agent/worker and read back.

## 3. CRD spec fields (crd_field)

The large `Agent` / `AgentTemplate` / `KubeadpConfig` field sets are carried by
the agent and config journeys. Group -> journeys:

| field group | proving journeys |
|---|---|
| Agent engine/model, projects, teamRef, templateRef, hosts, suspend | `j33_shared_agent`, `j369_rest_agent`, `j361_cli_agent`, `j441_worker`, `j443_agent_orchestrator`, `j523_agent_team_standby`, `j564_agent_defaults`, `j75_agenttemplate_effects`, `j440_template`, `j444_cronjob_template` |
| Agent podSpec (extraEnv/volumes/mounts, securityContext, resources, runtimeClassName, scheduling, labels/annotations, systemContainers) | `j520_agent_systemcontainers`, `j521_agent_pod_settings`, `j451_agent_annotations`, `j505_agent_worker` |
| Agent persistence, storage, caBundle, configRef, credentials, plugins, extraPorts, imagePullSecrets, kubeadpImage, proxy | `j14_persistence_logs`, `j56_mount_and_compaction`, `j54_cabundle`, `j506_agent_config`, `j173_job_tooling`, `j171_job_creds`, `j372_worker_agent` |
| Agent worker.* (stallPolicy, launchTimeout, maxRuntime, gcMaxAgeDays, hindsight, proxy) | `j466_stall_followups`, `j588_stall_actions`, `j172_job_frompatch`, `j543_job_hindsight`, `j505_agent_worker` |
| Agent/session orchestrator/supervisor, a2a | `j443_agent_orchestrator`, `j500_a2a_policy`, `j504_a2a_rest`, `j72_agent_message_caller` |
| Agent updatePolicy, standby, profile, workspaceDir | `j64_agent_updates`, `j66_agent_standby`, `j564_agent_defaults` |
| Agent conditions/state fields | `j77_conditions`, `j78_agent_conditions`, `j572_agent_conditions`, `j580_healthy_conditions` |
| KubeadpConfig (agentDefaults, workerDefaults, a2a.audit, cleanup, observability, systemImage, clusterDomain) | `j19_settings`, `j49_config`, `j55_config`, `j74_kubeadpconfig_real`, `j79_agent_config_workflow`, `j506_agent_config`, `j275_controller` |
| AgentTemplate fields (mirror of Agent + projectRef) | `j440_template`, `j75_agenttemplate_effects`, `j444_cronjob_template`, `j564_agent_defaults` |
| quota (maxJobStarts, windowSeconds, provider.* ) | see §4 |

## 4. Quota (Agent + AgentTemplate spec.quota, provider)

- `journeys/j9_quota.py`, `j25_quota.py` — start-rate quota window, `maxJobStarts`
  enforcement, quota decisions.
- `journeys/j26_quota_day.py` — the quota day workflow (Strict/Warn/Audit modes).
- `journeys/j400_quota_provider.py` — provider quota account, budgets
  (weekly/fiveHour, tokens/costUSD), enforcement, windows (minRemainingPercent,
  pacing, reservePercent), minRefreshInterval, staleAfter.
- `journeys/j522_agent_quota.py` — per-agent quota fields on Agent CRD.
- `journeys/j465_queue_retry_pairs.py`, `j463_job_queue_pairs.py`,
  `j462_job_resume_pairs.py`, `j468_pending_pairs.py` — quota-held queued jobs.

## 5. Conditions (Agent, AgentTemplate, AgentSession)

Condition states are proven by `prove_condition` in:
- `journeys/j78_agent_conditions.py`, `j572_agent_conditions.py`,
  `j580_healthy_conditions.py` — Agent Ready/ServerReady/ServerHealthy/
  SandboxReady/EngineValid/InstructionsLoaded/WorkerReachable/WorkerSyncStale/
  Suspended/Storage*/QuotaOK/MountsVisible/MemoryReady/etc.
- `journeys/j77_conditions.py` — general condition matrix.
- `journeys/j79_agent_config_workflow.py` — AgentTemplate/ConfigValid and
  KubeadpConfig-driven conditions.
- `journeys/j65_agent_lost.py`, `j66_agent_standby.py` — WorkerReachable,
  StandbyConfigWarning transitions.
- `journeys/j584_job_worker_conditions.py` — job-worker condition pairs.

## 6. Events (event) — all 55 reasons

Events are recorded and asserted via `observe.prove_outcome(...)` (events_for)
or a direct `ctx.prove('event', ...)`. Mapping by family:

| event family | reasons | proving journeys |
|---|---|---|
| Job lifecycle | JobCreated, JobFound, JobLost, JobResumed, Queued, ReplacedJobs, JobStillActive, RunSkipped, Timeout, Stopped, JobStalled, JobStallRetry, JobStallRecovered, JobStalledAborted, ActionQueued, ActionFailed, LineagePolicyFailed, InvalidRetryCompact, MissedDeadline, TooManyMissed, Triggered | `j5_failures`, `j20_jobs`, `j21_job_refusals`, `j24_corrections`, `j460_cron_followups`, `j466_stall_followups`, `j588_stall_actions`, `j8_cronjobs`, `j43_scheduled_work`, `j68_cron_schedule` |
| Agent lifecycle | Ready, NotReady, DeploymentCreated, DeploymentCreationFailed, ServiceCreated, Suspended, Resumed, UserSuspended, StandbySuspended, UpdateApplied, UpdateHeld, EngineSetup*, HostsMigrated, WorkerBootIDChanged, OOMKilled, SandboxNotReady, StatusFallback, VolumesRetained, MountsInvisible, InstructionsMissing, InvalidProjects, InvalidContexts, InvalidWorkerConfig, TeamNotFound, DeleteSessionTimeout | `j64_agent_updates`, `j65_agent_lost`, `j66_agent_standby`, `j75_agenttemplate_effects`, `j77_conditions`, `j78_agent_conditions`, `j79_agent_config_workflow`, `j590_agent_health_events`, `j591_lifecycle_events`, `j520_agent_systemcontainers` |
| Quota | QuotaDenied, QuotaExceeded, QuotaHeld, QuotaReleased, QuotaOverride, QuotaAuditWouldDeny | `j9_quota`, `j25_quota`, `j26_quota_day`, `j400_quota_provider` |
| Cron | Triggered, MissedDeadline, TooManyMissed, Timeout | `j589_cronjob_events`, `j8_cronjobs`, `j43_scheduled_work` |
| JobLost / worker | JobLost, WorkerJobCleaned, WorkerJobNotCleaned | `j65_agent_lost`, `j454_tracker`, `j458_worker_unreachable_pairs` |

## 7. Metrics (metric) — all 15

| metric | proving journeys |
|---|---|
| `kubeadp_job_duration_seconds` | `j455_duration_metric` (direct `prove('metric', ...)`) |
| `kubeadp_jobs_total`, `kubeadp_job_state_decisions_total` | `j17_load`, `j76_events`, `j77_conditions` (snapshot_metrics via prove_outcome) |
| `kubeadp_agent_capacity`, `kubeadp_agent_queue_length` | `j4_capacity`, `j25_quota`, `j17_load` |
| `kubeadp_quota_can_use_percent`, `kubeadp_quota_remaining_percent`, `kubeadp_quota_decisions_total` | `j9_quota`, `j25_quota`, `j400_quota_provider`, `j522_agent_quota` |
| `kubeadp_a2a_bundle_age_seconds`, `kubeadp_a2a_messages_total`, `kubeadp_a2a_denied_total` | `j500_a2a_policy`, `j504_a2a_rest`, `j72_agent_message_caller` |
| `agent_state`, `agent_requests_total`, `agent_process_uptime_seconds` | `j53_observability`, `j77_conditions` (agent /metrics) |
| `kubeadp_webhook_certificate_ready` | `j54_cabundle`, `j277_install` |

## 8. Load journey with failures (J17) + faults (J602)

- `journeys/j17_load.py` — the busy day: all engines at/around capacity, queues,
  large logs/diffs, slow model, provider 429s; ends with nothing lost, stuck or
  duplicated and the API within budget. It is the primary carrier of the
  agent-capacity and queue-state metrics and the queued/action transitions.
- `journeys/j602_faults.py` + `tests/system/mocks/scenarios.py` — the model and
  provider **faults** switchable per job (`f_*`), used *during* load work: slow
  model (5/20/40 s), silent (`f_silent`, engine holds; outcome proven by the
  stall journeys below, not by J602), 500/503/401, unknown model,
  empty answer, 429 with/without Retry-After, stream cut mid-turn, broken JSON,
  and a very large answer. Each is asserted to end in the documented terminal
  state (Failed / Incomplete / QuotaExhausted) with the provider cause on the
  Job object, in the REST job log, and (real) in kubeadp-cli; a slow model is
  shown Running then Completed and never left running or re-run. The
  silent/stall-to-JobStalled outcome is proven by `j466_stall_followups`,
  `j588_stall_actions` and `j5_failures` (J5-03).

## 9. Gaps to close (next rounds)

The following are **OPEN** and need a new journey case (the fault encodings in
§8 are done and committed; these add the remaining per-point proofs):

1. **Restart of the agent worker pod** while a job is accepted / running / at the
   save — prove the job is not duplicated, not lost, and its result survives
   (`restart_worker_job`, real-only offline marker). Related journey exists
   (`j35_rough_handling`, `j65_agent_lost`, `j469_session_podroll_chain`) — extend
   a weak one rather than duplicate.
2. **Restart of the controller** at the same job moments — prove convergence with
   no lost/duplicated result (`restart_controller`, real-only).
3. **Restart of the API server** while a `kubeadp-cli job watch`/`wait` runs —
   prove the client reconnects and reports the terminal state (real-only).
4. **Repository slow / gone / needs-credentials** during a job (`repo-sync`
   faults) — job ends Failed with a comprehensible cause, not stuck.
5. **Full queue while a running job hangs** — a queued job is not lost and is
   admitted once the stuck job frees capacity; nothing stays Pending forever.
6. **Memory/hindsight server slow (5/20/40s), silent, refusing, huge answer** —
   the save at the end retries/reports per docs (`tests/stress/mock-hindsight`
   served by `tests/system` wiring; currently real-only, see journey `j543`).

These are iterative; the orchestrator runs each round and reports what remains
open, and this ledger is updated so every point has one case+assertion.

## 10. Scenarios of use of the area (tests/system/model/scenario_lines.py)

The catalogue repeats each scenario line over its dimensions (engine, hosts,
service, fault, part, moment, ...). The groups that belong to this area and the
journey that proves each line (a line is proven by the effect a case asserts,
not by a status code):

| scenario group (points) | dimensions | carrier journey / case | notes |
|---|---|---|---|
| `agent` (126) | engine × hosts | agent journeys `j33`, `j369`, `j361`, `j441`, `j443`, `j523`, `j564`, `j75`, `j440`, `j444` (ready, template, standby, suspend/resume, update, delete, sign-in, projects); podSpec rows via `j520`, `j521`, `j451`, `j56` | covers all 15 lines × engine × hosts; each line needs one passing case per combination |
| `fault of a part` (80) | part (controller/server/agent pod/repo-sync) × moment (idle/start/works/ends/deleted) | agent-pod moments by `j35_rough_handling`, `j65_agent_lost`, `j469_session_podroll_chain` + planned **J603** restarts; controller by planned J603; server by planned J603 (cli watch); repo-sync by planned j604 | rows 1-4 of §9; **OPEN** list in §9 |
| `fault of a service` (90) | service (model/memory/git host/API server/identity provider/message server) × fault (slow/refuses/ends in the middle/wrong answer/returns after 5 min) | model service = **J602** (all five faults, cause in object + REST + cli); memory = **OPEN** (§9.6); git host = repo-sync journey (§9.4); API server = server restart (§9.3); identity provider = rights/sign-in journeys; message server = a2a journeys `j500`, `j504`, `j72` | model-service rows are the finished j602 batch |
| `fault of the cluster` (14) | — | node drain/disappear, full workspace/db volume, wrong clock, namespace quota refusing a pod, image pull, deleted Secret/ConfigMap/ServiceAccount, finalizer, network policy, webhook cert (`j277_install`, `j54_cabundle`), leader change, agent db damaged, operator reinstall | largely real-cluster/e2e; ledger to name the carrier per row in later rounds |
| `load` (13) | — | `j17_load` (numbers: 500-job day, 50/s, 20 agents at once, 1 GB log, 10k-file diff, 5k list <1 s, 30 viewers, flat memory/threads/disk, busy agent, limit refusal, and **faults in between** via j602) | all 13 lines carried by J17 + J602 |
| `observation` (8) | — | metric value `j455`; event once `j76`, `j77`; audit naming who/what/when `j20`; no secret in log — **J602** "writes no secret" + `j77`; one failure one line with cause+advice — **J602**; health false when a part cannot work — `j590`, `j53_observability`; support bundle — dedicated; documented queries/alerts — dedicated | health-false, bundle and alert rows may need a new case (real-only) |

The `load` group repeats the whole busy day "again while faults of the parts
happen in between": that is the `J17` + `J602` combination this area owns.

## 11. Architecture contribution (model/rows/agents.py)

Under the stress-test architecture (the user's decision: points are not
written one by one; an area supplies knowledge and `model/contract.py` turns
it into cases), this area owns the **fault layer** and the **behaviour of
agents as scenarios**. After the change of split, per-field rows of
`Agent.spec.*`, `AgentTemplate.spec.*` and `KubeadpConfig.spec.*` are no
longer written here — `cov-live` generates a row for every field (value from
the schema, place where it arrives). What this file holds instead:

- The **fault layer**: a `FAULTS` table (13 entries — slow model 5/20/40 s,
  empty answer, large answer, 500, 503, 401, unknown model, 429 with and
  without Retry-After, stream cut, broken JSON) as `fault x moment`
  (`start`, `works`), matching the `f_*` scenarios of
  `tests/system/mocks/scenarios.py` that the mock engine binaries honor.
  Each entry names the **exact terminal state**: `status.worker.status`
  (done / failed / incomplete / quota-exhausted — the worker-status values,
  not Job phases), the Succeeded condition (status and reason
  Failed/Incomplete/QuotaExhausted), the cause marker the product records in
  `status.worker.reason` from branch `job/fixes-2027.1.1` on, and the engine
  when a fault is opencode-only.
- The `every_fault_ends_terminal` **invariant**: after a fault the world's
  run must reach exactly that worker status and Succeeded condition. It
  never accepts a bare `Completed` phase (a job that fails still has phase
  `Completed`; the phase alone proves nothing).

- The **behaviour of agents as scenarios**: `@c.scenario` functions bound to
  the existing scenario-of-use lines of `model/scenario_lines.py`, each proving a
  behaviour by an **effect** — a condition, a phase, a rendered replicas
  count — never a re-read of the field just written: a full agent queues and
  starts in order (`maxConcurrentJobs`), an over-budget run reports its quota
  reason, an idle agent reaches standby and wakes for a new run, a held
  engine is recognised as stalled and handled by the policy, an update waits
  for idle without losing a run, a template is followed and the agent's own
  value wins, a suspended agent is resumed with its runs, and killing an
  agent pod or draining a node loses no run.

The file is checked by `tests/system/runner/test_contract.py` (every
`@c.scenario` line is a point of the catalogue; with no per-field rows the
rows/probes tables are empty, which is valid). The walker that runs these
scenarios and invariants is built by cov-harness; until it lands this file
is validated by `test_contract` and lint only, and this area's `J602`
journey remains the present proof of the model-service faults (per "present
cases are kept while they are the only proof").

## 12. Defects and quirks found in the fault area

- `J590-05` (documented, expectation kept): a worker Agent cannot reach the
  documented `InstructionsMissing` state — the controller mounts a
  configured global-instructions ConfigMap (`applyWorkerInstructions`,
  `orchestrator.go:713-730`) but never sets `KUBEADP_INSTRUCTIONS_FILE`, and
  the worker daemon gates `state="missing"` on that env var
  (`src/kubeadp-agent/src/core/commands/info.rs:548`). Reported with
  file:line; the case keeps the documented expectation.
- The failure cause is exposed on the Job object only from branch
  `job/fixes-2027.1.1` on (as `status.worker.reason`). On 2026.12.4 and in
  fake the field is absent, so the object-cause assertion of the J602
  failed/quota cases fails there; that is expected and is not a defect — the
  cases follow the documented expectation.
