import React, { useEffect, useMemo, useRef, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { AuthEventSource } from '../auth';
import api, { type AgentPodInfo, type LogEvent } from '../api/client';
import Select from './Select';

interface AgentPodLogsViewerProps {
  namespace: string;
  agentName: string;
}

const TAIL_OPTIONS = [
  { value: '100', label: '100 lines' },
  { value: '500', label: '500 lines' },
  { value: '1000', label: '1000 lines' },
];

export default function AgentPodLogsViewer({ namespace, agentName }: AgentPodLogsViewerProps) {
  const { data, isLoading, error } = useQuery({
    queryKey: ['agentPods', namespace, agentName],
    queryFn: () => api.getAgentPods(namespace, agentName),
    refetchInterval: 10000,
  });

  const pods: AgentPodInfo[] = data?.pods ?? [];
  const [selectedPod, setSelectedPod] = useState<string>('');
  const [selectedContainer, setSelectedContainer] = useState<string>('');
  const [tail, setTail] = useState<string>('100');
  const [follow, setFollow] = useState<boolean>(true);
  const [search, setSearch] = useState<string>('');
  const [lines, setLines] = useState<string[]>([]);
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
    setLines([]);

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
        try {
          const parsed: LogEvent = JSON.parse(ev.data);
          if (parsed.type === 'log' && parsed.content) {
            setLines((prev) => [...prev, parsed.content!]);
          }
        } catch {
          if (ev.data) setLines((prev) => [...prev, ev.data]);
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

  if (isLoading) {
    return <div className="p-4 text-xs text-stone-500">Loading agent pods...</div>;
  }

  if (error) {
    return <div className="p-4 text-xs text-red-600">{(error as Error).message}</div>;
  }

  if (pods.length === 0) {
    return <div className="p-4 text-xs text-stone-500">No pods found for this agent.</div>;
  }

  const filteredLines = search
    ? lines.filter((l) => l.toLowerCase().includes(search.toLowerCase()))
    : lines;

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
        <div className="w-44">
          <Select
            aria-label="Container"
            size="sm"
            options={(activePod?.containers ?? []).map((c) => ({ value: c, label: c }))}
            value={selectedContainer}
            onChange={setSelectedContainer}
          />
        </div>
        <div className="w-32">
          <Select
            aria-label="Tail lines"
            size="sm"
            options={TAIL_OPTIONS}
            value={tail}
            onChange={setTail}
          />
        </div>
        <label className="flex items-center gap-1.5 text-xs text-stone-600 dark:text-stone-300">
          <input
            type="checkbox"
            checked={follow}
            onChange={(e) => setFollow(e.target.checked)}
          />
          Follow
        </label>
        <input
          type="text"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          placeholder="Search logs..."
          aria-label="Search logs"
          className="px-2.5 py-1 text-xs rounded-md border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-900"
        />
        <span className="text-xs text-stone-500 ml-auto">{status}</span>
      </div>

      <div className="always-dark rounded-xl border border-stone-800 bg-stone-900 text-stone-100 p-4 max-h-[480px] overflow-y-auto font-mono text-xs">
        {filteredLines.length === 0 ? (
          <div className="text-stone-500">{status}</div>
        ) : (
          filteredLines.map((line, i) => (
            <div key={i} className="whitespace-pre-wrap break-words py-0.5">
              {line}
            </div>
          ))
        )}
      </div>
    </div>
  );
}
