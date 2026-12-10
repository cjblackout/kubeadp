import React, { useMemo, useState } from 'react';
import type { LogEntry, LogKind, LogLevel } from '../api/client';

export interface LogViewProps {
  entries: LogEntry[];
  rawText?: string;
  mode?: 'transcript' | 'control';
  onJobClick?: (jobId: string) => void;
  followTail?: boolean;
  onToggleFollow?: () => void;
  onDownload?: () => void;
  emptyMessage?: string;
}

const KIND_COLOR: Record<LogKind, string> = {
  prompt: 'var(--log-prompt)',
  assistant: 'var(--log-assistant)',
  reasoning: 'var(--log-reasoning)',
  tool_call: 'var(--log-tool-call)',
  tool_result: 'var(--log-tool-result-ok)',
  final: 'var(--log-final)',
  banner: 'var(--log-banner)',
  sandbox: 'var(--log-sandbox)',
  provider_error: 'var(--log-provider-error)',
  quota: 'var(--log-quota)',
  status: 'var(--log-status)',
  exit: 'var(--log-exit)',
  raw: 'var(--log-raw)',
};

const LEVEL_BADGE: Record<LogLevel, string> = {
  debug: 'bg-stone-200 text-stone-700 dark:bg-stone-700 dark:text-stone-200',
  info: 'bg-sky-100 text-sky-800 dark:bg-sky-900/50 dark:text-sky-200',
  warn: 'bg-amber-100 text-amber-800 dark:bg-amber-900/50 dark:text-amber-200',
  error: 'bg-red-100 text-red-800 dark:bg-red-900/50 dark:text-red-200',
};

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
        e.text.toLowerCase().includes(q) ||
        e.kind.toLowerCase().includes(q) ||
        (e.tool && e.tool.toLowerCase().includes(q)) ||
        e.job_id.toLowerCase().includes(q)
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
    <div className="flex flex-col border border-stone-200 rounded-lg overflow-hidden bg-white dark:bg-stone-900">
      {/* Sticky toolbar */}
      <div className="sticky top-0 z-10 flex flex-wrap items-center gap-2 p-2 border-b border-stone-200 bg-stone-50 dark:bg-stone-800">
        <input
          type="search"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          placeholder="Search logs..."
          aria-label="Search logs"
          className="flex-1 min-w-[160px] px-2.5 py-1 text-sm border border-stone-300 rounded"
        />
        <button
          type="button"
          onClick={jumpToNextError}
          disabled={errorIndices.length === 0}
          className="px-2.5 py-1 text-xs font-medium rounded border border-stone-300 disabled:opacity-40"
        >
          Next error ({errorIndices.length})
        </button>
        <button
          type="button"
          onClick={() => setWrap((w) => !w)}
          className="px-2.5 py-1 text-xs font-medium rounded border border-stone-300"
        >
          {wrap ? 'No wrap' : 'Wrap'}
        </button>
        {onToggleFollow && (
          <button
            type="button"
            onClick={onToggleFollow}
            className={`px-2.5 py-1 text-xs font-medium rounded border ${
              followTail ? 'border-sky-500 text-sky-700 dark:text-sky-300' : 'border-stone-300'
            }`}
          >
            {followTail ? 'Pause tail' : 'Follow tail'}
          </button>
        )}
        {rawText !== undefined && (
          <button
            type="button"
            onClick={() => setRawMode((r) => !r)}
            className="px-2.5 py-1 text-xs font-medium rounded border border-stone-300"
          >
            {rawMode ? 'Structured' : 'Raw'}
          </button>
        )}
        {onDownload && (
          <button
            type="button"
            onClick={onDownload}
            className="px-2.5 py-1 text-xs font-medium rounded border border-stone-300"
          >
            Download
          </button>
        )}
      </div>

      {/* Body */}
      {rawMode && rawText !== undefined ? (
        <pre
          className={`p-3 text-xs font-mono overflow-x-auto ${
            wrap ? 'whitespace-pre-wrap break-words' : 'whitespace-pre'
          }`}
        >
          {rawText || emptyMessage}
        </pre>
      ) : filtered.length === 0 ? (
        <div className="p-6 text-sm text-stone-500 text-center">{emptyMessage}</div>
      ) : (
        <div className="divide-y divide-stone-100 dark:divide-stone-800">
          {filtered.map((entry, idx) => {
            const isCollapsible =
              entry.kind === 'reasoning' || entry.kind === 'tool_call' || entry.kind === 'tool_result';
            const defaultOpen = entry.kind !== 'reasoning';
            const isOpen = expanded[idx] ?? defaultOpen;
            const color =
              entry.kind === 'tool_result' && entry.level === 'error'
                ? 'var(--log-tool-result-err)'
                : KIND_COLOR[entry.kind];

            return (
              <div
                key={idx}
                id={`log-entry-${idx}`}
                data-log-kind={entry.kind}
                className={`px-3 py-2 text-sm flex flex-col gap-1 ${
                  entry.kind === 'final' ? 'bg-teal-50/40 dark:bg-teal-950/20' : ''
                }`}
                style={{ color }}
              >
                <div className="flex items-center gap-2 flex-wrap text-xs">
                  {entry.ts && (
                    <span className="font-mono text-stone-400" title={entry.ts}>
                      {entry.ts}
                    </span>
                  )}
                  <span className={`px-1.5 py-0.5 rounded font-medium ${LEVEL_BADGE[entry.level]}`}>
                    {entry.level}
                  </span>
                  <span className="font-mono font-semibold uppercase tracking-wide">{entry.kind}</span>
                  {entry.tool && (
                    <span className="font-mono px-1.5 py-0.5 rounded bg-sky-50 dark:bg-sky-950/40">
                      {entry.tool}
                    </span>
                  )}
                  {mode === 'control' && entry.job_id && (
                    <button
                      type="button"
                      onClick={() => onJobClick?.(entry.job_id)}
                      className="font-mono px-1.5 py-0.5 rounded text-xs underline"
                      style={{
                        backgroundColor: `hsla(${jobHue(entry.job_id)}, 70%, 50%, 0.12)`,
                      }}
                    >
                      {entry.job_id}
                    </button>
                  )}
                  {isCollapsible && (
                    <button
                      type="button"
                      onClick={() => toggleExpand(idx)}
                      className="ml-auto text-xs underline opacity-80"
                    >
                      {isOpen ? 'Collapse' : 'Expand'}
                    </button>
                  )}
                  <button
                    type="button"
                    onClick={() => navigator.clipboard?.writeText(entry.text)}
                    className={`${isCollapsible ? '' : 'ml-auto'} text-xs opacity-60 hover:opacity-100`}
                    title="Copy entry"
                  >
                    Copy
                  </button>
                </div>
                {(!isCollapsible || isOpen) && (
                  <div
                    className={`font-mono text-xs leading-relaxed ${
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
  );
};
