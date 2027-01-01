# Organisation area — ledger of open points and their proofs

`model/areas/` is the established location for area ledgers
(`sessions.md` is here); the rows file is
`model/rows/organisation.py`.

**Area (KA-181, job `cov-organisation`):** Project, Team, roles, A2A
policies and messages, rights, console/REST auth — plus the `object`
scenario lines of the four kinds in the area (Project, Team, A2APolicy,
Role). `Role` is Kubernetes RBAC, not a kubeadp CRD, so it has no CRD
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
| `.contexts` (14 of 42) | `contexts`, `[]`, `[].name`, `[].type`, `[].description`, `[].text`, `[].mountPath`, `[].configMap{,.name,.key,.optional}` → `org_context_view`, NOW (the REST project view); `[].git{,.repository,.ref}` → `org_run_checkout`, NEXT_RUN (a throwaway job's worktree carries the checkout) |
| `.repos` (11 of 17) | `repos`, `[]`, `[].name`, `[].git{,.repository,.ref,.depth,.secretRef{,.name},.sync.enabled,.sync.interval}` → `org_repo_sync_plan`, NOW (the plan ConfigMap `<agent>-repo-sync` renders name/url/ref/root/period_secs/depth/token_env) |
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

| line | proof |
|---|---|
| sees exactly the objects of its namespaces | token: J41-01/02 (the chart roles, the personas), J603-01 (namespace-scoped), J12-03 (per-role RBAC); **oidc: OPEN** — the console login (cov-console) |
| gets the documented refusal for every action beyond its role | J41-01 (the refusal body names the missing grant), J603-02 (custom rules), J603-01 (another namespace), J12-02 (unauthenticated) |
| sees no button in the console for what it may not do | sweep: the console walk (cov-console, ~2,600) |
| loses access at once when its binding is removed | J603-03 (the same token: 200 → 403 after the RoleBinding is deleted, 200 again after it returns) |
| keeps working when its token is renewed in the middle of an action | J603-04 (the job started with token 1 is followed with it while token 2 works) |
| has its name in the audit record of every change | A2A only: J34-02. **There is no REST audit route in the product** (verified: `authz.go` registers only `a2a/v1/audit`) — the REST half of the line is not product behavior; reported to the supervisor, not claimed |
| cannot read a Secret by any page or route | J603-05 (four paths as admin and as chart viewer: no secret content, 404); the console half: cov-console |
| cannot use the token of another audience, an expired or a changed one | J12-01 (garbage / expired / wrong-audience → 401); the nobody role: J12-02, J41-05 |

### messages between agents — 7 lines × 12 combos (engine × from × to) = 84

| line | proof |
|---|---|
| arrives once, with the true sender | J34-02 (delivery and ordering, no loss over a pod restart) |
| a question is answered | J72 (the agent message caller), J34-03 |
| the answer reaches a run when it ends | J34-03 |
| is refused when the policy forbids | J13-04, J34-01 |
| the limit stops a loop | scenario `loop_limits` (rows/organisation.py, real-only): the agent's mesh token posts to `a2a/v1/messages` — `hop=4` is refused `403 hop_limit` while the same body at `hop=1` is refused `404 unknown_target` (the hop gate is the difference), and the per-agent rate limit answers the documented `429 rate_limited` after about 300 messages from the fresh agent |
| waits over a restart and expires | J34-02 (the expiry over a pod restart), J278 (the ttl) |
| interrupting stops the turn | **OPEN** — no journey in the area drives it yet (candidate: the cov-harness faults) |

Each engine combo is recorded by the cases running on that engine (the cases
default to all three engines).

### object — 7 lines × 4 kinds (Project, Team, A2APolicy, Role) × 3 ways = 84

| line | kubectl/rest proof | console way |
|---|---|---|
| created with the least and with all fields, reads back equal | scenario `obj_created_readback` (rows/organisation.py, real-only; kubectl and rest ways, all four kinds — the read-back through the same way equals the sent value under it); journeys with the same surface: Team J13-01, A2APolicy J274, Project J3/J445, Role J48 | sweep: cov-console |
| changed, and the change is in the cluster | scenario `obj_changed` (the cluster object carries the changed value, read independently of the way) | sweep: cov-console |
| changed by two at once refuses the second with a clear text | **OPEN** — no public way to force a conflict: the framework's write paths strip the `resourceVersion` (truth `put()`), and the Project/Team routes never check it (only the A2APolicy and Role routes do); needs framework support for an RV-carrying write | sweep: cov-console |
| with a wrong value names the field | scenario `obj_wrong_value` (the API refusal names the field: `spec.contexts[0].type`, `spec.a2a.enabled`, `spec.rules[0].effect`, `rules[0].verbs[0]`); journeys: A2APolicy J274, Team J74; the remaining CRD rules: the validation-rules sweep (1,004, cov-harness) | sweep: cov-console |
| deleted, asks before in the console, names what depends on it | scenario `obj_deleted` — REST: a referenced Project answers 409 `project_in_use` naming the agent, a membered Team 409 `team_has_members` naming it, both delete after the dependent goes; kubectl: the Team finalizer keeps the team with `Ready=False/MembersExist` and the exact message until the member is gone (J586 has the same surface); the console ask: cov-console | sweep: cov-console |
| a name at the longest length, and one longer | scenario `obj_name_length` (253 chars is stored and reads back, 254 is refused naming the 253 limit, kubectl and rest ways) | sweep: cov-console |
| listed, sorted, filtered and paged with 500 objects | **OPEN** — no bulk-create in the framework's public API | sweep: cov-console |

The console way and the kinds outside the area (Agent, AgentTemplate, Job,
CronJob, AgentSession, KubeadpConfig) belong to other jobs' areas.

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

## Repository lines — ownership question

`scenarios.py` has a `repository` group (host 4 × access 3 × 5 lines = 60
points). The KA-181 split gives `cov-organisation` "projects, teams, roles,
messages, access" — the repository (git-host sync) is not in the list.
**OPEN QUESTION for the supervisor** (asked in the round comment): which
job records the 60 repository points.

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
