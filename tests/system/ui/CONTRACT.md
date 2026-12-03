# J1 fixture contract (dashboard suite)

This suite does **not** create its own fixtures. It consumes the J1 job
produced by the journey layer (built in parallel under `tests/system/` core).
This file is the binding contract between the two halves. The core job must
guarantee every item below before the dashboard Job is allowed to run.

## 1. Namespace & identities

- Test namespace: `kubeadp-ui-test` (env `TEST_NAMESPACE`; overridable).
- Agent: `j1-agent` in `TEST_NAMESPACE`, `status.phase: ready`, with a worker
  pod whose container is running. The dashboard suite finds that pod via the
  pod label `kubeadp.io/job=<job-name>` (owner of the job) — see §5.
- ServiceAccount for the dashboard runner: `kubeadp-ui-runner` in
  `TEST_NAMESPACE`, bound by the Role/RoleBinding in `manifests/`.

## 2. Job fixture

A `Job` resource named `j1-job` (env `J1_JOB_NAME`, overridable) in
`TEST_NAMESPACE`, phase `Completed`, worker status `done`, created by the
journey with the **scripted mock engine** (the model is scripted, so its
result text, files, diff, todos and log are deterministic and known).

Spec fields the suite reads from the CR (independent of the API):

| field | expected |
|---|---|
| `metadata.name` | `j1-job` |
| `metadata.namespace` | `TEST_NAMESPACE` |
| `spec.description` | `J1_JOB_DESCRIPTION` (default `j1 journey job`), verbatim |
| `spec.agentRef.name` | `j1-agent` |
| `status.phase` | `Completed` |
| `status.jobId` | non-empty, echoed by the API as `jobId` |
| `status.worker.status` | `done` |
| `status.worker.engine` / `.model` | values listed in the fixture manifest |
| `status.podName` | the agent worker pod name |
| `status.duration` | non-empty, shown by the dashboard |
| `status.result` (or `status.worker.result`) | the scripted result text, verbatim |

## 3. Fixture manifest (ground truth)

The core job writes a JSON file the dashboard suite mounts at
`$FIXTURE_FILE` (default `/work/fixture/j1.json`). This file is the
**independent source of truth** for every deterministic value the dashboard
displays. Schema:

```json
{
  "schema": "kubeadp-j1-fixture/v1",
  "namespace": "kubeadp-ui-test",
  "agent": { "name": "j1-agent", "engine": "mock", "model": "mock-j1" },
  "job": { "name": "j1-job", "description": "j1 journey job" },
  "phase": "Completed",
  "worker": {
    "status": "done",
    "engine": "mock",
    "model": "mock-j1",
    "branch": "j1/job-branch",
    "commit": "0123456789abcdef",
    "usage": { "input": 120, "output": 80, "cache": 10, "reasoning": 0 },
    "cost": 0.0042,
    "result": "Done. Created hello.txt and edited app.txt.",
    "commits": ["0123456789abcdef", "abcdef0123456789"]
  },
  "files": [
    { "path": "hello.txt", "content": "hello j1\n" },
    { "path": "app.txt", "content": "line one\nline two edited\n" }
  ],
  "diff": {
    "stat": { "files": 2, "additions": 3, "deletions": 1 },
    "text": "diff --git a/hello.txt b/hello.txt\nnew file mode 100644\nindex 0000000..1234567\n--- /dev/null\n+++ b/hello.txt\n@@ -0,0 +1 @@\n+hello j1\ndiff --git a/app.txt b/app.txt\nindex 1111111..2222222 100644\n--- a/app.txt\n+++ b/app.txt\n@@ -1,2 +1,3 @@\n line one\n-line two\n+line two edited\n+line three"
  },
  "todos": [
    { "content": "create hello.txt", "status": "completed" },
    { "content": "edit app.txt", "status": "completed" }
  ],
  "log": "j1-log-start\nwrote hello.txt\nedited app.txt\nj1-log-end\n"
}
```

Rules for the manifest:

- `worker.result` is compared **verbatim** against the dashboard result
  `<pre>` and the API `worker.result`.
- `diff.text` is the exact unified diff the worker produced; the dashboard
  diff tab must render it line-for-line (the suite compares normalized text,
  ignoring the leading +/- marker classes which are presentational).
- `diff.stat` must equal the API `worker.diff` `{files, additions,
  deletions}` triple; the dashboard's stat summary (checkbox on the diff tab)
  must show the same numbers.
- `files` is the authoritative file list + content at the worktree root.
  The dashboard files tab must list exactly these entries (plus directories
  if any) and `cat`ing any file must equal `content` byte-for-byte.
- `todos` order and content are authoritative for the todo tab.
- `log` is the authoritative log body; the dashboard logs tab must show every
  line of it in order.

The journey MUST also leave the worktree on the agent pod at the path the
agent uses (default `/workspace`) so the suite can `kubectl exec` into the
agent pod and compare the **filesystem** as an independent third source:

- `<worktree>/hello.txt` content == `files[0].content`
- `<worktree>/app.txt` content == `files[1].content`

## 4. Actions the journey pre-validates

The dashboard suite *exercises* these actions through the UI and verifies
their effect via REST + kubectl. The journey guarantees the fixture is in a
state where each is legal at the moment the suite runs:

| action | pre-condition | expected durable effect |
|---|---|---|
| Commit | worktree has uncommitted changes | new commit appears; `status.worker.commit` changes or `commits[]` grows |
| Discard | untracked/unstaged changes exist | worktree file(s) removed/reverted on the agent pod |
| Review | job has a diff | action request recorded with type `review`, state `done` |
| Retry (message) | job `Completed` | `status.actions`/`actionRequests` gains a `retry` entry; job phase leaves `Completed` toward `Running`/`Queued` |
| Export tar.gz | worker bound | archive downloads; contains at least `hello.txt` with the manifest content |
| Kill | (only if re-run while Running) | phase `Failed`/condition `Stopped`, worker `killed` |
| Delete | suite-created jobs only | CR gone from the cluster (404 on GET, absent in `kubectl get`) |

The suite **never** deletes `j1-job` itself (the journey owns teardown).
Any job the suite creates via the form is prefixed `j1-ui-` and deleted by
the suite at the end of its spec.

## 5. Discovery the dashboard suite performs itself

- Agent worker pod: `kubectl -n $TEST_NAMESPACE get pods -l
  kubeadp.io/job=$J1_JOB_NAME -o json` → the single pod owned by the job.
  Worktree path inside that pod: `J1_WORKTREE` env, default `/workspace`.
- Job CR: `kubectl -n $TEST_NAMESPACE get job.kubeadp.io $J1_JOB_NAME -o json`.
- Agent CR: `kubectl -n $TEST_NAMESPACE get agent.kubeadp.io j1-agent -o json`.

## 6. Environment

| var | meaning |
|---|---|
| `TEST_NAMESPACE` | namespace of the fixture (default `kubeadp-ui-test`) |
| `KUBADP_SERVER_URL` | base URL of the real kubeadp server (in-cluster: `http://kubeadp-server.<ns>.svc:8080`) |
| `TOKEN` | bearer token of the `kubeadp-ui-runner` ServiceAccount |
| `FIXTURE_FILE` | path to the J1 fixture manifest (default `/work/fixture/j1.json`) |
| `J1_JOB_NAME` | job name (default `j1-job`) |
| `J1_AGENT_NAME` | agent name (default `j1-agent`) |
| `J1_WORKTREE` | worktree path in the agent pod (default `/workspace`) |
| `BASE_URL` | what the **browser** points at (Playwright `baseURL`); equals `KUBADP_SERVER_URL` when the browser and the server share a network, else a port-forward/proxy |
| `SELF_PROOF` | set to `1` by `run.sh --self-proof` to force stub mode |

## 7. RBAC (manifests/ui-runner-rbac.yaml)

The `kubeadp-ui-runner` ServiceAccount needs, in `TEST_NAMESPACE`:

- `get, list, watch` on `jobs.kubeadp.io`, `agents.kubeadp.io`
- `get` on `pods`, `pods/log`
- `create` on `pods/exec`
- `get, list` on `events`
- `get, delete` on `jobs.kubeadp.io` **limited to names matching `j1-ui-*`**
  (enforced by the suite code, not by RBAC — the Role grants delete on
  `jobs.kubeadp.io` and the suite self-restrains; the journey may add an
  OPA/Kyverno gate if it wants the restriction in the cluster)

## 8. Cross-project restore hook

The suite runs on **four** Playwright projects (desktop/mobile × light/dark)
in one `run.sh` invocation, single worker, no retries. Case `05-j1-actions`
ends by **killing** `j1-job` (to exercise the kill path), which destroys the
fixture for every project that runs afterwards. So the journey must provide
a way to re-establish the fixture.

- `J1_RESTORE_CMD` (env): a shell command the core job sets that restores the
  J1 fixture to its canonical state — `j1-job` back to phase `Completed`,
  worker status `done`, worktree files and diff intact, `j1-agent` ready.
  `run.sh` runs **all four projects** when it is set.
- When `J1_RESTORE_CMD` is **unset**, `run.sh` runs **only the
  desktop-light project** (the actions spec still kills the job, but there is
  nothing after it that needs it). In this mode `run.sh` exports
  `RUN_SINGLE_PROJECT=1`.
- The dashboard suite always runs `tests/00-restore.spec.js` first within
  each project. It (a) executes `J1_RESTORE_CMD` when set, then (b) asserts
  via the REST API that `j1-job` is `Completed`/`done` before any other case
   in that project proceeds. If `J1_RESTORE_CMD` is unset, this spec requires
   `RUN_SINGLE_PROJECT=1` and then only performs the REST readiness assert.
   In self-proof mode `run.sh` sets `RUN_SINGLE_PROJECT=1` and no restore
   command, so the spec performs the same REST readiness assert against the
   stub; the stub's job is well-formed but wrong, so the assert fails on a
   labeled comparison.

This is a contract because the restore command is owned by the journey/core
half, not by this dashboard suite. The suite only *consumes* it and
*validates* its result.
