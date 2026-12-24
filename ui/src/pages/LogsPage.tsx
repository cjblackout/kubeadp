import React, { useCallback, useMemo } from 'react';
import { useNavigate } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import api, {
  isForbiddenError,
  type Agent,
  type AgentSession,
  type Job,
  type LogEvent,
} from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useListAll, LIST_PAGE_SIZE } from '../hooks/useListAll';
import { AuthEventSource } from '../auth';
import Breadcrumbs from '../components/Breadcrumbs';
import { DetailSkeleton } from '../components/Skeleton';
import LogScreenView, { type OpenStreams } from '../components/LogScreenView';
import type { LogSourceOption } from '../utils/logTypes';

// How many lines the server returns for the initial window and one-shot reads.
const TAIL_LINES = 500;

const COMPONENT_LABELS: Record<string, string> = {
  controller: 'Controller',
  server: 'Server',
  'tracker-bridge': 'Tracker',
};

function componentLabel(component: string): string {
  return COMPONENT_LABELS[component] ?? component;
}

// Extract the raw log line from an SSE message ({type:"log",content}) or use the
// payload as-is when it is not structured.
function extractLine(payload: string): string {
  try {
    const parsed: LogEvent = JSON.parse(payload);
    if (parsed.type === 'log' && parsed.content) return parsed.content;
  } catch {
    // not structured
  }
  return payload;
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
    (selSources, opts, onLine, onWarning) => {
      const esList: AuthEventSource[] = [];
      const timers: ReturnType<typeof setTimeout>[] = [];
      let cancelled = false;

      const openLive = (url: string, agent: string | undefined, attempt = 0) => {
        if (cancelled) return;
        const es = new AuthEventSource(url);
        esList.push(es);
        es.onmessage = (ev) => {
          if (cancelled) return;
          const line = ev.data ? extractLine(ev.data) : '';
          if (line) onLine(agent, line);
        };
        es.onerror = () => {
          if (cancelled) return;
          es.close();
          if (attempt < 5) {
            const t = setTimeout(() => openLive(url, agent, attempt + 1), Math.min(1000 * 2 ** attempt, 15000));
            timers.push(t);
          }
        };
      };

      const openSystemPod = (pod: string, container?: string) => {
        const params = { container, tail: TAIL_LINES, previous: opts.previous, sinceSeconds: opts.sinceSeconds };
        if (opts.live && !opts.previous) {
          openLive(api.getSystemLogStreamUrl(pod, params), undefined);
        } else {
          void api
            .fetchSystemLogText(pod, params)
            .then((text) => {
              if (cancelled) return;
              text.split('\n').filter((l) => l.length > 0).forEach((l) => onLine(undefined, l));
            })
            .catch(() => onWarning?.('Logs not available.'));
        }
      };

      const openAgent = async (name: string) => {
        try {
          const podResp = await api.getAgentPods(namespace, name);
          if (cancelled) return;
          const pod = podResp.pods?.[0];
          if (!pod) {
            onWarning?.(`Agent ${name} is not reachable.`);
            return;
          }
          const container = pod.containers?.[0];
          if (opts.live && !opts.previous) {
            openLive(
              api.getAgentPodLogsUrl(namespace, name, pod.name, {
                container,
                tail: TAIL_LINES,
                follow: true,
                sinceSeconds: opts.sinceSeconds,
              }),
              name,
            );
          } else {
            await api
              .fetchAgentPodLogText(namespace, name, pod.name, {
                container,
                tail: TAIL_LINES,
                previous: opts.previous,
                sinceSeconds: opts.sinceSeconds,
              })
              .then((text) => {
                if (cancelled) return;
                text.split('\n').filter((l) => l.length > 0).forEach((l) => onLine(name, l));
              })
              .catch(() => onWarning?.(`Agent ${name} is not reachable.`));
          }
        } catch {
          if (!cancelled) onWarning?.(`Agent ${name} is not reachable.`);
        }
      };

      for (const s of selSources) {
        if (s.pod) {
          openSystemPod(s.pod, opts.container || undefined);
        } else if (s.id === 'agent:all') {
          for (const a of agents) void openAgent(a.name);
        } else if (s.agent) {
          void openAgent(s.agent);
        }
      }

      return () => {
        cancelled = true;
        timers.forEach((t) => clearTimeout(t));
        esList.forEach((es) => es.close());
      };
    },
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
          <p className="text-sm text-amber-600">Your account cannot read the control-plane logs.</p>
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
      <div className="h-[calc(100dvh-210px)] min-h-[440px]">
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
