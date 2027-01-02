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
| `j601_session_life.py` | J601-01..07 | least-fields create (status.sessionId derivation, 400 model_required, AgentReady HostsSessions, session finalizer), pod-roll survival (files/log/message/sessionId), two sessions isolated (SAs, server tokens, /proc), live change matrix (displayName, grants, access, model restart, instructions pod-roll + RequiresPodRoll + applied-session annotation, repository refusal), conditions (Memory, Credentials absent/Delivered, remoteControl NotSupported/Pending/Off, ShareReady Active/SessionPaused/SecretConflict/SessionNotReady, AgentReady DoesNotHostSessions, CLI session get), access (granted ClusterRole, refused own rule), delete in every posture (artifacts gone, recreate empty, AgentReady AgentNotFound) |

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

## Field rows — AgentSession.spec (every field: valid, second, invalid, when a change takes effect)

The change channels in the code (`ClassifySessionChange`
`internal/controller/orchestrator.go:360-371`, the supervisor entry
`renderSupervisorSession` `internal/controller/orchestrator.go:248-314`,
the run payload `runPayloadHash` `internal/controller/run_creds.go:615-640`):

- **live** — the field is in the supervisor entry and a change is re-applied
  by `PUT /api/v1/sessions/{name}` on the next reconcile; `status.appliedAt`
  moves, `Applied=True/Applied`, no restart of the pod (the engine child may
  restart, e.g. model).
- **payload** — the field travels in the run-credentials payload and a change
  re-delivers it (hash over grants/skills/mcp_servers/instructions/credentials,
  `run_creds.go:615-640`); live, no restart.
- **pod-roll** — `spec.repo` and `spec.instructions` (`orchestrator.go:366-369`);
  `Applied=False/RequiresPodRoll` until the orchestrator pod has rolled
  (`agentsession_apply.go:166,410-460`), then applied live.
- **status** — stored on the object or in status only; no effect on the run.
- **rest-side** — handled by the server/controller alone, never reaches the
  daemon (share, suspended, access bindings).
- **immutable** — the CRD refuses any change (`self == oldSelf`).

"second" is the second valid value a probe flips to; an invalid value cell
names the CRD rule or handler refusal that refuses it (the rule cases are
J16-generated, one per rule). A `-` means no invalid value exists (any value
is accepted). "probe" names the case that proves the row today; `plan:` names
the probe still to write.

### core identity

| field | valid | second | invalid | change takes effect | probe |
|-------|-------|--------|---------|---------------------|-------|
| `metadata.name` | `j7-sess-<engine>` | another name per case | 8 or 12 hex chars, e.g. `a1b2c3d4` — root rule "session names must not look like an ID" (CRD `kubeadp.io_agentsessions.yaml:1481`) | create-only | J7-03 (deterministic ids), J16 |
| `agentRef.name` | the case agent | - | any change — CRD `agentRef is immutable` `self == oldSelf` (:180) | immutable | J601-01, J16 |
| `project` | the attached project | - | any change — CRD `project is immutable` `self == oldSelf` (:789); unknown project → handler 4xx | immutable | J601-01, J16 |
| `displayName` | `Terminal Check` | `Renamed in place` | - | status echo only (no daemon field) | J73-01 (derivation, validation, no restart) |
| `acceptTerms` | `true` (defaulted) | `false` → the refusal is rendered (`orchestrator.go:286-290`) and the engine must refuse the terms | - | live | J565-01 (default); plan: `probe_session_terms_refused` (false → start refused) |
| `model` | `mock-model` | `mock-model-2` | unknown model → 400 `model_required` at create (J601-01) | live, engine child restarts, pod stays | J601-01 (refusal), J601-04 (change), J161-01 (effort), plan: `probe_run_unknown_model_reason` (run-side, OPEN-21) |
| `spec.sessionId` | a resumable id | another id | non-UUID — pattern `^[0-9a-f]{8}-...-{12}$` (:859) | live (`SessionID` in the entry, :251) | J163-01, J601-03 (empty stays empty) |
| `remoteName` | derived (`SessionRemoteName`, :111) | - | name pattern (CRD) | live (`:264`) | J601-05, J161-01 (asserted) |
| `sandbox` | `true` | `false` | `grants` with `sandbox: false` — CEL "grants require sandbox=true" (:1013) | live (:256) | J36-01/03, J16 |
| `suspended` | `false` | `true` → session paused (`agentsession_controller.go:69,255-262`), terminal gated, `ShareReady=False/SessionPaused` | - | rest-side | J7-09, J33-02, J601-05 (SessionPaused under share) |

### repository

| field | valid | second | invalid | change takes effect | probe |
|-------|-------|--------|---------|---------------------|-------|
| `repository` | a project repository URL | another URL | - | documented immutable, code accepts silently (Q5) — `ClassifySessionChange` compares only `Spec.Repo` | J601-04 (keeps the doc expectation, expected fail), J32-01 (checkout) |
| `baseBranch` | `main` | `develop` | - | status only at placement (`session_place.go:81`) | J32-01 |
| `repo.url` | `https://git.local/org/repo.git` | another URL | pattern-violating value — CRD url/ssh/file pattern (:838) | pod-roll; docs promise the clone of the new address (`agentsession.md:272`) — today it is not re-cloned (`orchestrator.go:582`, defect) | J32-01, J601-04 |
| `repo.ref` | a pinned ref | another ref | - | pod-roll; docs promise the clone at the new ref — today it is not re-cloned (`orchestrator.go:582`, defect) | J163-01 |
| `repo.secretRef.name` | an existing Secret | another Secret | missing Secret → clone fails with its name | pod-roll | J32-01 (asserted) |

### instructions, engine args, tuning

| field | valid | second | invalid | change takes effect | probe |
|-------|-------|--------|---------|---------------------|-------|
| `instructions.name`/`instructions.key` | an existing ConfigMap key | different text | missing key → apply fails, `ConfigValid=False/InvalidConfig` (`agentsession_apply.go:264-271`) | pod-roll (change), live (first apply) | J32-01, J601-04, J456-02 (roll + `RequiresPodRoll` read) |
| `claudeArgs[]` | `["--flag-a"]` | `["--flag-a", "--flag-b"]` | - | live (:285) | J59-01 |
| `readinessPollSecs` | `2` | `5` | `0` — `minimum: 1` | live (:253) | J161-01, J73 (echo) |
| `hangTimeoutSecs` | `0` (disabled) | `30` | negative — `minimum: 0` | live | J161-01 |
| `killGraceSecs` | `5` | `10` | `0` — `minimum: 1` | live | J161-01, J16 |
| `maxCrashes` | `2` | `3` | negative — `minimum: 0`; `0` = unlimited | live; drives the Failed budget with `crashWindowSecs` | J456-01 (budget), J161-01 |
| `crashWindowSecs` | `60` | `120` | `0` — `minimum: 1` | live | J456-01, J161-01 |
| `failedCooldownSecs` | `10` | `30` | `0` — `minimum: 1`; backoff after instant engine end | live | J161-01, plan: `probe_session_backoff` (OPEN-18) |

### grants (live in the entry `:304-309` and re-delivered in the payload)

| field | valid | second | invalid | change takes effect | probe |
|-------|-------|--------|---------|---------------------|-------|
| `grants.roPaths[]` | `["/data"]` | `["/data", "/notes"]` | relative path, `..`, `/proc`, `/dev` — CEL `:625` | live + payload | J36-02 (ro refuses writes), J73-03 (CEL), J16 |
| `grants.rwPaths[]` | `["/work"]` | `["/work", "/out"]` | same CEL rule `:639` | live + payload | J36-02 (rw allows), J73-03, J16 |
| `grants.env[]` | `["EXTRA=1"]` | second entry | name pattern `^[A-Za-z_][A-Za-z0-9_]*\*?$` (:609) | live + payload | J36-03 (visible inside sandbox only), J16 |

### access (rest-side bindings + live `Access` flag `:300`)

| field | valid | second | invalid | change takes effect | probe |
|-------|-------|--------|---------|---------------------|-------|
| `access.roles[].kind` | `Role` | `ClusterRole` | other kind — enum `:1033-1035` | bindings by the controller; `AccessToken` reacts | J57-01, J601-06, J16 |
| `access.roles[].name` | `view` | another role | empty/too long — `minLength: 1`, `maxLength: 253` | as above | J57-01, J16 |
| `access.roles[].namespace` | the session namespace | another namespace | - | as above | J57-01 (asserted) |
| `access.rules[].apiGroups/resources/verbs` | full sub-field set | a narrower set | verb pattern `^[A-Za-z_][A-Za-z0-9_]*\*?$` (:1247) | bindings; refused own rule → `AccessToken=False/AccessRefused` | J57-01, J601-06, J31-02, J16 |
| `access.rules[].resourceNames`/`namespace` | a named resource | another | - | as above | J57-01 |

### credentials, mcpServers, skills, contexts (payload re-delivery)

| field | valid | second | invalid | change takes effect | probe |
|-------|-------|--------|---------|---------------------|-------|
| `credentials[].name` | `cred-a` | `cred-b` | - | payload re-delivery | J601-05 (Delivered, env in status.credentials), J162-01 |
| `credentials[].secretRef.name`/`.key` | existing Secret+key | another key | missing key — `required` (:1114) | payload | J601-05, J16 |
| `credentials[].env`/`mountPath`/`fileMode` | `TOKEN_CRED` / path / `0400` | the other form | env name pattern (:1114 pattern `^[A-Za-z]...`) | payload | J601-05 (env vs file) |
| `mcpServers[].name`/`package` | `echo` / a real package | second server | empty — required | payload | J162-01 (tool call answered) |
| `mcpServers[].args[]`/`env` | `["--stdio"]` / `KEY=v` | another | env name pattern | payload | J162-01 (asserted) |
| `skills[].name` | `repo-skill` | second skill | empty — required | payload | J164-01 |
| `skills[].git.repository` | an https URL | another | url pattern (:965) | payload | J164-01, J16 |
| `skills[].git.ref`/`depth`/`secretRef.name` | ref / 1 / Secret | other | depth `minimum: 0`; missing secret → materialise fails | payload; depth/ref defaults (J565-01, Q3 offline) | J164-01, J565-01 |
| `contexts[].type` | `Text` | `ConfigMap`, `Git`, `Runtime`, `Secret`, `URL` | other string — enum `:428` | payload (sessionContexts → applied record) | J58-01, J160-01, J59-01, J528-01, J16 |
| `contexts[].name`/`description` | `ctx-a` / text | another | - | payload; description never merges | J58-01 (asserted) |
| `contexts[].text` | body text | changed text | `Text` without text — rule `:495` | payload | J58-01, J16 |
| `contexts[].configMap.name`/`key`/`optional` | existing CM+key / `false` | another | `ConfigMap` without configMap — rule `:497` | payload | J58-01, J16 |
| `contexts[].mountPath`/`fileMode` | `notes/x.md` / `0644` | absolute path | `Git` without mountPath — rule `:505` | payload | J58-01 (mounted as files), J16 |
| `contexts[].runtime` | a Runtime item | - | - | payload; injects its system prompt | J528-01 |
| `contexts[].git.repository`/`path`/`ref`/`depth`/`recurseSubmodules` | repo / `sub` / ref / 1 / `false` | other | repo url pattern (:400) | payload | J59-01 |
| `contexts[].git.secretRef.name` | a Secret | another | missing secret → checkout fails | payload | J59-01 (asserted) |
| `contexts[].git.sync.enabled`/`interval`/`policy` | `true` / `30s` / policy | the other policy | interval pattern (:307, min 30s) | payload | J59-01 (sync applied) |
| `contexts[].skill.*` | names/path/depth/ref | another | - | payload | J164-01, J59-01 |
| `contexts[].url.source` | `https://...` | another | non-http(s) — pattern `^https?://` (:477) | payload | J160-01, J16 |
| `contexts[].url.headers`/`secretRef.name` | one header / Secret | another | - | payload | J160-01 (headers honoured) |
| `contexts[].url.insecureSkipTLSVerify`/`timeout` | `true` / `5` | the other | timeout `< 1` — `minimum: 1` (:485) | payload; timeout default (J565-01) | J160-01 (TLS, timeout), J565-01 |

### hindsight, remoteControl (live env/flag)

| field | valid | second | invalid | change takes effect | probe |
|-------|-------|--------|---------|---------------------|-------|
| `hindsight.enabled` | `true` | `false` → `Memory=True/NotEnabled` | - | live (`hindsight.env()` :310-312) | J162-01, J601-05 (NotEnabled) |
| `hindsight.tag`/`autoRetain`/`turnSync` | a tag / `true` / `true` | other | - | live | J162-01 (asserted) |
| `remoteControl` | `true` | `false` → status reports `Off`, no pairing (`entry.rs:476-507`) | - | live (:258-284, feature-gated; older daemons get it in the args) | J161-01 (on), J601-05 (NotSupported on opencode, Pending→Off on the others) |

## Share-link rows (spec.share — rest-side, `agentsession_share_handler.go:116-134`)

| field | valid | second | invalid | change takes effect | probe |
|-------|-------|--------|---------|---------------------|-------|
| `share.enabled` | `true` → Secret `<name>-share`, `/s/<token>`, `ShareReady=True/Active` | `false` / `DELETE .../share` → Secret removed, viewers lost at once | agent hosts only jobs — forbidden pair `hosts=jobs`+`session-share=on` (`dimensions.py` FORBIDDEN_PAIRS) | rest-side, at once | J73-10, J601-05 (Active, SessionPaused, SecretConflict, SessionNotReady), J32-01 (withdraw), J365-04 |
| `share.readOnly` | unset → `true` (default) | `false` → viewers may write | - | rest-side at share time | J565-01 (default), J73-10, J502-03 (writable viewer) |
| `share.expiresAt` | a future time | a past time → `ShareReady=False/Expired`, viewers lost | - | rest-side at once | J73-10 (future), J32-01 (expiry + condition) |
| `share.allowedIPs[]` | `["10.0.0.1"]` | a second IP | a request from an unlisted IP is refused | rest-side at once | J73-10 (allowlist enforced) |

## Rows file (`model/rows/sessions.py`)

The walker rows live in `tests/system/model/rows/sessions.py` — one row per
field (or field group), a probe that reads the effect in the product, never
the field just written, and drivers for message/start/stop over REST and the
CLI. Contract: `tests/system/model/contract.py`; the catalogue bound is the
134 `AgentSession.spec...` points. File order matters and is documented in
the file: the share sub-field rows need the share on (`share.enabled` flips
to `good=(False, True)` and leads the share rows), `sandbox` precedes the
grants rows (a grant change with `sandbox=false` is refused, CEL
`grants require sandbox=true`), and `suspended` is last (it leaves the
world paused).

Rows carried so far (batch 1 + 2), by probe:

- `rest_flat_view` — `displayName` (REST flat view, `agentsession_handler.go:669-678`).
- `engine_child_restarted` — `model` (engine pid moves, `restartCount` stays quiet — it counts crashes only; the mock invocation log carries the new model).
- `remote_control_state` — `remoteControl` (engine-aware: opencode `NotSupported`, others `Pending/On` ↔ `Off`).
- `session_pause_state` — `suspended` (paused/`Stopped` ↔ `Running`, and no process left with the session workdir as its cwd).
- `status_base_branch` — `baseBranch` (resolved into `status.baseBranch`).
- `memory_condition` — `hindsight.enabled` (`NotEnabled` ↔ `NothingSavedYet/Configured`).
- `settings_effective` — `mcpServers`, `contexts` (names in `status.effective`).
- `share_secret_lifecycle` — `share.enabled` (owned Secret `<name>-share` appears / is removed).
- `config_reapplied` — the six tuning fields, `sessionId`, `remoteName`, `sandbox` (the daemon's `config_hash` over the session API moves; `Applied=True/Applied`).
- `refused_stays` — `agentRef`, `agentRef.name`, `project` (the probe performs the PATCH itself and reads the refusal text plus the unchanged `metadata.generation`).
- `pod_rolled` — `instructions` (`effect=RESTART`; the agent pod uid changes, the pod set does not grow).
- `share_answer` — `share.readOnly`, `share.allowedIPs` (the share route answers the applied values, `agentsession_share_handler.go:25-60`).
- `share_expiry` — `share.expiresAt` (a past time turns `ShareReady=False/Expired`, checked before `Active`, `share.go:180-183`).
- `grants_effective` — `grants.env`, `grants.roPaths`, `grants.rwPaths` (`status.effective.grants` with `grantsOrigin=session`).
- `engine_args_seen` — `claudeArgs` (claude-code: the flags reach the engine argv; other engines: the `config_hash` moved).

- `repo_effect` — `repo`, `repo.url`, `repo.ref`, `repo.secretRef`,
  `repo.secretRef.name` (batch 3; the session-clone init container of the
  agent pod carries `REPO_URL`/`REPO_REF` and the credential-helper envs; a
  change rolls the pod, and every leg expects the clone of the CURRENT
  address — the docs promise it, `agentsession.md:272`). The second-value
  legs of `repo`, `repo.url` and `repo.ref` are deliberate expected fails
  today: the clone script exits when a `.git` already exists
  (`orchestrator.go:582`), so the workdir keeps the old clone — product
  defect.
- `context_mount` — `contexts[].type`, `.configMap`, `.configMap.name`,
  `.configMap.key`, `.mountPath`, `.text` (batch 3; the daemon writes a
  mounted context into the session workdir without a commit,
  `orchestrate/session.rs` `write_without_commit` — the file carries the
  text or the ConfigMap key's data, a Git context its README).
- `context_optional` — `contexts[].configMap.optional` (required mounts,
  an optional context naming a missing ConfigMap is skipped and the session
  stays healthy).
- `context_file_mode` — `contexts[].fileMode` (the stat mode of the
  mounted file; the CRD doc promises executable scripts, `0755`).
- `context_delivered` — `contexts[].name`, `.description` (the name shows
  in `status.effective.contexts`, the mounted content stays; a description
  change documents, it does not alter the delivery).
- `context_git` — `contexts[].git`, `.git.repository`, `.git.ref` (the
  clone lands at `mountPath`; the ref selects the branch — gitea's
  `repo-e` release README differs).
- `context_git_sync` — `contexts[].git.sync.enabled` on its own repo
  (`repo-s`, interval `45s`): True means a commit pushed after the session
  runs arrives at the mount; False means the pushed commit does not arrive
  (the doc promises at most the once-a-day idle refresh,
  `agentsession.md:161`). The False leg is a deliberate expected fail
  today: the sidecar reads its config at start only (`reposync.rs:365-368`)
  and keeps the enabled period of the first apply — product defect.
- `context_git_shallow` — `contexts[].git.depth` (depth 1 leaves
  `.git/shallow`, depth 0 does not).
- `mcp_effect` — `mcpServers[].name`, `.package`, `.args`, `.args[]`,
  `.env` (batch 3; the names show in `status.effective.mcpServers`; the
  engine's own entry — opencode `mcp` in `OPENCODE_CONFIG_CONTENT`,
  claude-code `--mcp-config` file — carries the package bin path, the args
  and the env names).
- `creds_effect` — `credentials`, `credentials[].name`, `.secretRef`,
  `.secretRef.name`, `.secretRef.key` (batch 3; the status entry carries
  name/origin `session`/secretName/key/state `Delivered`, condition
  `Credentials=True/Delivered`, `run_creds.go`).
- `creds_env_effect` — `credentials[].env` (the env file
  `creds/env/<ENV>` exists in the daemon's per-session credential
  directory; the value is never read).
- `creds_file_effect` — `credentials[].mountPath`, `.fileMode` (the file
  `creds/files/<name>` with the requested mode; the bind target is the
  mountPath).
- `access_effect` — `access`, `access.roles`, `access.roles[]`,
  `access.roles[].kind`, `access.roles[].name` (batch 3; the binding of the
  grantable `ClusterRole/view` is `granted`, a non-grantable role `refused`
  with the availability reason).
- `access_rule_effect` — `access.rules`, `access.rules[]`,
  `access.rules[].verbs`/`verbs[]`/`resources`/`resources[]`/`namespace`/
  `apiGroups`/`apiGroups[]`/`resourceNames`/`resourceNames[]` (batch 3; an
  own rule is refused in this posture and the reason names the rule content
  — verbs, resources and, when set, the namespace,
  `refusedOwnRuleReason` `access.go:320-333`).

Fixtures (the walker calls the helper before the row; the registry
`FIXTURES` in the rows file maps a point prefix to it):

- `_fix_repo` — deploys the gitea fixture (`runner/gitea.py`), creates the
  credential Secrets `cov-git-cred-a/b`, rewrites the repo URLs in
  `row.good` with the in-cluster address.
- `_fix_git_context` — same base for Git contexts.
- `_fix_context_configmaps` — the ConfigMaps `cov-ctx-cm-a/b`.
- `_fix_mcp_packages` — places a fake npm package (package.json with a bin
  entry, a bin script) into the plugin volume per package name, where the
  daemon resolves MCP servers from.
- `_fix_credentials` — the Secrets `cov-cred-secret-a` (keys `token`,
  `token2`) and `cov-cred-secret-b`.

Whole-list rule: every point whose path contains `[]` (a list item or a
leaf under one) carries whole-list payloads in `good`, and the walker
applies the parent field. Scalar leaves under a struct (`repo.url`) carry
the leaf value.

Deferred rows, with the reason:

- `repo` clone-content legs beyond the first value — no longer deferred:
  the docs DO promise the clone of the new address
  (`agentsession.md:272` "a clone of this address at
  /workspace/sessions/<name>"), so the rows keep the documentation
  expectation and the no-re-clone behavior (`orchestrator.go:582`
  `[ -e "$SESSION_DIR/.git" ] && exit 0`) is reported as a product defect
  (deliberate expected fails on `repo`, `repo.url`, `repo.ref`).
- `credentials` refresh-when-the-Secret-changes (doc:
  `skills-mcp-credentials.md` "refreshes it when the Secret changes without
  restarting the pod") — provable only via the file mtime or by reading the
  secret value; deferred with a reason (the delivery facts are the rows).
- `credentials[].fileMode` with group/other bits — DEFECT CANDIDATE: both
  the operator (`effectiveCredFileMode`, `run_creds.go:197-205`) and the
  daemon (`owner_only_mode`, `run_creds.rs:370-377`) mask the requested
  mode with `& 0o700`, so `0644` silently materializes as `0600`; the row
  proves the owner-bit values (0600/0400), the clamp is reported.
- `contexts[].git.secretRef` / `.git.secretRef.name` — a session Git
  context may only use credentials of its Agent on the same host
  (`agentUsesGitSecret`, `job_contexts.go:268-276`); the row needs an
  agent-level Git context fixture (scenario territory).
- `contexts[].git.path` / `.git.recurseSubmodules` — no subdirectory /
  submodule fixture in the gitea seeding.
- `contexts[].git.sync.interval` / `.sync.policy` — the interval is
  measured inside the `context_git_sync` True leg (45s, min 30s
  `repo_sync.go:43`); the policy field is deprecated semantics (`GitSync`
  doc: policy like HotReload via the repo-sync sidecar) and the repo-sync
  sidecar belongs to the Agent area.
- `contexts[].url.*` (6 points) — the URL fetch happens at execution with
  an HTTP fixture the daemon pod can reach; separate batch.
- `contexts[].skill.*` (10 points) — needs a SKILL.md repository fixture
  and the engine skill materialization; separate batch.
- `contexts[].runtime` — the Runtime context injects a system prompt; the
  prompt is not observable per-value in-pod.
- `access.roles[].namespace` — the test cluster posture has no grantable
  Role (only the `ClusterRole/view`); a namespace-qualified binding needs a
  Role fixture plus a changed operator posture.
- `access.rules[].apiGroups`/`resourceNames` value-distinction — the
  refusal reason does not name apiGroups or resourceNames; the rows prove
  the refused state and the stable reason text (posture-bound
  invisibility, documented).
- `hindsight.tag` / `autoRetain` / `turnSync` — need a memory service in the
  walker world; J601-05 proves the path on the cluster with an in-pod mock.
- `acceptTerms=false` — the refusal renders at start and would gate the
  world's health (journey posture, J601-01 proves the defaulted create).
- `sessionId` value-level continuation (resume of a real prior conversation)
  — needs a real prior id; J163-01 and J601-03 own it.
- `repository` — Q5: the doc says immutable, the code accepts silently; a
  row would fail forever, so it stays a journey expectation (J601-04).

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
| Applied | False/RequiresPodRoll | J601-04, J456-02 | after the instructions PATCH (against the spec recorded at apply, `agentsession_apply.go:410-420`), before the pod roll |
| Applied | False/AppliedPendingRestart, False/ApplyFailed | **OPEN-4** | needs an apply failure (fault posture) |
| ConfigValid | True/Valid | J161-01, J162-01, J163-01, J164-01 | asserted with each config leg |
| ConfigValid | False/InvalidGrants, False/InvalidConfig, False/InvalidProject, False/ProjectNotFound, False/JobStalled | **OPEN-8** | one drive each: bad grant path; bad hindsight url; project not attached; missing project; stalled worker job |
| AgentReady | True/HostsSessions | J601-01 | read after start (`agentsession_controller.go:160`) |
| AgentReady | False/DoesNotHostSessions | J601-05 | a kubectl-applied session on a jobs-only agent (REST create would 422; `agent_hosts.go:95`) |
| AgentReady | False/AgentSuspended | J33-02 | suspend the agent under a running session (`agentsession_controller.go:397-412`) |
| AgentReady | False/AgentNotFound | J601-07 | delete the agent under a live session (`agentsession_controller.go:126`) |
| Supervised | True/JobStalled | **OPEN-4** | stalled worker job row (needs stall posture) |
| Supervised | False/* (AgentStarting, ClientBuildFailed, NotReported, SessionStartFailed, SessionStopFailed, WorkerUnreachable) | **OPEN-4** | fault-driven; bind to cov-faults rows, not to a session journey |
| ShareReady | True/Active | J73-10, J601-05 | prove_condition on the live session (`share.go:43-44`) |
| ShareReady | False/Expired | J32-01 | read after expiry (`share.go:180-183`) |
| ShareReady | False/SessionPaused | J601-05 | suspend the session under an active share (`share.go:187-190`) |
| ShareReady | False/SecretConflict, False/SessionNotReady | J601-05 | pre-created foreign Secret (`share.go:121-123`); share before start (`share.go:193-197`) |
| Credentials | absent (no spec.credentials) | J601-05 | exact absence asserted |
| Credentials | True/Delivered | J601-05, J162-01 | reason Delivered, env in status.credentials |
| Credentials | True/Issued, False/* (AccessRefused, DeliveryFailed, ProviderQuotaOK, Revoked, ServerTokenPending, SettingsInvalid, TokenRequestFailed, Unsupported) | **OPEN-9** | worker-report driven; drivable rows need the fault posture (cov-faults) |
| AccessToken | True/Issued | J601-06 | own-account token issued |
| AccessToken | False/AccessRefused | J601-06 | own rule refused, message names `not grantable` |
| AccessToken | True/Delivered | **OPEN-9** | with a granted k8s access the message variant asserts Delivered |
| AccessToken | False/* (DeliveryFailed, ProviderQuotaOK, Revoked, ServerTokenPending, SettingsInvalid, TokenRequestFailed, Unsupported) | **OPEN-9** | fault posture |
| Memory | True/NotEnabled, Unknown/NothingSavedYet, True/Configured | J601-05 | plain -> NotEnabled; before first save -> NothingSavedYet; after save -> Configured (waits status.hindsightMemory.lastSuccessfulSave) |
| Memory | False/SavesFailing, False/AddressMissing | **OPEN-13** | not a cheap read: `SavesFailing` needs a memory error persisting past the 10-minute window (`setSessionMemoryCondition`, agentsession_controller.go:342-377, esp :355-357); `AddressMissing` additionally needs a resolved empty address with a recorded error (:353-354) — a fault/long-wait posture |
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
| `kubeadp.io/agent-session` / `kubeadp.io/applied-session` | J601-01, J601-04 | `agent-session` is the session's finalizer (`agentsession_types.go:255`), read in J601-01; `applied-session` is the annotation the controller records on the session after the daemon accepts the config (`agentsession_apply.go:345`), read in J601-04 after the roll |

## State transitions — 12, and pairs — 52

| transition | case | assertion |
|------------|------|-----------|
| new--submit-->Pending | J7-01, J601-01 | create leaves phase Pending |
| Pending--start-->Running | J390-01, J7-05 | start moves Pending to Running |
| Pending--stop-->Stopped | J7-05 (racy: records `Pending` only when the stop lands before the first start - the phase read at create decides), `session_lifecycle` observer as the deterministic net | stop before the first start (the area table previously named J391-01 here; J391-01 always stops from Running) |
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

### Watchers for the session transitions (`model/rows/sessions.py`)

Where no case drives a transition, the model carries two watchers (not
cases): the observer `session_lifecycle` records every unambiguous phase
change of the world's sessions via `ctx.observe` (submit, start, stop,
pod-roll, fail; `Running-->Running` and `Pending-->Pending` stay with the
journeys that know the action), and the invariant
`session_phase_is_known` reports a session phase the model does not know.
Both run when worlds are walked; until then the journeys' inline
`ctx.observe` calls are the recorders.

### Allowed and refused session actions — who asserts them

| entry (transitions.py) | owner |
|------------------------|-------|
| `message` allowed in Running | J7-04, J32; rows drivers `message session` (rest+cli); scenarios `session_backoff_recovery`, `session_suspend_resume` |
| `share-enable` allowed in any phase | J73-10; share rows; scenarios `session_share_links`, `session_share_withdrawn` |
| `share-disable` allowed in any phase | J10-08 (DELETE `/share`); scenario `session_share_withdrawn` (spec side) |
| `delete` allowed in any phase | J7-08, J33, every journey's cleanup, scenario sweep |
| `files` allowed in any phase | J7 (GET `/files` list + read) |
| `message` refused in Pending/Stopped/Failed (409 `not_running`) | scenario `session_suspend_resume` (message to a paused session -> 409 `not_running`, sessions.rs:1664-1666 paused -> NotRunning, :1539 maps it). **Model gap:** the refusal codes `engine_setup_required` (409, terms not accepted, :1544), `rate_limited` (429), `not_ready` (503) and `interactive_tui_attached` (409) are missing from the REFUSED table |
| `message` refused for empty text (400 `text is required`) | J7-04 |
| `create` refused on a jobs-only agent (422) | J7-02, J33-01, J601-05 leg |

**Model defects to report (transitions.py is cov-harness's file):** the
session sources cite stale lines (sessions.rs moved: stop is now :988,
start :1018, restart :1076, the 409 map :1539, the paused check :1664);
`fake_30.py:214-217` lets a never-started Pending session accept a message
while the real daemon refuses it (no live PTY -> `NotRunning`), so a
Pending-state message refusal would pass offline and fail on the cluster.

## Catalogue points of this area — owners

Every catalogue family of the session slice, with its asserter. "open"
means no asserter exists yet, with the reason; nothing else is unowned.

| family (points) | owner |
|-----------------|-------|
| REST routes (21) | create/list/get/patch j7-01/j380/j390; delete j7-08/j366; start/stop/restart j7-05/j390/j32/j391 + scenarios; message j7-04 + `session_suspend_resume` refusal; log j7-07/j601; files j7/j601; cat j33/j601; share GET/POST/DELETE j73/j10/j32; terminal j502 + scenarios; access PUT j507/j31/j601; name-preview j370; cluster-wide list j10/j12; jobs/{name}/session(/messages) j34/j2 |
| REST route x role, share + terminal (16) | j611 (route-role matrix), j502 (terminal roles), j10 (share roles) |
| Daemon routes, session slice (16) | GET list, GET/{name}, attach, cat, files, log and the 3 DELETEs: j510 (+ rows `_daemon_session`/`_SESSION_LIST_SRC` for GET/{name}+list); PUT/{name}: rows `config_reapplied` (the effect of the operator's PUT re-apply, config_hash). **open (6):** POST message/start/stop/restart and PUT access-token/credentials are proven only through the operator proxy (lifecycle cases, `AccessToken=True/Issued`, creds rows); no case speaks to the daemon directly |
| Daemon route x refusal, session slice (32) | mechanism: j36-03 (a run's own token is refused 401 on the agent daemon) - both refusal flavors are the same auth middleware. **open (32):** the per-route expansion is mechanical |
| kubeadp-cli commands (15) | bare `session` + apply/ls/get/start/stop/restart/delete/message/files/share/unshare: j365; logs + cat: j517. **open (1):** `session attach` (interactive PTY; the terminal surface itself is proven by j502 and the terminal scenarios over websockets) |
| command x refusal, share/unshare (6) | `no such object` x2: `session_share_links` (prove_cli on a missing session, `HTTP 404`, exit 1). **open (4):** `no right` needs a non-admin caller token (the harness token is admin), `no server` a dead-server cli run |
| Condition states (55) | 28 owned: Granted/NoAccess/AccessRefused j592/j601/j78; AccessToken Issued/Delivered/Revoked j601/j592; AgentReady all 4 j601/j33/j78; Applied + RequiresPodRoll j601/j456 + rows; ConfigValid Valid/InvalidProject/ProjectNotFound j78/j585; Credentials Delivered/Issued/AccessRefused/Revoked j601/j22/j593 + creds rows; EngineSignedOut `session_signin_expired`; QuotaDenied j9/j20; ShareReady all 5 j601/j73/j32 + share rows; Supervised AgentSuspended j78. **open (27):** fault posture -> cov-faults: Supervised=False failure family incl. JobStalled (OPEN-4/9), ClientBuildFailed, SessionStart/StopFailed, WorkerUnreachable, ReconcilePanic (OPEN-7), Memory SavesFailing (OPEN-13; the catalogue point itself is the phantom Q2), AccessToken/Credentials failure families (DeliveryFailed, ProviderQuotaOK, ServerTokenPending, SettingsInvalid, TokenRequestFailed, Unsupported), AppliedPendingRestart/ApplyFailed (OPEN-4), ConfigValid InvalidConfig/InvalidGrants/JobStalled; transient windows nobody can hold: AccessPending, Supervised AgentStarting; the healthy `Supervised=True` reason is missing from the catalogue (surfaces.py gap) |
| Event reasons (2) | `Session` bare reason is the catalogue artifact Q1 (owner: catalogue owner). **open (1):** DeleteSessionTimeout needs the 2-minute real-time wait; superseded by the new away-delete expectation (J601-07) until the product implements it |
| Scenarios of use, session + agent group | 12 session lines x engines + the agent-group cascade line: the scenario functions in `model/rows/sessions.py`. **open (2 lines):** subagents (OPEN-19, no product surface), second repository grant (OPEN-15, engine-side git) |

## Scenarios of use — mapping

`session` scenarios (x engine): terminal in the console (J502-01..03 for the
REST/CLI side; console terminal = console suites), two viewers one terminal
(J502-03), share read-only + writable (J73-10, J502-03), viewers lost at
withdrawal/expiry (J32-01, the Expired condition now read), changed
model/name/instruction/grant (J601-04), restarts alone (J601-04, J456),
suspended/resumed with conversation (J33-02, J7-09), second repository only
with a grant (**OPEN-15**, J36 posture), remote control on/off/waiting/not
supported (J161-01, J601-05: NotSupported, Pending, Off), terms of the engine
(J565-01, Q3), renewed sign-in without restart (**OPEN-17**), expired
sign-in reported (**OPEN-5** posture), backoff after instant engine end
(**OPEN-18**), subagents started and shown (**OPEN-19**).

`life of a run` (run=session): starts/answers across console+CLI+REST
(life_of_a_run.py session branches: the same answer reaches the console
websocket, `kubeadp-cli session attach` and the REST log's turn events),
message accepted and in the log, stop on request (no process left, daemon
paused), message timing driven for real (while the model answers, while a
tool runs, three in order each once, stop while starting, stop twice,
volume incl. the 413 refusal above 8 KiB), exact model (a→b via the mock's
invocation log; effort does not exist for sessions — AgentSessionSpec has
no effort field), run-side reasons (key refused / unknown model / quota:
the mock engine exits with the error, maxCrashes=1 fails the session and
the terminal classification names the provider status or the usage limit
in the log and last_exit_reason), compaction (claude-code: window env +
compact_boundary in the transcript; opencode/antigravity:
CompactionPartlySupported with the unsupported labels, session still runs),
instructions order agent>run, changed instruction, conversation/files over
pod restart, conversation over agent image update, memory saved and found
by another run of the project (in-pod hindsight stub), skill loaded and
used (in-cluster gitea repository, engine-side materialization), MCP tool
called (fake package + marker file, engine-side config surface), same name
after deletion starts empty, disappears after deletion, no secret in
log/event/status (the credentials env value arrives in the run and prints
nowhere; sessions have no export route).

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
messages lines drive their session dimensions themselves since the
round-10 work (a session is a mesh principal of its own, `organisation.py`
builds pairs of sessions and jobs), and the session-side hooks of the
others are the sessions journeys above.

## Scenario rows and probes (`model/scenario_lines.py`, my groups)

One row per scenario line of the groups this area owns, each with its
asserter. Since the scenario-function rounds the asserter of a line is the
scenario function in `model/rows/` (the workflow walker runs every registered
scenario x every dimension as its own case, `j606_scenarios.py`); a journey
name means the case that first proved the line. "repaired, rerun pending"
marks lines whose scenario was rewritten after a cluster failure and waits
for the next cluster round. Each probe asserts by effect, never by status
code alone.

### `session` group (x engine)

Thirteen of the fourteen lines run as scenario functions — the table below
names them; the detailed notes are in the function table further down.

| line | state | asserter |
|------|-------|----------|
| `is opened in the terminal of the console, takes keys, sizes and paste` | repaired, rerun pending | `session_terminal_keys`; the opencode mock now reads and answers its serve stdin (repair round) |
| `shows two viewers the same terminal` | repaired, rerun pending | `session_two_viewers` |
| `is shared by a link read-only, and by a link that may write` | repaired, rerun pending | `session_share_links` (read-only leg compares the output before and after the keys) |
| `loses its viewers at once when the link is withdrawn or runs out` | proven + repaired leg | `session_share_withdrawn` (withdrawal leg proven on the cluster; the expiry leg now sends `expiresIn`, the field the handler reads) |
| `takes a changed model, name, instruction and grant as documented` | repaired, rerun pending | `session_changed_fields` (`spec.instructions` is a ConfigMap key selector) |
| `restarts alone; the other sessions of the agent go on` | repaired, rerun pending | `session_restarts_alone` |
| `is suspended and resumed with its conversation` | repaired, rerun pending | `session_suspend_resume` |
| `starts subagents and shows them` | open (OPEN-19) | no product surface (no status field, no log event, no REST route) - needs a product decision first |
| `opens a second repository only with a grant` | proven | `session_second_repo`: a sandboxed session reads nothing of the project repository without a grant, and the clone's README with `roPaths` |
| `reports remote control as on, off, waiting and not supported` | repaired, rerun pending | `session_remote_control` |
| `accepts the terms of the engine as its spec says` | proven (cluster) | `session_accept_terms` |
| `uses a renewed sign-in without a restart` | repaired, rerun pending | `session_signin_renewed` |
| `reports an expired sign-in and names the way to renew it` | repaired, rerun pending | `session_signin_expired` (start-blocked flow, see the function table) |
| `falls back to backoff when the engine ends at once, and recovers` | proven (cluster) | `session_backoff_recovery` |

### `life of a run` session rows (x engine)

Every line of this group runs for run=session as its own case: the job
variants live in `model/rows/life_of_a_run.py` and `life_of_a_run_state.py`,
and the same functions drive the session run in a `run == "session"`
branch (the workflow walker runs each line x run as a case of its own).
The session branches use the sessions-area helpers of `rows/support.py`
(scenario agents, in-pod daemon reads, the websocket client).

| line (run=session) | state | asserter |
|------|-------|----------|
| `starts, answers and shows the answer in console, command line and REST alike` | proven | `life_of_a_run.py`: the same answer reaches the console websocket, `kubeadp-cli session attach` and the REST log (turn events) |
| `keeps its conversation over a restart of the agent pod` | proven | `life_of_a_run_state.py` (pod delete, transcript + follow-up message) |
| `keeps its files over a restart of the agent pod` | proven | `life_of_a_run_state.py` (files byte-exact after the roll) |
| `keeps its conversation over an update of the agent image` | proven | `life_of_a_run_state.py` (digest-reference PATCH → pod roll → conversation continues) |
| `stops on request and leaves no process behind` | proven | `life_of_a_run.py`: stop → phase Stopped, daemon paused, no /proc entry in the session workdir |
| `can be stopped while it starts` | proven | `life_of_a_run.py`: stopped before Running (phase read before the stop), Stopped + no process + message refused 409 `not_running` |
| `can be stopped twice without an error` | proven | `life_of_a_run.py`: second stop answers 2xx, the object is unchanged |
| `takes a message while the model answers` | proven | `life_of_a_run.py`: `RUN: sleep 15` seen in /proc, the message arrives, both markers land once and in order |
| `takes a message while a tool runs` | proven | `life_of_a_run.py`: `RUN: sleep 20` process seen first, message arrives while it runs |
| `takes three messages in a row, in their order, each once` | proven | `life_of_a_run.py`: order file reads `m1\nm2\nm3` exactly |
| `takes a message of 100 KB and one with umlauts, quotes and line breaks` | proven (with a doc gap) | `life_of_a_run.py`: the umlauts/quotes/linebreaks message lands byte-exact; the daemon route caps message text at 8192 bytes (`MESSAGE_MAX_BYTES`, `server/sessions.rs:1331/:1645`), so a 100 KB message is refused with 413 `too_large` and the session survives — the docs are silent on any limit (defect reported) |
| `continues after the context limit by compaction and still knows an early fact` | proven | `life_of_a_run_state.py` session leg: claude-code compacts for real (mock reads `CLAUDE_CODE_AUTO_COMPACT_WINDOW`, writes the `compact_boundary`, keeps the first line as summary — fact survives, conv id kept, `compaction` logged); opencode/antigravity report `CompactionPartlySupported` with the unsupported labels and still take messages |
| `reports the reason when the model refuses the key` | proven | `life_of_a_run.py`: the mock engine exits with the error, maxCrashes=1 fails the session, the terminal classification names the provider status in the log and `last_exit_reason` |
| `reports the reason when the model is unknown` | proven | `life_of_a_run.py`: same flow, the refusal names the model (404) |
| `reports the reason when the quota is used up` | proven | `life_of_a_run.py`: the rate-limit error classifies as `usage limit reached (from terminal)` |
| `uses exactly the model that its spec names` | proven | `life_of_a_run.py`: the mock's invocation log carries model a, then model b after the PATCH |
| `uses the effort that its spec names` | open (stated reason) | the session spec names no effort — `AgentSessionSpec` has no effort field and the docs name the model only, so the engine receives none (`NotClaimed` with this reason); the job side proves the line |
| `sees the instructions of agent, project and run in the documented order` | proven (session side) | `life_of_a_run_state.py`: agent-global and session instruction in the engine witness, agent line before the run line (`unproven=` names the missing project source - sessions have none) |
| `sees a changed instruction as documented` | proven | `life_of_a_run_state.py` (key change → pod roll → witness rewritten) + `session_changed_fields` (the pod-roll leg) |
| `calls a tool of an MCP server and uses its answer` | proven | `life_of_a_run_state.py` session leg: the fake MCP package's bin writes the marker file (the daemon spawns it), the engine-side config surface (env config, `--mcp-config`, `mcp_config.json`) carries the server |
| `loads a skill and uses it` | proven | `life_of_a_run_state.py` session leg: the skill repository is seeded on the in-cluster Git server, the daemon clones it and the SKILL.md content is readable at the engine's skills root |
| `saves a fact to the memory and another run of the project finds it` | proven | `life_of_a_run_state.py` session leg: an in-pod memory stub records the session's retained turns (Memory condition True), a later job of the same project recalls the fact |
| `writes no secret into log, event, status or export` | proven | `life_of_a_run.py`: the credentials env value arrives in the run (the mock writes it to a private file) and prints nowhere in log, events or object (sessions have no export route) |
| `disappears after deletion with folder, branch, account, Secrets and memory rows of its own` | proven (session side) | `life_of_a_run_state.py` (folder, share Secret, transcript, daemon entry gone; branch/account/memory named `unproven=` - job-variant surfaces) |
| `with the same name after a deletion starts empty` | proven (session side) | `life_of_a_run_state.py` (fresh sessionId, empty folder, no old marker in the log) |

### `clean-up` and `object` session rows

| line | state | probe |
|------|-------|-------|
| `clean-up: removes only what is older than the rule says` / `never touches active or kept` / `removes worktree, branch, log, database rows and account together` / `reports what it removed` / `works after months` | open (OPEN-25) | `probe_cleanup_rows` (KubeadpConfig cleanup driver, cleanup area) with the session rows bound to J601-07's artifact inventory |
| `object: is created with the least and with all fields, and reads back equal` | proven | J601-01 (least), J73 (all fields echo), J16 (all-fields rules) |
| `object: is changed, and the change is in the cluster` | proven | J601-04, J73-01/03 |
| `object: changed by two at once refuses the second with a clear text` | partially proven | J57-01 (PUT /access generation conflict); `probe_two_writers` (J601-04 extension): two PATCHes race, the second is refused with the resourceVersion text (OPEN-26) |
| `object: with a wrong value names the field` | proven | J16, J31-01 |
| `object: is deleted, asks before in the console, and names what depends on it` | proven (REST) | J601-07 (delete, artifacts named); console ask = console suites |
| `object: with a name at the longest length, and one longer, behaves as documented` | proven | J16 (name rules; the ID-lookalike rule `:1481` is J16-generated) |
| `object: is listed, sorted, filtered and paged with 500 objects` | open (OPEN-26) | `probe_session_list_500` (load posture, load area owns the driver; the session-side row asserts the list/sort/filter) |

### A line of the `agent` group this area carries

| line | state | probe |
|------|-------|-------|
| `agent: is deleted while runs are active, and leaves nothing or what the policy keeps` | implemented (session side) | `agent_deletion_cascades_to_its_sessions` in `model/rows/sessions.py`: a dedicated agent (persistence `deletionPolicy: Retain`) with two sessions, one running and one stopped, each with share Secret, ServiceAccount (`kubeadp-session-<name>`) and an access binding (label `kubeadp.io/access-owner-uid`); the agent is deleted and every dependent is polled gone - an object a finalizer still holds would stay visible. The agent is created again under the same name, the retained volume (and the daemon's `applied_sessions` store on it, `orchestrate/entry.rs`) comes back with it, and the new rule says it starts none of them: the daemon list, read over the in-pod session API, holds neither session and no object reappears. **The last legs fail until the product follows the new rule** (today the daemon reloads the sessions without an object in the cluster) |

### Session lines as scenario functions (`model/rows/sessions_scenarios.py`)

Thirteen of the fourteen `session` lines run as scenario functions (one per
line, engine as dimension, own agent + sessions, sweep in `finally`); the
websocket client is `tests/system/runner/ws.py` (`connect`/`WsClient`).
One line stays open with a reason:

| line | scenario function | notes |
|------|-------------------|-------|
| `is opened in the terminal of the console, takes keys, sizes and paste` | `session_terminal_keys` | state frame at once, keys answered (`m<n>:`), resize taken, stream alive after it. The opencode mock reads and answers its serve stdin since the repair round (a stdin thread next to the HTTP loop) |
| `shows two viewers the same terminal` | `session_two_viewers` | keys pasted in the rw viewer are echoed into the rw and the ro stream |
| `is shared by a link read-only, and by a link that may write` | `session_share_links` | `/s/<token>/info` names the link read-only; the read-only leg compares the binary frames before and after the keys (the output at open is the engine's own start, not an echo); with `readOnly: false` the same link writes; the two CLI `no such object` refusals of share/unshare are driven here |
| `loses its viewers at once when the link is withdrawn or runs out` | `session_share_withdrawn` | withdraw closes the viewer within the 15s revalidate tick (`share_handler.go:40` - doc says "at once", the tick is the code truth, Q6); the expiry leg sends `expiresIn` (the field the handler reads, `agentsession_share_handler.go:119-130`), waits for `ShareReady=False/Expired` and gets a new viewer refused |
| `takes a changed model, name, instruction and grant as documented` | `session_changed_fields` | model and remoteName move the daemon `config_hash`; the instruction is a ConfigMap key selector (`agentsession_types.go:162-165`) and its key change rolls the agent pod (recorded-spec semantics); a grant lands `granted` in the bindings |
| `restarts alone; the other sessions of the agent go on` | `session_restarts_alone` | the restarted session gets a fresh engine pid while the witness keeps its pid and stays Running |
| `is suspended and resumed with its conversation` | `session_suspend_resume` | suspended = daemon `paused` true + no `/proc` process in the workdir, and a message to the paused session is refused with 409 `not_running`; resumed = process back; log keeps the first `started`, `status.sessionId` unchanged |
| `starts subagents and shows them` | **open** | no product surface (no status field, no log event, no REST route; only `claude_code/transcript.rs` internal parsing) - needs a product decision first (OPEN-19) |
| `opens a second repository only with a grant` | `session_second_repo` | a project repository (`mock/repo-d.git`, private, `secretRef`) synced by repo-sync into `/workspace/.roots/repod`; a sandboxed session without a grant reads nothing (the `cat` answers no clone content), with `roPaths: [/workspace/.roots/repod]` the same read returns the clone's README; sweep removes agent, sessions, Project and Secret |
| `reports remote control as on, off, waiting and not supported` | `session_remote_control` | opencode: field empty (not supported); claude-code: `Pending` after the start, then `On`/`Off` driven by rewriting the mock's sessions file (`bridgeSessionId` present/gone); `Unavailable` (60s without connection) stays unproven - the wait is longer than a world tolerates |
| `accepts the terms of the engine as its spec says` | `session_accept_terms` | antigravity: `acceptTerms: false` is refused (log event `refused`, `EngineSetupRequired`), then starts with the terms accepted; other engines: starts without a gate |
| `uses a renewed sign-in without a restart` | `session_signin_renewed` | credentials file present→present (claude-code): no restart for the whole window (pid stays), no `signed_out` event |
| `reports an expired sign-in and names the way to renew it` | `session_signin_expired` | start-blocked flow: the session starts with no credentials file → the mock's file-based `auth status` exits 1 → the daemon never spawns the engine → `EngineSignedOut`/`NotSignedIn` with the Auth-tab message and the `signed_out` log event; the credentials placed at the supervisor home (`/home/agent`, the HOME the readiness probe inherits, `readiness.rs:88-91`) let the session start. The earlier rm-while-running expectation was a scenario defect: the product re-probes sign-in only on a transcript auth error (`should_restart_for_sign_in`, `claude_code.rs`); other engines: no report while healthy |
| `falls back to backoff when the engine ends at once, and recovers` | `session_backoff_recovery` | mock scenario `f_stream_cut` ends the engine: failure logged, fresh engine pid after the backoff, Running again, follow-up message taken |

Shared scenario helpers live beside them (`_daemon_named`, `_session_log`,
`_share_token`, `_term_ws`, `_share_ws`, `_ws_read`/`_ws_answer`/`_ws_closed`,
`_open_ws`, `_within`, `_stays`, `_scen_agent`/`_scen_sweep`); the in-pod
reads are sh + `node` (the server container has no python3), and the mock
claude-code `auth status` is file-based (credentials file present → signed
in; the additive `MOCK_ENGINE_AUTH_STATUS` env stays as an explicit
override).

### The `real model` group (needs list, not scenarios)

The five `real model` lines describe behaviour only a real engine behind a
real provider shows; the mocks cannot drive them, so this group stays a
needs list until a real-model lane exists in the runner:

| line | what a proof needs |
|------|--------------------|
| `signs in, answers, uses a tool, changes a file and commits` | a real engine with credentials and a git remote the engine itself drives (the mocks never run git) |
| `compacts and continues` | a real model against a context limit (the session-side mock drive now exists: the taught claude-code mock compacts through a taught window; the real-model lane would drive a real provider's limit) |
| `takes a message in the middle of a turn` | a real engine whose turn is long enough to steer (the mocks hold turns on demand through `delay_s`/`RUN: sleep`, so the timing surface is proven; what only a real model shows is steering a genuinely long generation) |
| `reports its usage and quota` | a real provider's usage accounting (mock usage is scripted) |
| `resumes after a restart of the pod` | real engine state recovered across a pod roll (the mock restarts stateless) |

The session surfaces these lines would assert are exactly the ones the
scenarios above prove against the mocks (message route, pod roll, sign-in,
daemon entry).

## Open items (cases to write or extend)

| id | item | plan | binding |
|----|------|------|---------|
| OPEN-1 | `Applied=False/RequiresPodRoll` never read | **done**: prove_condition in J601-04 + J456-02 right after the instructions PATCH; the condition surfaces only for a change against the spec recorded at apply (`agentsession_apply.go:412-420`), so both sessions carry their instructions from create | J601-04, J456-02 |
| OPEN-2 | ShareReady condition (5 states) unread | **done**: True/Active in J73-10 + J601-05; False/Expired in J32-01; False/SessionPaused, False/SecretConflict and False/SessionNotReady in J601-05 legs | J73-10, J32-01, J601-05 |
| OPEN-3 | AgentReady condition (4 states) unread | **done**: True/HostsSessions read in J601-01; False/DoesNotHostSessions via a kubectl-applied session on a jobs-only agent (J601-05; REST create would 422); False/AgentSuspended in J33-02; False/AgentNotFound in J601-07 | J601-01, J601-05, J33-02, J601-07 |
| OPEN-4 | Supervised + Applied failure states (7) | fault posture: worker unreachable, apply failure, session start/stop failure | cov-faults rows; not a session journey |
| OPEN-5 | EngineSignedOut=True/NotSignedIn + expired sign-in scenario | **done (rewritten)**: start-blocked flow in `session_signin_expired` - no credentials at start → condition + Auth-tab message + `signed_out` event → credentials at the supervisor home → starts; the old rm-while-running expectation was a scenario defect (the product re-probes sign-in only on a transcript auth error) | J606 session case |
| OPEN-6 | QuotaDenied=True/ProviderQuotaDenied for a session | 429ing provider posture with QuotaKindSession | quota area driver + J601 leg |
| OPEN-7 | ReconcileError=True/ReconcilePanic | panic injection | cov-faults |
| OPEN-8 | ConfigValid=False states (5) | **done (3 of 5 + conflict)**: J601-08 drives ProjectNotFound (ghost project), InvalidProject (PATCH of the agent's projects), InvalidGrants (`roPaths: [/proc]`) and the stale-generation PUT /access conflict (409, 'modified by another user'); InvalidConfig has no drive (the daemon's 400 paths are all pre-guarded by CRD/admission) and stays documented no-drive; JobStalled = fault posture | J601-08 |
| OPEN-9 | Credentials/AccessToken worker-report states | fault posture (revoked, delivery failed, quota, unsupported) | cov-faults; True/Delivered (AccessToken) assertable in J601-06 message |
| OPEN-13 | Memory False/SavesFailing + False/AddressMissing | not cheap: `SavesFailing` needs a memory error persisting past the 10-minute window (`setSessionMemoryCondition`, agentsession_controller.go:342-377, esp :355-357); `AddressMissing` needs an empty resolved address with a recorded error (:353-354); the round-5 'dead memory url in J601-05' plan is deferred — bind to cov-faults or a dedicated long-wait case | cov-faults |
| OPEN-14 | `kubeadp.io/agent-session` / `applied-session` keys unread | **done**: the finalizer read in J601-01, the applied-session annotation read in J601-04 after the roll | J601-01, J601-04 |
| OPEN-15 | second repository only with a grant (session) | **done**: `session_second_repo` - project repo (private, secretRef) synced into `/workspace/.roots/repod`; sandboxed session without grant reads nothing, with `roPaths` reads the clone | J606 session case |
| OPEN-16 | remoteControl off leg | **done**: spec.remoteControl disabled -> status reports Off (`entry.rs:476-507`), asserted in J601-05 for the non-opencode engines | J601-05 |
| OPEN-17 | renewed sign-in without a restart | **done**: `session_signin_renewed` - credentials file present→present, no restart for the whole window (pid stays), no `signed_out` event | J606 session case |
| OPEN-18 | backoff after instant engine end | **done**: `session_backoff_recovery` - `f_stream_cut` ends the engine, backoff, fresh pid, Running, follow-up message | J606 session case |
| OPEN-19 | subagents started and shown | engine stub starts a subagent; session lists it | J32 or J601 leg |
| OPEN-20 | message timing rows (while answering/while a tool runs, 100 KB+umlauts, stop twice, stop while starting) | **done**: the six session branches live in `life_of_a_run.py` (marker files in the workdir, /proc process checks, order compare; the 100 KB leg names the 8192-byte cap refusal) | J606 session cases |
| OPEN-21 | run-side reasons: unknown model, refused key | **done**: the mock engines exit with the provider error and `life_of_a_run.py` fails the session (maxCrashes=1); the terminal classification names the provider status / the usage limit in the log and `last_exit_reason` | J606 session cases |
| OPEN-22 | compaction continues (session side) | **done**: `life_of_a_run_state.py` session leg - claude-code compacts for real through the taught mock (window env + `compact_boundary` + kept summary), the other engines report `CompactionPartlySupported` and still take messages | J606 session case |
| OPEN-23 | instructions order agent > project > run | **done (session side)**: `life_of_a_run_state.py` asserts the agent-global line before the session line in the engine witness (`unproven=` names the missing project source - sessions have none) | J606 session case |
| OPEN-24 | conversation over agent image update | **done (session side)**: `life_of_a_run_state.py` - digest-reference PATCH → pod roll → transcript kept, follow-up message answered | J606 session case |
| OPEN-25 | clean-up rows for sessions | KubeadpConfig cleanup driver with aged sessions | cleanup area + J601-07 artifacts |
| OPEN-26 | 500-object list/paging; two-writer conflict (REST) | load posture; PUT /access generation conflict leg | load area + J57-01 |
| OPEN-27 | job started from a session (grantAny=true) | **noted, not written**: the cluster runs `controller.access.grantAny=false`, so the job-start leg cannot be granted here; J601-06 proves the refused-own-rule side | J601-06 |
| OPEN-28 | `session attach` (interactive CLI terminal) | **done**: the write leg runs `kubeadp-cli session attach --write` from the runner (`session_terminal_keys`): a `RUN:` line pasted through the attached CLI lands its file in the workdir; the refused leg (unknown session) answers the CLI's refusal; the console-WS side of the same stream is the `session_two_viewers`/`session_share_links` legs | J502 extension / J606 session case |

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
- **Q6 doc vs code (share withdrawal)**: the scenario line says viewers are
  lost "at once" when the link is withdrawn or runs out, but the server
  revalidates an attached share on a 15s ticker
  (`shareValidationInterval`, `agentsession_share_handler.go:40`), so an
  attached viewer is closed within ~15-20s, not at once; new viewers are
  refused at once (expiry is checked first, `share.go:180-183`). The
  scenario asserts the tick window; if the product wants "at once", the
  ticker needs a push on share change.
