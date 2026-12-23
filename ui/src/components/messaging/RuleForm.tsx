// Copyright Contributors to the kubeadp project

import React, { useEffect, useState } from 'react';
import type { A2APolicyEffect, A2APolicyRule } from '../../api/client';
import CollapsibleSection from '../CollapsibleSection';
import ReferencePicker from '../ReferencePicker';
import Select from '../Select';
import {
  DNS_NAME,
  DURATION,
  formToRule,
  shows,
  sideIsComplete,
  sideToSelector,
  type RuleFormState,
  type SideMode,
  type SideState,
} from './form';
import { ACTIONS, ruleSentence } from './text';

const INPUT =
  'block w-full rounded-lg border border-stone-200 bg-white px-3 py-2 text-sm text-stone-800 focus:border-primary-500 focus:outline-none focus:ring-1 focus:ring-primary-500';

const MODES: Array<{ value: SideMode; label: string }> = [
  { value: 'everyone', label: 'Everyone' },
  { value: 'team', label: 'A Team' },
  { value: 'agent', label: 'An Agent' },
  { value: 'role', label: 'Agents of a Role' },
  { value: 'kind', label: 'All Sessions or All Jobs' },
  { value: 'labels', label: 'Agents, Sessions or Jobs with a Label' },
  { value: 'custom', label: 'A Combination' },
];

function SideEditor({
  label,
  side,
  onChange,
}: {
  label: string;
  side: SideState;
  onChange: (side: SideState) => void;
}) {
  const any = side.mode === 'custom';
  const set = (patch: Partial<SideState>) => onChange({ ...side, ...patch });
  const setLabel = (index: number, patch: Partial<SideState['labels'][number]>) =>
    set({ labels: side.labels.map((l, i) => (i === index ? { ...l, ...patch } : l)) });
  return (
    <fieldset className="min-w-0 space-y-2 rounded-lg border border-stone-200 p-3">
      <legend className="px-1 text-xs font-medium text-stone-600">{label}</legend>
      <Select
        aria-label={label}
        options={MODES}
        value={side.mode}
        onChange={(mode) =>
          set({
            mode: mode as SideMode,
            labels: mode === 'labels' && !side.labels.length ? [{ key: '', value: '' }] : side.labels,
          })
        }
      />
      {shows(side, 'team') && (
        <ReferencePicker
          kind="team"
          allowCustom
          includeEmpty={any}
          emptyOptionLabel="Any Team"
          value={side.team}
          onChange={(team) => set({ team })}
          aria-label={`${label}: Team`}
        />
      )}
      {shows(side, 'agent') && (
        <ReferencePicker
          kind="agent"
          allowCustom
          includeEmpty={any}
          emptyOptionLabel="Any Agent"
          value={side.agent}
          onChange={(agent) => set({ agent })}
          aria-label={`${label}: Agent`}
        />
      )}
      {shows(side, 'role') && (
        <Select
          options={[
            ...(any ? [{ value: '', label: 'Any Role' }] : []),
            { value: 'worker', label: 'Worker' },
            { value: 'orchestrator', label: 'Orchestrator' },
          ]}
          value={side.role}
          placeholder="Choose a role"
          onChange={(role) => set({ role })}
          aria-label={`${label}: Role`}
        />
      )}
      {shows(side, 'kind') && (
        <Select
          options={[
            ...(any ? [{ value: '', label: 'Agents, Sessions and Jobs' }] : []),
            { value: 'agent', label: 'Agents' },
            { value: 'session', label: 'Sessions' },
            { value: 'job', label: 'Jobs' },
          ]}
          value={side.kind}
          placeholder="Choose sessions or jobs"
          onChange={(kind) => set({ kind })}
          aria-label={`${label}: Kind`}
        />
      )}
      {shows(side, 'labels') && (
        <div className="space-y-2">
          {side.labels.map((pair, i) => (
            <div key={i} className="flex items-center gap-2">
              <input
                className={`${INPUT} min-w-0`}
                placeholder="Label"
                value={pair.key}
                onChange={(e) => setLabel(i, { key: e.target.value })}
                aria-label={`${label}: Label ${i + 1}`}
              />
              <span className="text-xs text-stone-500">=</span>
              <input
                className={`${INPUT} min-w-0`}
                placeholder="Value"
                value={pair.value}
                onChange={(e) => setLabel(i, { value: e.target.value })}
                aria-label={`${label}: Value ${i + 1}`}
              />
              <button
                type="button"
                className="text-xs font-medium text-red-600 hover:underline"
                onClick={() => set({ labels: side.labels.filter((_, j) => j !== i) })}
                aria-label={`${label}: Remove label ${i + 1}`}
              >
                Remove
              </button>
            </div>
          ))}
          <button
            type="button"
            className="text-xs font-medium text-primary-600 hover:underline"
            onClick={() => set({ labels: [...side.labels, { key: '', value: '' }] })}
          >
            Add Label
          </button>
        </div>
      )}
      {any && (
        <input
          className={INPUT}
          placeholder="Identity, for example spiffe://cluster.local/ns/*/sa/*"
          value={side.spiffe}
          onChange={(e) => set({ spiffe: e.target.value })}
          aria-label={`${label}: Identity`}
        />
      )}
    </fieldset>
  );
}

/** The dialog that creates or edits one rule. `onSave` stores it and rejects with the reason when it cannot. */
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
  /** The namespaces a new rule can be saved in. */
  namespaces: string[];
  initial: RuleFormState;
  onClose: () => void;
  onSave: (rule: A2APolicyRule, namespace: string) => Promise<void>;
}) {
  const [state, setState] = useState<RuleFormState>(initial);
  const [target, setTarget] = useState(namespace);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const set = (patch: Partial<RuleFormState>) => setState((s) => ({ ...s, ...patch }));

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, [onClose]);

  const nameValid = DNS_NAME.test(state.name);
  const ttlValid = !state.ttl || DURATION.test(state.ttl);
  const complete = sideIsComplete(state.from) && sideIsComplete(state.to);
  const everyone = complete && !sideToSelector(state.from) && !sideToSelector(state.to);
  const rule = formToRule(state);

  const save = async () => {
    setSaving(true);
    setError(null);
    try {
      await onSave(rule, target);
      onClose();
    } catch (e) {
      setError(e instanceof Error ? e.message : 'The rule could not be saved');
      setSaving(false);
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4">
      <div className="absolute inset-0 bg-black/50" onClick={onClose} />
      <form
        className="relative max-h-[90vh] w-full max-w-2xl space-y-4 overflow-y-auto rounded-2xl bg-white p-5 shadow-modal"
        role="dialog"
        aria-modal="true"
        aria-labelledby="rule-form-title"
        onSubmit={(e) => {
          e.preventDefault();
          void save();
        }}
      >
        <h2 id="rule-form-title" className="font-display text-lg font-semibold text-stone-900">
          {mode === 'create' ? 'Add Rule' : 'Edit Rule'}
        </h2>

        <div>
          <label htmlFor="rule-name" className="mb-1 block text-xs font-medium text-stone-600">
            Name
          </label>
          <input
            id="rule-name"
            autoFocus
            className={INPUT}
            value={state.name}
            onChange={(e) => set({ name: e.target.value })}
            placeholder="reviewers-may-message-builders"
          />
          {state.name && !nameValid && (
            <p className="mt-1 text-xs text-red-600">Use lowercase letters, numbers and dashes.</p>
          )}
        </div>
        {mode === 'create' && namespaces.length > 1 && (
          <div>
            <p className="mb-1 text-xs font-medium text-stone-600">Namespace</p>
            <Select
              aria-label="Namespace"
              options={namespaces.map((n) => ({ value: n, label: n }))}
              value={target}
              onChange={setTarget}
            />
          </div>
        )}

        <SideEditor label="Who" side={state.from} onChange={(from) => set({ from })} />

        <fieldset className="space-y-3 rounded-lg border border-stone-200 p-3">
          <legend className="px-1 text-xs font-medium text-stone-600">What</legend>
          <Select
            aria-label="May or May Not"
            options={[
              { value: 'Allow', label: 'May' },
              { value: 'Deny', label: 'May Not' },
            ]}
            value={state.effect}
            onChange={(effect) => set({ effect: effect as A2APolicyEffect })}
          />
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
            {ACTIONS.map((a) => (
              <label key={a.value} className="flex items-center gap-2 text-sm text-stone-700">
                <input
                  type="checkbox"
                  className="rounded border-stone-300 text-primary-600 focus:ring-primary-500"
                  checked={state.actions.includes(a.value)}
                  onChange={(e) =>
                    set({
                      actions: e.target.checked
                        ? [...state.actions, a.value]
                        : state.actions.filter((x) => x !== a.value),
                    })
                  }
                />
                {a.label}
              </label>
            ))}
          </div>
        </fieldset>

        <SideEditor label="To Whom" side={state.to} onChange={(to) => set({ to })} />

        <CollapsibleSection title="Advanced" defaultOpen={!!(initial.when || initial.ttl)}>
          <div className="space-y-3 pt-2">
            <div>
              <label htmlFor="rule-when" className="mb-1 block text-xs font-medium text-stone-600">
                Condition
              </label>
              <input
                id="rule-when"
                className={`${INPUT} font-mono`}
                value={state.when}
                onChange={(e) => set({ when: e.target.value })}
                placeholder="request.hop < 3"
              />
              <p className="mt-1 text-xs text-stone-500">
                The rule counts only when this is true. It can use request.hop, request.size and request.time.
              </p>
            </div>
            <div>
              <label htmlFor="rule-ttl" className="mb-1 block text-xs font-medium text-stone-600">
                Expires After
              </label>
              <input
                id="rule-ttl"
                className={INPUT}
                value={state.ttl}
                onChange={(e) => set({ ttl: e.target.value })}
                placeholder="24h"
              />
              {!ttlValid && <p className="mt-1 text-xs text-red-600">Use a duration such as 30m or 24h.</p>}
            </div>
          </div>
        </CollapsibleSection>

        <div className="rounded-lg bg-stone-50 p-3" data-testid="rule-preview">
          <p className="text-xs font-medium text-stone-500">This rule says</p>
          <p className="mt-0.5 break-words text-sm text-stone-800">
            {!complete
              ? 'Choose who and to whom.'
              : state.actions.length
                ? ruleSentence(rule)
                : 'Choose at least one action.'}
          </p>
        </div>
        {everyone && (
          <p className="rounded-lg border border-amber-200 bg-amber-50 p-3 text-xs text-amber-800">
            This rule covers every agent, session and job of the cluster.
          </p>
        )}
        {error && (
          <p role="alert" className="text-sm text-red-600">
            {error}
          </p>
        )}

        <div className="flex justify-end gap-2">
          <button
            type="button"
            onClick={onClose}
            className="rounded-lg border border-stone-200 px-4 py-2 text-sm font-medium text-stone-700 hover:bg-stone-50"
          >
            Cancel
          </button>
          <button
            type="submit"
            disabled={saving || !nameValid || !ttlValid || !complete || !state.actions.length}
            className="rounded-lg bg-primary-600 px-4 py-2 text-sm font-medium text-white hover:bg-primary-700 disabled:opacity-50"
          >
            {saving ? 'Saving…' : 'Save Rule'}
          </button>
        </div>
      </form>
    </div>
  );
}
