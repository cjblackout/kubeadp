import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import type { AgentSession, Job } from '../api/client';
import type { LogLine, LogSourceOption } from '../utils/logTypes';
import { parseLogLine, jobsById, linkRun, isStructuredLogLine, sortLogLines } from '../utils/parseLogLine';
import type { LogStreamOptions } from '../utils/logStreams';
import {
  type LogFilters,
  type LogViewState,
  parseLogViewState,
  logViewStateToParams,
  filterLogLines,
  TIME_RANGE_SECONDS,
  DEFAULT_FILTERS,
} from '../utils/logFilters';
import { LogFilterBar } from './LogFilterBar';
import { LogScreen } from './LogScreen';

// The log-specific URL query keys managed by this view (other params are kept).
const LOG_PARAM_KEYS = [
  'src',
  'level',
  'object',
  'job',
  'session',
  'range',
  'text',
  're',
  'fkey',
  'fval',
  'prev',
  'container',
];

const MAX_LINES = 5000;

// The stream options are defined in utils/logStreams (the shared opener).
export type { LogStreamOptions } from '../utils/logStreams';

/**
 * Open a log stream for each of the given sources, calling onLine for every
 * raw line (tagged with its source, so the view can carry over the time and
 * level of the preceding line of that source). Returns a function that
 * closes all the streams.
 */
export type OpenStreams = (
  sources: LogSourceOption[],
  opts: LogStreamOptions,
  onLine: (source: LogSourceOption, raw: string) => void,
  onWarning?: (msg: string, allStopped?: boolean) => void,
) => () => void;

export interface LogScreenViewProps {
  namespace: string;
  /** The selectable sources (control-plane pods and/or agents). */
  sources: LogSourceOption[];
  /** Opens the streams for the selected sources. */
  openStreams: OpenStreams;
  /** Jobs in the namespace, to link job objects. */
  jobs?: Job[];
  /** Sessions in the namespace, to link session objects. */
  onJobLink?: (job: { namespace: string; name: string; displayName?: string }) => void;
  onSessionLink?: (session: { namespace: string; name: string; displayName?: string; agentRef?: string }) => void;
  sessions?: AgentSession[];
}

export const LogScreenView: React.FC<LogScreenViewProps> = ({
  namespace,
  sources,
  openStreams,
  jobs = [],
  sessions = [],
  onJobLink,
  onSessionLink,
}) => {
  const [searchParams, setSearchParams] = useSearchParams();
  const [view, setView] = useState<LogViewState>(() => parseLogViewState(searchParams));
  const [follow, setFollow] = useState(true);
  const [warnings, setWarnings] = useState<string[]>([]);
  const [stopped, setStopped] = useState(false);
  const [lines, setLines] = useState<LogLine[]>([]);
  const idRef = useRef(0);
  // Lines delivered since the last flush; merged into state in one update so
  // a burst of lines costs one render, not one per line.
  const pendingRef = useRef<LogLine[]>([]);
  const flushTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const flushGenRef = useRef(0);
  // Last known time and level per source, so plain-text lines can stay with
  // the entry that started them.
  const lastBySourceRef = useRef(new Map<string, { time?: string; level: string }>());
  const openStreamsRef = useRef(openStreams);
  openStreamsRef.current = openStreams;

  const { filters, previous, container } = view;

  // The selected sources: the filtered ones, or the default — all control-plane
  // sources when there are any, otherwise every available source (a single
  // agent on the agent Logs tab).
  const selectedSources = useMemo(() => {
    if (filters.sources.length) {
      return filters.sources
        .map((id) => sources.find((s) => s.id === id))
        .filter((s): s is LogSourceOption => !!s);
    }
    const control = sources.filter((s) => s.group === 'control');
    return control.length ? control : sources;
  }, [filters.sources, sources]);

  const sinceSeconds =
    filters.timeRange !== 'all' ? TIME_RANGE_SECONDS[filters.timeRange] : undefined;

  const live = !previous;

  // Reset the container when the selected sources change away from a single
  // control-plane source (the container is only meaningful there).
  const singleControl =
    selectedSources.length === 1 && selectedSources[0].group === 'control'
      ? selectedSources[0]
      : undefined;
  const containers = singleControl?.containers ?? [];
  const canPrevious = (singleControl?.restarts ?? 0) > 0;

  // The stream identity: reopen (and reset the lines) when it changes.
  const streamKey = [
    selectedSources.map((s) => s.id).join(','),
    String(live),
    String(previous),
    container,
    String(sinceSeconds ?? 'all'),
  ].join('|');

  // Open the streams for the current selection.
  useEffect(() => {
    idRef.current = 0;
    pendingRef.current = [];
    lastBySourceRef.current = new Map();
    setLines([]);
    setWarnings([]);
    setStopped(false);
    if (selectedSources.length === 0) return;
    const gen = ++flushGenRef.current;

    const flush = () => {
      if (flushGenRef.current !== gen) return;
      flushTimerRef.current = null;
      const pending = pendingRef.current;
      pendingRef.current = [];
      if (pending.length === 0) return;
      setLines((prev) => {
        // One stable time order across all sources; lines without a time
        // stay at the front, in arrival order.
        const next = [...prev, ...pending];
        sortLogLines(next);
        return next.length > MAX_LINES ? next.slice(next.length - MAX_LINES) : next;
      });
    };

    const close = openStreamsRef.current(
      selectedSources,
      { live, previous, container, sinceSeconds },
      (source, raw) => {
        const id = String(idRef.current++);
        const line = parseLogLine(raw, id);
        // A view of one agent needs no agent name in every line.
        if (source.agent && sources.length > 1) line.agent = source.agent;
        const last = lastBySourceRef.current.get(source.id);
        if (!isStructuredLogLine(raw)) {
          if (last) {
            line.time = last.time;
            line.level = last.level;
          }
        } else if (line.time) {
          lastBySourceRef.current.set(source.id, { time: line.time, level: line.level });
        } else if (last) {
          lastBySourceRef.current.set(source.id, { time: last.time, level: line.level });
        }
        pendingRef.current.push(line);
        if (!flushTimerRef.current) flushTimerRef.current = setTimeout(flush, 100);
      },
      (msg, allStopped) => {
        setWarnings((prev) => (prev.includes(msg) ? prev : [...prev, msg]));
        if (allStopped) setStopped(true);
      },
    );
    return () => {
      flushGenRef.current++;
      if (flushTimerRef.current) {
        clearTimeout(flushTimerRef.current);
        flushTimerRef.current = null;
      }
      close();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [streamKey]);

  // Keep the non-default view state in the URL (a link reopens the same view).
  useEffect(() => {
    setSearchParams(
      (prev) => {
        const next = new URLSearchParams(prev);
        for (const k of LOG_PARAM_KEYS) next.delete(k);
        for (const [k, v] of Object.entries(logViewStateToParams(view))) next.set(k, v);
        return next;
      },
      { replace: true },
    );
  }, [view, setSearchParams]);

  // Link job/session objects, then apply the filters.
  const jobsMap = useMemo(() => jobsById(jobs), [jobs]);
  const sessionsList = sessions;
  const filtered = useMemo(() => {
    const linked = lines.map((l) => linkRun(l, jobsMap, sessionsList));
    return filterLogLines(linked, filters);
  }, [lines, jobsMap, sessionsList, filters]);

  const setFilters = useCallback((f: LogFilters) => setView((v) => ({ ...v, filters: f })), []);
  const setPrevious = useCallback((b: boolean) => setView((v) => ({ ...v, previous: b })), []);
  const setContainer = useCallback((c: string) => setView((v) => ({ ...v, container: c })), []);

  return (
    <div className="flex h-full min-h-0 flex-col gap-3">
      <LogFilterBar
        sources={sources}
        filters={filters}
        onFiltersChange={setFilters}
        follow={follow}
        onFollowChange={setFollow}
        previous={previous}
        onPreviousChange={setPrevious}
        canPrevious={canPrevious}
        containers={containers}
        container={container}
        onContainerChange={setContainer}
        shown={filtered.length}
        loaded={lines.length}
      />
      {warnings.length > 0 && (
        <div className="rounded-xl border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-700 dark:border-amber-900 dark:bg-amber-950/40 dark:text-amber-300">
          {warnings.map((w) => (
            <div key={w}>{w}</div>
          ))}
        </div>
      )}
      <div className="min-h-0 flex-1">
        <LogScreen
          lines={filtered}
          emptyMessage={
            lines.length > 0
              ? 'No lines match the filter.'
              : stopped || previous
                ? 'No log lines.'
                : 'Waiting for log lines...'
          }
          follow={follow}
          stopped={stopped}
          onUserScrollUp={() => setFollow(false)}
          onJumpToEnd={() => setFollow(true)}
          onJobLink={onJobLink}
          onSessionLink={onSessionLink}
        />
      </div>
    </div>
  );
};

export default LogScreenView;
