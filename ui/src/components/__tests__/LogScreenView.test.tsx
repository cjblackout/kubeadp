import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { act, fireEvent, screen } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import LogScreenView, { type OpenStreams } from '../LogScreenView';
import type { LogSourceOption } from '../../utils/logTypes';

const { written } = vi.hoisted(() => ({ written: [] as string[] }));
const allWritten = () => written.join('');

vi.mock('@xterm/xterm', () => ({
  Terminal: class {
    loadAddon = vi.fn();
    open = vi.fn();
    write = (s: string) => written.push(s);
    onScroll = () => ({ dispose: vi.fn() });
    registerLinkProvider = vi.fn(() => ({ dispose: vi.fn() }));
    refresh = vi.fn();
    reset = vi.fn();
    scrollToBottom = vi.fn();
    dispose = vi.fn();
    rows = 24;
    buffer = { active: { viewportY: 0, length: 1, baseY: 0, getLine: () => null } };
  },
}));
vi.mock('@xterm/addon-fit', () => ({ FitAddon: class { fit = vi.fn(); } }));
vi.mock('@xterm/addon-clipboard', () => ({ ClipboardAddon: class {} }));
vi.mock('@xterm/addon-search', () => ({
  SearchAddon: class { findNext = vi.fn(); findPrevious = vi.fn(); clearDecorations = vi.fn(); },
}));
vi.mock('@xterm/addon-webgl', () => ({ WebglAddon: class {} }));

const sources: LogSourceOption[] = [
  { id: 'pod:controller', label: 'Controller · controller', group: 'control', pod: 'controller', containers: ['controller'], restarts: 0 },
  { id: 'agent:agent-a', label: 'agent-a', group: 'agents', agent: 'agent-a' },
];

type DeliverLine = (source: LogSourceOption, raw: string) => void;

function makeOpenStreams(deliver: (onLine: DeliverLine) => void): OpenStreams {
  return vi.fn((_sel, _opts, onLine) => {
    deliver(onLine);
    return () => {};
  });
}

async function flush() {
  // The view batches deliveries and flushes at most every 250 ms.
  await act(async () => {
    vi.advanceTimersByTime(250);
  });
}

describe('LogScreenView', () => {
  beforeEach(() => {
    written.length = 0;
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('reads the filters from the URL so a link reopens the same view', async () => {
    const openStreams = makeOpenStreams((onLine) => {
      onLine(sources[0], JSON.stringify({ time: '2026-01-01T00:00:00Z', level: 'info', component: 'server', message: 'ok' }));
      onLine(sources[0], JSON.stringify({ time: '2026-01-01T00:00:01Z', level: 'error', component: 'git', message: 'failed' }));
    });
    renderWithProviders(
      <LogScreenView namespace="default" sources={sources} openStreams={openStreams} />,
      { initialEntries: ['/logs?level=error'] },
    );

    expect(openStreams).toHaveBeenCalled();
    await flush();
    expect(screen.getByTestId('log-line-count')).toHaveTextContent('1 of 2');
    expect(allWritten()).toContain('failed');
    expect(allWritten()).not.toContain('ok');
  });

  it('says when no line matches the filter', async () => {
    const openStreams = makeOpenStreams((onLine) => {
      onLine(sources[0], JSON.stringify({ time: '2026-01-01T00:00:00Z', level: 'info', component: 'server', message: 'ok' }));
    });
    renderWithProviders(<LogScreenView namespace="default" sources={sources} openStreams={openStreams} />, {
      initialEntries: ['/logs?level=error'],
    });
    await flush();
    expect(screen.getByText('No lines match the filter.')).toBeInTheDocument();
  });

  it('opens a stream for the default control-plane source', () => {
    const openStreams = makeOpenStreams(() => {});
    renderWithProviders(<LogScreenView namespace="default" sources={sources} openStreams={openStreams} />, {
      initialEntries: ['/logs'],
    });
    expect(openStreams).toHaveBeenCalledTimes(1);
    const firstArg = vi.mocked(openStreams).mock.calls[0][0];
    expect(firstArg.map((s) => s.id)).toEqual(['pod:controller']);
  });

  it('keeps one time order across sources, even when lines arrive out of order', async () => {
    const openStreams = makeOpenStreams((onLine) => {
      onLine(sources[0], JSON.stringify({ time: '2026-01-01T00:00:02Z', level: 'info', component: 'server', message: 'late line' }));
      onLine(sources[1], JSON.stringify({ time: '2026-01-01T00:00:01Z', level: 'info', component: 'worker', message: 'early line' }));
    });
    renderWithProviders(<LogScreenView namespace="default" sources={sources} openStreams={openStreams} />, {
      initialEntries: ['/logs?src=pod:controller,agent:agent-a'],
    });

    await flush();
    const all = allWritten();
    expect(all).toContain('early line');
    expect(all).toContain('late line');
    expect(all.indexOf('early line')).toBeLessThan(all.indexOf('late line'));
  });

  it('keeps non-JSON lines with the entry that started them, per source', async () => {
    const openStreams = makeOpenStreams((onLine) => {
      onLine(sources[0], JSON.stringify({ time: '2026-01-01T00:00:00Z', level: 'error', component: 'worker', message: 'boom' }));
      onLine(sources[0], 'stack trace line');
      // A plain line of the other source has nothing to inherit from there.
      onLine(sources[1], 'plain from agent');
    });
    renderWithProviders(<LogScreenView namespace="default" sources={sources} openStreams={openStreams} />, {
      initialEntries: ['/logs?src=pod:controller,agent:agent-a'],
    });

    await flush();
    const all = allWritten();
    // The stack line carries the time of the JSON line above it (both lines
    // render the time) and its level.
    expect(all.split('00:00:00.000').length - 1).toBe(2);
    expect(all).toContain('ERROR');
    expect(all.indexOf('stack trace line')).toBeGreaterThan(all.indexOf('boom'));
  });

  it('freezes the screen while Follow is off and counts the new lines', async () => {
    let send: DeliverLine | undefined;
    const openStreams = makeOpenStreams((onLine) => {
      send = onLine;
    });
    renderWithProviders(<LogScreenView namespace="default" sources={sources} openStreams={openStreams} />, {
      initialEntries: ['/logs'],
    });
    const log = (n: number) =>
      send!(sources[0], JSON.stringify({ time: `2026-01-01T00:00:0${n}Z`, level: 'info', component: 'server', message: `m${n}` }));
    log(1);
    await flush();
    fireEvent.click(screen.getByRole('button', { name: 'Follow' }));
    const before = written.length;
    log(2);
    log(3);
    await flush();
    expect(written.length).toBe(before);
    expect(screen.getByTestId('log-follow-state')).toHaveTextContent('Paused · 2 new');

    fireEvent.click(screen.getByRole('button', { name: 'Follow' }));
    expect(allWritten()).toContain('m3');
    expect(screen.getByTestId('log-follow-state')).toHaveTextContent('Following');
    // The streams stayed open all the time.
    expect(openStreams).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByRole('button', { name: 'Clear Screen' }));
    expect(screen.getByTestId('log-line-count')).toHaveTextContent('0 of 0 lines');
  });

  it('flushes a burst of lines in one update, not one per line', async () => {
    let captured: DeliverLine | undefined;
    const openStreams = makeOpenStreams((onLine) => {
      captured = onLine;
    });
    renderWithProviders(<LogScreenView namespace="default" sources={sources} openStreams={openStreams} />, {
      initialEntries: ['/logs'],
    });
    expect(captured).toBeDefined();

    for (let i = 0; i < 5; i++) {
      captured!(sources[0], JSON.stringify({ time: `2026-01-01T00:00:0${i}Z`, level: 'info', component: 'server', message: `m${i}` }));
    }
    // Nothing is flushed before the batch window.
    expect(written.length).toBe(0);
    await flush();
    expect(written.length).toBe(1);
    const all = written[0];
    for (let i = 0; i < 5; i++) expect(all).toContain(`m${i}`);
    expect(screen.getByTestId('log-line-count')).toHaveTextContent('5 of 5 lines');
  });
});
