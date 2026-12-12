---
sidebar_position: 5
title: Roadmap
description: Current directions and open items for kubeadp
---

# Roadmap

:::caution Alpha project

kubeadp is in early alpha (v0.2.x). The API (`v1alpha1`) may introduce breaking changes between releases. See [Getting Started](../getting-started/install.md) for details.

:::

The directions below are what the project is actively working on or deliberately deferring. Anything already shipped — multi-engine runs, per-engine provider quota, OpenTelemetry payload injection, quota and concurrency control, CronJobs, A2A messaging, share links — is documented in the [features](../concepts/overview.md) pages and is not repeated here.

## Agent registry

The `Registry` resource already exists and packages the pieces an Agent is assembled from: images, skills, plugins and credentials with their requirements. Open directions are an improved discovery surface (a UI for browsing registered images, skills and plugins before you assemble an Agent) and lifecycle ergonomics for rotating the packaged credentials.

## Kubernetes ecosystem integration

Much of the platform is already Kubernetes-native: namespace-scoped quota, sandbox isolation, RBAC and OIDC, persistence and audit. What remains open is broader governance: policy-engine integration (OPA/Gatekeeper, Kyverno) to validate Agent and Job specs, and GitOps-style management of Agents, Teams and Registries through ArgoCD or Flux.

## Observability

Metrics and audit are in place. Open items are richer dashboards (pre-built Grafana templates for job throughput, Agent health and queue depth) and distributed tracing across the controller and the worker jobs, surfacing harness events and tool usage per Job.

## Token usage and cost reporting

The worker keeps a per-engine usage ledger (input and output tokens, cost) that backs the informational budget windows of provider quota. The open item is surfacing that ledger per Job and per Agent as a first-class view in the dashboard and the CLI, and projecting cost across the provider accounts an Agent uses.
