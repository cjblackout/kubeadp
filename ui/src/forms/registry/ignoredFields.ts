import type { CrdKind } from '../coverage';

/**
 * CRD fields that are deprecated, removed, or intentionally not user-configurable
 * through dashboard forms. Each entry carries the CRD schema description as reason.
 */
export const IGNORED_FIELDS: Record<CrdKind, Readonly<Record<string, string>>> = {
  A2APolicy: {
  },
  Agent: {
    "spec.agentImage": "Not user-configurable. AgentImage specifies the OpenCode init container image. Deprecated: ignored. The kubeadp-agent image bundles the opencode CLI engine, so no separate opencode init container image is used any more. Kept for CRD compatibility.",
    "spec.command[]": "Not user-configurable. Deprecated: ignored. The Agent always runs the kubeadp-agent worker or orchestrator.",
    "spec.attachImage": "Not user-configurable. AttachImage specifies the lightweight image used for --attach Pods. Deprecated: ignored. Job Pods submit jobs to the Agent's kubeadp-agent worker through kubeadp job-submit from the system image; no attach image is used any more. Kept for CRD compatibility.",
    "spec.persistence.deletionPolicy": "Deprecated: use spec.persistence.sessions.deletionPolicy and spec.persistence.workspace.deletionPolicy instead. Kept as a fallback for volumes without their own policy.",
  },
  AgentSession: {
  },
  AgentTemplate: {
    "spec.agentImage": "Not user-configurable. AgentImage specifies the OpenCode init container image. Deprecated: ignored. The kubeadp-agent image bundles the opencode CLI engine, so no separate opencode init container image is used any more. Kept for CRD compatibility.",
    "spec.command[]": "Not user-configurable. Deprecated: ignored. The Agent always runs the kubeadp-agent worker or orchestrator.",
    "spec.attachImage": "Not user-configurable. AttachImage specifies the lightweight image used for --attach Pods. Deprecated: ignored. Job Pods submit jobs to the Agent's kubeadp-agent worker through kubeadp job-submit from the system image; no attach image is used any more. Kept for CRD compatibility.",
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
