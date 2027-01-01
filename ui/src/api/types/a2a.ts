// A2A (agent messaging) types.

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

export interface A2ARunRef {
  kind: string;
  name: string;
  agent: string;
  namespace: string;
}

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
