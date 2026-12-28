// Copyright Contributors to the kubeadp project
// The Test Access panel: evaluate all actions between two principals.

import React, { useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { useModal } from '../../hooks/useModal';
import { a2aApi, type A2ADirectoryEntry, type A2APolicyAction } from '../../api/client';
import { inputClass, labelClass } from '../../lib/formStyles';
import { EffectBadge } from './chips';
import { ACTIONS, decisionInfo, type DecisionInfo } from './model';
import { menuClass, menuItemClass } from '../../lib/menuStyles';

/** A searchable picker over directory entries. */
function PrincipalPicker({
  label,
  entries,
  value,
  onChange,
}: {
  label: string;
  entries: A2ADirectoryEntry[];
  value: string;
  onChange: (v: string) => void;
}) {
  const [query, setQuery] = useState('');
  const [open, setOpen] = useState(false);
  const options = useMemo(() => {
    const q = query.trim().toLowerCase();
    const list = q
      ? entries.filter((e) => `${e.name} ${e.displayName ?? ''} ${e.team ?? ''}`.toLowerCase().includes(q))
      : entries;
    return list.map((e) => ({
      key: `${e.namespace}/${e.name}`,
      label: `${e.namespace}/${e.name}`,
      displayName: e.displayName && e.displayName !== e.name ? e.displayName : undefined,
      kind: e.kind ?? (e.agent ? 'agent' : undefined),
      team: e.team,
    }));
  }, [entries, query]);
  const selected = entries.find((e) => `${e.namespace}/${e.name}` === value);

  return (
    <div className="relative min-w-0">
      <p className={labelClass}>{label}</p>
      <input
        className={`${inputClass} font-mono`}
        value={query || (selected ? `${selected.namespace}/${selected.name}` : '')}
        onChange={(e) => {
          setQuery(e.target.value);
          if (selected) onChange('');
          setOpen(true);
        }}
        onFocus={() => setOpen(true)}
        onKeyDown={(e) => {
          if (e.key !== 'Escape' || !open) return;
          e.preventDefault();
          setOpen(false);
        }}
        onBlur={() => window.setTimeout(() => setOpen(false), 150)}
        placeholder="Search principals"
        aria-label={label}
      />
      {open && options.length > 0 && (
        <ul className={`absolute z-10 mt-1 w-full ${menuClass} max-h-56 !overflow-y-auto py-1 text-sm`} role="listbox">
          {options.map((o) => (
            <li key={o.key} role="option" aria-selected={o.key === value}>
              <button
                type="button"
                onMouseDown={(e) => {
                  e.preventDefault();
                  onChange(o.key);
                  setQuery('');
                  setOpen(false);
                }}
                className={`flex flex-col ${menuItemClass({ selected: o.key === value })}`}
              >
                <span className="font-mono text-[13px]">{o.label}</span>
                {(o.displayName || o.kind || o.team) && (
                  <span className="text-[11px] text-stone-400">
                    {[o.displayName, o.kind, o.team].filter(Boolean).join(' · ')}
                  </span>
                )}
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

export interface TestAccessPrefill {
  from?: string;
  to?: string;
  deniedActions?: A2APolicyAction[];
}

export default function TestAccessPanel({
  entries,
  defaultNamespace,
  prefill,
  onClose,
  onCreateRule,
}: {
  entries: A2ADirectoryEntry[];
  defaultNamespace: string;
  prefill?: TestAccessPrefill;
  onClose: () => void;
  /** Opens the rule form prefilled with source, destination and the denied actions. */
  onCreateRule: (p: { from: string; to: string; deniedActions: string[] }) => void;
}) {
  const [from, setFrom] = useState(prefill?.from ?? '');
  const [to, setTo] = useState(prefill?.to ?? '');

  const panelRef = useModal<HTMLDivElement>(true, onClose);

  const fromEntry = entries.find((e) => `${e.namespace}/${e.name}` === from);
  const toEntry = entries.find((e) => `${e.namespace}/${e.name}` === to);
  const ready = Boolean(fromEntry && toEntry);

  const ns = toEntry?.namespace ?? fromEntry?.namespace ?? defaultNamespace;

  const results = useQuery({
    queryKey: ['a2a-can-message-test', ns, from, to],
    queryFn: async () =>
      Promise.all(
        ACTIONS.map(async (a) => {
          const res = await a2aApi.canMessage(ns, {
            from: fromEntry?.name ?? '',
            to: toEntry?.name ?? '',
            fromKind: fromEntry?.kind ?? undefined,
            toKind: toEntry?.kind ?? undefined,
            toNamespace: toEntry?.namespace,
            action: a.id,
          });
          return { id: a.id, label: a.label, info: decisionInfo(res.decision, res.rule) };
        }),
      ),
    enabled: ready,
  });

  const denied = useMemo(() => {
    if (!results.data) return [];
    return results.data.filter((r) => r.info.decision === 'Deny').map((r) => r.id);
  }, [results.data]);

  const createRule = () => {
    if (!fromEntry || !toEntry) return;
    onCreateRule({ from, to, deniedActions: denied });
  };

  return (
    <div className="fixed inset-0 z-50 flex items-start justify-center overflow-y-auto p-4 sm:p-8" role="presentation">
      <div className="fixed inset-0 bg-black/50" onClick={onClose} aria-hidden="true" />
      <div
        ref={panelRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby="test-access-title"
        className="relative max-h-[92vh] w-full max-w-2xl overflow-y-auto rounded-2xl bg-white p-5 shadow-modal sm:p-6"
      >
        <div className="flex items-center justify-between">
          <h2 id="test-access-title" className="font-display text-lg font-semibold text-stone-900">
            Test Access
          </h2>
          <button
            type="button"
            onClick={onClose}
            className="text-sm font-medium text-stone-500 hover:text-stone-700"
            aria-label="Close"
          >
            Close
          </button>
        </div>
        <p className="mt-1 text-sm text-stone-500">Evaluates all actions between two principals.</p>

        <div className="mt-4 grid grid-cols-1 gap-3 sm:grid-cols-2">
          <PrincipalPicker label="Source" entries={entries} value={from} onChange={setFrom} />
          <PrincipalPicker label="Destination" entries={entries} value={to} onChange={setTo} />
        </div>

        <div className="mt-4 overflow-x-auto rounded-lg border border-stone-200">
          <table className="min-w-full divide-y divide-stone-100" aria-label="Access decisions">
            <thead className="bg-stone-50">
              <tr>
                <th className="px-3 py-2 text-left text-xs font-display font-medium text-stone-500">Action</th>
                <th className="px-3 py-2 text-left text-xs font-display font-medium text-stone-500">Decision</th>
                <th className="px-3 py-2 text-left text-xs font-display font-medium text-stone-500">Matched Rule</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-stone-100 bg-white">
              {ACTIONS.map((a) => {
                const row = results.data?.find((r) => r.id === a.id);
                const info: DecisionInfo | undefined = row?.info;
                return (
                  <tr key={a.id}>
                    <td className="px-3 py-2 text-[13px] text-stone-800">{a.label}</td>
                    <td className="px-3 py-2">
                      {results.isLoading ? (
                        <span className="text-stone-400">…</span>
                      ) : info?.decision ? (
                        <EffectBadge effect={info.decision} />
                      ) : (
                        <span className="text-stone-500">{info?.note ?? '—'}</span>
                      )}
                    </td>
                    <td className="px-3 py-2">
                      {info?.matched ? (
                        <Link
                          to={`/messaging?tab=rules&search=${encodeURIComponent(info.matched)}`}
                          className="font-mono text-[12px] text-primary-600 hover:underline"
                        >
                          {info.matched}
                        </Link>
                      ) : (
                        <span className="text-stone-400">—</span>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>

        <div className="mt-4 flex items-center justify-between">
          <p className="text-xs text-stone-500">Decisions are evaluated by the server.</p>
          <button
            type="button"
            onClick={createRule}
            disabled={!ready || denied.length === 0}
            className="rounded-lg bg-primary-600 px-4 py-2 text-sm font-medium text-white shadow-sm hover:bg-primary-700 disabled:opacity-50"
          >
            New Rule
          </button>
        </div>
      </div>
    </div>
  );
}
