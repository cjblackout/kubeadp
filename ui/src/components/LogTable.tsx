import React, { useMemo, useState } from 'react';
import { DisplayName } from './DisplayName';

// A parsed control-plane log line, as shown in the dense log table. Shared by
// the system Logs page and, later, the agent Logs tab.
export interface LogLine {
  /** Stable identity for the row. */
  id: string;
  /** Raw timestamp (RFC 3339) when the line carried one. */
  time?: string;
  /** Normalised level: debug, info, warn or error. */
  level: string;
  /** Logger name of the component that wrote the line. */
  component?: string;
  /** Object the line is about, as namespace/name when present. */
  object?: string;
  /** The message. */
  text: string;
  /** Any other structured fields, shown when the row is opened. */
  fields?: Record<string, unknown>;
  // Agent sources (agent control-plane log entries shown on the Logs page).
  /** Agent name, shown in its own column. */
  agent?: string;
  /** Job the line belongs to, linked from the Object cell. */
  job?: { namespace: string; name: string; displayName?: string };
  /** Session the line belongs to, linked from the Object cell. */
  session?: { namespace: string; name: string; displayName?: string; agentRef?: string };
}

export interface LogTableProps {
  lines: LogLine[];
  /** Show an Agent column (used for agent sources). */
  showAgentColumn?: boolean;
  /** Optional header label for the Object column (default: "Object"). */
  objectColumnLabel?: string;
  /** Optional header label for the Text column (default: "Text"). */
  textColumnLabel?: string;
  onJobLink?: (job: { namespace: string; name: string; displayName?: string }) => void;
  onSessionLink?: (session: { namespace: string; name: string; displayName?: string; agentRef?: string }) => void;
}

const LEVEL_BADGE: Record<string, string> = {
  debug: 'bg-slate-100 text-slate-600 dark:bg-slate-800 dark:text-slate-300',
  info: 'bg-sky-50 text-sky-700 dark:bg-sky-950 dark:text-sky-300',
  warn: 'bg-amber-50 text-amber-700 dark:bg-amber-950 dark:text-amber-300',
  error: 'bg-rose-50 text-rose-700 dark:bg-rose-950 dark:text-rose-300',
};

function levelBadge(level?: string): string {
  const key = (level || 'info').toLowerCase();
  return LEVEL_BADGE[key] ?? LEVEL_BADGE.info;
}

function formatLogTime(ts?: string): string {
  if (!ts) return '';
  const d = new Date(ts);
  if (Number.isNaN(d.getTime())) return ts;
  const hms = d.toLocaleTimeString('en-GB', { hour12: false });
  return `${hms}.${String(d.getMilliseconds()).padStart(3, '0')}`;
}

function cellValue(value: unknown): string {
  if (value === null || value === undefined) return '';
  if (typeof value === 'object') return JSON.stringify(value);
  return String(value);
}

export const LogTable: React.FC<LogTableProps> = ({
  lines,
  showAgentColumn = false,
  objectColumnLabel = 'Object',
  textColumnLabel = 'Text',
  onJobLink,
  onSessionLink,
}) => {
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});

  const toggle = (id: string) =>
    setExpanded((prev) => ({ ...prev, [id]: !prev[id] }));

  const columnCount = showAgentColumn ? 6 : 5;

  const empty = useMemo(() => lines.length === 0, [lines.length]);

  if (empty) {
    return (
      <div className="rounded-xl border border-stone-200 bg-white p-6 text-center text-sm text-stone-400">
        No log lines.
      </div>
    );
  }

  return (
    <div className="overflow-x-auto rounded-xl border border-stone-200 bg-white">
      <table className="w-full border-collapse text-xs" data-testid="log-table">
        <thead>
          <tr className="border-b border-stone-200 bg-stone-50 text-left text-[11px] font-semibold text-stone-500">
            <th scope="col" className="px-3 py-2 whitespace-nowrap">Time</th>
            {showAgentColumn && <th scope="col" className="px-3 py-2 whitespace-nowrap">Agent</th>}
            <th scope="col" className="px-3 py-2 whitespace-nowrap">Level</th>
            <th scope="col" className="px-3 py-2 whitespace-nowrap">Component</th>
            <th scope="col" className="px-3 py-2 whitespace-nowrap">{objectColumnLabel}</th>
            <th scope="col" className="px-3 py-2 whitespace-nowrap">{textColumnLabel}</th>
          </tr>
        </thead>
        <tbody>
          {lines.map((line) => {
            const isOpen = !!expanded[line.id];
            const hasFields = !!line.fields && Object.keys(line.fields).length > 0;
            return (
              <React.Fragment key={line.id}>
                <tr
                  data-log-level={line.level}
                  onClick={() => toggle(line.id)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' || e.key === ' ') {
                      e.preventDefault();
                      toggle(line.id);
                    }
                  }}
                  tabIndex={0}
                  role="button"
                  aria-expanded={isOpen}
                  className="cursor-pointer border-b border-stone-100 transition-colors hover:bg-stone-50 focus:outline-none focus:ring-1 focus:ring-inset focus:ring-primary-500/40"
                >
                  <td className="px-3 py-1.5 font-mono whitespace-nowrap text-stone-500" title={line.time}>
                    {formatLogTime(line.time)}
                  </td>
                  {showAgentColumn && (
                    <td className="px-3 py-1.5 font-mono whitespace-nowrap text-stone-600">
                      {line.agent ?? ''}
                    </td>
                  )}
                  <td className="px-3 py-1.5 whitespace-nowrap">
                    <span className={`px-1.5 py-0.5 rounded font-medium text-[11px] leading-none ${levelBadge(line.level)}`}>
                      {line.level}
                    </span>
                  </td>
                  <td className="px-3 py-1.5 font-mono whitespace-nowrap text-stone-600">
                    {line.component ?? ''}
                  </td>
                  <td className="px-3 py-1.5 font-mono whitespace-nowrap text-stone-600">
                    {line.job && onJobLink ? (
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation();
                          onJobLink(line.job!);
                        }}
                        className="text-primary-600 hover:text-primary-700 underline"
                      >
                        <DisplayName name={line.job.name} displayName={line.job.displayName} />
                      </button>
                    ) : line.session && onSessionLink ? (
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation();
                          onSessionLink(line.session!);
                        }}
                        className="text-primary-600 hover:text-primary-700 underline"
                      >
                        <DisplayName name={line.session.name} displayName={line.session.displayName} />
                      </button>
                    ) : (
                      line.object ?? ''
                    )}
                  </td>
                  <td className="px-3 py-1.5 text-stone-800">
                    <div className="max-w-md truncate" title={line.text}>
                      {line.text}
                    </div>
                  </td>
                </tr>
                {isOpen && (
                  <tr className="border-b border-stone-100 bg-stone-50/60">
                    <td colSpan={columnCount} className="px-4 py-2">
                      {hasFields ? (
                        <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 font-mono text-[11px]">
                          {Object.entries(line.fields!).map(([k, v]) => (
                            <React.Fragment key={k}>
                              <dt className="text-stone-400">{k}</dt>
                              <dd className="text-stone-700 break-all">{cellValue(v)}</dd>
                            </React.Fragment>
                          ))}
                        </dl>
                      ) : (
                        <p className="font-mono text-[11px] text-stone-400">No additional fields.</p>
                      )}
                    </td>
                  </tr>
                )}
              </React.Fragment>
            );
          })}
        </tbody>
      </table>
    </div>
  );
};

export default LogTable;
