---
title: Monitoring
description: "Collect logs, Prometheus metrics, OpenTelemetry traces, and example alerts from kubeadp."
sidebar_position: 15
---

# Monitoring

kubeadp exports structured logs, Prometheus metrics on `/metrics`, optional OpenTelemetry traces for OpenCode agent pods, and optional A2A metadata audit events. Connect these signals to your existing monitoring stack; kubeadp does not deploy Prometheus or an OpenTelemetry Collector.

## Collect logs

Inspect control plane and Agent logs with `kubectl logs`:

```bash
kubectl logs -n kubeadp-system -l app.kubernetes.io/component=controller -f
kubectl logs -n kubeadp-system -l app.kubernetes.io/component=server -f
kubectl logs -n platform -l kubeadp.io/agent=my-agent -f
```

For per-Job transcripts and logs, open the Job page in the dashboard or run `kubeadp-cli job logs`.

The control plane logs one JSON event per line. Routinely repeated detail
runs at debug, so a healthy cluster stays quiet: a lasting condition (an
update held back by running jobs, a queued run, an unreachable worker) is
logged once when it begins and once when it ends, and each job and session
reports one line per phase transition. Set the minimum severity with the
`--log-level` flag (`debug`, `info`, `warn` or `error`; default `info`) or
with the Helm values `controller.logLevel`, `server.logLevel` and `tracker.logLevel`. Requests
and jobs that are cancelled by the caller are debug and are never counted
as server errors.

## Scrape Prometheus metrics

The Helm chart does **not** create a `ServiceMonitor` or a controller metrics `Service`. Scrape each component directly:

| Component | Port | Path | Auth token required? |
| --- | --- | --- | --- |
| Controller | `8080` (`metrics`) | `/metrics` | No |
| Dashboard / REST server | `2746` (`http`, or `https` with `server.tls.secretName`) | `/metrics` | No |
| Agent daemon | `4096` (`http`, `spec.port`) | `/metrics` | Yes — bearer token from `<agent>-kubeadp` key `api-token` |

Example Prometheus `PodMonitor` manifests for the controller and server, plus a `ServiceMonitor` with bearer token for an Agent:

```yaml
apiVersion: monitoring.coreos.com/v1
kind: PodMonitor
metadata:
  name: kubeadp-controller
  namespace: kubeadp-system
spec:
  selector:
    matchLabels:
      app.kubernetes.io/name: kubeadp
      app.kubernetes.io/component: controller
  podMetricsEndpoints:
    - port: metrics
      path: /metrics
---
apiVersion: monitoring.coreos.com/v1
kind: PodMonitor
metadata:
  name: kubeadp-server
  namespace: kubeadp-system
spec:
  selector:
    matchLabels:
      app.kubernetes.io/name: kubeadp
      app.kubernetes.io/component: server
  podMetricsEndpoints:
    - port: http   # use https when server.tls.secretName is set
      path: /metrics
---
apiVersion: monitoring.coreos.com/v1
kind: ServiceMonitor
metadata:
  name: kubeadp-agent-my-agent
  namespace: platform
spec:
  selector:
    matchLabels:
      kubeadp.io/agent: my-agent
  endpoints:
    - port: http
      path: /metrics
      bearerTokenSecret:
        name: my-agent-kubeadp
        key: api-token
```

See [Metrics reference](../reference/metrics.md) for every metric name, type, label, and bounded vocabulary.

### Example alerts

Add these starter alert rules to your Prometheus or Alertmanager configuration to catch queue backlogs, exhausted provider quota, and policy denial spikes:

```yaml
groups:
  - name: kubeadp
    rules:
      - alert: KubeadpQueueBacklog
        expr: kubeadp_agent_queue_length > 10
        for: 15m
        labels:
          severity: warning
        annotations:
          summary: "Agent {{ $labels.agent }} has a sustained Job queue backlog"
      - alert: KubeadpQuotaLow
        expr: kubeadp_quota_remaining_percent < 10
        for: 10m
        labels:
          severity: warning
        annotations:
          summary: "Low provider quota on {{ $labels.agent }} ({{ $labels.window }})"
      - alert: KubeadpA2ADenials
        expr: increase(kubeadp_a2a_denied_total[15m]) > 20
        labels:
          severity: warning
        annotations:
          summary: "Spike in A2A policy denials in {{ $labels.namespace }}"
```

## Enable OpenTelemetry traces

Configure OTLP/HTTP export in `KubeadpConfig/cluster` (`spec.observability.openTelemetry`) or via Helm (`kubeadpConfig.observability.openTelemetry`):

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: KubeadpConfig
metadata:
  name: cluster
spec:
  observability:
    openTelemetry:
      enabled: true
      endpoint: http://otel-collector.observability:4318
      enableLLMTraces: true
      recordContent: false
```

The controller automatically injects resource attributes `kubeadp.job.name`, `kubeadp.job.namespace`, `kubeadp.agent.name`, `k8s.namespace.name`, and `k8s.pod.name`.

> **Warning:** Keep `recordContent: false` unless your collector is strictly isolated. Enabling it exports full prompt and response text, which can include secrets, personal data, or proprietary code.

## Common observability settings

| Setting | Default | Situation to change it |
| --- | --- | --- |
| `openTelemetry.enabled` | `false` | Send traces from OpenCode agent pods to your OTel Collector. |
| `openTelemetry.endpoint` | `""` | Required when enabled; must use OTLP/HTTP (port `4318`), not gRPC (`4317`). |
| `openTelemetry.headers` | `{}` | Authenticate to a SaaS or secured collector via `valueFrom.secretKeyRef` (Secret in `kubeadp-system`). |
| `openTelemetry.enableLLMTraces` | `false` | Emit per-LLM-call spans with model, token counts, and latency. |
| `openTelemetry.recordContent` | `false` | Capture full prompt/response bodies only in trusted debugging environments. |
| `openTelemetry.resourceAttributes` | `{}` | Tag spans with environment, cluster, or cost-center attributes. |
| `spec.a2a.audit.enabled` | `false` | Audit who sent or read A2A messages and the policy decision (without message content). |

## Limits

- OpenTelemetry tracing uses OTLP/HTTP (port `4318`); gRPC endpoints (`4317`) are not supported.
- Secrets referenced by `openTelemetry.headers.*.valueFrom.secretKeyRef` must reside in the controller namespace (`kubeadp-system` by default).

## Related pages

- [Metrics reference](../reference/metrics.md)
- [Messaging policies](./messaging-policies.md)
- [Operations checklist](./day-two-checklist.md)
- [Troubleshooting](./troubleshooting.md)
