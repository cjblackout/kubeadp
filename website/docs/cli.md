# kubeadp-cli

`kubeadp-cli` is the command-line client for the kubeadp server REST API. It manages Jobs, Agents, Agent Sessions, Cron Jobs, Projects, Teams, Agent Templates, and A2A policies using the caller's own rights.

## Configuration and Contexts

Configuration is stored in `~/.config/kubeadp/config.toml` (override with `KUBEADP_CLI_CONFIG`) with `0600` permissions on Unix.

```bash
# List contexts
kubeadp-cli config context list

# Switch the active context
kubeadp-cli config context use prod

# Add or delete a context
kubeadp-cli config context add prod --server https://kubeadp.example.org --namespace agents
kubeadp-cli config context delete prod
```

## Authentication

`kubeadp-cli` resolves credentials in order (first match wins):

1. `--token`
2. `KUBEADP_TOKEN`
3. `KUBEADP_TOKEN_FILE` (projected run token inside an agent, session, or job pod)
4. Token file of the active context (`auth login --token-file`), only for the server of that context
5. Kubeconfig credential (`KUBEADP_KUBECONFIG`, `KUBECONFIG`, `~/.kube/config`)

### Logging In

`auth login` calls `GET /api/v1/info` with the supplied credentials before saving the context. If the server refuses the credentials or the TLS certificate is not trusted, it exits non-zero and leaves `config.toml` untouched. Bearer tokens are never accepted as a positional argument and are never written to `config.toml`. With `--token-file` the context keeps the path of the file and later commands read the token from it, so a renewed token is used at once. A token from stdin or `--token` is only checked: set `KUBEADP_TOKEN` or `KUBEADP_TOKEN_FILE` for the next commands.

```bash
# Token from a file
kubeadp-cli auth login https://kubeadp.example.org --namespace agents --token-file ./token

# Token from stdin
cat ./token | kubeadp-cli auth login https://kubeadp.example.org --namespace agents --token-stdin

# Using a custom CA bundle
kubeadp-cli auth login https://kubeadp.example.org --namespace agents --ca-bundle ./ca.pem --token-file ./token

# Inspect current identity and server auth mode
kubeadp-cli auth whoami

# Show resolved credential source (token is redacted)
kubeadp-cli auth status

# Remove the active context
kubeadp-cli auth logout
```

> Interactive OIDC login is handled in the web console; `kubeadp-cli auth login --auth-method oidc` exits with a clear message and does not save an unusable context.

### Inside an Agent, Session, or Job Pod

Inside a pod managed by kubeadp, `kubeadp-cli` works without `auth login`. It picks up `KUBEADP_SERVER`, `KUBEADP_SERVER_CA_FILE`, and `KUBEADP_TOKEN_FILE` automatically. If the run lacks a right, the server returns `403` and the CLI prints the missing right.

## Common Examples

```bash
# Start a job through the operator server
kubeadp-cli --agent worker-a -n agents job start --model opencode/big-pickle my-project "fix the failing test"

# List and inspect jobs
kubeadp-cli get jobs -n agents
kubeadp-cli get job my-job -n agents -o json
kubeadp-cli job logs my-job -n agents
kubeadp-cli job stop my-job -n agents

# Agent quota and operations
kubeadp-cli agent quota worker-a -n agents
kubeadp-cli agent quota-refresh worker-a -n agents
kubeadp-cli agent suspend worker-a -n agents
kubeadp-cli agent resume worker-a -n agents

# Sessions
kubeadp-cli get sessions -n agents
kubeadp-cli --agent worker-a -n agents session apply my-session --project my-project --repository app --base-branch main --model opencode/big-pickle
kubeadp-cli session files my-session src -n agents
kubeadp-cli session cat my-session src/main.go --lines 10:40 -n agents

# A2A
kubeadp-cli a2a directory -n agents
kubeadp-cli a2a policies list -n agents
```

## Exit Codes

| Code | Meaning |
|---|---|
| `0` | Command succeeded (`job wait`, `job watch`, `job logs --follow`: Job completed) |
| `1` | Server error, authentication refusal (`401`/`403`), untrusted TLS, or validation failure |
| `2` | Invalid CLI usage or unknown flags; for `job wait`, `job watch`, and `job logs --follow`: Job ended in a non-Completed terminal state |
| `3` | `job wait`, `job watch`, or `job logs --follow` reached `--timeout` while the Job was still running |
