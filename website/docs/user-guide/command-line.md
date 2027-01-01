---
title: Command line
description: Sign in, switch contexts, run Jobs, attach to Sessions, read peer files, and interpret exit codes with kubeadp-cli.
---

`kubeadp-cli` is the command-line client for the kubeadp server REST API. Use it when you prefer terminal workflows, CI scripts, or working inside a kubeadp-managed pod where credentials are already injected. Without `kubeadp-cli`, you can use the web console or `kubectl` against the same Kubernetes resources.

## Configure and sign in

Contexts are stored in `~/.config/kubeadp/config.toml` (override with `KUBEADP_CLI_CONFIG`) with `0600` permissions on Unix. Use `--token-file` unless you only want to verify a token once, because only the file path is saved so rotated tokens take effect automatically.

```bash
# Sign in using a token file (verifies against GET /api/v1/info first)
kubeadp-cli auth login https://kubeadp.example.org --namespace demo --token-file ./token

# Or pipe a token from stdin (verified only; not written to config.toml)
cat ./token | kubeadp-cli auth login https://kubeadp.example.org --namespace demo --token-stdin

# Add a custom CA bundle when needed
kubeadp-cli auth login https://kubeadp.example.org --namespace demo --ca-bundle ./ca.pem --token-file ./token

# Check identity and resolved credential source
kubeadp-cli auth whoami
kubeadp-cli auth status

# Switch or remove contexts
kubeadp-cli config context list
kubeadp-cli config context use prod
kubeadp-cli auth logout
```

When login succeeds, `auth whoami` prints your identity and the server authentication mode. Bearer tokens are never accepted as positional arguments and never saved inside `config.toml`; `kubeadp-cli config context add --token` is refused instead of silently dropping the value — use `auth login <server> --token-file <PATH>`, `KUBEADP_TOKEN`, or `KUBEADP_TOKEN_FILE`. Interactive OIDC login is available in the web console; `kubeadp-cli` does not support `--auth-method oidc`.

### Credential resolution order

`kubeadp-cli` checks credentials in this order (first match wins): `--token`, `KUBEADP_TOKEN`, `KUBEADP_TOKEN_FILE` (projected run token inside a pod), the token file of the active context, and finally kubeconfig (`KUBEADP_KUBECONFIG`, `KUBECONFIG`, `~/.kube/config`): a literal `token`, then `tokenFile`, then an `exec` plugin. Inside a kubeadp-managed pod, `KUBEADP_SERVER`, `KUBEADP_SERVER_CA_FILE`, and `KUBEADP_TOKEN_FILE` are configured automatically. Inside a job or session, no options are needed: the daemon exports `KUBEADP_SERVER`, `KUBEADP_NAMESPACE`, and `KUBEADP_TOKEN_FILE` (the run's own short-lived token with the audience of the kubeadp server) — the run acts as its own account, never as the Agent. A run granted `spec.access` additionally gets its kubeconfig (`KUBECONFIG`, `tokenFile`) for kubectl access to the Kubernetes API.

## Common commands

```bash
# Jobs
kubeadp-cli --agent backend -n demo job start --model opencode/big-pickle web-app "fix the failing test"
kubeadp-cli get jobs -n demo
kubeadp-cli job logs fix-pagination -n demo
kubeadp-cli job diff fix-pagination -n demo
kubeadp-cli job stop fix-pagination -n demo

# Peer job files (inside the same jobset — related runs started together)
kubeadp-cli job files <job_id>
kubeadp-cli job cat <job_id> src/main.go

# Sessions
kubeadp-cli get sessions -n demo
kubeadp-cli session attach api-pairing -n demo
kubeadp-cli session files api-pairing src -n demo
kubeadp-cli session share api-pairing -n demo

# Agents and messaging
kubeadp-cli get agents -n demo
kubeadp-cli agent quota backend -n demo
kubeadp-cli agent suspend backend -n demo
kubeadp-cli agent resume backend -n demo
kubeadp-cli a2a directory -n demo
kubeadp-cli a2a policies list -n demo
```

For every command and flag, see the generated [command-line reference](../reference/command-line.md).

### JSON output and idempotent job starts

- Pass `--json` on any structured command to emit JSON instead of plain text or tables.
- Pass `--idempotency-key <KEY>` to `kubeadp-cli job start` to deduplicate repeated requests against the server. The CLI derives a deterministic DNS-1123 Job name from the key and records the SHA-256 digest of the canonical request body (without `name` and without the annotation itself, keys sorted) in `kubeadp.io/start-arguments`. On HTTP `409`, it fetches the existing Job's YAML metadata (`?output=yaml`) and returns the Job if the digest matches; otherwise (or if the annotation is missing) it fails with `HTTP 409 Conflict`.

## Exit codes

| Code | Meaning |
| --- | --- |
| `0` | Command succeeded (`job wait`, `job watch`, `job logs --follow`: Job completed; `job get`, `job result`: Job completed). |
| `1` | Server error, authentication refusal (`401`/`403`), untrusted TLS, or validation failure; for `job get` and `job result`: the Job ended in a non-completed terminal state (the recorded cause is printed). |
| `2` | Invalid CLI usage or unknown flags; for `job wait`, `job watch`, and `job logs --follow`: Job ended in a non-`Completed` terminal state. |
| `3` | `job wait`, `job watch`, or `job logs --follow` reached `--timeout` while the Job was still running. |

## Related pages

- [Jobs](jobs.md) — start and configure Jobs.
- [Follow a job](follow-a-job.md) — inspect states, logs, diffs, and peer job files.
- [Share links](share-links.md) — share and unshare Session terminals.
- [Command-line reference](../reference/command-line.md) — complete generated command tree.
