import React, { useEffect, useState } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { AUTH_REQUIRED_EVENT, getToken, setToken } from '../auth';

/** Asks for a Kubernetes bearer token when the API answers 401. */
function LoginGate() {
  const queryClient = useQueryClient();
  const [open, setOpen] = useState(false);
  const [token, setTokenValue] = useState('');

  useEffect(() => {
    const onRequired = () => setOpen(true);
    window.addEventListener(AUTH_REQUIRED_EVENT, onRequired);
    return () => window.removeEventListener(AUTH_REQUIRED_EVENT, onRequired);
  }, []);

  if (!open) return null;

  const submit = (e: React.FormEvent) => {
    e.preventDefault();
    setToken(token.trim());
    setTokenValue('');
    setOpen(false);
    queryClient.invalidateQueries();
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40">
      <form
        onSubmit={submit}
        className="w-full max-w-md rounded-xl bg-white p-6 shadow-xl"
        aria-label="Sign in"
      >
        <h2 className="text-lg font-display font-semibold text-stone-900">Sign in</h2>
        <p className="mt-1 text-sm text-stone-500">
          {getToken()
            ? 'The stored token was rejected. Enter a valid Kubernetes bearer token.'
            : 'Enter a Kubernetes bearer token (for example a ServiceAccount token).'}
        </p>
        <input
          type="password"
          autoFocus
          value={token}
          onChange={(e) => setTokenValue(e.target.value)}
          placeholder="Bearer token"
          aria-label="Bearer token"
          className="mt-4 w-full rounded-lg border border-stone-200 px-3 py-2 font-mono text-xs"
        />
        <div className="mt-4 flex justify-end">
          <button
            type="submit"
            disabled={!token.trim()}
            className="always-dark rounded-lg bg-stone-900 px-4 py-2 text-sm text-white disabled:opacity-40"
          >
            Sign in
          </button>
        </div>
      </form>
    </div>
  );
}

export default LoginGate;
