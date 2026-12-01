import React, { createContext, useCallback, useContext, useEffect, useRef, useState } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import type { AuthMode, ServerInfo } from '../api/client';
import { AUTH_REQUIRED_EVENT } from '../auth';
import LoginPage from '../pages/LoginPage';

type State = 'checking' | 'login' | 'ok';

const AuthModeContext = createContext<AuthMode | undefined>(undefined);

export function useAuthMode(): AuthMode | undefined {
  return useContext(AuthModeContext);
}

/**
 * Renders the application only for a signed-in user. While the server asks for
 * authentication the full-screen login is shown instead and nothing of the
 * application is mounted, so no data can show behind it. When a session ends,
 * cached data is dropped before the login appears.
 */
export default function AuthGate({ children }: { children: React.ReactNode }) {
  const queryClient = useQueryClient();
  const [state, setState] = useState<State>('checking');
  const [rejected, setRejected] = useState(false);
  const [authMode, setAuthMode] = useState<AuthMode | undefined>(undefined);
  const stateRef = useRef<State>('checking');
  stateRef.current = state;

  const check = useCallback(async () => {
    try {
      const r = await fetch('/api/v1/info');
      if (r.status === 401) {
        setState('login');
        return;
      }
      if (r.ok) {
        const info = (await r.json().catch(() => null)) as ServerInfo | null;
        if (info?.auth?.mode) {
          setAuthMode(info.auth.mode);
        }
      }
      setRejected(false);
      setState('ok');
    } catch {
      // Server unreachable: let the application show its own errors.
      setState('ok');
    }
  }, []);

  useEffect(() => {
    void check();
  }, [check]);

  useEffect(() => {
    const onRequired = () => {
      // The first check reports its own 401; only a later one means a session ended.
      if (stateRef.current === 'checking' || authMode === 'disabled') return;
      queryClient.clear();
      setRejected(true);
      setState('login');
    };
    window.addEventListener(AUTH_REQUIRED_EVENT, onRequired);
    return () => window.removeEventListener(AUTH_REQUIRED_EVENT, onRequired);
  }, [queryClient, authMode]);

  if (state === 'checking') {
    return <div className="min-h-screen bg-surface-50" aria-busy="true" />;
  }
  if (state === 'login') {
    return (
      <LoginPage
        rejected={rejected}
        onToken={() => {
          setState('checking');
          void check();
        }}
      />
    );
  }
  return <AuthModeContext.Provider value={authMode}>{children}</AuthModeContext.Provider>;
}
