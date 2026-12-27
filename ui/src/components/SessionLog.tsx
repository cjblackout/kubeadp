import React, { useEffect, useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import api, { retryUnlessClientError } from '../api/client';
import type { LogLine } from '../utils/logTypes';
import { LogScreen } from './LogScreen';

const TAIL_LINES = 1000;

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
    setLines((shown) => mergeTail(shown, text ? text.split('\n') : []));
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
