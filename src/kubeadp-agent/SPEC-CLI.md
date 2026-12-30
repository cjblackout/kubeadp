# kubeadp-cli Specification (C0)

Status: Draft (Phases C0/C1)  
Scope: Unified CLI (`kubeadp-cli`) in the `kubeadp-agent` Rust crate, replacing `agent-run` and `kubeoc` at cutover (C7).

## DECIDE Items for Owner

1. **C7 Cutover Timing**: Single cutover (remove `agent-run` and `cmd/kubeoc` in the same release and update all instruction ConfigMaps/prompts) vs. one-build overlap with both binaries. Default: single cutover.
2. **Unshare Endpoint**: `POST /api/v1/namespaces/{namespace}/agents/{name}/share` exists in `internal/server/authz.go`. Should unshare use `DELETE /api/v1/namespaces/{namespace}/agents/{name}/share` or `POST .../unshare`?
3. **Auth Introspection Routes**: `kubeadp-cli auth whoami` and `auth status` need server endpoints (e.g. `GET /api/v1/auth/whoami` and `POST /api/v1/auth/rules` wrapping `SelfSubjectRulesReview`). Confirm route names.
4. **Operator Server API**: All `kubeadp-cli` commands now call the kubeadp server REST API directly (`/api/v1/namespaces/{ns}/jobs/...` and `/api/v1/namespaces/{ns}/agents/{name}/...`). See `docs/cli-reference.md` and `website/docs/user-guide/command-line.md` for the current CLI reference.

---

## 1. Command Map

Every feature is reachable through nested sub-menus. No top-level aliases.

### 1.1 Former `agent-run` Verbs -> `kubeadp-cli`

| `agent-run` verb | `kubeadp-cli` path | Plane |
|---|---|---|
| `start` | `kubeadp-cli job start` | Worker / Bridge |
| `status` | `kubeadp-cli job status` | Worker / Bridge |
| `log` | `kubeadp-cli job log` | Worker / Bridge |
| `tail` | `kubeadp-cli job tail` | Worker / Bridge |
| `watch` | `kubeadp-cli job watch` | Worker / Bridge |
| `diff` | `kubeadp-cli job diff` | Worker / Bridge |
| `list` | `kubeadp-cli job list` | Worker / Bridge |
| `clean` | `kubeadp-cli job clean` | Worker / Bridge |
| `kill` | `kubeadp-cli job kill` | Worker / Bridge |
| `retry` | `kubeadp-cli job retry` | Worker / Bridge |
| `wait` | `kubeadp-cli job wait` | Worker / Bridge |
| `result` | `kubeadp-cli job result` | Worker / Bridge |
| `review` | `kubeadp-cli job review` | Worker / Bridge |
| `commit` | `kubeadp-cli job commit` | Worker / Bridge |
| `files` | `kubeadp-cli job files` | Worker / Bridge |
| `cat` | `kubeadp-cli job cat` | Worker / Bridge |
| `discard` | `kubeadp-cli job discard` | Worker / Bridge |
| `export` | `kubeadp-cli job export` | Worker / Bridge |
| `interrupt` | `kubeadp-cli job interrupt` | Worker / Bridge |
| `pause` | `kubeadp-cli job pause` | Worker / Bridge |
| `message` | `kubeadp-cli job message` | Worker / Bridge |
| `fork` | `kubeadp-cli job fork` | Worker / Bridge |
| `compact` | `kubeadp-cli job compact` | Worker / Bridge |
| `revert` | `kubeadp-cli job revert` | Worker / Bridge |
| `todo` | `kubeadp-cli job todo` | Worker / Bridge |
| `quota` | `kubeadp-cli agent quota <agent>` | Cluster |
| `init` | `kubeadp-cli agent init <agent>` | Cluster |
| `projects` | `kubeadp-cli agent projects <agent>` | Cluster |
| `info` | `kubeadp-cli agent info <agent>` | Cluster |
| `models` | `kubeadp-cli agent models <agent>` | Cluster |
| `repair` | `kubeadp-cli agent repair <agent> --all` | Cluster |
| `gc` | `kubeadp-cli agent gc <agent>` | Cluster |
| `auth` | `kubeadp-cli agent auth <agent>` | Cluster |
| `jobset` | removed | — |

### 1.2 Former `kubeoc` Verbs -> `kubeadp-cli`

| `kubeoc` verb | `kubeadp-cli` path |
|---|---|
| `get <resource>` | `kubeadp-cli get <resource>` (`agents`, `jobs`, `cronjobs`, `agenttemplates`, `agentsessions`, `teams`) |
| `describe <resource>` | `kubeadp-cli describe <resource>` |
| `agent attach|suspend|resume|share|unshare|quota` | `kubeadp-cli agent <verb>` |
| `job stop|logs` | `kubeadp-cli job stop|logs` |
| `cronjob trigger|suspend|resume` | `kubeadp-cli cronjob <verb>` |
| `team ls|describe` | `kubeadp-cli team <verb>` |
| `session ls|get|start|stop|restart|logs|attach` | `kubeadp-cli session <verb>` |
| `quota` | `kubeadp-cli agent quota|quota-refresh <agent>` |

### 1.3 New Top-Level Menus

- `kubeadp-cli auth <login|logout|status|token|whoami>` (operator authentication)
- `kubeadp-cli config <use-context|set-context|view>` (context management)
- `kubeadp-cli completion <bash|zsh|fish|powershell>`
- `kubeadp-cli version`

---

## 2. Auth Model

- **One authority**: The operator server (`internal/server`) authenticates every caller (Kubernetes `TokenReview` or OIDC ID token) and authorizes via `SubjectAccessReview` (impersonation).
- **Callers**:
  - **Human operators**: `kubeadp-cli auth login` (OIDC device-code flow, stored in OS keyring or `0600` file under `~/.config/kubeadp`), or `--token` / `KUBEADP_TOKEN` / kubeconfig token or `ExecCredential` plugin (`KUBEADP_KUBECONFIG`, `KUBECONFIG`, `--context`).
  - **Agents / Sessions in pods**: Projected `ServiceAccount` token with audience `kubeadp-server` at `KUBEADP_TOKEN_FILE` (outside job sandbox visibility).
  - **Runs (jobs / sessions)**: No options needed — the daemon exports `KUBEADP_SERVER`, `KUBEADP_NAMESPACE` and `KUBEADP_TOKEN_FILE` (the run's own server token, audience `kubeadp-server`, from its private access directory). The run acts as its own account, never as the Agent. With granted `spec.access` the run's kubeconfig (`KUBECONFIG`, `tokenFile`) additionally gives kubectl access to the Kubernetes API.
  - **Automation (CI/cron)**: `KUBEADP_TOKEN` from `kubectl create token --audience kubeadp-server`.
  - **Auth disabled (`server.auth.enabled=false`)**: No credential sent; prints a warning on every call.
  - **Server-only**: `kubeadp-cli` talks exclusively to the kubeadp server REST API using the caller's credentials (`--token`, `KUBEADP_TOKEN`, `KUBEADP_TOKEN_FILE`, or kubeconfig).
- **Credential resolution order**:
  1. `--token`
  2. `KUBEADP_TOKEN`
  3. `KUBEADP_TOKEN_FILE`
  4. Stored OIDC login for active context
  5. Kubeconfig user credential: literal `token`, then `tokenFile` (the per-run credential of a run with `spec.access`; a missing or empty file fails closed), then an `exec` plugin
  6. None (only valid if server auth is disabled)
- **Security**: Tokens are never printed or logged (redacted in `--verbose`); files are created `0600`; a `401` triggers one silent refresh before failing.

---

## 3. Config File & Environment

- **Config path**: `~/.config/kubeadp/config.toml` (override via `KUBEADP_CLI_CONFIG`).
- **Context fields**: `server` (URL), `namespace` (default namespace), `ca_bundle` (path), `auth_method` (`oidc` | `token` | `kubeconfig`).
- **Environment variables**:
  - `KUBEADP_SERVER` (operator/server URL; direct worker access has been removed).
  - `KUBEADP_NAMESPACE` (target namespace; `--namespace`).
  - `KUBEADP_TOKEN`, `KUBEADP_TOKEN_FILE`, `KUBEADP_API_TOKEN_FILE`, `KUBEADP_KUBECONFIG`.

---

## 4. Output Rules

- **Worker plane**: `--json` flag and all existing text/JSON/error shapes and exit codes are preserved unchanged.
- **Cluster plane**:
  - `get` / `describe`: kubectl-like tables, `-o json|yaml|wide|name`, `--watch` for `get`.
  - Colored status only when stdout is a TTY.
  - Exit codes: `0` ok, `1` error, `2` usage, `3` not found, `4` denied, `5` conflict.

---

## 5. Server REST Gap List

Checked against `internal/server/authz.go` (`RouteAuthzTable`):

**Already present in `RouteAuthzTable`**:
- `agents`: list/get/create/delete, `share` (`POST`), `terminal` (`GET`), `quota` (`GET`), `quota/refresh` (`POST`), `worker/{info,capabilities,models,logs,quota,projects,jobs,auth/*,gc,init,jobs/repair,jobsets/{id}/end}`.
- `jobs`: list/create/get/delete, `stop`, `logs`, `job-log`, `events`, `todo`, `diff`, `files`, `cat`, `export`, `retry`, `kill`, `commit`, `discard`, `clean`, `review`, `message`, `interrupt`, `pause`, `resume`, `unrevert`, `compact`, `fork`, `revert`, `quota-override`.
- `cronjobs`: list/create/get/update/delete, `suspend`, `resume`, `trigger`, `history`.
- `agenttemplates`: list/create/get/update/delete.
- `agentsessions`: list/create/get/delete, `start`, `stop`, `restart`, `log`, `message`, `terminal`.
- `teams`: `GET /api/v1/namespaces/{namespace}/teams/` and `teams/{group}`.

**Missing / Gaps to close**:
1. `DELETE /api/v1/namespaces/{namespace}/agents/{name}/share` (or `POST .../unshare`) for `kubeadp-cli agent unshare`.
2. `GET /api/v1/auth/whoami` and `POST /api/v1/auth/rules` (`SelfSubjectRulesReview`) for `kubeadp-cli auth whoami|status`.
3. `POST /api/v1/namespaces/{namespace}/agents/{name}/worker/jobs` (start worker job via operator proxy).
4. `GET /api/v1/namespaces/{namespace}/jobs/{name}/result` and `wait` / `watch` stream endpoints for `kubeadp-cli job result|wait|watch` through operator proxy.
