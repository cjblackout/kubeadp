import { useCallback, useMemo } from 'react';
import { useNavigate } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import api, { type Job, type AgentSession } from '../api/client';
import LogScreenView, { type OpenStreams } from './LogScreenView';
import { openLogStreams } from '../utils/logStreams';
import type { LogSourceOption } from '../utils/logTypes';

interface AgentPodLogsViewerProps {
  namespace: string;
  agentName: string;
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
    (selSources, opts, onLine, onWarning) => openLogStreams(namespace, selSources, opts, onLine, onWarning),
    [namespace],
  );

  const sessions = useMemo(
    () => (sessionsQ.data?.sessions ?? []).filter((s) => s.agentName === agentName),
    [sessionsQ.data, agentName],
  );
  const jobs = useMemo<Job[]>(() => jobsQ.data?.jobs ?? [], [jobsQ.data]);

  return (
    <div data-testid="agent-pod-logs-viewer" className="sm:h-[calc(100dvh-330px)] sm:min-h-[420px]">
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
