import { useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { AuthEventSource } from '../auth';
import api, { type AgentPodInfo, type LogEvent } from '../api/client';
import { jobsById, linkRun, parseLogLine } from '../utils/parseLogLine';
import LogTable, { type LogLine } from './LogTable';
import Select from './Select';
import Checkbox from './Checkbox';

interface AgentPodLogsViewerProps {
  namespace: string;
  agentName: string;
}

const TAIL_OPTIONS = [
  { value: '100', label: '100 Lines' },
  { value: '500', label: '500 Lines' },
  { value: '1000', label: '1000 Lines' },
];

const LEVEL_OPTIONS = [
  { value: '', label: 'All Levels' },
  { value: 'debug', label: 'Debug' },
  { value: 'info', label: 'Info' },
  { value: 'warn', label: 'Warn' },
  { value: 'error', label: 'Error' },
];

const MAX_LINES = 2000;

export default function AgentPodLogsViewer({ namespace, agentName }: AgentPodLogsViewerProps) {
  const navigate = useNavigate();
  const { data, isLoading, error } = useQuery({
    queryKey: ['agentPods', namespace, agentName],
    queryFn: () => api.getAgentPods(namespace, agentName),
    refetchInterval: 10000,
  });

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

  const pods: AgentPodInfo[] = data?.pods ?? [];
  const [selectedPod, setSelectedPod] = useState<string>('');
  const [selectedContainer, setSelectedContainer] = useState<string>('');
  const [tail, setTail] = useState<string>('100');
  const [follow, setFollow] = useState<boolean>(true);
  const [levelFilter, setLevelFilter] = useState<string>('');
  const [componentFilter, setComponentFilter] = useState<string>('');
  const [objectFilter, setObjectFilter] = useState<string>('');
  const [search, setSearch] = useState<string>('');
  const [rawLines, setRawLines] = useState<string[]>([]);
  const [status, setStatus] = useState<string>('Idle');

  const connectedOnceRef = useRef(false);
  const eventSourceRef = useRef<AuthEventSource | null>(null);

  const activePod = useMemo(
    () => pods.find((p) => p.name === selectedPod) ?? pods[0],
    [pods, selectedPod],
  );

  useEffect(() => {
    if (activePod && activePod.name !== selectedPod) {
      setSelectedPod(activePod.name);
    }
  }, [activePod, selectedPod]);

  useEffect(() => {
    if (activePod && activePod.containers.length > 0 && !activePod.containers.includes(selectedContainer)) {
      setSelectedContainer(activePod.containers[0]);
    }
  }, [activePod, selectedContainer]);

  useEffect(() => {
    if (!activePod) return;
    if (activePod.phase === 'Pending') {
      setStatus(`Pod pending (${activePod.reason || 'Scheduling'})`);
      return;
    }
    if (!activePod.ready && activePod.containers.length === 0) {
      setStatus(`Container not started yet (${activePod.phase}${activePod.reason ? `: ${activePod.reason}` : ''})`);
      return;
    }

    let cancelled = false;
    let attempt = 0;
    let timer: ReturnType<typeof setTimeout> | null = null;
    connectedOnceRef.current = false;
    setRawLines([]);

    const url = api.getAgentPodLogsUrl(namespace, agentName, activePod.name, {
      container: selectedContainer || undefined,
      tail: Number(tail),
      follow,
    });

    const connect = () => {
      if (cancelled) return;
      if (eventSourceRef.current) eventSourceRef.current.close();
      setStatus(connectedOnceRef.current ? `Reconnecting (attempt ${attempt})...` : 'Connecting to pod logs...');

      const es = new AuthEventSource(url);
      eventSourceRef.current = es;

      es.onopen = () => {
        if (cancelled) return;
        attempt = 0;
        connectedOnceRef.current = true;
        setStatus('Connected');
      };

      es.onmessage = (ev) => {
        if (cancelled) return;
        let line = '';
        try {
          const parsed: LogEvent = JSON.parse(ev.data);
          if (parsed.type === 'log' && parsed.content) {
            line = parsed.content;
          }
        } catch {
          if (ev.data) line = ev.data;
        }
        if (line) {
          setRawLines((prev) => {
            const next = [...prev, line];
            return next.length > MAX_LINES ? next.slice(next.length - MAX_LINES) : next;
          });
        }
      };

      es.onerror = () => {
        if (cancelled) return;
        es.close();
        if (!follow) {
          setStatus('Stream ended');
          return;
        }
        attempt += 1;
        if (connectedOnceRef.current) {
          setStatus(`Reconnecting (attempt ${attempt})...`);
        } else {
          setStatus('Connecting to pod logs...');
        }
        timer = setTimeout(connect, Math.min(1000 * 2 ** (attempt - 1), 15000));
      };
    };

    connect();
    return () => {
      cancelled = true;
      if (timer) clearTimeout(timer);
      if (eventSourceRef.current) eventSourceRef.current.close();
    };
  }, [namespace, agentName, activePod?.name, activePod?.phase, activePod?.ready, selectedContainer, tail, follow]);

  const parsedLines = useMemo<LogLine[]>(() => {
    const jobs = jobsById(jobsQ.data?.jobs ?? []);
    const sessions = (sessionsQ.data?.sessions ?? []).filter((s) => s.agentName === agentName);
    return rawLines.map((l, i) => linkRun(parseLogLine(l, i), jobs, sessions));
  }, [rawLines, jobsQ.data, sessionsQ.data, agentName]);

  const componentOptions = useMemo(() => {
    const names = Array.from(
      new Set(parsedLines.map((l) => l.component).filter((c): c is string => Boolean(c))),
    ).sort();
    return [{ value: '', label: 'All Components' }, ...names.map((n) => ({ value: n, label: n }))];
  }, [parsedLines]);

  const filteredLines = useMemo(() => {
    const q = search.trim().toLowerCase();
    const objQ = objectFilter.trim().toLowerCase();
    return parsedLines.filter((line) => {
      if (levelFilter && line.level !== levelFilter) return false;
      if (componentFilter && line.component !== componentFilter) return false;
      if (objQ) {
        const hay = `${line.job?.name ?? ''} ${line.job?.displayName ?? ''} ${line.session?.name ?? ''} ${line.session?.displayName ?? ''} ${line.object ?? ''}`.toLowerCase();
        if (!hay.includes(objQ)) return false;
      }
      if (q) {
        const hay = `${line.text} ${line.component ?? ''} ${line.object ?? ''}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [parsedLines, levelFilter, componentFilter, objectFilter, search]);

  if (isLoading) {
    return <div className="p-4 text-xs text-stone-500">Loading agent pods...</div>;
  }

  if (error) {
    return <div className="p-4 text-xs text-red-600">{(error as Error).message}</div>;
  }

  if (pods.length === 0) {
    return <div className="p-4 text-xs text-stone-500">No pods found for this agent.</div>;
  }

  return (
    <div data-testid="agent-pod-logs-viewer" className="space-y-3">
      <div className="flex flex-wrap items-center gap-3">
        <div className="w-56">
          <Select
            aria-label="Pod"
            size="sm"
            options={pods.map((p) => ({ value: p.name, label: `${p.name} (${p.phase})` }))}
            value={activePod?.name ?? ''}
            onChange={setSelectedPod}
          />
        </div>
        <div className="w-40">
          <Select
            aria-label="Container"
            size="sm"
            options={(activePod?.containers ?? []).map((c) => ({ value: c, label: c }))}
            value={selectedContainer}
            onChange={setSelectedContainer}
          />
        </div>
        <div className="w-28">
          <Select
            aria-label="Tail lines"
            size="sm"
            options={TAIL_OPTIONS}
            value={tail}
            onChange={setTail}
          />
        </div>
        <div className="w-32">
          <Select
            aria-label="Level"
            size="sm"
            options={LEVEL_OPTIONS}
            value={levelFilter}
            onChange={setLevelFilter}
          />
        </div>
        <div className="w-40">
          <Select
            aria-label="Component"
            size="sm"
            options={componentOptions}
            value={componentFilter}
            onChange={setComponentFilter}
          />
        </div>
        <input
          type="text"
          value={objectFilter}
          onChange={(e) => setObjectFilter(e.target.value)}
          placeholder="Filter by job or session..."
          aria-label="Job or Session"
          className="px-2.5 py-1 text-xs rounded-md border border-stone-200 bg-white w-44"
        />
        <input
          type="text"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          placeholder="Search messages..."
          aria-label="Search messages"
          className="px-2.5 py-1 text-xs rounded-md border border-stone-200 bg-white w-44"
        />
        <Checkbox
          checked={follow}
          onChange={setFollow}
          label={<span className="text-xs font-normal text-stone-600">Follow</span>}
        />
        <span className="text-xs text-stone-500 ml-auto">{status}</span>
      </div>

      <LogTable
        lines={filteredLines}
        objectColumnLabel="Job / Session"
        textColumnLabel="Message"
        onJobLink={(job) => navigate(`/jobs/${job.namespace}/${job.name}`)}
        onSessionLink={(session) =>
          navigate(`/sessions/${session.namespace}/${session.name}`)
        }
      />
    </div>
  );
}
