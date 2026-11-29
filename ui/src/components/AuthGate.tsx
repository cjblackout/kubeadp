import React, { useCallback, useEffect, useRef, useState } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { AUTH_REQUIRED_EVENT } from '../auth';
import LoginPage from '../pages/LoginPage';

type State = 'checking' | 'login' | 'ok';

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
  const stateRef = useRef<State>('checking');
  stateRef.current = state;

  const check = useCallback(async () => {
    try {
      const r = await fetch('/api/v1/info');
      if (r.status === 401) {
        setState('login');
        return;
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
      if (stateRef.current === 'checking') return;
      queryClient.clear();
      setRejected(true);
      setState('login');
    };
    window.addEventListener(AUTH_REQUIRED_EVENT, onRequired);
    return () => window.removeEventListener(AUTH_REQUIRED_EVENT, onRequired);
  }, [queryClient]);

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
  return <>{children}</>;
}
