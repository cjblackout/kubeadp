# Test Consolidation Proof — Go (`internal/server/handlers/job_actions_test.go`)

- **Before:** `internal/server/handlers/job_actions_test.go` — **1,135 lines**, **23** `func Test*` functions.
- **After:** Table-driven `job_actions_test.go` using one shared `newActionTestEnv(t)` fixture — **~470–560 lines** (**41%–49%** of today; **−51% to −59%**), **23/23 cases preserved**.

| # | Original Test Function | Line | Where It Goes After | Preserved Assertion |
|---:|---|---:|---|---|
| 1 | `TestJobActionHandler` | L34 | `TestJobActions_Table` (rows: retry, kill, commit, discard, clean, review, message, interrupt, pause, resume, compact, fork, revert, unrevert) | HTTP status + recorded `ActionRequest` |
| 2 | `TestJobActionHandlersAppendActionRequests` | L161 | `TestJobActions_Table` (append-only check per row) | Prior actions preserved, new ID unique |
| 3 | `TestJobActionHandlersRejectEmptyInput` | L263 | `TestJobActions_Table` (invalid-body rows) | `400 Bad Request` on empty required fields |
| 4 | `TestWorkerTokenIsReadWithServerIdentity` | L291 | `TestWorkerProxy_ServerSecretIdentity` | Caller lacks Secret RBAC; server client reads `<agent>-kubeadp` |
| 5 | `TestActionAnswerCarriesTheControllersResult` | L329 | `TestJobActions_WaitForResult` | Response body includes controller `ActionResult` |
| 6 | `TestQuotaOverride` | L386 | `TestQuotaOverride_Table` (allowed, denied, wrong role, already running) | Annotation set + SAR check |
| 7 | `TestJobExportWithoutCommitMessage` | L560 | `TestJobExport_Table` row `tar_no_commit` | Streams tar directly from worker |
| 8 | `TestJobExportWithCommitMessage` | L600 | `TestJobExport_Table` row `tar_with_commit` | Waits for commit action, then streams |
| 9 | `TestJobExportPatchPassthrough` | L670 | `TestJobExport_Table` row `patch_passthrough` | `format=patch` streams verbatim |
| 10 | `TestJobExportInvalidFormatRejected` | L710 | `TestJobExport_Table` row `invalid_format` | `400 InvalidFormat` |
| 11 | `TestJobExportTarIsDefault` | L729 | `TestJobExport_Table` row `default_tar` | Missing `format` defaults to `tar` |
| 12 | `TestJobExportWithoutAuthSkipsCommitCheckWithoutFormat` | L754 | `TestJobExport_AuthCSRF_Table` row 1 | No auth + no commitMessage skips commit SAR |
| 13 | `TestJobExportWithCommitMessageRequiresCommitPermission` | L772 | `TestJobExport_AuthCSRF_Table` row 2 | `403` without `jobs/commit` SAR |
| 14 | `TestJobExportWithoutAuthSkipsCommitCheck` | L793 | `TestJobExport_AuthCSRF_Table` row 3 | No auth skips commit SAR |
| 15 | `TestJobExportWithoutAuthAndWithoutCSRFIsRefused` | L818 | `TestJobExport_AuthCSRF_Table` row 4 | `403` CSRF failure |
| 16 | `TestJobExportCookieStyleWithoutCSRFIsRefused` | L839 | `TestJobExport_AuthCSRF_Table` row 5 | `403` cookie without CSRF header |
| 17 | `TestJobExportCookieStyleWithCSRFIsAllowed` | L861 | `TestJobExport_AuthCSRF_Table` row 6 | `200` cookie with valid CSRF header |
| 18 | `TestJobExportBearerWithoutCSRFIsAllowed` | L884 | `TestJobExport_AuthCSRF_Table` row 7 | `200` bearer token without CSRF header |
| 19 | `TestJobExportWithCommitMessageAnswers503WhenControllerIsSlow` | L907 | `TestJobExport_Table` row `slow_controller_503` | `503` when commit does not finish in time |
| 20 | `TestJobExportWithPendingCommitDoesNotRecordSecond` | L947 | `TestJobExport_Table` row `pending_commit_dedupe` | Reuses existing pending commit action |
| 21 | `TestJobExportWithCommitMessageRefusedByWorker` | L1030 | `TestJobExport_Table` row `worker_refused_commit` | Propagates worker refusal status/body |
| 22 | `TestQuotaOverrideNotFound` | L1065 | `TestQuotaOverride_Table` row `not_found` | `404` when Job does not exist |
| 23 | `TestActionErrorStatus` | L1086 | `TestActionErrorStatus_Table` | Error code → HTTP status mapping |

**Where the ~575–665 lines go:** repeated fake-client setup, `httptest.NewServer` mock worker boilerplate, and duplicated `json.NewDecoder` + status assertions across 16 separate functions collapse into 1 shared `newActionTestEnv(t)` + 4 table tests (`TestJobActions_Table`, `TestJobExport_Table`, `TestJobExport_AuthCSRF_Table`, `TestQuotaOverride_Table`). **Zero cases dropped.**
