import React, { useState, useEffect, useRef } from 'react';
import { Terminal } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import { createXterm } from '../utils/terminal';
import { getToken } from '../auth';
import { formatSeconds } from '../utils/time';

export interface SessionState {
  status: string;
  pid?: number;
  restart_count?: number;
  last_exit_reason?: string;
  uptime_secs?: number;
  /** Some client holds write access. */
  writer?: boolean;
}

export interface SessionTerminalError {
  code: string;
  message?: string;
}

interface SessionTerminalProps {
  namespace: string;
  sessionName: string;
  /** Display name of the session; default: its object name. */
  title?: string;
  /** When false the session no longer exists (deleted/404): no dial, no reconnect. */
  exists?: boolean;
  /** Phase from the polled session object (Running/Stopped/Failed/Pending). */
  phase?: string;
  /** Switch to the Log tab from an error empty state. */
  onViewLog?: () => void;
  defaultMode?: 'ro' | 'rw';
}

type AttachMode = 'ro' | 'rw';

export function sessionTerminalUrl(namespace: string, sessionName: string, mode: AttachMode): string {
  const protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
  const token = getToken();
  return `${protocol}//${location.host}/api/v1/namespaces/${namespace}/agentsessions/${sessionName}/terminal?mode=${mode}${token ? `&access_token=${encodeURIComponent(token)}` : ''}`;
}

function SessionTerminal({ namespace, sessionName, title, exists = true, phase, onViewLog, defaultMode = 'ro' }: SessionTerminalProps) {
  const [mode, setMode] = useState<AttachMode>(defaultMode);
  const [connected, setConnected] = useState(false);
  const [state, setState] = useState<SessionState | null>(null);
  const [attachError, setAttachError] = useState<SessionTerminalError | null>(null);
  const [banner, setBanner] = useState<string | null>(null);
  const [reconnecting, setReconnecting] = useState(false);
  const [maximized, setMaximized] = useState(false);

  const termRef = useRef<HTMLDivElement>(null);
  const terminalRef = useRef<Terminal | null>(null);
  const fitAddonRef = useRef<FitAddon | null>(null);
  const wsRef = useRef<WebSocket | null>(null);
  const modeRef = useRef<AttachMode>(mode);
  const existsRef = useRef(exists);
  const phaseRef = useRef(phase);
  const writerRef = useRef(false);
  const genRef = useRef(0);
  const attemptsRef = useRef(0);
  const dialKeyRef = useRef('');
  const reconnectTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const unmountRef = useRef(false);

  modeRef.current = mode;
  existsRef.current = exists;
  phaseRef.current = phase;

  const clearReconnectTimer = () => {
    if (reconnectTimerRef.current) {
      clearTimeout(reconnectTimerRef.current);
      reconnectTimerRef.current = null;
    }
  };

  // Pre-upgrade failures arrive as a failed WebSocket handshake (close 1002/1006)
  // whose HTTP body is not visible to the browser, so the exact daemon code is
  // inferred: the page's polled session object already tells us not_running and
  // session_not_found; an rw dial failure while the session is running means
  // the writer slot is taken (writer_busy / too_many_attachments).
  const applyAttachFailure = (myGen: number) => {
    if (unmountRef.current || myGen !== genRef.current) return;
    if (!existsRef.current) {
      setAttachError({ code: 'session_not_found' });
      return;
    }
    const ph = phaseRef.current;
    if (ph && ph !== 'Running') {
      setAttachError({ code: 'not_running' });
      return;
    }
    if (modeRef.current === 'rw') {
      setBanner(writerRef.current
        ? 'Another client has write access. The terminal is read-only.'
        : 'Write access could not be acquired. The terminal is read-only.');
      setAttachError(null);
      setMode('ro');
      return;
    }
    // ro: orchestrator may be warming up (not_ready) or transient network loss.
    setReconnecting(true);
    attemptsRef.current += 1;
    const delay = Math.min(30000, 1000 * 2 ** (attemptsRef.current - 1));
    reconnectTimerRef.current = setTimeout(() => {
      reconnectTimerRef.current = null;
      if (!unmountRef.current && genRef.current === myGen) {
        connectFor(modeRef.current, myGen);
      }
    }, delay);
  };

  const connectFor = (m: AttachMode, myGen: number) => {
    if (unmountRef.current || myGen !== genRef.current) return;
    if (!existsRef.current) return;
    const ph = phaseRef.current;
    if (ph && ph !== 'Running') {
      setAttachError({ code: 'not_running' });
      return;
    }
    if (wsRef.current) {
      const old = wsRef.current;
      old.onopen = old.onmessage = old.onclose = old.onerror = null;
      try { old.close(); } catch { /* already closed */ }
      wsRef.current = null;
    }
    setAttachError(null);
    const ws = new WebSocket(sessionTerminalUrl(namespace, sessionName, m));
    ws.binaryType = 'arraybuffer';
    wsRef.current = ws;

    ws.onopen = () => {
      if (unmountRef.current || myGen !== genRef.current) return;
      attemptsRef.current = 0;
      setConnected(true);
      setReconnecting(false);
      if (m === 'rw') {
        setBanner(null);
      }
      const dims = fitAddonRef.current?.proposeDimensions();
      if (dims && ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: 'resize', cols: dims.cols, rows: dims.rows }));
      }
    };

    ws.onmessage = (event) => {
      if (unmountRef.current || myGen !== genRef.current) return;
      if (event.data instanceof ArrayBuffer) {
        terminalRef.current?.write(new Uint8Array(event.data));
        return;
      }
      if (typeof event.data === 'string') {
        try {
          const msg = JSON.parse(event.data);
          if (msg.type === 'state') {
            if (modeRef.current === 'ro') writerRef.current = !!msg.writer;
            setState({
              status: msg.status ?? 'unknown',
              pid: msg.pid,
              restart_count: msg.restart_count,
              last_exit_reason: msg.last_exit_reason,
              uptime_secs: msg.uptime_secs,
              writer: !!msg.writer,
            });
          } else if (msg.type === 'error') {
            if (msg.code === 'writer_busy') {
              setBanner('Write access was transferred to another client. The terminal is read-only.');
              setMode('ro');
              return;
            }
            setBanner(msg.message || 'Terminal error');
          }
        } catch {
          /* non-JSON text frame: ignore */
        }
      }
    };

    ws.onclose = () => {
      if (unmountRef.current || myGen !== genRef.current) return;
      setConnected(false);
      terminalRef.current?.write('\r\n\x1b[90m[Connection closed]\x1b[0m\r\n');
      applyAttachFailure(myGen);
    };

    ws.onerror = () => {
      // Handshake failure; onclose follows and drives the failure handling.
    };
  };

  // Initialize the xterm instance once.
  useEffect(() => {
    unmountRef.current = false;
    if (!termRef.current) return;

    const { term, fitAddon } = createXterm(termRef.current);

    terminalRef.current = term;
    fitAddonRef.current = fitAddon;

    const dataDisposable = term.onData((data) => {
      if (modeRef.current !== 'rw') return;
      const ws = wsRef.current;
      if (ws?.readyState === WebSocket.OPEN) {
        ws.send(new TextEncoder().encode(data));
      }
    });

    const resizeDisposable = term.onResize(({ cols, rows }) => {
      const ws = wsRef.current;
      if (ws?.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: 'resize', cols, rows }));
      }
    });

    return () => {
      unmountRef.current = true;
      genRef.current += 1;
      clearReconnectTimer();
      dataDisposable?.dispose();
      resizeDisposable?.dispose();
      if (wsRef.current) {
        const old = wsRef.current;
        old.onopen = old.onmessage = old.onclose = old.onerror = null;
        try { old.close(); } catch { /* already closed */ }
        wsRef.current = null;
      }
      term.dispose();
      terminalRef.current = null;
      fitAddonRef.current = null;
      setConnected(false);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // (Re)connect on mount, on mode changes, and whenever the page's polled
  // session data changes (phase flipping to Running unblocks the attach).
  useEffect(() => {
    if (unmountRef.current) return;
    if (!exists) {
      if (wsRef.current) {
        const old = wsRef.current;
        old.onopen = old.onmessage = old.onclose = old.onerror = null;
        try { old.close(); } catch { /* already closed */ }
        wsRef.current = null;
      }
      clearReconnectTimer();
      setConnected(false);
      setAttachError({ code: 'session_not_found' });
      return;
    }
    const running = !phase || phase === 'Running';
    if (!running && mode === 'ro') {
      setAttachError({ code: 'not_running' });
      return;
    }
    const dialKey = `${namespace}|${sessionName}|${mode}|${exists}|${running}`;
    if (dialKeyRef.current === dialKey && wsRef.current) return;
    dialKeyRef.current = dialKey;
    clearReconnectTimer();
    setReconnecting(false);
    connectFor(mode, genRef.current);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [namespace, sessionName, mode, exists, phase]);

  // Retry button: drop the sticky error and dial again.
  const retry = () => {
    attemptsRef.current = 0;
    dialKeyRef.current = '';
    setAttachError(null);
    setBanner(null);
    setReconnecting(false);
    connectFor(modeRef.current, genRef.current);
  };

  // Re-fit when maximized state changes.
  useEffect(() => {
    const timer = setTimeout(() => fitAddonRef.current?.fit(), 100);
    return () => clearTimeout(timer);
  }, [maximized]);

  useEffect(() => {
    const handleResize = () => fitAddonRef.current?.fit();
    window.addEventListener('resize', handleResize);
    return () => window.removeEventListener('resize', handleResize);
  }, []);

  // Ctrl+Esc exits maximized.
  useEffect(() => {
    if (!maximized) return;
    const handler = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && e.ctrlKey) {
        e.stopPropagation();
        setMaximized(false);
      }
    };
    document.addEventListener('keydown', handler, true);
    return () => document.removeEventListener('keydown', handler, true);
  }, [maximized]);

  const showEmptyState = !connected && !reconnecting && !!attachError;

  const statusLine = state && connected
    ? [
        state.status,
        state.status === 'restarting' && state.restart_count != null
          ? `restarting (${state.restart_count})`
          : null,
        state.pid != null ? `pid ${state.pid}` : null,
        state.uptime_secs != null ? `uptime ${formatSeconds(state.uptime_secs)}` : null,
        state.last_exit_reason ? `last exit: ${state.last_exit_reason}` : null,
      ].filter(Boolean).join(' · ')
    : null;

  // Keep the xterm container mounted so transitioning out of the empty state
  // does not detach xterm from the DOM.
  useEffect(() => {
    if (!showEmptyState) {
      fitAddonRef.current?.fit();
    }
  }, [showEmptyState]);

  const terminalBody = (
    <div className="flex-1 min-h-0 flex flex-col min-w-0 w-full">
      {showEmptyState && (
        <div className="flex-1 min-h-0 flex items-center justify-center p-6 w-full min-w-0">
          <div className="w-full max-w-md text-center space-y-3">
            <div className="w-10 h-10 mx-auto rounded-full bg-amber-500/10 border border-amber-500/20 flex items-center justify-center">
              <svg className="w-5 h-5 text-amber-400" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round">
                <path d="M12 9v4M12 17h.01" />
                <path d="M10.29 3.86 1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0Z" />
              </svg>
            </div>
            <div>
              <p className="text-sm font-medium text-stone-200">
                {attachError.code === 'session_not_found' && 'Session not found'}
                {attachError.code === 'not_running' && 'Session is not running'}
              </p>
              <p className="text-xs text-stone-500 mt-1">
                {attachError.code === 'not_running'
                  ? 'Start the session to attach a terminal. The log remains available.'
                  : 'The session does not exist.'}
              </p>
            </div>
            <div className="flex items-center justify-center gap-2">
              {attachError.code !== 'session_not_found' && (
                <button
                  onClick={retry}
                  className="px-3 py-1.5 text-xs font-medium text-white bg-emerald-700 rounded-lg hover:bg-emerald-800"
                >
                  Retry
                </button>
              )}
              {onViewLog && (
                <button
                  onClick={onViewLog}
                  className="px-3 py-1.5 text-xs font-medium text-stone-300 bg-stone-800 border border-stone-700 rounded-lg hover:bg-stone-700"
                >
                  View Log
                </button>
              )}
            </div>
          </div>
        </div>
      )}
      <div ref={termRef} className={showEmptyState ? 'hidden' : 'flex-1 min-h-0 min-w-0 w-full'} />
    </div>
  );

  return (
    <>
      {maximized && (
        <div className="fixed inset-0 z-40 bg-black/60 backdrop-blur-sm" style={{ animation: 'fade-in 0.15s ease-out' }} />
      )}

      <div
        className={
          maximized
            ? 'always-dark fixed inset-3 z-50 bg-stone-950 flex flex-col rounded-2xl overflow-hidden shadow-2xl ring-1 ring-white/10'
            : 'always-dark bg-stone-950 rounded-xl overflow-hidden border border-stone-800 flex flex-col w-full min-w-0 max-w-full'
        }
        style={maximized ? { animation: 'panel-maximize 0.2s cubic-bezier(0.16, 1, 0.3, 1)' } : undefined}
      >
        {/* Header bar */}
        <div className="px-3 sm:px-4 py-2 bg-stone-900/80 flex items-center justify-between gap-2 flex-shrink-0 border-b border-stone-800/60">
          <div className="flex items-center space-x-2.5 min-w-0">
            <span className={`inline-block w-1.5 h-1.5 rounded-full ${connected ? 'bg-emerald-400' : 'bg-stone-600 animate-pulse'}`} />
            <span className="text-[11px] font-display font-medium text-stone-500">Session Terminal</span>
            <span className="text-[11px] text-stone-400 font-mono truncate" title={sessionName}>{title || sessionName}</span>
            {mode === 'ro' ? (
              <span className="px-1.5 py-0.5 rounded text-[10px] font-semibold bg-stone-700/60 text-stone-300 border border-stone-600/50">
                Read-only
              </span>
            ) : (
              <span className="px-1.5 py-0.5 rounded text-[10px] font-semibold bg-emerald-500/15 text-emerald-400 border border-emerald-500/30">
                Write Access
              </span>
            )}
          </div>
          <div className="flex items-center flex-shrink-0">
            <div className="hidden md:block w-px h-4 bg-stone-700/50 mx-1.5" />
            {mode === 'ro' ? (
              <button
                onClick={() => setMode('rw')}
                className="px-2 sm:px-2.5 py-1 text-[11px] font-medium text-white bg-emerald-700 rounded-md hover:bg-emerald-800"
                title={state?.writer ? 'Another client has write access' : 'Acquire write access to this session terminal'}
              >
                <span className="md:hidden">RW</span>
                <span className="hidden md:inline">Acquire Write Access</span>
              </button>
            ) : (
              <button
                onClick={() => setMode('ro')}
                className="px-2 sm:px-2.5 py-1 text-[11px] font-medium text-stone-300 bg-stone-800 border border-stone-600/50 rounded-md hover:bg-stone-700"
                title="Release write access"
              >
                <span className="md:hidden">RO</span>
                <span className="hidden md:inline">Release</span>
              </button>
            )}
            <button
              onClick={() => setMaximized((v) => !v)}
              className="p-1.5 ml-1.5 rounded-md text-stone-500 hover:text-stone-300 hover:bg-white/5 transition-colors"
              title={maximized ? 'Restore (Ctrl+Esc)' : 'Maximize'}
            >
              {maximized ? (
                <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                  <polyline points="4 14 10 14 10 20" />
                  <polyline points="20 10 14 10 14 4" />
                  <line x1="14" y1="10" x2="21" y2="3" />
                  <line x1="3" y1="21" x2="10" y2="14" />
                </svg>
              ) : (
                <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                  <polyline points="15 3 21 3 21 9" />
                  <polyline points="9 21 3 21 3 15" />
                  <line x1="21" y1="3" x2="14" y2="10" />
                  <line x1="3" y1="21" x2="10" y2="14" />
                </svg>
              )}
            </button>
          </div>
        </div>

        {/* State / status line */}
        {(statusLine || banner || reconnecting) && (
          <div className="px-3 sm:px-4 py-1.5 bg-stone-900/50 border-b border-stone-800/60 flex items-center gap-3 flex-wrap">
            {statusLine && (
              <span className="text-[11px] font-mono text-stone-400 truncate">{statusLine}</span>
            )}
            {banner && (
              <span className="text-[11px] text-amber-400 truncate">{banner}</span>
            )}
            {reconnecting && (
              <span className="text-[11px] text-stone-500">reconnecting…</span>
            )}
          </div>
        )}

        {/* Terminal container */}
        <div
          className={maximized ? 'flex-1 min-h-0 flex flex-col w-full min-w-0' : 'flex flex-col w-full min-w-0 max-w-full'}
          style={maximized ? undefined : { height: '480px' }}
        >
          {terminalBody}
        </div>
      </div>
    </>
  );
}

export default SessionTerminal;
