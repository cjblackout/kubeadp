# Features

kubeadp brings Agentic AI capabilities into the Kubernetes ecosystem. Here's an overview of key features.

## Core

- **[Live Agents](live-agents.md)** - Persistent, always-running AI agents as Kubernetes services
- **[Agent Roles and Sessions](agent-roles.md)** - Agents hosting jobs, sessions, or both, and interactive `AgentSession`s
- **[Session Terminal](session-terminal.md)** - Attach to a live supervised session in the browser or CLI
- **[Teams](teams.md)** - Team resources for groups of Agents: membership status, A2A policy, and the Teams page
- **[Job Actions](job-actions.md)** - A Job is one worker job: binding, attach, declarative actions, status
- **[Flexible Context System](context-system.md)** - Provide knowledge to agents via Text, ConfigMap, Git, URL, and Runtime contexts
- **[Agent Configuration](agent-configuration.md)** - Complete reference for all Agent spec fields
- **[Agent Templates](agent-templates.md)** - Reusable base configurations for Agents
- **[Projects](projects.md)** - Shared configuration for the Agents of a namespace and the `projects/` workspace layout
- **[Skills](skills.md)** - Reusable AI agent capabilities from Git repositories
- **[Plugins](plugins.md)** - OpenCode plugins for deep agent customization
- **[Multi-AI Support](multi-ai.md)** - Use different agent images for various AI backends

## Automation

- **[CronJob](cronjob.md)** - Scheduled and recurring job execution
- **[Git Sync](git-auto-sync.md)** - Git contexts kept current by the repo-sync sidecar
- **[Job Timeout](job-timeout.md)** - Automatic timeout for long-running jobs
- **[Job Stop](job-stop.md)** - Stop running jobs via annotation
- **[Job Cleanup](job-cleanup.md)** - Automatic cleanup of finished Jobs
- **[Compaction](compaction.md)** - Conversation compaction for sessions and jobs, on every engine
- **[Job Session](job-session.md)** - OpenCode session info, token usage, and cost in Job status
- **[Concurrency & Quota](concurrency-quota.md)** - Limit concurrent jobs and rate of job starts

## Collaboration

- **[Teams](teams.md)** - Team resources for groups of Agents: membership status, A2A policy, and the Teams page
- **[Agent Share Link](share-link.md)** - Share terminal access via URL — no Kubernetes credentials required

## Observability

- **[OpenTelemetry Observability](observability.md)** - LLM call traces, token usage, latency, and application-level spans via OpenTelemetry
- **[Logs](logs.md)** - Log planes (engine transcript vs operational lines), control-plane logs, and pod log streaming

## Infrastructure

- **[Persistence & Lifecycle](persistence.md)** - Session/workspace persistence, suspend/resume, and standby
- **[Enterprise (Proxy, CA, Registry)](enterprise.md)** - Corporate proxy, custom CA certificates, and private registry authentication
- **[Pod Configuration](pod-configuration.md)** - Pod security, scheduling, system containers, and advanced settings