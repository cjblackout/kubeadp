import { AUTH_REQUIRED_EVENT, providerDown, refreshToken } from '../auth';
// API Client for kubeadp

const API_BASE = '/api/v1';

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

export interface Pagination {
  limit: number;
  offset: number;
  totalCount: number;
  hasMore: boolean;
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

export interface StandbyInfo {
  idleTimeout: string;
}

export interface UpdatePolicyInfo {
  maxWait?: string;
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

export interface GitSyncConfig {
  enabled: boolean;
  interval?: string;
  policy?: string;
}

export interface CredentialInfo {
  name: string;
  secretRef: string;
  mountPath?: string;
  env?: string;
}

export interface QuotaInfo {
  maxJobStarts?: number;
  windowSeconds?: number;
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

export interface ShareStatusInfo {
  enabled: boolean;
  active: boolean;
  readOnly?: boolean;
  secretName?: string;
  url?: string;
  expiresAt?: string;
  allowedIPs?: string[];
}

export interface ShareTokenResponse {
  enabled: boolean;
  active: boolean;
  readOnly?: boolean;
  token?: string;
  path?: string;
  expiresAt?: string;
  allowedIPs?: string[];
}

export interface UpdateShareRequest {
  enabled: boolean;
  readOnly?: boolean;
  expiresIn?: string;
  allowedIPs?: string[];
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
export interface AgentQuotaSummary {
  enforcement?: QuotaEnforcement;
  canUsePercent?: number;
  violation?: boolean;
}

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

export interface TeamSession {
  name: string;
  displayName?: string;
  phase: string;
  engine?: string;
  restarts?: number;
  jobs?: TeamJob[];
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

export interface CreateAgentSessionRequest {
  name?: string;
  /** Human readable name; when name is empty the server derives the object name from it. */
  displayName?: string;
  agentName: string;
  project?: string;
  sandbox?: boolean;
  repoURL?: string;
  repoRef?: string;
  instructionsName?: string;
  instructionsKey?: string;
  access?: AccessSpec;
  /** Full session spec; short fields above take precedence and a differing value is refused. */
  spec?: AgentSessionRawSpec;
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

export interface SystemImageConfig {
  image?: string;
  imagePullPolicy?: string;
}

export interface CleanupConfig {
  ttlSecondsAfterFinished?: number;
  maxRetainedJobs?: number;
}

export interface ProxyConfigInfo {
  httpProxy?: string;
  httpsProxy?: string;
  noProxy?: string;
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

export interface NamespaceList {
  namespaces: string[];
}

// Log streaming event types
export interface LogEvent {
  type: 'status' | 'log' | 'error' | 'info' | 'complete';
  phase?: string;
  content?: string;
  message?: string;
}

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

/**
 * The error of a list that is put together from one request per namespace. A
 * namespace the caller may not read is left out; only when all are refused the
 * refusal is the answer.
 */
export function namespacesError(queries: { error: Error | null }[]): Error | null {
  const errors = queries.flatMap((q) => (q.error ? [q.error] : []));
  const failure = errors.find((e) => !isForbiddenError(e));
  if (failure) return failure;
  return errors.length > 0 && errors.length === queries.length ? errors[0] : null;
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
  listAllJobs: (params?: ListJobsParams) => {
    const searchParams = new URLSearchParams();
    if (params?.name) searchParams.set('name', params.name);
    if (params?.labelSelector) searchParams.set('labelSelector', params.labelSelector);
    if (params?.state) searchParams.set('state', params.state);
    if (params?.limit) searchParams.set('limit', params.limit.toString());
    if (params?.offset !== undefined) searchParams.set('offset', params.offset.toString());
    if (params?.sortBy) searchParams.set('sortBy', params.sortBy);
    if (params?.sortOrder) searchParams.set('sortOrder', params.sortOrder);
    const queryString = searchParams.toString();
    return request<JobListResponse>(`/jobs${queryString ? `?${queryString}` : ''}`);
  },

  listJobs: (namespace: string, params?: ListJobsParams) => {
    const searchParams = new URLSearchParams();
    if (params?.name) searchParams.set('name', params.name);
    if (params?.labelSelector) searchParams.set('labelSelector', params.labelSelector);
    if (params?.state) searchParams.set('state', params.state);
    if (params?.limit) searchParams.set('limit', params.limit.toString());
    if (params?.offset !== undefined) searchParams.set('offset', params.offset.toString());
    if (params?.sortBy) searchParams.set('sortBy', params.sortBy);
    if (params?.sortOrder) searchParams.set('sortOrder', params.sortOrder);
    const queryString = searchParams.toString();
    return request<JobListResponse>(`/namespaces/${namespace}/jobs${queryString ? `?${queryString}` : ''}`);
  },

  getJob: (namespace: string, name: string) =>
    request<Job>(`/namespaces/${namespace}/jobs/${name}`),

  getJobYaml: (namespace: string, name: string) =>
    requestText(`/namespaces/${namespace}/jobs/${name}?output=yaml`),

  createJob: (namespace: string, job: CreateJobRequest) =>
    request<Job>(`/namespaces/${namespace}/jobs`, {
      method: 'POST',
      body: JSON.stringify(job),
    }),

  /** Changes the display name of a job; the object name is immutable. */
  patchJobDisplayName: (namespace: string, name: string, displayName: string, generation?: number) =>
    request<Job>(`/namespaces/${namespace}/jobs/${name}`, {
      method: 'PATCH',
      body: JSON.stringify({ generation, spec: { displayName } }),
    }),

  /** Asks the server for the object name a session or job would derive from a
   * display name and agent, without creating anything. The naming rule lives
   * only on the server; the console never duplicates it. */
  previewObjectName: (namespace: string, resource: 'agentsessions' | 'jobs', displayName: string, agentName: string) =>
    request<{ name: string }>(`/namespaces/${namespace}/${resource}/name-preview`, {
      method: 'POST',
      body: JSON.stringify({ displayName, agentName }),
    }),

  deleteJob: (namespace: string, name: string) =>
    request<void>(`/namespaces/${namespace}/jobs/${name}`, {
      method: 'DELETE',
    }),

  stopJob: (namespace: string, name: string) =>
    request<Job>(`/namespaces/${namespace}/jobs/${name}/stop`, {
      method: 'POST',
    }),

  // Job Actions
  retryJob: (namespace: string, name: string, prompt?: string, compact?: boolean, model?: string) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/retry`, {
      method: 'POST',
      body: JSON.stringify({ prompt, compact, model }),
    }),

  killJob: (namespace: string, name: string) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/kill`, {
      method: 'POST',
    }),

  commitJob: (namespace: string, name: string, message: string, only?: string[], exclude?: string[]) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/commit`, {
      method: 'POST',
      body: JSON.stringify({ message, only, exclude }),
    }),

  discardJob: (namespace: string, name: string, files: string[]) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/discard`, {
      method: 'POST',
      body: JSON.stringify({ files }),
    }),

  cleanJob: (namespace: string, name: string, force?: boolean, purgeLog?: boolean) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/clean`, {
      method: 'POST',
      body: JSON.stringify({ force, purge_log: purgeLog }),
    }),

  reviewJob: (namespace: string, name: string, reviewerModel?: string) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/review`, {
      method: 'POST',
      body: JSON.stringify({ reviewer_model: reviewerModel }),
    }),

  messageJob: (namespace: string, name: string, text: string) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/message`, {
      method: 'POST',
      body: JSON.stringify({ text }),
    }),

  interruptJob: (namespace: string, name: string) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/interrupt`, {
      method: 'POST',
    }),

  pauseJob: (namespace: string, name: string, paused: boolean) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/pause`, {
      method: 'POST',
      body: JSON.stringify({ paused }),
    }),

  compactJob: (namespace: string, name: string) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/compact`, {
      method: 'POST',
    }),

  forkJob: (namespace: string, name: string, prompt?: string, model?: string) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/fork`, {
      method: 'POST',
      body: JSON.stringify({ prompt, model }),
    }),

  resumeJob: (namespace: string, name: string, prompt?: string) =>
    request<{ status: string; actionId?: string }>(`/namespaces/${namespace}/jobs/${name}/resume`, {
      method: 'POST',
      body: JSON.stringify({ prompt }),
    }),

  unrevertJob: (namespace: string, name: string) =>
    request<{ status: string; actionId?: string }>(`/namespaces/${namespace}/jobs/${name}/unrevert`, {
      method: 'POST',
    }),

  revertJob: (namespace: string, name: string, commit: string) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/revert`, {
      method: 'POST',
      body: JSON.stringify({ commit }),
    }),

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
  listAllAgents: (params?: FilterParams) => {
    const searchParams = new URLSearchParams();
    if (params?.name) searchParams.set('name', params.name);
    if (params?.labelSelector) searchParams.set('labelSelector', params.labelSelector);
    if (params?.limit) searchParams.set('limit', params.limit.toString());
    if (params?.offset !== undefined) searchParams.set('offset', params.offset.toString());
    if (params?.sortOrder) searchParams.set('sortOrder', params.sortOrder);
    const queryString = searchParams.toString();
    return request<AgentListResponse>(`/agents${queryString ? `?${queryString}` : ''}`);
  },

  listAgents: (namespace: string, params?: FilterParams) => {
    const searchParams = new URLSearchParams();
    if (params?.name) searchParams.set('name', params.name);
    if (params?.labelSelector) searchParams.set('labelSelector', params.labelSelector);
    if (params?.limit) searchParams.set('limit', params.limit.toString());
    if (params?.offset !== undefined) searchParams.set('offset', params.offset.toString());
    if (params?.sortOrder) searchParams.set('sortOrder', params.sortOrder);
    const queryString = searchParams.toString();
    return request<AgentListResponse>(`/namespaces/${namespace}/agents${queryString ? `?${queryString}` : ''}`);
  },

  getAgent: (namespace: string, name: string) =>
    request<Agent>(`/namespaces/${namespace}/agents/${name}`),

  getAgentYaml: (namespace: string, name: string) =>
    requestText(`/namespaces/${namespace}/agents/${name}?output=yaml`),

  createAgent: (namespace: string, name: string, spec: AgentSpecInput) =>
    request<Agent>(`/namespaces/${namespace}/agents`, {
      method: 'POST',
      body: JSON.stringify({ metadata: { name }, spec }),
    }),

  patchAgent: (namespace: string, name: string, patch: SpecPatch) =>
    request<Agent>(`/namespaces/${namespace}/agents/${name}`, {
      method: 'PATCH',
      body: JSON.stringify(patch),
    }),

  suspendAgent: (namespace: string, name: string) =>
    request<Agent>(`/namespaces/${namespace}/agents/${name}/suspend`, { method: 'POST' }),

  resumeAgent: (namespace: string, name: string) =>
    request<Agent>(`/namespaces/${namespace}/agents/${name}/resume`, { method: 'POST' }),

  updateAgentNow: (namespace: string, name: string) =>
    request<Agent>(`/namespaces/${namespace}/agents/${name}/update-now`, { method: 'POST' }),

  deleteAgent: (namespace: string, name: string) =>
    request<void>(`/namespaces/${namespace}/agents/${name}`, { method: 'DELETE' }),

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
    request<{ overridden: boolean }>(`/namespaces/${namespace}/jobs/${name}/quota-override`, { method: 'POST' }),

  // Whether the current user may start a quota-held job anyway (the right the
  // quota-override action requires).
  getQuotaOverrideRight: (namespace: string, name: string) =>
    request<{ allowed: boolean }>(`/namespaces/${namespace}/jobs/${name}/quota-override/right`),

  // Session Share
  getSessionShare: (namespace: string, name: string) =>
    request<ShareTokenResponse>(`/namespaces/${namespace}/agentsessions/${name}/share`),

  updateSessionShare: (namespace: string, name: string, data: UpdateShareRequest) =>
    request<AgentSession>(`/namespaces/${namespace}/agentsessions/${name}/share`, {
      method: 'POST',
      body: JSON.stringify(data),
    }),

  deleteSessionShare: (namespace: string, name: string) =>
    request<AgentSession>(`/namespaces/${namespace}/agentsessions/${name}/share`, {
      method: 'DELETE',
    }),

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
    request<AgentSession>(`/namespaces/${namespace}/agentsessions`, {
      method: 'POST',
      body: JSON.stringify(data),
    }),

  patchAgentSession: (namespace: string, name: string, patch: SpecPatch) =>
    request<AgentSession>(`/namespaces/${namespace}/agentsessions/${name}`, {
      method: 'PATCH',
      body: JSON.stringify(patch),
    }),

  deleteAgentSession: (namespace: string, name: string) =>
    request<void>(`/namespaces/${namespace}/agentsessions/${name}`, { method: 'DELETE' }),

  startAgentSession: (namespace: string, name: string) =>
    request<AgentSession>(`/namespaces/${namespace}/agentsessions/${name}/start`, { method: 'POST' }),

  stopAgentSession: (namespace: string, name: string) =>
    request<AgentSession>(`/namespaces/${namespace}/agentsessions/${name}/stop`, { method: 'POST' }),

  restartAgentSession: (namespace: string, name: string) =>
    request<AgentSession>(`/namespaces/${namespace}/agentsessions/${name}/restart`, { method: 'POST' }),

  getAgentSessionLog: (namespace: string, name: string, tail?: number) => {
    const p = new URLSearchParams();
    if (tail) p.set('tail', tail.toString());
    const q = p.toString();
    return requestText(`/namespaces/${namespace}/agentsessions/${name}/log${q ? `?${q}` : ''}`);
  },

  messageAgentSession: (namespace: string, name: string, text: string) =>
    request<any>(`/namespaces/${namespace}/agentsessions/${name}/message`, {
      method: 'POST',
      body: JSON.stringify({ text }),
    }),

  // Teams (computed from agents, sessions and jobs)
  listTeams: (namespace: string, params?: FilterParams) => {
    const searchParams = new URLSearchParams();
    if (params?.name) searchParams.set('name', params.name);
    if (params?.limit) searchParams.set('limit', params.limit.toString());
    if (params?.offset !== undefined) searchParams.set('offset', params.offset.toString());
    const queryString = searchParams.toString();
    return request<TeamListResponse>(`/namespaces/${namespace}/teams${queryString ? `?${queryString}` : ''}`);
  },

  getTeam: (namespace: string, group: string) =>
    request<Team>(`/namespaces/${namespace}/teams/${encodeURIComponent(group)}`),

  // Agent Templates
  listAllAgentTemplates: (params?: FilterParams) => {
    const searchParams = new URLSearchParams();
    if (params?.name) searchParams.set('name', params.name);
    if (params?.labelSelector) searchParams.set('labelSelector', params.labelSelector);
    if (params?.limit) searchParams.set('limit', params.limit.toString());
    if (params?.offset !== undefined) searchParams.set('offset', params.offset.toString());
    if (params?.sortOrder) searchParams.set('sortOrder', params.sortOrder);
    const queryString = searchParams.toString();
    return request<AgentTemplateListResponse>(`/agenttemplates${queryString ? `?${queryString}` : ''}`);
  },

  listAgentTemplates: (namespace: string, params?: FilterParams) => {
    const searchParams = new URLSearchParams();
    if (params?.name) searchParams.set('name', params.name);
    if (params?.labelSelector) searchParams.set('labelSelector', params.labelSelector);
    if (params?.limit) searchParams.set('limit', params.limit.toString());
    if (params?.offset !== undefined) searchParams.set('offset', params.offset.toString());
    if (params?.sortOrder) searchParams.set('sortOrder', params.sortOrder);
    const queryString = searchParams.toString();
    return request<AgentTemplateListResponse>(`/namespaces/${namespace}/agenttemplates${queryString ? `?${queryString}` : ''}`);
  },

  getAgentTemplate: (namespace: string, name: string) =>
    request<AgentTemplate>(`/namespaces/${namespace}/agenttemplates/${name}`),

  createAgentTemplate: (namespace: string, name: string, spec: AgentTemplateSpecInput) =>
    request<AgentTemplate>(`/namespaces/${namespace}/agenttemplates`, {
      method: 'POST',
      body: JSON.stringify({ metadata: { name }, spec }),
    }),

  patchAgentTemplate: (namespace: string, name: string, patch: SpecPatch) =>
    request<AgentTemplate>(`/namespaces/${namespace}/agenttemplates/${name}`, {
      method: 'PATCH',
      body: JSON.stringify(patch),
    }),

  deleteAgentTemplate: (namespace: string, name: string) =>
    request<void>(`/namespaces/${namespace}/agenttemplates/${name}`, { method: 'DELETE' }),

  getAgentTemplateYaml: (namespace: string, name: string) =>
    requestText(`/namespaces/${namespace}/agenttemplates/${name}?output=yaml`),

  // CronJobs
  listAllCronJobs: (params?: FilterParams) => {
    const searchParams = new URLSearchParams();
    if (params?.name) searchParams.set('name', params.name);
    if (params?.labelSelector) searchParams.set('labelSelector', params.labelSelector);
    if (params?.limit) searchParams.set('limit', params.limit.toString());
    if (params?.offset !== undefined) searchParams.set('offset', params.offset.toString());
    if (params?.sortOrder) searchParams.set('sortOrder', params.sortOrder);
    const queryString = searchParams.toString();
    return request<CronJobListResponse>(`/cronjobs${queryString ? `?${queryString}` : ''}`);
  },

  listCronJobs: (namespace: string, params?: FilterParams) => {
    const searchParams = new URLSearchParams();
    if (params?.name) searchParams.set('name', params.name);
    if (params?.labelSelector) searchParams.set('labelSelector', params.labelSelector);
    if (params?.limit) searchParams.set('limit', params.limit.toString());
    if (params?.offset !== undefined) searchParams.set('offset', params.offset.toString());
    if (params?.sortOrder) searchParams.set('sortOrder', params.sortOrder);
    const queryString = searchParams.toString();
    return request<CronJobListResponse>(`/namespaces/${namespace}/cronjobs${queryString ? `?${queryString}` : ''}`);
  },

  getCronJob: (namespace: string, name: string) =>
    request<CronJob>(`/namespaces/${namespace}/cronjobs/${name}`),

  getCronJobYaml: (namespace: string, name: string) =>
    requestText(`/namespaces/${namespace}/cronjobs/${name}?output=yaml`),

  createCronJob: (namespace: string, cronJob: CreateCronJobRequest) =>
    request<CronJob>(`/namespaces/${namespace}/cronjobs`, {
      method: 'POST',
      body: JSON.stringify(cronJob),
    }),

  updateCronJob: (namespace: string, name: string, data: Partial<CreateCronJobRequest>) =>
    request<CronJob>(`/namespaces/${namespace}/cronjobs/${name}`, {
      method: 'PUT',
      body: JSON.stringify(data),
    }),

  patchCronJob: (namespace: string, name: string, patch: SpecPatch) =>
    request<CronJob>(`/namespaces/${namespace}/cronjobs/${name}`, {
      method: 'PATCH',
      body: JSON.stringify(patch),
    }),

  deleteCronJob: (namespace: string, name: string) =>
    request<void>(`/namespaces/${namespace}/cronjobs/${name}`, {
      method: 'DELETE',
    }),

  suspendCronJob: (namespace: string, name: string) =>
    request<CronJob>(`/namespaces/${namespace}/cronjobs/${name}/suspend`, { method: 'POST' }),

  resumeCronJob: (namespace: string, name: string) =>
    request<CronJob>(`/namespaces/${namespace}/cronjobs/${name}/resume`, { method: 'POST' }),

  triggerCronJob: (namespace: string, name: string) =>
    request<{ message: string }>(`/namespaces/${namespace}/cronjobs/${name}/trigger`, { method: 'POST' }),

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
    request<AuthCredentialsResponse>(`/namespaces/${namespace}/agents/${name}/worker/auth/credentials`, {
      method: 'PUT',
      body: JSON.stringify(req),
    }),

  deleteAgentWorkerAuthCredentials: (namespace: string, name: string, provider: string) =>
    request<AuthDeleteResponse>(
      `/namespaces/${namespace}/agents/${name}/worker/auth/credentials/${encodeURIComponent(provider)}`,
      { method: 'DELETE' }
    ),

  startAgentWorkerAuth: (namespace: string, name: string, req?: AuthStartRequest) =>
    request<AuthStartResponse>(`/namespaces/${namespace}/agents/${name}/worker/auth/start`, {
      method: 'POST',
      body: JSON.stringify(req || {}),
    }).then((res) => normalizeAuthStart(res)),

  submitAgentWorkerAuthCode: (namespace: string, name: string, code: string) =>
    request<{ status: string }>(`/namespaces/${namespace}/agents/${name}/worker/auth/code`, {
      method: 'POST',
      body: JSON.stringify({ code }),
    }),

  cancelAgentWorkerAuth: (namespace: string, name: string) =>
    request<{ status: string }>(`/namespaces/${namespace}/agents/${name}/worker/auth/cancel`, { method: 'POST' }),

  runAgentWorkerGC: (namespace: string, name: string, req?: GCRequest) =>
    request<GCResult>(`/namespaces/${namespace}/agents/${name}/worker/gc`, {
      method: 'POST',
      body: JSON.stringify(req || {}),
    }),

  initAgentWorker: (namespace: string, name: string, req?: any) =>
    request<{ status: string }>(`/namespaces/${namespace}/agents/${name}/worker/init`, {
      method: 'POST',
      body: JSON.stringify(req || {}),
    }),

  repairAgentWorkerJobs: (namespace: string, name: string) =>
    request<{ status: string }>(`/namespaces/${namespace}/agents/${name}/worker/jobs/repair`, { method: 'POST' }),


  listProjects: (namespace: string) =>
    request<ProjectListResponse>(`/namespaces/${namespace}/projects`),

  getProject: (namespace: string, name: string) =>
    request<Project>(`/namespaces/${namespace}/projects/${name}`),

  createProject: (
    namespace: string,
    data: CreateProjectRequest,
  ) =>
    request<Project>(`/namespaces/${namespace}/projects`, {
      method: 'POST',
      body: JSON.stringify(data),
    }),

  updateProject: (
    namespace: string,
    name: string,
    data: ProjectSpec,
  ) =>
    request<Project>(`/namespaces/${namespace}/projects/${name}`, {
      method: 'PUT',
      body: JSON.stringify(data),
    }),

  patchProject: (
    namespace: string,
    name: string,
    patch: SpecPatch,
  ) =>
    request<Project>(`/namespaces/${namespace}/projects/${name}`, {
      method: 'PATCH',
      body: JSON.stringify(patch),
    }),

  deleteProject: (namespace: string, name: string) =>
    request<void>(`/namespaces/${namespace}/projects/${name}`, { method: 'DELETE' }),

  createTeam: (
    namespace: string,
    data: CreateTeamRequest,
  ) =>
    request<unknown>(`/namespaces/${namespace}/teams`, {
      method: 'POST',
      body: JSON.stringify(data),
    }),

  updateTeam: (namespace: string, group: string, data: TeamSpec) =>
    request<unknown>(`/namespaces/${namespace}/teams/${group}`, {
      method: 'PUT',
      body: JSON.stringify(data),
    }),

  deleteTeam: (namespace: string, group: string) =>
    request<void>(`/namespaces/${namespace}/teams/${group}`, { method: 'DELETE' }),

  moveTeamMember: (namespace: string, group: string, agent: string, targetTeam: string) =>
    request<unknown>(`/namespaces/${namespace}/teams/${group}/members/${agent}/move`, {
      method: 'POST',
      body: JSON.stringify({ targetTeam }),
    }),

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
    request<AgentSession>(`/namespaces/${namespace}/agentsessions/${name}/access`, {
      method: 'PUT',
      body: JSON.stringify({ access, generation }),
    }),

  updateJobAccess: (namespace: string, name: string, access: AccessSpec | null, generation: number) =>
    request<Job>(`/namespaces/${namespace}/jobs/${name}/access`, {
      method: 'PUT',
      body: JSON.stringify({ access, generation }),
    }),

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

  listAllRoles: (namespace?: string) => {
    const q = namespace ? `?namespace=${encodeURIComponent(namespace)}` : '';
    return request<ListRolesResponse>(`/roles${q}`);
  },
  listRoles: (namespace: string) => request<ListRolesResponse>(`/namespaces/${namespace}/roles`),
  createRole: (namespace: string, body: RoleRequest) =>
    request<RoleWriteResponse>(`/namespaces/${namespace}/roles`, { method: 'POST', body: JSON.stringify(body) }),
  getRole: (namespace: string, name: string) => request<RoleItem>(`/namespaces/${namespace}/roles/${name}`),
  updateRole: (namespace: string, name: string, body: RoleRequest) =>
    request<RoleWriteResponse>(`/namespaces/${namespace}/roles/${name}`, { method: 'PUT', body: JSON.stringify(body) }),
  deleteRole: (namespace: string, name: string) => request<void>(`/namespaces/${namespace}/roles/${name}`, { method: 'DELETE' }),
  setRoleAvailable: (namespace: string, name: string, available: boolean) =>
    request<SetRoleAvailableRequest>(`/namespaces/${namespace}/roles/${name}/available`, { method: 'POST', body: JSON.stringify({ available }) }),

  listClusterRoles: (namespace?: string) => {
    const q = namespace ? `?namespace=${encodeURIComponent(namespace)}` : '';
    return request<ListRolesResponse>(`/clusterroles${q}`);
  },
  createClusterRole: (body: RoleRequest) =>
    request<RoleWriteResponse>(`/clusterroles`, { method: 'POST', body: JSON.stringify(body) }),
  getClusterRole: (name: string, namespace?: string) => {
    const q = namespace ? `?namespace=${encodeURIComponent(namespace)}` : '';
    return request<RoleItem>(`/clusterroles/${name}${q}`);
  },
  updateClusterRole: (name: string, body: RoleRequest) =>
    request<RoleWriteResponse>(`/clusterroles/${name}`, { method: 'PUT', body: JSON.stringify(body) }),
  deleteClusterRole: (name: string) => request<void>(`/clusterroles/${name}`, { method: 'DELETE' }),
  setClusterRoleAvailable: (name: string, available: boolean) =>
    request<SetRoleAvailableRequest>(`/clusterroles/${name}/available`, { method: 'POST', body: JSON.stringify({ available }) }),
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

export interface AccessAPIResource {
  name: string;
  namespaced: boolean;
  verbs: string[];
}

export interface AccessAPIGroup {
  name: string;
  resources: AccessAPIResource[];
}

export interface AccessDiscoveryResponse {
  groups: AccessAPIGroup[];
}

export type RoleScope = 'namespace' | 'cluster';

export interface RoleUser {
  kind: 'Job' | 'AgentSession' | 'CronJob';
  name: string;
  namespace: string;
}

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

export interface RoleRequest {
  name: string;
  rules: RolePolicyRule[];
  availableForAccess?: boolean | null;
  resourceVersion: string;
}

export interface RoleWriteResponse {
  item: RoleItem;
  warning?: string;
}

export interface SetRoleAvailableRequest {
  available: boolean;
}

export interface ProjectRepo {
  name: string;
  url: string;
  defaultBranch?: string;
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

export interface Project {
  name: string;
  namespace?: string;
  generation?: number;
  displayName?: string;
  description?: string;
  repos: ProjectRepo[];
  agents: string[];
  valid: boolean;
  spec?: ProjectSpec;
  secrets?: ProjectSecretStatus[];
  hindsightBank?: string;
  conditions?: Condition[];
  createdAt?: string;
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
export interface SystemLogSource {
  /** Component: controller, server or tracker. */
  component: string;
  /** Pod name. */
  pod: string;
  /** Containers the pod exposes logs for. */
  containers: string[];
  /** Pod start time (RFC 3339). */
  start: string;
  /** Container restart count. */
  restarts: number;
  /** Whether the pod is ready. */
  ready: boolean;
}

export interface SystemLogsResponse {
  sources: SystemLogSource[];
}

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

export interface A2ADirectoryResponse {
  entries: A2ADirectoryEntry[];
  total: number;
}

// A2ARunRef mirrors internal/server/types.A2ARunRef: the specific session or
// job (kind/name), the agent that hosts it and its namespace.
export interface A2ARunRef {
  kind: string;
  name: string;
  agent: string;
  namespace: string;
}

// A2ACanMessageResponse mirrors internal/server/types.A2ACanMessageResponse:
// the server answer to "Can A message B?".
export interface A2ACanMessageResponse {
  from: A2ARunRef;
  to: A2ARunRef;
  action: string;
  allowed: boolean;
  decision: 'allowed' | 'denied_by_rule' | 'denied_by_default' | 'unknown_sender' | 'unknown_receiver';
  rule?: string;
  reason: string;
}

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
export interface A2AAuditEntry {
  timestamp: number;
  fromAgentId: string;
  toAgentId: string;
  fromRun?: A2ARunRef;
  toRun?: A2ARunRef;
  messageId: string;
  messageSize?: number;
  channel?: string;
  deliveredAt?: number;
  injectedAt?: number;
  outcome: string;
  reason?: string;
  rule?: string;
  namespace?: string;
}

export interface A2AAuditQueryResponse {
  rows: A2AAuditEntry[];
  total: number;
  truncated: boolean;
  enabled: boolean;
}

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
    return request<A2APolicyItem>(
      `/namespaces/${encodeURIComponent(namespace)}/a2apolicies`,
      {
        method: 'POST',
        body: JSON.stringify(req),
      }
    );
  },
  updatePolicy: async (
    namespace: string,
    name: string,
    req: A2APolicyUpdateRequest
  ): Promise<A2APolicyItem> => {
    return request<A2APolicyItem>(
      `/namespaces/${encodeURIComponent(namespace)}/a2apolicies/${encodeURIComponent(name)}`,
      {
        method: 'PUT',
        body: JSON.stringify(req),
      }
    );
  },
  deletePolicy: async (namespace: string, name: string): Promise<void> => {
    await request<void>(
      `/namespaces/${encodeURIComponent(namespace)}/a2apolicies/${encodeURIComponent(name)}`,
      { method: 'DELETE' }
    );
  },
  getAudit: async (namespace?: string, limit = 100): Promise<A2AAuditQueryResponse> => {
    const params = new URLSearchParams({ limit: String(limit) });
    if (namespace) params.set('namespace', namespace);
    return request<A2AAuditQueryResponse>(`/a2a/v1/audit?${params.toString()}`);
  },
};
