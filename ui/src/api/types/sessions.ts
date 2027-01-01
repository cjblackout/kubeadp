import type {
  AccessSpec,
  AccessStatus,
  AssemblySkillInput,
  Condition,
  ContextItem,
  CredentialSpec,
  MCPServerInput,
  Pagination,
  RunEffectiveSettings,
} from './common';
// AgentSession and session-share types.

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
