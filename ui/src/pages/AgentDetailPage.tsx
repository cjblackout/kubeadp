import FactChip from '../components/FactChip';
import React, { useState, useRef, useEffect, useCallback } from 'react';
import { useParams, Link, useNavigate, useLocation, useSearchParams } from 'react-router-dom';
import { useHashTab } from '../hooks/useHashTab';
import { formatDateTime, formatISODate } from '../utils/time';
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import api, { Agent, Team, Project, agentHostsJobs, agentHostsSessions, formatHosts } from '../api/client';
import { EngineLabel } from '../components/EngineLabel';
import { useToast } from '../contexts/ToastContext';
import Labels from '../components/Labels';
import AgentStatusBadge from '../components/AgentStatusBadge';
import ConditionsSection from '../components/ConditionsSection';
import CopyButton from '../components/CopyButton';
import ConfirmDialog from '../components/ConfirmDialog';
import { DisplayName } from '../components/DisplayName';
import ResourceTable, { type ResourceColumn } from '../components/ResourceTable';
import Breadcrumbs from '../components/Breadcrumbs';
import { ErrorState } from '../components/ErrorState';
import RawButton from '../components/RawButton';
import { EditIconButton } from '../components/EditIconButton';
import TerminalPanel from '../components/TerminalPanel';
import { AgentWorkerTabs } from '../components/AgentWorkerTabs';
import { EnforcementBadge } from '../components/QuotaPanel';
import { DetailSkeleton } from '../components/Skeleton';
import SessionDrawer from '../components/SessionDrawer';
import HindsightMemoryRows from '../components/HindsightMemoryRows';
import AgentTemplateCard from '../components/AgentTemplateCard';
import MessagingCard from '../components/messaging/MessagingCard';
import AgentPodLogsViewer from '../components/AgentPodLogsViewer';
import MultiSelect from '../components/MultiSelect';
import ListEditor from '../components/ListEditor';
import { DeleteIconButton, SuspendIconButton } from '../components/ActionIconButtons';
import CreateButton from '../components/CreateButton';

type TabId = 'overview' | 'logs' | 'sessions' | 'models' | 'quota' | 'projects' | 'jobs' | 'auth' | 'maintenance' | 'terminal';

function conditionLabel(condition: { type: string; status: string; reason?: string; message?: string }): string | undefined {
  switch (condition.type) {
    case 'InstructionsLoaded': {
      if (condition.status === 'True') {
        return 'Global instructions: loaded';
      }
      if (condition.reason === 'NotConfigured') {
        return 'Global instructions: not configured';
      }
      if (condition.reason === 'Missing') {
        return 'Global instructions: configured but unreadable';
      }
      return 'Global instructions';
    }
    case 'MountsVisible': {
      if (condition.status === 'True') {
        return 'Mounted files and environment variables: visible to jobs';
      }
      if (condition.reason === 'Invisible') {
        return 'Mounted files or environment variables not visible to jobs';
      }
      return 'Mounted files and environment variables';
    }
    case 'SandboxReady':
      return condition.status === 'True' ? 'Sandbox: ready' : 'Sandbox: cannot start';
    case 'EngineSetupRequired':
      return condition.status === 'True' ? 'Engine setup: required' : 'Engine setup: ready';
    default:
      return condition.type;
  }
}

// formatBytes renders a byte count as a human-readable size (B, KiB, MiB, GiB, TiB).
function formatBytes(bytes: number | undefined): string {
  if (bytes === undefined || bytes === null) return '—';
  if (bytes < 1024) return `${bytes} B`;
  const units = ['KiB', 'MiB', 'GiB', 'TiB'];
  let value = bytes;
  let i = -1;
  while (value >= 1024 && i < units.length - 1) {
    value /= 1024;
    i += 1;
  }
  return `${value.toFixed(1)} ${units[i]}`;
}

// parseQuantityBytes parses a Kubernetes storage quantity (e.g. "10Gi", "500Mi",
// "5G", or plain bytes) into a byte count, or returns undefined if unrecognized.
function parseQuantityBytes(raw: string | undefined): number | undefined {
  if (!raw) return undefined;
  const match = /^(\d+(?:\.\d+)?)(Ki|Mi|Gi|Ti|Pi|K|M|G|T|P)?$/.exec(raw.trim());
  if (!match) return undefined;
  const num = Number(match[1]);
  if (!Number.isFinite(num)) return undefined;
  const unit = match[2] ?? '';
  const multipliers: Record<string, number> = {
    '': 1,
    Ki: 1024,
    Mi: 1024 ** 2,
    Gi: 1024 ** 3,
    Ti: 1024 ** 4,
    Pi: 1024 ** 5,
    K: 1000,
    M: 1000 ** 2,
    G: 1000 ** 3,
    T: 1000 ** 4,
    P: 1000 ** 5,
  };
  return Math.round(num * (multipliers[unit] ?? 1));
}

function SuspendResumeButton({ namespace, name, suspended, onSuccess }: { namespace: string; name: string; suspended: boolean; onSuccess: () => void }) {
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [optimisticSuspended, setOptimisticSuspended] = useState<boolean | null>(null);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const displaySuspended = optimisticSuspended !== null ? optimisticSuspended : suspended;

  useEffect(() => {
    return () => {
      if (timerRef.current) clearTimeout(timerRef.current);
    };
  }, []);

  const handleClick = async () => {
    if (timerRef.current) clearTimeout(timerRef.current);
    setLoading(true);
    setError('');
    const newState = !displaySuspended;
    try {
      if (displaySuspended) {
        await api.resumeAgent(namespace, name);
      } else {
        await api.suspendAgent(namespace, name);
      }
      setOptimisticSuspended(newState);
      timerRef.current = setTimeout(() => {
        onSuccess();
        setOptimisticSuspended(null);
        setLoading(false);
      }, 1500);
    } catch (err: unknown) {
      setOptimisticSuspended(null);
      setLoading(false);
      const isConflict = err instanceof Error && (err.message.includes('409') || err.message.includes('running jobs'));
      setError(isConflict ? 'Cannot suspend: agent has running jobs' : (newState ? 'Failed to suspend' : 'Failed to resume'));
      setTimeout(() => setError(''), 5000);
    }
  };
  return (
    <div className="flex items-center gap-2">
      <SuspendIconButton suspended={displaySuspended} onClick={handleClick} disabled={loading} />
      {error && <span className="text-xs text-red-500">{error}</span>}
    </div>
  );
}

function ServerConnectCommands({ namespace, agentName }: { namespace: string; agentName: string }) {
  const kocCmd = `kubeadp-cli agent attach ${agentName} -n ${namespace}`;

  return (
    <div>
      <h3 className="text-xs font-display font-semibold text-stone-500 mb-3">Quick Connect</h3>
      <div className="space-y-3">
        <div>
          <p className="text-xs text-stone-500 mb-1.5">
            Terminal command:
          </p>
          <div className="always-dark flex items-center gap-2 bg-stone-900 rounded-lg px-4 py-2.5 border border-stone-700">
            <code className="text-xs text-emerald-400 font-mono flex-1">{kocCmd}</code>
            <CopyButton text={kocCmd} />
          </div>
        </div>
      </div>
    </div>
  );
}

// Validate a comma-separated list of CIDR/IP entries.
// Returns null if valid, or an error string if invalid.
function validateAllowedIPs(input: string): string | null {
  if (!input.trim()) return null;
  const entries = input.split(',').map(s => s.trim()).filter(Boolean);
  for (const entry of entries) {
    // Match IPv4 with optional CIDR prefix
    if (!/^\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}(\/\d{1,2})?$/.test(entry)) {
      return `Invalid format: "${entry}". Expected IPv4 or CIDR (e.g. 10.0.0.0/8)`;
    }
    // Validate each octet
    const ipPart = entry.split('/')[0];
    const octets = ipPart.split('.').map(Number);
    if (octets.some(o => o < 0 || o > 255)) {
      return `Invalid IP: "${entry}". Each octet must be 0-255`;
    }
    // Validate CIDR prefix length
    if (entry.includes('/')) {
      const prefix = Number(entry.split('/')[1]);
      if (prefix < 0 || prefix > 32) {
        return `Invalid CIDR prefix: "${entry}". Must be 0-32`;
      }
    }
  }
  return null;
}


// Order: activity, live access, setup, security, upkeep.
const TABS: { id: TabId; label: string; icon: React.ReactNode }[] = [
  {
    id: 'overview',
    label: 'Overview',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <rect x="3" y="3" width="7" height="7" rx="1" />
        <rect x="14" y="3" width="7" height="7" rx="1" />
        <rect x="3" y="14" width="7" height="7" rx="1" />
        <rect x="14" y="14" width="7" height="7" rx="1" />
      </svg>
    ),
  },
  {
    id: 'projects',
    label: 'Projects',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z" />
      </svg>
    ),
  },
  {
    id: 'sessions',
    label: 'Sessions',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <rect x="2" y="3" width="20" height="14" rx="2" ry="2" />
        <line x1="8" y1="21" x2="16" y2="21" />
        <line x1="12" y1="17" x2="12" y2="21" />
      </svg>
    ),
  },
  {
    id: 'jobs',
    label: 'Jobs',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" />
        <polyline points="14 2 14 8 20 8" />
        <line x1="16" y1="13" x2="8" y2="13" />
        <line x1="16" y1="17" x2="8" y2="17" />
        <polyline points="10 9 9 9 8 9" />
      </svg>
    ),
  },
  {
    id: 'terminal',
    label: 'Terminal',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <polyline points="4 17 10 11 4 5" />
        <line x1="12" y1="19" x2="20" y2="19" />
      </svg>
    ),
  },
  {
    id: 'logs',
    label: 'Logs',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" />
        <polyline points="14 2 14 8 20 8" />
        <line x1="16" y1="13" x2="8" y2="13" />
        <line x1="16" y1="17" x2="8" y2="17" />
      </svg>
    ),
  },
  {
    id: 'models',
    label: 'Models',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <rect x="4" y="4" width="16" height="16" rx="2" />
        <rect x="9" y="9" width="6" height="6" />
        <path d="M9 2v2M15 2v2M9 20v2M15 20v2M2 9h2M2 15h2M20 9h2M20 15h2" />
      </svg>
    ),
  },
  {
    id: 'quota',
    label: 'Quota',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <circle cx="12" cy="12" r="10" />
        <polyline points="12 6 12 12 16 14" />
      </svg>
    ),
  },
  {
    id: 'auth',
    label: 'Auth',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <rect x="3" y="11" width="18" height="11" rx="2" ry="2" />
        <path d="M7 11V7a5 5 0 0 1 10 0v4" />
      </svg>
    ),
  },
  {
    id: 'maintenance',
    label: 'Maintenance',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <path d="M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76z" />
      </svg>
    ),
  },
];

// TeamPanel shows the team (peer group) an agent belongs to: the group name,
// the shared Secret, the other members with their role and readiness, and a
// short explanation of how agents join and leave a team.
function TeamPanel({ agent }: { agent: Agent }) {
  const { data, isLoading } = useQuery({
    queryKey: ['teams', agent.namespace],
    queryFn: () => api.listTeams(agent.namespace, { limit: 100 }),
  });

  const team: Team | undefined = data?.teams.find((t) => t.members.some((m) => m.name === agent.name));
  if (!team) return null;

  return (
    <div className="rounded-lg border border-stone-200 p-4">
      <div className="flex items-center justify-between mb-2">
        <h3 className="text-xs font-display font-semibold text-stone-500">Team</h3>
        <Link
          to={`/teams/${agent.namespace}/${team.group}`}
          className="text-xs text-primary-600 hover:text-primary-700 hover:underline focus:outline-none focus:ring-2 focus:ring-primary-500 rounded"
        >
          View Team
        </Link>
      </div>
      {isLoading ? (
        <p className="text-sm text-stone-400">Loading team…</p>
      ) : (
        <div className="space-y-3">
          <p className="text-sm text-stone-700 font-mono">{team.group}</p>
          <ul className="space-y-1">
            {team.members.map((m) => (
              <li key={m.name} className="flex items-center gap-2 text-sm">
                <Link
                  to={`/agents/${agent.namespace}/${m.name}`}
                  className="font-medium text-stone-800 hover:text-primary-600 focus:outline-none focus:ring-2 focus:ring-primary-500 rounded"
                >
                  {m.name}
                </Link>
                <span
                  className="px-1.5 py-0.5 rounded text-[11px] font-semibold bg-stone-100 text-stone-600"
                >
                  {formatHosts(m.hosts)}
                </span>
                <AgentStatusBadge suspended={m.suspended} ready={m.ready} />
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  );
}

const TAB_IDS: readonly TabId[] = TABS.map((t) => t.id);

function AgentDetailPage() {
  const { namespace, name } = useParams<{ namespace: string; name: string }>();
  const navigate = useNavigate();
  const location = useLocation();
  const { addToast } = useToast();
  const [showDeleteDialog, setShowDeleteDialog] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [showUpdateDialog, setShowUpdateDialog] = useState(false);

  const [activeTab, handleTabChange, setActiveTab] = useHashTab(TAB_IDS, 'overview');

  const { data: agent, isLoading, error, refetch } = useQuery({
    queryKey: ['agent', namespace, name],
    queryFn: () => api.getAgent(namespace!, name!),
    enabled: !!namespace && !!name,
    refetchInterval: (query) => {
      const a = query.state.data;
      // Poll every 3s while agent is in a transitional state (starting/stopping)
      if (a && !a.serverStatus?.suspended && !a.serverStatus?.ready) return 3000;
      return 10000;
    },
  });

  const [searchParams] = useSearchParams();
  const initialSession = searchParams.get('session');
  const [createSignal, setCreateSignal] = useState(0);

  // A ?session=X in the URL expands that session on the Sessions tab;
  // ?create=1 opens the "new session" form there.
  useEffect(() => {
    const wantsSession = searchParams.get('session');
    const wantsCreate = searchParams.get('create');
    if (wantsSession || wantsCreate) {
      setActiveTab('sessions');
      if (wantsCreate) setCreateSignal((n) => n + 1);
      // A reload shows the same session again, but does not open the form again.
      const session = wantsSession ? `?session=${encodeURIComponent(wantsSession)}` : '';
      window.history.replaceState(null, '', `${location.pathname}${session}#sessions`);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // If a link targets a tab this Agent does not host (jobs or sessions), fall back to overview.
  useEffect(() => {
    if (!agent) return;
    if (activeTab === 'jobs' && !agentHostsJobs(agent)) {
      setActiveTab('overview');
    } else if (activeTab === 'sessions' && !agentHostsSessions(agent)) {
      setActiveTab('overview');
    }
  }, [agent, activeTab]);

  if (isLoading) {
    return <DetailSkeleton />;
  }

  // A page left open shows the end of a deleted Agent, not its last state.
  const gone = (error as { status?: number } | null)?.status === 404;
  if (!agent || gone) {
    return (
      <ErrorState
        error={error}
        resource="Agent"
        notFoundDetail={`The agent "${name}" in namespace "${namespace}" does not exist.`}
        breadcrumbs={[{ label: 'Agents', to: '/agents' }, { label: name || '' }]}
        backTo="/agents"
        backLabel="Agents"
        onRetry={() => refetch()}
      />
    );
  }

  const terminalReady = !!(agent.serverStatus && agent.serverStatus.ready);
  const updatePending = (agent.conditions ?? []).find(
    (c) => c.type === 'UpdatePending' && c.status === 'True'
  );
  const hasCredentials = agent.credentials && agent.credentials.length > 0;
  const hasPlugins = agent.plugins && agent.plugins.length > 0;
  const hasConfig = agent.config && Object.keys(agent.config).length > 0;


  return (
    <div className="animate-fade-in">
      <Breadcrumbs items={[
        { label: 'Agents', to: '/agents' },
        { label: name! },
      ]} />

      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
        {/* Header */}
        <div className="px-6 py-5 border-b border-stone-100">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-[60%] sm:min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
                <h2 className="font-display text-xl font-bold text-stone-900 break-words">{agent.name}</h2>
                <span className="text-xs px-2 py-0.5 rounded bg-stone-100 text-stone-800 font-mono font-medium border border-stone-200">
                  <EngineLabel engine={agent.engine || 'opencode'} />
                  {agent.engineSource === 'default' && (
                    <span className="text-stone-500 ml-1">(default)</span>
                  )}
                </span>
                <AgentStatusBadge
                  suspended={agent.serverStatus?.suspended}
                  ready={agent.serverStatus?.ready}
                  deleting={agent.serverStatus?.deleting}
                />
              </div>
              <div className="mt-1.5">
                <FactChip label="Namespace">{agent.namespace}</FactChip>
              </div>
              {(() => {
                const blockingConditions = (agent.conditions ?? []).filter(
                  (c) =>
                    (c.status === 'False' &&
                      ['TeamValid', 'ConfigValid', 'SandboxReady'].includes(c.type)) ||
                    (c.status === 'True' && c.type === 'EngineSetupRequired')
                );
                if (blockingConditions.length === 0) return null;
                return (
                  <div
                    role="alert"
                    data-testid="agent-blocking-conditions"
                    className="mt-2 space-y-1"
                  >
                    {blockingConditions.map((c) => (
                      <div
                        key={c.type}
                        className="inline-flex flex-wrap items-center gap-1.5 px-2.5 py-1 rounded-md bg-red-50 dark:bg-red-950/40 border border-red-200 dark:border-red-800 text-xs text-red-700 dark:text-red-300"
                      >
                        <span className="font-semibold">{c.type}</span>
                        {c.reason && <span className="font-mono text-[11px] opacity-80">({c.reason})</span>}
                        {c.message && <span className="whitespace-pre-line break-words">— {c.message}</span>}
                      </div>
                    ))}
                  </div>
                );
              })()}
              {updatePending && (
                <div
                  role="status"
                  data-testid="agent-update-pending"
                  className="mt-2 inline-flex flex-wrap items-center gap-2 px-2.5 py-1 rounded-md bg-amber-50 dark:bg-amber-950/40 border border-amber-200 dark:border-amber-800 text-xs text-amber-700 dark:text-amber-300"
                >
                  <span>{updatePending.message}</span>
                  <button
                    type="button"
                    onClick={() => setShowUpdateDialog(true)}
                    className="px-2 py-0.5 rounded font-medium border border-amber-300 dark:border-amber-700 hover:bg-amber-100 dark:hover:bg-amber-900/60 transition-colors"
                  >
                    Update Now
                  </button>
                </div>
              )}
            </div>
            <div className="flex flex-wrap items-center gap-2 w-full sm:w-auto sm:shrink-0">
              {!agent.serverStatus?.deleting && (
                <CreateButton
                  items={[
                    ...(agentHostsJobs(agent)
                      ? [{ label: 'Job', to: `/jobs/create?agent=${agent.namespace}/${agent.name}` }]
                      : []),
                    ...(agentHostsSessions(agent)
                      ? [
                          {
                            label: 'Session',
                            onClick: () => {
                              setActiveTab('sessions');
                              setCreateSignal((n) => n + 1);
                            },
                          },
                        ]
                      : []),
                  ]}
                />
              )}
              {agent.serverStatus && !agent.serverStatus.deleting && (
                <SuspendResumeButton
                  namespace={agent.namespace}
                  name={agent.name}
                  suspended={agent.serverStatus.suspended}
                  onSuccess={() => refetch()}
                />
              )}
              <RawButton
                queryKey={['agent', namespace!, name!]}
                loadYaml={() => api.getAgentYaml(namespace!, name!)}
                resource="Agent"
                subtitle={`${namespace}/${name}`}
              />
              <EditIconButton to={`/agents/${agent.namespace}/${agent.name}/edit`} />
              <DeleteIconButton onClick={() => setShowDeleteDialog(true)} />
            </div>
          </div>
        </div>

        {/* Tab Bar */}
        <div className="tabbar">
          <nav className="tabbar-nav" aria-label="Tabs">
            {TABS.filter((tab) => {
            if (tab.id === 'jobs' && !agentHostsJobs(agent)) return false;
            if (tab.id === 'sessions' && !agentHostsSessions(agent)) return false;
            return true;
          }).map((tab) => {
              const isActive = activeTab === tab.id;
              // Hide terminal tab if server not ready
              if (tab.id === 'terminal' && !terminalReady) return null;
              return (
                <button
                  key={tab.id}
                  onClick={() => handleTabChange(tab.id)}
                  className={`tab ${
                    isActive
                      ? 'tab-active'
                      : 'tab-idle'
                  }`}
                >
                  <span className={isActive ? 'text-primary-600' : 'text-stone-400'}>{tab.icon}</span>
                  {tab.label}
                </button>
              );
            })}
          </nav>
        </div>

        {/* Tab Content */}
        {activeTab === 'overview' && (
          <div className="px-6 py-5 space-y-6">
            {/* Labels */}
            {agent.labels && Object.keys(agent.labels).length > 0 && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 mb-3">Labels</h3>
                <Labels labels={agent.labels} />
              </div>
            )}

            {/* Team */}
            {agent.teamRef?.name && (
              <TeamPanel agent={agent} />
            )}

            <MessagingCard namespace={agent.namespace} agent={agent.name} team={agent.teamRef?.name} />

            <AgentTemplateCard agent={agent} />

            {/* Storage */}
            {(() => {
              const persistence = agent.persistence;
              const storage = agent.workerStatus?.storage;
              const volumes = [
                {
                  label: 'Sessions',
                  pvc: `${agent.name}-server-sessions`,
                  size: persistence?.sessions?.size || '1Gi',
                  storageClassName: persistence?.sessions?.storageClassName,
                  usedBytes: storage?.sessions?.usedBytes,
                  requestedBytes: storage?.sessions?.requestedBytes,
                },
                {
                  label: 'Workspace',
                  pvc: `${agent.name}-server-workspace`,
                  size: persistence?.workspace?.size || '10Gi',
                  storageClassName: persistence?.workspace?.storageClassName,
                  usedBytes: storage?.workspace?.usedBytes,
                  requestedBytes: storage?.workspace?.requestedBytes,
                },
              ];
              return (
                <div>
                  <h3 className="text-xs font-display font-semibold text-stone-500 mb-4">Storage</h3>
                  {volumes.length > 0 ? (
                    <div className="space-y-2">
                      {volumes.map((vol) => {
                        const wantedBytes = parseQuantityBytes(vol.size);
                        const differs =
                          vol.requestedBytes !== undefined &&
                          wantedBytes !== undefined &&
                          wantedBytes !== vol.requestedBytes;
                        return (
                        <div key={vol.label} className="bg-stone-50 rounded-lg p-3 border border-stone-100">
                          <div className="flex items-center justify-between gap-3">
                            <span className="text-sm font-medium text-stone-800">{vol.label}</span>
                            {differs ? (
                              <span className="text-xs text-amber-700 font-mono">
                                {formatBytes(vol.requestedBytes)} (wanted {vol.size})
                              </span>
                            ) : (
                              <span className="text-xs text-stone-500 font-mono">{vol.size}</span>
                            )}
                          </div>
                          {vol.usedBytes !== undefined && (
                            <p className="text-xs text-stone-700 mt-1.5 font-mono">
                              <span className="text-stone-400 not-italic">Used</span> {formatBytes(vol.usedBytes)}
                              {vol.requestedBytes !== undefined && (
                                <>
                                  {' '}
                                  <span className="text-stone-400">· {differs ? 'Claim' : 'Requested'}</span> {formatBytes(vol.requestedBytes)}
                                </>
                              )}
                            </p>
                          )}
                          <p className="text-xs text-stone-500 mt-1 font-mono break-words">
                            PVC {vol.pvc}
                            {vol.storageClassName ? ` · storage class ${vol.storageClassName}` : ' · default storage class'}
                          </p>
                        </div>
                        );
                      })}
                    </div>
                  ) : (
                    <div className="bg-stone-50 rounded-lg p-3 border border-stone-100 text-xs text-stone-600">
                      Default volumes are provisioned automatically.
                    </div>
                  )}
                </div>
              );
            })()}

            {/* Memory */}
            {(() => {
              const oomKills = agent.workerStatus?.oomKillCount;
              if (!oomKills) return null;
              const lastAt = agent.workerStatus?.lastOOMKillAt;
              return (
                <div>
                  <h3 className="text-xs font-display font-semibold text-stone-500 mb-4">Memory</h3>
                  <div className="bg-stone-50 rounded-lg p-3 border border-stone-100">
                    <p className="text-xs text-stone-700">
                      <span className="text-stone-400">OOM Kills</span> {oomKills}
                      {lastAt && (
                        <>
                          {' '}
                          <span className="text-stone-400">· Last</span> <span title={formatISODate(lastAt)}>{formatDateTime(lastAt)}</span>
                        </>
                      )}
                    </p>
                  </div>
                </div>
              );
            })()}

            {/* Runtime */}
            <div data-testid="agent-runtime">
              <h3 className="text-xs font-display font-semibold text-stone-500 mb-4">Runtime</h3>
              {!agent.serverStatus && (
                <div className="mb-4 bg-amber-50 rounded-lg p-4 border border-amber-200">
                  <div className="flex items-center gap-2">
                    <span className="w-2 h-2 rounded-full bg-amber-500 animate-pulse" />
                    <p className="text-sm text-amber-700 font-medium">Agent server not created</p>
                  </div>
                </div>
              )}
                <div className="grid grid-cols-2 gap-x-6 gap-y-4">
                  {agent.serverStatus && (
                    <div>
                      <dt className="text-xs text-stone-400">Status</dt>
                      <dd className="mt-1 text-sm font-mono">
                        {agent.serverStatus.deleting ? (
                          <span className="text-red-600">Deleting</span>
                        ) : agent.serverStatus.suspended ? (
                          <span className="text-amber-600">Suspended</span>
                        ) : agent.serverStatus.ready ? (
                          <span className="text-emerald-600">Ready</span>
                        ) : (
                          <span className="text-stone-500">Not Ready</span>
                        )}
                      </dd>
                    </div>
                  )}
                  {agent.profile && (
                    <div>
                      <dt className="text-xs text-stone-400">Purpose</dt>
                      <dd className="mt-1 break-words text-sm text-stone-800">{agent.profile}</dd>
                    </div>
                  )}
                  {agent.workerStatus && (
                  <div>
                    <dt className="text-xs text-stone-400">Version</dt>
                    <dd className="mt-1 text-sm text-stone-700 font-mono break-all">{agent.workerStatus?.version || '—'}</dd>
                  </div>
                  )}
                  {agent.workerStatus && agentHostsJobs(agent) && (
                  <div>
                    <dt className="text-xs text-stone-400">Job Capacity</dt>
                    <dd className="mt-1 text-sm text-stone-700 font-mono break-all">
                      {agent.workerStatus?.capacity
                        ? `${agent.workerStatus.capacity.running ?? 0} running / ${agent.workerStatus.capacity.maxParallel ?? 4} max`
                        : '—'}
                    </dd>
                  </div>
                  )}
                  {agent.workerStatus && (
                  <div>
                    <dt className="text-xs text-stone-400">Storage Free</dt>
                    <dd className="mt-1 text-sm text-stone-700 font-mono break-all">
                      {agent.workerStatus?.disk?.totalBytes !== undefined
                        ? formatBytes(agent.workerStatus.disk.freeBytes ?? 0)
                        : '—'}
                    </dd>
                  </div>
                  )}
                  {agent.serverStatus && (
                  <div>
                    <dt className="text-xs text-stone-400">Deployment</dt>
                    <dd className="mt-1 text-sm text-stone-700 font-mono break-all">{agent.serverStatus?.deploymentName || '—'}</dd>
                  </div>
                  )}
                  {agent.serverStatus && (
                  <div>
                    <dt className="text-xs text-stone-400">Service</dt>
                    <dd className="mt-1 text-sm text-stone-700 font-mono break-all">{agent.serverStatus?.serviceName || '—'}</dd>
                  </div>
                  )}
                  {agent.serverStatus && (
                    <div className="col-span-2 sm:col-span-1">
                      <dt className="text-xs text-stone-400">URL</dt>
                      <dd className="mt-1 flex items-center gap-1.5">
                        <span className="text-sm text-stone-700 font-mono break-all">{agent.serverStatus.url}</span>
                        <CopyButton text={agent.serverStatus.url || ''} />
                      </dd>
                    </div>
                  )}
                  {agent.workspaceDir && (
                    <div>
                      <dt className="text-xs text-stone-400">Workspace Directory</dt>
                      <dd className="mt-1 text-sm text-stone-700 font-mono">{agent.workspaceDir}</dd>
                    </div>
                  )}
                  {agent.worker && Object.keys(agent.worker).length > 0 && (
                    <div className="col-span-2">
                      <dt className="text-xs text-stone-400">Job Settings</dt>
                      <dd className="mt-1 text-xs text-stone-700 font-mono bg-stone-50 px-3 py-2 rounded-lg border border-stone-100 whitespace-pre-wrap">
                        {JSON.stringify(agent.worker, null, 2)}
                      </dd>
                    </div>
                  )}
                  <HindsightMemoryRows
                    memory={agent.hindsightMemory}
                  />
                  {agent.compaction && Object.keys(agent.compaction).length > 0 && (
                    <div className="col-span-2">
                      <dt className="text-xs text-stone-400">Compaction</dt>
                      <dd className="mt-1 text-xs text-stone-700">
                        <div className="grid grid-cols-2 gap-x-6 gap-y-1">
                          {agent.compaction.auto !== undefined && (
                            <div className="flex justify-between">
                              <span className="text-stone-400">Automatic Compaction</span>
                              <span>{agent.compaction.auto ? 'On' : 'Off'}</span>
                            </div>
                          )}
                          {agent.compaction.thresholdTokens !== undefined && (
                            <div className="flex justify-between">
                              <span className="text-stone-400">Compaction Threshold</span>
                              <span>{agent.compaction.thresholdTokens}</span>
                            </div>
                          )}
                          {agent.compaction.keepTokens !== undefined && (
                            <div className="flex justify-between">
                              <span className="text-stone-400">Retained Tokens</span>
                              <span>{agent.compaction.keepTokens}</span>
                            </div>
                          )}
                          {agent.compaction.model && (
                            <div className="flex justify-between">
                              <span className="text-stone-400">Model</span>
                              <span>{agent.compaction.model}</span>
                            </div>
                          )}
                          {agent.compaction.instructions && (
                            <div className="col-span-2 flex justify-between">
                              <span className="text-stone-400">Instructions</span>
                              <span className="text-stone-700">{agent.compaction.instructions}</span>
                            </div>
                          )}
                          {agent.compaction.beforeRetry !== undefined && (
                            <div className="flex justify-between">
                              <span className="text-stone-400">Compact Before Retry</span>
                              <span>{agent.compaction.beforeRetry ? 'On' : 'Off'}</span>
                            </div>
                          )}
                        </div>
                      </dd>
                    </div>
                  )}
                </div>
              </div>

            {/* Job Management */}
            {((agentHostsJobs(agent) && (agent.maxConcurrentJobs || agent.quota)) || agent.quotaStatus || agent.standby) && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 mb-4">{agentHostsJobs(agent) ? 'Job Limits' : 'Limits'}</h3>
                <div className="grid grid-cols-2 gap-x-6 gap-y-4">
                  {agentHostsJobs(agent) && agent.maxConcurrentJobs && (
                    <div>
                      <dt className="text-xs text-stone-400">Maximum Concurrent Jobs</dt>
                      <dd className="mt-1 text-sm text-stone-700 font-mono">{agent.maxConcurrentJobs}</dd>
                    </div>
                  )}
                  {agentHostsJobs(agent) && agent.quota && (
                    <div>
                      <dt className="text-xs text-stone-400">Quota</dt>
                      <dd className="mt-1 text-sm text-stone-700">
                        Max <span className="font-mono font-medium text-stone-800">{agent.quota.maxJobStarts}</span> starts per{' '}
                        <span className="font-mono font-medium text-stone-800">{agent.quota.windowSeconds}</span>s
                      </dd>
                    </div>
                  )}
                  {agent.quotaStatus && agent.quotaStatus.enforcement && (
                    <div>
                      <dt className="text-xs text-stone-400">Provider Quota</dt>
                      <dd className="mt-1 flex items-center gap-2 text-sm text-stone-700">
                        <EnforcementBadge mode={agent.quotaStatus.enforcement} />
                        {agent.quotaStatus.canUsePercent !== undefined && (
                          <span className="font-mono text-stone-600">{agent.quotaStatus.canUsePercent}% can use</span>
                        )}
                      </dd>
                    </div>
                  )}
                  {agent.standby && (
                    <div>
                      <dt className="text-xs text-stone-400">Standby</dt>
                      <dd className="mt-1 text-sm text-stone-700">
                        Idle Timeout <span className="font-mono font-medium text-stone-800">{agent.standby.idleTimeout}</span> idle
                      </dd>
                    </div>
                  )}
                </div>
              </div>
            )}

            {/* Git Sync Status */}
            {agent.serverStatus?.gitSyncStatuses && agent.serverStatus.gitSyncStatuses.length > 0 && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 mb-3">Git Sync</h3>
                <div className="space-y-2">
                  {agent.serverStatus.gitSyncStatuses.map((gs, idx) => (
                    <div key={idx} className="bg-stone-50 rounded-lg p-3 border border-stone-100">
                      <div className="flex items-center justify-between gap-3">
                        <span className="font-medium text-sm text-stone-800">{gs.name}</span>
                        {gs.commitHash && (
                          <span className="text-[11px] font-mono text-stone-500 bg-stone-100 px-2 py-0.5 rounded">
                            {gs.commitHash.substring(0, 12)}
                          </span>
                        )}
                      </div>
                      {gs.lastSynced && (
                        <p className="text-xs text-stone-400 mt-1">
                          Last synced: <span title={formatISODate(gs.lastSynced)}>{formatDateTime(gs.lastSynced)}</span>
                        </p>
                      )}
                    </div>
                  ))}
                </div>
                {agent.conditions?.some(c => c.type === 'GitSyncPending' && c.status === 'True') && (
                  <div className="mt-2 bg-amber-50 rounded-lg p-3 border border-amber-200">
                    <div className="flex items-center gap-2">
                      <span className="w-2 h-2 rounded-full bg-amber-500 animate-pulse" />
                      <p className="text-sm text-amber-700 font-medium">Rollout pending</p>
                    </div>
                    <p className="text-xs text-amber-600 mt-1">
                      {agent.conditions.find(c => c.type === 'GitSyncPending')?.message}
                    </p>
                  </div>
                )}
              </div>
            )}

            {/* Quick Connect */}
            {agent.serverStatus && (
              <ServerConnectCommands
                namespace={agent.namespace}
                agentName={agent.name}
              />
            )}

            {/* Conditions */}
            <ConditionsSection conditions={agent.conditions} />

            {/* Credentials */}
            {hasCredentials && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 mb-3">
                  Credentials ({agent.credentials!.length})
                </h3>
                <div className="space-y-2">
                  {agent.credentials!.map((cred, idx) => (
                    <div key={idx} className="bg-stone-50 rounded-lg p-3 border border-stone-100">
                      <div className="flex items-center justify-between gap-3">
                        <span className="font-medium text-sm text-stone-800">{cred.name}</span>
                        <span className="text-xs text-stone-400 font-mono">{cred.secretRef}</span>
                      </div>
                      {(cred.env || cred.mountPath) && (
                        <div className="mt-1 text-xs text-stone-500 space-x-3">
                          {cred.env && <span>ENV: <span className="font-mono">{cred.env}</span></span>}
                          {cred.mountPath && <span>Mount: <span className="font-mono">{cred.mountPath}</span></span>}
                        </div>
                      )}
                    </div>
                  ))}
                </div>
              </div>
            )}

            {/* Plugins */}
            {hasPlugins && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 mb-3">
                  Plugins ({agent.plugins!.length})
                </h3>
                <div className="space-y-2">
                  {agent.plugins!.map((plugin, idx) => (
                    <div key={idx} className="bg-stone-50 rounded-lg p-3 border border-stone-100">
                      <div className="flex items-center justify-between gap-3">
                        <span className="font-medium text-sm text-stone-800 font-mono">
                          {plugin.name}
                        </span>
                        {plugin.target && (
                          <span className={`text-[11px] px-2 py-0.5 rounded-md border font-medium ${
                            plugin.target === 'tui'
                              ? 'bg-amber-50 text-amber-600 border-amber-200'
                              : 'bg-teal-50 text-teal-600 border-teal-200'
                          }`}>
                            {plugin.target}
                          </span>
                        )}
                      </div>
                      {plugin.options && Object.keys(plugin.options).length > 0 && (
                        <pre className="mt-2 text-[11px] text-stone-500 font-mono bg-stone-100 rounded p-2 overflow-x-auto">
                          {JSON.stringify(plugin.options, null, 2)}
                        </pre>
                      )}
                    </div>
                  ))}
                </div>
              </div>
            )}

            {/* OpenCode Config */}
            {hasConfig && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 mb-3">
                  OpenCode Config
                </h3>
                <pre className="text-xs text-stone-600 font-mono bg-stone-50 rounded-lg p-4 border border-stone-100 overflow-x-auto">
                  {JSON.stringify(agent.config, null, 2)}
                </pre>
              </div>
            )}
          </div>
        )}

        {agentHostsSessions(agent) && activeTab === 'overview' && (
          <div className="px-6 py-4 border-t border-stone-100 space-y-4">
            <h3 className="text-sm font-medium text-stone-800">Session Hosting</h3>
            <div className="grid grid-cols-1 md:grid-cols-2 gap-4 text-xs text-stone-600">
              <div className="rounded-lg bg-stone-50 border border-stone-200 p-3 space-y-1">
                <div className="font-medium text-stone-800">Settings</div>
                <div>A2A: {agent.orchestrator?.a2a?.enabled !== false ? 'enabled' : 'disabled'} (port {agent.orchestrator?.a2a?.port ?? 8002})</div>
                <div>Synchronization Interval: {agent.orchestrator?.repoSync?.periodSeconds ?? 60}s</div>
              </div>
              <div className="rounded-lg bg-stone-50 border border-stone-200 p-3 space-y-1">
                <div className="font-medium text-stone-800">Components</div>
                <div>Deployment Ready: {agent.orchestratorStatus?.deploymentReady === undefined ? 'unknown' : agent.orchestratorStatus?.deploymentReady ? 'Yes' : 'No'}</div>
                <div>Synchronization Sidecar Ready: {agent.orchestratorStatus?.repoSyncReady === undefined ? 'unknown' : agent.orchestratorStatus?.repoSyncReady ? 'Yes' : 'No'}</div>
                <div>Services: {agent.orchestratorStatus?.services === undefined ? 'unknown' : agent.orchestratorStatus?.services?.join(', ') || 'None'}</div>
              </div>
            </div>
          </div>
        )}

        {activeTab === 'sessions' && agentHostsSessions(agent) && (
          <SessionDrawer
            namespace={agent.namespace}
            agentName={agent.name}
            initialOpenSession={initialSession}
            createSignal={createSignal}
          />
        )}

        {activeTab === 'projects' && <AgentProjectsPanel agent={agent} />}

        {['models', 'quota', 'jobs', 'auth', 'maintenance'].includes(activeTab) && (
          <AgentWorkerTabs agent={agent} tab={activeTab} />
        )}

        {activeTab === 'terminal' && terminalReady && (
          <div className="p-4">
            <TerminalPanel namespace={agent.namespace} agentName={agent.name} defaultMode="expanded" />
          </div>
        )}

        {activeTab === 'logs' && (
          <div className="p-4">
            <AgentPodLogsViewer namespace={namespace!} agentName={name!} />
          </div>
        )}
      </div>

      <ConfirmDialog
        open={showDeleteDialog}
        title="Delete Agent"
        message={`Are you sure you want to delete agent "${name}"? This will remove the deployment, service, and all associated resources. This action cannot be undone.`}
        confirmLabel="Delete"
        variant="danger"
        onConfirm={async () => {
          setShowDeleteDialog(false);
          setDeleting(true);
          try {
            await api.deleteAgent(namespace!, name!);
            addToast(`Agent "${name}" deleted`, 'success');
            navigate('/agents');
          } catch (err) {
            addToast(`Failed to delete agent: ${(err as Error).message}`, 'error');
            setDeleting(false);
          }
        }}
        onCancel={() => setShowDeleteDialog(false)}
      />

      <ConfirmDialog
        open={showUpdateDialog}
        title="Update Now"
        message="The agent is restarted immediately. Running jobs are interrupted and resumed afterwards."
        confirmLabel="Update Now"
        variant="warning"
        onConfirm={async () => {
          setShowUpdateDialog(false);
          try {
            await api.updateAgentNow(namespace!, name!);
            addToast('Agent update started', 'success');
            await refetch();
          } catch (err) {
            addToast(`Could not start the update: ${(err as Error).message}`, 'error');
          }
        }}
        onCancel={() => setShowUpdateDialog(false)}
      />
    </div>
  );
}

export default AgentDetailPage;

const AgentProjectsPanel: React.FC<{ agent: Agent }> = ({ agent }) => {
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const currentProjects = (agent.projects ?? []).map((p) => p.name);
  const [editing, setEditing] = useState(false);
  const [selected, setSelected] = useState<string[]>(currentProjects);

  useEffect(() => {
    setSelected((agent.projects ?? []).map((p) => p.name));
  }, [agent.projects]);

  const { data: projectsData } = useQuery({
    queryKey: ['projects', agent.namespace],
    queryFn: () => api.listProjects(agent.namespace),
  });

  const projectByName = new Map<string, Project>(
    (projectsData?.projects || []).map((p) => [p.name, p]),
  );

  const allProjectNames = Array.from(
    new Set([
      ...currentProjects,
      ...(projectsData?.projects || []).map((p) => p.name),
    ]),
  ).sort();

  const updateMutation = useMutation({
    mutationFn: (nextProjects: string[]) =>
      api.patchAgent(agent.namespace, agent.name, {
        generation: agent.generation,
        spec: { projects: nextProjects.map((name) => ({ name })) },
      }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['agent', agent.namespace, agent.name] });
      addToast('Agent projects updated', 'success');
      setEditing(false);
    },
    onError: (err: Error) => {
      addToast(`Failed to update projects: ${err.message}`, 'error');
    },
  });

  const projectColumns: ResourceColumn<string>[] = [
    {
      key: 'name',
      label: 'Name',
      mobileRole: 'name',
      render: (proj) => (
        <Link
          to={`/projects/${agent.namespace}/${proj}`}
          className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors"
        >
          <DisplayName name={proj} displayName={projectByName.get(proj)?.displayName} />
        </Link>
      ),
    },
    {
      key: 'contexts',
      label: 'Contexts',
      mobileLabel: 'Contexts',
      render: (proj) => (
        <span className="font-mono text-xs text-stone-600">
          {projectByName.get(proj)?.repos?.map((r) => r.name).join(', ') || '—'}
        </span>
      ),
    },
  ];

  return (
    <div data-testid="agent-projects-panel" className="px-4 sm:px-6 py-5">
      <div className="flex items-center justify-between gap-2 mb-3">
        <h3 className="text-xs font-display font-semibold text-stone-500">Projects</h3>
        {!editing && (
          <button
            type="button"
            onClick={() => setEditing(true)}
            className="text-xs font-medium text-primary-600 hover:text-primary-700 hover:underline"
          >
            Edit Projects
          </button>
        )}
      </div>
      {!editing ? (
        <ResourceTable
          rows={currentProjects}
          columns={projectColumns}
          getRowKey={(proj) => proj}
          ariaLabel="Projects"
          emptyState={<p className="p-4 text-sm text-stone-500">No projects.</p>}
        />
      ) : (
        <div className="space-y-2.5 bg-stone-50 p-3.5 rounded-lg border border-stone-200">
          <div className="flex flex-wrap items-center gap-2">
            <MultiSelect
              label="Projects"
              allLabel="Select projects"
              options={allProjectNames.map((name) => ({ value: name, label: name }))}
              selected={selected}
              onChange={setSelected}
            />
            <button
              type="button"
              disabled={selected.length === 0 || updateMutation.isPending}
              onClick={() => updateMutation.mutate(selected)}
              className="px-3 py-1.5 text-xs font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-40 transition-colors"
            >
              {updateMutation.isPending ? 'Saving...' : 'Save Projects'}
            </button>
            <button
              type="button"
              onClick={() => {
                setSelected(currentProjects);
                setEditing(false);
              }}
              className="px-3 py-1.5 text-xs font-medium text-stone-600 bg-white border border-stone-200 rounded-lg hover:bg-stone-100 transition-colors"
            >
              Cancel
            </button>
          </div>
          {selected.length === 0 && (
            <p className="text-xs text-red-600" role="alert">
              Select at least one project.
            </p>
          )}
        </div>
      )}
    </div>
  );
};
