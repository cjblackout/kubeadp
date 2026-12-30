import { useState } from 'react';
import type { AccessAPIGroup, AccessGrantableRole, AccessRoleRef, AccessRule, AccessSpec } from '../api/client';
import { hintClass, monoInputClass } from '../lib/formStyles';
import FormField from './FormField';
import ItemEditorTable from './ItemEditorTable';
import { RulesEditor, ScopeField, canonicalRuleKey, formatPolicyRulesSummary, scopeError, scopeText } from './RulesEditor';
import Select from './Select';

export const MAX_ACCESS_ENTRIES = 12;

export function isClusterWideRole(role: AccessRoleRef): boolean {
  return role.kind === 'ClusterRole' && !role.namespace;
}

export function isClusterAdminRole(role: AccessRoleRef): boolean {
  return role.kind === 'ClusterRole' && role.name === 'cluster-admin';
}

function canonicalRoleKey(role: AccessRoleRef): string {
  return `${role.kind}:${role.namespace ?? ''}:${role.name}`;
}

export function hasHighPrivilegeChanges(
  next: AccessSpec,
  ownerNamespace: string,
  previous?: AccessSpec,
): {
  clusterWide: string[];
  otherNamespaces: string[];
  clusterAdmin: boolean;
} {
  const prevRoleKeys = new Set((previous?.roles ?? []).map(canonicalRoleKey));
  const prevRuleKeys = new Set((previous?.rules ?? []).map(canonicalRuleKey));

  const clusterWide: string[] = [];
  const otherNsSet = new Set<string>();
  let clusterAdmin = false;

  for (const role of next.roles ?? []) {
    if (prevRoleKeys.has(canonicalRoleKey(role))) continue;
    if (isClusterAdminRole(role)) {
      clusterAdmin = true;
    }
    if (isClusterWideRole(role)) {
      clusterWide.push(role.name);
    } else if (role.namespace && role.namespace !== ownerNamespace) {
      otherNsSet.add(role.namespace);
    }
  }

  for (const rule of next.rules ?? []) {
    if (prevRuleKeys.has(canonicalRuleKey(rule))) continue;
    if (!rule.namespace) {
      clusterWide.push('Custom cluster-wide rule');
    } else if (rule.namespace !== ownerNamespace) {
      otherNsSet.add(rule.namespace);
    }
  }

  return {
    clusterWide,
    otherNamespaces: Array.from(otherNsSet).sort(),
    clusterAdmin,
  };
}

export interface AccessEditorProps {
  namespace: string;
  value: AccessSpec;
  onChange: (next: AccessSpec) => void;
  roles: AccessGrantableRole[];
  discoveryGroups: AccessAPIGroup[];
  operatorGrantAny: boolean;
  canEscalateRole: boolean;
  canEscalateClusterRole: boolean;
  idPrefix?: string;
}

const roleKey = (role: AccessRoleRef) => `${role.kind}:${role.kind === 'Role' ? role.namespace ?? '' : ''}:${role.name}`;

function RoleDraftEditor({
  idPrefix,
  namespace,
  roles,
  known,
  draft,
  setDraft,
}: {
  idPrefix: string;
  namespace: string;
  roles: AccessGrantableRole[];
  known: Map<string, AccessGrantableRole>;
  draft: AccessRoleRef;
  setDraft: (next: AccessRoleRef) => void;
}) {
  const chosen = known.get(roleKey(draft));
  const [customMode, setCustomMode] = useState(false);
  const isCustom = customMode || Boolean(draft.name && !chosen);
  const customValue = '__custom__';
  return (
    <div className="space-y-4">
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
        <FormField id={`${idPrefix}-role`} label="Role" required>
          <Select
            id={`${idPrefix}-role`}
            value={isCustom ? customValue : draft.name ? roleKey(draft) : ''}
            onChange={(key) => {
              if (key === customValue) {
                setCustomMode(true);
                setDraft({
                  kind: draft.kind,
                  name: draft.name || '',
                  namespace: draft.kind === 'Role' ? draft.namespace || namespace : namespace,
                });
                return;
              }
              setCustomMode(false);
              const role = known.get(key);
              if (role) {
                setDraft({
                  kind: role.kind,
                  name: role.name,
                  namespace: role.kind === 'Role' ? role.namespace || namespace : namespace,
                });
              }
            }}
            placeholder="Select a role"
            options={[
              ...roles.map((role) => ({
                value: roleKey(role),
                label: role.kind === 'Role' ? `${role.name} (${role.namespace || namespace})` : `${role.name} (cluster role)`,
              })),
              { value: customValue, label: 'Other (type name)' },
            ]}
          />
        </FormField>
        {draft.kind === 'ClusterRole' && (
          <ScopeField
            key={draft.name}
            id={`${idPrefix}-role-scope`}
            ownerNamespace={namespace}
            value={draft.namespace}
            onChange={(where) => {
              const { namespace: _old, ...role } = draft;
              setDraft(where === undefined ? role : { ...role, namespace: where });
            }}
            allowCluster
          />
        )}
      </div>
      {isCustom && (
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          <FormField id={`${idPrefix}-role-name`} label="Role Name" required>
            <input
              id={`${idPrefix}-role-name`}
              type="text"
              value={draft.name}
              onChange={(e) => setDraft({ ...draft, name: e.target.value })}
              placeholder="my-role"
              className={monoInputClass}
            />
          </FormField>
          <FormField id={`${idPrefix}-role-kind`} label="Kind">
            <Select
              id={`${idPrefix}-role-kind`}
              value={draft.kind}
              onChange={(k) => {
                const kind = k as AccessRoleRef['kind'];
                setDraft({
                  ...draft,
                  kind,
                  namespace: draft.namespace || namespace,
                });
              }}
              options={[
                { value: 'Role', label: 'Role' },
                { value: 'ClusterRole', label: 'ClusterRole' },
              ]}
            />
          </FormField>
        </div>
      )}
      {chosen && <p className={hintClass}>Allows: {formatPolicyRulesSummary(chosen.rules)}</p>}
    </div>
  );
}

/** Roles and own rules for the service account of one job or session. */
export function AccessEditor({
  namespace,
  value,
  onChange,
  roles,
  discoveryGroups,
  operatorGrantAny,
  canEscalateRole,
  canEscalateClusterRole,
  idPrefix = 'access-editor',
}: AccessEditorProps) {
  const known = new Map(roles.map((role) => [roleKey(role), role]));
  const rules = value.rules ?? [];
  const ownRulesBlocked = !operatorGrantAny
    ? 'Only listed roles can be granted. Additional roles and custom rules require a cluster administrator.'
    : !canEscalateRole && !canEscalateClusterRole
      ? 'Your account is not permitted to create custom rules. Select a role.'
      : null;
  return (
    <div className="space-y-6">
      <section aria-labelledby={`${idPrefix}-roles`} className="space-y-3">
        <h4 id={`${idPrefix}-roles`} className="text-sm font-medium text-stone-800">
          Roles
        </h4>
        <ItemEditorTable<AccessRoleRef>
          items={value.roles ?? []}
          columns={[
            { key: 'name', header: 'Role', className: 'min-w-[10rem]', render: (role) => <span className="font-mono break-words">{role.name}</span> },
            { key: 'scope', header: 'Scope', render: (role) => scopeText(role.namespace) },
            { key: 'allows', header: 'Permissions', className: 'min-w-[12rem]', render: (role) => formatPolicyRulesSummary(known.get(roleKey(role))?.rules) },
          ]}
          emptyText={roles.length === 0 ? 'No role is available to grant in this namespace.' : undefined}
          addLabel="Add Role"
          itemLabel="role"
          max={MAX_ACCESS_ENTRIES}
          createDraft={() => ({ kind: 'Role', name: '', namespace })}
          validateDraft={(draft, index, all) => {
            if (!draft.name) return ['Choose a role.'];
            const where = scopeError(draft.namespace);
            if (where) return [where];
            return all.some((role, i) => i !== index && canonicalRoleKey(role) === canonicalRoleKey(draft))
              ? ['This role has already been added.']
              : [];
          }}
          onChange={(next) => onChange({ ...value, roles: next })}
          renderEditor={(draft, setDraft) => (
            <RoleDraftEditor
              idPrefix={idPrefix}
              namespace={namespace}
              roles={roles}
              known={known}
              draft={draft}
              setDraft={setDraft}
            />
          )}
        />
      </section>

      <section aria-labelledby={`${idPrefix}-rules`} className="space-y-3">
        <h4 id={`${idPrefix}-rules`} className="text-sm font-medium text-stone-800">
          Custom Rules
        </h4>
        {ownRulesBlocked && <p className={hintClass}>{ownRulesBlocked}</p>}
        {(!ownRulesBlocked || rules.length > 0) && (
          <RulesEditor
            idPrefix={`${idPrefix}-rule`}
            rules={rules}
            onChange={(next) => onChange({ ...value, rules: next as AccessRule[] })}
            discoveryGroups={discoveryGroups}
            readOnly={!!ownRulesBlocked}
            max={MAX_ACCESS_ENTRIES}
            scope={{ ownerNamespace: namespace, allowCluster: canEscalateClusterRole, allowNamespaces: canEscalateRole }}
          />
        )}
      </section>
    </div>
  );
}

export default AccessEditor;
