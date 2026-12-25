// Copyright Contributors to the kubeadp project
import React, { useMemo, useState } from 'react';
import type { AccessAPIGroup, AccessPolicyRule } from '../api/client';

/** The scope of a namespaced rule: this namespace, another namespace, or the whole cluster. */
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

function splitList(raw: string): string[] {
  return raw
    .split(',')
    .map((s) => s.trim())
    .filter((s) => s.length > 0);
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

export function ChipMultiSelect({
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
      <label htmlFor={id} className="block text-xs font-medium text-stone-700">{label}</label>
      {selected.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {selected.map((val) => (
            <span key={val === '' ? '__core__' : val} className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full text-xs font-medium bg-primary-50 text-primary-700 border border-primary-200">
              <span>{formatOption(val)}</span>
              <button type="button" onClick={() => removeValue(val)} aria-label={`Remove ${formatOption(val)}`} className="min-w-[20px] min-h-[20px] inline-flex items-center justify-center rounded-full hover:bg-primary-100 focus:outline-none focus:ring-2 focus:ring-primary-500">×</button>
            </span>
          ))}
        </div>
      )}
      <div className="relative">
        <input id={id} type="text" value={search} onFocus={() => setOpen(true)} onBlur={() => setTimeout(() => setOpen(false), 150)} onChange={(e) => { setSearch(e.target.value); setOpen(true); }} onKeyDown={handleKeyDown} placeholder={placeholder} className="w-full min-h-[40px] rounded-lg border border-stone-300 bg-white px-3 py-2 text-sm text-stone-900 placeholder:text-stone-400 focus:outline-none focus:ring-2 focus:ring-primary-500" />
        {open && (filtered.length > 0 || (allowCustom && search.trim() !== '')) && (
          <div role="listbox" aria-label={`${label} options`} className="absolute z-20 mt-1 w-full max-h-48 overflow-y-auto rounded-lg border border-stone-200 bg-white shadow-lg py-1">
            {filtered.slice(0, 50).map((opt) => (
              <button key={opt === '' ? '__core__' : opt} type="button" onMouseDown={(e) => { e.preventDefault(); addValue(opt); }} className="w-full min-h-[40px] text-left px-3 py-2 text-sm text-stone-800 hover:bg-stone-100 focus:bg-stone-100 focus:outline-none">{formatOption(opt)}</button>
            ))}
            {allowCustom && search.trim() !== '' && !options.includes(search.trim()) && !selected.includes(search.trim() === 'core' ? '' : search.trim()) && (
              <button type="button" onMouseDown={(e) => { e.preventDefault(); addValue(search.trim()); }} className="w-full min-h-[40px] text-left px-3 py-2 text-sm text-primary-700 hover:bg-primary-50 border-t border-stone-100 focus:outline-none">Use custom value &ldquo;{search.trim()}&rdquo;</button>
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

export function ScopeControl({
  idPrefix,
  ownerNamespace,
  mode,
  otherNamespace,
  onModeChange,
  onOtherNamespaceChange,
  allowCluster,
  disabled = false,
}: ScopeControlProps) {
  const btn = (m: ScopeMode, label: string, active: string) => (
    <button type="button" role="radio" aria-checked={mode === m} disabled={disabled} onClick={() => onModeChange(m)} className={`min-h-[40px] px-3 py-2 rounded-lg border text-sm font-medium transition-colors disabled:opacity-50 ${mode === m ? active : 'border-stone-300 bg-white text-stone-700 hover:bg-stone-50'}`}>{label}</button>
  );
  return (
    <div className="space-y-2">
      <span className="block text-xs font-medium text-stone-700">Scope</span>
      <div className="flex flex-wrap gap-2" role="radiogroup" aria-label="Scope">
        {btn('this', 'This Namespace', 'border-primary-500 bg-primary-50 text-primary-700')}
        {btn('other', 'Other Namespace', 'border-primary-500 bg-primary-50 text-primary-700')}
        {allowCluster && btn('cluster', 'Whole Cluster', 'border-amber-500 bg-amber-50 text-amber-800')}
      </div>
      {mode === 'this' && <p className="text-xs text-stone-500">Applies in namespace {ownerNamespace}.</p>}
      {mode === 'other' && (
        <div>
          <label htmlFor={`${idPrefix}-other-ns`} className="sr-only">Target Namespace</label>
          <input id={`${idPrefix}-other-ns`} type="text" disabled={disabled} value={otherNamespace} onChange={(e) => onOtherNamespaceChange(e.target.value)} placeholder="Enter namespace name" className="w-full min-h-[40px] rounded-lg border border-stone-300 bg-white px-3 py-2 text-sm text-stone-900 placeholder:text-stone-400 focus:outline-none focus:ring-2 focus:ring-primary-500" />
        </div>
      )}
      {mode === 'cluster' && <p className="text-xs text-amber-700">Applies across every namespace in the cluster.</p>}
    </div>
  );
}

export interface RulesEditorProps {
  idPrefix: string;
  title: string;
  rules: RuleEntry[];
  onChange: (next: RuleEntry[]) => void;
  discoveryGroups: AccessAPIGroup[];
  readOnly?: boolean;
  maxEntries?: number;
  /** When true each rule carries a namespace and a scope control is shown. */
  scoped?: boolean;
  ownerNamespace?: string;
  allowCluster?: boolean;
  canEscalateRole?: boolean;
  canEscalateClusterRole?: boolean;
  /** A note explaining why rules cannot be added; when set the form is hidden. */
  note?: string | null;
  /** Whether the add/edit form is available at all. */
  canEdit?: boolean;
}

export function RulesEditor({
  idPrefix,
  title,
  rules,
  onChange,
  discoveryGroups,
  readOnly = false,
  maxEntries,
  scoped = false,
  ownerNamespace = '',
  allowCluster = false,
  canEscalateRole = true,
  canEscalateClusterRole = true,
  note = null,
  canEdit = true,
}: RulesEditorProps) {
  const [scopeMode, setScopeMode] = useState<ScopeMode>('this');
  const [otherNs, setOtherNs] = useState('');
  const [groups, setGroups] = useState<string[]>(['']);
  const [resources, setResources] = useState<string[]>([]);
  const [resourceNames, setResourceNames] = useState('');
  const [verbs, setVerbs] = useState<string[]>(['get', 'list']);
  const [editingIndex, setEditingIndex] = useState<number | null>(null);
  const [error, setError] = useState<string | null>(null);

  const scopeBlocker = useMemo(() => {
    if (!scoped) return null;
    if (scopeMode === 'cluster' && !canEscalateClusterRole) {
      return 'You cannot create cluster-wide rules. Choose This Namespace or Other Namespace.';
    }
    if (scopeMode !== 'cluster' && !canEscalateRole) {
      return 'You cannot create namespaced rules in this namespace.';
    }
    return null;
  }, [scoped, canEscalateRole, canEscalateClusterRole, scopeMode]);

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
    const activeGroups = groups.length > 0 ? new Set(groups) : null;
    for (const g of discoveryGroups) {
      if (activeGroups && !activeGroups.has(g.name)) continue;
      for (const r of g.resources) {
        names.add(r.name);
      }
    }
    return Array.from(names).sort();
  }, [discoveryGroups, groups]);

  const availableVerbs = useMemo(() => {
    const verbsSet = new Set<string>();
    const activeResources = new Set(resources);
    for (const g of discoveryGroups) {
      for (const r of g.resources) {
        if (activeResources.size > 0 && !activeResources.has(r.name)) continue;
        for (const v of r.verbs) verbsSet.add(v);
      }
    }
    if (verbsSet.size === 0) {
      return DEFAULT_VERBS;
    }
    return Array.from(verbsSet).sort();
  }, [discoveryGroups, resources]);

  const resolveNamespace = (mode: ScopeMode, other: string): string | undefined => {
    if (!scoped) return undefined;
    if (mode === 'cluster') return undefined;
    if (mode === 'other') return other.trim() || undefined;
    return ownerNamespace;
  };

  const toggleVerb = (verb: string) => {
    setVerbs((prev) => (prev.includes(verb) ? prev.filter((v) => v !== verb) : [...prev, verb]));
  };

  const handleSave = () => {
    if (!canEdit || note || scopeBlocker) return;
    setError(null);
    if (scoped && scopeMode === 'other' && !otherNs.trim()) {
      setError('Enter a namespace for the selected scope.');
      return;
    }
    if (resources.length === 0 || verbs.length === 0) return;

    const ns = resolveNamespace(scopeMode, otherNs);
    const apiGroups = groups.length === 0 ? [''] : [...groups];
    const names = splitList(resourceNames);

    const base: RuleEntry = editingIndex !== null ? { ...rules[editingIndex] } : {};
    const entry: RuleEntry = {
      ...base,
      apiGroups,
      resources: [...resources],
      verbs: [...verbs],
    };
    if (scoped && ns) entry.namespace = ns;
    else delete entry.namespace;
    if (names.length > 0) entry.resourceNames = names;
    else delete entry.resourceNames;

    const dupKey = canonicalRuleKey(entry);
    const duplicate = rules.some(
      (existing, i) => i !== editingIndex && canonicalRuleKey(existing) === dupKey,
    );
    if (duplicate) {
      setError('An identical custom rule is already in the list.');
      return;
    }

    const next = [...rules];
    if (editingIndex !== null) {
      next[editingIndex] = entry;
    } else {
      if (maxEntries !== undefined && next.length >= maxEntries) return;
      next.push(entry);
    }
    onChange(next);
    setScopeMode('this');
    setOtherNs('');
    setGroups(['']);
    setResources([]);
    setResourceNames('');
    setVerbs(['get', 'list']);
    setEditingIndex(null);
  };

  const handleEdit = (index: number) => {
    const entry = rules[index];
    if (scoped) {
      if (!entry.namespace) {
        setScopeMode('cluster');
        setOtherNs('');
      } else if (entry.namespace === ownerNamespace) {
        setScopeMode('this');
        setOtherNs('');
      } else {
        setScopeMode('other');
        setOtherNs(entry.namespace);
      }
    }
    setGroups(entry.apiGroups && entry.apiGroups.length > 0 ? [...entry.apiGroups] : ['']);
    setResources([...(entry.resources ?? [])]);
    setResourceNames((entry.resourceNames ?? []).join(', '));
    setVerbs([...(entry.verbs ?? [])]);
    setError(null);
    setEditingIndex(index);
  };

  const handleRemove = (index: number) => {
    const next = rules.filter((_, i) => i !== index);
    onChange(next);
    if (editingIndex === index) {
      setEditingIndex(null);
      setError(null);
    }
  };

  const atLimit = maxEntries !== undefined && rules.length >= maxEntries && editingIndex === null;
  const showForm = !readOnly && canEdit && !note;

  return (
    <section aria-labelledby={`${idPrefix}-heading`} className="space-y-3">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h4 id={`${idPrefix}-heading`} className="text-sm font-semibold text-stone-900">
          {title}
        </h4>
        {maxEntries !== undefined && (
          <span className="text-xs text-stone-500">
            {rules.length} of {maxEntries} used
          </span>
        )}
      </div>

      {rules.length === 0 ? (
        <p className="text-sm text-stone-500">No rules added.</p>
      ) : (
        <div className="border border-stone-200 rounded-lg overflow-hidden">
          <table className="hidden md:table min-w-full divide-y divide-stone-200 text-sm">
            <thead className="bg-stone-50">
              <tr>
                <th className="px-3 py-2 text-left font-medium text-stone-600">Allows</th>
                {scoped && <th className="px-3 py-2 text-left font-medium text-stone-600">Scope</th>}
                {!readOnly && <th className="px-3 py-2 text-right font-medium text-stone-600">Actions</th>}
              </tr>
            </thead>
            <tbody className="divide-y divide-stone-200 bg-white">
              {rules.map((entry, idx) => {
                const editable = !readOnly && !isNonResourceRule(entry);
                return (
                  <tr key={`${canonicalRuleKey(entry)}-${idx}`}>
                    <td className="px-3 py-2 text-stone-900 break-words">{formatRuleRow(entry)}</td>
                    {scoped && <td className="px-3 py-2 text-stone-600 whitespace-nowrap">{entry.namespace ? `Namespace ${entry.namespace}` : 'Whole Cluster'}</td>}
                    {!readOnly && (
                      <td className="px-3 py-2 text-right whitespace-nowrap space-x-2">
                        {editable ? (
                          <>
                            <button type="button" onClick={() => handleEdit(idx)} className="min-h-[40px] px-2 text-xs font-medium text-primary-600 hover:underline focus:outline-none focus:ring-2 focus:ring-primary-500 rounded">Edit</button>
                            <button type="button" onClick={() => handleRemove(idx)} className="min-h-[40px] px-2 text-xs font-medium text-red-600 hover:underline focus:outline-none focus:ring-2 focus:ring-red-500 rounded">Remove</button>
                          </>
                        ) : (
                          <span className="text-xs text-stone-400">Read-only</span>
                        )}
                      </td>
                    )}
                  </tr>
                );
              })}
            </tbody>
          </table>
          <ul className="md:hidden divide-y divide-stone-200 bg-white">
            {rules.map((entry, idx) => {
              const editable = !readOnly && !isNonResourceRule(entry);
              return (
                <li key={`m-${canonicalRuleKey(entry)}-${idx}`} className="p-3 space-y-1.5 text-sm">
                  <div className="text-stone-900 break-words">{formatRuleRow(entry)}</div>
                  {scoped && <div className="text-xs text-stone-600">Scope: {entry.namespace ? `Namespace ${entry.namespace}` : 'Whole Cluster'}</div>}
                  {!readOnly && (
                    <div className="flex flex-wrap gap-2 pt-1">
                      {editable ? (
                        <>
                          <button type="button" onClick={() => handleEdit(idx)} className="min-h-[40px] px-3 rounded-lg border border-stone-300 text-xs font-medium text-primary-700 bg-white focus:outline-none focus:ring-2 focus:ring-primary-500">Edit</button>
                          <button type="button" onClick={() => handleRemove(idx)} className="min-h-[40px] px-3 rounded-lg border border-red-200 text-xs font-medium text-red-700 bg-white focus:outline-none focus:ring-2 focus:ring-red-500">Remove</button>
                        </>
                      ) : (
                        <span className="text-xs text-stone-400">Read-only</span>
                      )}
                    </div>
                  )}
                </li>
              );
            })}
          </ul>
        </div>
      )}

      {!readOnly && note && (
        <div
          role="note"
          className="rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-sm text-amber-800"
        >
          {note}
        </div>
      )}

      {showForm && (
        <div className="space-y-4 pt-1">
          {scoped && (
            <ScopeControl idPrefix={`${idPrefix}-scope`} ownerNamespace={ownerNamespace} mode={scopeMode} otherNamespace={otherNs} onModeChange={setScopeMode} onOtherNamespaceChange={setOtherNs} allowCluster={allowCluster} />
          )}
          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            <ChipMultiSelect id={`${idPrefix}-groups`} label="API Groups" options={discoveredGroups} selected={groups} onChange={setGroups} formatOption={displayGroup} placeholder="Search API groups..." />
            <ChipMultiSelect id={`${idPrefix}-resources`} label="Resources" options={suggestedResources} selected={resources} onChange={setResources} placeholder="Search or enter resource..." />
          </div>
          <fieldset className="space-y-2">
            <legend className="text-xs font-medium text-stone-700">Verbs</legend>
            <div className="flex flex-wrap gap-2">
              {availableVerbs.map((verb) => (
                <label key={verb} className={`inline-flex items-center gap-2 min-h-[40px] px-3 py-1.5 rounded-lg border text-sm cursor-pointer select-none transition-colors ${verbs.includes(verb) ? 'border-primary-500 bg-primary-50 text-primary-700' : 'border-stone-300 bg-white text-stone-700 hover:bg-stone-50'}`}>
                  <input type="checkbox" checked={verbs.includes(verb)} onChange={() => toggleVerb(verb)} className="rounded border-stone-300 text-primary-600 focus:ring-primary-500" />
                  <span>{verb}</span>
                </label>
              ))}
            </div>
          </fieldset>
          <div>
            <label htmlFor={`${idPrefix}-names`} className="block text-xs font-medium text-stone-700 mb-1">Resource Names (Optional)</label>
            <input id={`${idPrefix}-names`} type="text" value={resourceNames} onChange={(e) => setResourceNames(e.target.value)} placeholder="Leave empty for all names" className="w-full min-h-[40px] rounded-lg border border-stone-300 bg-white px-3 py-2 text-sm text-stone-900 placeholder:text-stone-400 focus:outline-none focus:ring-2 focus:ring-primary-500" />
          </div>
          {scopeBlocker && <p className="text-xs text-amber-700">{scopeBlocker}</p>}
          {error && <p role="alert" className="text-xs text-red-600">{error}</p>}
          <div className="flex flex-wrap items-center gap-2">
            <button type="button" disabled={Boolean(scopeBlocker) || atLimit || resources.length === 0 || verbs.length === 0} onClick={handleSave} className="min-h-[40px] px-4 py-2 text-sm font-medium rounded-lg bg-primary-600 text-white hover:bg-primary-700 disabled:opacity-50 disabled:cursor-not-allowed focus:outline-none focus:ring-2 focus:ring-primary-500">{editingIndex !== null ? 'Update Rule' : 'Add Rule'}</button>
            {editingIndex !== null && (
              <button type="button" onClick={() => { setEditingIndex(null); setError(null); }} className="min-h-[40px] px-4 py-2 text-sm font-medium rounded-lg border border-stone-300 bg-white text-stone-700 hover:bg-stone-50 focus:outline-none focus:ring-2 focus:ring-stone-400">Cancel Edit</button>
            )}
            {atLimit && <span className="text-xs text-amber-700">Maximum of {maxEntries} rules reached.</span>}
          </div>
        </div>
      )}
    </section>
  );
}

export default RulesEditor;
