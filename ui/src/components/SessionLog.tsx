import React, { useEffect, useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import api, { retryUnlessClientError } from '../api/client';
import type { LogLine } from '../utils/logTypes';
import { LogScreen } from './LogScreen';

const TAIL_LINES = 1000;

/** One structured event of the session log feed, decoded from a JSON line. */
interface SessionLogEvent {
  time?: string;
  level?: string;
  component?: string;
  event?: string;
  session?: string;
  message?: string;
  [extra: string]: unknown;
}

// Fields shown inside the message carry no extra annotation.
const EVENT_FIELDS = new Set(['time', 'level', 'component', 'event', 'session', 'message']);

/**
 * Turns one line of the session log feed into a readable row. A line that is a
 * JSON event object becomes "<timestamp> <EVENT> <message> extra=value ...";
 * any other line is shown as it is.
 */
export function formatLogEvent(raw: string): string {
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return raw;
  }
  if (!parsed || typeof parsed !== 'object') return raw;
  const ev = parsed as SessionLogEvent;
  if (typeof ev.event !== 'string') return raw;

  const extras = Object.keys(ev)
    .filter((k) => !EVENT_FIELDS.has(k) && ev[k] !== null)
    .map((k) => {
      const v = ev[k];
      const text = v === null || v === undefined ? '' : typeof v === 'object' ? JSON.stringify(v) : String(v);
      return `${k}=${text}`;
    });
  const parts: string[] = [];
  if (ev.time) parts.push(ev.time);
  if (ev.event) parts.push(ev.event.replace(/[_-]+/g, ' ').toUpperCase());
  if (ev.message) parts.push(ev.message);
  if (extras.length) parts.push(extras.join(' '));
  return parts.join('  ');
}

/**
 * Joins a fresh tail of the log to the lines that are shown: a line keeps its
 * id while it is part of the tail, so the screen only writes what is new.
 */
export function mergeTail(shown: LogLine[], tail: string[]): LogLine[] {
  let skip = 0;
  while (
    skip < shown.length &&
    (shown.length - skip > tail.length || shown.slice(skip).some((line, i) => line.text !== tail[i]))
  ) {
    skip++;
  }
  const kept = shown.slice(skip);
  const next = shown.length ? Number(shown[shown.length - 1].id) + 1 : 1;
  return [
    ...kept,
    ...tail.slice(kept.length).map((text, i): LogLine => ({ id: String(next + i), level: 'info', text })),
  ];
}

/** The output of a session on the log screen. */
export default function SessionLog({ namespace, name }: { namespace: string; name: string }) {
  const { data, error, isLoading } = useQuery({
    queryKey: ['agentsession-log', namespace, name],
    queryFn: () => api.getAgentSessionLog(namespace, name, TAIL_LINES),
    refetchInterval: 3000,
    retry: retryUnlessClientError,
  });
  const [lines, setLines] = useState<LogLine[]>([]);
  const [paused, setPaused] = useState<LogLine[] | null>(null);
  const [clearedTo, setClearedTo] = useState(0);

  useEffect(() => {
    if (data === undefined) return;
    const text = data.replace(/\r/g, '').replace(/\n$/, '');
    const rows = text ? text.split('\n').map(formatLogEvent) : [];
    setLines((shown) => mergeTail(shown, rows));
  }, [data]);

  const last = (list: LogLine[]) => (list.length ? Number(list[list.length - 1].id) : 0);
  const visible = useMemo(() => (paused ?? lines).filter((l) => Number(l.id) > clearedTo), [paused, lines, clearedTo]);

  return (
    <div className="h-[60dvh] min-h-[320px]" data-testid="session-log">
      <LogScreen
        plain
        lines={visible}
        follow={paused === null}
        newLines={paused ? lines.filter((l) => Number(l.id) > last(paused)).length : 0}
        onFollowChange={(follow) => setPaused(follow ? null : lines)}
        onClear={() => setClearedTo(last(paused ?? lines))}
        emptyMessage={error ? (error as Error).message : isLoading ? 'Loading' : 'No output available.'}
      />
    </div>
  );
}
