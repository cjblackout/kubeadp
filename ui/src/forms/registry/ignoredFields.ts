import type { CrdKind } from '../coverage';

/**
 * CRD fields that are deprecated, removed, or intentionally not user-configurable
 * through dashboard forms. Each entry carries the CRD schema description as reason.
 */
export const IGNORED_FIELDS: Record<CrdKind, Readonly<Record<string, string>>> = {
  A2APolicy: {
  },
  Agent: {
    "spec.persistence.deletionPolicy": "Deprecated: use spec.persistence.sessions.deletionPolicy and spec.persistence.workspace.deletionPolicy instead. Kept as a fallback for volumes without their own policy.",
  },
  AgentSession: {
  },
  AgentTemplate: {
    "spec.persistence.deletionPolicy": "Deprecated: use spec.persistence.sessions.deletionPolicy and spec.persistence.workspace.deletionPolicy instead. Kept as a fallback for volumes without their own policy.",
  },
  CronJob: {
  },
  Job: {
  },
  KubeadpConfig: {
  },
  Project: {
  },
  Team: {
  },
};
