// Copyright Contributors to the kubeadp project
import React from 'react';
import type { RoleItem, RolePolicyRule } from '../api/client';
import { ResourceTable, type ResourceColumn } from './ResourceTable';

/** Join a list of values for display: an empty list is a dash, the empty API
 *  group ("") is shown as "core". */
function joinList(values?: string[]): string {
  if (!values || values.length === 0) return '—';
  return values.map((v) => (v === '' ? 'core' : v)).join(', ');
}

const column = (
  key: keyof RolePolicyRule,
  label: string,
  mobileRole?: 'name',
): ResourceColumn<RolePolicyRule> => ({
  key,
  label,
  mobileRole,
  mobileLabel: label,
  mobileLine: true,
  className: 'whitespace-normal',
  render: (rule) => <span className={mobileRole ? 'whitespace-normal' : 'min-w-0 break-words'}>{joinList(rule[key])}</span>,
});

const COLUMNS: ResourceColumn<RolePolicyRule>[] = [
  column('verbs', 'Allowed Actions', 'name'),
  column('resources', 'Resources'),
  column('apiGroups', 'API Groups'),
  column('resourceNames', 'Resource Names'),
  column('nonResourceURLs', 'Non-Resource URLs'),
];

/** Read-only table of a role's policy rules. An empty cell is a dash (not a
 *  wildcard); the empty API group is shown as "core". Scope is deliberately
 *  not repeated here — the list shows it in a dedicated column and the detail
 *  page in its header, so it appears exactly once. */
export function RoleRuleRows({ rules }: { rules: RolePolicyRule[] }) {
  if (rules.length === 0) {
    return <p className="text-sm text-stone-500">This role grants no permissions.</p>;
  }
  return (
    <div className="rounded-xl border border-stone-200">
      <ResourceTable<RolePolicyRule>
        rows={rules}
        columns={COLUMNS}
        getRowKey={(rule) => String(rules.indexOf(rule))}
        emptyState={null}
        ariaLabel="Rules"
      />
    </div>
  );
}

/** Readable, lower-case kind label for a role user. */
function kindLabel(kind: string): string {
  if (kind === 'CronJob') return 'cron job';
  if (kind === 'AgentSession') return 'session';
  return kind.toLowerCase();
}

/** Short, user-facing description of what deleting a role does, including its
 *  known users. When the user list is incomplete it never claims the role is
 *  unused. Shared by the Roles list and the role detail page. */
export function describeRoleDeletion(item: RoleItem | null): React.ReactNode {
  if (!item) {
    return <p>Deleting this role removes its access grants.</p>;
  }
  const users = item.usedBy ?? [];
  let base: React.ReactNode;
  if (users.length === 0) {
    base = item.usedByIncomplete
      ? 'The list of references is incomplete. Sessions and jobs may still reference this role.'
      : 'No session, job or cron job references this role.';
  } else {
    const names = users
      .slice(0, 3)
      .map((u) => (
        <span key={`${u.kind}-${u.name}-${u.namespace}`} className="font-medium">
          {u.name} <span className="text-stone-400">({kindLabel(u.kind)})</span>
        </span>
      ));
    base = (
      <>
        It is referenced by{' '}
        {names.length > 1 ? (
          <>
            {names.slice(0, -1)}
            {names.length > 2 ? <span> and </span> : <span>, </span>}
            {names[names.length - 1]}
          </>
        ) : (
          names
        )}
        {users.length > 3 ? (
          <span className="text-stone-400"> and {users.length - 3} more</span>
        ) : null}
        {item.usedByIncomplete ? (
          <span className="text-stone-400"> (the list may be incomplete)</span>
        ) : null}
        .
      </>
    );
  }
  return (
    <>
      <p>
        Deleting <span className="font-medium">{item.name}</span> removes it
        {item.scope === 'cluster' ? ' cluster-wide' : ` from ${item.namespace}`}.
      </p>
      <p>{base}</p>
    </>
  );
}

export default RoleRuleRows;
