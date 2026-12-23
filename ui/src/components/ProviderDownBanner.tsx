import React, { useEffect, useState } from 'react';
import {
  PROVIDER_AVAILABLE_EVENT,
  PROVIDER_UNAVAILABLE_EVENT,
  providerDown,
  retryProviderNow,
} from '../auth';

function formatAttempt(at: number): string {
  try {
    return new Date(at).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' });
  } catch {
    return '';
  }
}

// A full-width bar (the same style as the auth notice) shown while the
// identity provider cannot be reached. The session stays; the page retries on
// growing intervals and offers a manual Retry.
function ProviderDownBanner() {
  const [at, setAt] = useState<number | null>(() => providerDown());

  useEffect(() => {
    const onDown = (e: Event) => setAt((e as CustomEvent<{ at: number }>).detail.at);
    const onUp = () => setAt(null);
    window.addEventListener(PROVIDER_UNAVAILABLE_EVENT, onDown);
    window.addEventListener(PROVIDER_AVAILABLE_EVENT, onUp);
    return () => {
      window.removeEventListener(PROVIDER_UNAVAILABLE_EVENT, onDown);
      window.removeEventListener(PROVIDER_AVAILABLE_EVENT, onUp);
    };
  }, []);

  if (at === null) return null;

  return (
    <div
      role="alert"
      data-testid="provider-down-banner"
      className="bg-amber-50 border-b border-amber-200 dark:bg-amber-950/60 dark:border-amber-800 px-4 py-1.5 text-xs text-amber-900 dark:text-amber-100 flex flex-wrap items-center justify-center gap-x-3 gap-y-1 text-center flex-shrink-0"
    >
      <span className="font-semibold">Identity Provider Unavailable</span>
      <span className="text-amber-800 dark:text-amber-300">Last attempt {formatAttempt(at)}</span>
      <button
        type="button"
        data-testid="provider-retry"
        onClick={() => retryProviderNow()}
        className="px-2 py-0.5 rounded border border-amber-300 bg-white/70 hover:bg-white dark:border-amber-700 dark:bg-amber-900/40 dark:hover:bg-amber-900/70 font-medium text-amber-900 dark:text-amber-100"
      >
        Retry
      </button>
    </div>
  );
}

export default ProviderDownBanner;
