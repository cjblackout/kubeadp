import type { AgentPodSpec } from '../../components/pod/types';
// Shared leaf types and helpers used across every resource area.

export type { AgentPodSpec };

export interface AgentReference {
  name: string;
}

export interface Condition {
  type: string;
  status: string;
  reason?: string;
  message?: string;
}

export interface TokenUsage {
  input?: number;
  output?: number;
  reasoning?: number;
  cache?: number;
}

export interface SessionSummary {
  messageCount?: number;
  tokenUsage?: TokenUsage;
  cost?: string;
  filesChanged?: number;
  additions?: number;
  deletions?: number;
}

export interface SessionInfo {
  id?: string;
  title?: string;
  summary?: SessionSummary;
}

export interface DiffStat {
  files?: number;
  additions?: number;
  deletions?: number;
}

export interface TodoItem {
  id?: string;
  content: string;
  status: string;
  activeForm?: string;
}

export interface Pagination {
  limit: number;
  offset: number;
  totalCount: number;
  hasMore: boolean;
}

export interface FilterParams {
  name?: string;
  labelSelector?: string;
  limit?: number;
  offset?: number;
  sortOrder?: 'asc' | 'desc';
}

export interface ListJobsParams extends FilterParams {
  /** Pending, Queued, Running, Completed, Failed or Killed; comma separated. */
  state?: string;
  sortBy?: 'name' | 'namespace' | 'state' | 'project' | 'agent' | 'cost' | 'created';
}

export type DeletionPolicy = 'Delete' | 'Retain';

export interface CreateVolumePersistence {
  deletionPolicy?: DeletionPolicy;
  storageClassName?: string;
  size?: string;
}

export interface CreatePersistenceConfig {
  /** @deprecated Use sessions.deletionPolicy and workspace.deletionPolicy. */
  deletionPolicy?: DeletionPolicy;
  sessions?: CreateVolumePersistence;
  workspace?: CreateVolumePersistence;
}

export interface StandbyInfo {
  idleTimeout: string;
}

export interface UpdatePolicyInfo {
  maxWait?: string;
}

/** One of a literal value or a reference to a secret key. */
export interface ValueOrSecretRefInput {
  value?: string;
  secretKeyRef?: { name?: string; key?: string; optional?: boolean };
}

export interface WorkerProxyConfigInput {
  http?: ValueOrSecretRefInput;
  https?: ValueOrSecretRefInput;
  noProxy?: ValueOrSecretRefInput;
}

export interface WorkerHindsightConfigInput {
  enabled?: boolean;
  bank?: string;
  tag?: string;
  url?: string;
  profile?: string;
  autoRecall?: boolean;
  autoRetain?: boolean;
  turnSync?: boolean;
  apiKeySecretRef?: { name?: string; key?: string; optional?: boolean };
}

export interface WorkerA2AInput {
  enabled?: boolean;
  interruptMinSecs?: number;
  liveStdin?: boolean;
  liveIdleSecs?: number;
  mcpEnabled?: boolean;
  ackSecs?: number;
  forceSecs?: number;
  echo?: boolean;
  inboxTtlSecs?: number;
}

export interface WorkerStallPolicyInput {
  enabled?: boolean;
  threshold?: string;
  maxRetries?: number;
  backoff?: string;
  backoffMax?: string;
}

export interface WorkerConfigInput {
  gcMaxAgeDays?: number;
  stallMinutes?: number;
  launchTimeoutSecs?: number;
  shutdownGraceSecs?: number;
  defaultEffort?: string;
  maxRuntime?: string;
  stallPolicy?: WorkerStallPolicyInput;
  proxy?: WorkerProxyConfigInput;
  hindsight?: WorkerHindsightConfigInput;
  a2a?: WorkerA2AInput;
  sandbox?: {
    roPaths?: string[];
    envAllow?: string[];
  };
}

/** References a ConfigMap key (name/key/optional). */
export interface ConfigMapKeySelectorInput {
  name?: string;
  key?: string;
  optional?: boolean;
}

/** References a ConfigMap by name only. */
export interface ConfigMapReferenceInput {
  name?: string;
}

export interface CredentialSpec {
  name: string;
  secretRef: { name: string; key?: string };
  mountPath?: string;
  env?: string;
  fileMode?: number;
}

export interface CredentialInfo {
  name: string;
  secretRef: string;
  mountPath?: string;
  env?: string;
}

export interface CABundleSpec {
  configMapRef?: { name: string; key?: string };
  secretRef?: { name: string; key?: string };
}

export interface EngineTermsSpec {
  dataSharing?: boolean;
}

/** Paths and environment variables a run is granted inside its sandbox. */
export interface RunGrantsInput {
  roPaths?: string[];
  rwPaths?: string[];
  env?: string[];
}

export type RunSettingOrigin = 'job' | 'session' | 'project' | 'agent' | 'config';

export interface RunSettingEntry {
  name: string;
  origin: RunSettingOrigin;
}

export interface RunEffectiveSettings {
  grantsOrigin?: RunSettingOrigin;
  grants?: RunGrantsInput;
  credentials?: RunSettingEntry[];
  contexts?: RunSettingEntry[];
  skills?: RunSettingEntry[];
  mcpServers?: RunSettingEntry[];
  instructionsOrigins?: RunSettingOrigin[];
}

export interface AssemblySkillInput {
  name: string;
  git?: {
    repository: string;
    ref?: string;
    path?: string;
    names?: string[];
    depth?: number;
    recurseSubmodules?: boolean;
    secretRef?: { name: string };
  };
}

export interface AssemblyPluginInput {
  name: string;
  target?: string;
  options?: Record<string, unknown>;
}

export interface MCPServerInput {
  name: string;
  package: string;
  args?: string[];
  env?: Record<string, string>;
}

export interface CompactionInput {
  auto?: boolean;
  thresholdTokens?: number;
  keepTokens?: number;
  model?: string;
  instructions?: string;
  beforeRetry?: boolean;
}

export interface JobCompactionInput {
  beforeRetry?: boolean;
}

/** A seed patch source; exactly one of text or configMapKeyRef is set. */
export interface JobFromPatchInput {
  text?: string;
  configMapKeyRef?: { name: string; key?: string; optional?: boolean };
}

export interface QuotaInfo {
  maxJobStarts?: number;
  windowSeconds?: number;
}

export interface ProxyConfigInfo {
  httpProxy?: string;
  httpsProxy?: string;
  noProxy?: string;
}

export interface StorageClassInfo {
  name: string;
  provisioner: string;
  default: boolean;
}

export interface GitSyncConfig {
  enabled: boolean;
  interval?: string;
  policy?: string;
}

export interface GitSyncStatusInfo {
  name: string;
  commitHash?: string;
  lastSynced?: string;
}

export interface ServerStatusInfo {
  deploymentName?: string;
  serviceName?: string;
  url?: string;
  ready: boolean;
  port?: number;
  suspended: boolean;
  /** The Agent is being deleted; its pod has not ended yet. */
  deleting?: boolean;
  idleSince?: string;
  gitSyncStatuses?: GitSyncStatusInfo[];
}

export interface SkillGitInfo {
  repository: string;
  ref?: string;
  path?: string;
  names?: string[];
}

export interface SkillInfo {
  name: string;
  git?: SkillGitInfo;
}

export interface PluginInfo {
  name: string;
  target?: string;
  options?: Record<string, unknown>;
}

// Context types
export interface ContextSyncConfig {
  enabled: boolean;
  interval?: string;
  policy?: string;
}

export interface ContextGitSource {
  repository: string;
  ref?: string;
  path?: string;
  depth?: number;
  recurseSubmodules?: boolean;
  secretRef?: { name: string };
  sync?: ContextSyncConfig;
}

export interface ContextConfigMapSource {
  name: string;
  key?: string;
  optional?: boolean;
}

export interface ContextUrlSource {
  source: string;
  headers?: Record<string, string>;
  secretRef?: { name: string };
  insecureSkipTLSVerify?: boolean;
  timeout?: number;
}

export interface ContextSkillSource {
  repository: string;
  ref?: string;
  path?: string;
  names?: string[];
  depth?: number;
  recurseSubmodules?: boolean;
  secretRef?: { name: string };
}

export interface ContextItem {
  name?: string;
  description?: string;
  type: string;
  mountPath?: string;
  fileMode?: number;
  text?: string;
  configMap?: ContextConfigMapSource;
  git?: ContextGitSource;
  runtime?: Record<string, never>;
  url?: ContextUrlSource;
  skill?: ContextSkillSource;
}

// ContextInfo is the read-only view of a context as returned by the server. It
// carries the source of each context exactly as configured, with no secret
// value: a URL's embedded credentials are removed and only a header flag is
// carried; a Git source names the credential Secret but never its value.
export interface ContextGitInfo {
  repository: string;
  ref?: string;
  path?: string;
  secretName?: string;
  sync?: GitSyncConfig;
}

export interface ContextConfigMapInfo {
  name: string;
  key?: string;
  optional?: boolean;
}

export interface ContextUrlInfo {
  source: string;
  secretName?: string;
  hasHeaders?: boolean;
  hasCredentials?: boolean;
}

export interface ContextInfo {
  /** Stable id of this context within its list, used to load its content. */
  id?: string;
  name?: string;
  description?: string;
  type: string;
  mountPath?: string;
  fileMode?: number;
  text?: string;
  configMap?: ContextConfigMapInfo;
  git?: ContextGitInfo;
  runtime?: Record<string, never>;
  url?: ContextUrlInfo;
  skill?: ContextGitInfo;
  origin?: string;
}

export interface ContextFile {
  name: string;
  content: string;
  /** True when the file is binary; content is empty and size holds its length. */
  binary?: boolean;
  size?: number;
}

export interface ContextContentResponse {
  name?: string;
  type: string;
  content?: string;
  files?: ContextFile[];
  source?: string;
  truncated?: boolean;
  /** True when a single-file context is binary; content is empty and size holds its length. */
  binary?: boolean;
  size?: number;
}

// Orchestrator config
export interface OrchestratorA2AConfig {
  enabled?: boolean;
  port?: number;
  labels?: Record<string, string>;
}

/** Orchestrator supervisor tuning. */
export interface OrchestratorSupervisorConfig {
  heartbeatIntervalSecs?: number;
  staleHeartbeatSecs?: number;
  shutdownGraceSecs?: number;
  defaultSandbox?: boolean;
  claudeSessionArgs?: string;
}

/** Instructions injected into orchestrator sessions. */
export interface OrchestratorInstructionsConfig {
  global?: ConfigMapKeySelectorInput;
}

export interface OrchestratorRepoSyncConfig {
  periodSeconds?: number;
}

export interface OrchestratorPersistenceConfig {
  enabled?: boolean;
  size?: string;
  storageClassName?: string;
}

export interface OrchestratorPreviewConfig {
  portStart: number;
  portEnd: number;
}

export interface OrchestratorConfig {
  a2a?: OrchestratorA2AConfig;
  preview?: OrchestratorPreviewConfig;
  repoSync?: OrchestratorRepoSyncConfig;
  persistence?: OrchestratorPersistenceConfig;
  supervisor?: OrchestratorSupervisorConfig;
  instructions?: OrchestratorInstructionsConfig;
}

export interface OrchestratorStatus {
  deploymentReady?: boolean;
  repoSyncReady?: boolean;
  services?: string[];
  pvcs?: string[];
}

/** The spec of an Agent as Kubernetes stores it (the fields the console edits). */
export interface AgentSpecInput {
  hosts?: AgentHost[];
  profile?: string;
  engine?: 'opencode' | 'antigravity' | 'claude-code';
  engineTerms?: EngineTermsSpec;
  kubeadpImage?: string;
  command?: string[];
  templateRef?: { name: string; omit?: string[] };
  teamRef?: { name: string };
  projects?: Array<{ name: string }>;
  workspaceDir?: string;
  maxConcurrentJobs?: number;
  suspend?: boolean;
  standby?: StandbyInfo;
  updatePolicy?: UpdatePolicyInfo;
  persistence?: CreatePersistenceConfig;
  quota?: QuotaInfo & { provider?: Record<string, unknown> };
  compaction?: CompactionInput;
  worker?: WorkerConfigInput;
  sessions?: OrchestratorConfig;
  orchestrator?: OrchestratorConfig;
  port?: number;
  extraPorts?: { name: string; port: number; protocol?: string }[];
  proxy?: ProxyConfigInfo;
  caBundle?: CABundleSpec;
  imagePullSecrets?: { name: string }[];
  credentials?: CredentialSpec[];
  config?: Record<string, unknown>;
  configRef?: {
    configMapRef?: { name?: string; key?: string };
    secretRef?: { name?: string; key?: string };
  };
  instructions?: {
    global?: ConfigMapKeySelectorInput;
  };
  share?: {
    enabled?: boolean;
    expiresAt?: string;
    allowedIPs?: string[];
  };
  plugins?: AssemblyPluginInput[];
  podSpec?: AgentPodSpec;
}

export type AgentTemplateSpecInput = Omit<
  AgentSpecInput,
  'templateRef' | 'profile' | 'port' | 'suspend' | 'standby' | 'projects' | 'access'
> & { projectRef?: { name: string } };

/** A JSON merge patch of a spec; null removes a field. */
export interface SpecPatch {
  generation?: number;
  spec: Record<string, unknown>;
}

export type AgentHost = 'jobs' | 'sessions';
export const ALL_AGENT_HOSTS: AgentHost[] = ['jobs', 'sessions'];

export function agentHostsJobs(a?: { hosts?: AgentHost[] } | null): boolean {
  if (!a || !a.hosts || a.hosts.length === 0) return true;
  return a.hosts.includes('jobs');
}

export function agentHostsSessions(a?: { hosts?: AgentHost[] } | null): boolean {
  if (!a || !a.hosts || a.hosts.length === 0) return true;
  return a.hosts.includes('sessions');
}

export function formatHosts(hosts?: AgentHost[]): string {
  const eff = !hosts || hosts.length === 0 ? ALL_AGENT_HOSTS : hosts;
  const parts: string[] = [];
  if (eff.includes('jobs')) parts.push('Jobs');
  if (eff.includes('sessions')) parts.push('Sessions');
  return parts.join(', ');
}

const ENGINE_DISPLAY_NAMES: Record<string, string> = {
  antigravity: 'Antigravity',
  opencode: 'OpenCode',
  'claude-code': 'Claude Code',
};

/** Returns the human-readable display name for an engine identifier. */
export function engineDisplayName(engine?: string | null): string {
  if (!engine) return '';
  return ENGINE_DISPLAY_NAMES[engine.toLowerCase()] ?? engine;
}

// Access core value/status types (used inside Job/Session/CronJob specs).
export type AccessRoleKind = 'Role' | 'ClusterRole';

export interface AccessRoleRef {
  kind: AccessRoleKind;
  name: string;
  namespace?: string;
}

export interface AccessRule {
  namespace?: string;
  apiGroups?: string[];
  resources?: string[];
  resourceNames?: string[];
  verbs?: string[];
}

export interface AccessSpec {
  roles?: AccessRoleRef[];
  rules?: AccessRule[];
}

export type AccessBindingState = 'granted' | 'pending' | 'refused';

export interface AccessBinding {
  kind: AccessRoleKind;
  name: string;
  namespace?: string;
  state: AccessBindingState;
  reason?: string;
}

export interface AccessStatus {
  serviceAccountName?: string;
  bindings?: AccessBinding[];
}
