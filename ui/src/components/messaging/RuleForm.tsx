// Copyright Contributors to the kubeadp project
// The rule form (create and edit) as a wide dialog on top of FormShell.

import { DeleteIconButton } from '../ActionIconButtons';
import React, { useEffect, useMemo, useState } from 'react';
import type { A2APolicyAction, A2APolicyEffect, A2APolicyRule } from '../../api/client';
import ReferencePicker from '../ReferencePicker';
import Select from '../Select';
import FormShell, { openFields, type FormSectionConfig } from '../FormShell';
import DurationInput, { durationSeconds } from '../DurationInput';
import FormField from '../FormField';
import { inputClass, invalidClass, labelClass, monoInputClass } from '../../lib/formStyles';
import {
  ACTION_IDS,
  ACTIONS,
  CEL_VARIABLES,
  KIND_VALUES,
  attributesToSelector,
  chipText,
  isAllActions,
  policyYaml,
  type SelAttribute,
  type SelAttrKind,
} from './model';
import Checkbox from '../Checkbox';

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
          placeholder="Select a role"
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
          placeholder="Select a type"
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
      <DeleteIconButton label={`${side}: remove attribute ${index + 1}`} onClick={() => onRemove(index)} />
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
        <p className="text-sm text-stone-600">Any principal</p>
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
        aria-label={`Restrict ${side}`}
        className="rounded-lg bg-primary-50 px-3 py-1.5 text-xs font-medium text-primary-700 transition-colors hover:bg-primary-100"
      >
        + Add Restriction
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
  // In the spec an empty list means every action; here nothing chosen is a mistake.
  const [allChecked, setAllChecked] = useState(isAllActions(initial.actions));
  const [actions, setActions] = useState<string[]>(isAllActions(initial.actions) ? [...ACTION_IDS] : initial.actions);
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

  const bothAny = from.length === 0 && to.length === 0;

  // A row without a value would be left out, and the rule would match more than intended.
  const sideError = (attrs: Attr[]): string | undefined => {
    if (attrs.some((a) => !a.value.trim())) return 'Every restriction requires a value.';
    if (attrs.some((a) => a.kind === 'label' && a.value.indexOf('=') < 1)) return 'Required format: key=value.';
    const single = attrs.filter((a) => a.kind !== 'label').map((a) => a.kind);
    return new Set(single).size < single.length ? 'Each restriction type can be used once.' : undefined;
  };
  const errors: Record<string, string> = {};
  if (!name.trim()) errors.name = 'Name is required.';
  else if (!DNS_NAME.test(name)) errors.name = 'Lowercase letters, digits and hyphens only.';
  const fromError = sideError(from);
  const toError = sideError(to);
  if (fromError) errors.from = fromError;
  if (toError) errors.to = toError;
  if (!allChecked && actions.length === 0) errors.actions = 'Choose at least one.';
  if (ttl && !durationSeconds(ttl)) errors.ttl = 'Must be a length of time such as 24 hours.';
  const shown: Record<string, string> = attempted ? errors : {};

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
    const next = actions.includes(id) ? actions.filter((a) => a !== id) : [...actions, id];
    setActions(next);
    setAllChecked(next.length === ACTION_IDS.length);
  };
  const toggleAll = (on: boolean) => {
    setActions(on ? [...ACTION_IDS] : []);
    setAllChecked(on);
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

  const sentence = (attrs: Attr[]) => (attrs.length === 0 ? 'any principal' : attrs.map(chipText).join(' and '));
  const what = allChecked ? 'all actions' : actions.map((id) => ACTIONS.find((a) => a.id === id)?.label ?? id).join(', ');

  const sections: FormSectionConfig[] = [
    {
      id: 'general',
      title: 'Rule',
      hasError: !!shown.name,
      render: () => (
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <FormField id="rule-name" label="Name" required error={shown.name}>
              <input
                id="rule-name"
                className={shown.name ? `${monoInputClass} ${invalidClass}` : monoInputClass}
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="review-allow"
              />
            </FormField>
            {namespaces.length > 1 && (
              <FormField id="rule-namespace" label="Namespace">
                <Select
                  id="rule-namespace"
                  options={namespaces.map((n) => ({ value: n, label: n }))}
                  value={target}
                  onChange={setTarget}
                />
              </FormField>
            )}
          </div>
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
                    effect === e
                      ? 'bg-primary-50 text-primary-700 dark:bg-primary-900/30 dark:text-primary-300'
                      : 'text-stone-500 hover:text-stone-700'
                  }`}
                >
                  {e}
                </button>
              ))}
            </div>
            <p className="mt-1.5 text-xs text-stone-500">Deny rules take precedence over allow rules.</p>
          </div>
        </div>
      ),
    },
    {
      id: 'parties',
      title: 'Source and Destination',
      description: 'All restrictions of a side must match.',
      hasError: !!shown.from || !!shown.to,
      render: () => (
        <div className="space-y-5">
          <FormField id="rule-from" label="Source" error={shown.from}>
            <SelectorBuilder side="Source" attrs={from} onChange={setFrom} />
          </FormField>
          <FormField id="rule-to" label="Destination" error={shown.to}>
            <SelectorBuilder side="Destination" attrs={to} onChange={setTo} />
          </FormField>
          {bothAny && effect === 'Allow' && (
            <p className="rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-sm text-amber-800">
              This rule permits messages between all principals in the cluster.
            </p>
          )}
        </div>
      ),
    },
    {
      id: 'actions',
      title: 'Actions',
      hasError: !!shown.actions,
      render: () => (
        <div className="space-y-3">
          {shown.actions && (
            <p role="alert" className="text-sm text-red-600 dark:text-red-400">
              {shown.actions}
            </p>
          )}
          <Checkbox checked={allChecked} onChange={toggleAll} label="All Actions" />
          <div className="grid grid-cols-1 gap-2 pl-6 sm:grid-cols-2">
            {ACTIONS.map((a) => (
              <Checkbox
                key={a.id}
                checked={actions.includes(a.id)}
                onChange={() => toggleAction(a.id)}
                label={a.label}
              />
            ))}
          </div>
        </div>
      ),
    },
    {
      id: 'constraints',
      group: 'Optional Settings',
      title: 'Condition and Lifetime',
      hasError: !!shown.ttl,
      setCount: Number(!!when) + Number(!!ttl),
      render: () => (
        <div className="space-y-4">
          <FormField id="rule-when" label="Condition" hint="CEL expression. The rule applies only if it evaluates to true.">
            <input
              id="rule-when"
              className={monoInputClass}
              value={when}
              onChange={(e) => setWhen(e.target.value)}
              placeholder="request.hop < 3"
            />
          </FormField>
          <div>
            <p className="mb-1 text-xs text-stone-500">Insert a variable</p>
            <div className="flex flex-wrap gap-1.5">
              {CEL_VARIABLES.map((v) => (
                <button
                  key={v}
                  type="button"
                  onClick={() => setWhen((now) => (now ? `${now.trimEnd()} ${v}` : v))}
                  className="rounded border border-stone-200 bg-stone-50 px-1.5 py-0.5 font-mono text-xs text-stone-700 hover:bg-stone-100"
                >
                  {v}
                </button>
              ))}
            </div>
          </div>
          <div className="sm:w-1/2">
            <FormField id="rule-ttl" label="Expires After" error={shown.ttl} hint="Calculated from the creation of the policy. Default: no expiry.">
              <DurationInput id="rule-ttl" label="Expires After" value={ttl} onChange={setTtl} defaultUnit="h" invalid={!!shown.ttl} />
            </FormField>
          </div>
        </div>
      ),
    },
    {
      id: 'preview',
      group: 'Optional Settings',
      title: 'YAML',
      description: 'Stored policy object.',
      render: () => (
        <pre className="max-h-64 overflow-auto rounded-lg bg-stone-900 p-3 font-mono text-[12px] leading-relaxed text-stone-100">
          {policyYaml(previewPolicy as never)}
        </pre>
      ),
    },
  ];

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setAttempted(true);
    if (Object.keys(errors).length > 0) return;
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
          {mode === 'create' ? 'New Rule' : 'Edit Rule'}
        </h2>
        <FormShell
          kind="a2a-rule"
          mode={mode}
          title={mode === 'create' ? 'New Rule' : 'Edit Rule'}
          subtitle="Permission for messages between agents, sessions and jobs."
          sections={sections}
          onSubmit={submit}
          onCancel={onClose}
          submitLabel={mode === 'create' ? 'Create' : 'Save Changes'}
          isSubmitting={saving}
          open={openFields(errors, {
            name: ['rule-name', 'Name'],
            from: ['parties', 'Source'],
            to: ['parties', 'Destination'],
            actions: ['actions', 'Actions'],
            ttl: ['rule-ttl', 'Expires After'],
          })}
          summary={`${effect} ${sentence(from)} → ${sentence(to)}: ${what}`}
          formError={formError}
          compact
        />
      </div>
    </div>
  );
}
