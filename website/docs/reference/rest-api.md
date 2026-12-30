# REST API

Reference for every route of the kubeadp server REST API, generated from the route authorization table in `internal/server/authz.go`. Every route requires the listed permission on `kubeadp.io` resources (checked with a SubjectAccessReview; the server acts as the caller).

## jobs

| Method | Path | Permission |
|---|---|---|
| GET | `/api/v1/jobs` | `list` on `jobs` |
| GET | `/api/v1/namespaces` | `list` on `jobs` |
| GET | `/api/v1/namespaces/{namespace}/jobs/` | `list` on `jobs` |
| GET | `/api/v1/namespaces/{namespace}/jobs/{name}` | `get` on `jobs` |
| GET | `/api/v1/namespaces/{namespace}/jobs/{name}/cat` | `get` on `jobs` (subresource `files`) |
| GET | `/api/v1/namespaces/{namespace}/jobs/{name}/diff` | `get` on `jobs` (subresource `diff`) |
| GET | `/api/v1/namespaces/{namespace}/jobs/{name}/events` | `get` on `jobs` (subresource `events`) |
| GET | `/api/v1/namespaces/{namespace}/jobs/{name}/export` | `get` on `jobs` (subresource `export`) |
| GET | `/api/v1/namespaces/{namespace}/jobs/{name}/files` | `get` on `jobs` (subresource `files`) |
| GET | `/api/v1/namespaces/{namespace}/jobs/{name}/job-log` | `get` on `jobs` (subresource `logs`) |
| GET | `/api/v1/namespaces/{namespace}/jobs/{name}/logs` | `get` on `jobs` (subresource `logs`) |
| GET | `/api/v1/namespaces/{namespace}/jobs/{name}/permissions` | `get` on `jobs` (subresource `permissions`) |
| GET | `/api/v1/namespaces/{namespace}/jobs/{name}/quota-override/right` | `get` on `jobs` |
| GET | `/api/v1/namespaces/{namespace}/jobs/{name}/report` | `get` on `jobs` (subresource `logs`) |
| GET | `/api/v1/namespaces/{namespace}/jobs/{name}/session` | `get` on `jobs` (subresource `session`) |
| GET | `/api/v1/namespaces/{namespace}/jobs/{name}/session/messages` | `get` on `jobs` (subresource `session`) |
| GET | `/api/v1/namespaces/{namespace}/jobs/{name}/todo` | `get` on `jobs` (subresource `todo`) |
| POST | `/api/v1/namespaces/{namespace}/jobs/` | `create` on `jobs` |
| POST | `/api/v1/namespaces/{namespace}/jobs/name-preview` | `create` on `jobs` |
| POST | `/api/v1/namespaces/{namespace}/jobs/{name}/clean` | `update` on `jobs` (subresource `clean`) |
| POST | `/api/v1/namespaces/{namespace}/jobs/{name}/commit` | `update` on `jobs` (subresource `commit`) |
| POST | `/api/v1/namespaces/{namespace}/jobs/{name}/compact` | `update` on `jobs` (subresource `compact`) |
| POST | `/api/v1/namespaces/{namespace}/jobs/{name}/discard` | `update` on `jobs` (subresource `discard`) |
| POST | `/api/v1/namespaces/{namespace}/jobs/{name}/fork` | `update` on `jobs` (subresource `fork`) |
| POST | `/api/v1/namespaces/{namespace}/jobs/{name}/interrupt` | `update` on `jobs` (subresource `interrupt`) |
| POST | `/api/v1/namespaces/{namespace}/jobs/{name}/kill` | `update` on `jobs` (subresource `kill`) |
| POST | `/api/v1/namespaces/{namespace}/jobs/{name}/message` | `update` on `jobs` (subresource `message`) |
| POST | `/api/v1/namespaces/{namespace}/jobs/{name}/pause` | `update` on `jobs` (subresource `pause`) |
| POST | `/api/v1/namespaces/{namespace}/jobs/{name}/quota-override` | `update` on `jobs` (subresource `quota-override`) |
| POST | `/api/v1/namespaces/{namespace}/jobs/{name}/resume` | `update` on `jobs` (subresource `resume`) |
| POST | `/api/v1/namespaces/{namespace}/jobs/{name}/retry` | `update` on `jobs` (subresource `retry`) |
| POST | `/api/v1/namespaces/{namespace}/jobs/{name}/revert` | `update` on `jobs` (subresource `revert`) |
| POST | `/api/v1/namespaces/{namespace}/jobs/{name}/review` | `update` on `jobs` (subresource `review`) |
| POST | `/api/v1/namespaces/{namespace}/jobs/{name}/stop` | `update` on `jobs` (subresource `stop`) |
| POST | `/api/v1/namespaces/{namespace}/jobs/{name}/unrevert` | `update` on `jobs` (subresource `unrevert`) |
| PUT | `/api/v1/namespaces/{namespace}/jobs/{name}/access` | `update` on `jobs` |
| PATCH | `/api/v1/namespaces/{namespace}/jobs/{name}` | `update` on `jobs` |
| DELETE | `/api/v1/namespaces/{namespace}/jobs/{name}` | `delete` on `jobs` |
## cronjobs

| Method | Path | Permission |
|---|---|---|
| GET | `/api/v1/cronjobs` | `list` on `cronjobs` |
| GET | `/api/v1/namespaces/{namespace}/cronjobs/` | `list` on `cronjobs` |
| GET | `/api/v1/namespaces/{namespace}/cronjobs/{name}` | `get` on `cronjobs` |
| GET | `/api/v1/namespaces/{namespace}/cronjobs/{name}/history` | `get` on `cronjobs` |
| POST | `/api/v1/namespaces/{namespace}/cronjobs/` | `create` on `cronjobs` |
| POST | `/api/v1/namespaces/{namespace}/cronjobs/{name}/resume` | `update` on `cronjobs` |
| POST | `/api/v1/namespaces/{namespace}/cronjobs/{name}/suspend` | `update` on `cronjobs` |
| POST | `/api/v1/namespaces/{namespace}/cronjobs/{name}/trigger` | `create` on `cronjobs` (subresource `trigger`) |
| PUT | `/api/v1/namespaces/{namespace}/cronjobs/{name}` | `update` on `cronjobs` |
| PATCH | `/api/v1/namespaces/{namespace}/cronjobs/{name}` | `update` on `cronjobs` |
| DELETE | `/api/v1/namespaces/{namespace}/cronjobs/{name}` | `delete` on `cronjobs` |
## agenttemplates

| Method | Path | Permission |
|---|---|---|
| GET | `/api/v1/agenttemplates` | `list` on `agenttemplates` |
| GET | `/api/v1/namespaces/{namespace}/agenttemplates/` | `list` on `agenttemplates` |
| GET | `/api/v1/namespaces/{namespace}/agenttemplates/{name}` | `get` on `agenttemplates` |
| POST | `/api/v1/namespaces/{namespace}/agenttemplates/` | `create` on `agenttemplates` |
| PUT | `/api/v1/namespaces/{namespace}/agenttemplates/{name}` | `update` on `agenttemplates` |
| PATCH | `/api/v1/namespaces/{namespace}/agenttemplates/{name}` | `update` on `agenttemplates` |
| DELETE | `/api/v1/namespaces/{namespace}/agenttemplates/{name}` | `delete` on `agenttemplates` |
## agentsessions

| Method | Path | Permission |
|---|---|---|
| GET | `/api/v1/agentsessions` | `list` on `agentsessions` |
| GET | `/api/v1/namespaces/{namespace}/agentsessions/` | `list` on `agentsessions` |
| GET | `/api/v1/namespaces/{namespace}/agentsessions/{name}` | `get` on `agentsessions` |
| GET | `/api/v1/namespaces/{namespace}/agentsessions/{name}/cat` | `get` on `agentsessions` (subresource `files`) |
| GET | `/api/v1/namespaces/{namespace}/agentsessions/{name}/files` | `get` on `agentsessions` (subresource `files`) |
| GET | `/api/v1/namespaces/{namespace}/agentsessions/{name}/log` | `get` on `agentsessions` (subresource `logs`) |
| GET | `/api/v1/namespaces/{namespace}/agentsessions/{name}/share` | `get` on `agentsessions` (subresource `share`) |
| GET | `/api/v1/namespaces/{namespace}/agentsessions/{name}/terminal` | `get` on `agentsessions` (subresource `terminal`) |
| POST | `/api/v1/namespaces/{namespace}/agentsessions/` | `create` on `agentsessions` |
| POST | `/api/v1/namespaces/{namespace}/agentsessions/name-preview` | `create` on `agentsessions` |
| POST | `/api/v1/namespaces/{namespace}/agentsessions/{name}/message` | `update` on `agentsessions` (subresource `input`) |
| POST | `/api/v1/namespaces/{namespace}/agentsessions/{name}/restart` | `update` on `agentsessions` (returns `202 Accepted` with `phase: "Restarting"` for async agents, `200 OK` for older agents; `409` while a restart is in progress) |
| POST | `/api/v1/namespaces/{namespace}/agentsessions/{name}/share` | `update` on `agentsessions` (subresource `share`) |
| POST | `/api/v1/namespaces/{namespace}/agentsessions/{name}/start` | `update` on `agentsessions` |
| POST | `/api/v1/namespaces/{namespace}/agentsessions/{name}/stop` | `update` on `agentsessions` |
| PUT | `/api/v1/namespaces/{namespace}/agentsessions/{name}/access` | `update` on `agentsessions` |
| PATCH | `/api/v1/namespaces/{namespace}/agentsessions/{name}` | `update` on `agentsessions` |
| DELETE | `/api/v1/namespaces/{namespace}/agentsessions/{name}` | `delete` on `agentsessions` |
| DELETE | `/api/v1/namespaces/{namespace}/agentsessions/{name}/share` | `update` on `agentsessions` (subresource `share`) |
## agents

| Method | Path | Permission |
|---|---|---|
| GET | `/api/v1/a2a/v1/audit` | `get` on `agents` (subresource `a2a/audit`) |
| GET | `/api/v1/a2a/v1/directory` | `list` on `agents` |
| GET | `/api/v1/agents` | `list` on `agents` |
| GET | `/api/v1/namespaces/{namespace}/agents/` | `list` on `agents` |
| GET | `/api/v1/namespaces/{namespace}/agents/{name}` | `get` on `agents` |
| GET | `/api/v1/namespaces/{namespace}/agents/{name}/pods` | `get` on `agents` (subresource `pods`) |
| GET | `/api/v1/namespaces/{namespace}/agents/{name}/pods/{pod}/logs` | `get` on `agents` (subresource `pods/log`) |
| GET | `/api/v1/namespaces/{namespace}/agents/{name}/quota` | `get` on `agents` (subresource `quota`) |
| GET | `/api/v1/namespaces/{namespace}/agents/{name}/terminal` | `create` on `agents` (subresource `terminal`) |
| GET | `/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/methods` | `get` on `agents` (subresource `worker/auth`) |
| GET | `/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/status` | `get` on `agents` (subresource `worker/auth`) |
| GET | `/api/v1/namespaces/{namespace}/agents/{name}/worker/capabilities` | `get` on `agents` (subresource `worker/capabilities`) |
| GET | `/api/v1/namespaces/{namespace}/agents/{name}/worker/info` | `get` on `agents` (subresource `worker/info`) |
| GET | `/api/v1/namespaces/{namespace}/agents/{name}/worker/jobs` | `get` on `agents` (subresource `worker/jobs`) |
| GET | `/api/v1/namespaces/{namespace}/agents/{name}/worker/models` | `get` on `agents` (subresource `worker/models`) |
| GET | `/api/v1/namespaces/{namespace}/agents/{name}/worker/projects` | `get` on `agents` (subresource `worker/projects`) |
| GET | `/api/v1/namespaces/{namespace}/agents/{name}/worker/quota` | `get` on `agents` (subresource `worker/quota`) |
| GET | `/api/v1/namespaces/{namespace}/references/{kind}` | `list` on `agents` |
| GET | `/api/v1/namespaces/{namespace}/references/{kind}/{name}/keys` | `list` on `agents` |
| GET | `/api/v1/namespaces/{namespace}/storageclasses` | `create` on `agents` |
| GET | `/api/v1/namespaces/{namespace}/teams/` | `list` on `agents` (subresource `teams`) |
| GET | `/api/v1/namespaces/{namespace}/teams/{group}` | `get` on `agents` (subresource `teams`) |
| GET | `/api/v1/schemas/{kind}` | `list` on `agents` |
| POST | `/api/v1/namespaces/{namespace}/agents/` | `create` on `agents` |
| POST | `/api/v1/namespaces/{namespace}/agents/{name}/quota/refresh` | `update` on `agents` (subresource `quota`) |
| POST | `/api/v1/namespaces/{namespace}/agents/{name}/resume` | `update` on `agents` |
| POST | `/api/v1/namespaces/{namespace}/agents/{name}/suspend` | `update` on `agents` |
| POST | `/api/v1/namespaces/{namespace}/agents/{name}/update-now` | `update` on `agents` |
| POST | `/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/cancel` | `update` on `agents` (subresource `worker/auth`) |
| POST | `/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/code` | `update` on `agents` (subresource `worker/auth`) |
| POST | `/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/start` | `update` on `agents` (subresource `worker/auth`) |
| POST | `/api/v1/namespaces/{namespace}/agents/{name}/worker/gc` | `update` on `agents` (subresource `worker/maintenance`) |
| POST | `/api/v1/namespaces/{namespace}/agents/{name}/worker/init` | `update` on `agents` (subresource `worker/maintenance`) |
| POST | `/api/v1/namespaces/{namespace}/agents/{name}/worker/jobs` | `update` on `agents` (subresource `worker/jobs`) |
| POST | `/api/v1/namespaces/{namespace}/agents/{name}/worker/jobs/repair` | `update` on `agents` (subresource `worker/jobs`) |
| PUT | `/api/v1/namespaces/{namespace}/agents/{name}` | `update` on `agents` |
| PUT | `/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/credentials` | `update` on `agents` (subresource `worker/auth`) |
| PATCH | `/api/v1/namespaces/{namespace}/agents/{name}` | `update` on `agents` |
| DELETE | `/api/v1/namespaces/{namespace}/agents/{name}` | `delete` on `agents` |
| DELETE | `/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/credentials/{provider}` | `update` on `agents` (subresource `worker/auth`) |
## kubeadpconfigs

| Method | Path | Permission |
|---|---|---|
| GET | `/api/v1/config` | `get` on `kubeadpconfigs` |
| GET | `/api/v1/system/logs` | `get` on `kubeadpconfigs` (subresource `logs`) |
| GET | `/api/v1/system/logs/{pod}` | `get` on `kubeadpconfigs` (subresource `logs`) |
| PUT | `/api/v1/config` | `update` on `kubeadpconfigs` |
| PATCH | `/api/v1/config` | `update` on `kubeadpconfigs` |
## projects

| Method | Path | Permission |
|---|---|---|
| GET | `/api/v1/namespaces/{namespace}/projects` | `list` on `projects` |
| GET | `/api/v1/namespaces/{namespace}/projects/{name}` | `get` on `projects` |
| GET | `/api/v1/namespaces/{namespace}/projects/{name}/contexts/{context}` | `get` on `projects` (subresource `contexts`) |
| GET | `/api/v1/namespaces/{namespace}/projects/{name}/repos/{repo}/branches` | `get` on `projects` |
| POST | `/api/v1/namespaces/{namespace}/projects` | `create` on `projects` |
| PUT | `/api/v1/namespaces/{namespace}/projects/{name}` | `update` on `projects` |
| PATCH | `/api/v1/namespaces/{namespace}/projects/{name}` | `update` on `projects` |
| DELETE | `/api/v1/namespaces/{namespace}/projects/{name}` | `delete` on `projects` |
## teams

| Method | Path | Permission |
|---|---|---|
| POST | `/api/v1/namespaces/{namespace}/teams` | `create` on `teams` |
| POST | `/api/v1/namespaces/{namespace}/teams/{group}/members/{agent}/move` | `update` on `teams` |
| PUT | `/api/v1/namespaces/{namespace}/teams/{group}` | `update` on `teams` |
| DELETE | `/api/v1/namespaces/{namespace}/teams/{group}` | `delete` on `teams` |
## a2apolicies

| Method | Path | Permission |
|---|---|---|
| GET | `/api/v1/namespaces/{namespace}/a2a/can-message` | `get` on `a2apolicies` |
| GET | `/api/v1/namespaces/{namespace}/a2apolicies/` | `list` on `a2apolicies` |
| GET | `/api/v1/namespaces/{namespace}/a2apolicies/{name}` | `get` on `a2apolicies` |
| POST | `/api/v1/namespaces/{namespace}/a2apolicies` | `create` on `a2apolicies` |
| PUT | `/api/v1/namespaces/{namespace}/a2apolicies/{name}` | `update` on `a2apolicies` |
| DELETE | `/api/v1/namespaces/{namespace}/a2apolicies/{name}` | `delete` on `a2apolicies` |
## access

| Method | Path | Permission |
|---|---|---|
| GET | `/api/v1/namespaces/{namespace}/access/discovery` | `list` on `access` (subresource `discovery`) |
| GET | `/api/v1/namespaces/{namespace}/access/roles` | `list` on `access` (subresource `roles`) |
## roles

| Method | Path | Permission |
|---|---|---|
| GET | `/api/v1/namespaces/{namespace}/roles/` | `list` on `roles` |
| GET | `/api/v1/namespaces/{namespace}/roles/{name}` | `get` on `roles` |
| POST | `/api/v1/namespaces/{namespace}/roles/` | `create` on `roles` |
| POST | `/api/v1/namespaces/{namespace}/roles/{name}/available` | `update` on `roles` (subresource `available`) |
| PUT | `/api/v1/namespaces/{namespace}/roles/{name}` | `update` on `roles` |
| DELETE | `/api/v1/namespaces/{namespace}/roles/{name}` | `delete` on `roles` |
## roles

| Method | Path | Permission |
|---|---|---|
| GET | `/api/v1/roles` | `list` on `roles` (per namespace or cluster) / `clusterroles` (cluster); returns only objects labelled `kubeadp.io/role=true` |

## clusterroles

| Method | Path | Permission |
|---|---|---|
| GET | `/api/v1/clusterroles` | `list` on `clusterroles` |
| GET | `/api/v1/clusterroles/{name}` | `get` on `clusterroles` |
| POST | `/api/v1/clusterroles` | `create` on `clusterroles` |
| POST | `/api/v1/clusterroles/{name}/available` | `update` on `clusterroles` (subresource `available`) |
| PUT | `/api/v1/clusterroles/{name}` | `update` on `clusterroles` |
| DELETE | `/api/v1/clusterroles/{name}` | `delete` on `clusterroles` |
## Notes

- `/api/v1/info` and `/api/v1/features` require authentication but no RBAC permission.
- The A2A mesh routes `POST /api/v1/a2a/v1/{directory,messages,audit,read}` are called with the Agent's projected service account token and are authorized by the `A2APolicy` mesh rules, not by the table.
