---
title: Own OpenAI-compatible model server
description: Point an Agent at a self-hosted OpenAI-compatible endpoint such as vLLM, Ollama, or LiteLLM.
---

Use this recipe when you want Jobs to run against an internal or self-hosted OpenAI-compatible server (such as vLLM, Ollama, or LiteLLM) instead of a public model provider. You configure the provider in the Agent's `spec.config` (or `spec.configRef`) and supply any API key from a Kubernetes Secret. Without this configuration, OpenCode only offers its built-in providers and cannot see your local models.

## 1. Create a Secret for the API key

```bash
kubectl create secret generic local-llm-key \
  --namespace demo \
  --from-literal=api-key=YOUR_KEY
```

Skip this step if your internal server does not require authentication.

## 2. Configure the Agent

**Console**

1. Select your namespace in the **header** namespace selector.
2. Open **Agents**, click the red + button (or edit an existing OpenCode Agent).
3. Under **Credentials**, add an environment variable `LOCAL_LLM_API_KEY` referencing Secret `local-llm-key` key `api-key`.
4. Under **Engine Configuration** (`config`), paste the provider JSON shown below.
5. Save the Agent and wait for its pod to become ready.

**kubectl**

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: local-llm
  namespace: demo
spec:
  engine: opencode
  teamRef:
    name: platform
  projects:
    - name: web-app
  workspaceDir: /workspace
  credentials:
    - name: llm-api-key
      secretRef:
        name: local-llm-key
        key: api-key
      env: LOCAL_LLM_API_KEY
  config:
    model: local/coder
    provider:
      local:
        npm: "@ai-sdk/openai-compatible"
        name: Local OpenAI-compatible
        options:
          baseURL: https://llm.example.org/v1
          apiKey: "{env:LOCAL_LLM_API_KEY}"
        models:
          coder:
            name: Internal Coder
```

`spec.config` is written to `/tools/opencode.json`. Use `spec.configRef` instead if you manage the JSON in a separate ConfigMap (`spec.config` and `spec.configRef` are mutually exclusive).

## 3. Verify that it works

1. Open the Agent detail page in the console and confirm the model `local/coder` appears in its model list and the Agent shows `WorkerReachable = True`.
2. Start a short test Job against `local/coder`:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: test-local-llm
  namespace: demo
spec:
  agentRef:
    name: local-llm
  project: web-app
  model: local/coder
  description: Summarize the repository layout and list the main entry points.
```

3. When the **Transcript** tab returns the repository summary and the Job reaches `Completed`, the endpoint is working.

## Common errors

This table lists the two errors hit most often when connecting a self-hosted model server.

| Error | Cause | Fix |
| --- | --- | --- |
| `404 Not Found` at `/v1/...` | `baseURL` is missing `/v1` or duplicates it (producing `/v1/v1/chat/completions`). | Verify `curl -sS https://llm.example.org/v1/models` returns `200`, and match `baseURL` to the prefix before `/chat/completions`. |
| TLS certificate error (`unable to verify the first certificate` / `x509`) | The server uses an internal or self-signed CA that the Agent pod does not trust. | Configure `spec.caBundle` on the Agent with your internal CA certificate (see [Network](../operator-guide/network.md)). |

## Related pages

- [Engines and models](../operator-guide/engines-and-models.md) — sign-in, keys, and models for OpenCode, Claude Code, and Antigravity.
- [Network](../operator-guide/network.md) — CA bundles, proxies, and TLS.
- [Jobs](../user-guide/jobs.md) — start Jobs with a specific model.
