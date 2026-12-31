import React, { useState, useEffect } from 'react';
import { useParams } from 'react-router-dom';
import { useXtermSocket } from '../components/TerminalShell';

interface ShareInfo {
  sessionName: string;
  agentName: string;
  namespace: string;
  readOnly: boolean;
  expiresAt?: string;
}

type ConnectionState = 'connecting' | 'connected' | 'disconnected' | 'error';

function formatExpiry(expiresAt: string): { text: string; isExpired: boolean; isUrgent: boolean } {
  const now = Date.now();
  const expiry = new Date(expiresAt).getTime();
  const diff = expiry - now;

  if (diff <= 0) {
    return { text: 'Expired', isExpired: true, isUrgent: true };
  }

  const minutes = Math.floor(diff / 60000);
  const hours = Math.floor(minutes / 60);
  const days = Math.floor(hours / 24);

  let text: string;
  if (days > 0) {
    text = `Expires in ${days}d ${hours % 24}h`;
  } else if (hours > 0) {
    text = `Expires in ${hours}h ${minutes % 60}m`;
  } else {
    text = `Expires in ${minutes}m`;
  }

  return { text, isExpired: false, isUrgent: hours < 1 };
}

function ShareTerminalPage() {
  const { token } = useParams<{ token: string }>();
  const [shareInfo, setShareInfo] = useState<ShareInfo | null>(null);
  const [connectionState, setConnectionState] = useState<ConnectionState>('connecting');
  const [errorMessage, setErrorMessage] = useState('');
  const [isMaximized, setIsMaximized] = useState(false);

  // Fetch share info
  useEffect(() => {
    if (!token) return;

    fetch(`/s/${token}/info`)
      .then(async (res) => {
        if (!res.ok) {
          const data = await res.json().catch(() => ({ message: 'Invalid or expired share link' }));
          throw new Error(data.message || 'Invalid or expired share link');
        }
        return res.json().catch(() => {
          throw new Error('Invalid or expired share link');
        });
      })
      .then((info: ShareInfo) => {
        setShareInfo(info);
      })
      .catch((err) => {
        setConnectionState('error');
        setErrorMessage(err.message);
      });
  }, [token]);

  const protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
  const wsUrl = token ? `${protocol}//${location.host}/s/${token}/terminal` : '';

  const { containerRef: termRef, fit } = useXtermSocket({
    active: Boolean(shareInfo && token),
    url: wsUrl,
    writable: Boolean(shareInfo && !shareInfo.readOnly),
    onOpen: () => setConnectionState('connected'),
    onClose: (event, term) => {
      setConnectionState('disconnected');
      term.write(
        event.code === 1011
          ? '\r\n\x1b[90m[Session ended with error]\x1b[0m\r\n'
          : '\r\n\x1b[90m[Session ended]\x1b[0m\r\n',
      );
    },
    onError: (term) => {
      setConnectionState('error');
      setErrorMessage('Connection error');
      term.write('\r\n\x1b[31m[Connection error]\x1b[0m\r\n');
    },
  });

  // Re-fit on maximize/restore
  useEffect(() => {
    const timer = setTimeout(() => fit(), 200);
    return () => clearTimeout(timer);
  }, [isMaximized]);

  // Error state
  if (connectionState === 'error' && !shareInfo) {
    return (
      <div className="always-dark min-h-screen bg-stone-950 flex items-center justify-center">
        <div className="text-center max-w-md px-6">
          <div className="w-14 h-14 rounded-2xl bg-red-500/10 border border-red-500/20 flex items-center justify-center mx-auto mb-5">
            <svg className="w-6 h-6 text-red-400" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round">
              <circle cx="12" cy="12" r="10" />
              <line x1="15" y1="9" x2="9" y2="15" />
              <line x1="9" y1="9" x2="15" y2="15" />
            </svg>
          </div>
          <h1 className="text-lg font-medium text-stone-200 mb-2">Share Link Unavailable</h1>
          <p className="text-sm text-stone-400">{errorMessage || 'This share link is invalid or has expired.'}</p>
        </div>
      </div>
    );
  }

  // Loading state
  if (!shareInfo) {
    return (
      <div className="always-dark min-h-screen bg-stone-950 flex items-center justify-center">
        <div className="text-center">
          <div className="w-5 h-5 border-2 border-stone-700 border-t-emerald-400 rounded-full animate-spin mx-auto mb-3" />
          <p className="text-sm text-stone-400">Connecting...</p>
        </div>
      </div>
    );
  }

  const statusDot = {
    connecting: 'bg-amber-400 animate-pulse',
    connected: 'bg-emerald-400',
    disconnected: 'bg-stone-600',
    error: 'bg-red-400',
  }[connectionState];

  return (
    <div className={`always-dark bg-stone-950 flex flex-col ${isMaximized ? 'relative h-screen' : 'min-h-screen'}`}>
      {/* Header */}
      {!isMaximized && (
      <div className="px-4 py-2.5 bg-stone-900/80 flex items-center justify-between gap-3 flex-shrink-0 border-b border-stone-800/60">
        <div className="flex items-center space-x-3">
          <div className="flex items-center space-x-2">
            <span className={`inline-block w-1.5 h-1.5 rounded-full ${statusDot}`} />
            <span className="text-[11px] font-medium text-stone-400">Terminal</span>
          </div>
          <span className="text-sm text-stone-300 font-mono">{shareInfo.sessionName}</span>
          {shareInfo.readOnly && (
            <span className="text-[11px] font-medium px-2 py-0.5 rounded bg-stone-700 text-stone-200">Read-Only</span>
          )}
          <span className="text-[11px] text-stone-400">{shareInfo.namespace}</span>
          {shareInfo.expiresAt && (() => {
            const expiry = formatExpiry(shareInfo.expiresAt);
            return (
              <span className={`text-[11px] px-2 py-0.5 rounded-md border font-medium ${
                expiry.isExpired
                  ? 'bg-red-500/10 text-red-400 border-red-500/20'
                  : expiry.isUrgent
                    ? 'bg-amber-500/10 text-amber-400 border-amber-500/20'
                    : 'bg-stone-800 text-stone-400 border-stone-700'
              }`}>
                {expiry.text}
              </span>
            );
          })()}
        </div>
        <div className="flex items-center space-x-1">
          <button
            onClick={() => setIsMaximized(!isMaximized)}
            className="p-1.5 rounded-md text-stone-400 hover:text-stone-200 hover:bg-white/5 transition-colors"
            title={isMaximized ? 'Restore' : 'Maximize'}
          >
            {isMaximized ? (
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
      )}

      {/* Terminal */}
      <div ref={termRef} className="flex-1 min-h-0" />

      {/* Restore control, floating over the terminal while maximized */}
      {isMaximized && (
        <button
          onClick={() => setIsMaximized(false)}
          className="absolute top-2 right-2 z-10 p-1.5 rounded-md bg-stone-800/80 text-stone-300 hover:text-white transition-colors"
          title="Restore"
        >
          <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
            <polyline points="4 14 10 14 10 20" />
            <polyline points="20 10 14 10 14 4" />
            <line x1="14" y1="10" x2="21" y2="3" />
            <line x1="3" y1="21" x2="10" y2="14" />
          </svg>
        </button>
      )}

      {/* Footer */}
      {!isMaximized && (
      <div className="px-4 py-1.5 bg-stone-900/50 border-t border-stone-800/40 flex items-center justify-between gap-3 flex-shrink-0">
        <span className="text-[10px] text-stone-400">Powered by kubeadp</span>
        <span className="text-[10px] text-stone-400 truncate max-w-xs">{shareInfo.agentName}</span>
      </div>
      )}
    </div>
  );
}

export default ShareTerminalPage;
