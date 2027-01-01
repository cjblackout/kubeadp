import type {
  AccessSpec,
  AgentReference,
  AssemblySkillInput,
  Condition,
  ConfigMapKeySelectorInput,
  ContextItem,
  CredentialSpec,
  JobCompactionInput,
  JobFromPatchInput,
  MCPServerInput,
  Pagination,
  RunGrantsInput,
  WorkerStallPolicyInput,
} from './common';
// CronJob types.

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
