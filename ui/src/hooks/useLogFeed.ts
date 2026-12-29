// Copyright Contributors to the kubeadp project

import { useCallback, useEffect, useReducer, useRef, useState } from 'react';
import { parseLogLine, isStructuredLogLine, LEVEL_ORDER, sortLogLines } from '../utils/parseLogLine';
import type { LogLine, LogSourceOption } from '../utils/logTypes';
import type { LogStreamOptions } from '../utils/logStreams';

/** Lines that arrive within this time cost one update of the screen. */
const FLUSH_MS = 250;

/**
 * Open a log stream for each of the given sources, calling onLine for every
 * raw line. Returns a function that closes all the streams.
 */
export type OpenStreams = (
  sources: LogSourceOption[],
  opts: LogStreamOptions,
  onLine: (source: LogSourceOption, raw: string) => void,
  onWarning?: (msg: string, allStopped?: boolean) => void,
) => () => void;

export interface LogFeedState {
  /** The newest lines, oldest first; at most `max` of each level. */
  lines: LogLine[];
  /** How many lines arrived since the streams were opened. */
  received: number;
  /** What the reader sees while paused; null while following. */
  paused: { lines: LogLine[]; received: number } | null;
}

export type LogFeedAction =
  | { type: 'open' }
  | { type: 'lines'; lines: LogLine[]; max: number }
  | { type: 'pause' }
  | { type: 'resume' }
  | { type: 'clear' };

export const EMPTY_FEED: LogFeedState = { lines: [], received: 0, paused: null };

/**
 * Keeps the newest `max` lines of every level. A burst of debug lines so never
 * pushes the warnings out, and the memory stays bounded.
 */
export function trimLines(lines: LogLine[], max: number): LogLine[] {
  if (lines.length <= max) return lines;
  const left: Record<string, number> = {};
  const keep: LogLine[] = [];
  for (let i = lines.length - 1; i >= 0; i--) {
    const level = lines[i].level in LEVEL_ORDER ? lines[i].level : 'info';
    left[level] = (left[level] ?? max) - 1;
    if (left[level] >= 0) keep.push(lines[i]);
  }
  return keep.reverse();
}

/**
 * The feed of the log screen. Pausing freezes what the reader sees: lines keep
 * arriving in the background and are counted, but nothing on the screen moves.
 */
export function logFeedReducer(state: LogFeedState, action: LogFeedAction): LogFeedState {
  switch (action.type) {
    case 'open':
      return EMPTY_FEED;
    case 'lines':
      return {
        ...state,
        lines: trimLines(sortLogLines([...state.lines, ...action.lines]), action.max),
        received: state.received + action.lines.length,
      };
    case 'pause':
      return state.paused ? state : { ...state, paused: { lines: state.lines, received: state.received } };
    case 'resume':
      return state.paused ? { ...state, paused: null } : state;
    case 'clear':
      return { ...state, lines: [], paused: state.paused && { lines: [], received: state.received } };
  }
}

export interface LogFeed {
  /** The lines to show: live while following, frozen while paused. */
  lines: LogLine[];
  following: boolean;
  /** Lines that arrived since the pause. */
  newLines: number;
  warnings: string[];
  /** Every live stream has ended and is not reopened. */
  stopped: boolean;
  pause: () => void;
  resume: () => void;
  clear: () => void;
}

export function useLogFeed(sources: LogSourceOption[], options: LogStreamOptions, openStreams: OpenStreams): LogFeed {
  const [state, dispatch] = useReducer(logFeedReducer, EMPTY_FEED);
  const [warnings, setWarnings] = useState<string[]>([]);
  const [stopped, setStopped] = useState(false);
  const openStreamsRef = useRef(openStreams);
  openStreamsRef.current = openStreams;

  // Other sources or options are another log: the streams open anew.
  const key = JSON.stringify([sources.map((s) => s.id), options]);

  useEffect(() => {
    dispatch({ type: 'open' });
    setWarnings([]);
    setStopped(false);
    if (sources.length === 0) return;

    let nextId = 0;
    let pending: LogLine[] = [];
    let timer: ReturnType<typeof setTimeout> | undefined;
    // Time and level of the last entry per source: a plain line (a stack
    // trace) stays with the entry that started it.
    const last = new Map<string, { time?: string; level: string }>();

    const flush = () => {
      timer = undefined;
      dispatch({ type: 'lines', lines: pending, max: options.maxLines });
      pending = [];
    };

    const close = openStreamsRef.current(
      sources,
      options,
      (source, raw) => {
        const line = parseLogLine(raw, String(nextId++));
        if (source.agent) line.agent = source.agent;
        const before = last.get(source.id);
        if (!isStructuredLogLine(raw)) {
          if (before) Object.assign(line, before);
        } else if (line.time || before) {
          last.set(source.id, { time: line.time || before?.time, level: line.level });
        }
        pending.push(line);
        timer ??= setTimeout(flush, FLUSH_MS);
      },
      (message, allStopped) => {
        setWarnings((prev) => (prev.includes(message) ? prev : [...prev, message]));
        if (allStopped) setStopped(true);
      },
    );
    return () => {
      clearTimeout(timer);
      close();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key]);

  return {
    lines: state.paused?.lines ?? state.lines,
    following: !state.paused,
    newLines: state.paused ? state.received - state.paused.received : 0,
    warnings,
    stopped,
    pause: useCallback(() => dispatch({ type: 'pause' }), []),
    resume: useCallback(() => dispatch({ type: 'resume' }), []),
    clear: useCallback(() => dispatch({ type: 'clear' }), []),
  };
}
