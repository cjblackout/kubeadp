import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import TerminalPanel from '../TerminalPanel';

const disposeSpy = vi.fn();
const fitSpy = vi.fn();

vi.mock('@xterm/xterm', () => ({
  Terminal: class {
    loadAddon = vi.fn();
    open = vi.fn();
    write = vi.fn();
    onData = vi.fn();
    onResize = vi.fn();
    dispose = disposeSpy;
  },
}));

vi.mock('@xterm/addon-fit', () => ({
  FitAddon: class {
    fit = fitSpy;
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

describe('TerminalPanel', () => {
  beforeEach(() => {
    MockWebSocket.instances = [];
    disposeSpy.mockClear();
    fitSpy.mockClear();
    vi.stubGlobal('WebSocket', MockWebSocket);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('keeps WebSocket and terminal alive when toggling between expanded and maximized', () => {
    render(<TerminalPanel namespace="default" agentName="dev-agent" defaultMode="expanded" />);

    expect(MockWebSocket.instances.length).toBe(1);
    const ws = MockWebSocket.instances[0];

    fireEvent.click(screen.getByTitle('Maximize'));
    expect(MockWebSocket.instances.length).toBe(1);
    expect(ws.close).not.toHaveBeenCalled();
    expect(disposeSpy).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTitle('Restore (Ctrl+Esc)'));
    expect(MockWebSocket.instances.length).toBe(1);
    expect(ws.close).not.toHaveBeenCalled();
    expect(disposeSpy).not.toHaveBeenCalled();
  });
});
