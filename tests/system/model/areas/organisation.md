# Organisation area — ledger of open points and their proofs

`model/areas/` is the established location for area ledgers
(`sessions.md` is here); the rows file is
`model/rows/organisation.py`.

**Area (KA-181, job `cov-organisation`):** Project, Team, roles, A2A
policies and messages, rights, console/REST auth — plus the `object`
scenario lines of the four kinds in the area (Project, Team, A2APolicy,
Role), and the `load` and `clean-up` scenario groups (round 5).
`Role` is Kubernetes RBAC, not a kubeadp CRD, so it has no CRD
spec-field points.

Point counts are from `python3 tests/system/catalogue.py` of 2026-12-31
(12,601 points / 2,492 tests in total). **Proof** = a case that asserts the
point (case id + what it asserts); **sweep** = recorded only by a
cov-harness / cov-live / cov-console sweep (no single-purpose journeys are
allowed); **OPEN** = no case or sweep records it yet.

## CRD spec fields — 155 in the area (90 rowed, 65 without a row)

Rows live in `model/rows/organisation.py` (the walker makes the cases; the
probes read the effect in the product, never the written field). Console-way
field points (field set in console 1,152 / field changed on live 1,152 /
triples 1,144) are the cov-console sweeps.

### Team.spec — 5 (4 rowed)

| field | row (probe, effect) |
|---|---|
| `.displayName`, `.description` | `org_flat_view`, NOW (the REST view carries them) |
| `.a2a`, `.a2a.enabled` | `org_team_a2a_ready`, NOW (team_controller.go:201-218) |

No row: `Team.spec` (root: no surface beyond its children).

### A2APolicy.spec — 23 (all rowed)

All 23: `spec`, `rules`, `rules[]`, `rules[].actions`, `rules[].actions[]`,
`rules[].effect`, `rules[].from{,.agent,.labels,.principalKind,.role,.spiffe,.team}`,
`rules[].name`, `rules[].to{,.agent,.labels,.principalKind,.role,.spiffe,.team}`,
`rules[].ttl`, `rules[].when`.

Probe `org_policy_answer` (NOW): the `can-message` decision of a single rule
must be the one the policy code computes (a2a/policy.go `Decide`: Deny wins,
a false `when` skips the rule, an unmatched selector denies by default).
Selectors the world cannot match (`.role`, `.spiffe`) and the rule metadata
without a decision effect (`.ttl`, struct points) use the accepted-probe
`org_policy_accepted` (the policy is `Ready=True/Ready` and the decision
answers). The mesh fixture creates the team and two labelled agents the
selectors match. Journeys with the same surface: J274 (wrong value →
`Ready False/InvalidRule`), J278 (`when`), J13-02, J34-01.

### Project.spec — 127 (63 rowed)

| group | rowed (probe, effect) |
|---|---|
| `.displayName`, `.description` (2) | `org_flat_view`, NOW |
| `.contexts` (14 of 42) | `contexts`, `[]`, `[].name`, `[].configMap.name`, `[].configMap.optional` → `org_run_context`, NEXT_RUN (the run's `.kubeadp/context.md` carries the item's text, the `name=` tag and the ConfigMap key's content, and a missing optional ConfigMap does not fail the run); `[].type`, `[].description`, `[].text`, `[].mountPath`, `[].configMap`, `[].configMap.key` → `org_context_view`, NOW (the REST project view); `[].git{,.repository,.ref}` → `org_run_checkout`, NEXT_RUN (a throwaway job's worktree carries the checkout) |
| `.repos` (11 of 17) | `repos`, `[]`, `[].git` → `org_repo_root`, NOW (the agent pod carries `.roots/<project>.<repo>` with its worktree and the link `<project>/contexts/<repo>`, project_controller.go:247-263, repo_sync.go:104-126); `[].name`, `[].git{,.repository,.ref,.depth,.secretRef{,.name},.sync.enabled,.sync.interval}` → `org_repo_sync_plan`, NOW (the plan ConfigMap `<agent>-repo-sync` renders name/url/ref/root/period_secs/depth/token_env) |
| `.credentials` (7 of 9) | `credentials`, `[]`, `[].name`, `[].env`, `[].secretRef{,.key,.name}` → `org_run_credentials`, NEXT_RUN (the run's env var + the `Job.status.credentials` entry with origin "project") |
| `.grants` (3 of 7) | `grants`, `[].rwPaths`, `[].rwPaths[]` → `org_run_rw_path`, NEXT_RUN (a missing rw path is created as a directory at launch, kubeadp-agent DOCS.md:205, visible on the shared workspace PVC) |
| `.externalSecrets` (10 of 16) | `externalSecrets`, `[]`, `[].name`, `[].data`, `[].data[]`, `[].data[].secretKey`, `[].storeRef{,.kind,.name}`, `[].refreshInterval` → `org_project_secret`, NOW (the `Project.status.secrets` entry; without ESO the documented no-ESO state, project_external.go:96-97, the same J552-A proves) |
| `.skills` (5 of 13) | `skills`, `[]`, `[].git{,.repository,.ref}` → `org_run_checkout`, NEXT_RUN |
| `.hindsight` (7 of 7) | `.hindsight`, `.bank` → `org_project_bank`, NOW (the `<agent>-project-banks` ConfigMap); `.enabled`, `.tag`, `.autoRecall`, `.autoRetain`, `.turnSync` → `org_worker_config`, RESTART (the worker config is hashed into the pod, kubeadp.io/worker-config-hash) |
| `.plugins` (4 of 5) | `plugins`, `[]`, `[].name`, `[].options` → `org_plugin_config`, NOW (the engine config in `<agent>-server-context`, j271; rowed LAST: a real package would fail the agent's plugin-init) |

No row, with reasons:

- `Project.spec` (root): no surface beyond its children.
- `contexts[]`: `fileMode`, `runtime` (no observable in the product beyond a
  materialized file/mount, which the rowed context rows carry); `git.depth`,
  `git.path`, `git.recurseSubmodules`, `git.sync{,.enabled,.interval,.policy}`
  (repo-sync plans are rendered from `spec.repos` only — repo_sync.go
  `renderConfig`; a context's git is fetched by the worker at run time,
  job_contexts.go, where only the checkout is observable); `git.secretRef{,.name}`
  (a job run uses the agent's git credentials, job_contexts.go:166-194 — a
  mismatch is an error naming the project's repos, not a positive surface);
  `skill` + 9 children (a skill context is the same skill entry delivered by
  the channel rowed under `spec.skills`); `url` + 6 children (fetched by the
  worker at run time; no URL-fetch fixture in the offline world and closed
  egress on the test cluster — no row this round).
- `repos[]`: `baseBranch`, `description`, `git.path`, `git.recurseSubmodules`,
  `git.sync`, `git.sync.policy` — not rendered into the plan ConfigMap
  (repo_sync.go `renderConfig`); `sync.policy` HotReload and Rollout both run
  the sidecar (context_types.go:112-120), so the policy has no distinct
  surface.
- `credentials[]`: `fileMode`, `mountPath` (the file variant of a credential;
  the rowed probe carries the env delivery).
- `grants`: `env`, `env[]` (a glob list selecting worker env for the run —
  nothing matching exists in the rowed world, so no observable), `roPaths`,
  `roPaths[]` (a missing ro path has no surface, SPEC.md:1732; an existing
  one is readable by the run anyway — nothing to distinguish).
- `externalSecrets[]`: `data[].key`, `data[].property`, `data[].version`,
  `dataFrom{,[]}`, `dataFrom[].key` — without ESO the entry's status surface
  is identical for all of them (the rowed rows carry the channel).
- `skills[]`: `name`, `git.depth`, `git.names{,[]}`, `git.path`,
  `git.recurseSubmodules`, `git.secretRef{,.name}` — the run probe reads the
  checkout, which depends only on repository and ref (the rowed rows).
- `mcpServers` + 6 children: the plugin-init channel of `spec.plugins` (the
  rows of which prove it), but a row would need the session pod-installer
  machinery (fake npm packages into the agent pod), which this file does not
  carry.
- `plugins[].target`: renders into the tui config; the rowed rows carry the
  engine-config surface.
- `instructions`: the run-prompt channel (merged at job start,
  job_contexts.go); the mock engine does not echo it back — no observable in
  the rowed probes.

Journeys with the same surfaces (they record these points too): J3, J445,
J263–273, J545–567 (projects), J13-01/02 (teams), J274/J278/J500 (policies).

### Embedded access and credentials — 54 (Job.spec 27 + AgentSession.spec 27)

Each of the two kinds: `.access` 17, `.credentials` 1+8, `.project` 1.

Proof: J592-01 (the job access workflow: granted role, refused own rule,
bindings, token), J593-01 (the job credentials: delivered and revoked),
J57 (the session access rules), J36-01..04 (the rights of a run), J22 (the
run credentials).

## REST routes — 38 in the area

| route | proof |
|---|---|
| `GET/POST /namespaces/{ns}/projects`, `GET/PATCH/PUT/DELETE …/projects/{name}` | the project journeys (J3, J445, …); refusal per role: J41, J12, J603 |
| `GET …/projects/{name}/contexts/{context}`, `GET …/projects/{name}/repos/{repo}/branches` | the project journeys (J3, J263–273) |
| `GET …/agents/{name}/worker/projects` | J3 (the agent's projects through the worker) |
| `GET/POST/PUT/DELETE …/teams`, `GET …/teams/{group}`, `POST …/teams/{group}/members/{agent}/move` | J13-01 (CRUD, members, move); `DELETE …/teams/{group}` refused while in use: J586 |
| `GET/POST/PUT/DELETE …/a2apolicies`, `GET …/a2apolicies/{name}` | J274, J500, J34-01 |
| `GET …/a2a/can-message` | J13-04 (answers every action with both effects) |
| `GET …/access/roles`, `GET …/access/discovery` | J48 (the roles page: discovery, used-by) |
| `PUT …/jobs/{name}/access`, `PUT …/agentsessions/{name}/access` | J507 (the run access), J601 (the session life) |
| `GET /roles`, `GET/POST …/roles/`, `GET/PUT/DELETE …/roles/{name}`, `POST …/roles/{name}/available` | J48-01..06 (the namespace roles page) |
| `GET/POST /clusterroles`, `GET/PUT/DELETE /clusterroles/{name}`, `POST /clusterroles/{name}/available` | J48 (the cluster roles), J501 (the role writes: list, rename) |
| `GET /a2a/v1/directory` | J13-03 (the operator directory, agent-token auth and scoping), J34-01 |
| `GET /a2a/v1/audit`, `POST /a2a/v1/audit` | J34-02 (audit, directory and decision agree), J500 (the audit ingest) |
| `GET /a2a/v1/policy`, `POST /a2a/v1/messages`, `POST /a2a/v1/read` | J34-01..03, J504 (the A2A REST), J72 (the agent message caller) |

Every one of these routes is also recorded by the route × role sweep (648,
cov-live). Unauthenticated refusal on seven route families: J12-02.

## A2A policy actions — 14

`Allow`/`Deny` × `{interrupt, jobs:control, jobs:start, list, read-task,
reply, send}`.

Proof: J13-04 (`can-message` answers every action with both effects),
J34-01 (refused when the policy forbids), J34-02 (delivery, the audit, the
directory and the decision agree).

## Condition states — 43 in the area

| condition | proof |
|---|---|
| `Team:Ready` (4), `Team:Valid` (2) | J13-01 (the health of a team), J586 (the deletion block while it is in use) |
| `Team:MembersReady` (3) | J585 (AllMembersReady / MembersNotReady / NoAgents) |
| `Team:A2AReady` (2) | J13-02 (Enabled / Disabled) |
| `A2APolicy:Ready` (2) | J274 / J500 (Ready; a wrong rule → InvalidRule) |
| `Agent:TeamValid` (4) | J13-01, J585 |
| `Agent:A2AReady=True/MeshReady` | J34-01 |
| `Agent:A2AReady=False/DaemonTooOld` | **OPEN** — needs a too-old daemon fixture |
| `AgentSession:AccessGranted` (4) | J57 (Granted / NoAccess / AccessPending / AccessRefused) |
| `AgentSession:AccessToken` (10), `AgentSession:Credentials` (9) | J593-01 (Delivered / Revoked with the exact annotations), J57, J36; the provider-failure reasons (Unsupported, SettingsInvalid, ProviderQuotaOK, ServerTokenPending, TokenRequestFailed, DeliveryFailed) are **OPEN** — no case drives them yet |
| `Job:AccessGranted` (2), `Job:Succeeded=False/AccessRefused` | J592-01 (Granted→AccessRevoked; the refusal with the exact policy reason) |

## kubeadp.io keys — 19 in the area

| key | proof |
|---|---|
| `access-owner-{kind,name,namespace,uid}` | J592-01 (the owner attribution on the run's RBAC objects) |
| `access-token-{boot-id,expires-at,issued-at,k8s-issued-at,k8s-state}` | J592-01 (issued while the run is up, removed when it ends) |
| `credentials-{hash,boot-id}` | J593-01 (the 64-hex fingerprint, the agent's worker boot id, removed at the end) |
| `applied-session`, `context-hash` | J593-01 (`applied+<hash>` on the session; the hash on the context ConfigMap) |
| `access` | J57 (the session access rules) |
| `agent-session`, `session-name`, `session-namespace` | J57, J601 (the session life) |
| `team`, `team-members` | J13-01, J585 (the team annotations on the agents) |

## Scenario lines

### rights — 8 lines × 8 combos (role × sign-in) = 64

Scenario owner: `rights_*` (rows/organisation.py; the dimensions come
as function parameters). Every line claims the `token` sign-in only
and raises `NotClaimed` for oidc: the oidc sign-in runs through the
console and Dex, cov-console. The identity is a dedicated
ServiceAccount bound to the chart example role `j10-<role>`
(`_role_token`; re-calling it is a renewal of the same identity).
Journeys with the same surface: J12, J41, J603.

| line | scenario claim |
|---|---|
| sees exactly the objects of its namespaces | `rights_sees_exactly`: nobody is refused on the agents and projects lists; viewer, operator and admin list 200 with their own agent and project in and a foreign agent out |
| gets the documented refusal for every action beyond its role | `rights_denied_beyond`: the documented refusal beyond the example table (nobody: may read nothing; viewer: may not create agents; operator: may not create projects) — admin has no action beyond its role in the table, NotClaimed |
| sees no button in the console for what it may not do | `rights_no_button`: the console's capability data is the web-user route `GET /access/roles` — nobody / viewer / operator get 403 (no data, no button); admin gets 200 with `operatorGrantAny=false` (the cluster grantAny) and `canUpdate=true` for the world's job |
| loses access at once when its binding is removed | `rights_binding_removed`: a bound identity lists 200, the deleted binding refuses 403 within the bound, the re-applied binding allows again; nobody has no binding, NotClaimed |
| keeps working when its token is renewed in the middle of an action | `rights_renewed_mid_action`: a running job is read with the old token while the renewed token of the same identity works too; nobody may not start the action a renewal sits inside, NotClaimed |
| has its name in the audit record of every change | `rights_audit_record`: `GET /api/v1/a2a/v1/audit` is refused to nobody (403), answered 200 with the rows shape (`fromAgentId` / `toAgentId` / `fromRun` / `messageId`) to the roles; the audit is off by default, so the claim is the shape, not the content — and it is A2A-only (Gaps) |
| cannot read a Secret by any page or route | `rights_no_secret`: a marked Secret is not readable by any route as the role (403/404, the marker never in the body); the console half: cov-console |
| cannot use the token of another audience, an expired or a changed one | `rights_token_bound`: the token of another ServiceAccount is refused, a token minted for 15 s is refused 401 after it expires, a changed identity (binding removed) is refused |

### messages between agents — 7 lines × 12 combos (engine × from × to) = 84

Scenario owner: `msg_*` / `loop_limits` (rows/organisation.py). The
sender is the agent's pod-bound mesh token sent as `Authorization:
Bearer`; the body names the job runs as `from` / `to` — there is no
`sender` field at the boundary. Every line claims the job → job
combos and raises `NotClaimed` when `from` or `to` is a session:
the session runs of the messages lines are the sessions area's.
Journeys with the same surface: J13-03/04, J34, J72.

| line | scenario claim |
|---|---|
| a message arrives once with the true sender | `msg_arrives_once`: the send answers 200 with the delivery verdict; the same id again is refused `409 duplicate`; a forged sender (another agent's token claiming the run) is refused `404 unknown_target` |
| a question is answered and the answer finds the sender | `msg_answer`: the question is delivered, the answer back with the receiver's token to the sender's run is delivered too, and a forged answer is refused `404 unknown_target` |
| a message to a run that is gone, ended, killed or not yet started ends with an answer | `msg_gone_run`: the ended run is refused `404 unknown_target`; the not-yet-started run ends with a documented answer (200 queued, 404 or 503), never a hang |
| a message is refused when the policy forbids it | `msg_policy_refused`: a Deny rule refuses the send `403 policy_denied` naming the rule; the same policy flipped to Allow delivers |
| the limit of messages and hops stops a loop | `loop_limits`: `hop=4` is refused `403 hop_limit` while the same body at `hop=1` is refused `404 unknown_target` (the hop gate is the difference), and the per-agent rate limit answers the documented `429 rate_limited` after about 300 messages from the fresh agent |
| a message waits over a restart of the receiver and expires at its time | `msg_waits_restart`: the down receiver answers a documented refusal (404/503) that frees the id, and the same id is delivered once the receiver is back — the wait is the durable inbox, whose 1 h expiry is not claimed precisely (Gaps) |
| an interrupting message stops the turn, others wait for its end | `msg_interrupt_wait`: the boundary truth — while the receiver's turn runs, further messages are accepted (200) and wait in the durable inbox; the interrupt framing itself is daemon-side, no /api/v1 field (Gaps) |

Each engine combo is recorded by the cases running on that engine (the cases
default to all three engines).

### object — 7 lines × 4 kinds (Project, Team, A2APolicy, Role) × 3 ways = 84

| line | kubectl/rest proof | console way |
|---|---|---|
| created with the least and with all fields, reads back equal | scenario `obj_created_readback` (rows/organisation.py; kubectl and rest ways, all four kinds — the read-back through the same way equals the sent value under it); journeys with the same surface: Team J13-01, A2APolicy J274, Project J3/J445, Role J48 | sweep: cov-console |
| changed, and the change is in the cluster | scenario `obj_changed` (the cluster object carries the changed value, read independently of the way) | sweep: cov-console |
| changed by two at once refuses the second with a clear text | scenario `obj_two_at_once` (kubectl: the second writer holds the cluster role token and `kubectl replace`s with the stale `resourceVersion` — the API server refuses the stale writer "has been modified" for all four kinds; rest: Project is a PATCH with a stale `generation`, A2APolicy a PUT with a stale `generation` — the documented "The \<kind\> was modified by another user. Reload the page and repeat the change." — and Role a PUT with a stale `resourceVersion` ("has been modified"); Team × rest is NotClaimed: the Team update route re-reads the object before it writes, so two REST writers never conflict, and the kubectl way carries the line) | sweep: cov-console |
| with a wrong value names the field | scenario `obj_wrong_value` (the API refusal names the field: `spec.contexts[0].type`, `spec.a2a.enabled`, `spec.rules[0].effect`, `rules[0].verbs[0]`); journeys: A2APolicy J274, Team J74; the remaining CRD rules: the validation-rules sweep (1,004, cov-harness) | sweep: cov-console |
| deleted, asks before in the console, names what depends on it | scenario `obj_deleted` — REST: a referenced Project answers 409 `project_in_use` naming the agent, a membered Team 409 `team_has_members` naming it, both delete after the dependent goes; kubectl: the Team finalizer keeps the team with `Ready=False/MembersExist` and the exact message until the member is gone (J586 has the same surface); the console ask: cov-console | sweep: cov-console |
| a name at the longest length, and one longer | scenario `obj_name_length` (253 chars is stored and reads back, 254 is refused naming the 253 limit, kubectl and rest ways) | sweep: cov-console |
| listed, sorted, filtered and paged with 500 objects | scenario `obj_fifty` (the line's 500 objects are suspended CronJobs — any other kind is NotClaimed: 500 of it would start runs; one `List` apply creates all 500; kubectl: 500 listed, sorted by name, the label filter keeps only the 500, `--limit=100 --continue` pages exactly five and stops at the end; rest: `total` 500, the default page is 20 with has-more, the `limit=100` offsets cover all 500, `createdAt` is monotonic in the default order, the offset past the end is empty, the name filter is a case-insensitive substring) | sweep: cov-console |

The console way and the kinds outside the area (Agent, AgentTemplate, Job,
CronJob, AgentSession, KubeadpConfig) belong to other jobs' areas.

### repository — 5 lines × 12 combos (host × access) = 60

Ownership: assigned to `cov-organisation` by the round-4 review
(the ownership question below is resolved).

Scenario owner: `repo_*` (rows/organisation.py). The mutating probes
own one repository each (the gitea create / rename / branch helpers
in runner/gitea.py) and never touch the seeded READMEs. Every line
claims the `gitea` host and raises `NotClaimed` for another host
(not seeded in the test world) and for the `ssh key` access (no ssh
key is seeded).

| line | scenario claim |
|---|---|
| is cloned, followed and used by a job | `repo_used`: the followed worktree under `.roots/<project>.<repo>` carries the pushed content (content-aware wait, no sync race) |
| with a wrong credential names repository and cause | `repo_wrong_cred`: the repo never materializes (no worktree, no link) and the agent stays Ready; the cause text lives in the repo-sync sidecar's logs, which the framework has no route for — the negative truth is claimed instead (Gaps); `public` has no credential to get wrong, NotClaimed |
| that is renamed, emptied or force-pushed is followed or reported | `repo_renamed_emptied`: the rename is followed (old root gone, new root synced), the empty push is reported; force-push has no gitea-API form (Gaps) |
| gets a pushed branch only when the credential of the run allows it | `repo_pushed_branch`: a pushed branch on a private repo appears in the worktree only for the credential that may read it; `public` NotClaimed (no credential gate) |
| over a proxy and with an own certificate authority works | `repo_proxy`: the documented channel — the agent pod carries `HTTP_PROXY` / `HTTPS_PROXY` / `NO_PROXY` with the in-cluster exclusions; the end-to-end proxy with an own certificate authority is not claimed (Gaps) |

### load — 13 lines (no dimensions) = 13

Scenario owner: `load_*` (rows/organisation.py). No dimensions — the
J606 walker runs the group as a shared lane, alone after the other
lanes, on opencode only. The cluster is shared: at most 3 agents and
20 running jobs at once, the mock engine only, sizes from the
namespace's ResourceQuota. What repeats is a table: one profile per
line (how many, how fast, which limit) drives the shared actors of
runner/load.py (count-bounded submitters, a watcher that tracks the
queue to its answers, a sampler that measures concurrency), and one
evaluation serves all of them: no lost job, no double, the actors'
violations and errors empty, the per-agent capacity never exceeded,
the queue FIFO per agent, the longest wait bounded, and the memory of
the operator flat (after ≤ before × 1.5 + 200 MB).

| line | scenario claim |
|---|---|
| a day with 500 jobs, 20 sessions and 50 schedules loses nothing | `load_day` (20 minutes: 500 jobs from two count-bounded submitters, 20 sessions created, bound and started, 50 schedules each fired exactly once with their child jobs in the ledger; the queue empties by itself) |
| 50 jobs created in one second all end, in order per agent | `load_burst` (one kubectl `List` write of 50 jobs over 3 agents; all end; the per-agent FIFO from the queued/running observations) |
| 20 agents start at once | `load_agents20` (round 6: writable now — one `List` write of 20 agents with small requests, 512 MiB each, where the default 1 GiB would be 20 Gi against the 16 Gi quota; all 20 reach Ready within the window, each with its own server pod; the memory of the operator stays flat) |
| a log of 1 GB opens and scrolls in the console | `load_gb_log` (round 6: the world seeds it — `j17_gb_log` writes 1 GiB in a loop of 64 KiB text events; the API half is claimed: the log route opens the first page (200, non-empty, fast) and scrolls through the `next_offset` pages until the end at or beyond 1 GiB (16 MiB pages, each fast); the agent server pod and the operator memory stay flat; the console half — opening and scrolling the UI — is cov-console's, so the line stays open for it) |
| a diff of 10,000 files is shown or refused with a text | `load_big_diff` (round 6: the world seeds it — `j17_diff_10k` writes 10,000 files by a shell loop in the worktree; the diff route either shows the diff with all 10,000 files named (200) or refuses with the documented 16 MiB text (413) — either answer is fast; the memory stays flat; the console half is cov-console's, so the line stays open for it) |
| a list of 5,000 jobs answers in under a second | `load_list` (round 6: the measured list is the product's REST route, the console's own first page — `limit=100`, ascending — under a second with `total` 5,000; no kubectl; the 5,000 jobs point at an agent that does not exist, so the controller leaves them unassigned (AgentNotFound only after the five-minute grace) — no agent works on them and no pod is ever made (asserted); afterwards the label delete removes all of them and the list answers 0) |
| 30 viewers follow one session | `load_viewers` (one started session; 30 concurrent read-only terminal streams all receive frames; the console half is cov-console's) |
| the memory of controller, server and agent is flat over 8 hours | `load_mem8h` — unproven by name: the line asks for 8 hours; it belongs to the long run (cov-platform `runner/longrun.py`), which takes its samples when it is merged |
| the number of threads, files and database rows is flat over 8 hours | `load_threads8h` — unproven by name: the line asks for 8 hours; it belongs to the long run (cov-platform `runner/longrun.py`), which takes its samples when it is merged |
| the disk is flat over 200 jobs with clean-up on | `load_disk` (clean-up armed and the retention limit global → a quiet namespace is required, NotClaimed when finished jobs lie elsewhere; 200 jobs over 3 agents; the per-agent worker disk is flat and under 90%) |
| one busy agent does not slow the others | `load_busy` (24 jobs keep one agent busy; the one job of each of the other two agents ends within three minutes while the stream runs) |
| requests over the limit are refused and the next minute works again | `load_rate` (a held j5_stall run; 40 rapid mesh-token sends from one run trip the documented 30/minute run limit → `429 rate_limited`; after the one-minute window the next send is 200) |
| all of it again while faults of the parts happen in between | `load_faults` (the scaled day: 200 jobs, 4 sessions, 5 schedules, 12 minutes, plus the Disturber — controller restart, server pod deleted, agent pod deleted, API cut — with a 60 s grace window; the same evaluation) |

### clean-up — 5 lines × 2 runs (job, session) = 10

Scenario owner: `clean_*` (rows/organisation.py). The product's
automatic clean-up is jobs-only (the TTL/retention sweep in
job_controller.go; the worker-job finalizer in job_lifecycle.go), so
every line is NotClaimed for `run=session` — session runs are the
sessions area's. Two mechanisms: (A) the controller's automatic
deletions via the cluster-scoped `KubeadpConfig` `spec.cleanup` —
`ttlSecondsAfterFinished` per job (controller log: "deleting Job due
to TTL expiration") and `maxRetainedJobs` as a per-namespace global
count (the oldest by CompletionTime then name, all in one reconcile:
"deleting Jobs due to retention limit"); (B) the worker-job clean-up
on Job deletion behind the finalizer `kubeadp.io/worker-job` —
skipped while `kubeadp.io/retain-worker-job=true` or
`kubeadp.io/adopted=true`; postponed through the agent's
`kubeadp.io/pending-job-cleanups` annotation and a Warning
`WorkerJobNotCleaned` event on the job while the worker is
unreachable, drained with a Normal `WorkerJobCleaned` on the agent
once it is back; the deletion is never blocked.

| line | scenario claim (run=job) |
|---|---|
| removes only what is older than the rule says | `clean_ttl` (TTL 45 s with retention raised: the older finished job goes with its name in the controller log while the job that finished ten seconds later stays — its own TTL has not run) |
| never touches a run that is active, kept or adopted | `clean_untouched` (clean-up armed: the running job older than the TTL stays, the finished job with the retain annotation keeps its log and state row, the finished job with the adopted label keeps its log and state row) |
| removes worktree, branch, log, database rows and account together | `clean_together` (delete the Job CR: the worker job is gone, the worktree directory is gone before repo-sync re-checks out, the job pod is gone, the state log is gone (row count 0 where observable), no new branch) |
| reports what it removed and what it could not remove | `clean_report` (the job deleted while its worker pod is deleted: the deletion is never blocked; the clean-up is postponed in the agent's pending annotation with the Warning `WorkerJobNotCleaned` on the job; the annotation drains and the agent gets the Normal `WorkerJobCleaned` and the worktree goes once the worker is back; the "could not remove" half needs a failing Delete — broken controller RBAC — which the shared cluster cannot trigger (Gaps)) |
| works after months of objects at the first start | `clean_backlog` (a quiet namespace is required — the retention limit is global, so NotClaimed when finished jobs lie elsewhere; 8 finished jobs; retention 2 → the six oldest go, each named in the controller log) |

## Dimension pairs (1,939 in total)

- `caller-role` (none, viewer, operator, admin, **namespace-scoped,
  custom-rules**): not extractable from objects, so it is recorded only by a
  sweep that sets the slots — the route × role sweep (648) and the refusal
  sweeps (cov-live). The J12 / J41 / J603 cases assert the behavior but do
  not record the pair.
- `access-of-run` (Job / AgentSession `spec.access`): extractable — J592-01,
  J57, J36 record these pairs in their real runs.

## State transitions

No transition or transition-pair point matches the area
(`access|team|credential` filter, 2026-12-31) — nothing in the area.

## Gaps and contradictions (round 4)

- **The audit is agents-only.** The product's audit route
  (`GET /api/v1/a2a/v1/audit`) records A2A messages only
  (`fromAgentId` / `toAgentId` / `fromRun`); there is no audit route
  for user or object changes, so the rights line "has its name in the
  audit record of every change" cannot be claimed beyond A2A.
  Documentation/code contradiction, re-reported to the supervisor in
  the round comment.
- **No logs route for the sidecar's cause text.** The repo-sync
  sidecar names repository and cause in its logs; the framework has
  no logs route for a sidecar, so `repo_wrong_cred` claims the
  negative truth (the repo never materializes, the agent stays
  Ready) instead of the cause text.
- **No interrupt field at the boundary.** `A2APostMessageRequest`
  has no interrupt field; the interrupt framing is daemon-side.
  `msg_interrupt_wait` claims the boundary truth (further messages
  are accepted while the turn runs) and nothing more.
- **The inbox expiry (1 h) is not claimed precisely.**
  `msg_waits_restart` proves the wait and the id being freed by the
  failed delivery, not the 1 h expiry time.
- **Force-push has no gitea-API form.** `repo_renamed_emptied`
  claims the rename and the empty push; the force-push variant is
  not driven.
- **The proxy end-to-end is not claimed.** `repo_proxy` claims the
  documented env channel (`HTTP_PROXY` / `HTTPS_PROXY` / `NO_PROXY`
  with the `.svc` / `.cluster.local` exclusions); the end-to-end
  proxy with an own certificate authority is not driven.
- **J504 repaired (bf1a5b6).** The case sent a `sender` field the
  boundary does not have; the message body is the job run (`from` /
  `to` with the run name) and the sender is the pod-bound mesh
  token. A minimal self → self Allow `A2APolicy` is required
  because the policy always applies (no self-delivery exemption in
  `Decide`); the case applies it first and removes it in the end.
- **Gate mechanics observed this round** (the gate, SHOWN_ONLY and
  the idle product are untouched): a claiming scenario must change
  the world (increase the idle product's `acts`) before it asserts,
  so the rights and repository scenarios create their objects
  before the first ask; a line outside `CLUSTER_AREAS` must fail on
  a real exception for at least one combo of its dimensions;
  `@c.scenario(line, unproven=...)` keeps a line open in the
  coverage while its case runs; the scenario catalogue moved from
  `scenarios.py` to `scenario_lines.py` (model/).

## Gaps and contradictions (round 5)

- **"Could not remove" at the automatic clean-up needs broken
  controller RBAC.** Mechanism (A) reports a deletion that failed
  when the Delete call fails; the shared cluster's controller RBAC
  is intact, so a failing Delete cannot be triggered. `clean_report`
  claims the positive report and mechanism (B)'s postponed path
  instead.
- **The 8-hour flatness window exceeds the case budget.** The two
  8-hour load lines stay unproven by name; the evaluation (the
  operator's memory flat) runs on every claimed load line over a
  window of minutes.
- **The test world's largest artifacts are below the lines'
  sizes.** 50 MB of log (j17_large_log) against the 1 GB line, one
  5 MB file (j17_large_diff) against the 10,000-file diff line;
  both stay unproven by name.
- **The 20-agents line against the shared cluster cap of 3 agents
  at once.** Unproven by name.
- **The console halves of the load lines are cov-console's** (the
  1 GB log scrolling, the 30 viewers watching in the console).
- **rows/shared.py.** The wait / probe-job / mesh-token / tag
  helpers moved out of organisation.py into rows/shared.py and are
  used by jobs.py and support.py; platform.py keeps its own
  journey-timeout poller (its env fixtures conflict with the
  shared one).
- **Gate mechanics for dimension-less and fully-NotClaimed lines.**
  A line whose case raises `NotClaimed` for every combo claims
  nothing — the gate demands a real exception after an increased
  `acts` — so the five unproven load lines run their offline assert
  first (a clean failure on the gate world) and raise `NotClaimed`
  only on the real path; `unproven=` keeps them open in the
  coverage.

## Repository lines — ownership (resolved)

`scenario_lines.py` has a `repository` group (host 4 × access 3 × 5
lines = 60 points). The round-4 review assigns it to
`cov-organisation`; the scenarios live in rows/organisation.py
(`repo_*`) as recorded in the Scenario lines section above.

## Sweep-owned points that touch the area

No journeys may be written for these (the architecture forbids
single-purpose journeys); they are listed so the area's gate is readable:

| sweep | size | owner |
|---|---|---|
| REST route × role | 648 | cov-live |
| command × refusal | 252 | cov-live |
| CRD validation rules | 1,004 | cov-harness |
| daemon refusals | 152 | cov-harness / cov-live |
| chart values | 228 | cov-harness |
| console walk | ~2,600 | cov-console |
