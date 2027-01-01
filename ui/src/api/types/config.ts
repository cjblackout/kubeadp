import type { ProxyConfigInfo, WorkerConfigInput } from './common';
// KubeadpConfig and server/info types.

export interface SystemImageConfig {
  image?: string;
  imagePullPolicy?: string;
}

export interface CleanupConfig {
  ttlSecondsAfterFinished?: number;
  maxRetainedJobs?: number;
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
