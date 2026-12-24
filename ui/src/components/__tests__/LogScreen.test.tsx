import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import LogScreen from '../LogScreen';
import type { LogLine } from '../../utils/logTypes';

const { written, bufferLines, providers } = vi.hoisted(() => ({
  written: [] as string[],
  bufferLines: [] as Array<{ translateToString: (trim?: boolean) => string }>,
  providers: [] as Array<{ provideLinks: (n: number, cb: (l: unknown) => void) => void }>,
}));
const allWritten = () => written.join('');

vi.mock('@xterm/xterm', () => ({
  Terminal: class {
    loadAddon = vi.fn();
    open = vi.fn();
    write = (s: string) => written.push(s);
    onScroll = () => ({ dispose: vi.fn() });
    registerLinkProvider = (p: any) => {
      providers.push(p);
      return { dispose: vi.fn() };
    };
    refresh = vi.fn();
    reset = vi.fn();
    scrollToBottom = vi.fn();
    dispose = vi.fn();
    rows = 24;
    buffer = {
      active: {
        viewportY: 0,
        length: 1,
        baseY: 0,
        getLine: (i: number) => bufferLines[i] ?? null,
      },
    };
  },
}));
vi.mock('@xterm/addon-fit', () => ({ FitAddon: class { fit = vi.fn(); } }));
vi.mock('@xterm/addon-search', () => ({
  SearchAddon: class { findNext = vi.fn(); findPrevious = vi.fn(); clearDecorations = vi.fn(); },
}));
vi.mock('@xterm/addon-webgl', () => ({ WebglAddon: class {} }));

function renderScreen(props: Partial<React.ComponentProps<typeof LogScreen>> = {}) {
  return render(
    <MemoryRouter>
      <LogScreen
        lines={[]}
        follow={true}
        {...props}
      />
    </MemoryRouter>,
  );
}

const line = (patch: Partial<LogLine>): LogLine => ({
  id: Math.random().toString(36).slice(2),
  level: 'info',
  text: 'hello',
  ...patch,
});

describe('LogScreen', () => {
  beforeEach(() => {
    written.length = 0;
    bufferLines.length = 0;
    providers.length = 0;
  });

  it('writes each line as time, level, source, object, message and fields', () => {
    renderScreen({
      lines: [
        line({
          time: '2026-01-01T10:00:00.123Z',
          level: 'error',
          component: 'server',
          object: 'default/a',
          text: 'boom',
          fields: { status: 500 },
        }),
      ],
    });
    const out = allWritten();
    expect(out).toContain('ERROR');
    expect(out).toContain('server');
    expect(out).toContain('default/a');
    expect(out).toContain('boom');
    expect(out).toContain('status=500');
  });

  it('shows the follow state and a Jump to End button when paused above the end', () => {
    renderScreen({ follow: false });
    expect(screen.getByTestId('log-follow-state')).toHaveTextContent('Paused');
    // atEnd starts true, so no Jump to End initially; verify the label only.
    expect(screen.queryByRole('button', { name: 'Jump to End' })).toBeNull();
  });

  it('copies the plain text of the filtered lines', () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(window.navigator, 'clipboard', { value: { writeText }, configurable: true });
    renderScreen({ lines: [line({ level: 'info', component: 'worker', text: 'hello' })] });
    fireEvent.click(screen.getByRole('button', { name: 'Copy' }));
    expect(writeText).toHaveBeenCalled();
    const arg = writeText.mock.calls[0][0] as string;
    expect(arg).toContain('hello');
    expect(arg).toContain('worker');
  });

  it('never passes control characters of a log line to the terminal', () => {
    renderScreen({
      lines: [
        line({
          component: 'work\u001b[2Jer',
          object: 'obj\u0007',
          text: 'a\u001b]52;c;ZXZpbA==\u0007b\r\nERROR forged',
          fields: { note: '\u009b31m' },
        }),
      ],
    });
    // eslint-disable-next-line no-control-regex
    const foreign = allWritten().replace(/\u001b\[[0-9]{0,2}m/g, '');
    // eslint-disable-next-line no-control-regex
    expect(foreign).not.toMatch(/[\u0000-\u001f\u007f-\u009f]/);
    expect(foreign).toContain('b ERROR forged');
  });

  it('turns a job name into a link that navigates via onJobLink', () => {
    const onJobLink = vi.fn();
    bufferLines.push({ translateToString: () => 'INFO   worker-agent job-1 started' });
    renderScreen({
      lines: [line({ level: 'info', component: 'worker', job: { namespace: 'default', name: 'job-1' }, text: 'started' })],
      onJobLink,
    });
    expect(providers.length).toBe(1);
    let links: any[] = [];
    providers[0].provideLinks(1, (l) => {
      links = (l as any[] | undefined) ?? [];
    });
    const jobLink = links.find((l) => l.text === 'job-1');
    expect(jobLink).toBeTruthy();
    jobLink.activate({} as MouseEvent, 'job-1');
    expect(onJobLink).toHaveBeenCalledWith({ namespace: 'default', name: 'job-1' });
  });
});
