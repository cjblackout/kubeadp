import React, { useEffect, useMemo, useRef, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import api, { isForbiddenError, type LogEvent, type SystemLogSource } from '../api/client';
import { AuthEventSource } from '../auth';
import Breadcrumbs from '../components/Breadcrumbs';
import Select from '../components/Select';
import Checkbox from '../components/Checkbox';
import LogTable from '../components/LogTable';
import { DetailSkeleton } from '../components/Skeleton';
import { parseLogLine } from '../utils/parseLogLine';

// How many lines the server returns for a one-shot read and the initial follow window.
const TAIL_LINES = 500;
// Hard cap on the number of lines kept in memory while following.
const MAX_KEPT_LINES = 5000;

const COMPONENT_LABELS: Record<string, string> = {
  controller: 'Controller',
  server: 'Server',
  'tracker-bridge': 'Tracker',
};

const LEVEL_OPTIONS = [
  { value: '', label: 'All levels' },
  { value: 'debug', label: 'Debug' },
  { value: 'info', label: 'Info' },
  { value: 'warn', label: 'Warn' },
  { value: 'error', label: 'Error' },
];

function componentLabel(component: string): string {
  return COMPONENT_LABELS[component] ?? component;
}

function LogsPage() {
  const { data, isLoading, error } = useQuery({
    queryKey: ['system-log-sources'],
    queryFn: () => api.getSystemLogSources(),
    retry: false,
  });

  const sources: SystemLogSource[] = data?.sources ?? [];

  const [selectedPod, setSelectedPod] = useState('');
  const [selectedContainer, setSelectedContainer] = useState('');
  const [levelFilter, setLevelFilter] = useState('');
  const [search, setSearch] = useState('');
  const [follow, setFollow] = useState(true);
  const [previous, setPrevious] = useState(false);
  const [rawLines, setRawLines] = useState<string[]>([]);
  const [status, setStatus] = useState('');

  const activeSource = useMemo(
    () => sources.find((s) => s.pod === selectedPod) ?? sources[0],
    [sources, selectedPod],
  );

  // Keep the selection in sync once the sources load.
  useEffect(() => {
    if (activeSource && activeSource.pod !== selectedPod) setSelectedPod(activeSource.pod);
  }, [activeSource, selectedPod]);

  // When the source changes, make sure a valid container is selected.
  useEffect(() => {
    const containers = activeSource?.containers ?? [];
    if (containers.length > 0 && !containers.includes(selectedContainer)) {
      setSelectedContainer(containers[0]);
    } else if (containers.length === 0) {
      setSelectedContainer('');
    }
  }, [activeSource, selectedContainer]);

  const eventSourceRef = useRef<AuthEventSource | null>(null);

  // Load the lines for the active source: a live stream when following, a
  // one-shot fetch otherwise.
  useEffect(() => {
    if (!activeSource) return;
    setRawLines([]);

    if (follow) {
      let cancelled = false;
      let attempt = 0;
      let connectedOnce = false;
      let timer: ReturnType<typeof setTimeout> | null = null;

      const url = api.getSystemLogStreamUrl(activeSource.pod, {
        container: selectedContainer || undefined,
        tail: TAIL_LINES,
        previous,
      });

      const connect = () => {
        if (cancelled) return;
        if (eventSourceRef.current) eventSourceRef.current.close();
        setStatus(connectedOnce ? `Reconnecting (attempt ${attempt})...` : 'Connecting...');
        const es = new AuthEventSource(url);
        eventSourceRef.current = es;

        es.onopen = () => {
          if (cancelled) return;
          attempt = 0;
          connectedOnce = true;
          setStatus('Connected');
        };

        es.onmessage = (ev) => {
          if (cancelled) return;
          try {
            const parsed: LogEvent = JSON.parse(ev.data);
            if (parsed.type === 'log' && parsed.content) {
              setRawLines((prev) => [...prev, parsed.content!].slice(-MAX_KEPT_LINES));
            }
          } catch {
            if (ev.data) setRawLines((prev) => [...prev, ev.data].slice(-MAX_KEPT_LINES));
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
          setStatus(connectedOnce ? `Reconnecting (attempt ${attempt})...` : 'Connecting...');
          timer = setTimeout(connect, Math.min(1000 * 2 ** (attempt - 1), 15000));
        };
      };

      connect();
      return () => {
        cancelled = true;
        if (timer) clearTimeout(timer);
        if (eventSourceRef.current) eventSourceRef.current.close();
      };
    }

    // One-shot read.
    let cancelled = false;
    setStatus('Loading...');
    void api
      .fetchSystemLogText(activeSource.pod, {
        container: selectedContainer || undefined,
        tail: TAIL_LINES,
        previous,
      })
      .then((text) => {
        if (cancelled) return;
        setRawLines(text.split('\n').filter((l) => l.length > 0));
        setStatus('');
      })
      .catch(() => {
        if (!cancelled) setStatus('');
      });
    return () => {
      cancelled = true;
    };
  }, [activeSource?.pod, selectedContainer, follow, previous]);

  const parsed = useMemo(() => rawLines.map((l, i) => parseLogLine(l, i)), [rawLines]);

  const visible = useMemo(() => {
    return parsed.filter((line) => {
      if (levelFilter && line.level !== levelFilter) return false;
      if (search) {
        const hay = `${line.text} ${line.component ?? ''} ${line.object ?? ''}`.toLowerCase();
        if (!hay.includes(search.toLowerCase())) return false;
      }
      return true;
    });
  }, [parsed, levelFilter, search]);

  const handleSourceChange = (pod: string) => {
    setSelectedPod(pod);
    setPrevious(false);
  };

  const handleFollowChange = (value: boolean) => {
    setFollow(value);
    if (value) setPrevious(false);
  };

  const handlePreviousChange = (value: boolean) => {
    setPrevious(value);
    if (value) setFollow(false);
  };

  const handleDownload = () => {
    const blob = new Blob([rawLines.join('\n')], { type: 'text/plain' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `${activeSource?.pod ?? 'logs'}.log`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  };

  if (isLoading) {
    return <DetailSkeleton />;
  }

  if (isForbiddenError(error)) {
    return (
      <div className="animate-fade-in">
        <Breadcrumbs items={[{ label: 'Logs' }]} />
        <div className="bg-amber-50 border border-amber-200 rounded-xl p-6">
          <h3 className="font-display text-base font-semibold text-amber-800 mb-2">Not Permitted</h3>
          <p className="text-sm text-amber-600">
            Your account cannot read the control-plane logs.
          </p>
        </div>
      </div>
    );
  }

  const canPrevious = (activeSource?.restarts ?? 0) > 0;

  return (
    <div className="animate-fade-in">
      <Breadcrumbs items={[{ label: 'Logs' }]} />

      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
        {/* Header */}
        <div className="px-6 py-5 border-b border-stone-100">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-0 flex-1">
              <h2 className="font-display text-xl font-bold text-stone-900">Logs</h2>
              <p className="text-xs text-stone-400 mt-0.5">
                Control plane logs for the controller, server and tracker of this release.
              </p>
            </div>
            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={handleDownload}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium rounded-lg border border-stone-200 text-stone-600 hover:bg-stone-50 transition-colors"
              >
                <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                  <path d="M21 15v4a2 2 0 01-2 2H5a2 2 0 01-2-2v-4M7 10l5 5 5-5M12 15V3" />
                </svg>
                Download
              </button>
            </div>
          </div>
        </div>

        {/* Controls */}
        <div className="px-6 py-4 border-b border-stone-100 flex flex-wrap items-center gap-3">
          <div className="w-64">
            <Select
              aria-label="Source"
              size="sm"
              options={sources.map((s) => ({ value: s.pod, label: `${componentLabel(s.component)} · ${s.pod}` }))}
              value={activeSource?.pod ?? ''}
              onChange={handleSourceChange}
            />
          </div>
          {activeSource && activeSource.containers.length > 1 && (
            <div className="w-44">
              <Select
                aria-label="Container"
                size="sm"
                options={activeSource.containers.map((c) => ({ value: c, label: c }))}
                value={selectedContainer}
                onChange={setSelectedContainer}
              />
            </div>
          )}
          <div className="w-32">
            <Select
              aria-label="Level"
              size="sm"
              options={LEVEL_OPTIONS}
              value={levelFilter}
              onChange={setLevelFilter}
            />
          </div>
          <input
            type="text"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Search log lines..."
            aria-label="Search log lines"
            className="px-2.5 py-1 text-xs rounded-md border border-stone-200 bg-white"
          />
          <Checkbox
            checked={follow}
            onChange={handleFollowChange}
            label={<span className="text-xs font-normal text-stone-600">Follow</span>}
          />
          <Checkbox
            checked={previous}
            onChange={handlePreviousChange}
            disabled={follow || !canPrevious}
            label={<span className="text-xs font-normal text-stone-600">Previous Container</span>}
          />
          {status && (
            <span data-volatile className="text-xs text-stone-500 ml-auto">
              {status}
            </span>
          )}
        </div>

        {/* Table */}
        <div className="p-6">
          <LogTable lines={visible} />
        </div>
      </div>
    </div>
  );
}

export default LogsPage;
