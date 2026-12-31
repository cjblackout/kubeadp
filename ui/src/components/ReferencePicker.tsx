import React, { useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { api } from '../api/client';
import Select, { SelectOption } from './Select';

export type ReferenceKind =
  | 'agent'
  | 'template'
  | 'project'
  | 'team'
  | 'secret'
  | 'configmap'
  | 'pvc'
  | 'namespace'
  | 'csiDriver'
  | 'runtimeClass';

export interface ReferencePickerProps {
  kind: ReferenceKind;
  namespace?: string;
  value: string;
  onChange: (value: string) => void;
  /** Optional static options override (e.g. for secrets or pre-fetched lists). */
  options?: SelectOption[];
  placeholder?: string;
  emptyHint?: string;
  /** Include an explicit empty/none option at the top. */
  includeEmpty?: boolean;
  emptyOptionLabel?: string;
  /** Allow entering a custom value via an "Other" option. */
  allowCustom?: boolean;
  customPlaceholder?: string;
  id?: string;
  required?: boolean;
  disabled?: boolean;
  size?: 'sm' | 'md';
  className?: string;
  'aria-label'?: string;
}

const OTHER_SENTINEL = '__kubeadp_other__';

const KIND_LABELS: Record<ReferenceKind, { singular: string; plural: string }> = {
  agent: { singular: 'agent', plural: 'agents' },
  template: { singular: 'template', plural: 'templates' },
  project: { singular: 'project', plural: 'projects' },
  team: { singular: 'team', plural: 'teams' },
  secret: { singular: 'secret', plural: 'secrets' },
  configmap: { singular: 'config map', plural: 'config maps' },
  pvc: { singular: 'persistent volume claim', plural: 'persistent volume claims' },
  runtimeClass: { singular: 'runtime class', plural: 'runtime classes' },
  namespace: { singular: 'namespace', plural: 'namespaces' },
  csiDriver: { singular: 'CSI driver', plural: 'CSI drivers' },
};

async function fetchReferenceNames(kind: ReferenceKind, namespace?: string): Promise<string[]> {
  switch (kind) {
    case 'agent': {
      const res = namespace ? await api.listAgents(namespace) : await api.listAllAgents();
      return (res.agents || []).map((a) => a.name);
    }
    case 'template': {
      const res = namespace
        ? await api.listAgentTemplates(namespace)
        : await api.listAllAgentTemplates();
      return (res.templates || []).map((t) => t.name);
    }
    case 'project': {
      if (!namespace) return [];
      const res = await api.listProjects(namespace);
      return (res.projects || []).map((p) => p.name);
    }
    case 'team': {
      if (!namespace) return [];
      const res = await api.listTeams(namespace);
      return (res.teams || []).map((t) => t.group);
    }
    case 'secret': {
      if (!namespace) return [];
      const res = await api.listReferences(namespace, 'secrets');
      return res.items || [];
    }
    case 'configmap': {
      if (!namespace) return [];
      const res = await api.listReferences(namespace, 'configmaps');
      return res.items || [];
    }
    case 'pvc': {
      if (!namespace) return [];
      const res = await api.listReferences(namespace, 'persistentvolumeclaims');
      return res.items || [];
    }
    case 'namespace': {
      const res = await api.getNamespaces();
      return res.namespaces || [];
    }
    case 'csiDriver': {
      const res = await api.listReferences(namespace || 'default', 'csidrivers');
      return res.items || [];
    }
    case 'runtimeClass': {
      const res = await api.listReferences(namespace || 'default', 'runtimeclasses');
      return res.items || [];
    }
  }
}

export default function ReferencePicker({
  kind,
  namespace,
  value,
  onChange,
  options: staticOptions,
  placeholder,
  emptyHint,
  includeEmpty = false,
  emptyOptionLabel = 'None',
  allowCustom = false,
  customPlaceholder,
  id,
  required,
  disabled = false,
  size = 'md',
  className = '',
  'aria-label': ariaLabel,
}: ReferencePickerProps) {
  const needsNamespace =
    kind === 'project' ||
    kind === 'team' ||
    kind === 'secret' ||
    kind === 'configmap' ||
    kind === 'pvc';
  const queryEnabled = !staticOptions && (!needsNamespace || !!namespace);

  const { data: fetchedNames, isLoading } = useQuery({
    queryKey: ['reference-picker', kind, namespace || '__all__'],
    queryFn: () => fetchReferenceNames(kind, namespace),
    enabled: queryEnabled,
    staleTime: 30_000,
  });

  const baseOptions: SelectOption[] = useMemo(() => {
    if (staticOptions) return staticOptions;
    const names = fetchedNames || [];
    return names.map((n) => ({ value: n, label: n }));
  }, [staticOptions, fetchedNames]);

  const knownValues = useMemo(() => new Set(baseOptions.map((o) => o.value)), [baseOptions]);
  const [customMode, setCustomMode] = useState(
    () => allowCustom && !!value && !knownValues.has(value) && baseOptions.length > 0,
  );

  // Also without a list, for example without the permission to read it: the value stays visible.
  const isCustomActive = allowCustom && (customMode || (!!value && !isLoading && !knownValues.has(value)));

  const selectOptions: SelectOption[] = useMemo(() => {
    const list: SelectOption[] = [];
    if (includeEmpty) {
      list.push({ value: '', label: emptyOptionLabel });
    }
    list.push(...baseOptions);
    if (allowCustom) {
      list.push({ value: OTHER_SENTINEL, label: 'Other' });
    }
    return list;
  }, [includeEmpty, emptyOptionLabel, baseOptions, allowCustom]);

  const kindInfo = KIND_LABELS[kind];
  const effectivePlaceholder = isLoading
    ? `Loading ${kindInfo.plural}`
    : placeholder ?? `Select ${kindInfo.singular}`;

  const effectiveEmptyHint =
    emptyHint ??
    (needsNamespace && !namespace
      ? `Listed from the namespace of the agent.${allowCustom ? ' Select Other to enter a name.' : ''}`
      : `No ${kindInfo.plural} found${namespace ? ` in ${namespace}` : ''}.`);

  const handleSelectChange = (next: string) => {
    if (next === OTHER_SENTINEL) {
      setCustomMode(true);
      if (knownValues.has(value)) {
        onChange('');
      }
      return;
    }
    setCustomMode(false);
    onChange(next);
  };

  return (
    <div className={`space-y-1.5 ${className}`}>
      <Select
        id={id}
        value={isCustomActive ? OTHER_SENTINEL : value}
        onChange={handleSelectChange}
        options={selectOptions}
        placeholder={effectivePlaceholder}
        required={required && !isCustomActive}
        disabled={disabled}
        size={size}
        aria-label={ariaLabel ?? `Select ${kindInfo.singular}`}
      />
      {isCustomActive && (
        <input
          type="text"
          value={value}
          disabled={disabled}
          required={required}
          onChange={(e) => onChange(e.target.value)}
          placeholder={customPlaceholder ?? `Enter ${kindInfo.singular} name`}
          aria-label={`Custom ${kindInfo.singular}`}
          className="block w-full px-3 py-2 rounded-lg border border-stone-200 bg-white shadow-sm focus:outline-none focus:border-primary-500 focus:ring-1 focus:ring-primary-200 text-sm font-mono text-stone-700 placeholder:text-stone-400 placeholder:font-body"
        />
      )}
      {!isLoading && baseOptions.length === 0 && !isCustomActive && (
        <p className="text-xs text-stone-400">{effectiveEmptyHint}</p>
      )}
    </div>
  );
}
