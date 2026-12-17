import React, { useMemo, useState } from 'react';
import type { LogEntry } from '../api/client';

export interface LogViewProps {
  entries: LogEntry[];
  rawText?: string;
  mode?: 'transcript' | 'control';
  onJobClick?: (jobId: string) => void;
  followTail?: boolean;
  onToggleFollow?: () => void;
  onDownload?: () => void;
  emptyMessage?: string;
  toolbarExtras?: React.ReactNode;
}

const LEVEL_STYLE: Record<string, { row: string; badge: string; text: string }> = {
  trace: {
    row: 'border-l-2 border-stone-600/80',
    badge: 'bg-stone-800 text-stone-400 border border-stone-700',
    text: 'text-stone-400',
  },
  debug: {
    row: 'border-l-2 border-stone-500/80',
    badge: 'bg-stone-800 text-stone-300 border border-stone-700',
    text: 'text-stone-400',
  },
  info: {
    row: 'border-l-2 border-sky-500/70',
    badge: 'bg-sky-950 text-sky-300 border border-sky-800/70',
    text: 'text-sky-200',
  },
  warn: {
    row: 'border-l-2 border-amber-400/80',
    badge: 'bg-amber-950 text-amber-300 border border-amber-800/70',
    text: 'text-amber-200',
  },
  error: {
    row: 'border-l-2 border-rose-500',
    badge: 'bg-rose-950 text-rose-300 border border-rose-800/70',
    text: 'text-rose-200',
  },
  fatal: {
    row: 'border-l-2 border-red-500 bg-red-950/30',
    badge: 'bg-red-900 text-red-100 border border-red-700',
    text: 'text-red-200',
  },
};

function getLevelStyle(level: string | undefined) {
  const key = (level || 'info').toLowerCase();
  return LEVEL_STYLE[key] ?? LEVEL_STYLE.info;
}

function jobHue(jobId: string): number {
  let h = 0;
  for (let i = 0; i < jobId.length; i++) {
    h = (h * 31 + jobId.charCodeAt(i)) % 360;
  }
  return h;
}

function highlightText(text: string, query: string): React.ReactNode {
  if (!query.trim()) return text;
  const idx = text.toLowerCase().indexOf(query.toLowerCase());
  if (idx === -1) return text;
  return (
    <>
      {text.slice(0, idx)}
      <mark className="bg-amber-200 dark:bg-amber-700 text-inherit rounded px-0.5">
        {text.slice(idx, idx + query.length)}
      </mark>
      {highlightText(text.slice(idx + query.length), query)}
    </>
  );
}

export const LogView: React.FC<LogViewProps> = ({
  entries,
  rawText,
  mode = 'transcript',
  onJobClick,
  followTail = false,
  onToggleFollow,
  onDownload,
  emptyMessage = 'No log entries.',
  toolbarExtras,
}) => {
  const [search, setSearch] = useState('');
  const [wrap, setWrap] = useState(true);
  const [rawMode, setRawMode] = useState(false);
  const [expanded, setExpanded] = useState<Record<number, boolean>>({});
  const [errorCursor, setErrorCursor] = useState(0);

  const filtered = useMemo(() => {
    if (!search.trim()) return entries;
    const q = search.toLowerCase();
    return entries.filter(
      (e) =>
        (e.text ?? '').toLowerCase().includes(q) ||
        (e.kind ?? '').toLowerCase().includes(q) ||
        (e.tool && e.tool.toLowerCase().includes(q)) ||
        (e.job_id ?? '').toLowerCase().includes(q)
    );
  }, [entries, search]);

  const errorIndices = useMemo(
    () =>
      filtered
        .map((e, i) => (e.level === 'error' || e.kind === 'provider_error' || e.kind === 'quota' ? i : -1))
        .filter((i) => i >= 0),
    [filtered]
  );

  const jumpToNextError = () => {
    if (errorIndices.length === 0) return;
    const next = errorIndices[errorCursor % errorIndices.length];
    setErrorCursor((c) => c + 1);
    const el = document.getElementById(`log-entry-${next}`);
    el?.scrollIntoView({ behavior: 'smooth', block: 'center' });
  };

  const toggleExpand = (idx: number) => {
    setExpanded((prev) => ({ ...prev, [idx]: !prev[idx] }));
  };

  return (
    <div className="flex flex-col border border-stone-200 dark:border-stone-800 rounded-xl overflow-hidden bg-white dark:bg-stone-900">
      {/* Sticky toolbar */}
      <div className="sticky top-0 z-10 flex flex-wrap items-center gap-2 px-3 py-2 border-b border-stone-200 dark:border-stone-800 bg-stone-50 dark:bg-stone-800/80">
        {toolbarExtras}
        <input
          type="search"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          placeholder="Search logs..."
          aria-label="Search logs"
          className="h-8 flex-1 min-w-[160px] px-2.5 text-xs rounded-md border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-900 text-stone-800 dark:text-stone-100 placeholder:text-stone-400 focus:outline-none focus:ring-2 focus:ring-primary-500/30 focus:border-primary-500"
        />
        <button
          type="button"
          onClick={jumpToNextError}
          disabled={errorIndices.length === 0}
          className="h-8 px-2.5 text-xs font-medium rounded-md border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-900 text-stone-700 dark:text-stone-200 hover:bg-stone-100 dark:hover:bg-stone-800 disabled:opacity-40 transition-colors"
        >
          Next error ({errorIndices.length})
        </button>
        <button
          type="button"
          onClick={() => setWrap((w) => !w)}
          className="h-8 px-2.5 text-xs font-medium rounded-md border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-900 text-stone-700 dark:text-stone-200 hover:bg-stone-100 dark:hover:bg-stone-800 transition-colors"
        >
          {wrap ? 'No wrap' : 'Wrap'}
        </button>
        {onToggleFollow && (
          <button
            type="button"
            onClick={onToggleFollow}
            className={`h-8 px-2.5 text-xs font-medium rounded-md border transition-colors ${
              followTail
                ? 'border-sky-500 bg-sky-50 dark:bg-sky-950/50 text-sky-700 dark:text-sky-300'
                : 'border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-900 text-stone-700 dark:text-stone-200 hover:bg-stone-100 dark:hover:bg-stone-800'
            }`}
          >
            {followTail ? 'Pause tail' : 'Follow tail'}
          </button>
        )}
        {rawText !== undefined && (
          <button
            type="button"
            onClick={() => setRawMode((r) => !r)}
            className="h-8 px-2.5 text-xs font-medium rounded-md border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-900 text-stone-700 dark:text-stone-200 hover:bg-stone-100 dark:hover:bg-stone-800 transition-colors"
          >
            {rawMode ? 'Structured' : 'Raw'}
          </button>
        )}
        {onDownload && (
          <button
            type="button"
            onClick={onDownload}
            className="h-8 px-2.5 text-xs font-medium rounded-md border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-900 text-stone-700 dark:text-stone-200 hover:bg-stone-100 dark:hover:bg-stone-800 transition-colors"
          >
            Download
          </button>
        )}
      </div>

      {/* Terminal Body */}
      <div className="always-dark bg-stone-950 text-stone-100 font-mono text-xs max-h-[560px] overflow-y-auto">
        {rawMode && rawText !== undefined ? (
          <pre
            className={`p-4 text-xs font-mono text-stone-200 overflow-x-auto ${
              wrap ? 'whitespace-pre-wrap break-words' : 'whitespace-pre'
            }`}
          >
            {rawText || emptyMessage}
          </pre>
        ) : filtered.length === 0 ? (
          <div className="p-6 text-xs text-stone-400 text-center">{emptyMessage}</div>
        ) : (
          <div className="divide-y divide-stone-800/80">
            {filtered.map((entry, idx) => {
              const isCollapsible =
                entry.kind === 'reasoning' || entry.kind === 'tool_call' || entry.kind === 'tool_result';
              const defaultOpen = entry.kind !== 'reasoning';
              const isOpen = expanded[idx] ?? defaultOpen;
              const effectiveLevel =
                entry.kind === 'provider_error' || (entry.kind === 'tool_result' && entry.level === 'error')
                  ? 'error'
                  : entry.level;
              const levelStyle = getLevelStyle(effectiveLevel);

              return (
                <div
                  key={idx}
                  id={`log-entry-${idx}`}
                  data-log-kind={entry.kind}
                  data-log-level={entry.level}
                  className={`px-3 py-2 flex flex-col gap-1 ${levelStyle.row} ${levelStyle.text} ${
                    entry.kind === 'final' ? 'bg-teal-950/30' : ''
                  }`}
                >
                  <div className="flex items-center gap-2 flex-wrap text-xs">
                    {entry.ts && (
                      <span className="font-mono text-stone-400" title={entry.ts}>
                        {entry.ts}
                      </span>
                    )}
                    <span className={`px-1.5 py-0.5 rounded font-medium text-[11px] leading-none ${levelStyle.badge}`}>
                      {entry.level}
                    </span>
                    <span className="font-mono font-semibold uppercase tracking-wide text-stone-300">
                      {entry.kind}
                    </span>
                    {entry.tool && (
                      <span className="font-mono px-1.5 py-0.5 rounded bg-sky-950/80 text-sky-300 border border-sky-800/50">
                        {entry.tool}
                      </span>
                    )}
                    {mode === 'control' && entry.job_id && (
                      <button
                        type="button"
                        onClick={() => onJobClick?.(entry.job_id)}
                        className="font-mono px-1.5 py-0.5 rounded text-xs underline text-stone-200 hover:text-white"
                        style={{
                          backgroundColor: `hsla(${jobHue(entry.job_id)}, 70%, 50%, 0.22)`,
                        }}
                      >
                        {entry.job_id}
                      </button>
                    )}
                    {isCollapsible && (
                      <button
                        type="button"
                        onClick={() => toggleExpand(idx)}
                        className="ml-auto text-xs underline text-stone-400 hover:text-stone-200"
                      >
                        {isOpen ? 'Collapse' : 'Expand'}
                      </button>
                    )}
                    <button
                      type="button"
                      onClick={() => navigator.clipboard?.writeText(entry.text)}
                      className={`${isCollapsible ? '' : 'ml-auto'} text-xs text-stone-400 hover:text-stone-100 transition-colors`}
                      title="Copy entry"
                    >
                      Copy
                    </button>
                  </div>
                  {(!isCollapsible || isOpen) && (
                    <div
                      className={`font-mono text-xs leading-relaxed ${levelStyle.text} ${
                        entry.kind === 'reasoning' ? 'italic' : ''
                      } ${wrap ? 'whitespace-pre-wrap break-words' : 'whitespace-pre overflow-x-auto'}`}
                    >
                      {highlightText(entry.text, search)}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
};
