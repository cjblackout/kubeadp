import React, { useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import api, {
  isForbiddenError,
  type Agent,
  type AgentSession,
  type Job,
  type LogEntry,
  type LogEvent,
  type SystemLogSource,
} from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { AuthEventSource } from '../auth';
import Breadcrumbs from '../components/Breadcrumbs';
import Select, { type SelectOption } from '../components/Select';
import Checkbox from '../components/Checkbox';
import LogTable, { type LogLine } from '../components/LogTable';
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
  { value: '', label: 'All Levels' },
  { value: 'debug', label: 'Debug' },
  { value: 'info', label: 'Info' },
  { value: 'warn', label: 'Warn' },
  { value: 'error', label: 'Error' },
];

const CONTROL_PLANE_GROUP = 'Control Plane';
const AGENTS_GROUP = 'Agents';

function componentLabel(component: string): string {
  return COMPONENT_LABELS[component] ?? component;
}

// Map a worker control-plane log entry to a table row, resolving the job and
// session references when they exist in the current namespace.
function entryToLine(
  e: LogEntry,
  agent: string,
  i: number,
  jobById: Map<string, Job>,
  sessionsByAgent: Map<string, AgentSession[]>,
): LogLine {
  const jobId = e.job_id || '';
  const job = jobById.get(jobId);
  const sessions = sessionsByAgent.get(agent) ?? [];
  const session = job ? undefined : sessions.find((s) => s.name === jobId);
  const fields: Record<string, unknown> = { job_id: jobId };
  if (e.tool) fields.tool = e.tool;
  if (e.status) fields.status = e.status;
  if (e.step) fields.step = e.step;
  if (e.input !== undefined) fields.input = e.input;
  return {
    id: `${agent}:${jobId}:${i}`,
    time: e.ts,
    level: (e.level || 'info').toLowerCase(),
    component: e.kind,
    text: e.text,
    agent,
    fields,
    job: job ? { namespace: job.namespace, name: job.name } : undefined,
    session: session
      ? { namespace: session.namespace, name: session.name, agentRef: session.agentName }
      : undefined,
  };
}

function unreachableLine(agent: string): LogLine {
  return {
    id: `${agent}:unreachable`,
    level: 'warn',
    component: 'worker',
    agent,
    text: `Agent ${agent} is not reachable.`,
  };
}

// One received entry of an agent; `entry` is missing when the agent did not answer.
interface AgentEntry {
  agent: string;
  index: number;
  entry?: LogEntry;
}

function LogsPage() {
  const navigate = useNavigate();
  const { namespace, isAllNamespaces } = useNamespace();
  const singleNs = !isAllNamespaces;

  const [selectedPod, setSelectedPod] = useState('');
  const [selectedAgent, setSelectedAgent] = useState(''); // '', 'all' or an agent name
  const [selectedContainer, setSelectedContainer] = useState('');
  const [levelFilter, setLevelFilter] = useState('');
  const [search, setSearch] = useState('');
  const [jobFilter, setJobFilter] = useState('');
  const [sessionFilter, setSessionFilter] = useState('');
  const [follow, setFollow] = useState(true);
  const [previous, setPrevious] = useState(false);
  const [rawLines, setRawLines] = useState<string[]>([]);
  const [agentEntries, setAgentEntries] = useState<AgentEntry[]>([]);
  const [status, setStatus] = useState('');

  const agentMode = selectedAgent !== '';

  const systemQ = useQuery({
    queryKey: ['system-log-sources'],
    queryFn: () => api.getSystemLogSources(),
    retry: false,
  });

  const agentsQ = useQuery({
    queryKey: ['logs-agents', namespace],
    queryFn: () => api.listAgents(namespace, { limit: 200 }),
    enabled: singleNs,
    retry: false,
  });

  const jobsQ = useQuery({
    queryKey: ['logs-jobs', namespace],
    queryFn: () => api.listJobs(namespace, { limit: 500 }),
    enabled: singleNs && agentMode,
    retry: false,
  });

  const sessionsQ = useQuery({
    queryKey: ['logs-sessions', namespace],
    queryFn: () => api.listAgentSessions(namespace, { limit: 500 }),
    enabled: singleNs && agentMode,
    retry: false,
  });

  const sources = useMemo<SystemLogSource[]>(() => systemQ.data?.sources ?? [], [systemQ.data]);
  const agents = useMemo<Agent[]>(() => agentsQ.data?.agents ?? [], [agentsQ.data]);

  const activeSource = useMemo(
    () => sources.find((s) => s.pod === selectedPod) ?? sources[0],
    [sources, selectedPod],
  );

  const jobById = useMemo(() => {
    const m = new Map<string, Job>();
    for (const j of jobsQ.data?.jobs ?? []) if (j.jobId) m.set(j.jobId, j);
    return m;
  }, [jobsQ.data]);

  const sessionsByAgent = useMemo(() => {
    const m = new Map<string, AgentSession[]>();
    for (const s of sessionsQ.data?.sessions ?? []) {
      const list = m.get(s.agentName) ?? [];
      list.push(s);
      m.set(s.agentName, list);
    }
    return m;
  }, [sessionsQ.data]);

  // Job and session links are resolved when the entries are shown, so that a
  // refresh of those lists does not restart the streams.
  const agentLines = useMemo(
    () =>
      agentEntries
        .map(({ agent, index, entry }) =>
          entry ? entryToLine(entry, agent, index, jobById, sessionsByAgent) : unreachableLine(agent),
        )
        .sort((a, b) => (Date.parse(a.time ?? '') || Number.MAX_SAFE_INTEGER) - (Date.parse(b.time ?? '') || Number.MAX_SAFE_INTEGER)),
    [agentEntries, jobById, sessionsByAgent],
  );

  // The agents to read, as one string: a refetch with the same agents changes nothing.
  const targetKey = !agentMode || !singleNs
    ? ''
    : selectedAgent === 'all' ? agents.map((a) => a.name).join(',') : selectedAgent;

  // Keep the pod selection in sync once the sources load.
  useEffect(() => {
    if (!agentMode && activeSource && activeSource.pod !== selectedPod) {
      setSelectedPod(activeSource.pod);
    }
  }, [agentMode, activeSource, selectedPod]);

  // When the source changes, make sure a valid container is selected.
  useEffect(() => {
    if (agentMode) return;
    const containers = activeSource?.containers ?? [];
    if (containers.length > 0 && !containers.includes(selectedContainer)) {
      setSelectedContainer(containers[0]);
    } else if (containers.length === 0) {
      setSelectedContainer('');
    }
  }, [agentMode, activeSource, selectedContainer]);

  // Without control-plane sources (not permitted) fall back to the agents
  // group when agents exist in the current namespace.
  useEffect(() => {
    if (!agentMode && singleNs && sources.length === 0 && agents.length > 0) {
      setSelectedAgent('all');
    }
  }, [agentMode, singleNs, sources.length, agents.length]);

  const podEventSourceRef = useRef<AuthEventSource | null>(null);

  // Load the lines for the active pod source: a live stream when following,
  // a one-shot fetch otherwise.
  useEffect(() => {
    if (agentMode || !activeSource) return;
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
        if (podEventSourceRef.current) podEventSourceRef.current.close();
        setStatus(connectedOnce ? `Reconnecting (attempt ${attempt})...` : 'Connecting...');
        const es = new AuthEventSource(url);
        podEventSourceRef.current = es;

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
        if (podEventSourceRef.current) podEventSourceRef.current.close();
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
        if (!cancelled) setStatus('Logs Not Available');
      });
    return () => {
      cancelled = true;
    };
  }, [agentMode, activeSource?.pod, selectedContainer, follow, previous]);

  // Load the control-plane entries for the selected agent (or all agents):
  // one-shot fetches, or one stream per agent while following. Each worker
  // stream sends the current entries and closes, so reconnecting with a
  // backoff keeps the view refreshed.
  useEffect(() => {
    setAgentEntries([]);
    if (!targetKey) return;
    const targets = targetKey.split(',');
    const seen = new Set<string>();
    setStatus('Loading...');

    if (!follow) {
      let cancelled = false;
      void Promise.allSettled(
        targets.map((name) =>
          api.getAgentWorkerLogs(namespace, name, { plane: 'control', limit: TAIL_LINES }),
        ),
      ).then((results) => {
        if (cancelled) return;
        const entries = results.flatMap<AgentEntry>((res, i) =>
          res.status === 'fulfilled'
            ? res.value.entries.map((entry, index) => ({ agent: targets[i], index, entry }))
            : [{ agent: targets[i], index: 0 }],
        );
        setAgentEntries(entries.slice(-MAX_KEPT_LINES));
        setStatus('');
      });
      return () => {
        cancelled = true;
      };
    }

    let cancelled = false;
    const timers: Record<string, ReturnType<typeof setTimeout>> = {};
    const streams: Record<string, AuthEventSource> = {};

    const append = (agent: string, raw: string) => {
      let e: LogEntry;
      try {
        e = JSON.parse(raw);
      } catch {
        return;
      }
      const key = `${agent}:${e.job_id}:${e.ts}:${e.text}`;
      if (seen.has(key)) return;
      seen.add(key);
      const index = seen.size;
      setAgentEntries((prev) => [...prev, { agent, index, entry: e }].slice(-MAX_KEPT_LINES));
    };

    const connectOne = (name: string, attempt: number) => {
      if (cancelled) return;
      const url = api.getAgentWorkerLogStreamUrl(namespace, name, {
        plane: 'control',
        limit: TAIL_LINES,
      });
      const es = new AuthEventSource(url);
      streams[name] = es;
      let opened = false;
      es.onopen = () => {
        if (cancelled) return;
        opened = true;
        setAgentEntries((prev) => prev.filter((x) => x.agent !== name || x.entry));
        setStatus('Connected');
      };
      es.onmessage = (ev) => {
        if (!cancelled && ev.data) append(name, ev.data);
      };
      es.onerror = () => {
        if (cancelled) return;
        es.close();
        const next = opened ? 1 : attempt + 1;
        if (!opened) {
          setAgentEntries((prev) =>
            prev.some((x) => x.agent === name && !x.entry) ? prev : [...prev, { agent: name, index: 0 }],
          );
        }
        setStatus('Refreshing...');
        timers[name] = setTimeout(() => connectOne(name, next), opened ? 5000 : Math.min(1000 * 2 ** next, 15000));
      };
    };

    targets.forEach((name) => connectOne(name, 0));

    return () => {
      cancelled = true;
      Object.values(timers).forEach(clearTimeout);
      Object.values(streams).forEach((es) => es.close());
    };
  }, [namespace, targetKey, follow]);

  const parsed = useMemo(() => rawLines.map((l, i) => parseLogLine(l, i)), [rawLines]);

  const visible = useMemo(() => {
    const all = agentMode ? agentLines : parsed;
    return all.filter((line) => {
      if (levelFilter && line.level !== levelFilter) return false;
      if (search) {
        const hay = `${line.text} ${line.component ?? ''} ${line.object ?? ''} ${line.agent ?? ''}`.toLowerCase();
        if (!hay.includes(search.toLowerCase())) return false;
      }
      if (agentMode) {
        if (jobFilter) {
          const hay = `${line.job?.name ?? ''} ${line.fields?.job_id ?? ''}`.toLowerCase();
          if (!hay.includes(jobFilter.toLowerCase())) return false;
        }
        if (sessionFilter && !(line.session?.name ?? '').toLowerCase().includes(sessionFilter.toLowerCase())) {
          return false;
        }
      }
      return true;
    });
  }, [agentMode, agentLines, parsed, levelFilter, search, jobFilter, sessionFilter]);

  const handleSourceChange = (value: string) => {
    if (value.startsWith('agent:')) {
      setSelectedAgent(value.slice('agent:'.length));
      setSelectedPod('');
    } else {
      setSelectedPod(value.slice('pod:'.length));
      setSelectedAgent('');
    }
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
    let content: string;
    let filename: string;
    if (agentMode) {
      content = agentLines
        .map((l) => `${l.time ?? ''} [${l.level}] [${l.agent ?? ''}] [${l.fields?.job_id ?? ''}] ${l.text}`)
        .join('\n');
      filename = selectedAgent === 'all' ? 'agents.log' : `${selectedAgent}.log`;
    } else {
      content = rawLines.join('\n');
      filename = `${activeSource?.pod ?? 'logs'}.log`;
    }
    const blob = new Blob([content], { type: 'text/plain' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  };

  const systemForbidden = isForbiddenError(systemQ.error);
  const agentsForbidden = isForbiddenError(agentsQ.error);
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
          <p className="text-sm text-amber-600">
            Your account cannot read the control-plane logs.
          </p>
        </div>
      </div>
    );
  }

  const showAgentsGroup = singleNs && !agentsForbidden && agents.length > 0;
  const sourceOptions: SelectOption[] = [
    ...sources.map((s) => ({
      value: `pod:${s.pod}`,
      label: `${componentLabel(s.component)} · ${s.pod}`,
      group: CONTROL_PLANE_GROUP,
    })),
  ];
  if (showAgentsGroup) {
    sourceOptions.push({ value: 'agent:all', label: 'All Agents', group: AGENTS_GROUP });
    for (const a of agents) {
      sourceOptions.push({ value: `agent:${a.name}`, label: a.name, group: AGENTS_GROUP });
    }
  }
  const sourceValue = agentMode ? `agent:${selectedAgent}` : `pod:${selectedPod}`;

  const canPrevious = !agentMode && (activeSource?.restarts ?? 0) > 0;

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
                Controller, Server, Tracker and Agents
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
              options={sourceOptions}
              value={sourceValue}
              onChange={handleSourceChange}
            />
          </div>
          {!agentMode && activeSource && activeSource.containers.length > 1 && (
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
          {agentMode && (
            <>
              <input
                type="text"
                value={jobFilter}
                onChange={(e) => setJobFilter(e.target.value)}
                placeholder="Filter by job..."
                aria-label="Filter by job"
                className="px-2.5 py-1 text-xs rounded-md border border-stone-200 bg-white"
              />
              <input
                type="text"
                value={sessionFilter}
                onChange={(e) => setSessionFilter(e.target.value)}
                placeholder="Filter by session..."
                aria-label="Filter by session"
                className="px-2.5 py-1 text-xs rounded-md border border-stone-200 bg-white"
              />
            </>
          )}
          <Checkbox
            checked={follow}
            onChange={handleFollowChange}
            label={<span className="text-xs font-normal text-stone-600">Follow</span>}
          />
          {!agentMode && (
            <Checkbox
              checked={previous}
              onChange={handlePreviousChange}
              disabled={follow || !canPrevious}
              label={<span className="text-xs font-normal text-stone-600">Previous Container</span>}
            />
          )}
          {status && (
            <span data-volatile className="text-xs text-stone-500 ml-auto">
              {status}
            </span>
          )}
        </div>

        {/* Table */}
        <div className="p-6">
          <LogTable
            lines={visible}
            showAgentColumn={agentMode}
            onJobLink={(j) => navigate(`/jobs/${j.namespace}/${j.name}`)}
            onSessionLink={(s) => navigate(`/agents/${s.namespace}/${s.agentRef ?? ''}?session=${s.name}`)}
          />
        </div>
      </div>
    </div>
  );
}

export default LogsPage;
