import type { AccessRoleKind } from './common';
// Native Role / ClusterRole types.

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
