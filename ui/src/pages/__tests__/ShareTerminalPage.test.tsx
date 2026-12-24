import React from 'react';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { MemoryRouter, Routes, Route } from 'react-router-dom';
import ShareTerminalPage from '../ShareTerminalPage';

vi.mock('@xterm/xterm', () => ({
  Terminal: class {
    open() {}
    loadAddon() {}
    on() {}
    onData() {}
    onResize() {}
    write() {}
    dispose() {}
  },
}));
vi.mock('@xterm/addon-fit', () => ({
  FitAddon: class {
    fit = vi.fn();
    proposeDimensions = () => null;
  },
}));
vi.mock('@xterm/addon-clipboard', () => ({ ClipboardAddon: class {} }));
vi.mock('@xterm/addon-webgl', () => ({ WebglAddon: class {} }));
vi.mock('@xterm/addon-web-links', () => ({ WebLinksAddon: class {} }));

class FakeWebSocket {
  static readonly CLOSED = 3;
  readyState = FakeWebSocket.CLOSED;
  binaryType = '';
  onopen: (() => void) | null = null;
  onmessage: ((e: { data: unknown }) => void) | null = null;
  onclose: ((e: { code: number }) => void) | null = null;
  onerror: (() => void) | null = null;
  send = vi.fn();
  close = vi.fn();
}

function renderPage() {
  return render(
    <MemoryRouter initialEntries={['/s/tok123']}>
      <Routes>
        <Route path="/s/:token" element={<ShareTerminalPage />} />
      </Routes>
    </MemoryRouter>,
  );
}

describe('ShareTerminalPage maximize', () => {
  beforeEach(() => {
    vi.stubGlobal('WebSocket', FakeWebSocket);
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({
        ok: true,
        json: async () => ({ agentName: 'demo-agent', namespace: 'default' }),
      }),
    );
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('hides the header and footer while maximized and restores them', async () => {
    renderPage();
    await screen.findByText('demo-agent');
    expect(screen.getByText('Powered by kubeadp')).toBeTruthy();

    fireEvent.click(screen.getByTitle('Maximize'));

    // The chrome is gone and a reachable Restore control floats over the terminal.
    expect(screen.queryByText('demo-agent')).toBeNull();
    expect(screen.queryByText('Powered by kubeadp')).toBeNull();
    expect(screen.queryByTitle('Maximize')).toBeNull();
    expect(screen.getByTitle('Restore')).toBeTruthy();

    fireEvent.click(screen.getByTitle('Restore'));

    expect(await screen.findByText('demo-agent')).toBeTruthy();
    expect(screen.getByText('Powered by kubeadp')).toBeTruthy();
    expect(screen.getByTitle('Maximize')).toBeTruthy();
  });
});
