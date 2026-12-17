import React, { useEffect, useState } from 'react';
import { getOidcInfo, setToken, startLogin, type OidcInfo } from '../auth';
import logoImg from '../assets/logo.png';

interface LoginPageProps {
  /** Called after a bearer token was stored; the gate then re-checks it. */
  onToken: () => void;
  /** Set when a stored token or session was refused. */
  rejected?: boolean;
  /** The server's reason for a refused token, shown verbatim when present. */
  authError?: string;
}

/** Full-screen sign-in. Nothing of the application is rendered behind it. */
const LOGIN_ERRORS: Record<string, string> = {
  not_allowed: 'This account is not allowed to use the dashboard.',
  expired: 'The login took too long. Start again.',
  provider: 'The identity provider refused or could not be reached. Try again.',
  failed: 'The login could not be completed. Try again.',
};

export default function LoginPage({ onToken, rejected, authError }: LoginPageProps) {
  const [loginError] = useState(() => {
    const code = new URLSearchParams(window.location.search).get('login_error');
    if (code) {
      const url = new URL(window.location.href);
      url.searchParams.delete('login_error');
      window.history.replaceState(null, '', url.pathname + url.search + url.hash);
    }
    return code ? LOGIN_ERRORS[code] ?? LOGIN_ERRORS.failed : '';
  });
  const [oidc, setOidc] = useState<OidcInfo | null>(null);
  const [showToken, setShowToken] = useState(false);
  const [token, setTokenValue] = useState('');

  useEffect(() => {
    let cancelled = false;
    void getOidcInfo()
      .then((info) => {
        if (!cancelled) setOidc(info);
      })
      .catch(() => {
        if (!cancelled) setOidc({ enabled: false });
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const useToken = oidc !== null && (!oidc.enabled || showToken);

  const submit = (e: React.FormEvent) => {
    e.preventDefault();
    setToken(token.trim());
    setTokenValue('');
    onToken();
  };

  return (
    <div className="min-h-screen flex items-center justify-center bg-surface-50 px-4 font-body">
      <div className="w-full max-w-sm rounded-2xl bg-white p-8 shadow-card">
        <div className="flex items-center gap-3">
          <img src={logoImg} alt="" className="h-9 w-9 rounded-lg" />
          <span className="font-display text-xl font-semibold text-stone-900">kubeadp</span>
        </div>
        <h1 className="mt-6 text-lg font-display font-semibold text-stone-900">Sign In</h1>
        <p className="mt-1 text-sm text-stone-500">
          {rejected ? 'Your session ended or was refused. Sign in again to continue.' : 'Sign in to continue.'}
        </p>

        {(authError || loginError) && (
          <p role="alert" className="mt-4 rounded-lg bg-red-50 px-3 py-2 text-sm text-red-700">
            {authError || loginError}
          </p>
        )}

        {oidc === null && <p className="mt-6 text-sm text-stone-400">Loading…</p>}

        {oidc?.enabled && (
          <div className="mt-6">
            <button
              type="button"
              onClick={startLogin}
              className="w-full rounded-lg bg-primary-600 px-4 py-2.5 text-sm font-medium text-white hover:bg-primary-700"
            >
              Sign in with SSO
            </button>
            <p className="mt-2 text-xs text-stone-400 break-all">{oidc.issuer}</p>
            {!showToken && (
              <button
                type="button"
                onClick={() => setShowToken(true)}
                className="mt-5 text-xs text-stone-500 underline"
              >
                Use a Kubernetes bearer token instead
              </button>
            )}
          </div>
        )}

        {useToken && (
          <form onSubmit={submit} className="mt-6" aria-label="Sign in with a token">
            <label htmlFor="bearer-token" className="block text-xs font-medium text-stone-500">
              Kubernetes bearer token
            </label>
            <input
              id="bearer-token"
              type="password"
              autoFocus={!oidc?.enabled}
              value={token}
              onChange={(e) => setTokenValue(e.target.value)}
              placeholder="Bearer token"
              className="mt-1.5 w-full rounded-lg border border-stone-200 px-3 py-2 font-mono text-xs"
            />
            <button
              type="submit"
              disabled={!token.trim()}
              className="mt-4 w-full rounded-lg bg-primary-600 px-4 py-2.5 text-sm font-medium text-white hover:bg-primary-700 disabled:opacity-40"
            >
              Sign in
            </button>
          </form>
        )}
      </div>
    </div>
  );
}
