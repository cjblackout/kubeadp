import React, { useMemo, useState } from 'react';
import type {
  AccessAPIGroup,
  AccessGrantableRole,
  AccessPolicyRule,
  AccessRoleRef,
  AccessRule,
  AccessSpec,
} from '../api/client';

export const MAX_ACCESS_ENTRIES = 12;

export type ScopeMode = 'this' | 'other' | 'cluster';

const DEFAULT_VERBS = ['get', 'list', 'watch', 'create', 'update', 'patch', 'delete'];

export function formatPolicyRulesSummary(rules?: AccessPolicyRule[]): string {
  if (!rules || rules.length === 0) return 'No rules listed.';
  return rules
    .map((rule) => {
      const groups = (rule.apiGroups ?? [''])
        .map((g) => (g === '' ? 'core' : g))
        .join(', ');
      const resources = (rule.resources ?? ['*']).join(', ');
      const verbs = (rule.verbs ?? ['*']).join(', ');
      const names =
        rule.resourceNames && rule.resourceNames.length > 0
          ? ` (${rule.resourceNames.join(', ')})`
          : '';
      return `${verbs} ${resources}${names} in ${groups}`;
    })
    .join('; ');
}

export function isClusterWideRole(role: AccessRoleRef): boolean {
  return role.kind === 'ClusterRole' && !role.namespace;
}

export function isClusterAdminRole(role: AccessRoleRef): boolean {
  return role.kind === 'ClusterRole' && role.name === 'cluster-admin';
}

function canonicalRoleKey(role: AccessRoleRef): string {
  return `${role.kind}:${role.namespace ?? ''}:${role.name}`;
}

function canonicalRuleKey(rule: AccessRule): string {
  const norm = (arr?: string[]) => [...(arr ?? [])].sort().join(',');
  return [
    rule.namespace ?? '',
    norm(rule.apiGroups),
    norm(rule.resources),
    norm(rule.resourceNames),
    norm(rule.verbs),
  ].join('|');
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

function splitList(raw: string): string[] {
  return raw
    .split(',')
    .map((s) => s.trim())
    .filter((s) => s.length > 0);
}

function displayGroup(g: string): string {
  return g === '' ? 'core' : g;
}

interface ChipMultiSelectProps {
  id: string;
  label: string;
  options: string[];
  selected: string[];
  onChange: (next: string[]) => void;
  formatOption?: (value: string) => string;
  placeholder?: string;
  allowCustom?: boolean;
}

function ChipMultiSelect({
  id,
  label,
  options,
  selected,
  onChange,
  formatOption = (v) => v,
  placeholder = 'Search or type a value...',
  allowCustom = true,
}: ChipMultiSelectProps) {
  const [search, setSearch] = useState('');
  const [open, setOpen] = useState(false);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return options.filter(
      (opt) =>
        !selected.includes(opt) &&
        (!q || opt.toLowerCase().includes(q) || formatOption(opt).toLowerCase().includes(q)),
    );
  }, [options, selected, search, formatOption]);

  const addValue = (rawVal: string) => {
    const val = rawVal === 'core' ? '' : rawVal.trim();
    if (rawVal.trim() === '' && rawVal !== 'core') return;
    if (!selected.includes(val)) {
      onChange([...selected, val]);
    }
    setSearch('');
  };

  const removeValue = (val: string) => {
    onChange(selected.filter((item) => item !== val));
  };

  const handleKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'Enter' && search.trim() !== '') {
      e.preventDefault();
      if (filtered.length > 0) {
        addValue(filtered[0]);
      } else if (allowCustom) {
        addValue(search.trim());
      }
    } else if (e.key === 'Escape') {
      setOpen(false);
    }
  };

  return (
    <div className="space-y-1.5">
      <label htmlFor={id} className="block text-xs font-medium text-stone-700">
        {label}
      </label>

      {selected.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {selected.map((val) => (
            <span
              key={val === '' ? '__core__' : val}
              className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full text-xs font-medium bg-primary-50 text-primary-700 border border-primary-200"
            >
              <span>{formatOption(val)}</span>
              <button
                type="button"
                onClick={() => removeValue(val)}
                aria-label={`Remove ${formatOption(val)}`}
                className="min-w-[20px] min-h-[20px] inline-flex items-center justify-center rounded-full hover:bg-primary-100 focus:outline-none focus:ring-2 focus:ring-primary-500"
              >
                ×
              </button>
            </span>
          ))}
        </div>
      )}

      <div className="relative">
        <input
          id={id}
          type="text"
          value={search}
          onFocus={() => setOpen(true)}
          onBlur={() => setTimeout(() => setOpen(false), 150)}
          onChange={(e) => {
            setSearch(e.target.value);
            setOpen(true);
          }}
          onKeyDown={handleKeyDown}
          placeholder={placeholder}
          className="w-full min-h-[40px] rounded-lg border border-stone-300 bg-white px-3 py-2 text-sm text-stone-900 placeholder:text-stone-400 focus:outline-none focus:ring-2 focus:ring-primary-500"
        />

        {open && (filtered.length > 0 || (allowCustom && search.trim() !== '')) && (
          <div
            role="listbox"
            aria-label={`${label} options`}
            className="absolute z-20 mt-1 w-full max-h-48 overflow-y-auto rounded-lg border border-stone-200 bg-white shadow-lg py-1"
          >
            {filtered.slice(0, 50).map((opt) => (
              <button
                key={opt === '' ? '__core__' : opt}
                type="button"
                onMouseDown={(e) => {
                  e.preventDefault();
                  addValue(opt);
                }}
                className="w-full min-h-[40px] text-left px-3 py-2 text-sm text-stone-800 hover:bg-stone-100 focus:bg-stone-100 focus:outline-none"
              >
                {formatOption(opt)}
              </button>
            ))}
            {allowCustom &&
              search.trim() !== '' &&
              !options.includes(search.trim()) &&
              !selected.includes(search.trim() === 'core' ? '' : search.trim()) && (
                <button
                  type="button"
                  onMouseDown={(e) => {
                    e.preventDefault();
                    addValue(search.trim());
                  }}
                  className="w-full min-h-[40px] text-left px-3 py-2 text-sm text-primary-700 hover:bg-primary-50 border-t border-stone-100 focus:outline-none"
                >
                  Use custom value &ldquo;{search.trim()}&rdquo;
                </button>
              )}
          </div>
        )}
      </div>
    </div>
  );
}

interface ScopeControlProps {
  idPrefix: string;
  ownerNamespace: string;
  mode: ScopeMode;
  otherNamespace: string;
  onModeChange: (next: ScopeMode) => void;
  onOtherNamespaceChange: (next: string) => void;
  allowCluster: boolean;
  disabled?: boolean;
}

function ScopeControl({
  idPrefix,
  ownerNamespace,
  mode,
  otherNamespace,
  onModeChange,
  onOtherNamespaceChange,
  allowCluster,
  disabled = false,
}: ScopeControlProps) {
  return (
    <div className="space-y-2">
      <span className="block text-xs font-medium text-stone-700">Scope</span>
      <div className="flex flex-wrap gap-2" role="radiogroup" aria-label="Scope">
        <button
          type="button"
          role="radio"
          aria-checked={mode === 'this'}
          disabled={disabled}
          onClick={() => onModeChange('this')}
          className={`min-h-[40px] px-3 py-2 rounded-lg border text-sm font-medium transition-colors disabled:opacity-50 ${
            mode === 'this'
              ? 'border-primary-500 bg-primary-50 text-primary-700'
              : 'border-stone-300 bg-white text-stone-700 hover:bg-stone-50'
          }`}
        >
          This Namespace
        </button>
        <button
          type="button"
          role="radio"
          aria-checked={mode === 'other'}
          disabled={disabled}
          onClick={() => onModeChange('other')}
          className={`min-h-[40px] px-3 py-2 rounded-lg border text-sm font-medium transition-colors disabled:opacity-50 ${
            mode === 'other'
              ? 'border-primary-500 bg-primary-50 text-primary-700'
              : 'border-stone-300 bg-white text-stone-700 hover:bg-stone-50'
          }`}
        >
          Other Namespace
        </button>
        {allowCluster && (
          <button
            type="button"
            role="radio"
            aria-checked={mode === 'cluster'}
            disabled={disabled}
            onClick={() => onModeChange('cluster')}
            className={`min-h-[40px] px-3 py-2 rounded-lg border text-sm font-medium transition-colors disabled:opacity-50 ${
              mode === 'cluster'
                ? 'border-amber-500 bg-amber-50 text-amber-800'
                : 'border-stone-300 bg-white text-stone-700 hover:bg-stone-50'
            }`}
          >
            Whole Cluster
          </button>
        )}
      </div>

      {mode === 'this' && (
        <p className="text-xs text-stone-500">
          Applies in namespace {ownerNamespace}.
        </p>
      )}
      {mode === 'other' && (
        <div>
          <label htmlFor={`${idPrefix}-other-ns`} className="sr-only">
            Target Namespace
          </label>
          <input
            id={`${idPrefix}-other-ns`}
            type="text"
            disabled={disabled}
            value={otherNamespace}
            onChange={(e) => onOtherNamespaceChange(e.target.value)}
            placeholder="Enter namespace name"
            className="w-full min-h-[40px] rounded-lg border border-stone-300 bg-white px-3 py-2 text-sm text-stone-900 placeholder:text-stone-400 focus:outline-none focus:ring-2 focus:ring-primary-500"
          />
        </div>
      )}
      {mode === 'cluster' && (
        <p className="text-xs text-amber-700">
          Applies across every namespace in the cluster.
        </p>
      )}
    </div>
  );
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
  readOnly?: boolean;
  idPrefix?: string;
}

export function AccessEditor({
  namespace,
  value,
  onChange,
  roles,
  discoveryGroups,
  operatorGrantAny,
  canEscalateRole,
  canEscalateClusterRole,
  readOnly = false,
  idPrefix = 'access-editor',
}: AccessEditorProps) {
  const roleEntries = value.roles ?? [];
  const ruleEntries = value.rules ?? [];

  const [selectedRoleKey, setSelectedRoleKey] = useState('');
  const [roleScopeMode, setRoleScopeMode] = useState<ScopeMode>('this');
  const [roleOtherNs, setRoleOtherNs] = useState('');
  const [editingRoleIndex, setEditingRoleIndex] = useState<number | null>(null);
  const [roleError, setRoleError] = useState<string | null>(null);

  const [ruleScopeMode, setRuleScopeMode] = useState<ScopeMode>('this');
  const [ruleOtherNs, setRuleOtherNs] = useState('');
  const [ruleGroups, setRuleGroups] = useState<string[]>(['']);
  const [ruleResources, setRuleResources] = useState<string[]>([]);
  const [ruleResourceNames, setRuleResourceNames] = useState('');
  const [ruleVerbs, setRuleVerbs] = useState<string[]>(['get', 'list']);
  const [editingRuleIndex, setEditingRuleIndex] = useState<number | null>(null);
  const [ruleError, setRuleError] = useState<string | null>(null);

  const roleKey = (r: AccessGrantableRole) => `${r.kind}:${r.namespace ?? ''}:${r.name}`;

  const selectedRole = useMemo(
    () => roles.find((r) => roleKey(r) === selectedRoleKey),
    [roles, selectedRoleKey],
  );

  const canAddAnyCustomRule = operatorGrantAny && (canEscalateRole || canEscalateClusterRole);
  const ownRuleBlocker = useMemo(() => {
    if (!operatorGrantAny) {
      return 'The operator is configured to allow listed roles only. Ask a cluster administrator to add the role you need or enable custom rules.';
    }
    if (!canEscalateRole && !canEscalateClusterRole) {
      return 'You do not have permission to create custom rules. Choose an existing role instead.';
    }
    return null;
  }, [operatorGrantAny, canEscalateRole, canEscalateClusterRole]);

  const ruleScopeBlocker = useMemo(() => {
    if (!operatorGrantAny) return null;
    if (ruleScopeMode === 'cluster' && !canEscalateClusterRole) {
      return 'You cannot create cluster-wide rules. Choose This Namespace or Other Namespace.';
    }
    if (ruleScopeMode !== 'cluster' && !canEscalateRole) {
      return 'You cannot create namespaced rules in this namespace.';
    }
    return null;
  }, [operatorGrantAny, canEscalateRole, canEscalateClusterRole, ruleScopeMode]);

  const discoveredGroups = useMemo(() => {
    const names = new Set<string>(['']);
    for (const g of discoveryGroups) {
      names.add(g.name);
    }
    return Array.from(names).sort((a, b) => {
      if (a === '') return -1;
      if (b === '') return 1;
      return a.localeCompare(b);
    });
  }, [discoveryGroups]);

  const suggestedResources = useMemo(() => {
    const names = new Set<string>();
    const activeGroups = ruleGroups.length > 0 ? new Set(ruleGroups) : null;
    for (const g of discoveryGroups) {
      if (activeGroups && !activeGroups.has(g.name)) continue;
      for (const r of g.resources) {
        names.add(r.name);
      }
    }
    return Array.from(names).sort();
  }, [discoveryGroups, ruleGroups]);

  const availableVerbs = useMemo(() => {
    const verbs = new Set<string>();
    const activeResources = new Set(ruleResources);
    for (const g of discoveryGroups) {
      for (const r of g.resources) {
        if (activeResources.size > 0 && !activeResources.has(r.name)) continue;
        for (const v of r.verbs) verbs.add(v);
      }
    }
    if (verbs.size === 0) {
      return DEFAULT_VERBS;
    }
    return Array.from(verbs).sort();
  }, [discoveryGroups, ruleResources]);

  const resolveScopeNamespace = (mode: ScopeMode, otherNs: string): string | undefined => {
    if (mode === 'cluster') return undefined;
    if (mode === 'other') return otherNs.trim() || undefined;
    return namespace;
  };

  const handleSaveRole = () => {
    if (!selectedRole) return;
    setRoleError(null);

    if (selectedRole.kind === 'ClusterRole' && roleScopeMode === 'other' && !roleOtherNs.trim()) {
      setRoleError('Enter a namespace for the selected scope.');
      return;
    }

    const entry: AccessRoleRef =
      selectedRole.kind === 'Role'
        ? { kind: 'Role', name: selectedRole.name, namespace: selectedRole.namespace || namespace }
        : roleScopeMode === 'cluster'
          ? { kind: 'ClusterRole', name: selectedRole.name }
          : {
              kind: 'ClusterRole',
              name: selectedRole.name,
              namespace: resolveScopeNamespace(roleScopeMode, roleOtherNs) || namespace,
            };

    const dupKey = canonicalRoleKey(entry);
    const duplicate = roleEntries.some(
      (existing, i) => i !== editingRoleIndex && canonicalRoleKey(existing) === dupKey,
    );
    if (duplicate) {
      setRoleError('This role is already in the list with the same scope.');
      return;
    }

    const nextRoles = [...roleEntries];
    if (editingRoleIndex !== null) {
      nextRoles[editingRoleIndex] = entry;
    } else {
      if (nextRoles.length >= MAX_ACCESS_ENTRIES) return;
      nextRoles.push(entry);
    }
    onChange({ ...value, roles: nextRoles });
    setSelectedRoleKey('');
    setRoleScopeMode('this');
    setRoleOtherNs('');
    setEditingRoleIndex(null);
  };

  const handleEditRole = (index: number) => {
    const entry = roleEntries[index];
    const match = roles.find(
      (r) =>
        r.kind === entry.kind &&
        r.name === entry.name &&
        (entry.kind === 'ClusterRole' || r.namespace === entry.namespace),
    );
    if (match) {
      setSelectedRoleKey(roleKey(match));
    }
    if (!entry.namespace) {
      setRoleScopeMode('cluster');
      setRoleOtherNs('');
    } else if (entry.namespace === namespace) {
      setRoleScopeMode('this');
      setRoleOtherNs('');
    } else {
      setRoleScopeMode('other');
      setRoleOtherNs(entry.namespace);
    }
    setRoleError(null);
    setEditingRoleIndex(index);
  };

  const handleRemoveRole = (index: number) => {
    const nextRoles = roleEntries.filter((_, i) => i !== index);
    onChange({ ...value, roles: nextRoles });
    if (editingRoleIndex === index) {
      setEditingRoleIndex(null);
      setSelectedRoleKey('');
      setRoleError(null);
    }
  };

  const toggleVerb = (verb: string) => {
    setRuleVerbs((prev) =>
      prev.includes(verb) ? prev.filter((v) => v !== verb) : [...prev, verb],
    );
  };

  const handleSaveRule = () => {
    if (ownRuleBlocker || ruleScopeBlocker) return;
    setRuleError(null);
    if (ruleScopeMode === 'other' && !ruleOtherNs.trim()) {
      setRuleError('Enter a namespace for the selected scope.');
      return;
    }
    if (ruleResources.length === 0 || ruleVerbs.length === 0) return;

    const ns = resolveScopeNamespace(ruleScopeMode, ruleOtherNs);
    const apiGroups = ruleGroups.length === 0 ? [''] : [...ruleGroups];
    const resourceNames = splitList(ruleResourceNames);

    const entry: AccessRule = {
      ...(ns ? { namespace: ns } : {}),
      apiGroups,
      resources: [...ruleResources],
      ...(resourceNames.length > 0 ? { resourceNames } : {}),
      verbs: [...ruleVerbs],
    };

    const dupKey = canonicalRuleKey(entry);
    const duplicate = ruleEntries.some(
      (existing, i) => i !== editingRuleIndex && canonicalRuleKey(existing) === dupKey,
    );
    if (duplicate) {
      setRuleError('An identical custom rule is already in the list.');
      return;
    }

    const nextRules = [...ruleEntries];
    if (editingRuleIndex !== null) {
      nextRules[editingRuleIndex] = entry;
    } else {
      if (nextRules.length >= MAX_ACCESS_ENTRIES) return;
      nextRules.push(entry);
    }
    onChange({ ...value, rules: nextRules });
    setRuleScopeMode('this');
    setRuleOtherNs('');
    setRuleGroups(['']);
    setRuleResources([]);
    setRuleResourceNames('');
    setRuleVerbs(['get', 'list']);
    setEditingRuleIndex(null);
  };

  const handleEditRule = (index: number) => {
    const entry = ruleEntries[index];
    if (!entry.namespace) {
      setRuleScopeMode('cluster');
      setRuleOtherNs('');
    } else if (entry.namespace === namespace) {
      setRuleScopeMode('this');
      setRuleOtherNs('');
    } else {
      setRuleScopeMode('other');
      setRuleOtherNs(entry.namespace);
    }
    setRuleGroups(entry.apiGroups && entry.apiGroups.length > 0 ? [...entry.apiGroups] : ['']);
    setRuleResources([...(entry.resources ?? [])]);
    setRuleResourceNames((entry.resourceNames ?? []).join(', '));
    setRuleVerbs([...(entry.verbs ?? [])]);
    setRuleError(null);
    setEditingRuleIndex(index);
  };

  const handleRemoveRule = (index: number) => {
    const nextRules = ruleEntries.filter((_, i) => i !== index);
    onChange({ ...value, rules: nextRules });
    if (editingRuleIndex === index) {
      setEditingRuleIndex(null);
      setRuleError(null);
    }
  };

  const rolesAtLimit = roleEntries.length >= MAX_ACCESS_ENTRIES && editingRoleIndex === null;
  const rulesAtLimit = ruleEntries.length >= MAX_ACCESS_ENTRIES && editingRuleIndex === null;

  return (
    <div className="space-y-6">
      {/* Existing roles section */}
      <section aria-labelledby={`${idPrefix}-roles-heading`} className="space-y-3">
        <div className="flex flex-wrap items-baseline justify-between gap-2">
          <h4 id={`${idPrefix}-roles-heading`} className="text-sm font-semibold text-stone-900">
            Roles
          </h4>
          <span className="text-xs text-stone-500">
            {roleEntries.length} of {MAX_ACCESS_ENTRIES} used
          </span>
        </div>

        {roleEntries.length === 0 ? (
          <p className="text-sm text-stone-500">No existing roles selected.</p>
        ) : (
          <div className="border border-stone-200 rounded-lg overflow-hidden">
            {/* Desktop table */}
            <table className="hidden md:table min-w-full divide-y divide-stone-200 text-sm">
              <thead className="bg-stone-50">
                <tr>
                  <th className="px-3 py-2 text-left font-medium text-stone-600">Role</th>
                  <th className="px-3 py-2 text-left font-medium text-stone-600">Scope</th>
                  {!readOnly && (
                    <th className="px-3 py-2 text-right font-medium text-stone-600">Actions</th>
                  )}
                </tr>
              </thead>
              <tbody className="divide-y divide-stone-200 bg-white">
                {roleEntries.map((entry, idx) => (
                  <tr key={`${canonicalRoleKey(entry)}-${idx}`}>
                    <td className="px-3 py-2 text-stone-900 break-all">
                      <span className="font-medium">{entry.name}</span>{' '}
                      <span className="text-xs text-stone-500">({entry.kind})</span>
                    </td>
                    <td className="px-3 py-2 text-stone-600">
                      {entry.namespace ? `Namespace ${entry.namespace}` : 'Whole Cluster'}
                    </td>
                    {!readOnly && (
                      <td className="px-3 py-2 text-right whitespace-nowrap space-x-2">
                        <button
                          type="button"
                          onClick={() => handleEditRole(idx)}
                          className="min-h-[40px] px-2 text-xs font-medium text-primary-600 hover:underline focus:outline-none focus:ring-2 focus:ring-primary-500 rounded"
                        >
                          Edit
                        </button>
                        <button
                          type="button"
                          onClick={() => handleRemoveRole(idx)}
                          className="min-h-[40px] px-2 text-xs font-medium text-red-600 hover:underline focus:outline-none focus:ring-2 focus:ring-red-500 rounded"
                        >
                          Remove
                        </button>
                      </td>
                    )}
                  </tr>
                ))}
              </tbody>
            </table>

            {/* Mobile stacked rows */}
            <ul className="md:hidden divide-y divide-stone-200 bg-white">
              {roleEntries.map((entry, idx) => (
                <li key={`m-${canonicalRoleKey(entry)}-${idx}`} className="p-3 space-y-1.5 text-sm">
                  <div className="font-medium text-stone-900 break-all">
                    {entry.name} <span className="text-xs font-normal text-stone-500">({entry.kind})</span>
                  </div>
                  <div className="text-xs text-stone-600">
                    Scope: {entry.namespace ? `Namespace ${entry.namespace}` : 'Whole Cluster'}
                  </div>
                  {!readOnly && (
                    <div className="flex flex-wrap gap-2 pt-1">
                      <button
                        type="button"
                        onClick={() => handleEditRole(idx)}
                        className="min-h-[40px] px-3 rounded-lg border border-stone-300 text-xs font-medium text-primary-700 bg-white focus:outline-none focus:ring-2 focus:ring-primary-500"
                      >
                        Edit
                      </button>
                      <button
                        type="button"
                        onClick={() => handleRemoveRole(idx)}
                        className="min-h-[40px] px-3 rounded-lg border border-red-200 text-xs font-medium text-red-700 bg-white focus:outline-none focus:ring-2 focus:ring-red-500"
                      >
                        Remove
                      </button>
                    </div>
                  )}
                </li>
              ))}
            </ul>
          </div>
        )}

        {!readOnly && (
          <div className="space-y-3 pt-1">
            {roles.length === 0 ? (
              <p className="text-sm text-stone-500">
                No roles are currently available for you to grant in this namespace.
              </p>
            ) : (
              <div className="space-y-3">
                <div>
                  <label
                    htmlFor={`${idPrefix}-role-select`}
                    className="block text-xs font-medium text-stone-700 mb-1"
                  >
                    Available Role
                  </label>
                  <select
                    id={`${idPrefix}-role-select`}
                    value={selectedRoleKey}
                    onChange={(e) => {
                      const nextKey = e.target.value;
                      setSelectedRoleKey(nextKey);
                      setRoleError(null);
                      // Always default to This Namespace so a ClusterRole never silently becomes cluster-wide.
                      setRoleScopeMode('this');
                      setRoleOtherNs('');
                    }}
                    className="w-full min-h-[40px] rounded-lg border border-stone-300 bg-white px-3 py-2 text-sm text-stone-900 focus:outline-none focus:ring-2 focus:ring-primary-500"
                  >
                    <option value="">Choose a role...</option>
                    {roles.map((r) => (
                      <option key={roleKey(r)} value={roleKey(r)}>
                        {r.name} ({r.kind}
                        {r.namespace ? ` in ${r.namespace}` : ''})
                      </option>
                    ))}
                  </select>
                </div>

                {selectedRole?.kind === 'ClusterRole' && (
                  <ScopeControl
                    idPrefix={`${idPrefix}-role-scope`}
                    ownerNamespace={namespace}
                    mode={roleScopeMode}
                    otherNamespace={roleOtherNs}
                    onModeChange={setRoleScopeMode}
                    onOtherNamespaceChange={setRoleOtherNs}
                    allowCluster
                  />
                )}
              </div>
            )}

            {selectedRole && (
              <div className="rounded-lg border border-stone-200 bg-stone-50 px-3 py-2 text-xs text-stone-600">
                <span className="font-medium text-stone-800">Allows: </span>
                {formatPolicyRulesSummary(selectedRole.rules)}
              </div>
            )}

            {roleError && (
              <p role="alert" className="text-xs text-red-600">
                {roleError}
              </p>
            )}

            <div className="flex flex-wrap items-center gap-2">
              <button
                type="button"
                disabled={!selectedRole || rolesAtLimit}
                onClick={handleSaveRole}
                className="min-h-[40px] px-4 py-2 text-sm font-medium rounded-lg bg-primary-600 text-white hover:bg-primary-700 disabled:opacity-50 disabled:cursor-not-allowed focus:outline-none focus:ring-2 focus:ring-primary-500"
              >
                {editingRoleIndex !== null ? 'Update Role' : 'Add Role'}
              </button>
              {editingRoleIndex !== null && (
                <button
                  type="button"
                  onClick={() => {
                    setEditingRoleIndex(null);
                    setSelectedRoleKey('');
                    setRoleError(null);
                  }}
                  className="min-h-[40px] px-4 py-2 text-sm font-medium rounded-lg border border-stone-300 bg-white text-stone-700 hover:bg-stone-50 focus:outline-none focus:ring-2 focus:ring-stone-400"
                >
                  Cancel Edit
                </button>
              )}
              {rolesAtLimit && (
                <span className="text-xs text-amber-700">
                  Maximum of {MAX_ACCESS_ENTRIES} roles reached.
                </span>
              )}
            </div>
          </div>
        )}
      </section>

      {/* Own permissions section */}
      <section
        aria-labelledby={`${idPrefix}-rules-heading`}
        className="space-y-3 border-t border-stone-200 pt-5"
      >
        <div className="flex flex-wrap items-baseline justify-between gap-2">
          <h4 id={`${idPrefix}-rules-heading`} className="text-sm font-semibold text-stone-900">
            Custom Rules
          </h4>
          <span className="text-xs text-stone-500">
            {ruleEntries.length} of {MAX_ACCESS_ENTRIES} used
          </span>
        </div>

        {ruleEntries.length === 0 ? (
          <p className="text-sm text-stone-500">No custom rules added.</p>
        ) : (
          <div className="border border-stone-200 rounded-lg overflow-hidden">
            {/* Desktop table */}
            <table className="hidden md:table min-w-full divide-y divide-stone-200 text-sm">
              <thead className="bg-stone-50">
                <tr>
                  <th className="px-3 py-2 text-left font-medium text-stone-600">Allows</th>
                  <th className="px-3 py-2 text-left font-medium text-stone-600">Scope</th>
                  {!readOnly && (
                    <th className="px-3 py-2 text-right font-medium text-stone-600">Actions</th>
                  )}
                </tr>
              </thead>
              <tbody className="divide-y divide-stone-200 bg-white">
                {ruleEntries.map((entry, idx) => (
                  <tr key={`${canonicalRuleKey(entry)}-${idx}`}>
                    <td className="px-3 py-2 text-stone-900 break-words">
                      {formatPolicyRulesSummary([entry])}
                    </td>
                    <td className="px-3 py-2 text-stone-600 whitespace-nowrap">
                      {entry.namespace ? `Namespace ${entry.namespace}` : 'Whole Cluster'}
                    </td>
                    {!readOnly && (
                      <td className="px-3 py-2 text-right whitespace-nowrap space-x-2">
                        <button
                          type="button"
                          onClick={() => handleEditRule(idx)}
                          className="min-h-[40px] px-2 text-xs font-medium text-primary-600 hover:underline focus:outline-none focus:ring-2 focus:ring-primary-500 rounded"
                        >
                          Edit
                        </button>
                        <button
                          type="button"
                          onClick={() => handleRemoveRule(idx)}
                          className="min-h-[40px] px-2 text-xs font-medium text-red-600 hover:underline focus:outline-none focus:ring-2 focus:ring-red-500 rounded"
                        >
                          Remove
                        </button>
                      </td>
                    )}
                  </tr>
                ))}
              </tbody>
            </table>

            {/* Mobile stacked rows */}
            <ul className="md:hidden divide-y divide-stone-200 bg-white">
              {ruleEntries.map((entry, idx) => (
                <li key={`m-${canonicalRuleKey(entry)}-${idx}`} className="p-3 space-y-1.5 text-sm">
                  <div className="text-stone-900 break-words">
                    {formatPolicyRulesSummary([entry])}
                  </div>
                  <div className="text-xs text-stone-600">
                    Scope: {entry.namespace ? `Namespace ${entry.namespace}` : 'Whole Cluster'}
                  </div>
                  {!readOnly && (
                    <div className="flex flex-wrap gap-2 pt-1">
                      <button
                        type="button"
                        onClick={() => handleEditRule(idx)}
                        className="min-h-[40px] px-3 rounded-lg border border-stone-300 text-xs font-medium text-primary-700 bg-white focus:outline-none focus:ring-2 focus:ring-primary-500"
                      >
                        Edit
                      </button>
                      <button
                        type="button"
                        onClick={() => handleRemoveRule(idx)}
                        className="min-h-[40px] px-3 rounded-lg border border-red-200 text-xs font-medium text-red-700 bg-white focus:outline-none focus:ring-2 focus:ring-red-500"
                      >
                        Remove
                      </button>
                    </div>
                  )}
                </li>
              ))}
            </ul>
          </div>
        )}

        {!readOnly && ownRuleBlocker && (
          <div
            role="note"
            className="rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-sm text-amber-800"
          >
            {ownRuleBlocker}
          </div>
        )}

        {!readOnly && canAddAnyCustomRule && (
          <div className="space-y-4 pt-1">
            <ScopeControl
              idPrefix={`${idPrefix}-rule-scope`}
              ownerNamespace={namespace}
              mode={ruleScopeMode}
              otherNamespace={ruleOtherNs}
              onModeChange={setRuleScopeMode}
              onOtherNamespaceChange={setRuleOtherNs}
              allowCluster={canEscalateClusterRole}
            />

            <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
              <ChipMultiSelect
                id={`${idPrefix}-rule-groups`}
                label="API Groups"
                options={discoveredGroups}
                selected={ruleGroups}
                onChange={setRuleGroups}
                formatOption={displayGroup}
                placeholder="Search API groups..."
              />

              <ChipMultiSelect
                id={`${idPrefix}-rule-resources`}
                label="Resources"
                options={suggestedResources}
                selected={ruleResources}
                onChange={setRuleResources}
                placeholder="Search or enter resource..."
              />
            </div>

            <fieldset className="space-y-2">
              <legend className="text-xs font-medium text-stone-700">Verbs</legend>
              <div className="flex flex-wrap gap-2">
                {availableVerbs.map((verb) => {
                  const checked = ruleVerbs.includes(verb);
                  return (
                    <label
                      key={verb}
                      className={`inline-flex items-center gap-2 min-h-[40px] px-3 py-1.5 rounded-lg border text-sm cursor-pointer select-none transition-colors ${
                        checked
                          ? 'border-primary-500 bg-primary-50 text-primary-700'
                          : 'border-stone-300 bg-white text-stone-700 hover:bg-stone-50'
                      }`}
                    >
                      <input
                        type="checkbox"
                        checked={checked}
                        onChange={() => toggleVerb(verb)}
                        className="rounded border-stone-300 text-primary-600 focus:ring-primary-500"
                      />
                      <span>{verb}</span>
                    </label>
                  );
                })}
              </div>
            </fieldset>

            <div>
              <label
                htmlFor={`${idPrefix}-rule-names`}
                className="block text-xs font-medium text-stone-700 mb-1"
              >
                Resource Names (Optional)
              </label>
              <input
                id={`${idPrefix}-rule-names`}
                type="text"
                value={ruleResourceNames}
                onChange={(e) => setRuleResourceNames(e.target.value)}
                placeholder="Leave empty for all names"
                className="w-full min-h-[40px] rounded-lg border border-stone-300 bg-white px-3 py-2 text-sm text-stone-900 placeholder:text-stone-400 focus:outline-none focus:ring-2 focus:ring-primary-500"
              />
            </div>

            {ruleScopeBlocker && <p className="text-xs text-amber-700">{ruleScopeBlocker}</p>}
            {ruleError && (
              <p role="alert" className="text-xs text-red-600">
                {ruleError}
              </p>
            )}

            <div className="flex flex-wrap items-center gap-2">
              <button
                type="button"
                disabled={
                  Boolean(ruleScopeBlocker) ||
                  rulesAtLimit ||
                  ruleResources.length === 0 ||
                  ruleVerbs.length === 0
                }
                onClick={handleSaveRule}
                className="min-h-[40px] px-4 py-2 text-sm font-medium rounded-lg bg-primary-600 text-white hover:bg-primary-700 disabled:opacity-50 disabled:cursor-not-allowed focus:outline-none focus:ring-2 focus:ring-primary-500"
              >
                {editingRuleIndex !== null ? 'Update Rule' : 'Add Rule'}
              </button>
              {editingRuleIndex !== null && (
                <button
                  type="button"
                  onClick={() => {
                    setEditingRuleIndex(null);
                    setRuleError(null);
                  }}
                  className="min-h-[40px] px-4 py-2 text-sm font-medium rounded-lg border border-stone-300 bg-white text-stone-700 hover:bg-stone-50 focus:outline-none focus:ring-2 focus:ring-stone-400"
                >
                  Cancel Edit
                </button>
              )}
              {rulesAtLimit && (
                <span className="text-xs text-amber-700">
                  Maximum of {MAX_ACCESS_ENTRIES} custom rules reached.
                </span>
              )}
            </div>
          </div>
        )}
      </section>
    </div>
  );
}

export default AccessEditor;
