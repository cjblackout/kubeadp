import React, { useCallback, useMemo } from 'react';
import { useNavigate } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import api, {
  isForbiddenError,
  type Agent,
  type AgentSession,
  type Job,
} from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useListAll, LIST_PAGE_SIZE } from '../hooks/useListAll';
import Breadcrumbs from '../components/Breadcrumbs';
import { DetailSkeleton } from '../components/Skeleton';
import LogScreenView, { type OpenStreams } from '../components/LogScreenView';
import { openLogStreams } from '../utils/logStreams';
import type { LogSourceOption } from '../utils/logTypes';

const COMPONENT_LABELS: Record<string, string> = {
  controller: 'Controller',
  server: 'Server',
  'tracker-bridge': 'Tracker',
};

function componentLabel(component: string): string {
  return COMPONENT_LABELS[component] ?? component;
}

function LogsPage() {
  const navigate = useNavigate();
  const { namespace, isAllNamespaces } = useNamespace();
  const singleNs = !isAllNamespaces;

  const systemQ = useQuery({
    queryKey: ['system-log-sources'],
    queryFn: () => api.getSystemLogSources(),
    retry: false,
  });
  const agentsQ = useListAll<Agent>(
    ['logs-agents', namespace],
    (offset) =>
      api.listAgents(namespace, { limit: LIST_PAGE_SIZE, offset }).then((res) => ({
        items: res.agents,
        total: res.total,
      })),
    { enabled: singleNs, retry: false },
  );
  const jobsQ = useListAll<Job>(
    ['logs-jobs', namespace],
    (offset) =>
      api.listJobs(namespace, { limit: LIST_PAGE_SIZE, offset }).then((res) => ({
        items: res.jobs,
        total: res.total,
      })),
    { enabled: singleNs, retry: false },
  );
  const sessionsQ = useListAll<AgentSession>(
    ['logs-sessions', namespace],
    (offset) =>
      api.listAgentSessions(namespace, { limit: LIST_PAGE_SIZE, offset }).then((res) => ({
        items: res.sessions,
        total: res.total,
      })),
    { enabled: singleNs, retry: false },
  );

  const sources = useMemo(() => systemQ.data?.sources ?? [], [systemQ.data]);
  const agents = useMemo(() => agentsQ.data ?? [], [agentsQ.data]);
  const agentsForbidden = isForbiddenError(agentsQ.error);

  const sourceOptions = useMemo<LogSourceOption[]>(() => {
    const opts: LogSourceOption[] = sources.map((s) => ({
      id: `pod:${s.pod}`,
      label: `${componentLabel(s.component)} · ${s.pod}`,
      group: 'control',
      pod: s.pod,
      containers: s.containers,
      restarts: s.restarts,
    }));
    if (singleNs && !agentsForbidden && agents.length > 0) {
      opts.push({ id: 'agent:all', label: 'All Agents', group: 'agents' });
      for (const a of agents) {
        opts.push({ id: `agent:${a.name}`, label: a.name, group: 'agents', agent: a.name });
      }
    }
    return opts;
  }, [sources, agents, singleNs, agentsForbidden]);

  const openStreams = useCallback<OpenStreams>(
    (selSources, opts, onLine, onWarning) =>
      openLogStreams(
        namespace,
        selSources,
        { ...opts, agents: agents.map((a) => a.name) },
        onLine,
        onWarning,
      ),
    [namespace, agents],
  );

  const systemForbidden = isForbiddenError(systemQ.error);
  const notPermitted =
    systemForbidden && (agentsForbidden || (singleNs ? agentsQ.isSuccess && agents.length === 0 : true));

  if (systemQ.isLoading) {
    return <DetailSkeleton />;
  }

  if (notPermitted) {
    return (
      <div className="animate-fade-in">
        <Breadcrumbs items={[{ label: 'Logs' }]} />
        <div className="bg-amber-50 border border-amber-200 rounded-xl p-6">
          <h3 className="font-display text-base font-semibold text-amber-800 mb-2">Not Permitted</h3>
          <p className="text-sm text-amber-600">Your account is not permitted to read the control-plane logs.</p>
        </div>
      </div>
    );
  }

  return (
    <div className="animate-fade-in">
      <Breadcrumbs items={[{ label: 'Logs' }]} />
      <div className="mb-3">
        <h2 className="font-display text-xl font-bold text-stone-900">Logs</h2>
        <p className="text-xs text-stone-400 mt-0.5">Controller, Server, Tracker and Agents</p>
      </div>
      <div className="sm:h-[calc(100dvh-210px)] sm:min-h-[440px]">
        <LogScreenView
          namespace={namespace}
          sources={sourceOptions}
          openStreams={openStreams}
          jobs={jobsQ.data ?? []}
          sessions={sessionsQ.data ?? []}
          onJobLink={(j) => navigate(`/jobs/${j.namespace}/${j.name}`)}
          onSessionLink={(s) => navigate(`/agents/${s.namespace}/${s.agentRef ?? ''}?session=${s.name}`)}
        />
      </div>
    </div>
  );
}

export default LogsPage;
