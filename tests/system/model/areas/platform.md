# Area: platform

The platform slice of the coverage model: the helm chart values of the kubeadp
chart (what each value renders into), the sandbox isolation of a run (ten lines
of scenarios of use), and the upgrade of the installation (nine lines of
scenarios of use). Points come from `tests/system/model/scenario_lines.py` (GROUPS
`isolation`, `upgrade`) and `tests/system/coverage.py`
(`universe()["helm"]`, the 228 chart-value keys in catalogue order). A point is
covered when a passing case proves its effect: for the chart values the sweep
program in `model/rows/platform.py` proves every row against a rendered chart;
for the scenario lines the `@c.scenario` functions in the same file are called
by the coverage walker (`ctx.scenario(line, **dims)`) — in this release the
scenario lines are registered and validated, not yet executed by the runner.

Related areas that are *not* mapped here: job lifecycle and job actions (the
isolation line "fork, review and export" drives them but they belong to the job
area), the AgentSession area (the grants line creates sessions; their surface
is mapped in `sessions.md`), the security-model documentation itself.

## Point inventory (platform slice)

| kind | points |
|------|-------:|
| helm chart values (`charts/kubeadp` values tree, `universe()["helm"]`) | 228 |
| scenarios of use: `isolation` (10 lines x 3 engines x 3 runtimes) | 90 |
| scenarios of use: `upgrade` (9 lines x 4 from-versions) | 36 |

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

## Scenarios of use — mapping

All 19 lines are registered with `@c.scenario` in `model/rows/platform.py`
(one function per line; the walker calls it once per point with all
dimensions). The 10 isolation functions: `iso_sibling`, `iso_token`,
`iso_creds`, `iso_procs`, `iso_net`, `iso_write`, `iso_envlink`, `iso_grants`,
`iso_refusal`, `iso_actions`. The 9 upgrade functions: `up_running_jobs`,
`up_running_sessions`, `up_objects_valid`, `up_data_kept`, `up_schemas_once`,
`up_stops_midway`, `up_rollback`, `up_old_cli`, `up_old_agent_image`. Each
call proves exactly its own point id (`isolation: <line> [engine=E runtime=R]`
/ `upgrade: <line> [from=V]`). Execution of the scenarios is the
cov-harness walker's; the runner in this release registers and validates them
only (contract gate: keys must be exact catalogue lines).

## Open items (cases to write or extend)

| id | item | plan | binding |
|----|------|------|---------|
| P-OPEN-1 | in-session read/write effect of grants: the mock session engines record prompts but do not execute tools, so the ro/rw effect inside a session is unproven; only the policy file is asserted | prove in-session once a session engine that executes tools is in the mock roster | the grants line |
| P-OPEN-2 | the net line's denial depends on the CNI enforcing NetworkPolicies; kind does, a permissive CNI does not | record the CNI in the run report; treat an unenforced CNI as an environment failure, not a product one | the net line |
| P-OPEN-3 | gvisor/kata points need the RuntimeClass on the target cluster | the functions name the missing RuntimeClass when absent; the cluster operator adds gvisor/kata to cover those 60 points | 60 of the 90 isolation points |
| P-OPEN-4 | runc proc visibility is backend-dependent (probe-driven: namespaces vs Landlock+subreaper); only the invariants are asserted (memory refused, own group visible) | split into backend-specific points if the catalogue gains a backend dimension | the procs line |
| P-OPEN-5 | the upgrade workflow needs a disposable cluster plus the published OCI chart and images of all four versions | run with `KUBEADP_DISPOSABLE_CLUSTER=1` on the disposable cluster once it is provisioned | all 36 upgrade points |
| P-OPEN-6 | the mock engines keep no engine-side session transcript, so the session lines of the upgrade prove the product side only (phase, sessionId, message accepted) — the engine-side conversation content is unproven | an engine-side transcript in the mock roster, or a real-model variant | upgrade lines 2 and 4 |

## Quirks and defects found while mapping (report, not test changes)

- **P-Q1 (chart defect, reported):** `charts/kubeadp/templates/controller/
  webhook.yaml` renders the ValidatingWebhookConfiguration's webhook list at
  the top level (`webhooks:`) instead of under `spec:`. The API server prunes
  the unknown field, so the quota admission webhook is silently disabled on a
  real cluster (`kubectl apply --validate=strict` rejects the object). The
  table row is pinned to the rendered form (`webhooks[0].timeoutSeconds`) with
  a note, so the sweep documents the current render; the chart must be fixed
  separately.
- **P-Q2 (chart dead value, reported):** `agent.image.pullPolicy` has no render
  site anywhere in the chart — no container sets `imagePullPolicy` from it.
  The row is an existence check with the note "no observable effect; reported".
- The agent-home expectation was checked against SPEC 6.5a and the
  operator-guide docs before the write line was written: both agree that the
  agent's home stays readable by a run but writable by none of them (shared
  read-write only for the named cache folders under the run's own home). No
  contradiction stands.
