import type { CrdKind } from '../coverage';

/**
 * CRD fields that are deprecated, removed, or intentionally not user-configurable
 * through dashboard forms. Each entry carries the CRD schema description as reason.
 */
export const IGNORED_FIELDS: Record<CrdKind, Readonly<Record<string, string>>> = {
  A2APolicy: {
  },
  Agent: {
    "spec.orchestrator.a2a.enabled": "Deprecated: use spec.sessions.a2a.enabled instead.",
    "spec.orchestrator.a2a.labels{}": "Deprecated: use spec.sessions.a2a.labels{} instead.",
    "spec.orchestrator.a2a.port": "Deprecated: use spec.sessions.a2a.port instead.",
    "spec.orchestrator.instructions.global.key": "Deprecated: use spec.sessions.instructions.global.key instead.",
    "spec.orchestrator.instructions.global.name": "Deprecated: use spec.sessions.instructions.global.name instead.",
    "spec.orchestrator.instructions.global.optional": "Deprecated: use spec.sessions.instructions.global.optional instead.",
    "spec.orchestrator.instructions.sessionsFrom.name": "Deprecated: use spec.sessions.instructions.sessionsFrom.name instead.",
    "spec.orchestrator.preview.portEnd": "Deprecated: use spec.sessions.preview.portEnd instead.",
    "spec.orchestrator.preview.portStart": "Deprecated: use spec.sessions.preview.portStart instead.",
    "spec.orchestrator.supervisor.claudeSessionArgs": "Deprecated: use spec.sessions.supervisor.claudeSessionArgs instead.",
    "spec.orchestrator.supervisor.defaultSandbox": "Deprecated: use spec.sessions.supervisor.defaultSandbox instead.",
    "spec.orchestrator.supervisor.heartbeatIntervalSecs": "Deprecated: use spec.sessions.supervisor.heartbeatIntervalSecs instead.",
    "spec.orchestrator.supervisor.shutdownGraceSecs": "Deprecated: use spec.sessions.supervisor.shutdownGraceSecs instead.",
    "spec.orchestrator.supervisor.staleHeartbeatSecs": "Deprecated: use spec.sessions.supervisor.staleHeartbeatSecs instead.",
    "spec.persistence.deletionPolicy": "Deprecated: use spec.persistence.sessions.deletionPolicy and spec.persistence.workspace.deletionPolicy instead. Kept as a fallback for volumes without their own policy.",
    "spec.worker.sandbox": "Removed fields envAllow and roPaths moved to Project/Job/AgentSession spec.grants.",
  },
  AgentSession: {
  },
  AgentTemplate: {
    "spec.orchestrator.a2a.enabled": "Deprecated: use spec.sessions.a2a.enabled instead.",
    "spec.orchestrator.a2a.labels{}": "Deprecated: use spec.sessions.a2a.labels{} instead.",
    "spec.orchestrator.a2a.port": "Deprecated: use spec.sessions.a2a.port instead.",
    "spec.orchestrator.instructions.global.key": "Deprecated: use spec.sessions.instructions.global.key instead.",
    "spec.orchestrator.instructions.global.name": "Deprecated: use spec.sessions.instructions.global.name instead.",
    "spec.orchestrator.instructions.global.optional": "Deprecated: use spec.sessions.instructions.global.optional instead.",
    "spec.orchestrator.instructions.sessionsFrom.name": "Deprecated: use spec.sessions.instructions.sessionsFrom.name instead.",
    "spec.orchestrator.preview.portEnd": "Deprecated: use spec.sessions.preview.portEnd instead.",
    "spec.orchestrator.preview.portStart": "Deprecated: use spec.sessions.preview.portStart instead.",
    "spec.orchestrator.supervisor.claudeSessionArgs": "Deprecated: use spec.sessions.supervisor.claudeSessionArgs instead.",
    "spec.orchestrator.supervisor.defaultSandbox": "Deprecated: use spec.sessions.supervisor.defaultSandbox instead.",
    "spec.orchestrator.supervisor.heartbeatIntervalSecs": "Deprecated: use spec.sessions.supervisor.heartbeatIntervalSecs instead.",
    "spec.orchestrator.supervisor.shutdownGraceSecs": "Deprecated: use spec.sessions.supervisor.shutdownGraceSecs instead.",
    "spec.orchestrator.supervisor.staleHeartbeatSecs": "Deprecated: use spec.sessions.supervisor.staleHeartbeatSecs instead.",
    "spec.persistence.deletionPolicy": "Deprecated: use spec.persistence.sessions.deletionPolicy and spec.persistence.workspace.deletionPolicy instead. Kept as a fallback for volumes without their own policy.",
    "spec.worker.sandbox": "Removed fields envAllow and roPaths moved to Project/Job/AgentSession spec.grants.",
  },
  CronJob: {
  },
  Job: {
  },
  KubeadpConfig: {
    "spec.workerDefaults.sandbox": "Removed fields envAllow and roPaths moved to Project/Job/AgentSession spec.grants.",
  },
  Project: {
  },
  Team: {
  },
};
