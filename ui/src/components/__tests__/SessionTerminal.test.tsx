import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import SessionTerminal from '../SessionTerminal';
import { Terminal as TerminalMock } from '@xterm/xterm';

const mockWrite = vi.fn();
const mockDispose = vi.fn();

vi.mock('@xterm/xterm', () => ({
  Terminal: class {
    static instances: Array<{ onData: ReturnType<typeof vi.fn> }> = [];
    loadAddon = vi.fn();
    open = vi.fn();
    write = mockWrite;
    onData = vi.fn();
    onResize = vi.fn();
    dispose = mockDispose;
    constructor() {
      (this.constructor as unknown as { instances: unknown[] }).instances.push(this);
    }
  },
}));

vi.mock('@xterm/addon-fit', () => ({
  FitAddon: class {
    fit = vi.fn();
    proposeDimensions = () => ({ cols: 80, rows: 24 });
  },
}));

vi.mock('@xterm/addon-clipboard', () => ({ ClipboardAddon: class {} }));
vi.mock('@xterm/addon-webgl', () => ({ WebglAddon: class {} }));
vi.mock('@xterm/addon-web-links', () => ({ WebLinksAddon: class {} }));

class MockWebSocket {
  static OPEN = 1;
  static instances: MockWebSocket[] = [];
  readyState = 1;
  binaryType = '';
  close = vi.fn();
  send = vi.fn();
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: unknown }) => void) | null = null;
  onclose: ((ev: { code: number }) => void) | null = null;
  onerror: (() => void) | null = null;

  constructor(public url: string) {
    MockWebSocket.instances.push(this);
  }
}

function lastTerminal() {
  const instances = (TerminalMock as unknown as { instances: Array<{ onData: ReturnType<typeof vi.fn> }> }).instances;
  return instances[instances.length - 1];
}

function lastOnDataCallback() {
  const term = lastTerminal();
  const calls = term.onData.mock.calls as Array<[handler: (data: string) => void]>;
  return calls[calls.length - 1][0];
}

function binaryFrame(text: string): ArrayBuffer {
  const buf = new ArrayBuffer(text.length);
  new Uint8Array(buf).set(new TextEncoder().encode(text));
  return buf;
}

function openSocket(ws: MockWebSocket) {
  act(() => { ws.onopen?.(); });
}

// TextEncoder().encode() runs in the Node realm, so instanceof checks against
// the jsdom Uint8Array fail; check the shape instead.
function isBytes(value: unknown): boolean {
  return value !== null && typeof value === 'object'
    && (value as { constructor?: { name?: string } }).constructor?.name === 'Uint8Array';
}

describe('SessionTerminal', () => {
  beforeEach(() => {
    MockWebSocket.instances = [];
    (TerminalMock as unknown as { instances: unknown[] }).instances = [];
    mockWrite.mockClear();
    mockDispose.mockClear();
    vi.stubGlobal('WebSocket', MockWebSocket);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  it('dials the session terminal route read-only by default and sends the initial size', () => {
    render(<SessionTerminal namespace="default" sessionName="sess-1" />);

    expect(MockWebSocket.instances.length).toBe(1);
    const ws = MockWebSocket.instances[0];
    expect(ws.url).toContain('/api/v1/namespaces/default/agentsessions/sess-1/terminal?mode=ro');

    openSocket(ws);
    expect(ws.send).toHaveBeenCalledWith(JSON.stringify({ type: 'resize', cols: 80, rows: 24 }));
    expect(screen.getByText('Read-only')).toBeInTheDocument();
  });

  it('renders replayed binary frames and updates the status line from state frames', () => {
    render(<SessionTerminal namespace="default" sessionName="sess-1" />);
    const ws = MockWebSocket.instances[0];
    openSocket(ws);

    act(() => {
      ws.onmessage?.({ data: binaryFrame('replay:hello\r\n') });
    });
    expect(mockWrite).toHaveBeenCalledWith(new Uint8Array(binaryFrame('replay:hello\r\n')));

    act(() => {
      ws.onmessage?.({ data: JSON.stringify({ type: 'state', status: 'running', pid: 4242, uptime_secs: 120 }) });
    });
    expect(screen.getByText(/running · pid 4242 · uptime 2m 0s/)).toBeInTheDocument();

    act(() => {
      ws.onmessage?.({ data: JSON.stringify({ type: 'state', status: 'restarting', restart_count: 2, last_exit_reason: 'exit status 1' }) });
    });
    expect(screen.getByText(/restarting \(2\)/)).toBeInTheDocument();
    expect(screen.getByText(/last exit: exit status 1/)).toBeInTheDocument();
  });

  it('sends keystrokes to the socket only in rw mode', () => {
    render(<SessionTerminal namespace="default" sessionName="sess-1" />);
    const wsRo = MockWebSocket.instances[0];
    openSocket(wsRo);

    act(() => { lastOnDataCallback()('ls\r\n'); });
    expect(wsRo.send.mock.calls.filter((c) => isBytes(c[0]))).toHaveLength(0);

    fireEvent.click(screen.getByTitle('Acquire write access to this session terminal'));
    expect(MockWebSocket.instances.length).toBe(2);
    const wsRw = MockWebSocket.instances[1];
    expect(wsRw.url).toContain('mode=rw');
    expect(wsRo.close).toHaveBeenCalled();
    expect(screen.getByText('Write Access')).toBeInTheDocument();
    openSocket(wsRw);

    act(() => { lastOnDataCallback()('ls\r\n'); });
    const sent = wsRw.send.mock.calls.map((c) => c[0]).find(isBytes);
    expect(sent).toBeDefined();
    expect(new TextDecoder().decode(sent as Uint8Array)).toBe('ls\r\n');

    fireEvent.click(screen.getByTitle('Release write access'));
    expect(MockWebSocket.instances.length).toBe(3);
    expect(MockWebSocket.instances[2].url).toContain('mode=ro');
  });

  it('reverts to read-only with a banner when the rw handshake fails', () => {
    render(<SessionTerminal namespace="default" sessionName="sess-1" />);
    const wsRo = MockWebSocket.instances[0];
    openSocket(wsRo);
    act(() => {
      wsRo.onmessage?.({ data: JSON.stringify({ type: 'state', status: 'running', uptime_secs: 163.3, writer: true }) });
    });
    expect(screen.getByText(/uptime 2m 43s/)).toBeInTheDocument();

    fireEvent.click(screen.getByTitle('Another client has write access'));
    const wsRw = MockWebSocket.instances[1];
    expect(wsRw.url).toContain('mode=rw');

    act(() => {
      wsRw.onerror?.();
      wsRw.onclose?.({ code: 1006 });
    });

    expect(screen.getByText(/Another client has write access/)).toBeInTheDocument();
    expect(screen.getByText('Read-only')).toBeInTheDocument();
    // The failed rw dial dropped the connection and the mode reverted to ro,
    // so a fresh read-only socket is dialed (the 3rd instance).
    expect(MockWebSocket.instances.length).toBe(3);
    expect(MockWebSocket.instances[2].url).toContain('mode=ro');

    // The next take over / release round trips read-only again.
    fireEvent.click(screen.getByTitle('Another client has write access'));
    expect(MockWebSocket.instances.length).toBe(4);
    expect(MockWebSocket.instances[3].url).toContain('mode=rw');
    fireEvent.click(screen.getByTitle('Release write access'));
    expect(MockWebSocket.instances.length).toBe(5);
    expect(MockWebSocket.instances[4].url).toContain('mode=ro');
  });

  it('shows an explanatory empty state with retry when the session is not running', () => {
    const onViewLog = vi.fn();
    render(<SessionTerminal namespace="default" sessionName="sess-1" phase="Stopped" onViewLog={onViewLog} />);

    expect(MockWebSocket.instances.length).toBe(0);
    expect(screen.getByText('Session is not running')).toBeInTheDocument();
    expect(screen.getByText(/Start the session to attach a terminal/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'View Log' }));
    expect(onViewLog).toHaveBeenCalledTimes(1);

    // Retry while still Stopped stays in the empty state (no dial).
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(screen.getByText('Session is not running')).toBeInTheDocument();
    expect(MockWebSocket.instances.length).toBe(0);
  });

  it('centres the fallback panel and keeps it fully visible at narrow widths', () => {
    render(<SessionTerminal namespace="default" sessionName="sess-1" phase="Stopped" />);

    // The fallback message lives inside a capped, centred content block.
    const message = screen.getByText('Session is not running');
    const content = message.closest('.max-w-md') as HTMLElement;
    expect(content).toBeTruthy();
    // Full-width up to the cap and centred text so it never hugs the right
    // edge and gets clipped on the left.
    expect(content.className).toContain('w-full');
    expect(content.className).toContain('max-w-md');
    expect(content.className).toContain('text-center');

    // The flex wrapper both axes-centres the content and spans its container.
    const wrapper = content.parentElement as HTMLElement;
    expect(wrapper.className).toContain('items-center');
    expect(wrapper.className).toContain('justify-center');
    expect(wrapper.className).toContain('w-full');
    expect(wrapper.className).toContain('min-w-0');

    // The panel and its terminal container are width-capped to their
    // containing block (w-full + min-w-0 + max-w-full) so they never overflow
    // a narrow (phone) container and push content off the right edge.
    const panel = wrapper.closest('.overflow-hidden') as HTMLElement;
    expect(panel).toBeTruthy();
    expect(panel.className).toContain('w-full');
    expect(panel.className).toContain('min-w-0');
    expect(panel.className).toContain('max-w-full');
  });

  it('shows session not found when the session disappears and stops dialing', () => {
    const { rerender } = render(<SessionTerminal namespace="default" sessionName="sess-1" exists />);
    const ws = MockWebSocket.instances[0];
    openSocket(ws);

    rerender(<SessionTerminal namespace="default" sessionName="sess-1" exists={false} />);
    expect(screen.getByText('Session not found')).toBeInTheDocument();
    expect(ws.close).toHaveBeenCalled();

    // No retry button for a gone session, and no further dials.
    expect(screen.queryByRole('button', { name: 'Retry' })).not.toBeInTheDocument();
    expect(MockWebSocket.instances.length).toBe(1);
  });

  it('reconnects with exponential backoff after an unexpected close', () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    render(<SessionTerminal namespace="default" sessionName="sess-1" />);
    const ws = MockWebSocket.instances[0];
    openSocket(ws);

    act(() => {
      ws.onclose?.({ code: 1000 });
    });
    expect(screen.getByText('reconnecting…')).toBeInTheDocument();
    expect(MockWebSocket.instances.length).toBe(1);

    // 1s first backoff step.
    act(() => {
      vi.advanceTimersByTime(1100);
    });
    expect(MockWebSocket.instances.length).toBe(2);

    // Second close backs off to 2s.
    act(() => {
      MockWebSocket.instances[1].onclose?.({ code: 1000 });
    });
    act(() => {
      vi.advanceTimersByTime(1500);
    });
    expect(MockWebSocket.instances.length).toBe(2);
    act(() => {
      vi.advanceTimersByTime(600);
    });
    expect(MockWebSocket.instances.length).toBe(3);
  });
});
