export type JsonObject = Record<string, unknown>;

export interface K8sResourceRequirements {
  requests?: Record<string, string>;
  limits?: Record<string, string>;
  [key: string]: unknown;
}

export interface K8sKeyRef {
  name?: string;
  key?: string;
  optional?: boolean;
  [key: string]: unknown;
}

export interface K8sFieldRef {
  apiVersion?: string;
  fieldPath?: string;
  [key: string]: unknown;
}

export interface K8sEnvVarSource {
  secretKeyRef?: K8sKeyRef;
  configMapKeyRef?: K8sKeyRef;
  fieldRef?: K8sFieldRef;
  resourceFieldRef?: JsonObject;
  fileKeyRef?: JsonObject;
  [key: string]: unknown;
}

export interface K8sEnvVar {
  name: string;
  value?: string;
  valueFrom?: K8sEnvVarSource;
  [key: string]: unknown;
}

export interface K8sVolume {
  name: string;
  secret?: {
    secretName?: string;
    defaultMode?: number;
    optional?: boolean;
    items?: Array<{ key?: string; path?: string; mode?: number; [key: string]: unknown }>;
    [key: string]: unknown;
  };
  configMap?: {
    name?: string;
    defaultMode?: number;
    optional?: boolean;
    items?: Array<{ key?: string; path?: string; mode?: number; [key: string]: unknown }>;
    [key: string]: unknown;
  };
  emptyDir?: {
    medium?: string;
    sizeLimit?: string;
    [key: string]: unknown;
  };
  persistentVolumeClaim?: {
    claimName?: string;
    readOnly?: boolean;
    [key: string]: unknown;
  };
  hostPath?: {
    path?: string;
    type?: string;
    [key: string]: unknown;
  };
  nfs?: {
    server?: string;
    path?: string;
    readOnly?: boolean;
    [key: string]: unknown;
  };
  csi?: {
    driver?: string;
    fsType?: string;
    readOnly?: boolean;
    nodePublishSecretRef?: { name?: string; [key: string]: unknown };
    volumeAttributes?: Record<string, string>;
    [key: string]: unknown;
  };
  projected?: {
    defaultMode?: number;
    sources?: JsonObject[];
    [key: string]: unknown;
  };
  [key: string]: unknown;
}

export interface K8sVolumeMount {
  name: string;
  mountPath: string;
  readOnly?: boolean;
  subPath?: string;
  subPathExpr?: string;
  mountPropagation?: string;
  recursiveReadOnly?: string;
  [key: string]: unknown;
}

export interface K8sToleration {
  key?: string;
  operator?: string;
  value?: string;
  effect?: string;
  tolerationSeconds?: number;
  [key: string]: unknown;
}

export interface K8sPodScheduling {
  nodeSelector?: Record<string, string>;
  tolerations?: K8sToleration[];
  affinity?: JsonObject;
  [key: string]: unknown;
}

export interface K8sSeccompProfile {
  type?: string;
  localhostProfile?: string;
  [key: string]: unknown;
}

export interface K8sPodSecurityContext {
  runAsUser?: number;
  runAsGroup?: number;
  runAsNonRoot?: boolean;
  fsGroup?: number;
  fsGroupChangePolicy?: string;
  supplementalGroups?: number[];
  seccompProfile?: K8sSeccompProfile;
  [key: string]: unknown;
}

export interface K8sSecurityContext {
  runAsUser?: number;
  runAsGroup?: number;
  runAsNonRoot?: boolean;
  allowPrivilegeEscalation?: boolean;
  readOnlyRootFilesystem?: boolean;
  privileged?: boolean;
  capabilities?: {
    add?: string[];
    drop?: string[];
    [key: string]: unknown;
  };
  seccompProfile?: K8sSeccompProfile;
  [key: string]: unknown;
}

export interface K8sLifecycle {
  postStart?: JsonObject;
  preStop?: JsonObject;
  [key: string]: unknown;
}

export interface InitContainerOverrides {
  extraEnv?: K8sEnvVar[];
  extraVolumeMounts?: K8sVolumeMount[];
  [key: string]: unknown;
}

export type SystemContainerKey =
  | 'openCodeInit'
  | 'contextInit'
  | 'gitInit'
  | 'repoSync'
  | 'pluginInit';

export interface SystemContainerOverrides {
  openCodeInit?: InitContainerOverrides;
  contextInit?: InitContainerOverrides;
  gitInit?: InitContainerOverrides;
  repoSync?: InitContainerOverrides;
  pluginInit?: InitContainerOverrides;
  [key: string]: unknown;
}

export interface AgentPodSpec {
  labels?: Record<string, string>;
  annotations?: Record<string, string>;
  scheduling?: K8sPodScheduling;
  runtimeClassName?: string;
  resources?: K8sResourceRequirements;
  securityContext?: K8sSecurityContext;
  podSecurityContext?: K8sPodSecurityContext;
  lifecycle?: K8sLifecycle;
  extraVolumes?: K8sVolume[];
  extraVolumeMounts?: K8sVolumeMount[];
  extraEnv?: K8sEnvVar[];
  systemContainers?: SystemContainerOverrides;
  [key: string]: unknown;
}

export const SYSTEM_CONTAINER_KEYS: ReadonlyArray<{
  key: SystemContainerKey;
  label: string;
  description: string;
}> = [
  {
    key: 'openCodeInit',
    label: 'Agent Binary Init',
    description: 'Copies kubeadp-agent, kubeadp-cli, and engine binaries into /tools.',
  },
  {
    key: 'contextInit',
    label: 'Context Init',
    description: 'Copies Config Map context files into the workspace.',
  },
  {
    key: 'gitInit',
    label: 'Git Init',
    description: 'Clones Git repositories for Git contexts.',
  },
  {
    key: 'repoSync',
    label: 'Repo Sync',
    description: 'Keeps Git context checkouts synchronized in the background.',
  },
  {
    key: 'pluginInit',
    label: 'Plugin Init',
    description: 'Installs configured plugins into the shared plugins volume.',
  },
];

export const COMMON_VOLUME_TYPES = [
  'secret',
  'configMap',
  'emptyDir',
  'persistentVolumeClaim',
  'hostPath',
  'nfs',
  'csi',
  'projected',
] as const;

export type CommonVolumeType = (typeof COMMON_VOLUME_TYPES)[number];

export const VOLUME_TYPE_LABELS: Record<CommonVolumeType, string> = {
  secret: 'Secret',
  configMap: 'Config Map',
  emptyDir: 'Empty Directory',
  persistentVolumeClaim: 'Persistent Volume Claim',
  hostPath: 'Host Path',
  nfs: 'NFS',
  csi: 'CSI',
  projected: 'Projected',
};

export function detectVolumeType(vol: K8sVolume): CommonVolumeType | 'other' {
  for (const t of COMMON_VOLUME_TYPES) {
    if (vol[t] !== undefined) return t;
  }
  return 'other';
}

export function clonePodSpec(value: AgentPodSpec | undefined): AgentPodSpec | undefined {
  if (!value) return undefined;
  return JSON.parse(JSON.stringify(value)) as AgentPodSpec;
}

export function isPlainObjectEmpty(obj: Record<string, unknown> | undefined): boolean {
  if (!obj) return true;
  return Object.keys(obj).filter((k) => obj[k] !== undefined).length === 0;
}

export function isPodSpecEmpty(spec: AgentPodSpec | undefined): boolean {
  return isPlainObjectEmpty(spec as Record<string, unknown> | undefined);
}

export function hasResources(spec: AgentPodSpec | undefined): boolean {
  const r = spec?.resources;
  if (!r) return false;
  return Object.keys(r).some((k) => {
    const v = r[k];
    if (v && typeof v === 'object') return Object.keys(v as object).length > 0;
    return v !== undefined;
  });
}

export function summarizeResources(spec: AgentPodSpec | undefined): string {
  const r = spec?.resources;
  if (!r) return '';
  const parts: string[] = [];
  if (r.requests?.cpu || r.requests?.memory) {
    const req = [r.requests.cpu, r.requests.memory].filter(Boolean).join(' / ');
    parts.push(`Req ${req}`);
  }
  if (r.limits?.cpu || r.limits?.memory) {
    const lim = [r.limits.cpu, r.limits.memory].filter(Boolean).join(' / ');
    parts.push(`Lim ${lim}`);
  }
  const extraReq = Object.keys(r.requests || {}).filter((k) => k !== 'cpu' && k !== 'memory').length;
  const extraLim = Object.keys(r.limits || {}).filter((k) => k !== 'cpu' && k !== 'memory').length;
  if (extraReq + extraLim > 0) {
    parts.push(`${extraReq + extraLim} extended`);
  }
  return parts.join(', ');
}

export function summarizeEnvVars(env: K8sEnvVar[] | undefined): string {
  if (!env || env.length === 0) return '';
  return `${env.length} variable${env.length === 1 ? '' : 's'}`;
}

export function summarizeVolumes(spec: AgentPodSpec | undefined): string {
  const vCount = spec?.extraVolumes?.length || 0;
  const mCount = spec?.extraVolumeMounts?.length || 0;
  const parts: string[] = [];
  if (vCount > 0) parts.push(`${vCount} volume${vCount === 1 ? '' : 's'}`);
  if (mCount > 0) parts.push(`${mCount} mount${mCount === 1 ? '' : 's'}`);
  return parts.join(', ');
}

export function summarizeScheduling(spec: AgentPodSpec | undefined): string {
  const parts: string[] = [];
  if (spec?.runtimeClassName) parts.push(spec.runtimeClassName);
  const nsCount = Object.keys(spec?.scheduling?.nodeSelector || {}).length;
  if (nsCount > 0) parts.push(`${nsCount} selector${nsCount === 1 ? '' : 's'}`);
  const tolCount = spec?.scheduling?.tolerations?.length || 0;
  if (tolCount > 0) parts.push(`${tolCount} toleration${tolCount === 1 ? '' : 's'}`);
  if (spec?.scheduling?.affinity && Object.keys(spec.scheduling.affinity).length > 0) {
    parts.push('Affinity');
  }
  return parts.join(', ');
}

export function summarizeSecurity(spec: AgentPodSpec | undefined): string {
  const parts: string[] = [];
  if (spec?.podSecurityContext && !isPlainObjectEmpty(spec.podSecurityContext)) {
    parts.push('Pod');
  }
  if (spec?.securityContext && !isPlainObjectEmpty(spec.securityContext)) {
    parts.push('Container');
  }
  return parts.length > 0 ? `${parts.join(' and ')} context` : '';
}

export function summarizeLifecycle(spec: AgentPodSpec | undefined): string {
  const parts: string[] = [];
  if (spec?.lifecycle?.postStart && !isPlainObjectEmpty(spec.lifecycle.postStart)) {
    parts.push('Post Start');
  }
  if (spec?.lifecycle?.preStop && !isPlainObjectEmpty(spec.lifecycle.preStop)) {
    parts.push('Pre Stop');
  }
  return parts.join(', ');
}

export function summarizeLabelsAnnotations(spec: AgentPodSpec | undefined): string {
  const lCount = Object.keys(spec?.labels || {}).length;
  const aCount = Object.keys(spec?.annotations || {}).length;
  const parts: string[] = [];
  if (lCount > 0) parts.push(`${lCount} label${lCount === 1 ? '' : 's'}`);
  if (aCount > 0) parts.push(`${aCount} annotation${aCount === 1 ? '' : 's'}`);
  return parts.join(', ');
}

export function summarizeSystemContainers(spec: AgentPodSpec | undefined): string {
  if (!spec?.systemContainers) return '';
  const active = SYSTEM_CONTAINER_KEYS.filter(({ key }) => {
    const c = spec.systemContainers?.[key];
    return Boolean(c && ((c.extraEnv && c.extraEnv.length > 0) || (c.extraVolumeMounts && c.extraVolumeMounts.length > 0)));
  });
  if (active.length === 0) return '';
  return `${active.length} container${active.length === 1 ? '' : 's'} overridden`;
}

/**
 * Counts human-readable differences between two podSpec objects for Edit mode
 * change summaries.
 */
export function diffPodSpec(
  before: AgentPodSpec | undefined,
  after: AgentPodSpec | undefined,
): string[] {
  const changes: string[] = [];
  const sections: Array<{ label: string; keys: Array<keyof AgentPodSpec> }> = [
    { label: 'Pod Resources', keys: ['resources'] },
    { label: 'Pod Environment Variables', keys: ['extraEnv'] },
    { label: 'Pod Volumes and Mounts', keys: ['extraVolumes', 'extraVolumeMounts'] },
    { label: 'Pod Scheduling', keys: ['scheduling', 'runtimeClassName'] },
    { label: 'Pod Security', keys: ['podSecurityContext', 'securityContext'] },
    { label: 'Pod Lifecycle', keys: ['lifecycle'] },
    { label: 'Pod Labels and Annotations', keys: ['labels', 'annotations'] },
    { label: 'System Containers', keys: ['systemContainers'] },
  ];
  for (const s of sections) {
    const changed = s.keys.some(
      (k) => JSON.stringify(before?.[k] ?? null) !== JSON.stringify(after?.[k] ?? null),
    );
    if (changed) changes.push(`${s.label} updated`);
  }
  const known = new Set<string>([
    'resources',
    'extraEnv',
    'extraVolumes',
    'extraVolumeMounts',
    'scheduling',
    'runtimeClassName',
    'podSecurityContext',
    'securityContext',
    'lifecycle',
    'labels',
    'annotations',
    'systemContainers',
  ]);
  const allExtraKeys = new Set([
    ...Object.keys(before || {}).filter((k) => !known.has(k)),
    ...Object.keys(after || {}).filter((k) => !known.has(k)),
  ]);
  for (const k of allExtraKeys) {
    if (JSON.stringify(before?.[k] ?? null) !== JSON.stringify(after?.[k] ?? null)) {
      changes.push(`Pod field ${k} updated`);
    }
  }
  return changes;
}
