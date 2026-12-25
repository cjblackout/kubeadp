// Copyright Contributors to the kubeadp project
// The rule form (create and edit) as a wide dialog on top of FormShell.

import React, { useEffect, useMemo, useState } from 'react';
import type { A2APolicyAction, A2APolicyEffect, A2APolicyRule } from '../../api/client';
import ReferencePicker from '../ReferencePicker';
import Select from '../Select';
import FormShell, { type FormSectionConfig } from '../FormShell';
import { labelClass, inputClass } from '../ProjectSpecForm';
import {
  ActionChips,
  ConditionCell,
  EffectBadge,
  SelectorChips,
} from './chips';
import {
  ACTION_IDS,
  ACTIONS,
  CEL_VARIABLES,
  KIND_VALUES,
  attributesToSelector,
  isAllActions,
  policyYaml,
  type SelAttribute,
  type SelAttrKind,
} from './model';

export const DURATION = /^([0-9]+(ms|s|m|h))+$/;
export const DNS_NAME = /^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/;

export type Action = A2APolicyAction;
const ACTION_ID_SET = new Set<string>(ACTION_IDS);
const toActions = (ids: string[]): Action[] => ids.filter((id) => ACTION_ID_SET.has(id)) as Action[];

type Attr = SelAttribute;

/** One attribute row: [Attribute][value picker][remove]. */
function AttributeRow({
  index,
  side,
  value,
  onKind,
  onValue,
  onRemove,
}: {
  index: number;
  side: 'Source' | 'Destination';
  value: Attr;
  onKind: (index: number, kind: SelAttrKind) => void;
  onValue: (index: number, value: string) => void;
  onRemove: (index: number) => void;
}) {
  const setKind = (kind: SelAttrKind) => {
    // The parent applies kind and the value reset in one update: two
    // separate onChange calls would each map the same stale attrs and
    // the second one would discard the kind change.
    if (value.kind !== kind) onKind(index, kind);
  };
  return (
    <div className="flex flex-wrap items-center gap-2">
      <Select
        size="sm"
        aria-label={`${side}: attribute ${index + 1} type`}
        options={[
          { value: 'team', label: 'Team' },
          { value: 'agent', label: 'Agent' },
          { value: 'role', label: 'Role' },
          { value: 'kind', label: 'Type' },
          { value: 'label', label: 'Label' },
          { value: 'identity', label: 'Identity' },
        ]}
        value={value.kind}
        onChange={(v) => setKind(v as SelAttrKind)}
        className="w-32 shrink-0"
      />
      {value.kind === 'team' && (
        <ReferencePicker
          kind="team"
          allowCustom
          value={value.value}
          onChange={(v) => onValue(index, v)}
          aria-label={`${side}: team ${index + 1}`}
          className="flex-1 min-w-[140px]"
        />
      )}
      {value.kind === 'agent' && (
        <ReferencePicker
          kind="agent"
          allowCustom
          value={value.value}
          onChange={(v) => onValue(index, v)}
          aria-label={`${side}: agent ${index + 1}`}
          className="flex-1 min-w-[140px]"
        />
      )}
      {value.kind === 'role' && (
        <Select
          size="sm"
          aria-label={`${side}: role ${index + 1}`}
          options={[
            { value: 'jobs', label: 'Jobs' },
            { value: 'sessions', label: 'Sessions' },
          ]}
          value={value.value === 'worker' ? 'jobs' : value.value === 'orchestrator' ? 'sessions' : value.value}
          onChange={(v) => onValue(index, v)}
          placeholder="Choose a role"
          className="flex-1 min-w-[140px]"
        />
      )}
      {value.kind === 'kind' && (
        <Select
          size="sm"
          aria-label={`${side}: type ${index + 1}`}
          options={KIND_VALUES.map((k) => ({ value: k, label: k }))}
          value={value.value}
          onChange={(v) => onValue(index, v)}
          placeholder="Choose a type"
          className="flex-1 min-w-[140px]"
        />
      )}
      {value.kind === 'label' && (
        <input
          className={`${inputClass} flex-1 min-w-[140px] font-mono`}
          placeholder="key=value"
          value={value.value}
          onChange={(e) => onValue(index, e.target.value)}
          aria-label={`${side}: label ${index + 1}`}
        />
      )}
      {value.kind === 'identity' && (
        <input
          className={`${inputClass} flex-1 min-w-[140px] font-mono`}
          placeholder="spiffe://cluster/ns/agent/name"
          value={value.value}
          onChange={(e) => onValue(index, e.target.value)}
          aria-label={`${side}: identity ${index + 1}`}
        />
      )}
      <button
        type="button"
        onClick={() => onRemove(index)}
        className="text-xs font-medium text-stone-500 hover:text-red-600 shrink-0"
        aria-label={`${side}: remove attribute ${index + 1}`}
      >
        Remove
      </button>
    </div>
  );
}

function SelectorBuilder({
  side,
  attrs,
  onChange,
}: {
  side: 'Source' | 'Destination';
  attrs: Attr[];
  onChange: (attrs: Attr[]) => void;
}) {
  const setKind = (i: number, kind: SelAttrKind) =>
    onChange(attrs.map((a, j) => (j === i ? { kind, value: a.kind === kind ? a.value : '' } : a)));
  const setValue = (i: number, value: string) => onChange(attrs.map((a, j) => (j === i ? { ...a, value } : a)));
  const remove = (i: number) => onChange(attrs.filter((_, j) => j !== i));
  const add = () => onChange([...attrs, { kind: 'team', value: '' }]);

  return (
    <div className="space-y-2">
      {attrs.length === 0 ? (
        <p className="text-sm text-stone-500">
          Any <span className="text-stone-400">— no attribute selected.</span>
        </p>
      ) : (
        <div className="space-y-2">
          {attrs.map((a, i) => (
            <AttributeRow key={i} index={i} side={side} value={a} onKind={setKind} onValue={setValue} onRemove={remove} />
          ))}
        </div>
      )}
      <button
        type="button"
        onClick={add}
        className="text-sm font-medium text-primary-600 hover:underline"
      >
        Add Attribute
      </button>
    </div>
  );
}

export interface RuleFormInitial {
  name: string;
  effect: A2APolicyEffect;
  from: Attr[];
  to: Attr[];
  actions: Action[];
  when: string;
  ttl: string;
}

export default function RuleForm({
  mode,
  namespace,
  namespaces,
  initial,
  onClose,
  onSave,
}: {
  mode: 'create' | 'edit';
  namespace: string;
  namespaces: string[];
  initial: RuleFormInitial;
  onClose: () => void;
  /** Stores the rule and rejects with the server reason when it cannot. */
  onSave: (rule: A2APolicyRule, targetNamespace: string) => Promise<void>;
}) {
  const [name, setName] = useState(initial.name);
  const [target, setTarget] = useState(namespace);
  const [effect, setEffect] = useState<A2APolicyEffect>(initial.effect);
  const [from, setFrom] = useState<Attr[]>(initial.from);
  const [to, setTo] = useState<Attr[]>(initial.to);
  const [actions, setActions] = useState<string[]>(initial.actions);
  const [when, setWhen] = useState(initial.when);
  const [ttl, setTtl] = useState(initial.ttl);
  const [attempted, setAttempted] = useState(false);
  const [saving, setSaving] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, [onClose]);

  const nameValid = DNS_NAME.test(name);
  const showNameError = !nameValid && (attempted || name !== '');
  const ttlValid = !ttl || DURATION.test(ttl);
  const allChecked = isAllActions(actions);
  const checkedCount = allChecked ? ACTIONS.length : actions.length;
  const bothAny = attributesToSelector(from) === undefined && attributesToSelector(to) === undefined;

  const rule: A2APolicyRule = useMemo(
    () => ({
      name,
      effect,
      from: attributesToSelector(from),
      to: attributesToSelector(to),
      actions: allChecked ? [] : toActions(actions),
      when: when || undefined,
      ttl: ttl || undefined,
    }),
    [name, effect, from, to, actions, when, ttl, allChecked],
  );

  const toggleAction = (id: string) => {
    if (allChecked) {
      setActions(ACTION_IDS.filter((a) => a !== id));
    } else {
      const next = actions.includes(id) ? actions.filter((a) => a !== id) : [...actions, id];
      setActions(next.length === ACTION_IDS.length ? [] : next);
    }
  };

  const previewPolicy = useMemo(
    () => ({
      name: name || 'policy',
      namespace: target,
      labels: undefined,
      spec: { rules: [rule] },
      ready: true,
      createdAt: new Date().toISOString(),
    }),
    [rule, name, target],
  );

  const validationSummary: string[] = [];
  if (!nameValid) validationSummary.push('Name must be a DNS name (lowercase letters, numbers and dashes).');
  if (checkedCount === 0 && !allChecked) validationSummary.push('Choose at least one action.');
  if (!ttlValid) validationSummary.push('Lifetime must be a duration such as 30m or 24h.');

  const sections: FormSectionConfig[] = [
    {
      id: 'general',
      title: 'General',
      render: () => (
        <div className="space-y-4 pt-1">
          <div>
            <label htmlFor="rule-name" className={labelClass}>
              Name
            </label>
            <input
              id="rule-name"
              className={`${inputClass} font-mono ${showNameError ? 'border-red-400' : ''}`}
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="review-allow"
            />
            {showNameError && <p className="mt-1 text-xs text-red-600">Lowercase letters, numbers and dashes.</p>}
          </div>
          {namespaces.length > 1 && (
            <div>
              <p className={labelClass}>Namespace</p>
              <Select
                aria-label="Namespace"
                options={namespaces.map((n) => ({ value: n, label: n }))}
                value={target}
                onChange={setTarget}
              />
            </div>
          )}
          <div>
            <p className={labelClass}>Effect</p>
            <div className="inline-flex rounded-lg border border-stone-200 p-0.5" role="group" aria-label="Effect">
              {(['Allow', 'Deny'] as const).map((e) => (
                <button
                  key={e}
                  type="button"
                  onClick={() => setEffect(e)}
                  aria-pressed={effect === e}
                  className={`px-4 py-1.5 text-sm font-medium rounded-md transition-colors ${
                    effect === e ? 'bg-white shadow-sm text-stone-900' : 'text-stone-500 hover:text-stone-700'
                  }`}
                >
                  {e}
                </button>
              ))}
            </div>
          </div>
        </div>
      ),
    },
    {
      id: 'source',
      defaultOpen: true,
      title: 'Source',
      description: 'Attributes are combined with AND.',
      render: () => (
        <div className="pt-1">
          <SelectorBuilder side="Source" attrs={from} onChange={setFrom} />
        </div>
      ),
    },
    {
      id: 'destination',
      defaultOpen: true,
      title: 'Destination',
      description: 'Attributes are combined with AND.',
      render: () => (
        <div className="pt-1">
          <SelectorBuilder side="Destination" attrs={to} onChange={setTo} />
        </div>
      ),
    },
    {
      id: 'actions',
      defaultOpen: true,
      title: 'Actions',
      render: () => (
        <div className="space-y-3 pt-1">
          <label className="flex items-center gap-2 text-sm text-stone-700">
            <input
              type="checkbox"
              className="rounded border-stone-300 text-primary-600 focus:ring-primary-500"
              checked={allChecked}
              onChange={() => setActions([])}
            />
            <span>
              Select All <span className="text-stone-400">(Default)</span>
            </span>
          </label>
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
            {ACTIONS.map((a) => (
              <label key={a.id} className="flex items-center gap-2 text-sm text-stone-700">
                <input
                  type="checkbox"
                  className="rounded border-stone-300 text-primary-600 focus:ring-primary-500"
                  checked={allChecked || actions.includes(a.id)}
                  onChange={() => toggleAction(a.id)}
                />
                <span className="font-mono text-[13px]">{a.id}</span>
                <span className="text-stone-400">{a.label}</span>
              </label>
            ))}
          </div>
        </div>
      ),
    },
    {
      id: 'constraints',
      title: 'Constraints',
      render: () => (
        <div className="space-y-4 pt-1">
          <div>
            <label htmlFor="rule-when" className={labelClass}>
              Condition
            </label>
            <input
              id="rule-when"
              className={`${inputClass} font-mono`}
              value={when}
              onChange={(e) => setWhen(e.target.value)}
              placeholder="request.hop < 3"
            />
            <p className="mt-1 text-xs text-stone-500">CEL expression; the rule applies only when it is true.</p>
            <div className="mt-2 rounded-lg border border-stone-200 bg-stone-50 p-3">
              <p className="text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider mb-1.5">Variables</p>
              <div className="grid grid-cols-1 gap-x-6 gap-y-1 sm:grid-cols-2">
                {CEL_VARIABLES.map((v) => (
                  <span key={v} className="font-mono text-[12px] text-stone-700">
                    {v}
                  </span>
                ))}
              </div>
            </div>
          </div>
          <div>
            <label htmlFor="rule-ttl" className={labelClass}>
              Lifetime
            </label>
            <input
              id="rule-ttl"
              className={`${inputClass} w-48 font-mono ${!ttlValid ? 'border-red-400' : ''}`}
              value={ttl}
              onChange={(e) => setTtl(e.target.value)}
              placeholder="24h"
            />
            <p className="mt-1 text-xs text-stone-500">Counts from the creation of the policy.</p>
            {!ttlValid && <p className="mt-1 text-xs text-red-600">Use a duration such as 30m or 24h.</p>}
          </div>
        </div>
      ),
    },
    {
      id: 'preview',
      title: 'Preview',
      render: () => (
        <div className="space-y-3 pt-1">
          {bothAny && (
            <p className="rounded-lg border border-amber-200 bg-amber-50 p-3 text-xs text-amber-800">
              Matches all principals in the cluster.
            </p>
          )}
          <div className="rounded-lg border border-stone-200 p-3">
            <div className="flex flex-wrap items-center gap-x-6 gap-y-2 text-sm">
              <span className="flex items-center gap-2">
                <span className="text-stone-400">Name</span>
                <span className="font-mono text-stone-900">{name || '—'}</span>
              </span>
              <span className="flex items-center gap-2">
                <span className="text-stone-400">Effect</span>
                <EffectBadge effect={effect} />
              </span>
              <span className="flex items-center gap-2">
                <span className="text-stone-400">Source</span>
                <SelectorChips selector={attributesToSelector(from)} />
              </span>
              <span className="flex items-center gap-2">
                <span className="text-stone-400">Destination</span>
                <SelectorChips selector={attributesToSelector(to)} />
              </span>
              <span className="flex items-center gap-2">
                <span className="text-stone-400">Actions</span>
                <ActionChips actions={rule.actions} />
              </span>
              <span className="flex items-center gap-2">
                <span className="text-stone-400">Condition</span>
                <ConditionCell value={when} />
              </span>
            </div>
          </div>
          <pre className="max-h-64 overflow-auto rounded-lg bg-stone-900 p-3 font-mono text-[12px] leading-relaxed text-stone-100">
            {policyYaml(previewPolicy as never)}
          </pre>
        </div>
      ),
    },
  ];

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (validationSummary.length) {
      setAttempted(true);
      return;
    }
    setSaving(true);
    setFormError(null);
    try {
      await onSave(rule, target);
      onClose();
    } catch (err) {
      setFormError(err instanceof Error ? err.message : 'The rule could not be saved');
      setSaving(false);
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-start justify-center overflow-y-auto p-4 sm:p-8" role="presentation">
      <div className="fixed inset-0 bg-black/50" onClick={onClose} aria-hidden="true" />
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby="rule-form-title"
        className="relative max-h-[92vh] w-full max-w-4xl overflow-y-auto rounded-2xl bg-white p-5 shadow-modal sm:p-6"
      >
        <h2 id="rule-form-title" className="sr-only">
          {mode === 'create' ? 'Create Rule' : 'Edit Rule'}
        </h2>
        <FormShell
          kind="a2a-rule"
          mode={mode}
          title={mode === 'create' ? 'Create Rule' : 'Edit Rule'}
          subtitle={mode === 'create' ? 'Add a rule to an access policy.' : 'Change an access policy rule.'}
          sections={sections}
          onSubmit={submit}
          onCancel={onClose}
          submitLabel={mode === 'create' ? 'Create Rule' : 'Save Changes'}
          isSubmitting={saving}
          validationSummary={attempted ? validationSummary : []}
          formError={formError}
          compact
        />
      </div>
    </div>
  );
}
