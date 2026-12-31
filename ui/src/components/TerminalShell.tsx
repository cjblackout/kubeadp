import { useEffect, useRef } from 'react';
import { Terminal } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import { createXterm } from '../utils/terminal';

export function closeSocket(ws: WebSocket | null) {
  if (!ws) return;
  ws.onopen = null;
  ws.onmessage = null;
  ws.onclose = null;
  ws.onerror = null;
  try {
    ws.close();
  } catch {
    /* already closed */
  }
}

export function useCtrlEscape(active: boolean, onExit: () => void) {
  const onExitRef = useRef(onExit);
  onExitRef.current = onExit;
  useEffect(() => {
    if (!active) return;
    const handler = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && e.ctrlKey) {
        e.stopPropagation();
        onExitRef.current();
      }
    };
    document.addEventListener('keydown', handler, true);
    return () => document.removeEventListener('keydown', handler, true);
  }, [active]);
}

export interface XtermSocketOptions {
  /** Mount the terminal and dial when true. */
  active: boolean;
  /** WebSocket URL to connect to (read when dialing; token changes do not reconnect when connectionKey is stable). */
  url: string;
  /** Stable identity of the connection; defaults to url. */
  connectionKey?: string;
  /** Whether user keystrokes are forwarded to the WebSocket (default: true). */
  writable?: boolean;
  onOpen?: (ws: WebSocket, term: Terminal) => void;
  onTextMessage?: (data: string, term: Terminal) => void;
  onClose?: (event: CloseEvent, term: Terminal) => void;
  onError?: (term: Terminal, opened: boolean) => void;
}

/**
 * Shared xterm.js + FitAddon + binary WebSocket lifecycle used by agent,
 * session, and shared-link terminals.
 */
export function useXtermSocket({
  active,
  url,
  connectionKey,
  writable = true,
  onOpen,
  onTextMessage,
  onClose,
  onError,
}: XtermSocketOptions) {
  const containerRef = useRef<HTMLDivElement>(null);
  const terminalRef = useRef<Terminal | null>(null);
  const fitAddonRef = useRef<FitAddon | null>(null);
  const wsRef = useRef<WebSocket | null>(null);
  const writableRef = useRef(writable);
  writableRef.current = writable;
  const urlRef = useRef(url);
  urlRef.current = url;

  const callbacksRef = useRef({ onOpen, onTextMessage, onClose, onError });
  callbacksRef.current = { onOpen, onTextMessage, onClose, onError };

  const key = connectionKey ?? url;

  useEffect(() => {
    if (!active || !containerRef.current) return;

    const { term, fitAddon } = createXterm(containerRef.current);
    terminalRef.current = term;
    fitAddonRef.current = fitAddon;

    const ws = new WebSocket(urlRef.current);
    let opened = false;
    ws.binaryType = 'arraybuffer';
    wsRef.current = ws;

    ws.onopen = () => {
      opened = true;
      const dims = fitAddon.proposeDimensions();
      if (dims && ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: 'resize', cols: dims.cols, rows: dims.rows }));
      }
      callbacksRef.current.onOpen?.(ws, term);
    };

    ws.onmessage = (event) => {
      if (event.data instanceof ArrayBuffer) {
        term.write(new Uint8Array(event.data));
      } else if (typeof event.data === 'string') {
        callbacksRef.current.onTextMessage?.(event.data, term);
      }
    };

    ws.onclose = (event) => {
      callbacksRef.current.onClose?.(event, term);
    };

    ws.onerror = () => {
      callbacksRef.current.onError?.(term, opened);
    };

    const encoder = new TextEncoder();
    term.onData((data) => {
      if (writableRef.current && ws.readyState === WebSocket.OPEN) {
        ws.send(encoder.encode(data));
      }
    });

    term.onResize(({ cols, rows }) => {
      if (ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: 'resize', cols, rows }));
      }
    });

    const handleResize = () => fitAddon.fit();
    window.addEventListener('resize', handleResize);

    return () => {
      window.removeEventListener('resize', handleResize);
      ws.onopen = null;
      ws.onmessage = null;
      ws.onclose = null;
      ws.onerror = null;
      try {
        ws.close();
      } catch {
        /* already closed */
      }
      wsRef.current = null;
      term.dispose();
      terminalRef.current = null;
      fitAddonRef.current = null;
    };
  }, [active, key]);

  const fit = () => fitAddonRef.current?.fit();

  return { containerRef, terminalRef, fitAddonRef, wsRef, fit };
}
