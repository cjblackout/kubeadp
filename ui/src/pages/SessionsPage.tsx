import React, { useMemo, useState, useEffect } from 'react';
import { Link } from 'react-router-dom';
import { useQueries } from '@tanstack/react-query';
import api, { Agent, agentHostsSessions, AgentSession } from '../api/client';
import { EngineLabel } from '../components/EngineLabel';
import { useNamespace } from '../contexts/NamespaceContext';
import { useListAll, fetchAllPages, LIST_PAGE_SIZE } from '../hooks/useListAll';
import SessionDrawer from '../components/SessionDrawer';
import { ErrorState } from '../components/ErrorState';

const STORAGE_KEY = 'kubeadp:sessions-expanded';

function loadExpandedState(): Record<string, boolean> {
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === 'object' ? parsed : {};
  } catch {
    return {};
  }
}

export default function SessionsPage() {
  const { namespace, isAllNamespaces } = useNamespace();
  const [expanded, setExpanded] = useState<Record<string, boolean>>(() => loadExpandedState());

  useEffect(() => {
    try {
      localStorage.setItem(STORAGE_KEY, JSON.stringify(expanded));
    } catch {
      // ignore storage errors
    }
  }, [expanded]);

  const {
    data: agentsData,
    isLoading: agentsLoading,
    isError: agentsError,
    error: agentsErr,
    refetch: refetchAgents,
  } = useListAll<Agent>(
    ['agents', isAllNamespaces ? 'all' : namespace],
    (offset) =>
      (isAllNamespaces
        ? api.listAllAgents({ limit: LIST_PAGE_SIZE, offset })
        : api.listAgents(namespace, { limit: LIST_PAGE_SIZE, offset })
      ).then((res) => ({ items: res.agents, total: res.total })),
    { refetchInterval: 10000 },
  );

  const orchestrators = useMemo<Agent[]>(() => {
    const list = agentsData ?? [];
    return list.filter((a) => agentHostsSessions(a));
  }, [agentsData]);

  const namespaces = useMemo<string[]>(() => {
    const set = new Set<string>();
    for (const a of orchestrators) {
      if (a.namespace) set.add(a.namespace);
    }
    return Array.from(set).sort();
  }, [orchestrators]);

  const sessionQueries = useQueries({
    queries: namespaces.map((ns) => ({
      queryKey: ['agent-sessions', ns],
      queryFn: () =>
        fetchAllPages((offset) =>
          api.listAgentSessions(ns, { limit: LIST_PAGE_SIZE, offset }).then((res) => ({
            items: res.sessions,
            total: res.total,
          })),
        ),
      refetchInterval: 5000,
    })),
  });

  const sessionsLoading = sessionQueries.some((q) => q.isLoading);

  const sessionsByAgent = useMemo(() => {
    const map = new Map<string, AgentSession[]>();
    const seen = new Set<string>();
    sessionQueries.forEach((q, idx) => {
      const ns = namespaces[idx];
      const items = q.data ?? [];
      for (const s of items) {
        const agentName = s.spec?.agentRef;
        if (!agentName) continue;
        const itemNs = s.namespace || ns;
        const dedupeKey = `${itemNs}/${s.name}`;
        if (seen.has(dedupeKey)) continue;
        seen.add(dedupeKey);
        const key = `${itemNs}/${agentName}`;
        const arr = map.get(key) ?? [];
        arr.push(s);
        map.set(key, arr);
      }
    });
    return map;
  }, [sessionQueries, namespaces]);

  const orchestratorsWithSessions = useMemo(() => {
    return orchestrators
      .map((agent) => {
        const key = `${agent.namespace}/${agent.name}`;
        const sessions = sessionsByAgent.get(key) ?? [];
        return { agent, key, sessions };
      })
      .filter((entry) => entry.sessions.length > 0);
  }, [orchestrators, sessionsByAgent]);

  const isExpanded = (key: string) => expanded[key] ?? true;

  const toggleSection = (key: string) => {
    setExpanded((prev) => ({ ...prev, [key]: !(prev[key] ?? true) }));
  };

  if (agentsError) {
    return (
      <ErrorState
        error={agentsErr}
        resource="Sessions"
        onRetry={() => refetchAgents()}
      />
    );
  }

  const isLoading = agentsLoading || (orchestrators.length > 0 && sessionsLoading);

  return (
    <div className="animate-fade-in">
      <div className="sm:flex sm:items-center sm:justify-between gap-4 mb-6">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">
            Sessions
          </h2>
          <p className="mt-1 text-sm text-stone-500">
            Interactive sessions grouped by the agent that hosts them.
          </p>
        </div>
        <div className="mt-4 sm:mt-0 flex items-center gap-2">
          <Link
            to="/sessions/create"
            className="inline-flex items-center gap-2 px-4 py-2 text-sm font-medium rounded-lg bg-primary-500 text-white hover:bg-primary-600 transition-all shadow-sm"
          >
            <svg className="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5">
              <path d="M12 5v14M5 12h14" strokeLinecap="round" />
            </svg>
            New Session
          </Link>
        </div>
      </div>

      {isLoading ? (
        <div className="bg-white rounded-xl border border-stone-200 p-8 text-center text-sm text-stone-500 shadow-card">
          Loading sessions...
        </div>
      ) : orchestratorsWithSessions.length === 0 ? (
        <div className="bg-white rounded-xl border border-stone-200 p-10 text-center shadow-card">
          <p className="text-sm font-medium text-stone-800">No sessions yet</p>
          <p className="mt-1 text-xs text-stone-500">
            Agents with active or saved sessions will appear here.
          </p>
          <div className="mt-4">
            <Link
              to="/agents"
              className="inline-flex items-center gap-1.5 px-3.5 py-2 text-xs font-medium rounded-lg border border-stone-200 bg-white text-stone-700 hover:bg-stone-50 transition-colors"
            >
              View Agents
            </Link>
          </div>
        </div>
      ) : (
        <div className="space-y-4">
          {orchestratorsWithSessions.map(({ agent, key, sessions }) => {
            const open = isExpanded(key);
            const badges = (
              <>
                <span className="inline-flex items-center px-2 py-0.5 rounded-full text-[11px] font-medium whitespace-nowrap bg-indigo-50 text-indigo-700 border border-indigo-200/70">
                  Session Host
                </span>
                <span className="inline-flex items-center px-2 py-0.5 rounded text-[11px] font-mono whitespace-nowrap bg-stone-100 text-stone-700 border border-stone-200/70">
                  <EngineLabel engine={agent.engine || 'opencode'} />
                  {agent.engineSource === 'default' && (
                    <span className="text-stone-400 ml-1">(default)</span>
                  )}
                </span>
                {isAllNamespaces && (
                  <span className="font-mono text-xs text-stone-500 whitespace-nowrap">
                    {agent.namespace}
                  </span>
                )}
                <span className="inline-flex items-center px-2 py-0.5 rounded-full text-[11px] font-medium whitespace-nowrap bg-stone-200/70 text-stone-700">
                  {sessions.length} {sessions.length === 1 ? 'session' : 'sessions'}
                </span>
              </>
            );
            return (
              <section
                key={key}
                data-testid={`agent-sessions-section-${agent.name}`}
                className="bg-white rounded-xl border border-stone-200 overflow-hidden shadow-card"
              >
                <div className="px-5 py-3.5 bg-stone-50 border-b border-stone-200/80">
                  <div className="flex items-center gap-3 min-w-0">
                    <button
                      type="button"
                      onClick={() => toggleSection(key)}
                      aria-expanded={open}
                      className="flex items-center gap-2 sm:gap-3 min-w-0 min-h-10 sm:min-h-0 text-left flex-1"
                    >
                      <svg
                        className={`w-4 h-4 text-stone-400 shrink-0 transition-transform ${open ? 'rotate-90' : ''}`}
                        viewBox="0 0 24 24"
                        fill="none"
                        stroke="currentColor"
                        strokeWidth="2"
                      >
                        <path d="M9 18l6-6-6-6" strokeLinecap="round" strokeLinejoin="round" />
                      </svg>
                      <span className="min-w-0 font-display text-sm font-semibold text-stone-900 break-words sm:truncate">
                        {agent.name}
                      </span>
                      <span className="hidden sm:inline-flex items-center gap-1.5 min-w-0">
                        {badges}
                      </span>
                    </button>
                    <Link
                      to={`/agents/${agent.namespace}/${agent.name}`}
                      className="inline-flex items-center min-h-10 sm:min-h-0 text-xs font-medium text-primary-600 hover:text-primary-700 whitespace-nowrap shrink-0"
                    >
                      Open Agent
                    </Link>
                  </div>
                  <div
                    data-testid="agent-sessions-mobile-badges"
                    className="sm:hidden flex flex-wrap items-center gap-1.5 pl-6 mt-1.5"
                  >
                    {badges}
                  </div>
                </div>

                {open && (
                  <div className="p-0">
                    <SessionDrawer
                      namespace={agent.namespace}
                      agentName={agent.name}
                      showHeader={false}
                    />
                  </div>
                )}
              </section>
            );
          })}
        </div>
      )}
    </div>
  );
}
