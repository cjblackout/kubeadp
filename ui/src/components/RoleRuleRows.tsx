// Copyright Contributors to the kubeadp project
import React from 'react';
import type { RoleItem, RolePolicyRule } from '../api/client';

const TH = 'px-4 py-2.5 text-left text-[11px] font-display font-medium text-stone-400';
const TD = 'px-4 py-2.5 text-sm';

/** Join a list of values for display: an empty list is a dash, the empty API
 *  group ("") is shown as "core". */
function joinList(values?: string[]): string {
  if (!values || values.length === 0) return '—';
  return values.map((v) => (v === '' ? 'core' : v)).join(', ');
}

/** Read-only table of a role's policy rules. An empty cell is a dash (not a
 *  wildcard); the empty API group is shown as "core". Scope is deliberately
 *  not repeated here — the list shows it in a dedicated column and the detail
 *  page in its header, so it appears exactly once. */
export function RoleRuleRows({ rules }: { rules: RolePolicyRule[] }) {
  if (rules.length === 0) {
    return <p className="text-sm text-stone-500">This role grants no permissions.</p>;
  }
  return (
    <div className="overflow-x-auto rounded-lg border border-stone-200">
      <table className="w-full min-w-[560px]">
        <thead>
          <tr className="border-b border-stone-200 bg-stone-50">
            <th className={TH}>Verbs</th>
            <th className={TH}>Resources</th>
            <th className={TH}>API Groups</th>
            <th className={TH}>Names</th>
            <th className={TH}>Non-Resource URLs</th>
          </tr>
        </thead>
        <tbody>
          {rules.map((rule, i) => (
            <tr key={i} className="border-b border-stone-100 last:border-0">
              <td className={TD}>{joinList(rule.verbs)}</td>
              <td className={TD}>{joinList(rule.resources)}</td>
              <td className={TD}>{joinList(rule.apiGroups)}</td>
              <td className={TD}>{joinList(rule.resourceNames)}</td>
              <td className={TD}>{joinList(rule.nonResourceURLs)}</td>
            </tr>
          ))}
        </tbody>
      </table>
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
      ? 'Its user list is incomplete, so sessions and jobs may still reference it.'
      : 'It is not currently used by any session, job or cron job.';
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
        {item.scope === 'cluster' ? ' for the whole cluster' : ` from ${item.namespace}`}.
      </p>
      <p>{base}</p>
    </>
  );
}

export default RoleRuleRows;
