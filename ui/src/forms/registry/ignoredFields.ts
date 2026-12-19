import type { CrdKind } from '../coverage';

/**
 * CRD fields that are deprecated, removed, or intentionally not user-configurable
 * through dashboard forms. Each entry carries the CRD schema description as reason.
 */
export const IGNORED_FIELDS: Record<CrdKind, Readonly<Record<string, string>>> = {
  A2APolicy: {
  },
  Agent: {
    "spec.agentImage": "Not user-configurable. AgentImage specifies the OpenCode init container image. Deprecated: ignored. The kubeadp-agent image bundles the opencode CLI engine (KA-16/KA-17), so no separate opencode init container image is used any more. Kept for CRD compatibility.",
    "spec.attachImage": "Not user-configurable. AttachImage specifies the lightweight image used for --attach Pods. Deprecated: ignored. Job Pods submit jobs to the Agent's kubeadp-agent worker through kubeadp job-submit from the system image; no attach image is used any more. Kept for CRD compatibility.",
    "spec.executorImage": "Not user-configurable. ExecutorImage specifies the main worker container image for job execution. The container image that actually runs the kubeadp-agent worker in the server Deployment. When set explicitly, the kubeadp-init container provisions /tools with kubeadp-agent, kubeadp-cli and the opencode CLI. If not specified, the kubeadp-image itself runs the worker.",
    "spec.kubeadpImage": "Not user-configurable. KubeadpImage specifies the kubeadp-agent image. This image contains the kubeadp-agent and kubeadp-cli binaries and the bundled opencode CLI; it runs the worker as the server container by default, and carries the kubeadp-init container that copies the binaries to /tools when an explicit executorImage is used. If not specified, defaults to \"ghcr.io/cjblackout/kubeadp-agent:2026.12.4\".",
    "spec.persistence.sessions.size": "Not user-configurable. Size of the PVC. If not specified, defaults to 1Gi for sessions and 10Gi for workspace. Must be a valid resource quantity (e.g. \"1Gi\", \"512Mi\") or empty; an invalid value would otherwise fail the reconcile loop that builds the PVC.",
    "spec.persistence.sessions.storageClassName": "Not user-configurable. StorageClassName for the PVC. If empty, uses cluster default StorageClass.",
    "spec.persistence.workspace.size": "Not user-configurable. Size of the PVC. If not specified, defaults to 1Gi for sessions and 10Gi for workspace. Must be a valid resource quantity (e.g. \"1Gi\", \"512Mi\") or empty; an invalid value would otherwise fail the reconcile loop that builds the PVC.",
    "spec.persistence.workspace.storageClassName": "Not user-configurable. StorageClassName for the PVC. If empty, uses cluster default StorageClass.",
  },
  AgentSession: {
  },
  AgentTemplate: {
    "spec.agentImage": "Not user-configurable. AgentImage specifies the OpenCode init container image. Deprecated: ignored. The kubeadp-agent image bundles the opencode CLI engine (KA-16/KA-17), so no separate opencode init container image is used any more. Kept for CRD compatibility.",
    "spec.attachImage": "Not user-configurable. AttachImage specifies the lightweight image used for --attach Pods. Deprecated: ignored. Job Pods submit jobs to the Agent's kubeadp-agent worker through kubeadp job-submit from the system image; no attach image is used any more. Kept for CRD compatibility.",
    "spec.executorImage": "Not user-configurable. ExecutorImage specifies the main worker container image for job execution. If not specified, defaults to the kubeadp image itself.",
    "spec.kubeadpImage": "Not user-configurable. KubeadpImage specifies the kubeadp-agent image. This image contains the kubeadp-agent and kubeadp-cli binaries and the bundled opencode CLI; it runs the worker as the server container by default, and carries the kubeadp-init container that copies the binaries to /tools when an explicit executorImage is used. If not specified, defaults to \"ghcr.io/cjblackout/kubeadp-agent:2026.12.4\".",
  },
  CronJob: {
  },
  Job: {
  },
  KubeadpConfig: {
  },
  Project: {
  },
  Registry: {
  },
  Team: {
  },
};
