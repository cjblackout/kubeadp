import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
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

function makeOpenStreams(lines: Record<string, unknown>[]): OpenStreams {
  return vi.fn((_sel, _opts, onLine) => {
    for (const l of lines) onLine(undefined, JSON.stringify(l));
    return () => {};
  });
}

describe('LogScreenView', () => {
  beforeEach(() => {
    written.length = 0;
  });

  it('reads the filters from the URL so a link reopens the same view', async () => {
    const openStreams = makeOpenStreams([
      { time: '2026-01-01T00:00:00Z', level: 'info', component: 'server', message: 'ok' },
      { time: '2026-01-01T00:00:01Z', level: 'error', component: 'git', message: 'failed' },
    ]);
    renderWithProviders(
      <LogScreenView namespace="default" sources={sources} openStreams={openStreams} />,
      { initialEntries: ['/logs?level=error'] },
    );

    expect(openStreams).toHaveBeenCalled();
    await waitFor(() => expect(screen.getByTestId('log-line-count')).toHaveTextContent('1 of 2'));
    expect(allWritten()).toContain('failed');
    expect(allWritten()).not.toContain('ok');
  });

  it('opens a stream for the default control-plane source', () => {
    const openStreams = makeOpenStreams([]);
    renderWithProviders(<LogScreenView namespace="default" sources={sources} openStreams={openStreams} />, {
      initialEntries: ['/logs'],
    });
    expect(openStreams).toHaveBeenCalledTimes(1);
    const firstArg = vi.mocked(openStreams).mock.calls[0][0];
    expect(firstArg.map((s) => s.id)).toEqual(['pod:controller']);
  });
});
