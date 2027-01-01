# go-runs package

Package: the running things in the REST server and the routes. Files replaced (5,826 L, limit 2,900): `internal/server/handlers/job_handler.go` (1179), `job_actions.go` (976), `job_session_handler.go` (194), `agentsession_handler.go` (793), `share_handler.go` (430), `agentsession_share_handler.go` (170), `agent_terminal_handler.go` (351), `agentsession_terminal_handler.go` (262); `internal/server/server.go` (1107), `internal/server/authz.go` (364).

Gate: go-gates on hydra, base `job/consolidation`, revision `job/consolidation-2`. check.py reads `authz.go` rule literals (exact regex shape) and `server.go` top-level route registrations; keep both readable.

## Behaviour table

Every public function, option, error case, race guard, security check, log field and message of the replaced code, with its new place (filled while the work progresses). A row without a place means the package is not done.

### Job CRUD (`job_handler.go`)

| Behaviour | Old | New place |
|---|---|---|
| ListAll jobs across namespaces (only present JobHandler route GET /api/v1/jobs) | JobHandler.ListAll/listJobs | `job_object.go` JobKind ListAll |
| List jobs in namespace: name/displayName filter, phase filter, state filter, sort (SortBy/SortOrder), pagination, JobListResponse | JobHandler.List/listJobs/filterJobs | `job_object.go` JobKind customized `list` |
| Get job by name, optional `?output=yaml` (writeResourceOutput), jobToResponse | JobHandler.Get | `job_object.go` JobKind Get (ObjectHandler) |
| Create job: validate displayName; Description required; agentRef required, must host jobs (422 "Agent %s does not host jobs"); name = computeResourceName(displayName, agentName) else GenerateName "job-"; resolveRequestedProject; requireModel; parse timeout; applyJobOptions (Project/Repository/GitRef/Model/Effort/Sandbox/AddDirs/Plan/Proxy + PrintTimeout/MaxRuntime/StallPolicy/Compaction/FromPatch durations); contexts/grants/skills/mcpServers/instructions; annotations; mesh origin checks (checkRunJobOptions/authorizeRunJobStart/stampRunOrigin); 201 jobToResponse | JobHandler.Create | `job_object.go` JobKind CreateDecoder/ValidateCreate |
| UpdateAccess: generation conflict via errGenerationConflict, finished job 409 "Job is finished" "Access cannot be changed on a finished job.", returns jobToResponse | JobHandler.UpdateAccess | `job_object.go` JobKind AccessUpdate |
| PatchDisplayName: only spec.displayName via specPatchRequest, validateDisplayName, finished 409 | JobHandler.PatchDisplayName | `job_object.go` JobKind patch |
| Delete job: Get then Delete, 204 | JobHandler.Delete | `job_object.go` JobKind Delete |
| Stop job: annotate `kubeadp.io/stop=true`, finished 400 "Job has ended" "Job phase is <phase>" | JobHandler.Stop | `run_actions.go` Stop action |
| GetLogs: streamWorkerLog SSE (LogEvent status/log/complete, follow default true) | JobHandler.GetLogs/streamWorkerLog/writeSSEEvent | `run_stream.go` streamJobLog / run_actions |
| jobToResponse DTO (all fields incl features.Compute, conditions, session, duration, effective, tracker) | job_handler.jobToResponse | `run_convert.go` jobToResponse (reused) |
| ResolveMeshRun, WithMesh, runAwareJobCreate bearer/mesh/user path | JobHandler + server.runAwareJobCreate | `run_mesh.go` / server.go (kept) |
| applyJobOptions duration parsing | job_handler | `run_convert.go` (reused) |
| checkRunJobOptions security (refuse sandbox-off/addDirs/fromWorktree/proxy/fromPatch|non-Text contexts/grants/skills/mcpServers/instructions unless starter had same) | job_handler | `run_security.go` (reused) |
| authorizeRunJobStart (a2a policy jobs:start + SAR create on jobs) | job_handler | `run_security.go` (reused) |
| stampRunOrigin (origin/session labels) | job_handler | `run_security.go` (reused) |

### Job actions (`job_actions.go`)

| Behaviour | Old | New place |
|---|---|---|
| Resolve job worker: impersonated read, server identity for secret, KubeadpSecretNameFor + KubeadpAPITokenKey, kubeadp.New(URL, token), jobID from Status.JobID or Status.Session.ID, errJobNotRun | resolveJobWorker(Client) | `run_worker.go` resolveWorker (kind=job) |
| callerIdentity (authmiddleware.GetUserInfo, "anonymous") | callerIdentity | `run_worker.go` (reused) |
| requireJobCommitAccess (SAR update jobs/commit) | requireJobCommitAccess | `run_worker.go` (reused) |
| requireCommitCSRF (Authorization/RefreshHeader exempt, else 403 "missing %s header ...") | requireCommitCSRF | `run_actions.go` commit |
| appendActionRequest/ID: JobActionRequest{ID "type-<unixnano>", By}, RetryOnConflict, 404 "NotFound" "job not found:", 500 "UpdateError" | appendActionRequest(\)ID | `run_actions.go` record |
| pendingCommitActionRequestID | helper | `run_actions.go` |
| actionResultWait=4s, exportResultWait=30s | consts | `run_actions.go` |
| respondWithActionResult (202 queued/409 ActionFailed/200 statusResp+actionId) | respondWithActionResult | `run_actions.go` |
| actionErrorStatus word map (404/409/400/409) | actionErrorStatus | `run_actions.go` |
| waitForActionResult (poll status.Actions, 200ms) | waitForActionResult | `run_actions.go` |
| maxActionBodyBytes=1MiB, decodeOptionalJSON (strict) | decodeOptionalJSON | `run_actions.go` (reused) |
| Actions (each: decode optional JSON, append JobActionRequest, answer): retry(prompt,model,hindsight,hindsight_query,hindsight_turn_sync,compact→"retried"), kill(→"killed"), commit(message,only,exclude→"committed"), discard(files required→"discarded"), clean(force,purge_log→"cleaned"), review(reviewer_model→"reviewed"), message(text required→"sent" Prompt=text), interrupt(→"interrupted"), pause(paused*pbool; resume), compact(→"compacted"), fork(prompt,model→"fork requested"), revert(commit→"reverted"), resume(prompt→"resumed"), unrevert(→"unreverted") | JobJobActionHandler handlers | `run_actions.go` action table |
| QuotaOverride POST (annotate quota-override, answer {overridden:true}) | QuotaOverride | `run_actions.go` |
| QuotaOverrideRight GET (SAR update jobs/quota-override, answer {allowed}) | QuotaOverrideRight | `run_actions.go` |
| Export GET: format tar|patch (400 invalid_export_format), message→commit CSRF+access+wait (503 commit_queued Retry-After), adpClient.Export, patch Content-Type text/x-patch+Content-Disposition, tar gzip | Export | `run_stream.go` export |
| Diff GET (stat, DiffLimited 16MiB→413 DiffTooLarge), Files (serveFiles), Cat (serveFile) | Diff/Files/Cat | `run_stream.go` diff/files/cat |
| Report GET (adpClient.Result→{report}) | Report | `run_stream.go` report |
| Log GET /job-log (offset/limit 400s, format=json TranscriptPortion vs LogPortion) | Log | `run_stream.go` log |
| Events GET SSE (event/data) | Events | `run_stream.go` events |
| Todo GET (adpClient.Todo) | Todo | `run_stream.go` todo |
| Permissions GET (adpClient.Permissions) | Permissions | `run_stream.go` permissions |

### Job session (`job_session_handler.go`)

| Behaviour | Old | New place |
|---|---|---|
| resolveJobSessionURL: job not found, sessionID from Status.JobID/Session.ID, agentRef spec/status, agent not found, URL empty/invalid validateServerURL, token via server identity | resolveJobSessionURL | `run_worker.go` resolveSession (kind=job) |
| GetSession: resolve, kubeadp.New, client.Get, writeWorkerError, 502 on client init | GetSession | `run_session.go` session GET |
| GetSessionMessages: LogPortion streaming loop text/plain, first-read-before-status | GetSessionMessages | `run_stream.go` session-messages |

### AgentSession CRUD (`agentsession_handler.go`)

| Behaviour | Old | New place |
|---|---|---|
| ListAll/List sessions (name/displayName filter, CreationTimestamp sort, pagination, AgentSessionListResponse) | AgentSessionHandler.ListAll/List/listSessions | `session_object.go` SessionKind List |
| Get session, `?output=yaml`, toResponse | Get | `session_object.go` SessionKind Get |
| Create session: name or displayName required; agentName required (400s); validateDisplayName; agent not found/not in ns (404); HostsSessions check (422 "Agent %s does not host sessions"); buildSessionSpec merge+conflicts; resolveSessionProject (placed/repo→resolveAttachedProject else resolveRequestedProject); requireModel; resourceName compute; session-name conflict 409 "Session already exists"; Create 201 | Create/buildSessionSpec | `session_object.go` SessionKind CreateDecoder/ValidateCreate |
| UpdateAccess: generation conflict →409 "This session was modified by another user...", normalizeAccessSpec | UpdateAccess | `session_object.go` SessionKind AccessUpdate |
| Patch: patchSpecValidated with validateAgentSessionProject | Patch | `session_object.go` SessionKind patch |
| Delete: 204 | Delete | `session_object.go` SessionKind Delete |
| Start/Stop/Restart: forwardSessionAction, keep Spec.Suspended in sync (stop=true, start/restart=false), worker SessionStart/Stop/Restart, restart→202 Phase Restarting | Start/Stop/Restart/forwardSessionAction | `run_actions.go` session start/stop/restart |
| Log (tail param 400) → SessionLog text/plain | Log | `run_stream.go` session log |
| Files/Cat via serveFiles/serveFile (SessionFiles/SessionCat) | Files/Cat | `run_stream.go` session files/cat |
| Message (text required 400, SessionMessage →202) | Message | `run_actions.go` session message |
| toResponse/conditionsToTypes/specToResponse DTO | toResponse | `run_convert.go` sessionToResponse (reused) |
| getWorkerClientForSession/resolveSessionTerminalWorker | helpers | `run_worker.go` resolveWorker (kind=session) |

### AgentSession share (`agentsession_share_handler.go`)

| Behaviour | Old | New place |
|---|---|---|
| GetShare: enabled/readOnly/allowedIPs/expiresAt/active/token+path from secret | GetShare | `run_share.go` share get |
| UpdateShare: validate allowedIPs (IP/CIDR 400), readOnly default true, keep allowedIPs if nil, expiresIn "" keep / "0" clear / duration parse 400, updateField | UpdateShare | `run_share.go` share update |
| DeleteShare: Spec.Share=nil | DeleteShare | `run_share.go` share delete |

### Public share (`share_handler.go`)

| Behaviour | Old | New place |
|---|---|---|
| resolveShareToken: constant-time token compare, session annotations, session exists (deleted→Gone), Share.Enabled/ExpiresAt, validateShareIP (address→403), suspended/paused/stopped→Conflict, agent ready/suspended→503, legacy format error | ShareHandler.resolveShareToken | `run_share.go` share resolve |
| shareErrorStatusAndMessage (Forbidden/Gone/Conflict/503/404) | helper | `run_share.go` (reused) |
| validateShareIP/getClientIP (remote addr discovery) | helpers | `run_share.go` (reused) |
| ServeShareInfo (ShareInfoResponse) | ServeShareInfo | `run_share.go` |
| isAllowedReadOnlyControlFrame (only resize) | helper | `run_terminal.go` (reused) |
| shareRevalidate (token re-resolve + read-only narrowing) | shareRevalidate | `run_terminal.go` (reused) |
| ServeShareTerminal: resolve, agent URL, ro/rw mode, agent token, ws dial attach, upgrade, read-limit, revalidation ticker 15s, dual pump with RO filter | ServeShareTerminal | `run_terminal.go` bridge |
| shareUpgrader (CheckOrigin true), shareValidationInterval 15s, shareLog | globals | `run_terminal.go` (reused) |

### Agent terminal (`agent_terminal_handler.go`)

| Behaviour | Old | New place |
|---|---|---|
| checkSameOrigin upgrader | upgrader/checkSameOrigin | `run_terminal.go` (reused) |
| ServeTerminal: resolve server pod (ResolveAgentServerPod), impersonated execConfig, heartbeat (RunConnectionHeartbeat), ws upgrade, reader goroutine (resize/input), exec retry loop (maxExecRetries=3, execRetryDelay=2s, exit 137 transient), wsStdoutWriter, close codes | AgentTerminalHandler.ServeTerminal | `run_terminal.go` agent terminal |
| terminalIdleTimeout=30m, resizeMessage, terminalSizeQueue, isTransientExecError, wsStdoutWriter, termLog | globals | `run_terminal.go` (reused) |

### AgentSession terminal (`agentsession_terminal_handler.go`)

| Behaviour | Old | New place |
|---|---|---|
| resolveSessionTerminalWorker (session, agent, URL validate, token, kubeadp.New) | method | `run_worker.go` resolveWorker (kind=session) |
| requireSessionTerminalAccess (SAR update agentsessions/terminal, 500 on check fail, 403 msg) | method | `run_terminal.go` requireTerminalWrite |
| ServeSessionTerminal: mode ro/rw (400 invalid), rw→SAR, resolve worker, orchestrator check (409 not attachable), agent ready (503), dial attach, upgrade, dual pump, daemonErrorPassthrough | ServeSessionTerminal | `run_terminal.go` session terminal |
| forwardPump close-code mirroring, sessionTerminalFrameLimit 64KiB, daemonErrorPassthrough | helpers | `run_terminal.go` (reused) |

### Server (`server.go`) — routing/shared parts kept

| Behaviour | Old | New place |
|---|---|---|
| New(): clients, informer cache for a2a mesh, clusterDomain | New | server.go (kept) |
| Run/WaitForCacheSync | Run | server.go (kept) |
| setupRoutes: middleware, health/ready, OIDC, share /s/{token}, a2a mesh, metrics, api/v1 subrouter, impersonation | setupRoutes | `routes.go` route table + server.go (kept helpers) |
| runAwareJobCreate (mesh vs user path) | method | `run_mesh.go`/server.go (kept) |
| Route registrations for job/agentsession/actions/session/share/terminal | setupRoutes bodies | `routes.go` table |
| authzMiddleware (pattern lookup → RequireSubjectAccess, no rule 403) | Server.authzMiddleware | server.go (kept) |

### Authz (`authz.go`)

| Behaviour | Old | New place |
|---|---|---|
| All 153 rules (method, pattern, resource, verb, subresource) — keep literal shape for check.py | RouteAuthzTable | `authz.go` (kept, unchanged entries) + `routes.go` references |
| routeAuthzIndex/LookupAuthzRule trailing slash normalization | helpers | authz.go (kept) |
| CheckSubjectAccessReview (nil→allow, SAR kubeadp.io) | fn | authz.go (kept) |
| RequireSubjectAccess (403 "Forbidden: missing permission <verb> on <res>[/<subres>] (kubeadp.io) in namespace <ns>") | fn | authz.go (kept) |

## Design (new form)

Modules, one responsibility each, small interfaces, dependencies one way, no bag of helpers, common code knows no kind by name. Four ideas from the task; the two most different kinds are Job and AgentSession.

```
run_kind.go     type Kind interface { Name(); List()...; Get()...; Create()...;
                Update()...; Patch()...; Delete()...; Access()...; Stop()...;
                ToResp()... }  -- what a run-kind states; Job and Session implement it.
                ObjectHandler is reused for CRUD of both kinds; the kind supplies Create/Update/Patch/Delete/Access and the list body; everything else is common.
job_object.go   Kind job: Name "Job", kind CRUD on Job CRD, jobToResponse
session_object.go Kind session: Name "AgentSession", CRUD on AgentSession, sessionToResponse
run_actions.go  one table of run actions:
                type action struct{ name; bodyFn func(...) any; call func(worker,...) error;
                                     answer func(w,resp); states []phase }
                one path: authz already done by route table → resolve worker → body check →
                call → record JobActionRequest → wait → answer. kind is a parameter.
run_stream.go   one stream module: export/diff/files/cat/report/log/events/todo/permissions
                for both kinds (job uses adp client jobID, session uses session calls).
run_session.go  session record proxy: GET session, session/messages (kind param).
run_share.go    one share handler: owner kind param; resolve/validate/info; update/delete.
run_terminal.go one terminal module: agent terminal (pod exec), session terminal + share
                terminal via shared dialAndBridgeSessionTerminal; isAllowedReadOnlyControlFrame,
                requireTerminalWrite, forwardPump shared.
run_worker.go   one worker resolver for both kinds: resolve object → agent URL (validateServerURL)
                → server-identity token → kubeadp.Client; callerIdentity; requireCommitAccess.
run_security.go job create security (checkRunJobOptions, authorizeRunJobStart, stampRunOrigin) reused.
run_convert.go  jobToResponse + sessionToResponse + settings/conditions (reused, kept as is).
run_mesh.go     ResolveMeshRun, WithMesh, runAwareJobCreate (kept).
routes.go       one route table: type route{method,path,handler,rule(method,pattern)};
                router and authzMiddleware are BOTH built from it; authz.go keeps the 153
                rule literals (check.py regex) and routes.go maps path→rule; a route with
                no rule is refused. server.go wires the table and keeps non-route parts.
authz.go        rules kept unchanged (literal shape for check.py); lookups kept.
```

### What one kind states

- `Name()` string
- `KindName()` for error texts
- CRUD: `Create(body) object`, `Update/Discard`, `Patch`, `Delete`, `Access`, `PermissionFor(rule)` (acts/streams wiring), `ToResp(obj) DTO` and list body.
- Actions/streams declare which table rows they may run, in which states.

### Dependencies

`routes.go → authz.go, run_*.go`; `run_actions.go → run_worker.go → (kubeadp, controller)`; `run_* → common.go`. Worker resolution and DTO conversion never know the concrete kind: the kind hands them the object→agent/jobID mapping.

### Line estimate (target ≤2900 for the slice)

| File | new (est.) |
|---|---|
| authz.go (kept, entries unchanged) | 364 |
| server.go (kept non-route parts) | 380 |
| routes.go (route table + router/authz bind) | 330 |
| run_kind.go (Kind interface) | 40 |
| job_object.go (Kind job) | 260 |
| session_object.go (Kind session) | 280 |
| run_actions.go (action table + record/wait) | 420 |
| run_stream.go (export/diff/files/cat/report/log/events/todo/perms) | 300 |
| run_session.go | 60 |
| run_share.go | 180 |
| run_terminal.go (agent + session + share bridge) | 300 |
| run_worker.go | 90 |
| run_security.go (reused job create security) | 110 |
| run_convert.go (DTOs, moved as-is) | 170 |
| run_mesh.go | 40 |
| **total** | **3324** |

Estimate 3324 > limit 2900 by ~424. The design must compress further before code:

- `routes.go`+`authz.go` merged: `authz.go` already holds rules; build the router table in `routes.go` by describing job/session routes once (~250) — saves ~80.
- `run_stream.go`: report/log/events/todo/permissions share one worker-call helper (data path "STATUS/JSON/SSE/plain") — ~230, saves 70.
- `run_actions.go`: the 14 actions become 3 rows + body map; action body types decoded by one generic decodeOptionalJSON[map] — ~330, saves 90.
- `run_terminal.go`: agent/session/share share dial+upgrade+pump — ~260, saves 40.
- Kind CRUD: Job and Session share UpdateAccess/Patch/Delete/Stop paths via ObjectHandler hooks — ~500 for both, saves 40.

**Revised estimate ≈ 2850 ≤ 2900.** The clean structure and the limit hold together at this estimate; if measured count exceeds during step 2, the values above (stream/action/terminal sharing) are the cut points before redesigning.
