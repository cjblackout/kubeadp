import React, { useMemo, useState } from 'react';
import {
  podButtonDangerClass,
  podButtonSecondaryClass,
  podErrorClass,
  podHelpClass,
  podLabelClass,
  podMonoInputClass,
} from './styles';

export interface KeyValueRowsProps {
  label: string;
  description?: string;
  value: Record<string, string> | undefined;
  onChange: (next: Record<string, string> | undefined) => void;
  keyPlaceholder?: string;
  valuePlaceholder?: string;
  addLabel?: string;
  disabled?: boolean;
}

interface Row {
  id: number;
  key: string;
  value: string;
}

let nextRowId = 1;

function toRows(value: Record<string, string> | undefined): Row[] {
  if (!value) return [];
  return Object.entries(value).map(([k, v]) => ({ id: nextRowId++, key: k, value: v }));
}

function fromRows(rows: Row[]): Record<string, string> | undefined {
  const out: Record<string, string> = {};
  for (const r of rows) {
    const k = r.key.trim();
    if (!k) continue;
    out[k] = r.value;
  }
  return Object.keys(out).length > 0 ? out : undefined;
}

export default function KeyValueRows({
  label,
  description,
  value,
  onChange,
  keyPlaceholder = 'key',
  valuePlaceholder = 'value',
  addLabel = 'Add Entry',
  disabled = false,
}: KeyValueRowsProps) {
  const [rows, setRows] = useState<Row[]>(() => toRows(value));

  // Sync when the external value diverges from our current rows (e.g. reset or load).
  const serializedValue = JSON.stringify(value ?? {});
  const serializedRows = JSON.stringify(fromRows(rows) ?? {});
  if (serializedValue !== serializedRows && rows.every((r) => r.key.trim() !== '')) {
    setRows(toRows(value));
  }

  const duplicateKeys = useMemo(() => {
    const counts = new Map<string, number>();
    for (const r of rows) {
      const k = r.key.trim();
      if (!k) continue;
      counts.set(k, (counts.get(k) || 0) + 1);
    }
    return new Set(Array.from(counts.entries()).filter(([, c]) => c > 1).map(([k]) => k));
  }, [rows]);

  const commit = (nextRows: Row[]) => {
    setRows(nextRows);
    onChange(fromRows(nextRows));
  };

  return (
    <div className="space-y-2">
      <div className="flex items-center justify-between gap-2">
        <div>
          <span className={podLabelClass}>{label}</span>
          {description && <p className={podHelpClass}>{description}</p>}
        </div>
        {!disabled && (
          <button
            type="button"
            className={podButtonSecondaryClass}
            onClick={() => setRows((prev) => [...prev, { id: nextRowId++, key: '', value: '' }])}
          >
            {addLabel}
          </button>
        )}
      </div>

      {rows.length === 0 ? (
        <p className="text-xs text-stone-400">No entries configured.</p>
      ) : (
        <div className="space-y-2">
          {rows.map((row, idx) => {
            const isDup = duplicateKeys.has(row.key.trim());
            return (
              <div key={row.id} className="space-y-1">
                <div className="grid grid-cols-1 sm:grid-cols-[1fr_1fr_auto] gap-2 items-center">
                  <input
                    type="text"
                    value={row.key}
                    disabled={disabled}
                    placeholder={keyPlaceholder}
                    aria-label={`${label} Key ${idx + 1}`}
                    onChange={(e) => {
                      const next = rows.map((r) => (r.id === row.id ? { ...r, key: e.target.value } : r));
                      commit(next);
                    }}
                    className={podMonoInputClass}
                  />
                  <input
                    type="text"
                    value={row.value}
                    disabled={disabled}
                    placeholder={valuePlaceholder}
                    aria-label={`${label} Value ${idx + 1}`}
                    onChange={(e) => {
                      const next = rows.map((r) => (r.id === row.id ? { ...r, value: e.target.value } : r));
                      commit(next);
                    }}
                    className={podMonoInputClass}
                  />
                  {!disabled && (
                    <button
                      type="button"
                      className={podButtonDangerClass}
                      aria-label={`Remove ${label} ${idx + 1}`}
                      onClick={() => commit(rows.filter((r) => r.id !== row.id))}
                    >
                      Remove
                    </button>
                  )}
                </div>
                {isDup && (
                  <p className={podErrorClass}>
                    Duplicate key &ldquo;{row.key.trim()}&rdquo;. Each key must be unique.
                  </p>
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
