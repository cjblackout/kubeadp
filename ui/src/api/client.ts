// API Client for kubeadp
//
// Thin aggregator: the public surface of this module is the same set of names
// as before the refactor — every type, helper and the `api` object — but the
// implementation now lives in dedicated modules:
//   - transport.ts  : errors + request helpers + query builder
//   - types/*       : pure type definitions grouped by area
//   - resources.ts  : the generic, per-kind resource client
//   - specials.ts   : non-generic endpoints + a2aApi
//
// The A2A interfaces below are kept PHYSICALLY here (and mirrored in
// types/a2a.ts, which specials.ts imports) because ui/src/api/__tests__/
// a2aTypes.test.ts parses this file's literal source to keep the TypeScript
// shape aligned with the server's JSON tags.

// Types
export * from './types/common';
export * from './types/jobs';
export * from './types/agents';
export * from './types/sessions';
export * from './types/cronjobs';
export * from './types/teams';
export * from './types/projects';
export * from './types/roles';
export * from './types/config';
export * from './types/access';
export * from './types/system';
import type {
  A2APolicyEffect,
  A2APolicyAction,
  A2APolicySpec,
  A2APolicyListResponse,
  A2APolicyCreateRequest,
  A2APolicyUpdateRequest,
  A2ACanMessageQuery,
} from './types/a2a';
export type {
  A2APolicyEffect,
  A2APolicyAction,
  A2APolicySpec,
  A2APolicyListResponse,
  A2APolicyCreateRequest,
  A2APolicyUpdateRequest,
  A2ACanMessageQuery,
} from './types/a2a';

// Agent messaging (parity-checked against the server by a2aTypes.test.ts).
// A2ADirectoryEntry mirrors internal/server/types.DirectoryEntry (JSON tags are
// the source of truth; ui/src/api/__tests__/a2aTypes.test.ts compares them).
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

// Transport helpers (explicit, so internal helpers stay private)
export {
  ApiError,
  request,
  requestText,
  isNotFoundError,
  isForbiddenError,
  isConflictError,
  namespacesError,
  httpError,
  retryUnlessClientError,
} from './transport';

import { resources } from './resources';
import { specials, a2aApi } from './specials';

export { a2aApi };

export const api = {
  ...resources,
  ...specials,
};

export default api;
