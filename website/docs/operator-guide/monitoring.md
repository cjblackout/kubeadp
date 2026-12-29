---
title: Monitoring
description: "Collect logs, Prometheus metrics, OpenTelemetry traces, and example alerts from kubeadp."
sidebar_position: 15
---

# Monitoring

kubeadp exports structured logs, Prometheus metrics on `/metrics`, optional OpenTelemetry traces for OpenCode agent pods, and optional A2A metadata audit events. Connect these signals to your existing monitoring stack; kubeadp does not deploy Prometheus or an OpenTelemetry Collector. If you do not scrape metrics or check conditions, stalled Jobs, exhausted quotas, and unreachable Agents can go unnoticed.

## Collect logs

Inspect control plane and Agent logs with `kubectl logs`:

```bash
kubectl logs -n kubeadp-system -l app.kubernetes.io/component=controller -f
kubectl logs -n kubeadp-system -l app.kubernetes.io/component=server -f
kubectl logs -n platform -l kubeadp.io/agent=my-agent -f
```

For per-Job transcripts and logs, open the Job page in the dashboard or run `kubeadp-cli job logs`.

## Scrape Prometheus metrics

The controller, server, and Agent daemons expose Prometheus metrics on `/metrics`. See [Metrics reference](../reference/metrics.md) for every metric name, type, label, and bounded vocabulary.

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

The table below answers when to change the observability and audit settings.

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
- [Day-two checklist](./day-two-checklist.md)
- [Troubleshooting](./troubleshooting.md)
