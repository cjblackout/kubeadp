import { useEffect, useState } from 'react';
import { CONNECTION_EVENT, connectionLost } from '../auth';

/** A full-width bar shown while the server cannot be reached: lists and logs keep their last state meanwhile. */
export default function ConnectionBanner() {
  const [lost, setLost] = useState(connectionLost);

  useEffect(() => {
    const update = () => setLost(connectionLost());
    const events = [CONNECTION_EVENT, 'online', 'offline'];
    events.forEach((name) => window.addEventListener(name, update));
    return () => events.forEach((name) => window.removeEventListener(name, update));
  }, []);

  if (!lost) return null;
  return (
    <div
      role="alert"
      data-testid="connection-banner"
      className="bg-amber-50 border-b border-amber-200 dark:bg-amber-950/60 dark:border-amber-800 px-4 py-1.5 text-xs text-amber-900 dark:text-amber-100 flex flex-wrap items-center justify-center gap-x-3 gap-y-1 text-center flex-shrink-0"
    >
      <span className="font-semibold">Connection Lost</span>
      <span className="text-amber-800 dark:text-amber-300">The page shows the last known state.</span>
    </div>
  );
}
