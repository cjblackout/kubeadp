# `kubeadp-cli` Command Reference

`kubeadp-cli` talks exclusively to the kubeadp server REST API using object names and the caller's own rights.

For configuration, contexts, authentication, and in-pod automatic discovery (`KUBEADP_SERVER`, `KUBEADP_SERVER_CA_FILE`, `KUBEADP_TOKEN_FILE`), see [`website/docs/user-guide/command-line.md`](../../../website/docs/user-guide/command-line.md).

## Global Options

| Option | Env | Description |
|---|---|---|
| `--server <URL>` | `KUBEADP_SERVER` | kubeadp server base URL |
| `--token <TOKEN>` | `KUBEADP_TOKEN` | Bearer token for kubeadp server authentication |
| `-n`, `--namespace <NS>` | `KUBEADP_NAMESPACE` | Target Kubernetes namespace (overrides active context) |
| `--agent <NAME>` | — | Target Agent name when creating jobs or sessions |
| `--json` | — | Print JSON output instead of human-readable text |
| `-y`, `--yes` | — | Skip interactive confirmation prompts on destructive commands |

## Top-Level Commands

| Command | Description |
|---|---|
| `get` | Get cluster resources (`agents`, `jobs`, `templates`, `sessions`, `projects`, `teams`, `cronjobs`) |
| `describe` | Describe a cluster resource |
| `list` | List cluster resources |
| `config` | Manage CLI configuration and contexts |
| `auth` | Authenticate with the kubeadp server |
| `agent` | Agent operations (including worker info, models, projects, quota, gc, repair, init, auth) |
| `cronjob` | CronJob operations |
| `session` | AgentSession operations |
| `team` | Team inspection operations |
| `template` | AgentTemplate operations |
| `a2a` | A2A mesh operations (directory, policies, audit) |
| `job` | Job lifecycle and inspection commands (by Job object name) |
| `completion` | Print shell completion scripts (bash and zsh) |
| `version` | Print the `kubeadp-cli` version |

## `kubeadp-cli config`

- `config context` — manage named contexts (`list`, `use <name>`, `add <name> --server <URL> [--namespace <NS>] [--auth-method <M>] [--ca-bundle <PATH>] [--use-now]`, `delete <name>`)
- `config view` — print the current configuration

## `kubeadp-cli auth`

- `auth login <server> [--name <CTX>] [--namespace <NS>] [--ca-bundle <PATH>] [--auth-method token|kubeconfig|oidc|none] [--token-file <PATH> | --token-stdin]`
- `auth status` — show resolved credential status
- `auth token` — show resolved credential source (token is redacted)
- `auth whoami` — show current principal and server auth mode
- `auth logout` — remove the active context

## `kubeadp-cli agent`

- `agent suspend <name>` — suspend an agent
- `agent resume <name>` — resume a suspended agent
- `agent quota <name>` — show an agent's quota
- `agent quota-refresh <name>` — refresh an agent's quota
- `agent info <name>` — show an agent's worker info and capabilities
- `agent models <name>` — list the models an agent can use
- `agent projects <name>` — list the projects configured on an agent
- `agent gc <name> [--older-than <DUR>] [--project <P>] [--max-jobs <N>] [--dry-run] [--purge-logs]` — garbage collect stale terminal jobs on an agent
- `agent init <name> [--from-env <VAR>] [--to <PATH>] [--hindsight-url <URL>] [--hindsight-api-key <KEY>] [--hindsight-profile <P>]` — run worker runtime initialization on an agent
- `agent repair <name> --all` — repair all orphaned git worktrees on an agent
- `agent auth <name> [status|methods|start|code|cancel] [--code <CODE>]` — manage an agent's engine authentication
- `agent auth-cancel <name>` — cancel an in-progress engine authentication flow on an agent
- `agent attach <name>` — attach to an agent's terminal

## `kubeadp-cli cronjob`

- `cronjob trigger <name>` — trigger a cronjob immediately
- `cronjob suspend <name>` — suspend a cronjob
- `cronjob resume <name>` — resume a cronjob

## `kubeadp-cli session`

- `session ls` — list sessions in the namespace
- `session get <name>` — get a session by name
- `session apply [name] [--display-name <D>] --project <P> [--repository <R>] [--base-branch <B>] --model <M>` — create a session on `--agent <NAME>`
- `session delete <name>` — delete a session
- `session start <name>` — start a session
- `session stop <name>` — stop a session
- `session restart <name>` — restart a session
- `session logs <name>` — print session logs
- `session files <name> [path] [--depth <n>]` — list the files in the folder of a session
- `session cat <name> <path> [--lines <a:b>] [--max-bytes <n>]` — print a file of the folder of a session
- `session message <name> <message>` — send a message to a session
- `session attach <name>` — attach to a session's terminal
- `session share <name> [--expires-in <DUR>] [--allowed-ip <CIDR>] [--allow-typing] [-o text|json]` — enable or update a share link
- `session unshare <name> [-o text|json]` — disable the share link

## `kubeadp-cli team`

- `team ls` — list teams in the namespace
- `team describe <group>` — describe a team

## `kubeadp-cli template`

- `template get [name] [-o table|wide|json|yaml|name] [-A] [-w]` — get agent templates
- `template describe <name> [-o table|wide|json|yaml|name]` — describe an agent template

## `kubeadp-cli a2a`

- `a2a directory [-o table|wide|json|yaml|name]` — list A2A mesh directory principals
- `a2a policies` — manage A2APolicy resources (`list`, `get <name>`, `delete <name>`)
- `a2a audit [--limit <N>] [-o table|wide|json|yaml|name]` — view A2A audit log

## `kubeadp-cli job`

All job commands operate on Kubernetes `Job` object names in the target namespace.

- `job start <project> <prompt> [--repository <R>] [--wait] [--timeout <DUR>] [--dry-run] [-o table|wide|json|yaml|name] [--ref <REF>] [--model <M>] [--effort <E>] [--sandbox] [--plan] [--add-dir <DIR>] [--print-timeout <DUR>] [--max-runtime <DUR>] [--proxy <URL>] [--from-worktree <PATH>] [--from-patch <PATH>] [--hindsight on|off] [--hindsight-query <Q>]`
- `job list [-o table|wide|json|yaml|name] [-A]`
- `job get <name> [-o table|wide|json|yaml|name]`
- `job logs <name> [-f|--follow] [--timeout <DUR>] [--color auto|always|never]`
- `job watch <name> [--timeout <DUR>]`
- `job wait <name>... [--any] [--timeout <DUR>]`
- `job diff <name> [--stat]`
- `job result <name>`
- `job files <name> [path] [--depth <N>]`
- `job cat <name> <path> [--lines <RANGE>] [--max-bytes <N>]`
- `job export <name> [--tar] [--out <FILE>] [--force] [--allow-large] [-m <MSG>] [--only <PATH>] [--exclude <GLOB>]`
- `job commit <name> [-m <MSG>] [--only <PATH>] [--exclude <GLOB>]`
- `job discard <name> <path>...`
- `job clean <name> [--force]`
- `job review <name> [--reviewer-model <M>]`
- `job message <name> <message>`
- `job retry <name> [--prompt <P>] [--wait] [--timeout <DUR>] [--hindsight on|off] [--hindsight-query <Q>]`
- `job stop <name>`
- `job delete <name>`
- `job interrupt <name>`
- `job pause <name> [--paused true|false]`
- `job fork <name>`
- `job compact <name>`
- `job revert <name> [--commit <REF>]`
- `job todo <name>`
- `job quota-override <name>`

## Exit Codes

- `0`: command succeeded (`job wait`, `job watch`, `job logs --follow`: Job completed)
- `1`: server error, authentication refusal (`401`/`403`), untrusted TLS, or validation failure
- `2`: invalid CLI usage or unknown flags; for `job wait`, `job watch`, and `job logs --follow`: Job ended in a non-Completed terminal state (`Failed`, `Stopped` / `UserStopped` / `Timeout`, `quota-exhausted`, `killed`, `self-terminated`, `incomplete`, `lost`)
- `3`: `job wait`, `job watch`, or `job logs --follow` reached `--timeout` while the Job was still running
