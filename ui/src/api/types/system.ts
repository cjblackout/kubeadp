// System control-plane log and run-log entry types.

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
