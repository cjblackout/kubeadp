// Copyright Contributors to the kubeadp project

import React, { useEffect, useMemo, useState } from 'react';
import { useToast } from '../contexts/ToastContext';
import { ActionIconButton } from './ActionIconButtons';
import ConfirmDialog from './ConfirmDialog';
import DropdownMenu from './DropdownMenu';

export interface BatchAction<T> {
  /** "Delete": the menu shows "Delete Selected". */
  label: string;
  /** Past form for the notice: "deleted". */
  done: string;
  run: (row: T) => Promise<unknown>;
  /** What the action does besides its name, shown in the question. */
  warning?: string;
  danger?: boolean;
}

interface BatchSelectionOptions<T> {
  /** One object, in lower case: "cron job". */
  noun: string;
  rows: T[];
  keyOf: (row: T) => string;
  nameOf: (row: T) => string;
  actions: BatchAction<T>[];
  /** What the list shows (namespace, filters): another view ends the selection. */
  view: string;
  /** `rows` is every row, not one page of the server: a row that is gone leaves the selection. */
  complete?: boolean;
  onDone: () => void;
}

const SelectIcon = () => (
  <svg className="w-4 h-4 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    <rect x="3" y="3" width="18" height="18" rx="3" />
    <path d="m8 12 3 3 5-6" />
  </svg>
);

/**
 * Selection of several rows of a list. The button switches it on; only then the
 * table has checkboxes and a bar with the actions for the selected rows. Every
 * action asks first.
 */
export function useBatchSelection<T>({ noun, rows, keyOf, nameOf, actions, view, complete = true, onDone }: BatchSelectionOptions<T>) {
  const { addToast } = useToast();
  const [active, setActive] = useState(false);
  // The rows themselves are kept: with paging by the server they may be on another page.
  const [selected, setSelected] = useState<Map<string, T>>(new Map());
  const [pending, setPending] = useState<BatchAction<T> | null>(null);
  const [busy, setBusy] = useState(false);

  const end = () => {
    setActive(false);
    setSelected(new Map());
    setPending(null);
  };
  useEffect(end, [view]);
  useEffect(() => {
    if (!complete) return;
    const listed = new Set(rows.map(keyOf));
    setSelected((prev) => {
      const next = new Map([...prev].filter(([key]) => listed.has(key)));
      return next.size === prev.size ? prev : next;
    });
  }, [rows, complete]);

  const selectedKeys = useMemo(() => new Set(selected.keys()), [selected]);
  const allSelected = rows.length > 0 && rows.every((row) => selected.has(keyOf(row)));
  const count = (n: number) => `${n} ${noun}${n === 1 ? '' : 's'}`;

  const execute = async (action: BatchAction<T>) => {
    setBusy(true);
    const errors: string[] = [];
    for (const row of selected.values()) {
      try {
        await action.run(row);
      } catch (err) {
        errors.push(`${nameOf(row)}: ${(err as Error).message}`);
      }
    }
    const succeeded = selected.size - errors.length;
    setBusy(false);
    end();
    onDone();
    if (errors.length === 0) addToast(`${count(succeeded)} ${action.done}`, 'success');
    else addToast(`${count(succeeded)} ${action.done}, ${errors.length} failed. ${errors[0]}`, 'error');
  };

  const title = noun.replace(/\b\w/g, (c) => c.toUpperCase());
  return {
    toggle: (
      <ActionIconButton label={active ? 'End Selection' : 'Select'} pressed={active} onClick={() => (active ? end() : setActive(true))}>
        <SelectIcon />
      </ActionIconButton>
    ),
    table: active
      ? {
          selectedKeys,
          onToggleRow: (row: T) =>
            setSelected((prev) => {
              const next = new Map(prev);
              if (!next.delete(keyOf(row))) next.set(keyOf(row), row);
              return next;
            }),
          onToggleAll: () => setSelected(allSelected ? new Map() : new Map(rows.map((row) => [keyOf(row), row]))),
          selectAllLabel: `Select all ${noun}s`,
          getSelectLabel: (row: T) => `Select ${noun} ${nameOf(row)}`,
          batchBar: (
            <div className="flex items-center justify-between gap-3 border-b border-primary-200 bg-primary-50 px-4 py-2.5">
              <span className="text-xs font-medium text-primary-700">{count(selected.size)} selected</span>
              <DropdownMenu
                label="Actions"
                title="Actions"
                menuLabel="Actions"
                disabled={busy || selected.size === 0}
                triggerClassName="px-3 py-1.5 text-xs font-medium text-stone-600 bg-white border border-stone-200 rounded-lg hover:bg-stone-100 transition-colors disabled:opacity-50"
                items={actions.map((action) => ({
                  label: `${action.label} Selected`,
                  danger: action.danger,
                  onSelect: () => setPending(action),
                }))}
              >
                Actions
              </DropdownMenu>
            </div>
          ),
        }
      : {},
    dialog: (
      <ConfirmDialog
        open={pending !== null}
        title={pending ? `${pending.label} ${title}s` : ''}
        message={pending ? [`${pending.label} ${count(selected.size)}?`, pending.warning].filter(Boolean).join(' ') : ''}
        confirmLabel={pending?.label}
        variant={pending?.danger ? 'danger' : 'warning'}
        busy={busy}
        onConfirm={() => pending && void execute(pending)}
        onCancel={() => setPending(null)}
      />
    ),
  };
}
