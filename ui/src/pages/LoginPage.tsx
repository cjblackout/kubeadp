import React, { useEffect, useState } from 'react';
import { getOidcInfo, refreshOidcInfo, setToken, startLogin, type OidcInfo } from '../auth';
import { formatTimeOfDay } from '../utils/time';
import { hintClass, monoInputClass } from '../lib/formStyles';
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
  not_allowed: 'This account is not permitted to use the dashboard.',
  expired: 'The login timed out. Try again.',
  provider: 'The identity provider rejected the request or is unreachable. Try again.',
  failed: 'The login could not be completed. Try again.',
};

// The server's last probe of the provider, in HH:MM:SS (providerCheckedAt is unix seconds).
function formatCheckedAt(unixSeconds?: number): string {
  if (!unixSeconds) return '';
  try {
    return formatTimeOfDay(new Date(unixSeconds * 1000));
  } catch {
    return '';
  }
}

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
  const [retrying, setRetrying] = useState(false);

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

  // The server reports the provider from its own last probe: when it is down,
  // say so instead of sending the browser to a provider that will not answer.
  const providerDown = oidc !== null && oidc.providerAvailable === false;
  const retryProvider = () => {
    setRetrying(true);
    void refreshOidcInfo().then((info) => {
      setOidc(info);
      setRetrying(false);
    });
  };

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
          {rejected ? 'Your session has expired or was rejected. Sign in again to continue.' : 'Sign in to continue.'}
        </p>

        {(authError || loginError) && (
          <p role="alert" className="mt-4 rounded-lg bg-red-50 px-3 py-2 text-sm text-red-700">
            {authError || loginError}
          </p>
        )}

        {oidc === null && <p className="mt-6 text-sm text-stone-400">Loading…</p>}

        {oidc?.enabled && (
          <div className="mt-6">
            {providerDown ? (
              <div
                role="alert"
                className="rounded-lg border border-amber-200 bg-amber-50 px-4 py-3 text-center dark:border-amber-800 dark:bg-amber-950/40"
              >
                <p className="text-sm font-semibold text-amber-900 dark:text-amber-100">Identity Provider Unavailable</p>
                {oidc.providerCheckedAt ? (
                  <p className="mt-1 text-xs text-amber-800 dark:text-amber-300">
                    Last checked {formatCheckedAt(oidc.providerCheckedAt)}
                  </p>
                ) : null}
                <button
                  type="button"
                  data-testid="login-provider-retry"
                  onClick={retryProvider}
                  disabled={retrying}
                  className="mt-3 w-full rounded-lg bg-primary-600 px-4 py-2 text-sm font-medium text-white hover:bg-primary-700 disabled:opacity-40"
                >
                  {retrying ? 'Checking…' : 'Retry'}
                </button>
              </div>
            ) : (
              <button
                type="button"
                onClick={startLogin}
                className="w-full rounded-lg bg-primary-600 px-4 py-2.5 text-sm font-medium text-white hover:bg-primary-700"
              >
                Sign in with SSO
              </button>
            )}
            <p className="mt-2 text-xs text-stone-400 break-all">{oidc.issuer}</p>
            {!showToken && (
              <button
                type="button"
                onClick={() => setShowToken(true)}
                className="mt-5 text-xs text-stone-500 underline"
              >
                Sign in with a Kubernetes token
              </button>
            )}
          </div>
        )}

        {useToken && (
          <form onSubmit={submit} className="mt-6" aria-label="Sign in with a token">
            <label htmlFor="bearer-token" className="block text-xs font-medium text-stone-500">
              Kubernetes Token
            </label>
            <input
              id="bearer-token"
              type="password"
              autoFocus={!oidc?.enabled}
              value={token}
              onChange={(e) => setTokenValue(e.target.value)}
              className={`mt-1.5 ${monoInputClass}`}
              autoComplete="off"
              aria-describedby="bearer-token-hint"
            />
            <p id="bearer-token-hint" className={hintClass}>
              Source <code className="font-mono">kubectl create token &lt;service account&gt;</code>
            </p>
            <button
              type="submit"
              disabled={!token.trim()}
              className="mt-4 w-full rounded-lg bg-primary-600 px-4 py-2.5 text-sm font-medium text-white hover:bg-primary-700 disabled:opacity-40"
            >
              Sign In
            </button>
          </form>
        )}
      </div>
    </div>
  );
}
