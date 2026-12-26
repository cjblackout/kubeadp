import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import LogScreen from '../LogScreen';
import type { LogLine } from '../../utils/logTypes';

const { written, bufferLines, providers, termState } = vi.hoisted(() => ({
  written: [] as string[],
  bufferLines: [] as Array<{ translateToString: (trim?: boolean) => string }>,
  providers: [] as Array<{ provideLinks: (n: number, cb: (l: unknown) => void) => void }>,
  termState: { resetCalls: 0, scrollCalls: 0, bufferLength: 1 },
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
    reset = () => {
      termState.resetCalls++;
    };
    scrollToBottom = () => {
      termState.scrollCalls++;
    };
    dispose = vi.fn();
    rows = 24;
    buffer = {
      active: {
        viewportY: 0,
        get length() {
          return termState.bufferLength;
        },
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
  id: patch.id ?? Math.random().toString(36).slice(2),
  level: 'info',
  text: 'hello',
  ...patch,
});

describe('LogScreen', () => {
  beforeEach(() => {
    written.length = 0;
    bufferLines.length = 0;
    providers.length = 0;
    termState.resetCalls = 0;
    termState.scrollCalls = 0;
    termState.bufferLength = 1;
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

  it('shows the paused state with the count of new lines', () => {
    renderScreen({ follow: false, newLines: 7 });
    expect(screen.getByTestId('log-follow-state')).toHaveTextContent('Paused · 7 new');
    // atEnd starts true, so no Jump to End initially; verify the label only.
    expect(screen.queryByRole('button', { name: 'Scroll to End' })).toBeNull();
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

  it('appends only the new lines when the front of the list was trimmed', () => {
    const mk = (n: number) => line({ id: `l${n}`, component: 'server', text: `msg ${n}` });
    const { rerender } = renderScreen({ lines: [mk(1), mk(2), mk(3)] });
    expect(written.length).toBe(1);
    expect(allWritten()).toContain('msg 3');

    // The cap trimmed lines 1-2 and two lines arrived at the end.
    rerender(
      <MemoryRouter>
        <LogScreen lines={[mk(3), mk(4), mk(5)]} follow={true} />
      </MemoryRouter>,
    );
    expect(written.length).toBe(2);
    expect(termState.resetCalls).toBe(0);
    expect(written[1]).toContain('msg 4');
    expect(written[1]).toContain('msg 5');
    expect(written[1]).not.toContain('msg 3');
  });

  it('shortens a very long message on the screen but not in the copy', () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(window.navigator, 'clipboard', { value: { writeText }, configurable: true });
    renderScreen({ lines: [line({ text: 'x'.repeat(3000) })] });
    expect(allWritten()).toContain('… (2000 more characters)');
    fireEvent.click(screen.getByRole('button', { name: 'Copy' }));
    expect(writeText.mock.calls[0][0]).toContain('x'.repeat(3000));
  });

  it('does not move the view when new lines arrive while paused', () => {
    const mk = (n: number) => line({ id: `l${n}`, component: 'server', text: `msg ${n}` });
    const { rerender } = renderScreen({ follow: false, lines: [mk(1)] });
    const scrollBefore = termState.scrollCalls;
    rerender(
      <MemoryRouter>
        <LogScreen follow={false} lines={[mk(1), mk(2)]} />
      </MemoryRouter>,
    );
    expect(termState.scrollCalls).toBe(scrollBefore);
  });

  it('Jump to End scrolls and resumes following', () => {
    const onFollowChange = vi.fn();
    termState.bufferLength = 100; // content beyond the viewport: not at the end
    renderScreen({ follow: false, lines: [line({ id: 'l1', component: 'server', text: 'a' })], onFollowChange });
    const button = screen.getByRole('button', { name: 'Scroll to End' });
    const scrollBefore = termState.scrollCalls;
    fireEvent.click(button);
    expect(onFollowChange).toHaveBeenCalledWith(true);
    expect(termState.scrollCalls).toBeGreaterThan(scrollBefore);
  });
});
