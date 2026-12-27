import { useCallback, useEffect, useState } from 'react';
import { useLocation } from 'react-router-dom';

/** Tab of a page kept in the address: a link or an edited address with `#tab` opens that tab. */
export function useHashTab<T extends string>(tabs: readonly T[], fallback: T) {
  const location = useLocation();
  const fromHash = tabs.find((tab) => `#${tab}` === location.hash);
  const [tab, setTab] = useState<T>(fromHash ?? fallback);

  // Depends on the location itself: opening the same address again is a navigation too.
  useEffect(() => {
    if (fromHash) setTab(fromHash);
  }, [location, fromHash]);

  const changeTab = useCallback(
    (next: T) => {
      setTab(next);
      // No new history entry for a change of the tab.
      window.history.replaceState(null, '', `${location.pathname}#${next}`);
    },
    [location.pathname],
  );

  return [tab, changeTab, setTab] as const;
}
