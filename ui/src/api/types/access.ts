import type { AccessRoleKind } from './common';
// Access role/discovery response types (the grantable-role picker and RBAC discovery).

export interface AccessPolicyRule {
  apiGroups?: string[];
  resources?: string[];
  resourceNames?: string[];
  verbs?: string[];
}

export interface AccessGrantableRole {
  kind: AccessRoleKind;
  name: string;
  namespace?: string;
  rules?: AccessPolicyRule[];
}

export interface AccessRolesResponse {
  roles: AccessGrantableRole[];
  operatorGrantAny: boolean;
  canEscalateRole: boolean;
  canEscalateClusterRole: boolean;
  canUpdate?: boolean;
}

export interface AccessAPIResource {
  name: string;
  namespaced: boolean;
  verbs: string[];
}

export interface AccessAPIGroup {
  name: string;
  resources: AccessAPIResource[];
}

export interface AccessDiscoveryResponse {
  groups: AccessAPIGroup[];
}
