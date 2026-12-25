// Copyright Contributors to the kubeadp project
import type { RoleItem, RoleUser } from '../api/client';

/** Detail route for a role, namespaced or cluster-scoped. */
export function roleDetailPath(item: RoleItem): string {
  return item.scope === 'cluster'
    ? `/roles/cluster/${item.name}`
    : `/roles/${item.namespace}/${item.name}`;
}

/** Edit route for a role, namespaced or cluster-scoped. */
export function roleEditPath(item: RoleItem): string {
  return item.scope === 'cluster'
    ? `/roles/cluster/${item.name}/edit`
    : `/roles/${item.namespace}/${item.name}/edit`;
}

/** Console route for an object that references a role via its access spec. */
export function roleUserPath(user: RoleUser): string {
  if (user.kind === 'CronJob') return `/cronjobs/${user.namespace}/${user.name}`;
  if (user.kind === 'AgentSession') return `/sessions/${user.namespace}/${user.name}`;
  return `/jobs/${user.namespace}/${user.name}`;
}
