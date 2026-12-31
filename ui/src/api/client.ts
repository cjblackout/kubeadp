import type {
  A2AAuditQueryResponse,
  A2ADirectoryResponse,
  AccessDiscoveryResponse,
  ProjectRepoResponse,
  ProjectResponse,
  SessionSummaryResponse,
  SystemLogsResponse,
  TeamSessionResponse,
  TokenUsageResponse,
} from './generated';
export type {
  A2AAuditQueryResponse,
  A2ADirectoryResponse,
  AccessDiscoveryResponse,
  SystemLogsResponse,
} from './generated';
export type Project = ProjectResponse;
export type ProjectRepo = ProjectRepoResponse;
export type SessionSummary = SessionSummaryResponse;
export type TeamSession = TeamSessionResponse;
export type TokenUsage = TokenUsageResponse;

import type {
  A2AAuditEntry,
  A2ACanMessageResponse,
  A2ARunRef,
  AccessAPIGroup,
  AccessAPIResource,
  AgentQuotaSummary,
  AgentReference,
  CleanupConfig,
  Condition,
  ContextConfigMapSource,
  ContextContentResponse,
  ContextFile,
  CreateAgentSessionRequest,
  CredentialInfo,
  GitSyncConfig,
  GitSyncStatusInfo,
  LogEvent,
  NamespaceList,
  Pagination,
  PluginInfo,
  ProxyConfigInfo,
  QuotaInfo,
  RoleRequest,
  RoleUser,
  ServerStatusInfo,
  SetRoleAvailableRequest,
  ShareStatusInfo,
  ShareTokenResponse,
  StandbyInfo,
  SystemImageConfig,
  SystemLogSource,
  UpdatePolicyInfo,
  UpdateShareRequest,
} from './generated';
export type {
  A2AAuditEntry,
  A2ACanMessageResponse,
  A2ARunRef,
  AccessAPIGroup,
  AccessAPIResource,
  AgentQuotaSummary,
  AgentReference,
  CleanupConfig,
  Condition,
  ContextConfigMapSource,
  ContextContentResponse,
  ContextFile,
  CreateAgentSessionRequest,
  CredentialInfo,
  GitSyncConfig,
  GitSyncStatusInfo,
  LogEvent,
  NamespaceList,
  Pagination,
  PluginInfo,
  ProxyConfigInfo,
  QuotaInfo,
  RoleRequest,
  RoleUser,
  ServerStatusInfo,
  SetRoleAvailableRequest,
  ShareStatusInfo,
  ShareTokenResponse,
  StandbyInfo,
  SystemImageConfig,
  SystemLogSource,
  UpdatePolicyInfo,
  UpdateShareRequest,
} from './generated';

import { AUTH_REQUIRED_EVENT, providerDown, refreshToken } from '../auth';
// API Client for kubeadp

const API_BASE = '/api/v1';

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

export interface JobAction {
  id?: string;
  type: string;
  by?: string;
  time?: string;
  result?: string;
  error?: string;
}

export interface JobActionRequest {
  id: string;
  type: string;
  by?: string;
  prompt?: string;
  only?: string[];
  exclude?: string[];
  files?: string[];
  model?: string;
  compact?: boolean;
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

export interface WorkerJobStatus {
  status?: string;
  engine?: string;
  model?: string;
  elapsedSeconds?: number;
  conversationId?: string;
  branch?: string;
  worktree?: string;
  commit?: string;
  commits?: string[];
  startedAt?: string;
  finishedAt?: string;
  result?: string;
  usage?: { input?: number; output?: number; reasoning?: number; cache?: number };
  cost?: string;
  diff?: DiffStat;
  todo?: TodoItem[];
  pendingPermissions?: number;
  lastAction?: JobAction;
  live?: {
    pidAlive?: boolean;
    pidStartTimeMatch?: boolean;
    lastActivityAt?: string;
    childCount?: number;
    hasBusyChild?: boolean;
    /** The conversation is compacted before a retry starts. */
    compacting?: boolean;
  };
}

export interface JobStallStatus {
  enabled?: boolean;
  phase?: string;
  attempt?: number;
  maxRetries?: number;
  lastStalledAt?: string;
  nextActionAt?: string;
  lastRecoveredAt?: string;
  abortedAt?: string;
  message?: string;
}

export interface Job {
  hindsightBank?: string;
  hindsightMemory?: { bank?: string; lastSuccessfulSave?: string; waitingItems?: number; lastError?: string };
  name: string;
  namespace: string;
  phase: string;
  displayName?: string;
  description?: string;
  agentRef?: AgentReference;
  project?: string;
  repository?: string;
  model?: string;
  timeout?: string;
  session?: SessionInfo;
  jobId?: string;
  worker?: WorkerJobStatus;
  stall?: JobStallStatus;
  actionRequests?: JobActionRequest[];
  actions?: JobAction[];
  trackerTask?: string;
  trackerUrl?: string;
  startTime?: string;
  completionTime?: string;
  duration?: string;
  createdAt: string;
  /** When the next quota re-check of a held job is due. */
  quotaNextCheck?: string;
  conditions?: Condition[];
  labels?: Record<string, string>;
  resourceVersion?: string;
  generation?: number;
  /** The stored spec; present when a single agent was read. */
  spec?: AgentSpecInput;
  access?: AccessSpec;
  accessStatus?: AccessStatus;
  podSpec?: AgentPodSpec;
  /** Resolved run settings and their origins (status.effective). */
  effective?: RunEffectiveSettings;
}

export interface JobListResponse {
  jobs: Job[];
  total: number;
  pagination?: Pagination;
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

/** A seed patch source; exactly one of text or configMapKeyRef is set. */
export interface JobFromPatchInput {
  text?: string;
  configMapKeyRef?: { name: string; key?: string; optional?: boolean };
}

export interface CreateJobRequest {
  annotations?: Record<string, string>;
  name?: string;
  /** Human readable name; when name is empty the server derives the object name from it. */
  displayName?: string;
  description?: string;
  agentRef?: AgentReference;
  timeout?: string;
  project?: string;
  repository?: string;
  gitRef?: string;
  model?: string;
  effort?: string;
  sandbox?: boolean;
  addDirs?: string[];
  plan?: boolean;
  printTimeout?: string;
  proxy?: string;
  hindsight?: { enabled?: boolean; query?: string; turnSync?: boolean };
  fromPatch?: JobFromPatchInput;
  fromWorktree?: string;
  maxRuntime?: string;
  stallPolicy?: WorkerStallPolicyInput;
  compaction?: JobCompactionInput;
  contexts?: ContextItem[];
  access?: AccessSpec;
  grants?: RunGrantsInput;
  skills?: AssemblySkillInput[];
  mcpServers?: MCPServerInput[];
  instructions?: ConfigMapKeySelectorInput;
  credentials?: CredentialSpec[];
}

export interface CreateVolumePersistence {
  deletionPolicy?: DeletionPolicy;
  storageClassName?: string;
  size?: string;
}

export type DeletionPolicy = 'Delete' | 'Retain';

export interface CreatePersistenceConfig {
  /** @deprecated Use sessions.deletionPolicy and workspace.deletionPolicy. */
  deletionPolicy?: DeletionPolicy;
  sessions?: CreateVolumePersistence;
  workspace?: CreateVolumePersistence;
}

export interface StorageClassInfo {
  name: string;
  provisioner: string;
  default: boolean;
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

import type { AgentPodSpec } from '../components/pod/types';
import type { OpenAPISchemaNode } from '../components/pod/schemaValidator';

export type { AgentPodSpec };

export interface WorkerCapacityStatus {
  maxParallel?: number;
  running?: number;
}

export interface WorkerDiskStatus {
  totalBytes?: number;
  freeBytes?: number;
}

export interface WorkerVolumeStorage {
  usedBytes?: number;
  requestedBytes?: number;
}

export interface WorkerStorageStatus {
  measuredAt?: string;
  sessions?: WorkerVolumeStorage;
  workspace?: WorkerVolumeStorage;
  engines?: Record<string, number>;
  totalBytes?: number;
}

export interface WorkerEngineAuthState {
  engine: string;
  state: string;
}

export interface WorkerAuthStatus {
  state?: string;
  engines?: WorkerEngineAuthState[];
}

export interface WorkerCapability {
  engine: string;
  transport?: string;
  endpoints?: Record<string, string>;
}

export interface WorkerQuotaStatus {
  group: string;
  window?: string;
  remainingPercent?: number;
  resetsAt?: string;
}

export interface WorkerProjectStatus {
  name: string;
  branch?: string;
  head?: string;
  lastSync?: string;
  jobs?: number;
}

export interface WorkerStatus {
  version?: string;
  ready?: boolean;
  lastSyncTime?: string;
  oomKillCount?: number;
  lastOOMKillAt?: string;
  capacity?: WorkerCapacityStatus;
  disk?: WorkerDiskStatus;
  storage?: WorkerStorageStatus;
  auth?: WorkerAuthStatus;
  capabilities?: WorkerCapability[];
  models?: string[];
  quota?: WorkerQuotaStatus[];
  projects?: WorkerProjectStatus[];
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

export interface WorkerStallPolicyInput {
  enabled?: boolean;
  threshold?: string;
  maxRetries?: number;
  backoff?: string;
  backoffMax?: string;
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

/** References a ConfigMap key (name/key/optional). */
export interface ConfigMapKeySelectorInput {
  name?: string;
  key?: string;
  optional?: boolean;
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

export interface CABundleSpec {
  configMapRef?: { name: string; key?: string };
  secretRef?: { name: string; key?: string };
}

export interface EngineTermsSpec {
  dataSharing?: boolean;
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

export interface MCPServerInput {
  name: string;
  package: string;
  args?: string[];
  env?: Record<string, string>;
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

export type CapabilitySupport = 'native' | 'emulated' | 'unsupported';

export interface EngineCapabilities {
  engine: string;
  endpoints: Record<string, CapabilitySupport>;
}

/** The worker reports one capability matrix per engine. */
export interface CapabilitiesResponse {
  capabilities: EngineCapabilities[];
}

/** Picks the matrix of one engine (falls back to the first one reported). */
export function capabilitiesFor(
  resp: CapabilitiesResponse | null | undefined,
  engine?: string,
): EngineCapabilities | undefined {
  const list = resp?.capabilities ?? [];
  return list.find((c) => c.engine === (engine || 'opencode')) ?? list[0];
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

export interface ModelEntry {
  id: string;
  name?: string;
  provider?: string;
}

export interface QuotaEntry {
  name: string;
  used?: number;
  limit?: number;
  remaining?: number;
  percent?: number;
}

export interface QuotaResponse {
  buckets?: QuotaEntry[];
  fetched_at?: string;
}

export type QuotaEnforcement = 'Off' | 'Audit' | 'Warn' | 'Strict';

export type QuotaWindowName =
  | 'five_hour'
  | 'weekly'
  | 'weekly_opus'
  | 'weekly_sonnet'
  | 'weekly_oauth_apps'
  | 'extra_usage'
  | 'requests_per_minute'
  | 'tokens_per_minute'
  | 'budget';

export type QuotaSource = 'native' | 'ledger' | 'none';

export type QuotaVia = 'probe' | 'passive' | 'ledger';

export type QuotaProviderStatus = 'allowed' | 'rejected' | 'unknown';

export interface QuotaWindow {
  name: QuotaWindowName;
  group: string;
  used_percent: number;
  remaining_percent: number;
  resets_at: string;
  provider_status: QuotaProviderStatus;
  /** Set by the worker/operator when the window's reset time has already passed. */
  stale?: boolean;
}

export interface QuotaSnapshot {
  engine: string;
  account_key: string;
  provider?: string;
  source: QuotaSource;
  via: QuotaVia;
  fetched_at: string;
  note?: string;
  windows: QuotaWindow[];
  /** Set by the worker/operator when the snapshot is expired (age or a passed window reset). */
  stale?: boolean;
}

export interface QuotaDecision {
  mode: QuotaEnforcement;
  allowed: boolean;
  would_deny: boolean;
  reasons: string[];
  can_use_percent: number;
  stale: boolean;
  refreshed: boolean;
}

export interface QuotaLastDecision {
  time: string;
  allowed: boolean;
  wouldDeny: boolean;
  reason?: string;
}

export interface QuotaAgentStatus {
  canUsePercent: number;
  lastDecision?: QuotaLastDecision;
  auditWouldDenyCount: number;
  denyCount: number;
  holdCount: number;
  fetchedAt: string;
}

export interface AgentQuota {
  enforcement: QuotaEnforcement;
  snapshots: QuotaSnapshot[];
  decision: QuotaDecision;
  status: QuotaAgentStatus;
}

/** Compact quota view the server attaches to Agent list/detail items (no extra request). */
export interface ProjectEntry {
  name: string;
  path?: string;
  source?: string;
  branch?: string;
  head?: string;
  shallow?: boolean;
  checkout_time?: string;
  jobs_count?: number;
}

// WorkerJob is a job record of the Agent's kubeadp-agent worker (REST: agents/{name}/worker/jobs).
export interface WorkerJob {
  job_id: string;
  project?: string;
  prompt?: string;
  engine?: string;
  status: string;
  created_at?: string;
  started_at?: string;
  completed_at?: string;
  error?: string;
}

export interface AuthProviderStatus {
  id: string;
  authenticated: boolean;
  auth_type?: string;
}

export interface AuthField {
  name: string;
  label: string;
  secret?: boolean;
}

export interface AuthMethod {
  id: string;
  label: string;
  type: 'api' | 'oauth_code' | 'oauth_auto' | string;
  fields?: AuthField[];
}

export interface AuthProvider {
  id: string;
  name: string;
  configured: boolean;
  auth_type?: string;
  methods: AuthMethod[];
}

export interface AuthMethodsResponse {
  engine: string;
  providers: AuthProvider[];
}

export interface AuthCredentialsRequest {
  provider: string;
  method?: string;
  api_key: string;
}

export interface AuthCredentialsResponse {
  authenticated: boolean;
  engine?: string;
  provider?: string;
}

export interface AuthDeleteResponse {
  deleted: boolean;
  engine?: string;
  provider?: string;
}

export interface AuthStatusResponse {
  authenticated: boolean;
  engine?: string;
  user?: string;
  engines?: Record<string, string>;
  providers?: AuthProviderStatus[];
}

/**
 * The result of starting a worker's NATIVE engine login flow.
 *
 * The worker wire returns the engine's OAuth URL under `oauth_url` (snake
 * case, matching the antigravity-era contract); the UI normalizes it to `url`. For a
 * device-code engine (opencode) `code` is the verification code the user
 * must enter on the provider's page; `engine` names the engine that owns the
 * flow so the UI can render engine-specific guidance.
 */
export interface AuthStartResponse {
  /** true when the engine already holds valid credentials (nothing to do). */
  authenticated?: boolean;
  /** The OAuth / device URL the user should open (normalized from `oauth_url`). */
  url?: string;
  /** The raw snake-case OAuth URL carried by the worker wire (antigravity-era contract). */
  oauth_url?: string;
  /** The device/verification code to enter on the provider's page, when the
   *  engine's NATIVE flow is a device-code flow (opencode). */
  code?: string;
  /** The engine that owns the flow ("antigravity" | "opencode" | "claude-code"). */
  engine?: string;
  /** OAuth flow mode: "code" (paste back) or "auto" (device-code / polling). */
  flow_type?: 'code' | 'auto' | string;
  /** Engine guidance / instructions printed during the flow start. */
  prompt?: string;
}

export interface AuthStartRequest {
  provider?: string;
  method?: string;
}

/**
 * Normalizes the worker's `oauth_url` (snake case, antigravity-era wire contract) into
 * the camelCase `url` the rest of the UI consumes, so the auth tab can render
 * the actionable link regardless of engine.
 */
export function normalizeAuthStart(res: AuthStartResponse): AuthStartResponse {
  if (!res.url && res.oauth_url) {
    res.url = res.oauth_url;
  }
  return res;
}

export interface GCRequest {
  dry_run?: boolean;
}

export interface GCResult {
  removed_jobs?: number;
  freed_bytes?: number;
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

export interface Agent {
  hindsightMemory?: { bank?: string; lastSuccessfulSave?: string; waitingItems?: number; lastError?: string };
  name: string;
  namespace: string;
  hosts?: AgentHost[];
  teamRef?: { name: string };
  peerGroup?: string;
  kubeadpImage?: string;
  port?: number;
  extraPorts?: { name: string; port: number; protocol?: string }[];
  proxy?: ProxyConfigInfo;
  caBundle?: string;
  imagePullSecrets?: string[];
  suspend?: boolean;
  profile?: string;
  engine?: 'opencode' | 'antigravity' | 'claude-code';
  engineSource?: 'spec' | 'default';
  worker?: WorkerConfigInput;
  sessions?: OrchestratorConfig;
  orchestrator?: OrchestratorConfig;
  orchestratorStatus?: OrchestratorStatus;
  templateRef?: AgentReference;
  /** What the agent takes from its template and from the platform defaults. */
  inherited?: Array<{ field: string; from: 'template' | 'platform' }>;
  projects?: Array<{ name: string }>;
  workspaceDir?: string;
  credentialsCount: number;
  pluginsCount: number;
  maxConcurrentJobs?: number;
  runningJobs?: number;
  sessionsCount?: number;
  quota?: QuotaInfo;
  quotaStatus?: AgentQuotaSummary;
  compaction?: CompactionInput;
  credentials?: CredentialInfo[];
  plugins?: PluginInfo[];
  config?: Record<string, unknown>;
  createdAt: string;
  labels?: Record<string, string>;
  standby?: StandbyInfo;
  updatePolicy?: UpdatePolicyInfo;
  conditions?: Condition[];
  serverStatus?: ServerStatusInfo;
  workerStatus?: WorkerStatus;
  persistence?: CreatePersistenceConfig;
  resourceVersion?: string;
  generation?: number;
  podSpec?: AgentPodSpec;
  /** The stored spec; present when a single agent was read. */
  spec?: AgentSpecInput;
}

export interface AgentTemplate {
  name: string;
  namespace: string;
  /** The team or project the template is for; without both it is for every agent. */
  teamRef?: { name: string };
  projectRef?: { name: string };
  hosts?: AgentHost[];
  engine?: 'opencode' | 'antigravity' | 'claude-code';
  worker?: WorkerConfigInput;
  sessions?: OrchestratorConfig;
  orchestrator?: OrchestratorConfig;
  kubeadpImage?: string;
  command?: string[];
  workspaceDir?: string;
  maxConcurrentJobs?: number;
  credentialsCount: number;
  pluginsCount: number;
  credentials?: CredentialInfo[];
  plugins?: PluginInfo[];
  config?: Record<string, unknown>;
  createdAt: string;
  labels?: Record<string, string>;
  conditions?: Condition[];
  agentCount: number;
  podSpec?: AgentPodSpec;
  generation?: number;
  /** The stored spec; present when a single template was read. */
  spec?: AgentTemplateSpecInput;
  updatePolicy?: UpdatePolicyInfo;
}

export interface AgentSessionSpec {
  agentRef?: string;
  project?: string;
  model?: string;
  displayName?: string;
  repoURL?: string;
  repoRef?: string;
  sessionID?: string;
  remoteName?: string;
  claudeArgs?: string[];
  instructionsName?: string;
  instructionsKey?: string;
  sandbox?: boolean;
  grantsROPaths?: string[];
  grantsRWPaths?: string[];
  grantsEnv?: string[];
  readinessPollSecs?: number;
  hangTimeoutSecs?: number;
  killGraceSecs?: number;
  maxCrashes?: number;
  crashWindowSecs?: number;
  failedCooldownSecs?: number;
  suspended?: boolean;
}

// The state of the session's remote control as reported in its status.
// state is one of NotSupported (the engine cannot do it), Off, Pending,
// On (name and url are filled) or Unavailable (message carries the reason).
export interface AgentSessionRemoteControlStatus {
  state: string;
  name?: string;
  url?: string;
  message?: string;
}

/** The stored AgentSession spec (nested shape of the CRD). */
export interface AgentSessionRawSpec {
  agentRef?: { name: string };
  project?: string;
  model?: string;
  acceptTerms?: boolean;
  displayName?: string;
  repository?: string;
  baseBranch?: string;
  /** Repository setting of 2026.12.1; the form carries it along. */
  repo?: { url?: string; ref?: string; secretRef?: { name?: string } };
  sessionId?: string;
  remoteName?: string;
  claudeArgs?: string[];
  instructions?: { name?: string; key?: string; optional?: boolean };
  sandbox?: boolean;
  remoteControl?: boolean;
  grants?: {
    roPaths?: string[];
    rwPaths?: string[];
    env?: string[];
    team?: boolean;
  };
  contexts?: ContextItem[];
  skills?: AssemblySkillInput[];
  mcpServers?: MCPServerInput[];
  readinessPollSecs?: number;
  hangTimeoutSecs?: number;
  killGraceSecs?: number;
  maxCrashes?: number;
  crashWindowSecs?: number;
  failedCooldownSecs?: number;
  suspended?: boolean;
  hindsight?: {
    enabled?: boolean;
    bank?: string;
    tag?: string;
    autoRetain?: boolean;
    turnSync?: boolean;
  };
  access?: AccessSpec;
  credentials?: CredentialSpec[];
}

export interface AgentSession {
  share?: ShareStatusInfo;
  hindsightBank?: string;
  hindsightMemory?: { bank?: string; lastSuccessfulSave?: string; waitingItems?: number; lastError?: string };
  name: string;
  /** Names the folder and the branch of the session. */
  id?: string;
  repository?: string;
  branch?: string;
  baseBranch?: string;
  workDir?: string;
  namespace: string;
  agentName: string;
  displayName?: string;
  project?: string;
  engine?: string;
  phase: string;
  pid?: number;
  startTime?: string;
  uptimeSecs?: number;
  restartCount?: number;
  lastExitReason?: string;
  lastHealthResult?: string;
  paused: boolean;
  controlled: boolean;
  // Status of the session's remote control (absent for engines that
  // cannot do it, e.g. OpenCode).
  remoteControl?: AgentSessionRemoteControlStatus;
  engineReady?: boolean;
  createdAt: string;
  conditions?: Condition[];
  configHash?: string;
  resourceVersion?: string;
  generation?: number;
  access?: AccessSpec;
  accessStatus?: AccessStatus;
  spec?: AgentSessionSpec;
  /** The stored spec (nested shape), for carrying along fields the form does not show. */
  rawSpec?: AgentSessionRawSpec;
  /** Resolved run settings and their origins (status.effective). */
  effective?: RunEffectiveSettings;
}

export interface AgentSessionListResponse {
  sessions: AgentSession[];
  total: number;
  pagination?: Pagination;
}

export interface TeamJob {
  name: string;
  displayName?: string;
  state: string;
}

export interface TeamMember {
  name: string;
  hosts: AgentHost[];
  engine?: 'opencode' | 'antigravity' | 'claude-code';
  engineSource?: 'spec' | 'default';
  ready: boolean;
  suspended: boolean;
  activeJobs: number;
  sessions?: TeamSession[];
}

export interface TeamJobCounts {
  running: number;
  queued: number;
}

export interface TeamA2ASpec {
  enabled?: boolean;
}

export interface TeamSpec {
  displayName?: string;
  description?: string;
  a2a?: TeamA2ASpec;
}

export interface CreateTeamRequest extends TeamSpec {
  name: string;
}

export interface Team {
  group: string;
  namespace?: string;
  valid: boolean;
  status?: 'Healthy' | 'Incomplete' | 'Unavailable';
  reason?: string;
  members: TeamMember[];
  jobs: TeamJobCounts;
  conditions?: Condition[];
  displayName?: string;
  description?: string;
  spec?: TeamSpec;
  createdAt?: string;
}

export interface TeamListResponse {
  teams: Team[];
  total: number;
}

export interface AgentTemplateListResponse {
  templates: AgentTemplate[];
  total: number;
  pagination?: Pagination;
}

export interface AgentListResponse {
  agents: Agent[];
  total: number;
  pagination?: Pagination;
}

export interface ConfigResponse {
  name: string;
  createdAt: string;
  systemImage?: SystemImageConfig;
  cleanup?: CleanupConfig;
  proxy?: ProxyConfigInfo;
  workerDefaults?: WorkerConfigInput;
  jobDefaults?: {
    effort?: string;
    sandbox?: boolean;
    proxy?: string;
    hindsight?: { enabled?: boolean; query?: string; turnSync?: boolean };
  };
  labels?: Record<string, string>;
  /** The stored KubeadpConfig spec, for carrying along fields the form does not show. */
  rawSpec?: Record<string, unknown>;
  generation?: number;
}

// CronJob types
export interface CronJobTemplateInfo {
  description?: string;
  agentRef?: AgentReference;
  project?: string;
  repository?: string;
  access?: AccessSpec;
  contexts?: ContextItem[];
  /** The stored JobSpec of the template, for carrying along fields the form does not show. */
  spec?: Record<string, unknown>;
}

export interface CronJob {
  name: string;
  namespace: string;
  schedule: string;
  timeZone?: string;
  concurrencyPolicy: string;
  suspend: boolean;
  maxRetainedJobs?: number;
  startingDeadlineSeconds?: number;
  active: number;
  lastScheduleTime?: string;
  lastSuccessfulTime?: string;
  nextScheduleTime?: string;
  totalExecutions: number;
  jobTemplate: CronJobTemplateInfo;
  /** The stored CronJobSpec, for carrying along fields the form does not show. */
  spec?: Record<string, unknown>;
  createdAt: string;
  labels?: Record<string, string>;
  conditions?: Condition[];
  resourceVersion?: string;
  generation?: number;
}

export interface CronJobListResponse {
  cronJobs: CronJob[];
  total: number;
  pagination?: Pagination;
}

export interface CreateCronJobRequest {
  name?: string;
  schedule: string;
  timeZone?: string;
  concurrencyPolicy?: string;
  suspend?: boolean;
  /** Create no Job when the submission is refused. */
  skipOnFailure?: boolean;
  /** Metadata annotations for created Jobs (e.g. the quota-override of "Start Anyway"). */
  jobTemplateAnnotations?: Record<string, string>;
  startingDeadlineSeconds?: number;
  maxRetainedJobs?: number;
  /** Display name of the created jobs. */
  displayName?: string;
  description?: string;
  agentRef?: AgentReference;
  timeout?: string;
  project?: string;
  repository?: string;
  gitRef?: string;
  model?: string;
  effort?: string;
  plan?: boolean;
  sandbox?: boolean;
  addDirs?: string[];
  printTimeout?: string;
  proxy?: string;
  hindsight?: { enabled?: boolean; query?: string; turnSync?: boolean };
  fromPatch?: JobFromPatchInput;
  fromWorktree?: string;
  maxRuntime?: string;
  stallPolicy?: WorkerStallPolicyInput;
  compaction?: JobCompactionInput;
  contexts?: ContextItem[];
  access?: AccessSpec;
  grants?: RunGrantsInput;
  skills?: AssemblySkillInput[];
  mcpServers?: MCPServerInput[];
  instructions?: ConfigMapKeySelectorInput;
  credentials?: CredentialSpec[];
}

export type AuthMode = 'token' | 'oidc' | 'anonymous' | 'disabled';

export interface ServerInfo {
  version: string;
  auth?: {
    mode: AuthMode;
  };
}

// Log streaming event types
export class ApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly requestId?: string;
  /** Seconds from a Retry-After response header, when present. */
  retryAfter?: number;

  constructor(status: number, message: string, code?: string, requestId?: string) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.requestId = requestId;
  }
}

export function isNotFoundError(error: unknown): boolean {
  if (error instanceof ApiError) return error.status === 404;
  return (error as { status?: number })?.status === 404;
}

export function isForbiddenError(error: unknown): boolean {
  if (error instanceof ApiError) return error.status === 403;
  return (error as { status?: number })?.status === 403;
}

export function isConflictError(error: unknown): boolean {
  if (error instanceof ApiError) return error.status === 409;
  return (error as { status?: number })?.status === 409;
}

/** Builds a typed ApiError from a failed response, preferring the server's message. */
export async function httpError(res: Response): Promise<ApiError> {
  // The server answers with JSON ({message|error, code}) or, for authorization refusals, plain text.
  const raw = await res.text().catch(() => '');
  const requestId = res.headers?.get('X-Request-Id')?.trim() || undefined;
  let message = '';
  let code: string | undefined;
  try {
    const body = JSON.parse(raw);
    message = body?.message || body?.error || '';
    if (typeof body?.code === 'string') code = body.code;
  } catch {
    message = raw.trim().slice(0, 300);
  }
  return new ApiError(res.status, message || `HTTP ${res.status}`, code, requestId);
}

/** react-query retry policy: never retry a 4xx answer or 501 Not Implemented (nothing will change), retry others twice. */
export function retryUnlessClientError(failureCount: number, error: unknown): boolean {
  const status = (error as { status?: number })?.status;
  if (status !== undefined && ((status >= 400 && status < 500) || status === 501)) return false;
  return failureCount < 2;
}

async function fetchChecked(path: string, options?: RequestInit): Promise<Response> {
  const doFetch = () =>
    fetch(`${API_BASE}${path}`, {
      ...options,
      headers: {
        'Content-Type': 'application/json',
        ...options?.headers,
      },
    });

  let response = await doFetch();

  if (response.status === 401) {
    // One retry with a refreshed OIDC token; the shared refresh also reports a
    // provider outage instead of signing the user out.
    const refreshed = await refreshToken();
    if (refreshed) {
      response = await doFetch();
    }
    if (response.status === 401) {
      // The provider being down is not a sign-out: the session is still valid
      // and the banner explains. A real 401 asks for a login.
      if (providerDown() === null && typeof window !== 'undefined') {
        window.dispatchEvent(new Event(AUTH_REQUIRED_EVENT));
      }
      throw await httpError(response);
    }
  }

  if (!response.ok) {
    const err = await httpError(response);
    // Surface Retry-After (rate-limited refresh endpoints) on the thrown error.
    const retryAfter = response.headers.get('Retry-After');
    if (retryAfter) {
      const secs = Number(retryAfter);
      if (Number.isFinite(secs)) err.retryAfter = secs;
    }
    throw err;
  }

  return response;
}

export async function request<T>(path: string, options?: RequestInit): Promise<T> {
  const response = await fetchChecked(path, options);
  return response.status === 204 ? (undefined as T) : response.json();
}

/** Like request but returns the body as text (for endpoints that answer text/plain). */
export async function requestText(path: string, options?: RequestInit): Promise<string> {
  return (await fetchChecked(path, options)).text();
}

/** One entry of a worktree listing: type is f (file), d (directory) or l (symbolic link). */
export interface JobFileEntry {
  name: string;
  type: 'f' | 'd' | 'l' | string;
  size: number;
  mtime?: string;
}

function listQuery(params?: ListJobsParams): string {
  if (!params) return '';
  const sp = new URLSearchParams();
  if (params.name) sp.set('name', params.name);
  if (params.labelSelector) sp.set('labelSelector', params.labelSelector);
  if (params.state) sp.set('state', params.state);
  if (params.limit) sp.set('limit', params.limit.toString());
  if (params.offset !== undefined) sp.set('offset', params.offset.toString());
  if (params.sortBy) sp.set('sortBy', params.sortBy);
  if (params.sortOrder) sp.set('sortOrder', params.sortOrder);
  const s = sp.toString();
  return s ? `?${s}` : '';
}

const httpPost = <T>(p: string, body?: unknown) =>
  request<T>(p, body === undefined ? { method: 'POST' } : { method: 'POST', body: JSON.stringify(body) });
const httpPut = <T>(p: string, body: unknown) =>
  request<T>(p, { method: 'PUT', body: JSON.stringify(body) });
const httpPatch = <T>(p: string, body: unknown) =>
  request<T>(p, { method: 'PATCH', body: JSON.stringify(body) });
const httpDel = <T = void>(p: string) => request<T>(p, { method: 'DELETE' });

export const api = {
  // Info
  getInfo: () => request<ServerInfo>('/info'),
  getNamespaces: () => request<NamespaceList>('/namespaces'),

  // System control-plane logs
  getSystemLogSources: () => request<SystemLogsResponse>('/system/logs'),
  fetchSystemLogText: (
    pod: string,
    params?: { container?: string; tail?: number; previous?: boolean; sinceSeconds?: number },
  ) => {
    const sp = new URLSearchParams();
    if (params?.container) sp.set('container', params.container);
    if (params?.tail !== undefined) sp.set('tail', String(params.tail));
    if (params?.previous) sp.set('previous', 'true');
    if (params?.sinceSeconds !== undefined) sp.set('sinceSeconds', String(params.sinceSeconds));
    const qs = sp.toString();
    return requestText(`/system/logs/${encodeURIComponent(pod)}${qs ? `?${qs}` : ''}`);
  },
  getSystemLogStreamUrl: (
    pod: string,
    params?: { container?: string; tail?: number; previous?: boolean; sinceSeconds?: number },
  ): string => {
    const sp = new URLSearchParams();
    if (params?.container) sp.set('container', params.container);
    if (params?.tail !== undefined) sp.set('tail', String(params.tail));
    if (params?.previous) sp.set('previous', 'true');
    if (params?.sinceSeconds !== undefined) sp.set('sinceSeconds', String(params.sinceSeconds));
    sp.set('follow', 'true');
    const qs = sp.toString();
    return `${API_BASE}/system/logs/${encodeURIComponent(pod)}${qs ? `?${qs}` : ''}`;
  },

  // Jobs
  listAllJobs: (params?: ListJobsParams) =>
    request<JobListResponse>(`/jobs${listQuery(params)}`),

  listJobs: (namespace: string, params?: ListJobsParams) =>
    request<JobListResponse>(`/namespaces/${namespace}/jobs${listQuery(params)}`),

  getJob: (namespace: string, name: string) =>
    request<Job>(`/namespaces/${namespace}/jobs/${name}`),

  getJobYaml: (namespace: string, name: string) =>
    requestText(`/namespaces/${namespace}/jobs/${name}?output=yaml`),

  createJob: (namespace: string, job: CreateJobRequest) =>
    httpPost<Job>(`/namespaces/${namespace}/jobs`, job),

  /** Changes the display name of a job; the object name is immutable. */
  patchJobDisplayName: (namespace: string, name: string, displayName: string, generation?: number) =>
    httpPatch<Job>(`/namespaces/${namespace}/jobs/${name}`, { generation, spec: { displayName } }),

  /** Asks the server for the object name a session or job would derive from a
   * display name and agent, without creating anything. The naming rule lives
   * only on the server; the console never duplicates it. */
  previewObjectName: (namespace: string, resource: 'agentsessions' | 'jobs', displayName: string, agentName: string) =>
    httpPost<{ name: string }>(`/namespaces/${namespace}/${resource}/name-preview`, { displayName, agentName }),

  deleteJob: (namespace: string, name: string) =>
    httpDel<void>(`/namespaces/${namespace}/jobs/${name}`),

  stopJob: (namespace: string, name: string) =>
    httpPost<Job>(`/namespaces/${namespace}/jobs/${name}/stop`),

  // Job Actions
  retryJob: (namespace: string, name: string, prompt?: string, compact?: boolean, model?: string) =>
    httpPost<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/retry`, { prompt, compact, model }),

  killJob: (namespace: string, name: string) =>
    httpPost<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/kill`),

  commitJob: (namespace: string, name: string, message: string, only?: string[], exclude?: string[]) =>
    httpPost<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/commit`, { message, only, exclude }),

  discardJob: (namespace: string, name: string, files: string[]) =>
    httpPost<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/discard`, { files }),

  cleanJob: (namespace: string, name: string, force?: boolean, purgeLog?: boolean) =>
    httpPost<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/clean`, { force, purge_log: purgeLog }),

  reviewJob: (namespace: string, name: string, reviewerModel?: string) =>
    httpPost<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/review`, { reviewer_model: reviewerModel }),

  messageJob: (namespace: string, name: string, text: string) =>
    httpPost<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/message`, { text }),

  interruptJob: (namespace: string, name: string) =>
    httpPost<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/interrupt`),

  pauseJob: (namespace: string, name: string, paused: boolean) =>
    httpPost<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/pause`, { paused }),

  compactJob: (namespace: string, name: string) =>
    httpPost<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/compact`),

  forkJob: (namespace: string, name: string, prompt?: string, model?: string) =>
    httpPost<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/fork`, { prompt, model }),

  resumeJob: (namespace: string, name: string, prompt?: string) =>
    httpPost<{ status: string; actionId?: string }>(`/namespaces/${namespace}/jobs/${name}/resume`, { prompt }),

  unrevertJob: (namespace: string, name: string) =>
    httpPost<{ status: string; actionId?: string }>(`/namespaces/${namespace}/jobs/${name}/unrevert`),

  revertJob: (namespace: string, name: string, commit: string) =>
    httpPost<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/revert`, { commit }),

  getJobDiff: (namespace: string, name: string, stat?: boolean) =>
    requestText(`/namespaces/${namespace}/jobs/${name}/diff${stat ? '?stat=true' : ''}`),

  getRunFiles: (kind: 'jobs' | 'agentsessions', namespace: string, name: string, path?: string, depth?: number) => {
    const p = new URLSearchParams();
    if (path) p.set('path', path);
    if (depth) p.set('depth', depth.toString());
    const q = p.toString();
    return request<JobFileEntry[]>(`/namespaces/${namespace}/${kind}/${name}/files${q ? `?${q}` : ''}`);
  },

  getRunFile: async (kind: 'jobs' | 'agentsessions', namespace: string, name: string, path: string, lines?: string, maxBytes?: number): Promise<string> => {
    const p = new URLSearchParams({ path });
    if (lines) p.set('lines', lines);
    if (maxBytes) p.set('max_bytes', maxBytes.toString());
    return requestText(`/namespaces/${namespace}/${kind}/${name}/cat?${p.toString()}`);
  },

  /**
   * A portion of the job log as plain text. `offset` and `limit` are in bytes;
   * `next_offset` is where the next portion starts and `has_more` (when present)
   * says whether more follows.
   */
  getJobLog: (namespace: string, name: string, offset?: number, limit?: number) => {
    const p = new URLSearchParams();
    if (offset !== undefined) p.set('offset', offset.toString());
    if (limit !== undefined) p.set('limit', limit.toString());
    const q = p.toString();
    return request<{ log: string; next_offset: number; has_more?: boolean }>(`/namespaces/${namespace}/jobs/${name}/job-log${q ? `?${q}` : ''}`);
  },

  /**
   * The engine session as typed entries, from an offset on. `limit` caps the
   * read in bytes; `next_offset` is where the next portion starts.
   */
  getJobTranscript: (namespace: string, name: string, offset = 0, limit?: number) => {
    const p = new URLSearchParams({ 'format': 'json', offset: offset.toString() });
    if (limit !== undefined) p.set('limit', limit.toString());
    return request<{ entries: LogEntry[] | null; next_offset: number; has_more?: boolean }>(
      `/namespaces/${namespace}/jobs/${name}/job-log?${p.toString()}`,
    );
  },

  /** The final response of the engine in full. */
  getJobReport: (namespace: string, name: string) =>
    request<{ report: string }>(`/namespaces/${namespace}/jobs/${name}/report`),

  getJobTodo: (namespace: string, name: string) =>
    request<TodoItem[]>(`/namespaces/${namespace}/jobs/${name}/todo`),

  getJobPermissions: (namespace: string, name: string) =>
    request<string[]>(`/namespaces/${namespace}/jobs/${name}/permissions`),

  getJobExportUrl: (namespace: string, name: string, message?: string) => {
    const p = new URLSearchParams();
    if (message) p.set('message', message);
    const q = p.toString();
    return `${API_BASE}/namespaces/${namespace}/jobs/${name}/export${q ? `?${q}` : ''}`;
  },

  getJobEventsUrl: (namespace: string, name: string) =>
    `${API_BASE}/namespaces/${namespace}/jobs/${name}/events`,

  // Log streaming - returns an EventSource for SSE
  getJobLogsUrl: (namespace: string, name: string, container?: string) => {
    const params = new URLSearchParams();
    if (container) params.set('container', container);
    const queryString = params.toString();
    return `${API_BASE}/namespaces/${namespace}/jobs/${name}/logs${queryString ? `?${queryString}` : ''}`;
  },

  // Agents
  listAllAgents: (params?: FilterParams) =>
    request<AgentListResponse>(`/agents${listQuery(params)}`),

  listAgents: (namespace: string, params?: FilterParams) =>
    request<AgentListResponse>(`/namespaces/${namespace}/agents${listQuery(params)}`),

  getAgent: (namespace: string, name: string) =>
    request<Agent>(`/namespaces/${namespace}/agents/${name}`),

  getAgentYaml: (namespace: string, name: string) =>
    requestText(`/namespaces/${namespace}/agents/${name}?output=yaml`),

  createAgent: (namespace: string, name: string, spec: AgentSpecInput) =>
    httpPost<Agent>(`/namespaces/${namespace}/agents`, { metadata: { name }, spec }),

  patchAgent: (namespace: string, name: string, patch: SpecPatch) =>
    httpPatch<Agent>(`/namespaces/${namespace}/agents/${name}`, patch),

  suspendAgent: (namespace: string, name: string) =>
    httpPost<Agent>(`/namespaces/${namespace}/agents/${name}/suspend`),

  resumeAgent: (namespace: string, name: string) =>
    httpPost<Agent>(`/namespaces/${namespace}/agents/${name}/resume`),

  updateAgentNow: (namespace: string, name: string) =>
    httpPost<Agent>(`/namespaces/${namespace}/agents/${name}/update-now`),

  deleteAgent: (namespace: string, name: string) =>
    httpDel<void>(`/namespaces/${namespace}/agents/${name}`),

  // Agent Quota (provider enforcement snapshot)
  getAgentQuota: (namespace: string, name: string) =>
    request<AgentQuota>(`/namespaces/${namespace}/agents/${name}/quota`),

  refreshAgentQuota: async (namespace: string, name: string): Promise<AgentQuota> => {
    const response = await fetchChecked(`/namespaces/${namespace}/agents/${name}/quota/refresh`, {
      method: 'POST',
    });
    return response.json();
  },

  overrideJobQuota: (namespace: string, name: string) =>
    httpPost<{ overridden: boolean }>(`/namespaces/${namespace}/jobs/${name}/quota-override`),

  // Whether the current user may start a quota-held job anyway (the right the
  // quota-override action requires).
  getQuotaOverrideRight: (namespace: string, name: string) =>
    request<{ allowed: boolean }>(`/namespaces/${namespace}/jobs/${name}/quota-override/right`),

  // Session Share
  getSessionShare: (namespace: string, name: string) =>
    request<ShareTokenResponse>(`/namespaces/${namespace}/agentsessions/${name}/share`),

  updateSessionShare: (namespace: string, name: string, data: UpdateShareRequest) =>
    httpPost<AgentSession>(`/namespaces/${namespace}/agentsessions/${name}/share`, data),

  deleteSessionShare: (namespace: string, name: string) =>
    httpDel<AgentSession>(`/namespaces/${namespace}/agentsessions/${name}/share`),

  // Agent Sessions
  listAllAgentSessions: (params?: FilterParams) => {
    const searchParams = new URLSearchParams();
    if (params?.name) searchParams.set('name', params.name);
    if (params?.limit) searchParams.set('limit', params.limit.toString());
    if (params?.offset !== undefined) searchParams.set('offset', params.offset.toString());
    if (params?.sortOrder) searchParams.set('sortOrder', params.sortOrder);
    const queryString = searchParams.toString();
    return request<AgentSessionListResponse>(`/agentsessions${queryString ? `?${queryString}` : ''}`);
  },

  listAgentSessions: (namespace: string, params?: FilterParams) => {
    const searchParams = new URLSearchParams();
    if (params?.name) searchParams.set('name', params.name);
    if (params?.limit) searchParams.set('limit', params.limit.toString());
    if (params?.offset !== undefined) searchParams.set('offset', params.offset.toString());
    if (params?.sortOrder) searchParams.set('sortOrder', params.sortOrder);
    const queryString = searchParams.toString();
    return request<AgentSessionListResponse>(`/namespaces/${namespace}/agentsessions${queryString ? `?${queryString}` : ''}`);
  },

  getAgentSession: (namespace: string, name: string) =>
    request<AgentSession>(`/namespaces/${namespace}/agentsessions/${name}`),

  createAgentSession: (namespace: string, data: CreateAgentSessionRequest) =>
    httpPost<AgentSession>(`/namespaces/${namespace}/agentsessions`, data),

  patchAgentSession: (namespace: string, name: string, patch: SpecPatch) =>
    httpPatch<AgentSession>(`/namespaces/${namespace}/agentsessions/${name}`, patch),

  deleteAgentSession: (namespace: string, name: string) =>
    httpDel<void>(`/namespaces/${namespace}/agentsessions/${name}`),

  startAgentSession: (namespace: string, name: string) =>
    httpPost<AgentSession>(`/namespaces/${namespace}/agentsessions/${name}/start`),

  stopAgentSession: (namespace: string, name: string) =>
    httpPost<AgentSession>(`/namespaces/${namespace}/agentsessions/${name}/stop`),

  restartAgentSession: (namespace: string, name: string) =>
    httpPost<AgentSession>(`/namespaces/${namespace}/agentsessions/${name}/restart`),

  getAgentSessionLog: (namespace: string, name: string, tail?: number) => {
    const p = new URLSearchParams();
    if (tail) p.set('tail', tail.toString());
    const q = p.toString();
    return requestText(`/namespaces/${namespace}/agentsessions/${name}/log${q ? `?${q}` : ''}`);
  },

  messageAgentSession: (namespace: string, name: string, text: string) =>
    httpPost<any>(`/namespaces/${namespace}/agentsessions/${name}/message`, { text }),

  // Teams (computed from agents, sessions and jobs)
  listTeams: (namespace: string, params?: FilterParams) =>
    request<TeamListResponse>(`/namespaces/${namespace}/teams${listQuery(params)}`),

  getTeam: (namespace: string, group: string) =>
    request<Team>(`/namespaces/${namespace}/teams/${encodeURIComponent(group)}`),

  // Agent Templates
  listAllAgentTemplates: (params?: FilterParams) =>
    request<AgentTemplateListResponse>(`/agenttemplates${listQuery(params)}`),

  listAgentTemplates: (namespace: string, params?: FilterParams) =>
    request<AgentTemplateListResponse>(`/namespaces/${namespace}/agenttemplates${listQuery(params)}`),

  getAgentTemplate: (namespace: string, name: string) =>
    request<AgentTemplate>(`/namespaces/${namespace}/agenttemplates/${name}`),

  createAgentTemplate: (namespace: string, name: string, spec: AgentTemplateSpecInput) =>
    httpPost<AgentTemplate>(`/namespaces/${namespace}/agenttemplates`, { metadata: { name }, spec }),

  patchAgentTemplate: (namespace: string, name: string, patch: SpecPatch) =>
    httpPatch<AgentTemplate>(`/namespaces/${namespace}/agenttemplates/${name}`, patch),

  deleteAgentTemplate: (namespace: string, name: string) =>
    httpDel<void>(`/namespaces/${namespace}/agenttemplates/${name}`),

  getAgentTemplateYaml: (namespace: string, name: string) =>
    requestText(`/namespaces/${namespace}/agenttemplates/${name}?output=yaml`),

  // CronJobs
  listAllCronJobs: (params?: FilterParams) =>
    request<CronJobListResponse>(`/cronjobs${listQuery(params)}`),

  listCronJobs: (namespace: string, params?: FilterParams) =>
    request<CronJobListResponse>(`/namespaces/${namespace}/cronjobs${listQuery(params)}`),

  getCronJob: (namespace: string, name: string) =>
    request<CronJob>(`/namespaces/${namespace}/cronjobs/${name}`),

  getCronJobYaml: (namespace: string, name: string) =>
    requestText(`/namespaces/${namespace}/cronjobs/${name}?output=yaml`),

  createCronJob: (namespace: string, cronJob: CreateCronJobRequest) =>
    httpPost<CronJob>(`/namespaces/${namespace}/cronjobs`, cronJob),

  updateCronJob: (namespace: string, name: string, data: Partial<CreateCronJobRequest>) =>
    httpPut<CronJob>(`/namespaces/${namespace}/cronjobs/${name}`, data),

  patchCronJob: (namespace: string, name: string, patch: SpecPatch) =>
    httpPatch<CronJob>(`/namespaces/${namespace}/cronjobs/${name}`, patch),

  deleteCronJob: (namespace: string, name: string) =>
    httpDel<void>(`/namespaces/${namespace}/cronjobs/${name}`),

  suspendCronJob: (namespace: string, name: string) =>
    httpPost<CronJob>(`/namespaces/${namespace}/cronjobs/${name}/suspend`),

  resumeCronJob: (namespace: string, name: string) =>
    httpPost<CronJob>(`/namespaces/${namespace}/cronjobs/${name}/resume`),

  triggerCronJob: (namespace: string, name: string) =>
    httpPost<{ message: string }>(`/namespaces/${namespace}/cronjobs/${name}/trigger`),

  getCronJobHistory: (namespace: string, name: string, params?: FilterParams) => {
    const searchParams = new URLSearchParams();
    if (params?.limit) searchParams.set('limit', params.limit.toString());
    if (params?.offset !== undefined) searchParams.set('offset', params.offset.toString());
    if (params?.sortOrder) searchParams.set('sortOrder', params.sortOrder);
    const queryString = searchParams.toString();
    return request<JobListResponse>(`/namespaces/${namespace}/cronjobs/${name}/history${queryString ? `?${queryString}` : ''}`);
  },

  // Config (cluster-scoped singleton)
  getConfig: () => request<ConfigResponse>('/config'),

  updateConfig: (data: Record<string, unknown>) =>
    request<ConfigResponse>('/config', {
      method: 'PUT',
      body: JSON.stringify(data),
    }),

  patchConfig: (patch: SpecPatch) =>
    request<ConfigResponse>('/config', {
      method: 'PATCH',
      body: JSON.stringify(patch),
    }),

  getConfigYaml: () => requestText(`/config?output=yaml`),

  // Agent Worker API
  getAgentWorkerInfo: (namespace: string, name: string) =>
    request<any>(`/namespaces/${namespace}/agents/${name}/worker/info`),

  getAgentWorkerCapabilities: (namespace: string, name: string) =>
    request<CapabilitiesResponse>(`/namespaces/${namespace}/agents/${name}/worker/capabilities`),

  getAgentWorkerModels: (namespace: string, name: string) =>
    request<ModelEntry[]>(`/namespaces/${namespace}/agents/${name}/worker/models`),

  getAgentWorkerQuota: (namespace: string, name: string, fresh?: boolean) =>
    request<QuotaResponse>(`/namespaces/${namespace}/agents/${name}/worker/quota${fresh ? '?fresh=true' : ''}`),

  getProjectContextContent: (namespace: string, name: string, context: string) =>
    request<ContextContentResponse>(`/namespaces/${namespace}/projects/${name}/contexts/${encodeURIComponent(context)}`),

  getAgentWorkerJobs: (namespace: string, name: string, filter?: { project?: string; engine?: string; status?: string }) => {
    const p = new URLSearchParams();
    if (filter?.project) p.set('project', filter.project);
    if (filter?.engine) p.set('engine', filter.engine);
    if (filter?.status) p.set('status', filter.status);
    const q = p.toString();
    return request<WorkerJob[]>(`/namespaces/${namespace}/agents/${name}/worker/jobs${q ? `?${q}` : ''}`);
  },

  getAgentWorkerAuthStatus: (namespace: string, name: string) =>
    request<AuthStatusResponse>(`/namespaces/${namespace}/agents/${name}/worker/auth/status`),

  getAgentWorkerAuthMethods: (namespace: string, name: string) =>
    request<AuthMethodsResponse>(`/namespaces/${namespace}/agents/${name}/worker/auth/methods`),

  setAgentWorkerAuthCredentials: (namespace: string, name: string, req: AuthCredentialsRequest) =>
    httpPut<AuthCredentialsResponse>(`/namespaces/${namespace}/agents/${name}/worker/auth/credentials`, req),

  deleteAgentWorkerAuthCredentials: (namespace: string, name: string, provider: string) =>
    httpDel<AuthDeleteResponse>(`/namespaces/${namespace}/agents/${name}/worker/auth/credentials/${encodeURIComponent(provider)}`),

  startAgentWorkerAuth: (namespace: string, name: string, req?: AuthStartRequest) =>
    httpPost<AuthStartResponse>(`/namespaces/${namespace}/agents/${name}/worker/auth/start`, req || {}).then((res) => normalizeAuthStart(res)),

  submitAgentWorkerAuthCode: (namespace: string, name: string, code: string) =>
    httpPost<{ status: string }>(`/namespaces/${namespace}/agents/${name}/worker/auth/code`, { code }),

  cancelAgentWorkerAuth: (namespace: string, name: string) =>
    httpPost<{ status: string }>(`/namespaces/${namespace}/agents/${name}/worker/auth/cancel`),

  runAgentWorkerGC: (namespace: string, name: string, req?: GCRequest) =>
    httpPost<GCResult>(`/namespaces/${namespace}/agents/${name}/worker/gc`, req || {}),

  initAgentWorker: (namespace: string, name: string, req?: any) =>
    httpPost<{ status: string }>(`/namespaces/${namespace}/agents/${name}/worker/init`, req || {}),

  repairAgentWorkerJobs: (namespace: string, name: string) =>
    httpPost<{ status: string }>(`/namespaces/${namespace}/agents/${name}/worker/jobs/repair`),


  listProjects: (namespace: string) =>
    request<ProjectListResponse>(`/namespaces/${namespace}/projects`),

  getProject: (namespace: string, name: string) =>
    request<Project>(`/namespaces/${namespace}/projects/${name}`),

  createProject: (
    namespace: string,
    data: CreateProjectRequest,
  ) =>
    httpPost<Project>(`/namespaces/${namespace}/projects`, data),

  updateProject: (
    namespace: string,
    name: string,
    data: ProjectSpec,
  ) =>
    httpPut<Project>(`/namespaces/${namespace}/projects/${name}`, data),

  patchProject: (
    namespace: string,
    name: string,
    patch: SpecPatch,
  ) =>
    httpPatch<Project>(`/namespaces/${namespace}/projects/${name}`, patch),

  deleteProject: (namespace: string, name: string) =>
    httpDel<void>(`/namespaces/${namespace}/projects/${name}`),

  createTeam: (
    namespace: string,
    data: CreateTeamRequest,
  ) =>
    httpPost<unknown>(`/namespaces/${namespace}/teams`, data),

  updateTeam: (namespace: string, group: string, data: TeamSpec) =>
    httpPut<unknown>(`/namespaces/${namespace}/teams/${group}`, data),

  deleteTeam: (namespace: string, group: string) =>
    httpDel<void>(`/namespaces/${namespace}/teams/${group}`),

  moveTeamMember: (namespace: string, group: string, agent: string, targetTeam: string) =>
    httpPost<unknown>(`/namespaces/${namespace}/teams/${group}/members/${agent}/move`, { targetTeam }),

  getFeatures: (namespace?: string, kind?: string, name?: string) => {
    const params = new URLSearchParams();
    if (namespace) params.set('namespace', namespace);
    if (kind) params.set('kind', kind);
    if (name) params.set('name', name);
    return request<{ features: Record<string, { enabled: boolean; reason?: string; configFlow?: string }> }>(
      `/features?${params.toString()}`,
    );
  },

  listProjectRepoBranches: (namespace: string, name: string, repo: string) =>
    request<ProjectRepoBranchesResponse>(
      `/namespaces/${namespace}/projects/${name}/repos/${encodeURIComponent(repo)}/branches`,
    ),

  getAgentPods: (namespace: string, name: string) =>
    request<AgentPodsResponse>(`/namespaces/${namespace}/agents/${name}/pods`),

  fetchAgentPodLogText: (
    namespace: string,
    name: string,
    pod: string,
    params?: { container?: string; tail?: number; previous?: boolean; sinceSeconds?: number },
  ) => {
    const p = new URLSearchParams();
    if (params?.container) p.set('container', params.container);
    if (params?.tail !== undefined) p.set('tail', String(params.tail));
    if (params?.previous) p.set('previous', 'true');
    if (params?.sinceSeconds !== undefined) p.set('sinceSeconds', String(params.sinceSeconds));
    const q = p.toString();
    return requestText(
      `/namespaces/${namespace}/agents/${name}/pods/${encodeURIComponent(pod)}/logs${q ? `?${q}` : ''}`,
    );
  },
  getAgentPodLogsUrl: (
    namespace: string,
    name: string,
    pod: string,
    params?: { container?: string; tail?: number; follow?: boolean; previous?: boolean; sinceSeconds?: number },
  ) => {
    const p = new URLSearchParams();
    if (params?.container) p.set('container', params.container);
    if (params?.tail !== undefined) p.set('tail', String(params.tail));
    if (params?.follow !== undefined) p.set('follow', String(params.follow));
    if (params?.previous) p.set('previous', 'true');
    if (params?.sinceSeconds !== undefined) p.set('sinceSeconds', String(params.sinceSeconds));
    const q = p.toString();
    return `${API_BASE}/namespaces/${namespace}/agents/${name}/pods/${encodeURIComponent(pod)}/logs${q ? `?${q}` : ''}`;
  },

  getAccessRoles: (namespace: string, params?: { resource?: 'agents' | 'agentsessions' | 'jobs' | 'cronjobs'; name?: string }) => {
    const p = new URLSearchParams();
    if (params?.resource) p.set('resource', params.resource);
    if (params?.name) p.set('name', params.name);
    const q = p.toString();
    return request<AccessRolesResponse>(`/namespaces/${namespace}/access/roles${q ? `?${q}` : ''}`);
  },

  getAccessDiscovery: (namespace: string) =>
    request<AccessDiscoveryResponse>(`/namespaces/${namespace}/access/discovery`),

  updateSessionAccess: (namespace: string, name: string, access: AccessSpec | null, generation: number) =>
    httpPut<AgentSession>(`/namespaces/${namespace}/agentsessions/${name}/access`, { access, generation }),

  updateJobAccess: (namespace: string, name: string, access: AccessSpec | null, generation: number) =>
    httpPut<Job>(`/namespaces/${namespace}/jobs/${name}/access`, { access, generation }),

  listReferences: (
    namespace: string,
    kind:
      | 'secrets'
      | 'configmaps'
      | 'persistentvolumeclaims'
      | 'runtimeclasses'
      | 'csidrivers'
      | 'secretstores'
      | 'clustersecretstores',
  ) =>
    request<{ kind: string; items: string[] }>(`/namespaces/${namespace}/references/${kind}`),

  /** The names of the keys of a Secret or ConfigMap, never their values. */
  listReferenceKeys: (namespace: string, kind: 'secrets' | 'configmaps', name: string) =>
    request<{ items: string[] }>(`/namespaces/${namespace}/references/${kind}/${encodeURIComponent(name)}/keys`),

  listStorageClasses: (namespace: string) =>
    request<{ items: StorageClassInfo[] }>(`/namespaces/${namespace}/storageclasses`),

  getSchema: (kind: string) =>
    request<{ kind: string; version?: string; schema?: OpenAPISchemaNode }>(`/schemas/${kind}`),

  listRoles: (namespace: string) => request<ListRolesResponse>(`/namespaces/${namespace}/roles`),
  createRole: (namespace: string, body: RoleRequest) =>
    httpPost<RoleWriteResponse>(`/namespaces/${namespace}/roles`, body),
  getRole: (namespace: string, name: string) => request<RoleItem>(`/namespaces/${namespace}/roles/${name}`),
  updateRole: (namespace: string, name: string, body: RoleRequest) =>
    httpPut<RoleWriteResponse>(`/namespaces/${namespace}/roles/${name}`, body),
  deleteRole: (namespace: string, name: string) => httpDel<void>(`/namespaces/${namespace}/roles/${name}`),
  setRoleAvailable: (namespace: string, name: string, available: boolean) =>
    httpPost<SetRoleAvailableRequest>(`/namespaces/${namespace}/roles/${name}/available`, { available }),

  listClusterRoles: (namespace?: string) => {
    const q = namespace ? `?namespace=${encodeURIComponent(namespace)}` : '';
    return request<ListRolesResponse>(`/clusterroles${q}`);
  },
  createClusterRole: (body: RoleRequest) =>
    httpPost<RoleWriteResponse>(`/clusterroles`, body),
  getClusterRole: (name: string, namespace?: string) => {
    const q = namespace ? `?namespace=${encodeURIComponent(namespace)}` : '';
    return request<RoleItem>(`/clusterroles/${name}${q}`);
  },
  updateClusterRole: (name: string, body: RoleRequest) =>
    httpPut<RoleWriteResponse>(`/clusterroles/${name}`, body),
  deleteClusterRole: (name: string) => httpDel<void>(`/clusterroles/${name}`),
  setClusterRoleAvailable: (name: string, available: boolean) =>
    httpPost<SetRoleAvailableRequest>(`/clusterroles/${name}/available`, { available }),
};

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

export interface AccessPolicyRule {
  apiGroups?: string[];
  resources?: string[];
  resourceNames?: string[];
  verbs?: string[];
}

export interface AccessGrantableRole {
  kind: AccessRoleKind;
  name: string;
  namespace?: string;
  rules?: AccessPolicyRule[];
}

export interface AccessRolesResponse {
  roles: AccessGrantableRole[];
  operatorGrantAny: boolean;
  canEscalateRole: boolean;
  canEscalateClusterRole: boolean;
  canUpdate?: boolean;
}

export type RoleScope = 'namespace' | 'cluster';

/** A policy rule of a native Role/ClusterRole, including nonResourceURLs. */
export interface RolePolicyRule {
  apiGroups?: string[];
  resources?: string[];
  resourceNames?: string[];
  verbs?: string[];
  nonResourceURLs?: string[];
}

export interface RoleItem {
  kind: AccessRoleKind;
  name: string;
  namespace?: string;
  scope: RoleScope;
  system: boolean;
  availableForAccess: boolean | null;
  availableError?: string;
  releasedHere: boolean;
  usedBy: RoleUser[];
  usedByIncomplete?: boolean;
  creationTimestamp: string;
  resourceVersion: string;
  /** Parsed policy rules, including nonResourceURLs. */
  rules: RolePolicyRule[];
  /** Raw full role object as served, for the Raw view. */
  object?: unknown;
}

export interface ListRolesResponse {
  items: RoleItem[];
}

export interface RoleWriteResponse {
  item: RoleItem;
  warning?: string;
}

export interface ProjectGitContextSpec {
  repository: string;
  path?: string;
  ref?: string;
  depth?: number;
  recurseSubmodules?: boolean;
  secretRef?: { name: string };
  sync?: ContextSyncConfig;
}

export interface ProjectRepoSpec {
  name: string;
  description?: string;
  git: ProjectGitContextSpec;
  baseBranch?: string;
}

export interface ProjectGitSkillSpec {
  repository: string;
  ref?: string;
  path?: string;
  names?: string[];
  depth?: number;
  recurseSubmodules?: boolean;
  secretRef?: { name: string };
}

export interface ProjectContextSpec {
  name?: string;
  description?: string;
  type: 'Text' | 'ConfigMap' | 'Git' | 'Runtime' | 'URL' | 'Skill';
  mountPath?: string;
  fileMode?: number;
  text?: string;
  configMap?: { name: string; key?: string; optional?: boolean };
  git?: ProjectGitContextSpec;
  baseBranch?: string;
  runtime?: Record<string, never>;
  url?: {
    source: string;
    headers?: Record<string, string>;
    secretRef?: { name: string };
    insecureSkipTLSVerify?: boolean;
    timeout?: number;
  };
  skill?: ProjectGitSkillSpec;
}

export interface ProjectSkillSpec {
  name: string;
  git?: ProjectGitSkillSpec;
}

export interface ProjectPluginSpec {
  name: string;
  target?: 'server' | 'tui';
  options?: Record<string, unknown>;
}

export interface ProjectCredentialSpec {
  name: string;
  secretRef: { name: string; key?: string };
  mountPath?: string;
  env?: string;
  fileMode?: number;
}

export interface ProjectExternalSecretDataSpec {
  secretKey: string;
  key: string;
  property?: string;
  version?: string;
}

export interface ProjectExternalSecretSpec {
  name: string;
  storeRef: { name: string; kind?: 'SecretStore' | 'ClusterSecretStore' };
  refreshInterval?: string;
  data?: ProjectExternalSecretDataSpec[];
  dataFrom?: Array<{ key: string }>;
}

export interface ProjectHindsightSpec {
  enabled?: boolean;
  bank?: string;
  tag?: string;
  autoRecall?: boolean;
  autoRetain?: boolean;
  turnSync?: boolean;
}

export interface ProjectSpec {
  displayName?: string;
  description?: string;
  repos?: ProjectRepoSpec[];
  contexts?: ProjectContextSpec[];
  skills?: ProjectSkillSpec[];
  plugins?: ProjectPluginSpec[];
  credentials?: ProjectCredentialSpec[];
  externalSecrets?: ProjectExternalSecretSpec[];
  grants?: RunGrantsInput;
  instructions?: ConfigMapKeySelectorInput;
  mcpServers?: MCPServerInput[];
  hindsight?: ProjectHindsightSpec;
}

export interface CreateProjectRequest extends ProjectSpec {
  name: string;
  spec?: ProjectSpec;
}

export interface ProjectSecretStatus {
  name: string;
  secretName: string;
  ready: boolean;
  message?: string;
}

export interface ProjectListResponse {
  projects: Project[];
}

export interface ProjectRepoBranchesResponse {
  branches: string[];
  default: string;
}


export interface AgentPodInfo {
  name: string;
  phase: string;
  containers: string[];
  ready: boolean;
  restarts: number;
  reason?: string;
}

export interface AgentPodsResponse {
  pods: AgentPodInfo[];
}

export interface WorkerQuotaState {
  state: 'not_refreshed' | 'unsupported' | 'error' | string;
  message?: string;
}

export default api;

export type LogPlane = 'data' | 'control';
export type LogKind =
  | 'prompt'
  | 'assistant'
  | 'reasoning'
  | 'tool_call'
  | 'tool_result'
  | 'final'
  | 'banner'
  | 'sandbox'
  | 'provider_error'
  | 'quota'
  | 'status'
  | 'exit'
  | 'raw';
export type LogLevel = 'debug' | 'info' | 'warn' | 'error';

export interface LogEntry {
  ts?: string;
  plane: LogPlane;
  kind: LogKind;
  level: LogLevel;
  text: string;
  job_id: string;
  tool?: string;
  status?: string;
  /** Arguments of a tool call. */
  input?: unknown;
  /** Entries with the same step belong together: pieces of one text, a call and its result. */
  step?: string;
}

// System control-plane logs.
// One source is a control-plane pod of the release the server runs in.
// Agent messaging
// A2ADirectoryEntry mirrors internal/server/types.DirectoryEntry (JSON tags are
// the source of truth; ui/src/api/__tests__/a2aTypes.test.tsx compares them).
export interface A2ADirectoryEntry {
  name: string;
  namespace: string;
  displayName?: string;
  url?: string;
  kind?: string;
  hosts?: string[];
  state?: string;
  team?: string;
  serviceAccountName?: string;
  engine?: string;
  agent?: string;
}

// A2ARunRef mirrors internal/server/types.A2ARunRef: the specific session or
// job (kind/name), the agent that hosts it and its namespace.
// A2ACanMessageResponse mirrors internal/server/types.A2ACanMessageResponse:
// the server answer to "Can A message B?".
export type A2APolicyEffect = 'Allow' | 'Deny';
export type A2APolicyAction =
  | 'send'
  | 'reply'
  | 'read-task'
  | 'list'
  | 'interrupt'
  | 'jobs:start'
  | 'jobs:control';

export interface A2APrincipalSelector {
  team?: string;
  agent?: string;
  role?: string;
  principalKind?: 'agent' | 'session' | 'job';
  labels?: Record<string, string>;
  spiffe?: string;
}

export interface A2APolicyRule {
  name: string;
  effect: A2APolicyEffect;
  from?: A2APrincipalSelector;
  to?: A2APrincipalSelector;
  actions?: A2APolicyAction[];
  when?: string;
  ttl?: string;
}

export interface A2APolicySpec {
  rules: A2APolicyRule[];
}

export interface A2APolicyItem {
  name: string;
  namespace: string;
  labels?: Record<string, string>;
  spec: A2APolicySpec;
  ready: boolean;
  generation?: number;
  observedGeneration?: number;
  bundleRevision?: number;
  error?: string;
  createdAt?: string;
  ownerKind?: string;
  ownerName?: string;
}

export interface A2APolicyListResponse {
  items: A2APolicyItem[];
  total: number;
}

export interface A2APolicyCreateRequest {
  name: string;
  labels?: Record<string, string>;
  spec: A2APolicySpec;
}

export interface A2APolicyUpdateRequest {
  // The generation the page loaded; the server refuses the update with 409
  // when the policy changed in between.
  generation?: number;
  labels?: Record<string, string>;
  spec: A2APolicySpec;
}

// A2AAuditEntry mirrors internal/server/types.A2AAuditEntry: metadata only,
// never message text. Timestamps are unix seconds.
export interface A2ACanMessageQuery {
  from: string;
  to: string;
  fromKind?: string;
  toKind?: string;
  toNamespace?: string;
  action?: string;
}

export const a2aApi = {
  getDirectory: async (namespace?: string): Promise<A2ADirectoryResponse> => {
    const query = namespace ? `?namespace=${encodeURIComponent(namespace)}` : '';
    return request<A2ADirectoryResponse>(`/a2a/v1/directory${query}`);
  },
  canMessage: async (
    namespace: string,
    params: A2ACanMessageQuery
  ): Promise<A2ACanMessageResponse> => {
    const search = new URLSearchParams({ from: params.from, to: params.to });
    if (params.fromKind) search.set('fromKind', params.fromKind);
    if (params.toKind) search.set('toKind', params.toKind);
    if (params.toNamespace) search.set('toNamespace', params.toNamespace);
    if (params.action) search.set('action', params.action);
    return request<A2ACanMessageResponse>(
      `/namespaces/${encodeURIComponent(namespace)}/a2a/can-message?${search.toString()}`
    );
  },
  listPolicies: async (namespace: string): Promise<A2APolicyListResponse> => {
    return request<A2APolicyListResponse>(
      `/namespaces/${encodeURIComponent(namespace)}/a2apolicies`
    );
  },
  getPolicy: async (namespace: string, name: string): Promise<A2APolicyItem> => {
    return request<A2APolicyItem>(
      `/namespaces/${encodeURIComponent(namespace)}/a2apolicies/${encodeURIComponent(name)}`
    );
  },
  createPolicy: async (
    namespace: string,
    req: A2APolicyCreateRequest
  ): Promise<A2APolicyItem> => {
    return httpPost<A2APolicyItem>(`/namespaces/${encodeURIComponent(namespace)}/a2apolicies`, req);
  },
  updatePolicy: async (
    namespace: string,
    name: string,
    req: A2APolicyUpdateRequest
  ): Promise<A2APolicyItem> => {
    return httpPut<A2APolicyItem>(`/namespaces/${encodeURIComponent(namespace)}/a2apolicies/${encodeURIComponent(name)}`, req);
  },
  deletePolicy: async (namespace: string, name: string): Promise<void> => {
    await httpDel<void>(`/namespaces/${encodeURIComponent(namespace)}/a2apolicies/${encodeURIComponent(name)}`);
  },
  getAudit: async (namespace?: string, limit = 100): Promise<A2AAuditQueryResponse> => {
    const params = new URLSearchParams({ limit: String(limit) });
    if (namespace) params.set('namespace', namespace);
    return request<A2AAuditQueryResponse>(`/a2a/v1/audit?${params.toString()}`);
  },
};
