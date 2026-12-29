import React, { useState } from 'react';
import Select, { type SelectOption } from './Select';

export interface KeyedListEntry<K extends string = string> {
  kind: K;
  value: string;
}

export interface KeyedKindOption<K extends string = string> {
  value: K;
  label: string;
  placeholder?: string;
}

export const DEFAULT_KEYED_KINDS: KeyedKindOption<'path' | 'env'>[] = [
  { value: 'path', label: 'Path', placeholder: '/opt/tools' },
  { value: 'env', label: 'Environment Variable', placeholder: 'MY_ENV_VAR' },
];

/**
 * Group keyed list entries by kind into a record of string arrays,
 * making it easy to map back to CR fields (e.g. roPaths / envAllow).
 */
export function groupKeyedEntries<K extends string>(
  entries: KeyedListEntry<K>[],
): Record<K, string[]> {
  const result = {} as Record<K, string[]>;
  for (const entry of entries) {
    if (!result[entry.kind]) {
      result[entry.kind] = [];
    }
    result[entry.kind].push(entry.value);
  }
  return result;
}

/**
 * Build keyed list entries from a record of kind -> string[] arrays.
 */
export function buildKeyedEntries<K extends string>(
  groups: Partial<Record<K, string[]>>,
): KeyedListEntry<K>[] {
  const entries: KeyedListEntry<K>[] = [];
  for (const kind of Object.keys(groups) as K[]) {
    const values = groups[kind] || [];
    for (const value of values) {
      if (value.trim()) {
        entries.push({ kind, value: value.trim() });
      }
    }
  }
  return entries;
}

export interface SimpleListEditorProps {
  variant?: 'simple';
  /** Known values: they are chosen from a dropdown, "Other" takes a different one. */
  options?: SelectOption[];
  values: string[];
  onChange: (values: string[]) => void;
  placeholder?: string;
  addLabel?: string;
  emptyText?: string;
  id?: string;
  disabled?: boolean;
  mono?: boolean;
  validate?: (value: string) => string | null;
  className?: string;
  'aria-label'?: string;
}

export interface KeyedListEditorProps<K extends string = string> {
  variant: 'keyed';
  values: KeyedListEntry<K>[];
  onChange: (values: KeyedListEntry<K>[]) => void;
  kinds?: KeyedKindOption<K>[];
  placeholder?: string;
  addLabel?: string;
  emptyText?: string;
  id?: string;
  disabled?: boolean;
  mono?: boolean;
  validate?: (entry: KeyedListEntry<K>) => string | null;
  className?: string;
  'aria-label'?: string;
}

export type ListEditorProps<K extends string = string> =
  | SimpleListEditorProps
  | KeyedListEditorProps<K>;

const OTHER = '__other__';

export default function ListEditor<K extends string = string>(props: ListEditorProps<K>) {
  const {
    addLabel = 'Add',
    emptyText,
    id,
    disabled = false,
    mono = false,
    className = '',
    'aria-label': ariaLabel,
  } = props;

  const isKeyed = props.variant === 'keyed';
  const kinds = (isKeyed
    ? props.kinds && props.kinds.length > 0
      ? props.kinds
      : (DEFAULT_KEYED_KINDS as unknown as KeyedKindOption<K>[])
    : []) as KeyedKindOption<K>[];

  const [draft, setDraft] = useState('');
  const [selectedKind, setSelectedKind] = useState<K>(
    (kinds[0]?.value ?? 'path') as K,
  );
  const [error, setError] = useState<string | null>(null);
  const [other, setOther] = useState(false);
  const known = !isKeyed && props.options?.length ? props.options : undefined;

  const activeKindOption = kinds.find((k) => k.value === selectedKind) ?? kinds[0];
  const effectivePlaceholder =
    props.placeholder ?? activeKindOption?.placeholder ?? 'Add entry';

  const handleAdd = () => {
    const trimmed = draft.trim();
    if (!trimmed) return;

    if (isKeyed) {
      const kind = activeKindOption ? activeKindOption.value : selectedKind;
      const entry: KeyedListEntry<K> = { kind, value: trimmed };
      const dup = props.values.some((v) => v.kind === entry.kind && v.value === entry.value);
      if (dup) {
        setError('Duplicate entry');
        return;
      }
      if (props.validate) {
        const msg = props.validate(entry);
        if (msg) {
          setError(msg);
          return;
        }
      }
      props.onChange([...props.values, entry]);
    } else {
      if (props.values.includes(trimmed)) {
        setError('Duplicate entry');
        return;
      }
      if (props.validate) {
        const msg = props.validate(trimmed);
        if (msg) {
          setError(msg);
          return;
        }
      }
      props.onChange([...props.values, trimmed]);
    }

    setDraft('');
    setError(null);
    setOther(false);
  };

  const handleKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'Enter') {
      e.preventDefault();
      if (!disabled) handleAdd();
    }
  };

  const handleRemove = (index: number) => {
    if (isKeyed) {
      props.onChange(props.values.filter((_, i) => i !== index));
    } else {
      props.onChange(props.values.filter((_, i) => i !== index));
    }
  };

  const inputClass = `flex-1 min-w-0 px-3 py-2 rounded-lg border border-stone-200 bg-white shadow-sm focus:outline-none focus:border-primary-500 focus:ring-1 focus:ring-primary-200 text-sm text-stone-700 placeholder:text-stone-400 ${
    mono ? 'font-mono placeholder:font-body' : ''
  }`;

  return (
    <div className={`space-y-2 ${className}`}>
      {known && !isKeyed && (
        <Select
          id={id}
          aria-label={ariaLabel}
          value={other ? OTHER : ''}
          onChange={(next) => {
            setOther(next === OTHER);
            if (next !== OTHER) props.onChange([...props.values, next]);
          }}
          options={[...known.filter((o) => !props.values.includes(o.value)), { value: OTHER, label: 'Other' }]}
          placeholder={addLabel}
          disabled={disabled}
        />
      )}
      {(!known || other) && (
      <div className="flex items-stretch gap-2">
        {isKeyed && kinds.length > 0 && (
          <div className="w-44 shrink-0">
            <Select
              value={activeKindOption ? activeKindOption.value : selectedKind}
              onChange={(val) => {
                setSelectedKind(val as K);
                setError(null);
              }}
              options={kinds.map((k) => ({ value: k.value, label: k.label }))}
              disabled={disabled}
              aria-label="Entry kind"
            />
          </div>
        )}
        <input
          id={known ? undefined : id}
          type="text"
          value={draft}
          disabled={disabled}
          aria-label={ariaLabel ?? (id ? undefined : effectivePlaceholder)}
          onChange={(e) => {
            setDraft(e.target.value);
            if (error) setError(null);
          }}
          onKeyDown={handleKeyDown}
          onBlur={handleAdd}
          placeholder={effectivePlaceholder}
          className={inputClass}
        />
        <button
          type="button"
          disabled={disabled}
          onClick={handleAdd}
          aria-label={addLabel}
          className="inline-flex items-center justify-center gap-1 px-3 py-2 rounded-lg border border-stone-200 bg-stone-50 hover:bg-stone-100 text-stone-700 text-sm font-medium transition-colors disabled:opacity-50 shrink-0"
        >
          <svg className="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2">
            <path d="M12 5v14M5 12h14" strokeLinecap="round" />
          </svg>
        </button>
      </div>
      )}

      {error && (
        <p role="alert" className="text-xs text-red-600 dark:text-red-400">
          {error}
        </p>
      )}

      {props.values.length > 0 ? (
        <div className="flex flex-wrap gap-1.5">
          {isKeyed
            ? props.values.map((entry, idx) => {
                const kindLabel =
                  kinds.find((k) => k.value === entry.kind)?.label ?? entry.kind;
                return (
                  <span
                    key={`${entry.kind}:${entry.value}`}
                    className="inline-flex items-center gap-1.5 pl-2 pr-1.5 py-1 rounded-md text-xs bg-stone-100 border border-stone-200 text-stone-700"
                  >
                    <span className="px-1.5 py-0.5 rounded bg-stone-200/80 text-[10px] font-medium text-stone-600">
                      {kindLabel}
                    </span>
                    <span className={mono ? 'font-mono' : ''}>{entry.value}</span>
                    <button
                      type="button"
                      disabled={disabled}
                      onClick={() => handleRemove(idx)}
                      aria-label={`Remove ${entry.value}`}
                      className="p-0.5 rounded text-stone-400 hover:text-stone-700 hover:bg-stone-200/70 transition-colors"
                    >
                      <svg className="w-3 h-3" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5">
                        <path d="M18 6L6 18M6 6l12 12" strokeLinecap="round" />
                      </svg>
                    </button>
                  </span>
                );
              })
            : props.values.map((item, idx) => (
                <span
                  key={item}
                  className="inline-flex items-center gap-1.5 pl-2.5 pr-1.5 py-1 rounded-md text-xs bg-stone-100 border border-stone-200 text-stone-700"
                >
                  <span className={mono ? 'font-mono' : ''}>{item}</span>
                  <button
                    type="button"
                    disabled={disabled}
                    onClick={() => handleRemove(idx)}
                    aria-label={`Remove ${item}`}
                    className="p-0.5 rounded text-stone-400 hover:text-stone-700 hover:bg-stone-200/70 transition-colors"
                  >
                    <svg className="w-3 h-3" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5">
                      <path d="M18 6L6 18M6 6l12 12" strokeLinecap="round" />
                    </svg>
                  </button>
                </span>
              ))}
        </div>
      ) : (
        // As high as a line of entries: the first one must not move the button that is being clicked.
        <p className="flex min-h-[26px] items-center text-xs text-stone-400">{emptyText ?? 'No entries.'}</p>
      )}
    </div>
  );
}
