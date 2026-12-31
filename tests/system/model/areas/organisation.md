# Organisation area — ledger of open points and their proofs

> **Placement tentative.** The `model/` tree is owned by cov-harness (the
> engine). A ping about this file's placement was sent 2026-12-31 with no
> reply; it is a new file in a new subdirectory and overwrites nothing. If
> cov-harness prefers another location, `git mv` it — the content is
> location-independent.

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

## CRD spec fields — 154 in the area

### Team.spec — 5

| field | proof |
|---|---|
| `Team.spec`, `.displayName`, `.description` | J13-01: created with both, read back equal, changed with PUT and the change is in the cluster; J74-01: the team fields |
| `Team.spec.a2a`, `.a2a.enabled` | J13-02: enabling/disabling flips the Team A2AReady condition and the trust surface |

Console-way field points: the cov-console sweeps (field set in console
1,152 / field changed on live 1,152 / triples 1,144).

### A2APolicy.spec — 23

All 23: `spec`, `rules`, `rules[]`, `rules[].actions[2]`, `rules[].effect`,
`rules[].from.{agent,labels,principalKind,role,spiffe,team}`,
`rules[].name`, `rules[].to.{agent,labels,principalKind,role,spiffe,team}`,
`rules[].ttl`, `rules[].when`.

Proof: J274 (create/read/change, a wrong value → `Ready False/InvalidRule`),
J278 (the `when` clause), J500 (bundle, audit ingest), J34-01 (policy,
directory and teams while members move), J13-02 (the team's A2A trust
surface). Sweep: the console field sweeps (cov-console).

### Project.spec — 127

Proof: the project journeys J3, J445, J263–273, J545–567 (owned by another
area's job, but they record these points). Sweep: the console field sweeps
(cov-console).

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
| the limit stops a loop | **OPEN** — no journey in the area drives it yet (candidate: the cov-harness walker or a future case) |
| waits over a restart and expires | J34-02 (the expiry over a pod restart), J278 (the ttl) |
| interrupting stops the turn | **OPEN** — no journey in the area drives it yet (candidate: the cov-harness faults) |

Each engine combo is recorded by the cases running on that engine (the cases
default to all three engines).

### object — 7 lines × 4 kinds (Project, Team, A2APolicy, Role) × 3 ways = 84

| line | kubectl/rest proof | console way |
|---|---|---|
| created with the least and with all fields, reads back equal | Team J13-01; A2APolicy J274; Project J3/J445; Role J48 | sweep: cov-console |
| changed, and the change is in the cluster | the same cases (the PUT assertions) | sweep: cov-console |
| changed by two at once refuses the second with a clear text | **OPEN** — no case in the area asserts the conflict text for these kinds (J41-04 does it for a Job, another kind) | sweep: cov-console |
| with a wrong value names the field | A2APolicy J274; Team J74; the rest covered by the CRD validation-rules sweep (1,004, cov-harness) | sweep: cov-console |
| deleted, asks before in the console, names what depends on it | Team J586 (the deletion refused while in use) | sweep: cov-console |
| a name at the longest length, and one longer | **OPEN** — no name-length case in the area | sweep: cov-console |
| listed, sorted, filtered and paged with 500 objects | **OPEN** — no list-scale case in the area | sweep: cov-console |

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
