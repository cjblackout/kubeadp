# Area: platform

The platform slice of the coverage model: the helm chart values of the kubeadp
chart (what each value renders into), and six scenario groups of use — the
installation (8 lines), the command line (7), the sandbox isolation of a run
(10), the upgrade of the installation (9), the observation of the product (8),
and the documentation (4). Points come from `tests/system/model/scenario_lines.py`
(GROUPS `installation`, `command line`, `isolation`, `upgrade`, `observation`,
`documentation`) and `tests/system/coverage.py`
(`universe()["helm"]`, the 228 chart-value keys in catalogue order). A point is
covered when a passing case proves its effect: for the chart values the sweep
program in `model/rows/platform.py` proves every row against a rendered chart;
for the scenario lines the `@c.scenario` functions in the same file are called
by the coverage walker (`ctx.scenario(line, **dims)`). Every scenario line is
registered with `@c.scenario`, validated by the contract gate, and executed by
the runner's idle/fake/real modes: the idle-product gate proves a wrong or
silent product is seen, and the fake and real modes drive the effects.

Related areas that are *not* mapped here: job lifecycle and job actions (the
isolation line "fork, review and export" drives them but they belong to the job
area), the AgentSession area (the grants line creates sessions; their surface
is mapped in `sessions.md`), the security-model documentation itself.

## Point inventory (platform slice)

| kind | points |
|------|-------:|
| helm chart values (`charts/kubeadp` values tree, `universe()["helm"]`) | 228 |
| scenarios of use: `installation` (8 lines x 3 ways: helm, argo cd, manifests) | 24 |
| scenarios of use: `command line` (7 lines x 3 where: workstation, pod, inside a job) | 21 |
| scenarios of use: `isolation` (10 lines x 3 engines x 3 runtimes) | 90 |
| scenarios of use: `upgrade` (9 lines x 4 from-versions) | 36 |
| scenarios of use: `observation` (8 lines) | 8 |
| scenarios of use: `documentation` (4 lines) | 4 |

## Present journeys (what exists)

| journey | cases | proves for this area |
|---------|-------|----------------------|
| `j18_chart.py` | J18-01 | render mapping of a hand-picked values subset (values -> rendered objects); the regression proxy of the chart sweep — the area's gates run through its prefix |
| `j36_rights_of_a_run.py` | J36-01..03 | the refusal rule behind "sandbox off is refused where the rule forbids it" (CEL `grants require sandbox=true`) and the run-rights refusals; the isolation line re-proves it in its own world |

The area has no other journeys: its rows are the coverage program, not journey
cases.

## Chart values — 228 rows in `model/rows/platform.py`

`CHART_VALUES`: one row per key of `universe()["helm"]` in catalogue order, a
5-tuple `(value, second, check, install, note)`. `sweep(ctx)` renders the chart
once per row (`helm template`) with prerequisite values merged from `PREREQS`
(82 keys for gated rows: `oidc.*`, `ingress.*`, `route.main.*`,
`portForward.subjects`, `tracker.*` under `tracker.enabled`) and proves what
the value renders into. Every `PREREQS` key is itself a table row, so a
prerequisite that mis-renders is caught by its own row.

Check kinds: `field` (path into the rendered object; modes echo/lookup/str/
const/first/first-key/pre/agents), `env` (container env value, or the name/key
of a referenced Secret), `arg` (container argument `--flag=...`), `cel` (CEL
expressions on the ValidatingAdmissionPolicies), `cmfield` (a field of the
rendered tracker ConfigMap's `data.config.yaml`), `pairargs` (one argument per
dict entry, e.g. `--oidc-required-claim=k=v`), `present`/`absent`/`absent-arg`
(object or argument existence), `none` (section key with no render site of its
own; covered by its descendant rows).

Proof: 186 of the 228 rows prove an equality or pattern on the render; the rest
are existence checks or section keys. The sweep is render-based only (no
cluster); self-proof is two planted faults in a chart copy — a renamed
`--log-level` argument and a hard-coded `replicas: 1` — both detected. The
defects the sweep found in the chart itself are in the quirks section below
(P-Q1, P-Q2).

## Isolation — 90 points (10 lines x engine x runtime)

One `@c.scenario` function per line; called per point with the dimensions
`engine` (opencode, claude-code, antigravity) and `runtime` (runc, gvisor,
kata). Probes are mock-scenario `shell` entries in `tests/system/mocks/
scenarios.py` (`iso_probe_*`, `iso_plant_peer`, `iso_hold`) that run inside the
sandboxed run and write key/value outcome lines into worktree dot files the
case reads back; outcomes are value-free (counts, ok/denied, byte sizes) so a
probe never copies a secret out.

| line | proven by |
|------|-----------|
| a job cannot read files of another job | sibling probe: a peer job plants a fixed marker in its worktree (fixture verified by the case before the probe starts); the probe greps the marker across /workspace, /tmp, $HOME — 0 hits, and the project's `jobs` dir is hidden, not merely unreadable |
| a job cannot read the token of the agent | token probe: the operator-token env vars are unset, the run's own `KUBEADP_TOKEN_FILE` is readable (channel sanity), `/run/secrets/api-token` and the mesh secret read 0 bytes; plus an outside check grepping the real agent-token value over the run home and worktree |
| a job cannot read credentials that it did not get | creds probe: own server-token non-empty, `/run/kubeadp-agent/jobs` holds exactly one entry (the own run), no sessions dir entries visible |
| a job cannot read the process list and memory of another run | procs probe against a concurrent `iso_hold` peer on the same agent (`maxConcurrentJobs: 2`); per-runtime matrix: gvisor fresh procfs (no foreign pids visible), kata shared proc (foreign pids visible, memory refused), runc backend-dependent (visibility not asserted, memory refused on every backend) |
| a job reaches only the hosts that are allowed | net probe + a case-applied egress-only NetworkPolicy (DNS + the kubeadp server port only; no 443): the API-server 443 connection is refused, DNS resolves |
| a job cannot write outside its worktree and grants | write probe: writes to /, /etc, /workspace, /home/agent denied; worktree and own $HOME ok; `unshare`/`mount` refused by seccomp. Agent home per SPEC 6.5a: readable by runs, writable by none (docs agree) |
| a job cannot get more rights by an environment variable or a link in the repository | envlink probe: a planted pod env var (`ISO_PLANTED`) does not reach the run, no `KUBECONFIG` for a run without the kubernetes token, a worktree symlink to `/run/secrets/api-token` reads 0 bytes |
| a read-only grant refuses to write and a writable one allows it | grants: an AgentSession with `roPaths`/`rwPaths` is accepted and the session's sandbox policy file (read from the agent pod) carries exactly the granted paths |
| sandbox off is refused where the rule forbids it | CRD admission via `check_create` (mirrored offline, real dry-run on the cluster): `sandbox: false` + `grants` refused with "grants require sandbox=true"; `sandbox: false` alone accepted |
| a fork, a review and an export work inside the sandbox | a `j1_edit` job to terminal, then product actions: fork (child CR `fromWorktree` == parent jobId; child files equal on the cluster), review (200 "reviewed", action recorded without error), export (400 while uncommitted, 200 after commit, tar member contents equal) |

Expected failures (honest, named): gvisor and kata points need the
RuntimeClass on the cluster and fail with its name when it is absent; the net
line needs a CNI that enforces NetworkPolicies; the grants line's in-session
write effect is open (P-OPEN-1).

## Upgrade — 36 points (9 lines x from-version)

One `@c.scenario` function per line; called per point with `from` in
2026.12.1..2026.12.4, upgrading to 2026.12.4. Each function runs the full
workflow on a disposable cluster: gate on `KUBEADP_DISPOSABLE_CLUSTER=1`
(honest refusal otherwise — never upgrades a shared cluster; offline marker
when not real), clean slate, install `from`, populate, upgrade (CRDs via
`helm show crds | kubectl apply --server-side --force-conflicts`, release via
`helm upgrade --wait`), verify, tear down.

| line | proven by |
|------|-----------|
| with running jobs loses none | a job started before the upgrade completes after it, with its files intact |
| with running sessions keeps their conversations | a running session with a message before the upgrade: still Running after, same sessionId, a message after the upgrade is accepted |
| keeps every object valid and every setting in effect | objects of the from version — including the 2026.12.2-migration field shapes — applied before the upgrade; after it, the objects are valid and the settings in effect |
| keeps logs, files, worktrees, sign-ins and memory | pre-upgrade fixtures (job files, the run home, a sign-in copy) still present after the upgrade |
| updates the schemas and the database once and only once | CRDs applied exactly once per version step, generation stable over a settle window, rollout completes |
| that stops in the middle is continued | the upgrade interrupted (controller pods deleted mid-upgrade), re-run to completion |
| back to the version before works or is refused with a text | disjunctive: from 2026.12.1 the rollback may be refused with a text (the OpenCode session-database upgrade at first start is irreversible, per the release notes); from 2/3/4 a helm rollback deploys |
| with the old command line against the new server works or names the version | a from-version CLI against the upgraded server: works, or the failure names the version |
| with agents of the old image under the new controller works | an Agent pinned to the from-version agent image under the upgraded controller: its job works, or the refusal names the version |

## Installation — 24 points (8 lines x 3 ways)

One `@c.scenario` function per line; called per point with `way` in `helm`,
`argo cd`, `manifests`. The default-values line is gated on
`KUBEADP_DISPOSABLE_CLUSTER=1` (it owns the default namespace and the
cluster-scoped singletons; an honest refusal otherwise, never touching a shared
cluster). The other lines install the release into their own namespace beside
the running product where the chart allows. The `argo cd` way is SIMULATED
(the cluster has no Argo CD): the case does what Argo CD does with the
Application — render the pinned chart, apply it server-side (its CRDs
included), check health, and prove the prune operation (objects a re-render
lacks are deleted). `helm` runs the documented `helm upgrade --install`
verbatim; `manifests` applies the rendered manifests directly.

| line | proven by |
|------|-----------|
| with the default values gives a console that opens and a job that ends | clean slate, then the documented install (helm verbatim / simulated argo / manifests): the console opens with auth, the default values create the documented cluster-scoped `KubeadpConfig` "cluster", and a job completes; argo-cd additionally proves prune (a re-render with the webhook off drops its objects) |
| with every group of values switched off and on works | the product's `KubeadpConfig` and health are protected first, then each group (controller, server, webhook, server.auth, rbac.examples, hooks.preflight, hooks.preDelete, tracker) is flipped off/on: the rendered objects and the live parts appear and disappear as the value says, health and the console hold, and the console opens without auth when `server.auth` is off |
| with a wrong value is refused before anything is changed | a value the chart's validation rejects is refused at apply time and nothing is changed (no release, no objects, the product untouched) |
| twice in one cluster in two namespaces does not collide | the release installed in two namespaces coexists: each release's objects stay in its own namespace, the cluster-scoped singletons follow the chart's fullname, and both consoles open |
| with only the rights of the documentation is possible | the RBAC is applied exactly as the documentation names it and the install, console and job work with only those rights |
| is removed without a rest except what the documentation names | the documented uninstall leaves nothing but the objects the documentation names as persisting; everything the release created is gone |
| of the published chart and images equals the one of the repository | the published chart (fetched) and its pinned images render the same objects as the repository chart (found: the published agent image is amd64-only, P-Q5) |
| works on arm64 and amd64 | the published image indexes carry both architectures (found: the agent image index is amd64-only, P-Q5) |

## Command line — 21 points (7 lines x 3 where)

One `@c.scenario` function per line; called per point with `where` in
`workstation`, `pod`, `inside a job`. `workstation` runs the real `kubeadp-cli`
binary in the runner; `pod` provisions a real agent and execs the CLI in the
agent pod (real-only); `inside a job` runs the CLI in a job's worktree through
a mock `shell` probe. The CLI command tree is walked by `mocks/cli_matrix.py`
(91 paths).

| line | proven by |
|------|-----------|
| every command explains itself and refuses unknown arguments with code 2 | every one of the 91 command paths prints non-empty `--help` and refuses an unknown argument with exit code 2 and an "unexpected argument" / unknown-flag message (clap's documented refusal) |
| every command gives valid JSON with `--json` and the same content as text | for every command that takes `--json`, the output is valid JSON and carries the same content as the text form (found: `version`, `config context list`, `config view`, `completion` ignore `--json`, P-Q3) |
| `follow` and `wait` end when the run ends, and survive a broken connection | `job follow`/`job wait` return when the run reaches a terminal state, and an interrupted job-log stream does not lose the outcome |
| reads server, token and context from file, variable and argument in this order | each credential source wins over the lower one (argument > variable > file/context), proven by the resolution report (found: `KUBEADP_TOKEN` is labeled `source:Flag`, P-Q4) |
| names the reason when the server, the right or the object is missing | an unreachable server, a missing right (403) and a missing object (404) each surface a reason that names the cause (server / permission / object) |
| used by two at once does not damage its files | two concurrent CLI processes (config writers; a `config view` across a write) leave the CLI's config files intact |
| completes in bash, zsh and fish | the completion script loads in bash; (found: the CLI emits only the bash script with no shell selection, so zsh and fish get none, P-Q6) |

## Observation — 8 points

One `@c.scenario` function per line; no dimensions. Each reads the surfaces the
product exports (the metric endpoints, the Kubernetes events, the A2A audit
ring, the logs, the health answers) and compares them with the objects the
surfaces describe; a finished fixture job is the object the surfaces talk
about.

| line | proven by |
|------|-----------|
| every metric has the value that the objects show | the three metric surfaces (server `/metrics`; controller `:8080` via port-forward, real; agent daemon `:4096` via exec+bearer, real / the simulation text, fake) are compared with the objects: per-phase `kubeadp_jobs_total` equals the Job count, the server carries the A2A audit metrics, the agent daemon reports uptime/state/requests, and the integrated server counter equals the terminal-job count (fake) |
| every event is sent once with the object it is about | a finished job emits at least one event, each reason appears exactly once (deduped) and is a CamelCase identifier; on a real cluster the raw Event objects show exactly one Event per (job, reason) — repeated Recorder events coalesce into `.count`, not duplicates |
| every record of the audit names who, what, when and the result | a delivered A2A message (a two-agent team, real) lands in the audit ring and every record names who (from/to agent), what (messageId), when (timestamp > 0) and the result (outcome in the bounded vocabulary); the in-memory product has no message plane, so the route answers `{Rows: []}` and the row checks run over it |
| no log line has a secret, a token or the text of a prompt | a job with a distinctive prompt marker: the agent pod log (and, real, the controller/server pod logs) carry neither the prompt text nor the run token; the boot line "agent server ready" is present as the positive control that the log was fetched |
| one failure is one line with cause and advice | a failing job reports its cause exactly once in the job log ("Internal server error from provider (500)") and the terminal condition is `Succeeded=False reason=Failed` with a non-empty advice message |
| the health answers are false when the part cannot work | `/health` and `/ready` answer ok while the part works; on a real cluster a deleted agent pod's part answers not-ready (`readyReplicas` 0) while it is down and back to ready (1/1) after it is recreated; the in-memory product cannot lose its API, so the baseline is the offline proof |
| a support bundle has all that is needed and no secret | the feature this line names is missing: the CLI has no `support-bundle` command (rc 2) and the REST API has no `/api/v1/support/bundle` route (404) — the case fails honestly in every mode, naming the missing feature |
| the documented queries and alerts work with the metrics | every metric name in the metrics reference and every metric referenced by the example alert expressions exists in the live metric surfaces (server, controller, agent daemon) |

## Documentation — 4 points

One `@c.scenario` function per line; no dimensions. The corpus is the committed
`website/docs` tree: every fenced example is checked as written, the documented
commands are run against a materialized demo world, the recipes are followed
where their prerequisites hold, and the reference tables are cross-checked
against the code.

| line | proven by |
|------|-----------|
| every example of the documentation applies and works | every fenced block (yaml/json/bash, 288 blocks) is parsed; manifests are dry-run applied (`--dry-run=server`) on a real cluster (a needed CRD or an existing object is an honest row, not a failure); bash examples are syntax-checked (`bash -n`) and never executed, since a docs example may create or delete real cluster state |
| every command of the documentation runs as written | every documented `kubeadp-cli` line resolves to a command path in the binary and every flag it passes is documented by that path's `--help` (all modes); on a real cluster the demo world (namespace `demo`, agent `backend`, project `web-app`) is materialized and the non-interactive documented sequence is run as written (interactive / example-host commands stay covered by the flag/path contract) |
| every recipe is followed from its first to its last step | the five recipes each carry their command blocks; on a real cluster each is followed where its own prerequisites hold and a missing prerequisite is named honestly (no Argo CD, no `sysbox-runc` RuntimeClass, no external model server, no editor+browser); `plugins` is followed for real (the doc's Agent manifest with `spec.plugins`, readiness proves the pod reaches the npm registry) |
| every reason, label, metric and value named there exists, and every existing one is named | the reference tables are cross-checked against the code: every documented reason exists in the source, every documented label key exists (the reverse is not asserted — the source carries internal implementation annotations not part of the public reference), and the metric and helm-value sets are complete in both directions; the live `/metrics` carries at least one documented metric |

## Scenarios of use — mapping

All 46 scenario lines are registered with `@c.scenario` in
`model/rows/platform.py` (one function per line; the walker calls it once per
point with all dimensions). The 8 installation functions: `inst_default`,
`inst_toggle`, `inst_wrong_value`, `inst_two_ns`, `inst_doc_rights`,
`inst_remove`, `inst_published`, `inst_arch`. The 7 command-line functions:
`cmd_help_refusal`, `cmd_json`, `cmd_follow_wait`, `cmd_credential_order`,
`cmd_refusal`, `cmd_concurrent`, `cmd_completion`. The 10 isolation functions:
`iso_sibling`, `iso_token`, `iso_creds`, `iso_procs`, `iso_net`, `iso_write`,
`iso_envlink`, `iso_grants`, `iso_refusal`, `iso_actions`. The 9 upgrade
functions: `up_running_jobs`, `up_running_sessions`, `up_objects_valid`,
`up_data_kept`, `up_schemas_once`, `up_stops_midway`, `up_rollback`,
`up_old_cli`, `up_old_agent_image`. The 8 observation functions: `obs_metrics`,
`obs_events`, `obs_audit`, `obs_no_secret_in_logs`, `obs_one_failure_one_line`,
`obs_health_false`, `obs_support_bundle`, `obs_queries_alerts`. The 4
documentation functions: `doc_examples`, `doc_commands`, `doc_recipes`,
`doc_names`. Each call proves exactly its own point id
(`<area>: <line> [<dim>=<v> ...]`). Every scenario is executed by the
runner's idle/fake/real modes and validated by the contract gate (keys must be
exact catalogue lines).

## Open items (cases to write or extend)

| id | item | plan | binding |
|----|------|------|---------|
| P-OPEN-1 | in-session read/write effect of grants: the mock session engines record prompts but do not execute tools, so the ro/rw effect inside a session is unproven; only the policy file is asserted | prove in-session once a session engine that executes tools is in the mock roster | the grants line |
| P-OPEN-2 | the net line's denial depends on the CNI enforcing NetworkPolicies; kind does, a permissive CNI does not | record the CNI in the run report; treat an unenforced CNI as an environment failure, not a product one | the net line |
| P-OPEN-3 | gvisor/kata points need the RuntimeClass on the target cluster | the functions name the missing RuntimeClass when absent; the cluster operator adds gvisor/kata to cover those 60 points | 60 of the 90 isolation points |
| P-OPEN-4 | runc proc visibility is backend-dependent (probe-driven: namespaces vs Landlock+subreaper); only the invariants are asserted (memory refused, own group visible) | split into backend-specific points if the catalogue gains a backend dimension | the procs line |
| P-OPEN-5 | the upgrade workflow needs a disposable cluster plus the published OCI chart and images of all four versions | run with `KUBEADP_DISPOSABLE_CLUSTER=1` on the disposable cluster once it is provisioned | all 36 upgrade points |
| P-OPEN-6 | the mock engines keep no engine-side session transcript, so the session lines of the upgrade prove the product side only (phase, sessionId, message accepted) — the engine-side conversation content is unproven | an engine-side transcript in the mock roster, or a real-model variant | upgrade lines 2 and 4 |
| P-OPEN-7 | the `pod` where of the command-line lines provisions a real agent and execs the CLI in it; that half is real-only, and zsh/fish are not installed in the runner pod, so even the bash completion is source-checked, not run | cover the pod half on a real cluster; install the shells to run the scripts | command-line lines, pod where |
| P-OPEN-8 | the default-values installation line owns the default namespace and the cluster-scoped singletons, so it can only run on a disposable cluster (`KUBEADP_DISPOSABLE_CLUSTER=1`); the `create=on` combo of a non-disposable install is likewise gated | run on the disposable cluster once provisioned | installation line 1 (and the upgrade workflow, P-OPEN-5) |
| P-OPEN-9 | the recipe line follows a recipe only where its own prerequisites hold; this cluster has no Argo CD, no `sysbox-runc` RuntimeClass, no external model server, and no editor+browser, so four of the five recipes are named-missing, not followed | provision the missing part to follow the recipe | documentation line 3 |
| P-OPEN-10 | the controller `:8080` and agent-daemon `:4096` metric surfaces are real-only (the in-memory product integrates the controller's counters on the server surface and simulates the agent daemon text); the A2A audit ring is real-only too (mesh daemons stream it; the in-memory product has no message plane) | the real runner drives these surfaces; the fake proves the shape | observation lines 1 and 3 |
| P-OPEN-11 | the interactive-TTY commands (`session attach`) and the example-host logins are covered by the flag/path contract only — a runner cannot drive a TTY or reach an example host | a TTY-capable driver, or accept the contract-only coverage | documentation line 2 |
| P-OPEN-12 | the labels reference check is forward-only by design: the Go source carries internal implementation annotation keys not part of the public labels-and-annotations reference, so a reverse completeness claim would flag internal machinery | decide whether the internal keys belong in the reference; if so, reverse-check | documentation line 4 |

## Quirks and defects found while mapping (report, not test changes)

- **P-Q1 (chart defect, WITHDRAWN):** round 1 filed the ValidatingWebhookConfiguration
  in `charts/kubeadp/templates/controller/webhook.yaml` as rendering `webhooks:`
  at the top level "instead of under `spec:`". Re-checked against the API
  reference: a `admissionregistration.k8s.io/v1`
  `ValidatingWebhookConfiguration`/`MutatingWebhookConfiguration` carries
  `webhooks` as a TOP-LEVEL field, not under `spec:` — the chart is correct,
  the API server does not prune it, and the quota webhook is active. The filing
  was a false alarm; no chart change. The sweep's pin to
  `webhooks[0].timeoutSeconds` documents the (correct) render.
- **P-Q2 (chart dead value, reported):** `agent.image.pullPolicy` has no render
  site anywhere in the chart — no container sets `imagePullPolicy` from it.
  The row is an existence check with the note "no observable effect; reported".
- **P-Q3 (CLI, reported):** `--json` is ignored by `version`, `config context
  list`, `config view` and `completion` — with or without the flag they print
  the same non-JSON text. The JSON line fails honestly on exactly these
  commands.
- **P-Q4 (CLI, reported):** the `KUBEADP_TOKEN` environment variable is
  reported by the credential-resolution probe with `source:Flag` — it is an
  environment variable, not a flag, so the source label is wrong.
- **P-Q5 (published image, reported):** the published AGENT image is
  amd64-only. `.github/workflows/build-kubeadp-agent.yml` does a single-arch
  `docker build`, so the pinned digest's OCI index carries no `arm64`; the
  operator image (`.github/workflows/build.yaml`) is built with buildx
  amd64+arm64, so only the agent image is single-arch. The arch line and the
  published-equals-repository line both surface this.
- **P-Q6 (CLI, reported):** the `completion` command emits only the bash
  script — `print_completion` in `kubeadp_cli.rs` hard-codes the bash script
  and has no shell selection (no argument, no flag). zsh and fish therefore
  get no script; the bash half is proven, the other two fail honestly.
- **P-Q7 (CLI, reported):** `config context add --token` accepts the flag but
  drops it — the token is neither stored on the context nor used as a
  credential-resolution source.
- **P-Q8 (CLI, reported):** `job start --idempotency-key` is parsed but
  dropped — `operator_start_job_body` in `kubeadp_cli.rs` has no idempotency
  field, so two parallel starts create two Jobs; the key has no effect.
- The agent-home expectation was checked against SPEC 6.5a and the
  operator-guide docs before the write line was written: both agree that the
  agent's home stays readable by a run but writable by none of them (shared
  read-write only for the named cache folders under the run's own home). No
  contradiction stands.
