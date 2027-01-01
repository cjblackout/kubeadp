import type {
  AgentHost,
  AgentPodSpec,
  AgentReference,
  AgentSpecInput,
  AgentTemplateSpecInput,
  CompactionInput,
  Condition,
  CreatePersistenceConfig,
  CredentialInfo,
  OrchestratorConfig,
  OrchestratorStatus,
  Pagination,
  PluginInfo,
  ProxyConfigInfo,
  QuotaInfo,
  ServerStatusInfo,
  StandbyInfo,
  UpdatePolicyInfo,
  WorkerConfigInput,
} from './common';
// Agent, AgentTemplate, worker, quota and auth types.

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

export interface WorkerQuotaState {
  state: 'not_refreshed' | 'unsupported' | 'error' | string;
  message?: string;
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

// Worker auth types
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

// Capabilities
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
