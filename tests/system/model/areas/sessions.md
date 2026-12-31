# Area: sessions

The AgentSession area: the life of an interactive session on an orchestrator
agent, its REST routes, daemon routes, CLI commands, spec fields, defaults,
validation rules, status conditions, state transitions, share links,
terminals, run identity and access, and its memory. Points come from
`tests/system/catalogue.py` (kind labels as printed there); a point is
covered when a passing case asserts its effect on the cluster — `ctx.prove*`
records the surface for the coverage gate, assertions without a prove call
prove the behaviour and are marked "(asserted)".

Related areas that are *not* mapped here: job lifecycle (cov-job-actions),
A2A policies and team membership (W13, `j34_messages.py`), agent lifecycle
and template effects (W3, `j33_shared_agent.py`, `j78_agent_conditions.py`),
console pages/device/theme matrices (console suites), CRD refusals of every
kind (W12, `j16` generated cases).

## Point inventory (sessions slice)

| kind | points |
|------|-------:|
| REST routes (operator) with `agentsessions` | 19 |
| REST route x role (19 x 4) | 76 |
| daemon routes with `sessions` | 17 |
| daemon route x refusal (17 x 2) | 34 |
| kubeadp-cli commands (`session ...`) | 15 |
| command x refusal (15 x 3) | 45 |
| CRD spec fields (`AgentSession.spec...`) | 134 |
| field set in the console / changed on a live object | 2 x 134 (console suites) |
| CRD defaults | 10 |
| CRD validation rules | 63 |
| condition states (`AgentSession:*`) | 54 |
| kubeadp.io keys | 5 |
| state transitions / transition pairs (session) | 12 / 52 |
| scenarios of use: `session` | 15 x engine |
| scenarios of use: `life of a run`, `real model`, `clean-up`, `object` with run/kind = session | 75 + 15 + 5 + 24 |
| shared scenarios touching sessions (`messages`, `upgrade`, `load`, `fault of the cluster`) | see their areas |

## Present journeys (what exists)

| journey | cases | proves for this area |
|---------|-------|----------------------|
| `j7_sessions.py` | J7-01..09 | create on orchestrator (Pending, echo), deny on worker agent, read-back + deterministic ids, message + empty-message refusal, start/stop/restart phases, duplicate create refused, log tail, delete, suspended flag |
| `j31_refusals.py` | J31-01..03 | create refusals (worker 422, invalid body, unknown agent), role refusals across the session route table, invalid values on log/share/terminal/message |
| `j32_session_day.py` | J32-01 | a working day: messages in order, files, merged instructions (lastAppliedInstructions, appliedAt), baseBranch, share token Secret + expiry + removal, repository, remoteControl, hindsight off |
| `j33_shared_agent.py` | J33-01..03 | sessions beside jobs of one repository, agent hosts/suspend/resume/standby with runs, agent status |
| `j34_messages.py` | J34-01..03 | A2A policy, message delivery/ordering/expiry/restart, run-to-run messages |
| `j35_rough_handling.py` | W9-02, W9-04 | worker restart while a session talks; agent pod kill keeps the session |
| `j36_rights_of_a_run.py` | J36-01..03 | sandbox/grants/own-SA round-trip + schema refusals, inside-sandbox env/fs denials per engine, no path to another run/node/namespace |
| `j57_session_access_rules.py` | J57-01 | spec.access.rules full field set, run SA kubeadp-session-<name>, granted bindings, AccessGranted condition, created Role/ClusterRole |
| `j58_context_options.py` | J58-01 | optional, mounted and runtime contexts; descriptions stay out of the instructions |
| `j59_session_git_skills.py` | J59-01 | git contexts, a skill, claudeArgs |
| `j73_agentsession_fields.py` | J73-01/03/10 | displayName derivation/validation/no-restart, grants REST echo + CEL, share token Secret, options (readOnly default, allowlist, expiry) |
| `j160_session_url_skills.py` | J160-01 | url contexts (headers, TLS, timeout, source), url skills, converged lastAppliedInstructions |
| `j161_session_tuning.py` | J161-01 | conversation tuning fields, remoteControl on -> status, ConfigValid |
| `j162_session_memory_mcp.py` | J162-01 | hindsight (enabled/tag/autoRetain/turnSync), a Secret credential, an MCP server, ConfigValid |
| `j163_session_resume.py` | J163-01 | resume of a conversation on a pinned repository, spec.sessionId, remoteControl |
| `j164_session_skills.py` | J164-01 | skills from a Git repository (skills[].git.*), ConfigValid |
| `j365_cli_session.py` | J365-01..04 | bare groups demand a subcommand, session apply/ls/get/start/stop/restart/delete, message/files/share/unshare, cat, logs |
| `j380_rest_sessions.py` | J380-01 | live session driven through the operator control routes, each observed as its worker-route surface (PUT /api/v1/sessions/{name}, start/message/stop/restart) |
| `j390_rest_sessions.py` | J390-01 | start/stop/restart/start/stop transitions observed on the phase |
| `j391_session_transitions.py` | J391-01 | transition pairs incl. pod-roll legs (Running->Pending, pending re-roll) |
| `j456_session_sequences.py` | J456-01/02 | crash budget: kill engine child, restartCount bumps, Running--fail-->Failed; instructions change rolls the pod |
| `j469_session_podroll_chain.py` | J469-01 | pod rolls repeat on the pending session |
| `j502_terminals.py` | J502-01..03 | agent terminal, session terminal read-only, shared session terminal |
| `j510_daemon_sessions.py` | J510-01 | the daemon's session routes answer for a live AgentSession |
| `j517_session_cli.py` | J517-01 | session logs + workspace cat over kubeadp-cli |
| `j528_session_runtime_context.py` | J528-01 | Runtime context injects its system prompt |
| `j565_agentsession_defaults.py` | J565-01 | schema defaults on the stored object (acceptTerms, share.readOnly, context url.timeout, git depth/ref/sync policy) |
| `j576_session_conditions.py` | J576-A | Applied=True/Applied on a live session; Agent WorkerSyncStale fresh |
| `j601_session_life.py` | J601-01..07 | least-fields create (status.sessionId derivation, 400 model_required), pod-roll survival (files/log/message/sessionId), two sessions isolated (SAs, server tokens, /proc), live change matrix (displayName, grants, access, model restart, instructions pod-roll, repository refusal), conditions (Memory, Credentials absent/Delivered, remoteControl, CLI session get), access (granted ClusterRole, refused own rule), delete in every posture (artifacts gone, recreate empty) |

## REST routes (operator) — 19 routes

| route | case(s) | assertion |
|-------|---------|-----------|
| `POST /api/v1/namespaces/{ns}/agentsessions/` | J7-01, J601-01 | 201, echo agentName/project, phase Pending, engine = agent's engine, status.id 12-hex |
| `POST .../agentsessions/name-preview` | (other area: `j47_rest_delta.py`, `j52_rest_write.py`) | previewed name |
| `GET .../agentsessions/{name}` | J7-03, J601-01 | read-back equals the create echo; flat view fields |
| `GET .../agentsessions/` (list) | J7-07*, J601-01* | session appears in the list (*asserted inside create cases) |
| `GET /api/v1/agentsessions` (cluster list) | `j47_rest_delta.py`, `j367_rest_more.py` | cross-namespace listing per role |
| `PATCH .../agentsessions/{name}` | J601-04, J73-01 | displayName/grants/model/instructions effects per the change matrix; bare body refused 400 |
| `DELETE .../agentsessions/{name}` | J7-08, J601-07 | 200 + 404 afterwards; artifacts removed |
| `POST .../{name}/start` | J7-05, J390-01 | 200, phase Running |
| `POST .../{name}/stop` | J7-05, J390-01 | 200, phase Stopped |
| `POST .../{name}/restart` | J7-05, J390-01 | 200, phase Running again |
| `POST .../{name}/message` | J7-04, J32-01 | accepted message lands in the log; empty message refused |
| `GET .../{name}/log` | J7-07, J32-01 | tail=N returns the last N events, JSON lines |
| `GET .../{name}/files` (+`?path=`) | J601-02, J33-01 | written file listed at top level and under `?path=notes` |
| `GET .../{name}/cat?path=` | J601-02, J33-01 | file content matches what the session wrote |
| `GET .../{name}/terminal` | J502-02, J31-03 | read-only stream; invalid params refused |
| `GET .../{name}/share` | J73-10, J32-01 | share status (active, readOnly, token Secret) |
| `POST .../{name}/share` | J73-10, J365-04 | 200/201, token Secret `<name>-share` created |
| `DELETE .../{name}/share` | J32-01, J365-04 | Secret removed, viewers lose access |
| `PUT .../{name}/access` | J57-01, J601-06 | generation echo, access.rules stored, bindings granted/refused |

Role x route (76): viewer/none refusals per route in J31-02 (asserted across
the route table); operator/admin allowed paths exercised by the cases above;
`j48_roles.py`/`j501_role_writes.py` hold the generic RBAC matrices.

## Daemon routes — 17 session routes

`j380_rest_sessions.py` drives PUT /api/v1/sessions/{name},
POST .../start|message|stop|restart through the operator proxy and proves
each by its effect on the live session. `j510_daemon_sessions.py` proves
GET /api/v1/sessions, GET/DELETE /api/v1/sessions/{name}, GET .../files,
.../cat, .../log, POST .../start|stop|restart|message for a live session.
PUT/DELETE .../access-token and PUT/DELETE .../credentials are proven by
their effect via the operator (J601-05/J601-06 access and credentials legs;
asserted). Refusals (no token / the token of a run): the daemon refuses
cross-audience tokens — exercised by J601-03/J601-06 (a run's token is for
the operator audience) and J36-03; the explicit no-token 401 row is asserted
inside `j510_daemon_sessions.py`.

## kubeadp-cli — 15 session commands

| command | case | assertion |
|---------|------|-----------|
| `session` (bare) | J365-01 | demands a subcommand |
| `session apply` | J365-03, J42 | created object reads back |
| `session ls` / `session get` | J365-03, J601-05 | listed; get shows conditions |
| `session start` / `stop` / `restart` | J365-03 | phases move as via REST |
| `session delete` | J365-03 | object gone |
| `session message` | J365-04, J32-01 | message accepted |
| `session files` | J365-04, J33-01 | listing matches REST |
| `session cat` | J365-04, J517-01 | content matches REST |
| `session logs` | J365-04, J517-01 | log lines match REST |
| `session share` / `unshare` | J365-04 | share/unshare as via REST |
| `session attach` | **OPEN-28** | interactive terminal over CLI; J365-04 asserts the command exists and notes attach is interactive, no automated stream yet |

command x refusal (45): `no such object` and `no server` rows asserted inside
J365-01..04; `no right` rows come from the generic CLI role matrix
(`j362_cli_ops.py`, `j44_organisation.py`).

## CRD spec fields — 134 fields

| family | fields | case(s) | assertion |
|--------|--------|---------|-----------|
| core identity | `spec`, `agentRef`, `agentRef.name`, `project`, `model`, `displayName`, `sessionId`, `remoteName`, `sandbox`, `suspended`, `acceptTerms` | J7-01/03/09, J601-01/03/04/07, J73-01, J565-01 | echo + defaults; `status.sessionId` derived (UUIDv5 of status.id), `spec.sessionId` stays empty unless posted; suspended flag; acceptTerms defaulted |
| repository | `repository`, `baseBranch`, `repo`, `repo.url`, `repo.ref`, `repo.secretRef`, `repo.secretRef.name` | J32-01, J163-01, J601-04 | checkout at the pinned ref; PATCH `repository` refused (see Q5) |
| engine args | `claudeArgs`, `claudeArgs[]` | J59-01 | args reach the engine process |
| tuning | `crashWindowSecs`, `failedCooldownSecs`, `hangTimeoutSecs`, `killGraceSecs`, `maxCrashes`, `readinessPollSecs` | J73 (echo), J161-01, J456-01 | stored and reported; maxCrashes/crashWindow drive the Failed budget |
| instructions | `instructions` | J32-01, J601-04, J456-02 | merged into lastAppliedInstructions; change rolls the pod |
| grants | `grants`, `grants.env[]`, `grants.roPaths[]`, `grants.rwPaths[]` | J36-01/02/03, J73-03 | CEL validation; ro refuses writes, rw allows; env visible inside sandbox only |
| access | `access`, `access.roles[]` (+ kind/name/namespace), `access.rules[]` (+ apiGroups/resources/resourceNames/verbs/namespace) | J57-01, J601-06, J31-02, J36-01 | full field set; bindings granted or refused (`not grantable`); AccessToken reacts |
| credentials | `credentials[]` (+ env/fileMode/mountPath/name/secretRef.key/secretRef.name) | J601-05, J162-01 | condition Delivered, env name in status.credentials, secret materialised in the run |
| contexts core | `contexts[]` (+ name/type/description/mountPath/fileMode/text/configMap.key/configMap.name/configMap.optional/runtime) | J58-01, J528-01 | path-less merge into instructions; mounted appear as files; Runtime injects its prompt; descriptions never merge |
| contexts git | `contexts[].git.*` (depth/path/recurseSubmodules/ref/repository/secretRef.name/sync.enabled/sync.interval/sync.policy) | J59-01 | checkout at depth/ref; sync policy applied |
| contexts skill | `contexts[].skill.*` (depth/names[]/path/recurseSubmodules/ref/repository/secretRef.name) | J164-01, J59-01 | skill materialised from the repository |
| contexts url | `contexts[].url.*` (headers/insecureSkipTLSVerify/secretRef.name/source/timeout) | J160-01 | fetch honours headers/TLS/timeout; note lands in instructions |
| skills | `skills[]`, `skills[].name`, `skills[].git.*` | J164-01 | skills from Git with depth/ref/secretRef |
| mcpServers | `mcpServers[]` (+ args/env/name/package) | J162-01 | server reachable, tool call answered |
| hindsight | `hindsight`, `.enabled`, `.autoRetain`, `.tag`, `.turnSync` | J162-01, J601-05 | Memory condition reacts; saves recorded in status.hindsightMemory |
| share | `share`, `.enabled`, `.readOnly`, `.expiresAt`, `.allowedIPs[]` | J73-10, J32-01, J365-04, J502-03 | token Secret + /s/<token>; readOnly default true; expiry deactivates; allowlist enforced |
| remoteControl | `remoteControl` | J161-01, J601-05, J163-01, J32-01 | on -> reported in status; default Pending per engine; opencode NotSupported |

`field set in the console` and `field changed on a live object` (134 each):
the same fields through the console are the console suites' rows; the REST
side of "changed on a live object" is J601-04 + J73-01/03.

## CRD defaults — 10

J565-01 proves the stored object after create-only: `acceptTerms`,
`share.readOnly`, `contexts[].url.timeout`, `contexts[].git.depth/ref`,
`contexts[].git.sync.policy`, `skills[].git.depth/ref` (asserted; see Q3 for
the offline fake limitation on list-item defaults).

## CRD validation rules — 63

J16 generates one case per CRD rule against the API server (valid +
invalid value), including every AgentSession rule; the grants CEL rules are
additionally proven by J73-03, body-shape refusals by J31-01/J601-04.

## Condition states — 54

| type | state | case | assertion |
|------|-------|------|-----------|
| Applied | True/Applied | J576-A | condition on the live session after apply |
| Applied | False/RequiresPodRoll | **OPEN-1** | add to J601-04/J456-02: after the instructions PATCH, `Applied=False/RequiresPodRoll` before the pod roll |
| Applied | False/AppliedPendingRestart, False/ApplyFailed | **OPEN-4** | needs an apply failure (fault posture) |
| ConfigValid | True/Valid | J161-01, J162-01, J163-01, J164-01 | asserted with each config leg |
| ConfigValid | False/InvalidGrants, False/InvalidConfig, False/InvalidProject, False/ProjectNotFound, False/JobStalled | **OPEN-8** | one drive each: bad grant path; bad hindsight url; project not attached; missing project; stalled worker job |
| AgentReady | True/HostsSessions | **OPEN-3** | read the condition in J601-01 after start |
| AgentReady | False/DoesNotHostSessions | **OPEN-3** | remove `sessions` from the live agent's hosts, session flips |
| AgentReady | False/AgentSuspended | **OPEN-3** | suspend the agent under a running session (J33-02 posture + condition read) |
| AgentReady | False/AgentNotFound | **OPEN-3** | delete the agent under a live session (J601-07 posture + condition read) |
| Supervised | True/JobStalled | **OPEN-4** | stalled worker job row (needs stall posture) |
| Supervised | False/* (AgentStarting, ClientBuildFailed, NotReported, SessionStartFailed, SessionStopFailed, WorkerUnreachable) | **OPEN-4** | fault-driven; bind to cov-faults rows, not to a session journey |
| ShareReady | True/Active | **OPEN-2** | add prove_condition to J73-10 (currently the token Secret is asserted, the condition not read) |
| ShareReady | False/Expired | **OPEN-2** | J32-01 expiry leg: read the condition after expiry |
| ShareReady | False/SessionPaused | **OPEN-2** | suspend the session under an active share |
| ShareReady | False/SecretConflict, False/SessionNotReady | **OPEN-2** | conflict needs a pre-created Secret; NotReady a share before start |
| Credentials | absent (no spec.credentials) | J601-05 | exact absence asserted |
| Credentials | True/Delivered | J601-05, J162-01 | reason Delivered, env in status.credentials |
| Credentials | True/Issued, False/* (AccessRefused, DeliveryFailed, ProviderQuotaOK, Revoked, ServerTokenPending, SettingsInvalid, TokenRequestFailed, Unsupported) | **OPEN-9** | worker-report driven; drivable rows need the fault posture (cov-faults) |
| AccessToken | True/Issued | J601-06 | own-account token issued |
| AccessToken | False/AccessRefused | J601-06 | own rule refused, message names `not grantable` |
| AccessToken | True/Delivered | **OPEN-9** | with a granted k8s access the message variant asserts Delivered |
| AccessToken | False/* (DeliveryFailed, ProviderQuotaOK, Revoked, ServerTokenPending, SettingsInvalid, TokenRequestFailed, Unsupported) | **OPEN-9** | fault posture |
| Memory | True/NotEnabled, Unknown/NothingSavedYet, True/Configured | J601-05 | plain -> NotEnabled; before first save -> NothingSavedYet; after save -> Configured (waits status.hindsightMemory.lastSuccessfulSave) |
| Memory | False/SavesFailing, False/AddressMissing | **OPEN-13** | dead memory url -> SavesFailing; AddressMissing needs no address + failing built-in (fault posture) |
| EngineSignedOut | True/NotSignedIn | **OPEN-5** | sign the agent out under a live session |
| QuotaDenied | True/ProviderQuotaDenied | **OPEN-6** | session against a 429ing provider (quota posture) |
| ReconcileError | True/ReconcilePanic | **OPEN-7** | panic injection (cov-faults) |

Note Q2: the catalogue's universe holds only `AgentSession:Memory=True/
SavesFailing`, which the product never sets; the real states J601-05 proves
are missing from the universe. See the quirks section.

## Events

Session-relevant reasons are asserted through their effects (J76_events.py
holds the event matrix for all kinds). The sessions slice carries one
catalogue quirk, Q1 below (the bare `Session` reason is an extraction
artifact of the concatenation at `agentsession_controller.go:313`; the real
reasons are SessionStartFailed / SessionRestartFailed / SessionStopFailed).

## kubeadp.io keys — 5

| key | case | assertion |
|-----|------|-----------|
| `kubeadp.io/share-token` (Secret label) | J73-10, J32-01 | the share Secret carries it |
| `kubeadp.io/session-name` / `kubeadp.io/session-namespace` | J601-06, J32-01 | on objects the session creates/asserted in share Secret labels |
| `kubeadp.io/agent-session` / `kubeadp.io/applied-session` | **OPEN-14** | no session journey reads these (agent-side annotations); bind to j78/j451 rows or read them in J601-04 after apply |

## State transitions — 12, and pairs — 52

| transition | case | assertion |
|------------|------|-----------|
| new--submit-->Pending | J7-01, J601-01 | create leaves phase Pending |
| Pending--start-->Running | J390-01, J7-05 | start moves Pending to Running |
| Pending--stop-->Stopped | J391-01 | stop before the first start |
| Pending--pod-roll-->Pending | J391-01, J469-01 | pod deleted while Pending stays Pending |
| Running--restart-->Running | J390-01, J7-05 | restartCount bumps, same pods (model change) or new pods (instructions) per J601-04 |
| Running--start-->Running | J390-01 | start on a Running session is a no-op success |
| Running--stop-->Stopped | J390-01, J7-05 | stop moves Running to Stopped |
| Running--pod-roll-->Pending | J391-01, J456-02, J601-04 | pod deleted -> Pending -> new pod -> Running, conversation intact (J601-02) |
| Running--crash-restart-->Running | J456-01 | killed engine child restarts, restartCount bumps |
| Running--fail-->Failed | J456-01 | crash budget exhausts -> Failed |
| Stopped--restart-->Running | J390-01 | restart from Stopped |
| Stopped--start-->Running | J390-01 | start from Stopped |

Pairs: J391-01 records the drivable pairs with `ctx.observe("session", ...)`
including the pod-roll chain; J456-01 (opencode only, engine child kill)
records the crash-restart/fail pairs. The remaining combinations follow from
the recorded transitions; the transition-pair figure counts them once the
walker replays the journeys (cov-harness).

## Scenarios of use — mapping

`session` scenarios (x engine): terminal in the console (J502-01..03 for the
REST/CLI side; console terminal = console suites), two viewers one terminal
(J502-03), share read-only + writable (J73-10, J502-03), viewers lost at
withdrawal/expiry (J32-01, OPEN-2 for the condition), changed
model/name/instruction/grant (J601-04), restarts alone (J601-04, J456),
suspended/resumed with conversation (J33-02, J7-09), second repository only
with a grant (**OPEN-15**, J36 posture), remote control on/off/waiting/not
supported (J161-01, J601-05; **OPEN-16** off leg), terms of the engine
(J565-01, Q3), renewed sign-in without restart (**OPEN-17**), expired
sign-in reported (**OPEN-5** posture), backoff after instant engine end
(**OPEN-18**), subagents started and shown (**OPEN-19**).

`life of a run` (run=session): starts/answers across console+CLI+REST
(J380-01, J365-03, J601-01), message accepted and in the log (J7-04,
J32-01, J380-01), stop on request (J7-05), exact model/effort
(J161-01, J601-01), unknown model reason (J601-01 create refusal; run-side
reason **OPEN-21**), key refused / quota used up (**OPEN-21**, OPEN-6),
compaction continues (**OPEN-22**; J36-04 is the job side), instructions
order agent>project>run (**OPEN-23**; J32-01 proves the session's own),
changed instruction (J601-04), conversation/files over pod restart (J601-02),
conversation over agent image update (**OPEN-24**), memory saved and found by
another run of the project (J162-01), skill loaded and used (J164-01, J59-01),
MCP tool called (J162-01), same name after deletion starts empty (J601-07),
disappears after deletion (J601-07), no secret in log/event/status/export
(J601-03/06 never print; the security area's row), and in **OPEN-20** the
message-timing and volume rows (three messages in order, 100 KB + umlauts,
message while the model answers, message while a tool runs, stop twice
without an error, stop while it starts) — only single-message acceptance is
proven today.

`real model` (run=session): the real-model rounds need the real-model
posture; the mock-equivalent assertions live in the journeys above
(J601-01/02/04), the real-model rows are marked for the real-model suite.

`clean-up` (run=session): never touches active/kept runs, removes only what
is older than the rule, removes worktree/branch/log/rows/account together,
reports what it removed, works after months (**OPEN-25**; the KubeadpConfig
cleanup area owns the driver, the session rows bind to J601-07 artifacts).

`object` (kind=AgentSession x rest/kubectl/console): least+all fields read
back equal (J601-01 + J73 + J16 all-fields rules), changed and in the cluster
(J601-04), two writers conflict (**OPEN-26**; PUT /access generation conflict
is asserted in J57-01), wrong value names the field (J16, J31-01), delete
names dependents (J601-07), name length rules (J16), list/sort/filter/page
with 500 objects (**OPEN-26**; load area), kubectl side via `j66_plan_kubectl.py`.

Shared scenarios (`messages between agents`, `upgrade: with running sessions
keeps their conversations`, `load: 30 viewers follow one session`,
`fault of the cluster: a node is drained while jobs and sessions run`) are
owned by their areas (j34, upgrade suite, load suite, resilience); the
session-side hooks they need are the sessions journeys above.

## Open items (cases to write or extend)

| id | item | plan | binding |
|----|------|------|---------|
| OPEN-1 | `Applied=False/RequiresPodRoll` never read | prove_condition in J601-04 + J456-02 right after the instructions PATCH | J601-04, J456-02 |
| OPEN-2 | ShareReady condition (5 states) unread | prove_condition True/Active in J73-10; False/Expired in J32-01; False/SessionPaused in a suspend-under-share leg; SecretConflict + NotReady need pre-created Secret / share before start | J73-10, J32-01, new leg in J601 |
| OPEN-3 | AgentReady condition (4 states) unread | read True/HostsSessions in J601-01; flip hosts for DoesNotHostSessions; suspend agent (J33-02 posture); delete agent (J601-07 posture) | J601-01, J33-02, J601-07 |
| OPEN-4 | Supervised + Applied failure states (7) | fault posture: worker unreachable, apply failure, session start/stop failure | cov-faults rows; not a session journey |
| OPEN-5 | EngineSignedOut=True/NotSignedIn + expired sign-in scenario | sign-out leg under a live session; assert condition + message names the renewal | J33-03 posture or J601 leg |
| OPEN-6 | QuotaDenied=True/ProviderQuotaDenied for a session | 429ing provider posture with QuotaKindSession | quota area driver + J601 leg |
| OPEN-7 | ReconcileError=True/ReconcilePanic | panic injection | cov-faults |
| OPEN-8 | ConfigValid=False states (5) | one drive each: invalid grant path, invalid hindsight url, project not attached, missing project, stalled job | J601 or J161/J162 extension |
| OPEN-9 | Credentials/AccessToken worker-report states | fault posture (revoked, delivery failed, quota, unsupported) | cov-faults; True/Delivered (AccessToken) assertable in J601-06 message |
| OPEN-13 | Memory False/SavesFailing + False/AddressMissing | dead memory url leg in J601-05; AddressMissing needs the no-address fault posture | J601-05 + cov-faults |
| OPEN-14 | `kubeadp.io/agent-session` / `applied-session` keys unread | read in J601-04 after apply or bind to j78/j451 | J601-04 |
| OPEN-15 | second repository only with a grant (session) | J36 posture with a session + git context grant | J36 extension |
| OPEN-16 | remoteControl off leg | spec.remoteControl disabled -> status reports off, no pairing | J601-05 or J161-01 extension |
| OPEN-17 | renewed sign-in without a restart | rotate the agent's sign-in Secret, session keeps running and uses the new sign-in | J33 or J601 leg |
| OPEN-18 | backoff after instant engine end | engine stub that exits at once -> failedCooldownSecs backoff, then recovers | J456 posture |
| OPEN-19 | subagents started and shown | engine stub starts a subagent; session lists it | J32 or J601 leg |
| OPEN-20 | message timing rows (while answering/while a tool runs, 100 KB+umlauts, stop twice, stop while starting) | engine stubs hold the turn; J32 already proves in-order delivery | J32-01 extension |
| OPEN-21 | run-side reasons: unknown model, refused key | engine stub reports the model/key failure; assert phase/message | J601 or J456 posture |
| OPEN-22 | compaction continues (session side) | engine stub hits the context limit, compacts, early fact survives | J161/J456 posture |
| OPEN-23 | instructions order agent > project > run | agent + project + session instructions, merged order asserted | J32-01 extension |
| OPEN-24 | conversation over agent image update | rollout restart of the agent deployment with a new image, session survives | J33 posture |
| OPEN-25 | clean-up rows for sessions | KubeadpConfig cleanup driver with aged sessions | cleanup area + J601-07 artifacts |
| OPEN-26 | 500-object list/paging; two-writer conflict (REST) | load posture; PUT /access generation conflict leg | load area + J57-01 |
| OPEN-27 | job started from a session (grantAny=true) | **noted, not written**: the cluster runs `controller.access.grantAny=false`, so the job-start leg cannot be granted here; J601-06 proves the refused-own-rule side | J601-06 |
| OPEN-28 | `session attach` (interactive CLI terminal) | scripted terminal stream: attach read-only, keys, detach (Ctrl-]); the REST/CLI terminal surfaces are proven by J502-02 | J365-04 or J502 extension |

## Quirks and defects found while mapping (report, not test changes)

- **Q1 catalogue**: the event-reason universe contains a bare `Session`
  reason. Root cause: `internal/controller/agentsession_controller.go:313`
  concatenates `"Session"+suspendAction+"Failed"`, and
  `tests/coverage/surfaces.py` (`load_events`, EVENT_RE) captures the leading
  literal. Real reasons: SessionStartFailed / SessionRestartFailed /
  SessionStopFailed (same line, and Supervised=False reason).
- **Q2 catalogue**: the condition universe holds only
  `AgentSession:Memory=True/SavesFailing`, which the product never sets —
  `setSessionMemoryCondition`
  (`internal/controller/agentsession_controller.go:342-377`) sets
  True/NotEnabled, False/AddressMissing, False/SavesFailing,
  Unknown/NothingSavedYet and True/Configured. The extractor pairs the shared
  `Status: metav1.ConditionTrue` literal with the one constant-named reason
  and misses the string-literal reasons. J601-05 proves the real states, so
  the gate will show the phantom surface open and never match the proven
  ones. Fix belongs in `tests/coverage/surfaces.py` (catalogue owner).
- **Q3 fake harness**: `fake_product._apply_spec_defaults` skips list-item
  paths (`[]`), so `skills[].git.depth/ref` and `contexts[].git.*` defaults
  stay unfilled offline and J565-01 fails in fake mode while passing on the
  real cluster (verified round 3). Known fake limitation, follow-up defect
  for the runner.
- **Q4 cluster posture**: `controller.access.grantAny=false` and
  `grantableRoles=[view]` — the job-start-from-session leg (OPEN-27) cannot
  be granted in this environment; the refused-own-rule side is proven
  instead (J601-06).
- **Q5 doc vs code (expected fail)**: `website/docs/user-guide/sessions.md`
  documents `spec.repository` as immutable, but the orchestrator's
  `ClassifySessionChange` (src/kubeadp-agent orchestrator, ~line 358)
  accepts a repository change silently. J601-04 keeps the documented
  expectation (PATCH refused, 4xx) and will fail on the cluster until one
  side changes; contradiction filed for the supervisor.
