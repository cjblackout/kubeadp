import React, { useState } from 'react';
import { EditIconButton } from './EditIconButton';

export interface ItemEditorColumn<T> {
  key: string;
  header: string;
  render: (item: T, index: number) => React.ReactNode;
  className?: string;
}

export interface ItemEditorTableProps<T> {
  items: T[];
  columns: ItemEditorColumn<T>[];
  emptyText?: string;
  addLabel: string;
  itemLabel: string;
  createDraft: () => T;
  cloneItem?: (item: T) => T;
  validateDraft: (draft: T, editingIndex: number | null, existingItems: T[]) => string[];
  renderEditor: (
    draft: T,
    setDraft: (next: T) => void,
    errors: string[],
  ) => React.ReactNode;
  onChange: (nextItems: T[]) => void;
  confirmLastRemove?: boolean;
  /** Most entries the list may have; the count is shown. */
  max?: number;
  /** Entries that are shown only. */
  isFixed?: (item: T) => boolean;
  /** Shows the list without any action. */
  readOnly?: boolean;
}

/**
 * Shared table + inline draft editor for collection items (Contexts, Credentials, etc.).
 * Nothing is added to the table or parent form state until the user explicitly confirms
 * the draft with Add / Save. Supports Escape to cancel and Enter to confirm.
 */
export function ItemEditorTable<T>({
  items,
  columns,
  emptyText,
  addLabel,
  itemLabel,
  createDraft,
  cloneItem,
  validateDraft,
  renderEditor,
  onChange,
  confirmLastRemove = false,
  max,
  isFixed,
  readOnly = false,
}: ItemEditorTableProps<T>) {
  const itemTitle = itemLabel.replace(/\b[a-z]/g, (c) => c.toUpperCase());
  const [draftMode, setDraftMode] = useState<'add' | 'edit' | null>(null);
  const [editingIndex, setEditingIndex] = useState<number | null>(null);
  const [draft, setDraft] = useState<T | null>(null);
  // An empty entry is no mistake yet: problems show after the first try to add it.
  const [attempted, setAttempted] = useState(false);
  const [confirmingRemoveIdx, setConfirmingRemoveIdx] = useState<number | null>(null);

  const isDraftOpen = draftMode !== null && draft !== null;

  const errors = isDraftOpen ? validateDraft(draft, editingIndex, items) : [];
  const isValid = errors.length === 0;

  const openAdd = () => {
    setAttempted(false);
    setConfirmingRemoveIdx(null);
    setDraft(createDraft());
    setEditingIndex(null);
    setDraftMode('add');
  };

  const openEdit = (idx: number) => {
    setAttempted(false);
    setConfirmingRemoveIdx(null);
    const source = items[idx];
    setDraft(cloneItem ? cloneItem(source) : ({ ...source } as T));
    setEditingIndex(idx);
    setDraftMode('edit');
  };

  const cancelDraft = () => {
    setDraftMode(null);
    setEditingIndex(null);
    setDraft(null);
  };

  const confirmDraft = () => {
    if (!isDraftOpen) return;
    if (!isValid) {
      setAttempted(true);
      return;
    }
    if (draftMode === 'add') {
      onChange([...items, draft]);
    } else if (draftMode === 'edit' && editingIndex !== null) {
      onChange(items.map((item, i) => (i === editingIndex ? draft : item)));
    }
    cancelDraft();
  };

  const handleRemove = (idx: number) => {
    if (confirmLastRemove && items.length === 1 && confirmingRemoveIdx !== idx) {
      setConfirmingRemoveIdx(idx);
      return;
    }
    setConfirmingRemoveIdx(null);
    onChange(items.filter((_, i) => i !== idx));
    if (editingIndex === idx) {
      cancelDraft();
    } else if (editingIndex !== null && editingIndex > idx) {
      setEditingIndex(editingIndex - 1);
    }
  };

  const handleEditorKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      cancelDraft();
    } else if (e.key === 'Enter') {
      const target = e.target as HTMLElement | null;
      const tag = target?.tagName?.toLowerCase();
      if (tag === 'textarea' || tag === 'button') return;
      e.preventDefault();
      e.stopPropagation();
      confirmDraft();
    }
  };

  return (
    <div className="space-y-3">
      {items.length > 0 ? (
        <div className="overflow-x-auto rounded-lg border border-stone-200 bg-white">
          <table className="min-w-full divide-y divide-stone-200 text-sm">
            <thead className="bg-stone-50 text-left text-xs font-display font-medium text-stone-500">
              <tr>
                {columns.map((col) => (
                  <th key={col.key} className={`px-3 py-2 ${col.className || ''}`}>
                    {col.header}
                  </th>
                ))}
                {!readOnly && <th className="px-3 py-2 text-right">Actions</th>}
              </tr>
            </thead>
            <tbody className="divide-y divide-stone-100">
              {items.map((item, idx) => (
                <tr
                  key={idx}
                  className={draftMode === 'edit' && editingIndex === idx ? 'bg-primary-50/40' : ''}
                >
                  {columns.map((col) => (
                    <td key={col.key} className={`px-3 py-2 ${col.className || ''}`}>
                      {col.render(item, idx)}
                    </td>
                  ))}
                  {isFixed?.(item) && !readOnly && (
                    <td className="px-3 py-2 text-right text-xs text-stone-500">Read-Only</td>
                  )}
                  {!isFixed?.(item) && !readOnly && <td className="px-3 py-2 text-right whitespace-nowrap space-x-2">
                    <EditIconButton onClick={() => openEdit(idx)} />
                    {confirmingRemoveIdx === idx ? (
                      <>
                        <button
                          type="button"
                          onClick={() => handleRemove(idx)}
                          className="text-xs font-semibold text-rose-700 hover:text-rose-800"
                        >
                          Confirm Remove
                        </button>
                        <button
                          type="button"
                          onClick={() => setConfirmingRemoveIdx(null)}
                          className="text-xs text-stone-500 hover:text-stone-700"
                        >
                          Keep
                        </button>
                      </>
                    ) : (
                      <button
                        type="button"
                        onClick={() => handleRemove(idx)}
                        className="text-xs font-medium text-rose-600 hover:text-rose-700"
                      >
                        Remove
                      </button>
                    )}
                  </td>}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        emptyText && !isDraftOpen && (
          <p className="text-sm text-stone-500">{emptyText}</p>
        )
      )}

      {isDraftOpen && (
        <div
          role="region"
          data-open-draft={itemLabel}
          tabIndex={-1}
          aria-label={`${draftMode === 'add' ? 'New' : 'Edit'} ${itemTitle}`}
          onKeyDown={handleEditorKeyDown}
          className="rounded-xl border border-stone-200 bg-stone-50 p-4 space-y-4"
        >
          <div className="flex items-center justify-between">
            <span className="text-sm font-semibold text-stone-700">
              {draftMode === 'add' ? `New ${itemTitle}` : `Edit ${itemTitle} ${(editingIndex ?? 0) + 1}`}
            </span>
          </div>

          {renderEditor(draft, setDraft, errors)}

          {attempted && errors.length > 0 && (
            <div role="alert" className="rounded-lg border border-red-200 dark:border-red-800 bg-red-50 dark:bg-red-900/20 px-3 py-2 space-y-0.5">
              {errors.map((err, i) => (
                <p key={i} className="text-xs text-red-700 dark:text-red-300">
                  {err}
                </p>
              ))}
            </div>
          )}

          <div className="flex items-center justify-end gap-2 pt-2 border-t border-stone-200">
            <button
              type="button"
              onClick={cancelDraft}
              className="px-3 py-1.5 text-xs font-medium text-stone-600 bg-white border border-stone-200 rounded-lg hover:bg-stone-50 transition-colors"
            >
              Cancel
            </button>
            <button
              type="button"
              onClick={confirmDraft}
              className="px-3.5 py-1.5 text-xs font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 transition-colors"
            >
              {draftMode === 'add' ? `Add ${itemTitle}` : `Save ${itemTitle}`}
            </button>
          </div>
        </div>
      )}

      {!isDraftOpen && !readOnly && (
        <div className="flex flex-wrap items-center gap-3">
        <button
          type="button"
          onClick={openAdd}
          disabled={max !== undefined && items.length >= max}
          className="disabled:opacity-50 disabled:cursor-not-allowed inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium text-primary-700 bg-primary-50 hover:bg-primary-100 rounded-lg transition-colors"
        >
          + {addLabel}
        </button>
        {max !== undefined && items.length > 0 && (
          <span className="text-xs text-stone-500">
            {items.length} of at most {max}
          </span>
        )}
        </div>
      )}
    </div>
  );
}

export default ItemEditorTable;
