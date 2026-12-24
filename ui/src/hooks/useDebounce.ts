// Copyright Contributors to the kubeadp project
import { useEffect, useState } from 'react';

/**
 * Returns a value that follows `value` but only changes after `delayMs` of
 * inactivity. Used to debounce typing before issuing requests.
 */
export function useDebouncedValue<T>(value: T, delayMs: number): T {
  const [debounced, setDebounced] = useState(value);

  useEffect(() => {
    const timer = setTimeout(() => setDebounced(value), delayMs);
    return () => clearTimeout(timer);
  }, [value, delayMs]);

  return debounced;
}
