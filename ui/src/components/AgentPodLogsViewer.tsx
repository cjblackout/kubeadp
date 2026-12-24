import { useCallback, useMemo } from 'react';
import { useNavigate } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { AuthEventSource } from '../auth';
import api, { type Job, type AgentSession, type LogEvent } from '../api/client';
import LogScreenView, { type OpenStreams } from './LogScreenView';
import type { LogSourceOption } from '../utils/logTypes';

interface AgentPodLogsViewerProps {
  namespace: string;
  agentName: string;
}

// How many lines the server returns for the initial window and one-shot reads.
const TAIL_LINES = 500;

function extractLine(payload: string): string {
  try {
    const parsed: LogEvent = JSON.parse(payload);
    if (parsed.type === 'log' && parsed.content) return parsed.content;
  } catch {
    // not structured
  }
  return payload;
}

export default function AgentPodLogsViewer({ namespace, agentName }: AgentPodLogsViewerProps) {
  const navigate = useNavigate();

  const jobsQ = useQuery({
    queryKey: ['logs-jobs', namespace],
    queryFn: () => api.listJobs(namespace, { limit: 500 }),
    retry: false,
  });
  const sessionsQ = useQuery({
    queryKey: ['logs-sessions', namespace],
    queryFn: () => api.listAgentSessions(namespace, { limit: 500 }),
    retry: false,
  });

  const sources = useMemo<LogSourceOption[]>(
    () => [{ id: `agent:${agentName}`, label: agentName, group: 'agents', agent: agentName }],
    [agentName],
  );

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

      void (async () => {
        try {
          const podResp = await api.getAgentPods(namespace, agentName);
          if (cancelled) return;
          const pods = podResp.pods ?? [];
          if (pods.length === 0) {
            onWarning?.('No pods found for this agent.');
            return;
          }
          for (const pod of pods) {
            const container = pod.containers?.[0];
            if (opts.live && !opts.previous) {
              openLive(
                api.getAgentPodLogsUrl(namespace, agentName, pod.name, {
                  container,
                  tail: TAIL_LINES,
                  follow: true,
                  sinceSeconds: opts.sinceSeconds,
                }),
                agentName,
              );
            } else {
              await api
                .fetchAgentPodLogText(namespace, agentName, pod.name, {
                  container,
                  tail: TAIL_LINES,
                  previous: opts.previous,
                  sinceSeconds: opts.sinceSeconds,
                })
                .then((text) => {
                  if (cancelled) return;
                  text.split('\n').filter((l) => l.length > 0).forEach((l) => onLine(agentName, l));
                })
                .catch(() => onWarning?.(`Agent ${agentName} is not reachable.`));
            }
          }
        } catch {
          if (!cancelled) onWarning?.(`Agent ${agentName} is not reachable.`);
        }
      })();

      return () => {
        cancelled = true;
        timers.forEach((t) => clearTimeout(t));
        esList.forEach((es) => es.close());
      };
    },
    [namespace, agentName],
  );

  const sessions = useMemo(
    () => (sessionsQ.data?.sessions ?? []).filter((s) => s.agentName === agentName),
    [sessionsQ.data, agentName],
  );
  const jobs = useMemo<Job[]>(() => jobsQ.data?.jobs ?? [], [jobsQ.data]);

  return (
    <div data-testid="agent-pod-logs-viewer" className="h-[calc(100dvh-330px)] min-h-[420px]">
      <LogScreenView
        namespace={namespace}
        sources={sources}
        openStreams={openStreams}
        jobs={jobs}
        sessions={sessions}
        onJobLink={(j) => navigate(`/jobs/${j.namespace}/${j.name}`)}
        onSessionLink={(s) => navigate(`/sessions/${s.namespace}/${s.name}`)}
      />
    </div>
  );
}
