import type {
  AccessSpec,
  AccessStatus,
  AgentPodSpec,
  AgentReference,
  AgentSpecInput,
  AssemblySkillInput,
  Condition,
  ConfigMapKeySelectorInput,
  ContextItem,
  CredentialSpec,
  DiffStat,
  JobCompactionInput,
  JobFromPatchInput,
  MCPServerInput,
  Pagination,
  RunEffectiveSettings,
  RunGrantsInput,
  SessionInfo,
  TodoItem,
  WorkerStallPolicyInput,
} from './common';
// Job resource types.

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

/** One entry of a worktree listing: type is f (file), d (directory) or l (symbolic link). */
export interface JobFileEntry {
  name: string;
  type: 'f' | 'd' | 'l' | string;
  size: number;
  mtime?: string;
}
