import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Terminal, type ILink, type ILinkProvider, type IDisposable } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import { SearchAddon } from '@xterm/addon-search';
import { WebglAddon } from '@xterm/addon-webgl';
import '@xterm/xterm/css/xterm.css';
import { lineSource, type LogLine } from '../utils/logTypes';
import { lineToText, formatLineTime } from '../utils/logFilters';
import { localDayKey } from '../utils/time';
import { TERMINAL_THEME } from '../utils/terminal';

// ANSI SGR fragments for the line columns.
const DIM = '\x1b[2m';
const BOLD = '\x1b[1m';
const RESET = '\x1b[0m';
const LEVEL_COLOR: Record<string, string> = {
  debug: '\x1b[90m', // bright black
  info: '\x1b[36m', // cyan
  warn: '\x1b[33m', // yellow
  error: '\x1b[31m', // red
};

interface LinkTarget {
  kind: 'job' | 'session';
  namespace: string;
  name: string;
  displayName?: string;
  agentRef?: string;
}

// The object text of a line, preferring the linked job/session name.
function objectText(line: LogLine): string {
  if (line.job) return line.job.displayName ?? line.job.name;
  if (line.session) return line.session.displayName ?? line.session.name;
  return line.object ?? '';
}

function linkTarget(line: LogLine): LinkTarget | null {
  if (line.job) return { kind: 'job', namespace: line.job.namespace, name: line.job.name, displayName: line.job.displayName };
  if (line.session)
    return {
      kind: 'session',
      namespace: line.session.namespace,
      name: line.session.name,
      displayName: line.session.displayName,
      agentRef: line.session.agentRef,
    };
  return null;
}

// Log text is foreign content: control characters could forge lines, move the
// cursor or send terminal commands. Line breaks and tabs become spaces, every
// other C0 and C1 control character is shown as a visible symbol.
export function plainLogText(text: string): string {
  return (
    text
      .replace(/[\r\n\t]+/g, ' ')
      // eslint-disable-next-line no-control-regex
      .replace(/[\u0000-\u001f\u007f-\u009f]/g, (c) =>
        c < ' ' ? String.fromCharCode(0x2400 + c.charCodeAt(0)) : '\ufffd',
      )
  );
}

// A dumped document must not fill the screen; Copy and Download keep it whole.
const MAX_SHOWN_CHARS = 1000;
function shorten(text: string): string {
  const rest = text.length - MAX_SHOWN_CHARS;
  return rest > 0 ? `${text.slice(0, MAX_SHOWN_CHARS)}… (${rest} more characters)` : text;
}

// Render one line as ANSI text: time, level, source, object, message, fields.
function renderLine(line: LogLine): string {
  const seg: string[] = [];
  seg.push(line.time ? `${DIM}${plainLogText(formatLineTime(line.time))}${RESET}` : '');
  seg.push(`${LEVEL_COLOR[line.level] ?? ''}${line.level.toUpperCase().padEnd(5)}${RESET}`);
  const source = lineSource(line);
  seg.push(source ? `${BOLD}${plainLogText(source)}${RESET}` : '');
  seg.push(plainLogText(objectText(line)));
  seg.push(plainLogText(shorten(line.text)));
  const fields = line.fields
    ? Object.entries(line.fields)
        .map(([k, v]) => `${k}=${v === null || v === undefined ? '' : typeof v === 'object' ? JSON.stringify(v) : String(v)}`)
        .join(' ')
    : '';
  if (fields) seg.push(`${DIM}${plainLogText(shorten(fields))}${RESET}`);
  return seg.filter((s) => s !== '').join('  ');
}

// A separator line that spans the terminal width, showing a calendar day.
function renderDaySeparator(day: string): string {
  return `${DIM}${'─'.repeat(8)} ${day} ${'─'.repeat(8)}${RESET}`;
}

function renderWithDayBreaks(prevDay: string | null, lines: LogLine[], plain: boolean): string[] {
  if (plain) return lines.map((l) => plainLogText(l.text));
  return buildDayBreakLines(prevDay, lines, renderLine, renderDaySeparator);
}
function buildDayBreakLines(
  prevDay: string | null,
  lines: LogLine[],
  lineRenderer: (line: LogLine) => string,
  separator: (day: string) => string,
): string[] {
  const out: string[] = [];
  let day = prevDay;
  for (const line of lines) {
    let nextDay: string | null = null;
    if (line.time) {
      const d = new Date(line.time);
      if (!Number.isNaN(d.getTime())) nextDay = localDayKey(d);
    }
    if (nextDay !== null && nextDay !== day) out.push(separator(nextDay));
    if (nextDay !== null) day = nextDay;
    out.push(lineRenderer(line));
  }
  return out;
}

// A link provider that turns job and session names into in-app links. The
// object is rendered on the first physical line of each entry, so the range is
// computed on that line (x and y are 1-based buffer positions).
class JobSessionLinkProvider implements ILinkProvider {
  private tokens = new Map<string, LinkTarget>();
  constructor(
    private term: Terminal,
    private onClick: (t: LinkTarget) => void,
  ) {}

  setTokens(tokens: Map<string, LinkTarget>): void {
    this.tokens = tokens;
  }

  provideLinks(bufferLineNumber: number, callback: (links: ILink[] | undefined) => void): void {
    const buffer = this.term.buffer.active;
    const line = buffer.getLine(bufferLineNumber - 1);
    if (!line) {
      callback(undefined);
      return;
    }
    const text = line.translateToString(true);
    const links: ILink[] = [];
    for (const [token, target] of this.tokens) {
      let from = 0;
      while (true) {
        const idx = text.indexOf(token, from);
        if (idx === -1) break;
        links.push({
          range: {
            start: { x: idx + 1, y: bufferLineNumber },
            end: { x: idx + token.length, y: bufferLineNumber },
          },
          text: token,
          activate: () => this.onClick(target),
        });
        from = idx + token.length;
      }
    }
    callback(links.length ? links : undefined);
  }
}

export interface LogScreenProps {
  /** Shown instead of a blank screen while there are no lines. */
  emptyMessage?: string;
  /** Every live stream has ended and is not reopened. */
  stopped?: boolean;
  /** The filtered lines to show, oldest first. */
  lines: LogLine[];
  /** Show the text only: the lines carry no time, level or source. */
  plain?: boolean;
  /** Follow the end of the log. While it is off the lines do not change. */
  follow: boolean;
  /** Lines that arrived since the pause. */
  newLines?: number;
  /** Called by the Follow button, by scrolling up, and by the button for new lines. */
  onFollowChange?: (follow: boolean) => void;
  /** Called by Clear, to drop the loaded lines. */
  onClear?: () => void;
  onJobLink?: (job: { namespace: string; name: string; displayName?: string }) => void;
  onSessionLink?: (session: { namespace: string; name: string; displayName?: string; agentRef?: string }) => void;
}

export const LogScreen: React.FC<LogScreenProps> = ({
  lines,
  plain = false,
  follow,
  stopped = false,
  emptyMessage,
  newLines = 0,
  onFollowChange,
  onClear,
  onJobLink,
  onSessionLink,
}) => {
  const containerRef = useRef<HTMLDivElement>(null);
  const termRef = useRef<Terminal | null>(null);
  const fitRef = useRef<FitAddon | null>(null);
  const searchRef = useRef<SearchAddon | null>(null);
  const providerRef = useRef<JobSessionLinkProvider | null>(null);
  const renderedIdsRef = useRef<string[]>([]);
  const tokenSigRef = useRef('');
  const programmaticRef = useRef(false);
  const followRef = useRef(follow);
  const [atEnd, setAtEnd] = useState(true);
  const [searchOpen, setSearchOpen] = useState(false);
  const [searchText, setSearchText] = useState('');
  const [noMatch, setNoMatch] = useState(false);
  const [copyState, setCopyState] = useState<'idle' | 'copied' | 'failed'>('idle');

  followRef.current = follow;
  const onFollowChangeRef = useRef(onFollowChange);
  onFollowChangeRef.current = onFollowChange;

  const isAtBottom = useCallback(() => {
    const term = termRef.current;
    if (!term) return true;
    const buf = term.buffer.active;
    return buf.viewportY + term.rows >= buf.length - 1;
  }, []);

  // Create the terminal once.
  useEffect(() => {
    const container = containerRef.current;
    if (!container) return;
    const term = new Terminal({
      disableStdin: true,
      cursorBlink: false,
      fontSize: 13,
      // More rows than lines: a long line takes several.
      scrollback: 20000,
      fontFamily: 'ui-monospace, "SF Mono", Menlo, Monaco, "Cascadia Mono", monospace',
      theme: TERMINAL_THEME,
    });
    const fitAddon = new FitAddon();
    term.loadAddon(fitAddon);
    const search = new SearchAddon();
    term.loadAddon(search);
    term.open(container);
    try {
      term.loadAddon(new WebglAddon());
    } catch {
      // fall back to the canvas renderer
    }
    fitAddon.fit();

    const provider = new JobSessionLinkProvider(term, (t) => {
      if (t.kind === 'job') onJobLink?.({ namespace: t.namespace, name: t.name, displayName: t.displayName });
      else onSessionLink?.({ namespace: t.namespace, name: t.name, displayName: t.displayName, agentRef: t.agentRef });
    });
    const linkDisposable = term.registerLinkProvider(provider);

    const onScroll = () => {
      if (programmaticRef.current) return;
      const end = isAtBottom();
      setAtEnd(end);
      if (!end && followRef.current) onFollowChangeRef.current?.(false);
    };
    const scrollDisposable = term.onScroll(onScroll);

    let ro: ResizeObserver | null = null;
    if (typeof ResizeObserver === 'function') {
      ro = new ResizeObserver(() => {
        try {
          fitAddon.fit();
        } catch {
          // container not visible yet
        }
      });
      ro.observe(container);
    }

    termRef.current = term;
    fitRef.current = fitAddon;
    searchRef.current = search;
    providerRef.current = provider;

    return () => {
      ro?.disconnect();
      scrollDisposable.dispose();
      linkDisposable.dispose();
      term.dispose();
      termRef.current = null;
      fitRef.current = null;
      searchRef.current = null;
      providerRef.current = null;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // (Re)render the lines; append when the previous lines are a prefix, else reset.
  useEffect(() => {
    const term = termRef.current;
    const provider = providerRef.current;
    if (!term) return;

    // Refresh the linkable objects when the set changes.
    const tokens = new Map<string, LinkTarget>();
    for (const line of lines) {
      const target = linkTarget(line);
      if (target) {
        const text = objectText(line);
        if (text) tokens.set(text, target);
      }
    }
    const sig = Array.from(tokens.keys()).sort().join('\u0000');
    if (sig !== tokenSigRef.current) {
      tokenSigRef.current = sig;
      provider?.setTokens(tokens);
      term.refresh(0, term.rows);
    }

    const prevIds = renderedIdsRef.current;
    const renderedSet = new Set(prevIds);
    // Append when the new lines are the rendered ones (possibly without the
    // front lines the cap trimmed) plus new lines at the end. A line that was
    // already rendered somewhere else means a reorder: full rewrite.
    let appendFrom = -1;
    if (lines.length > 0) {
      for (let d = 0; d <= prevIds.length; d++) {
        const keep = prevIds.length - d;
        if (keep > lines.length) break;
        let match = true;
        for (let i = 0; i < keep; i++) {
          if (lines[i].id !== prevIds[d + i]) {
            match = false;
            break;
          }
        }
        if (!match) continue;
        if (lines.slice(keep).some((l) => renderedSet.has(l.id))) continue;
        appendFrom = keep;
        break;
      }
    }

    if (appendFrom === -1) {
      term.reset();
      if (lines.length) term.write(renderWithDayBreaks(null, lines, plain).join('\r\n'));
      renderedIdsRef.current = lines.map((l) => l.id);
    } else if (lines.length > appendFrom) {
      const fresh = lines.slice(appendFrom);
      let prevDay: string | null = null;
      if (appendFrom > 0) {
        const t = lines[appendFrom - 1].time;
        if (t) {
          const d = new Date(t);
          if (!Number.isNaN(d.getTime())) prevDay = localDayKey(d);
        }
      }
      term.write((renderedIdsRef.current.length ? '\r\n' : '') + renderWithDayBreaks(prevDay, fresh, plain).join('\r\n'));
      renderedIdsRef.current = lines.map((l) => l.id);
    }

    if (followRef.current) {
      programmaticRef.current = true;
      term.scrollToBottom();
      programmaticRef.current = false;
      setAtEnd(true);
    } else {
      setAtEnd(isAtBottom());
    }
  }, [lines, plain, isAtBottom]);

  // Keep the view pinned to the end while following.
  useEffect(() => {
    if (follow) {
      programmaticRef.current = true;
      termRef.current?.scrollToBottom();
      programmaticRef.current = false;
      setAtEnd(true);
    }
  }, [follow]);

  const jumpToEnd = useCallback(() => {
    programmaticRef.current = true;
    termRef.current?.scrollToBottom();
    programmaticRef.current = false;
    setAtEnd(true);
    onFollowChange?.(true);
  }, [onFollowChange]);

  const doSearch = useCallback(
    (direction: 1 | -1, text = searchText) => {
      if (!text || !searchRef.current) {
        setNoMatch(false);
        return;
      }
      const opts = { caseSensitive: false, regex: false, wrapAround: true };
      const found =
        direction === 1 ? searchRef.current.findNext(text, opts) : searchRef.current.findPrevious(text, opts);
      setNoMatch(!found);
    },
    [searchText],
  );

  const plainText = useMemo(() => {
    if (plain) return lines.map((l) => l.text).join('\n');
    const pad = '─'.repeat(8);
    return buildDayBreakLines(null, lines, lineToText, (day) => `${pad} ${day} ${pad}`).join('\n');
  }, [lines, plain]);

  const copy = useCallback(() => {
    if (!navigator.clipboard?.writeText) {
      setCopyState('failed');
      window.setTimeout(() => setCopyState('idle'), 2000);
      return;
    }
    navigator.clipboard.writeText(plainText).then(
      () => {
        setCopyState('copied');
        window.setTimeout(() => setCopyState('idle'), 2000);
      },
      () => {
        setCopyState('failed');
        window.setTimeout(() => setCopyState('idle'), 2000);
      },
    );
  }, [plainText]);

  const download = useCallback(() => {
    const blob = new Blob([plainText], { type: 'text/plain' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = 'logs.txt';
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);
  }, [plainText]);

  return (
    <div className="always-dark flex h-full min-h-0 flex-col overflow-hidden rounded-xl border border-stone-800 bg-stone-950">
      <div className="flex flex-wrap items-center gap-2 border-b border-stone-800 bg-stone-900 px-3 py-2">
        <span className="text-xs font-medium text-stone-300" data-testid="log-follow-state">
          {stopped ? 'Stopped' : follow ? 'Following' : newLines > 0 ? `Paused · ${newLines} new` : 'Paused'}
        </span>
        <div className="ml-auto flex flex-wrap items-center gap-2">
          {searchOpen ? (
            <div className="flex items-center gap-1">
              {noMatch && <span role="status" className="text-xs text-stone-400">No match</span>}
              <input
                autoFocus
                value={searchText}
                onChange={(e) => {
                  setSearchText(e.target.value);
                  doSearch(1, e.target.value);
                }}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') doSearch(e.shiftKey ? -1 : 1);
                  if (e.key === 'Escape') {
                    setSearchOpen(false);
                    setSearchText('');
                    setNoMatch(false);
                    searchRef.current?.clearDecorations();
                  }
                }}
                placeholder="Search log output"
                aria-label="Search log output"
                className="w-40 rounded-md border border-stone-700 bg-stone-950 px-2 py-1 text-xs text-stone-200 placeholder:text-stone-500 focus:outline-none focus:ring-1 focus:ring-emerald-500/50"
              />
              <button type="button" onClick={() => doSearch(-1)} className="rounded-md border border-stone-700 px-2 py-1 text-xs text-stone-300 hover:bg-stone-800">
                Previous
              </button>
              <button type="button" onClick={() => doSearch(1)} className="rounded-md border border-stone-700 px-2 py-1 text-xs text-stone-300 hover:bg-stone-800">
                Next
              </button>
              <button
                type="button"
                onClick={() => {
                  setSearchOpen(false);
                  setSearchText('');
                  setNoMatch(false);
                  searchRef.current?.clearDecorations();
                }}
                className="rounded-md border border-stone-700 px-2 py-1 text-xs text-stone-300 hover:bg-stone-800"
              >
                Close
              </button>
            </div>
          ) : (
            <button
              type="button"
              onClick={() => setSearchOpen(true)}
              className="rounded-md border border-stone-700 px-2 py-1 text-xs text-stone-300 hover:bg-stone-800"
            >
              Search
            </button>
          )}
          {!atEnd && (
            <button
              type="button"
              onClick={jumpToEnd}
              className="rounded-md border border-emerald-700 bg-emerald-900/40 px-2 py-1 text-xs text-emerald-300 hover:bg-emerald-900/60"
            >
              Scroll to End
            </button>
          )}
          <button
            type="button"
            aria-pressed={follow}
            onClick={() => (follow ? onFollowChange?.(false) : jumpToEnd())}
            className={`rounded-md border px-2 py-1 text-xs hover:bg-stone-800 ${
              follow ? 'border-emerald-700 text-emerald-300' : 'border-stone-700 text-stone-300'
            }`}
          >
            Follow
          </button>
          <button type="button" onClick={onClear} className="rounded-md border border-stone-700 px-2 py-1 text-xs text-stone-300 hover:bg-stone-800">
            Clear Screen
          </button>
          <button type="button" onClick={copy} className="rounded-md border border-stone-700 px-2 py-1 text-xs text-stone-300 hover:bg-stone-800">
            {copyState === 'copied' ? 'Copied' : copyState === 'failed' ? 'Copy Failed' : 'Copy'}
          </button>
          <button type="button" onClick={download} className="rounded-md border border-stone-700 px-2 py-1 text-xs text-stone-300 hover:bg-stone-800">
            Download
          </button>
        </div>
      </div>
      <div className="relative flex min-h-0 flex-1 flex-col">
        <div ref={containerRef} className="min-h-0 flex-1 overflow-hidden p-2" data-testid="log-screen" />
        {lines.length === 0 && emptyMessage && (
          <p role="status" className="pointer-events-none absolute inset-x-0 top-6 text-center text-sm text-stone-400">
            {emptyMessage}
          </p>
        )}
      </div>
    </div>
  );
};

export default LogScreen;
