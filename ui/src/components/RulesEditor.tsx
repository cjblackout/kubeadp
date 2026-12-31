// Copyright Contributors to the kubeadp project
import React, { useMemo, useState } from 'react';
import type { AccessAPIGroup, AccessPolicyRule } from '../api/client';
import { hintClass, inputClass, labelClass } from '../lib/formStyles';
import { menuClass, menuItemClass } from '../lib/menuStyles';
import Checkbox from './Checkbox';
import FormField from './FormField';
import ItemEditorTable from './ItemEditorTable';
import ListEditor from './ListEditor';
import ReferencePicker from './ReferencePicker';
import Select from './Select';

/** The scope of a namespaced rule: this namespace, another namespace, or the whole cluster. */
type ScopeMode = 'this' | 'other' | 'cluster';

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

function displayGroup(g: string): string {
  return g === '' ? 'core' : g;
}

/** A rule as shown/edited here: the access-binding fields plus the optional
 *  nonResourceURLs a native Role/ClusterRole rule may carry. Both `AccessRule[]`
 *  and `RolePolicyRule[]` are structurally assignable to `RuleEntry[]`. */
export interface RuleEntry {
  namespace?: string;
  apiGroups?: string[];
  resources?: string[];
  resourceNames?: string[];
  verbs?: string[];
  nonResourceURLs?: string[];
}

/** True for rules that grant access to non-resource URLs (a native-role-only
 *  kind of rule). They are shown read-only and always keep their place. */
export function isNonResourceRule(rule: RuleEntry): boolean {
  return (rule.nonResourceURLs?.length ?? 0) > 0;
}

/** One-line, user-facing summary of a rule. Non-resource rules name their URLs;
 *  resource rules use the shared policy summary. */
function formatRuleRow(rule: RuleEntry): string {
  if (isNonResourceRule(rule)) {
    const verbs = (rule.verbs ?? []).join(', ');
    const urls = (rule.nonResourceURLs ?? []).join(', ');
    return `${verbs ? `${verbs} ` : ''}on ${urls}`;
  }
  return formatPolicyRulesSummary([rule]);
}

export function canonicalRuleKey(rule: RuleEntry): string {
  const norm = (arr?: string[]) => [...(arr ?? [])].sort().join(',');
  return [
    rule.namespace ?? '',
    norm(rule.apiGroups),
    norm(rule.resources),
    norm(rule.resourceNames),
    norm(rule.verbs),
  ].join('|');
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
  placeholder = 'Search or type a value',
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
    } else if (e.key === 'Escape' && open) {
      // Closes the list only, not the editor around it.
      e.preventDefault();
      setOpen(false);
    }
  };

  return (
    <div className="space-y-1.5">
      <label htmlFor={id} className={labelClass}>{label}</label>
      {selected.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {selected.map((val) => (
            <span key={val === '' ? '__core__' : val} className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md text-xs font-medium bg-primary-50 text-primary-700 border border-primary-200">
              <span>{formatOption(val)}</span>
              <button type="button" onClick={() => removeValue(val)} aria-label={`Remove ${formatOption(val)}`} className="min-w-[20px] min-h-[20px] inline-flex items-center justify-center rounded-full hover:bg-primary-100 focus:outline-none focus:ring-2 focus:ring-primary-500">×</button>
            </span>
          ))}
        </div>
      )}
      <div className="relative">
        <input id={id} type="text" value={search} onFocus={() => setOpen(true)} onBlur={() => setTimeout(() => setOpen(false), 150)} onChange={(e) => { setSearch(e.target.value); setOpen(true); }} onKeyDown={handleKeyDown} placeholder={placeholder} className={inputClass} />
        {open && (filtered.length > 0 || (allowCustom && search.trim() !== '')) && (
          <div role="listbox" aria-label={`${label} options`} className={`absolute z-20 mt-1 w-full ${menuClass}`}><div className="max-h-48 overflow-y-auto py-1 text-sm">
            {filtered.slice(0, 50).map((opt) => (
              <button key={opt === '' ? '__core__' : opt} type="button" onMouseDown={(e) => { e.preventDefault(); addValue(opt); }} className={menuItemClass()}>{formatOption(opt)}</button>
            ))}
            {allowCustom && search.trim() !== '' && !options.includes(search.trim()) && !selected.includes(search.trim() === 'core' ? '' : search.trim()) && (
              <button type="button" onMouseDown={(e) => { e.preventDefault(); addValue(search.trim()); }} className={`border-t border-stone-100 ${menuItemClass()}`}>Use custom value &ldquo;{search.trim()}&rdquo;</button>
            )}
            </div>
          </div>
        )}
      </div>
    </div>
  );
}

const DNS_NAME = /^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/;

/** Where a grant applies, as the table shows it. */
export const scopeText = (namespace: string | undefined): string => (namespace ? `Namespace ${namespace}` : 'Cluster-Wide');

/** Undefined stands for the whole cluster, an empty text for a name that is still missing. */
export const scopeError = (namespace: string | undefined): string | null =>
  namespace === undefined
    ? null
    : !namespace
      ? 'Namespace is required.'
      : DNS_NAME.test(namespace)
        ? null
        : 'Namespace: lowercase letters, digits and hyphens only.';

interface ScopeFieldProps {
  id: string;
  ownerNamespace: string;
  value: string | undefined;
  onChange: (namespace: string | undefined) => void;
  allowCluster: boolean;
}

/** The namespace of the owner first, so that nothing becomes cluster-wide by accident. */
export function ScopeField({ id, ownerNamespace, value, onChange, allowCluster }: ScopeFieldProps) {
  const [mode, setMode] = useState<ScopeMode>(value === undefined ? 'cluster' : value === ownerNamespace ? 'this' : 'other');
  const choose = (next: ScopeMode) => {
    setMode(next);
    onChange(next === 'cluster' ? undefined : next === 'this' ? ownerNamespace : '');
  };
  return (
    <>
      <FormField id={id} label="Scope" hint={mode === 'cluster' ? 'All current and future namespaces.' : undefined}>
        <Select
          id={id}
          value={mode}
          onChange={(v) => choose(v as ScopeMode)}
          options={[
            { value: 'this', label: `Namespace ${ownerNamespace}` },
            { value: 'other', label: 'Different Namespace' },
            ...(allowCluster || mode === 'cluster' ? [{ value: 'cluster', label: 'Cluster-Wide' }] : []),
          ]}
        />
      </FormField>
      {mode === 'other' && (
        <FormField id={`${id}-namespace`} label="Namespace" required>
          <ReferencePicker
            id={`${id}-namespace`}
            kind="namespace"
            value={value ?? ''}
            onChange={(namespace) => onChange(namespace.trim())}
            allowCustom
            required
          />
        </FormField>
      )}
    </>
  );
}

interface RuleFieldsProps {
  idPrefix: string;
  rule: RuleEntry;
  onChange: (rule: RuleEntry) => void;
  discoveryGroups: AccessAPIGroup[];
  scope?: { ownerNamespace: string; allowCluster: boolean };
}

function RuleFields({ idPrefix, rule, onChange, discoveryGroups, scope }: RuleFieldsProps) {
  const groups = rule.apiGroups ?? [''];
  const resources = rule.resources ?? [];
  const verbs = rule.verbs ?? [];
  const known = [...new Set(discoveryGroups.flatMap((g) => g.resources.map((r) => r.name)))].sort();
  const possible = [
    ...new Set(
      discoveryGroups.flatMap((g) =>
        g.resources.filter((r) => resources.length === 0 || resources.includes(r.name)).flatMap((r) => r.verbs),
      ),
    ),
  ].sort();
  const offered = [...new Set([...(possible.length > 0 ? possible : DEFAULT_VERBS), ...verbs])];

  // The API groups follow from the resources, so nobody has to know that deployments are in "apps".
  const groupsOf = (list: string[]) => {
    const found = list.flatMap((name) => {
      const holding = discoveryGroups.filter((g) => g.resources.some((r) => r.name === name)).map((g) => g.name);
      return holding.includes('') ? [''] : holding.slice(0, 1);
    });
    return found.length > 0 ? [...new Set(found)] : [''];
  };
  const chooseResources = (next: string[]) => {
    const follows = [...groups].sort().join() === [...groupsOf(resources)].sort().join();
    onChange({ ...rule, resources: next, ...(follows ? { apiGroups: groupsOf(next) } : {}) });
  };

  return (
    <div className="space-y-4">
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
        <ChipMultiSelect
          id={`${idPrefix}-resources`}
          label="Resources"
          options={known}
          selected={resources}
          onChange={chooseResources}
          placeholder="pods, configmaps"
        />
        <FormField id={`${idPrefix}-names`} label="Resource Names" hint="Default: all names.">
          <ListEditor
            id={`${idPrefix}-names`}
            values={rule.resourceNames ?? []}
            onChange={(resourceNames) => onChange({ ...rule, resourceNames })}
            placeholder="app-config"
            addLabel="Add Name"
            mono
          />
        </FormField>
      </div>
      <fieldset className="space-y-2">
        <legend className={labelClass}>Allowed Actions</legend>
        <div className="flex flex-wrap gap-x-5 gap-y-2">
          {offered.map((verb) => (
            <Checkbox
              key={verb}
              checked={verbs.includes(verb)}
              onChange={(on) => onChange({ ...rule, verbs: on ? [...verbs, verb] : verbs.filter((v) => v !== verb) })}
              label={verb}
            />
          ))}
        </div>
      </fieldset>
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
        {scope && (
          <ScopeField
            id={`${idPrefix}-scope`}
            ownerNamespace={scope.ownerNamespace}
            value={rule.namespace}
            onChange={(namespace) => onChange({ ...rule, namespace })}
            allowCluster={scope.allowCluster}
          />
        )}
        <div>
          <ChipMultiSelect
            id={`${idPrefix}-groups`}
            label="API Groups"
            options={[...new Set(['', ...discoveryGroups.map((g) => g.name)])].sort()}
            selected={groups}
            onChange={(apiGroups) => onChange({ ...rule, apiGroups })}
            formatOption={displayGroup}
            placeholder="Search API groups"
          />
          <p className={hintClass}>Derived from the selected resources.</p>
        </div>
      </div>
    </div>
  );
}

export interface RulesEditorProps {
  idPrefix: string;
  rules: RuleEntry[];
  onChange: (next: RuleEntry[]) => void;
  discoveryGroups: AccessAPIGroup[];
  readOnly?: boolean;
  max?: number;
  /** With a scope every rule says where it applies. */
  scope?: { ownerNamespace: string; allowCluster: boolean; allowNamespaces: boolean };
}

/** The rules of a role, or the own rules of a job or session. */
export function RulesEditor({ idPrefix, rules, onChange, discoveryGroups, readOnly = false, max, scope }: RulesEditorProps) {
  const store = (rule: RuleEntry): RuleEntry => {
    const { namespace, resourceNames, ...rest } = rule;
    return {
      ...(namespace ? { namespace } : {}),
      ...rest,
      ...(resourceNames && resourceNames.length > 0 ? { resourceNames } : {}),
    };
  };
  return (
    <ItemEditorTable<RuleEntry>
      items={rules}
      columns={[
        { key: 'allows', header: 'Permissions', render: formatRuleRow, className: 'break-words' },
        ...(scope ? [{ key: 'scope', header: 'Scope', render: (rule: RuleEntry) => scopeText(rule.namespace) }] : []),
      ]}
      emptyText={readOnly ? 'No rules.' : undefined}
      addLabel="Add Rule"
      itemLabel="rule"
      max={max}
      readOnly={readOnly}
      isFixed={isNonResourceRule}
      createDraft={() => ({
        ...(scope ? { namespace: scope.ownerNamespace } : {}),
        apiGroups: [''],
        resources: [],
        verbs: ['get', 'list'],
      })}
      validateDraft={(draft, index, all) => {
        const problems: string[] = [];
        if (!draft.resources?.length) problems.push('Select at least one resource.');
        if (!draft.verbs?.length) problems.push('Select at least one action.');
        if (scope) {
          const where = scopeError(draft.namespace);
          if (where) problems.push(where);
          if (draft.namespace === undefined && !scope.allowCluster) problems.push('You are not permitted to create cluster-wide rules.');
          if (draft.namespace !== undefined && !scope.allowNamespaces) problems.push('You are not permitted to create namespaced rules.');
        }
        if (all.some((rule, i) => i !== index && canonicalRuleKey(rule) === canonicalRuleKey(draft))) {
          problems.push('This rule already exists.');
        }
        return problems;
      }}
      onChange={(next) => onChange(next.map((rule) => (rules.includes(rule) ? rule : store(rule))))}
      renderEditor={(draft, setDraft) => (
        <RuleFields idPrefix={idPrefix} rule={draft} onChange={setDraft} discoveryGroups={discoveryGroups} scope={scope} />
      )}
    />
  );
}

export default RulesEditor;
