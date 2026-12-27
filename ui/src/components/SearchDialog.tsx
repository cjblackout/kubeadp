// Copyright Contributors to the kubeadp project

import React, { useEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { useLocation, useNavigate } from 'react-router-dom';
import { useQueries, useQuery } from '@tanstack/react-query';
import api, { isForbiddenError } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { fetchAllPages, LIST_PAGE_SIZE } from '../hooks/useListAll';

interface Hit {
  kind: string;
  name: string;
  displayName?: string;
  namespace?: string;
  to: string;
}

const MAX_HITS = 50;
const page = (offset: number) => ({ limit: LIST_PAGE_SIZE, offset });

/** What the search covers. A kind the caller may not list is left out. */
const SOURCES: { kind: string; load: (ns?: string) => Promise<Hit[]> }[] = [
  {
    kind: 'Agent',
    load: async (ns) =>
      (await fetchAllPages((o) => (ns ? api.listAgents(ns, page(o)) : api.listAllAgents(page(o))).then((r) => ({ items: r.agents, total: r.total })))).map(
        (a) => ({ kind: 'Agent', name: a.name, namespace: a.namespace, to: `/agents/${a.namespace}/${a.name}` }),
      ),
  },
  {
    kind: 'Job',
    load: async (ns) =>
      (await fetchAllPages((o) => (ns ? api.listJobs(ns, page(o)) : api.listAllJobs(page(o))).then((r) => ({ items: r.jobs, total: r.total })))).map(
        (j) => ({
          kind: 'Job',
          name: j.name,
          displayName: j.displayName,
          namespace: j.namespace,
          to: `/jobs/${j.namespace}/${j.name}`,
        }),
      ),
  },
  {
    kind: 'Cron Job',
    load: async (ns) =>
      (
        await fetchAllPages((o) => (ns ? api.listCronJobs(ns, page(o)) : api.listAllCronJobs(page(o))).then((r) => ({ items: r.cronJobs, total: r.total })))
      ).map((c) => ({
        kind: 'Cron Job',
        name: c.name,
        namespace: c.namespace,
        to: `/cronjobs/${c.namespace}/${c.name}`,
      })),
  },
  {
    kind: 'Template',
    load: async (ns) =>
      (
        await fetchAllPages((o) =>
          (ns ? api.listAgentTemplates(ns, page(o)) : api.listAllAgentTemplates(page(o))).then((r) => ({ items: r.templates, total: r.total })),
        )
      ).map((t) => ({
        kind: 'Template',
        name: t.name,
        namespace: t.namespace,
        to: `/templates/${t.namespace}/${t.name}`,
      })),
  },
  {
    kind: 'Session',
    load: async (ns) =>
      (
        await fetchAllPages((o) =>
          (ns ? api.listAgentSessions(ns, page(o)) : api.listAllAgentSessions(page(o))).then((r) => ({ items: r.sessions, total: r.total })),
        )
      ).map((s) => ({
        kind: 'Session',
        name: s.name,
        displayName: s.displayName,
        namespace: s.namespace,
        to: `/agents/${s.namespace}/${s.agentName}?session=${encodeURIComponent(s.name)}`,
      })),
  },
];

/** Kinds the server lists per namespace only. */
const NAMESPACED: { kind: string; load: (ns: string) => Promise<Hit[]> }[] = [
  {
    kind: 'Project',
    load: async (ns) =>
      (await api.listProjects(ns)).projects.map((p) => ({
        kind: 'Project',
        name: p.name,
        displayName: p.displayName,
        namespace: ns,
        to: `/projects/${ns}/${p.name}`,
      })),
  },
  {
    kind: 'Team',
    load: async (ns) =>
      (await api.listTeams(ns, { limit: LIST_PAGE_SIZE })).teams.map((t) => ({
        kind: 'Team',
        name: t.group,
        displayName: t.displayName,
        namespace: ns,
        to: `/teams/${ns}/${t.group}`,
      })),
  },
];

/** The hits of all namespaces; who may not list those gets the selected namespace. */
async function loadAllowed(load: (ns?: string) => Promise<Hit[]>, selected?: string): Promise<Hit[]> {
  try {
    return await load();
  } catch (error) {
    if (selected && isForbiddenError(error)) return load(selected);
    throw error;
  }
}

/** Hits whose names contain every word; a name that starts with the text comes first. */
export function rankHits(hits: Hit[], text: string): Hit[] {
  const query = text.trim().toLowerCase();
  if (!query) return [];
  const words = query.split(/\s+/);
  const score = (h: Hit) => {
    const names = [h.name, h.displayName ?? ''].map((n) => n.toLowerCase());
    if (names.includes(query)) return 0;
    return names.some((n) => n.startsWith(query)) ? 1 : 2;
  };
  return hits
    .filter((h) => {
      const all = `${h.kind} ${h.name} ${h.displayName ?? ''} ${h.namespace ?? ''}`.toLowerCase();
      return words.every((w) => all.includes(w));
    })
    .sort((a, b) => score(a) - score(b) || a.name.localeCompare(b.name))
    .slice(0, MAX_HITS);
}

/** Search over all namespaces, opened with Ctrl+K or the button in the header. */
export default function SearchDialog() {
  const [open, setOpen] = useState(false);
  const [text, setText] = useState('');
  const [active, setActive] = useState(0);
  const listRef = useRef<HTMLUListElement>(null);
  const openerRef = useRef<HTMLElement | null>(null);
  const navigate = useNavigate();
  const location = useLocation();

  const show = () => {
    openerRef.current = document.activeElement as HTMLElement | null;
    setText('');
    setActive(0);
    setOpen(true);
  };
  const close = () => {
    setOpen(false);
    openerRef.current?.focus?.();
  };

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey && e.key.toLowerCase() === 'k') {
        // The terminal of a session keeps its own Ctrl+K.
        if ((e.target as HTMLElement | null)?.closest?.('.xterm')) return;
        e.preventDefault();
        show();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);

  useEffect(() => setOpen(false), [location.pathname, location.search]);

  const { namespace, isAllNamespaces } = useNamespace();
  const selectedNamespace = isAllNamespaces ? undefined : namespace;
  const { data: namespacesData } = useQuery({
    queryKey: ['namespaces'],
    queryFn: () => api.getNamespaces(),
    enabled: open,
  });
  const options = { enabled: open, staleTime: 30_000, retry: false as const };
  const queries = useQueries({
    queries: [
      ...SOURCES.map((s) => ({
        queryKey: ['search', s.kind, 'all', selectedNamespace],
        queryFn: () => loadAllowed(s.load, selectedNamespace),
        ...options,
      })),
      ...(namespacesData?.namespaces ?? (selectedNamespace ? [selectedNamespace] : [])).flatMap((ns) =>
        NAMESPACED.map((s) => ({ queryKey: ['search', s.kind, ns], queryFn: () => s.load(ns), ...options })),
      ),
    ],
  });
  const loading = queries.some((q) => q.isLoading);
  const loaded = queries.map((q) => q.dataUpdatedAt).join();
  const hits = useMemo(
    () => rankHits(queries.flatMap((q) => q.data ?? []), text),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [loaded, text],
  );
  const selected = Math.min(active, Math.max(0, hits.length - 1));

  useEffect(() => {
    listRef.current?.children[selected]?.scrollIntoView?.({ block: 'nearest' });
  }, [selected]);

  const go = (hit: Hit) => {
    setOpen(false);
    navigate(hit.to);
  };

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === 'Escape') {
      e.preventDefault();
      close();
    } else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      if (hits.length > 0) setActive((selected + (e.key === 'ArrowDown' ? 1 : hits.length - 1)) % hits.length);
    } else if (e.key === 'Enter' && hits[selected]) {
      e.preventDefault();
      go(hits[selected]);
    } else if (e.key === 'Tab') {
      // The text box is the only control; the results follow the arrow keys.
      e.preventDefault();
    }
  };

  return (
    <>
      <button
        type="button"
        onClick={show}
        aria-label="Search"
        title="Search (Ctrl+K)"
        className="inline-flex items-center justify-center shrink-0 gap-2 h-9 w-9 sm:w-auto sm:px-3 rounded-lg border border-stone-200 bg-white text-xs text-stone-500 hover:text-stone-800 hover:bg-stone-50 transition-colors"
      >
        <SearchIcon />
        <span className="hidden sm:inline">Search</span>
        <kbd className="hidden sm:inline font-mono text-[11px] text-stone-500">Ctrl+K</kbd>
      </button>
      {open &&
        createPortal(
          <div
            className="fixed inset-0 z-50 flex items-start justify-center bg-black/40 px-4 pt-[12vh]"
            onMouseDown={(e) => e.target === e.currentTarget && close()}
          >
            <div
              role="dialog"
              aria-modal="true"
              aria-label="Search"
              onKeyDown={onKeyDown}
              className="w-full max-w-xl overflow-hidden rounded-xl border border-stone-200 bg-white shadow-xl"
            >
              <div className="flex items-center gap-2 border-b border-stone-200 px-4 text-stone-400">
                <SearchIcon />
                <input
                  autoFocus
                  type="text"
                  role="combobox"
                  aria-expanded={hits.length > 0}
                  aria-controls="search-results"
                  aria-activedescendant={hits.length > 0 ? `search-hit-${selected}` : undefined}
                  aria-label="Search all namespaces"
                  value={text}
                  onChange={(e) => {
                    setText(e.target.value);
                    setActive(0);
                  }}
                  placeholder="Name, kind or namespace"
                  className="w-full bg-transparent py-3 text-sm text-stone-800 placeholder:text-stone-400 focus:outline-none"
                />
              </div>
              <ul ref={listRef} id="search-results" role="listbox" aria-label="Results" className="max-h-[50vh] overflow-y-auto">
                {hits.map((hit, i) => (
                  <li
                    key={`${hit.kind}/${hit.namespace}/${hit.name}`}
                    id={`search-hit-${i}`}
                    role="option"
                    aria-selected={i === selected}
                    onMouseMove={() => setActive(i)}
                    onClick={() => go(hit)}
                    className={`flex cursor-pointer items-center gap-3 px-4 py-2.5 ${i === selected ? 'bg-stone-100' : ''}`}
                  >
                    <span className="w-20 shrink-0 text-xs text-stone-500">{hit.kind}</span>
                    <span className="min-w-0 flex-1 truncate text-sm text-stone-800">
                      {hit.displayName || hit.name}
                      {hit.displayName && hit.displayName !== hit.name && (
                        <span className="ml-2 font-mono text-xs text-stone-500">{hit.name}</span>
                      )}
                    </span>
                    <span className="shrink-0 font-mono text-xs text-stone-500">{hit.namespace}</span>
                  </li>
                ))}
              </ul>
              {text.trim() && hits.length === 0 && (
                <p role="status" className="px-4 py-6 text-center text-sm text-stone-500">
                  {loading ? 'Loading...' : 'No results.'}
                </p>
              )}
            </div>
          </div>,
          document.body,
        )}
    </>
  );
}

function SearchIcon() {
  return (
    <svg className="h-4 w-4 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true">
      <path d="M21 21l-6-6m2-5a7 7 0 11-14 0 7 7 0 0114 0z" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}
