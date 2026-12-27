import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import type { AgentSession, Job } from '../api/client';
import type { LogSourceOption } from '../utils/logTypes';
import { jobsById, linkRun } from '../utils/parseLogLine';
import { useLogFeed, type OpenStreams } from '../hooks/useLogFeed';
import {
  type LogFilters,
  type LogViewState,
  parseLogViewState,
  logViewStateToParams,
  filterLogLines,
  TIME_RANGE_SECONDS,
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
  'max',
];

export type { OpenStreams } from '../hooks/useLogFeed';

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
  const { filters, previous, container, maxLines } = view;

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

  // The container and its predecessor belong to a single control-plane pod.
  const singleControl =
    selectedSources.length === 1 && selectedSources[0].group === 'control'
      ? selectedSources[0]
      : undefined;
  const containers = singleControl?.containers ?? [];
  const canPrevious = (singleControl?.restarts ?? 0) > 0;

  const feed = useLogFeed(
    selectedSources,
    { live: !previous, previous, container, sinceSeconds, maxLines },
    openStreams,
  );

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
  const lines = useMemo(() => feed.lines.map((l) => linkRun(l, jobsMap, sessions)), [feed.lines, jobsMap, sessions]);
  const present = useMemo(() => {
    const names = (of: (l: (typeof lines)[number]) => string | undefined) =>
      [...new Set(lines.map(of).filter((n): n is string => !!n))].sort();
    return { objects: names((l) => l.object), jobs: names((l) => l.job?.name), sessions: names((l) => l.session?.name) };
  }, [lines]);
  const matching = useMemo(
    () =>
      filterLogLines(lines, filters)
        .slice(-maxLines)
        // A view of one agent needs no agent name in every line.
        .map((l) => (sources.length > 1 ? l : { ...l, agent: undefined })),
    [lines, filters, maxLines, sources.length],
  );

  const applyFilters = useCallback((f: LogFilters, n: number) => setView((v) => ({ ...v, filters: f, maxLines: n })), []);
  const setPrevious = useCallback((b: boolean) => setView((v) => ({ ...v, previous: b })), []);
  const setContainer = useCallback((c: string) => setView((v) => ({ ...v, container: c })), []);

  return (
    <div className="flex h-full min-h-0 flex-col gap-3">
      <LogFilterBar
        sources={sources}
        filters={filters}
        maxLines={maxLines}
        onApply={applyFilters}
        previous={previous}
        onPreviousChange={setPrevious}
        canPrevious={canPrevious}
        containers={containers}
        container={container}
        onContainerChange={setContainer}
        present={present}
        shown={matching.length}
        loaded={feed.lines.length}
      />
      {feed.warnings.length > 0 && (
        <div className="rounded-xl border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-700 dark:border-amber-900 dark:bg-amber-950/40 dark:text-amber-300">
          {feed.warnings.map((w) => (
            <div key={w}>{w}</div>
          ))}
        </div>
      )}
      {/* On a phone the open filters fill the screen: the log keeps its height and the page scrolls. */}
      <div className="min-h-0 flex-1 max-sm:h-[60dvh] max-sm:flex-none">
        <LogScreen
          lines={matching}
          emptyMessage={
            feed.lines.length > 0
              ? 'No lines match the filter.'
              : feed.stopped || previous
                ? 'No log lines.'
                : 'Waiting for log lines...'
          }
          follow={feed.following}
          newLines={feed.newLines}
          stopped={feed.stopped}
          onFollowChange={(on) => (on ? feed.resume() : feed.pause())}
          onClear={feed.clear}
          onJobLink={onJobLink}
          onSessionLink={onSessionLink}
        />
      </div>
    </div>
  );
};

export default LogScreenView;
