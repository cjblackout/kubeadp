import React, { createContext, useContext, useState, useCallback } from 'react';
import { getNamespaceCookie, setNamespaceCookie } from '../utils/cookies';

export const ALL_NAMESPACES = '__all__';
export const ALL_NAMESPACES_LABEL = 'All Namespaces';

export function formatNamespaceLabel(ns?: string | null): string {
  if (!ns || ns === ALL_NAMESPACES) {
    return ALL_NAMESPACES_LABEL;
  }
  return ns;
}

const LAST_NAMESPACE_KEY = 'kubeadp:last-namespace';

function lastNamespace(): string {
  try {
    return localStorage.getItem(LAST_NAMESPACE_KEY) || 'default';
  } catch {
    return 'default';
  }
}

interface NamespaceContextValue {
  namespace: string;
  setNamespace: (ns: string) => void;
  isAllNamespaces: boolean;
  /** Where create forms start: the filter, or under All Namespaces the last one chosen. */
  formNamespace: string;
  ALL_NAMESPACES: string;
}

const NamespaceContext = createContext<NamespaceContextValue | null>(null);

export function NamespaceProvider({ children }: { children: React.ReactNode }) {
  const [namespace, setNamespaceState] = useState(() => {
    return getNamespaceCookie() || ALL_NAMESPACES;
  });

  const setNamespace = useCallback((ns: string) => {
    setNamespaceState(ns);
    setNamespaceCookie(ns);
    if (ns === ALL_NAMESPACES) return;
    try {
      localStorage.setItem(LAST_NAMESPACE_KEY, ns);
    } catch {
      // ignore storage errors
    }
  }, []);

  return (
    <NamespaceContext.Provider
      value={{
        namespace,
        setNamespace,
        isAllNamespaces: namespace === ALL_NAMESPACES,
        formNamespace: namespace === ALL_NAMESPACES ? lastNamespace() : namespace,
        ALL_NAMESPACES,
      }}
    >
      {children}
    </NamespaceContext.Provider>
  );
}

export function useNamespace() {
  const ctx = useContext(NamespaceContext);
  if (!ctx) {
    throw new Error('useNamespace must be used within a NamespaceProvider');
  }
  return ctx;
}
