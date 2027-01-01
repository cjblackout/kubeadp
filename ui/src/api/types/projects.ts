import type { Condition, ConfigMapKeySelectorInput, ContextSyncConfig, MCPServerInput, RunGrantsInput } from './common';
// Project types.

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
