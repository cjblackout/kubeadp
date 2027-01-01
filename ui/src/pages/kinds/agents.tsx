// Copyright Contributors to the kubeadp project

import { useMemo } from 'react';
import api, {
  agentHostsJobs,
  agentHostsSessions,
  engineDisplayName,
  formatHosts,
  type Agent,
} from '../../api/client';
import AgentForm from '../../components/AgentForm';
import AgentStatusBadge from '../../components/AgentStatusBadge';
import { AgentIcon } from '../../components/EmptyState';
import { EngineLabel } from '../../components/EngineLabel';
import { useListParam } from '../../hooks/useFilterState';
import { LIST_PAGE_SIZE, useListAll } from '../../hooks/useListAll';
import { LABEL_AGENT_TEMPLATE } from '../../utils/labels';
import { addLabel, ageCol, monoLink, nameLink, none, nsCol, useFilterOptions } from './columns';
import type { ResourceDetailKindSpec } from './types';
import { useEffect, useState } from 'react';
import type { ReactNode } from 'react';
import { Link, useLocation, useNavigate } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useToast } from '../../contexts/ToastContext';
import { formatDateTime, formatISODate } from '../../utils/time';
import ConditionsSection from '../../components/ConditionsSection';
import ConfirmDialog from '../../components/ConfirmDialog';
import CopyButton from '../../components/CopyButton';
import CreateButton from '../../components/CreateButton';
import { DisplayName } from '../../components/DisplayName';
import Labels from '../../components/Labels';
import AgentTemplateCard from '../../components/AgentTemplateCard';
import MessagingCard from '../../components/messaging/MessagingCard';
import { AgentWorkerTabs } from '../../components/AgentWorkerTabs';
import TerminalPanel from '../../components/TerminalPanel';
import AgentPodLogsViewer from '../../components/AgentPodLogsViewer';
import SessionDrawer from '../../components/SessionDrawer';
import MultiSelect from '../../components/MultiSelect';
import { EnforcementBadge } from '../../components/QuotaPanel';
import HindsightMemoryRows from '../../components/HindsightMemoryRows';
import { ActionIconButton, SuspendIconButton } from '../../components/ActionIconButtons';
import { ResourceTable, type ResourceColumn } from '../../components/ResourceTable';
import { iconClock, iconFile, iconFilePlus, iconFolder, iconGrid, iconList, iconLock, iconMonitor, iconTerminal, iconWrench } from './icons';
import type { DetailContext, DetailTab, ResourceDetailSpec } from './types';

const STATUS_OPTIONS = [
  { value: 'live', label: 'Live' },
  { value: 'starting', label: 'Starting' },
  { value: 'suspended', label: 'Suspended' },
  { value: 'deleting', label: 'Deleting' },
];

function getAgentStatus(agent: Agent): string {
  if (agent.serverStatus?.deleting) return 'deleting';
  if (agent.serverStatus?.suspended) return 'suspended';
  if (agent.serverStatus?.ready) return 'live';
  return 'starting';
}

const agentTabIds = ['overview', 'projects', 'sessions', 'jobs', 'terminal', 'logs', 'models', 'quota', 'auth', 'maintenance'] as const;

function formatBytes(b?: number): string {
  if (b === undefined || b === null) return '—';
  if (b < 1024) return `${b} B`;
  const units = ['KiB', 'MiB', 'GiB', 'TiB'];
  let v = b;
  let i = -1;
  do {
    v /= 1024;
    i++;
  } while (v >= 1024 && i < units.length - 1);
  return `${v.toFixed(1)} ${units[i]}`;
}

const QUANTITY_RE = /^(\d+(\.\d+)?)([KMGTP]i?)?$/;
function parseQuantityBytes(raw: string): number | undefined {
  const m = QUANTITY_RE.exec(raw || '');
  if (!m) return undefined;
  const n = Number(m[1]);
  const suffix = m[3] || '';
  if (!suffix) return n;
  const base = suffix.endsWith('i') ? 1024 : 1000;
  const units: Record<string, number> = { K: 1, M: 2, G: 3, T: 4, P: 5 };
  const power = units[suffix[0]];
  if (!power) return undefined;
  return Math.round(n * Math.pow(base, power));
}

function labelForCondition(c: { type: string; status: string; reason?: string }): string {
  if (c.type === 'InstructionsLoaded') {
    if (c.status === 'True') return 'Global instructions: loaded';
    if (c.reason === 'NotConfigured') return 'Global instructions: not configured';
    if (c.reason === 'Missing') return 'Global instructions: configured but unreadable';
    return 'Global instructions';
  }
  if (c.type === 'MountsVisible') {
    if (c.status === 'True') return 'Mounted files and environment variables: visible to jobs';
    if (c.reason === 'Invisible') return 'Mounted files or environment variables not visible to jobs';
    return 'Mounted files and environment variables';
  }
  if (c.type === 'SandboxReady') return c.status === 'True' ? 'Sandbox: ready' : 'Sandbox: cannot start';
  if (c.type === 'EngineSetupRequired')
    return c.status === 'True' ? 'Engine setup: required' : 'Engine setup: ready';
  return c.type;
}

function KvRow({ label, span, children }: { label: string; span?: boolean; children: ReactNode }) {
  return (
    <div className={span ? 'col-span-2' : undefined}>
      <dt className="text-xs text-stone-400">{label}</dt>
      <dd className="mt-0.5 text-sm text-stone-800 break-words">{children}</dd>
    </div>
  );
}

function ServerConnectCommands({ ns, agentName }: { ns: string; agentName: string }) {
  const cmd = `kubeadp-cli agent attach ${agentName} -n ${ns}`;
  return (
    <div>
      <h3 className="text-xs font-display font-semibold text-stone-500 mb-3">Quick Connect</h3>
      <div className="space-y-3">
        <div>
          <p className="text-xs text-stone-500 mb-1.5">Terminal command:</p>
          <div className="always-dark flex items-center gap-2 bg-stone-900 rounded-lg px-4 py-2.5 border border-stone-700">
            <code className="text-xs text-emerald-400 font-mono flex-1">{cmd}</code>
            <CopyButton text={cmd} />
          </div>
        </div>
      </div>
    </div>
  );
}

function TeamPanel({ agent }: { agent: Agent }) {
  const { data: teams } = useQuery({
    queryKey: ['teams', agent.namespace],
    queryFn: () => api.listTeams(agent.namespace, { limit: 100 }),
  });
  const team = (teams?.teams || []).find((t) => (t.members || []).some((m) => m.name === agent.name));
  if (!team) return null;
  return (
    <div>
      <div className="flex items-center justify-between">
        <h3 className="text-sm font-semibold text-stone-800">Team</h3>
        <Link className="text-xs font-medium text-primary-600 hover:underline" to={`/teams/${agent.namespace}/${team.group}`}>
          View Team
        </Link>
      </div>
      <div className="mt-2 rounded-xl border border-stone-200 divide-y divide-stone-100">
        <div className="px-3 py-2">
          <div className="text-sm font-mono text-stone-800">{team.group}</div>
          <div className="mt-1 space-y-1">
            {(team.members || []).map((m) => (
              <div key={m.name} className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs">
                <Link className="text-primary-600 hover:underline font-medium" to={`/agents/${agent.namespace}/${m.name}`}>
                  {m.name}
                </Link>
                <span className="text-stone-500">{formatHosts(m.hosts)}</span>
                <AgentStatusBadge suspended={m.suspended} ready={m.ready} />
              </div>
            ))}
          </div>
        </div>
      </div>
    </div>
  );
}

function AgentProjectsPanel({ agent }: { agent: Agent }) {
  const { addToast } = useToast();
  const queryClient = useQueryClient();
  const currentProjects = (agent.projects || []).map((p) => p.name);
  const { data: all } = useQuery({
    queryKey: ['projects', agent.namespace],
    queryFn: () => api.listProjects(agent.namespace),
  });
  const projectByName = new Map((all?.projects || []).map((p) => [p.name, p] as const));
  const optionNames = Array.from(
    // A project that is still attached but no longer listed must stay selectable,
    // otherwise a save would drop it silently.
    new Set([...currentProjects, ...projectByName.keys()]),
  ).sort();
  const [editing, setEditing] = useState(false);
  const [selected, setSelected] = useState<string[]>(currentProjects);
  const update = useMutation({
    mutationFn: (names: string[]) => {
      const value = names.filter(Boolean);
      if (value.length === 0) throw new Error('an Agent needs at least one Project');
      return api.patchAgent(agent.namespace, agent.name, {
        generation: agent.generation,
        spec: { projects: value.map((name) => ({ name })) },
      });
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['agent', agent.namespace, agent.name] });
      addToast('Agent projects updated', 'success');
      setEditing(false);
    },
    onError: (e: Error) => addToast(`Failed to update projects: ${e.message}`, 'error'),
  });
  const cols: ResourceColumn<string>[] = [
    {
      key: 'name',
      label: 'Name',
      mobileRole: 'name',
      render: (n) => (
        <Link className="font-medium text-primary-600 hover:underline" to={`/projects/${agent.namespace}/${n}`}>
          <DisplayName name={n} displayName={projectByName.get(n)?.displayName} />
        </Link>
      ),
    },
    {
      key: 'contexts',
      label: 'Contexts',
      mobileLabel: 'Contexts',
      render: (n) => (
        <span className="text-xs text-stone-600">
          {(projectByName.get(n)?.repos || []).map((r) => r.name).join(', ') || '—'}
        </span>
      ),
    },
  ];
  return (
    <div data-testid="agent-projects-panel" className="px-4 sm:px-6 py-5">
      <div className="flex items-center justify-between">
        <h3 className="text-sm font-semibold text-stone-800">Projects</h3>
        {!editing && (
          <button
            type="button"
            className="text-xs font-medium text-primary-600 hover:underline"
            onClick={() => {
              setSelected(currentProjects);
              setEditing(true);
            }}
          >
            Edit Projects
          </button>
        )}
      </div>
      <div className="mt-3">
        {!editing ? (
          <ResourceTable<string>
            rows={currentProjects}
            columns={cols}
            getRowKey={(n) => n}
            ariaLabel="Projects"
            emptyState={<p className="p-4 text-sm text-stone-500">No projects.</p>}
          />
        ) : (
          <div className="space-y-2.5 bg-stone-50 p-3.5 rounded-lg border border-stone-200">
            <div className="flex flex-wrap items-center gap-2">
              <MultiSelect
                label="Projects"
                allLabel="Select projects"
                options={optionNames.map((name) => ({ value: name, label: name }))}
                selected={selected}
                onChange={setSelected}
              />
              <button
                type="button"
                disabled={selected.length === 0 || update.isPending}
                onClick={() => update.mutate(selected)}
                className="px-3 py-1.5 text-xs font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-40 transition-colors"
              >
                {update.isPending ? 'Saving...' : 'Save Projects'}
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
    </div>
  );
}

function SuspendResumeButton({
  namespace,
  name,
  suspended,
  onSuccess,
}: {
  namespace: string;
  name: string;
  suspended: boolean;
  onSuccess: () => void;
}) {
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [optimistic, setOptimistic] = useState<boolean | null>(null);
  const displaySuspended = optimistic !== null ? optimistic : suspended;
  const handleClick = async () => {
    setLoading(true);
    setError('');
    const newState = !displaySuspended;
    try {
      if (displaySuspended) await api.resumeAgent(namespace, name);
      else await api.suspendAgent(namespace, name);
      setOptimistic(newState);
      setTimeout(() => {
        onSuccess();
        setOptimistic(null);
        setLoading(false);
      }, 1500);
    } catch (err: unknown) {
      setOptimistic(null);
      setLoading(false);
      const isConflict =
        err instanceof Error && (err.message.includes('409') || err.message.includes('running jobs'));
      setError(
        isConflict ? 'Cannot suspend: agent has running jobs' : newState ? 'Failed to suspend' : 'Failed to resume',
      );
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

const ENGINE_CHIP = 'text-xs px-2 py-0.5 rounded bg-stone-100 text-stone-800 font-mono font-medium border border-stone-200';

function AgentOverview({ agent }: { agent: Agent }) {
  const hasCredentials = agent.credentials && agent.credentials.length > 0;
  const hasPlugins = agent.plugins && agent.plugins.length > 0;
  const hasConfig = agent.config && Object.keys(agent.config).length > 0;
  const storage = agent.workerStatus?.storage;
  const volumes = [
    {
      label: 'Sessions',
      pvc: `${agent.name}-server-sessions`,
      size: agent.persistence?.sessions?.size || '1Gi',
      sc: agent.persistence?.sessions?.storageClassName,
      used: storage?.sessions?.usedBytes,
      req: storage?.sessions?.requestedBytes,
    },
    {
      label: 'Workspace',
      pvc: `${agent.name}-server-workspace`,
      size: agent.persistence?.workspace?.size || '10Gi',
      sc: agent.persistence?.workspace?.storageClassName,
      used: storage?.workspace?.usedBytes,
      req: storage?.workspace?.requestedBytes,
    },
  ];
  const oomKills = agent.workerStatus?.oomKillCount;
  const hasSessionHosting = agentHostsSessions(agent);
  return (
    <>
      {agent.labels && Object.keys(agent.labels).length > 0 && (
        <div>
          <h3 className="text-xs font-display font-semibold text-stone-500 mb-3">Labels</h3>
          <Labels labels={agent.labels} />
        </div>
      )}
      {agent.teamRef?.name && <TeamPanel agent={agent} />}
      <MessagingCard namespace={agent.namespace} agent={agent.name} team={agent.teamRef?.name} />
      <AgentTemplateCard agent={agent} />
      <div>
        <h3 className="text-xs font-display font-semibold text-stone-500 mb-4">Storage</h3>
        {volumes.length > 0 ? (
          <div className="space-y-2">
            {volumes.map((vol) => {
              const wantedBytes = parseQuantityBytes(vol.size);
              const differs =
                vol.req !== undefined && wantedBytes !== undefined && wantedBytes !== vol.req;
              return (
                <div key={vol.label} className="bg-stone-50 rounded-lg p-3 border border-stone-100">
                  <div className="flex items-center justify-between gap-3">
                    <span className="text-sm font-medium text-stone-800">{vol.label}</span>
                    {differs ? (
                      <span className="text-xs text-amber-700 font-mono">
                        {formatBytes(vol.req)} (wanted {vol.size})
                      </span>
                    ) : (
                      <span className="text-xs text-stone-500 font-mono">{vol.size}</span>
                    )}
                  </div>
                  {vol.used !== undefined && (
                    <p className="text-xs text-stone-700 mt-1.5 font-mono">
                      <span className="text-stone-400 not-italic">Used</span> {formatBytes(vol.used)}
                      {vol.req !== undefined && (
                        <>
                          {' '}
                          <span className="text-stone-400">· {differs ? 'Claim' : 'Requested'}</span>{' '}
                          {formatBytes(vol.req)}
                        </>
                      )}
                    </p>
                  )}
                  <p className="text-xs text-stone-500 mt-1 font-mono break-words">
                    PVC {vol.pvc}
                    {vol.sc ? ` · storage class ${vol.sc}` : ' · default storage class'}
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
      {!!oomKills && (
        <div>
          <h3 className="text-xs font-display font-semibold text-stone-500 mb-4">Memory</h3>
          <div className="bg-stone-50 rounded-lg p-3 border border-stone-100">
            <p className="text-xs text-stone-700">
              <span className="text-stone-400">OOM Kills</span> {oomKills}
              {agent.workerStatus?.lastOOMKillAt && (
                <>
                  {' '}
                  <span className="text-stone-400">· Last</span>{' '}
                  <span title={formatISODate(agent.workerStatus.lastOOMKillAt)}>
                    {formatDateTime(agent.workerStatus.lastOOMKillAt)}
                  </span>
                </>
              )}
            </p>
          </div>
        </div>
      )}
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
        <dl className="grid grid-cols-2 gap-x-6 gap-y-4">
          {agent.serverStatus && (
            <KvRow label="Status">
              {agent.serverStatus.deleting ? (
                <span className="text-red-600">Deleting</span>
              ) : agent.serverStatus.suspended ? (
                <span className="text-amber-600">Suspended</span>
              ) : agent.serverStatus.ready ? (
                <span className="text-emerald-600">Ready</span>
              ) : (
                <span className="text-stone-500">Not Ready</span>
              )}
            </KvRow>
          )}
          {agent.profile && <KvRow label="Purpose">{agent.profile}</KvRow>}
          {agent.workerStatus && <KvRow label="Version">{agent.workerStatus.version || '—'}</KvRow>}
          {agent.workerStatus && agentHostsJobs(agent) && (
            <KvRow label="Job Capacity">
              {agent.workerStatus.capacity
                ? `${agent.workerStatus.capacity.running ?? 0} running / ${agent.workerStatus.capacity.maxParallel ?? 4} max`
                : '—'}
            </KvRow>
          )}
          {agent.workerStatus && (
            <KvRow label="Storage Free">
              {agent.workerStatus.disk?.totalBytes !== undefined
                ? formatBytes(agent.workerStatus.disk.freeBytes ?? 0)
                : '—'}
            </KvRow>
          )}
          {agent.serverStatus && <KvRow label="Deployment">{agent.serverStatus.deploymentName || '—'}</KvRow>}
          {agent.serverStatus && <KvRow label="Service">{agent.serverStatus.serviceName || '—'}</KvRow>}
          {agent.serverStatus && (
            <div className="col-span-2 sm:col-span-1">
              <dt className="text-xs text-stone-400">URL</dt>
              <dd className="mt-1 flex items-center gap-1.5">
                <span className="text-sm text-stone-700 font-mono break-all">{agent.serverStatus.url}</span>
                <CopyButton text={agent.serverStatus.url || ''} />
              </dd>
            </div>
          )}
          {agent.workspaceDir && <KvRow label="Workspace Directory">{agent.workspaceDir}</KvRow>}
          {agent.worker && Object.keys(agent.worker).length > 0 && (
            <KvRow label="Job Settings" span>
              <div className="text-xs text-stone-700 font-mono bg-stone-50 px-3 py-2 rounded-lg border border-stone-100 whitespace-pre-wrap">
                {JSON.stringify(agent.worker, null, 2)}
              </div>
            </KvRow>
          )}
          <HindsightMemoryRows memory={agent.hindsightMemory} />
          {agent.compaction && Object.keys(agent.compaction).length > 0 && (
            <KvRow label="Compaction" span>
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
            </KvRow>
          )}
        </dl>
      </div>
      {((agentHostsJobs(agent) && (agent.maxConcurrentJobs || agent.quota)) || agent.quotaStatus || agent.standby) && (
        <div>
          <h3 className="text-xs font-display font-semibold text-stone-500 mb-4">
            {agentHostsJobs(agent) ? 'Job Limits' : 'Limits'}
          </h3>
          <dl className="grid grid-cols-2 gap-x-6 gap-y-4">
            {agentHostsJobs(agent) && agent.maxConcurrentJobs && (
              <KvRow label="Maximum Concurrent Jobs">{agent.maxConcurrentJobs}</KvRow>
            )}
            {agentHostsJobs(agent) && agent.quota && (
              <KvRow label="Quota">
                Max <span className="font-mono font-medium text-stone-800">{agent.quota.maxJobStarts}</span> starts per{' '}
                <span className="font-mono font-medium text-stone-800">{agent.quota.windowSeconds}</span>s
              </KvRow>
            )}
            {agent.quotaStatus && agent.quotaStatus.enforcement && (
              <KvRow label="Provider Quota">
                <span className="flex items-center gap-2">
                  <EnforcementBadge mode={agent.quotaStatus.enforcement} />
                  {agent.quotaStatus.canUsePercent !== undefined && (
                    <span className="font-mono text-stone-600">{agent.quotaStatus.canUsePercent}% can use</span>
                  )}
                </span>
              </KvRow>
            )}
            {agent.standby && (
              <KvRow label="Standby">
                Idle Timeout <span className="font-mono font-medium text-stone-800">{agent.standby.idleTimeout}</span> idle
              </KvRow>
            )}
          </dl>
        </div>
      )}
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
          {agent.conditions?.some((c) => c.type === 'GitSyncPending' && c.status === 'True') && (
            <div className="mt-2 bg-amber-50 rounded-lg p-3 border border-amber-200">
              <div className="flex items-center gap-2">
                <span className="w-2 h-2 rounded-full bg-amber-500 animate-pulse" />
                <p className="text-sm text-amber-700 font-medium">Rollout pending</p>
              </div>
              <p className="text-xs text-amber-600 mt-1">
                {agent.conditions.find((c) => c.type === 'GitSyncPending')?.message}
              </p>
            </div>
          )}
        </div>
      )}
      {agent.serverStatus && <ServerConnectCommands ns={agent.namespace} agentName={agent.name} />}
      <ConditionsSection conditions={agent.conditions} />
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
                    {cred.env && (
                      <span>
                        ENV: <span className="font-mono">{cred.env}</span>
                      </span>
                    )}
                    {cred.mountPath && (
                      <span>
                        Mount: <span className="font-mono">{cred.mountPath}</span>
                      </span>
                    )}
                  </div>
                )}
              </div>
            ))}
          </div>
        </div>
      )}
      {hasPlugins && (
        <div>
          <h3 className="text-xs font-display font-semibold text-stone-500 mb-3">
            Plugins ({agent.plugins!.length})
          </h3>
          <div className="space-y-2">
            {agent.plugins!.map((plugin, idx) => (
              <div key={idx} className="bg-stone-50 rounded-lg p-3 border border-stone-100">
                <div className="flex items-center justify-between gap-3">
                  <span className="font-medium text-sm text-stone-800 font-mono">{plugin.name}</span>
                  {plugin.target && (
                    <span
                      className={`text-[11px] px-2 py-0.5 rounded-md border font-medium ${
                        plugin.target === 'tui'
                          ? 'bg-amber-50 text-amber-600 border-amber-200'
                          : 'bg-teal-50 text-teal-600 border-teal-200'
                      }`}
                    >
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
      {hasConfig && (
        <div>
          <h3 className="text-xs font-display font-semibold text-stone-500 mb-3">OpenCode Config</h3>
          <pre className="text-xs text-stone-600 font-mono bg-stone-50 rounded-lg p-4 border border-stone-100 overflow-x-auto">
            {JSON.stringify(agent.config, null, 2)}
          </pre>
        </div>
      )}
      {hasSessionHosting && (
        <div>
          <h3 className="text-sm font-medium text-stone-800">Session Hosting</h3>
          <div className="mt-2 grid grid-cols-1 md:grid-cols-2 gap-4 text-xs text-stone-600">
            <div className="rounded-lg bg-stone-50 border border-stone-200 p-3 space-y-1">
              <div className="font-medium text-stone-800">Settings</div>
              <div>
                A2A: {agent.orchestrator?.a2a?.enabled !== false ? 'enabled' : 'disabled'} (port{' '}
                {agent.orchestrator?.a2a?.port ?? 8002})
              </div>
              <div>Synchronization Interval: {agent.orchestrator?.repoSync?.periodSeconds ?? 60}s</div>
            </div>
            <div className="rounded-lg bg-stone-50 border border-stone-200 p-3 space-y-1">
              <div className="font-medium text-stone-800">Components</div>
              <div>
                Deployment Ready:{' '}
                {agent.orchestratorStatus?.deploymentReady === undefined
                  ? 'unknown'
                  : agent.orchestratorStatus?.deploymentReady
                    ? 'Yes'
                    : 'No'}
              </div>
              <div>
                Synchronization Sidecar Ready:{' '}
                {agent.orchestratorStatus?.repoSyncReady === undefined
                  ? 'unknown'
                  : agent.orchestratorStatus?.repoSyncReady
                    ? 'Yes'
                    : 'No'}
              </div>
              <div>
                Services:{' '}
                {agent.orchestratorStatus?.services === undefined
                  ? 'unknown'
                  : agent.orchestratorStatus?.services?.join(', ') || 'None'}
              </div>
            </div>
          </div>
        </div>
      )}
    </>
  );
}

const agentTabs: DetailTab<Agent>[] = [
  { id: 'overview', label: 'Overview', icon: iconGrid(), render: (ctx) => <AgentOverview agent={ctx.item} /> },
  { id: 'projects', label: 'Projects', icon: iconFolder(), render: (ctx) => <AgentProjectsPanel agent={ctx.item} /> },
  {
    id: 'sessions',
    label: 'Sessions',
    icon: iconMonitor(),
    hidden: (ctx) => !agentHostsSessions(ctx.item),
    render: (ctx) => (
      <SessionDrawer
        namespace={ctx.item.namespace}
        agentName={ctx.item.name}
        initialOpenSession={ctx.extras.initialSession}
        createSignal={ctx.extras.createSignal}
      />
    ),
  },
  { id: 'jobs', label: 'Jobs', icon: iconFile(), hidden: (ctx) => !agentHostsJobs(ctx.item), render: (ctx) => <AgentWorkerTabs agent={ctx.item} tab="jobs" /> },
  {
    id: 'terminal',
    label: 'Terminal',
    icon: iconTerminal(),
    hidden: (ctx) => !ctx.item.serverStatus?.ready,
    render: (ctx) => (
      <div className="p-4">
        <TerminalPanel namespace={ctx.item.namespace} agentName={ctx.item.name} defaultMode="expanded" />
      </div>
    ),
  },
  {
    id: 'logs',
    label: 'Logs',
    icon: iconList(),
    render: (ctx) => (
      <div className="p-4">
        <AgentPodLogsViewer namespace={ctx.namespace!} agentName={ctx.name} />
      </div>
    ),
  },
  { id: 'models', label: 'Models', icon: iconGrid(), render: (ctx) => <AgentWorkerTabs agent={ctx.item} tab="models" /> },
  { id: 'quota', label: 'Quota', icon: iconClock(), render: (ctx) => <AgentWorkerTabs agent={ctx.item} tab="quota" /> },
  { id: 'auth', label: 'Auth', icon: iconLock(), render: (ctx) => <AgentWorkerTabs agent={ctx.item} tab="auth" /> },
  { id: 'maintenance', label: 'Maintenance', icon: iconWrench(), render: (ctx) => <AgentWorkerTabs agent={ctx.item} tab="maintenance" /> },
];

const agentsDetail: ResourceDetailSpec<Agent> = {
  queryKey: (ns, name) => ['agent', ns, name],
  load: (ns, name) => api.getAgent(ns!, name),
  useExtras: () => {
    const [createSignal, setCreateSignal] = useState(0);
    const [updateOpen, setUpdateOpen] = useState(false);
    const { search } = useLocation();
    const initialSession = new URLSearchParams(search).get('session');
    return { initialSession, createSignal, setCreateSignal, updateOpen, setUpdateOpen };
  },
  initialTab: (search) => (search.has('session') || search.get('create') === '1' ? 'sessions' : undefined),
  enabled: (ns, name) => !!ns && !!name,
  refetchInterval: (q) => {
    const a = q.state.data;
    return a && !a.serverStatus?.suspended && !a.serverStatus?.ready ? 3000 : 10000;
  },
  getName: (a) => a.name,
  status: (ctx) => (
    <AgentStatusBadge
      suspended={ctx.item.serverStatus?.suspended}
      ready={ctx.item.serverStatus?.ready}
      deleting={ctx.item.serverStatus?.deleting}
    />
  ),
  badges: (ctx) => [
    <span key="engine" className={ENGINE_CHIP}>
      <EngineLabel engine={ctx.item.engine || 'opencode'} />
    </span>,
  ],
  namespaceChip: (ctx) => ctx.namespace,
  breadcrumbs: (label) => [{ label: 'Agents', to: '/agents' }, { label }],
  backTo: '/agents',
  backLabel: 'Agents',
  notFoundResource: 'Agent',
  notFoundDetail: (name, ns) => `The agent "${name}" in namespace "${ns}" does not exist.`,
  deleteOne: (ns, name) => api.deleteAgent(ns!, name),
  deleteTitle: 'Delete Agent',
  deleteMessage: (ctx) =>
    `Are you sure you want to delete agent "${ctx.name}"? This will remove the deployment, service, and all associated resources. This action cannot be undone.`,
  deleteToastMessage: (a) => `Agent "${a.name}" deleted`,
  deleteErrorPrefix: 'Failed to delete agent: ',
  deleteNavigate: '/agents',
  deleteInvalidate: ['agents'],
  actionButtons: (ctx) => {
    const a = ctx.item;
    const btns: ReactNode[] = [];
    if (!a.serverStatus?.deleting) {
      btns.push(
        <CreateButton
          key="create"
          items={[
            ...(agentHostsJobs(a)
              ? [{ label: 'Job', to: `/jobs/create?agent=${a.namespace}/${a.name}` }]
              : []),
            ...(agentHostsSessions(a)
              ? [
                  {
                    label: 'Session',
                    onClick: () => {
                      ctx.setActiveTab('sessions');
                      ctx.extras.setCreateSignal((n: number) => n + 1);
                    },
                  },
                ]
              : []),
          ]}
        />,
      );
    }
    if (a.serverStatus && !a.serverStatus.deleting) {
      btns.push(
        <SuspendResumeButton
          key="sr"
          namespace={a.namespace}
          name={a.name}
          suspended={!!a.serverStatus.suspended}
          onSuccess={() => ctx.refetch()}
        />,
      );
    }
    return btns;
  },
  raw: {
    queryKey: (ns, name) => ['agent', ns, name],
    loadYaml: (ns, name) => api.getAgentYaml(ns!, name),
    resource: 'Agent',
    subtitle: (ns, name) => `${ns}/${name}`,
  },
  editPath: (ctx) => `/agents/${ctx.namespace}/${ctx.name}/edit`,
  blocking: (ctx) => {
    const a = ctx.item;
    const blockingConditions = (a.conditions ?? []).filter(
      (c) =>
        (c.status === 'False' && ['TeamValid', 'ConfigValid', 'SandboxReady'].includes(c.type)) ||
        (c.status === 'True' && c.type === 'EngineSetupRequired'),
    );
    const updatePending = (a.conditions ?? []).find((c) => c.type === 'UpdatePending' && c.status === 'True');
    return (
      <>
        {blockingConditions.length > 0 && (
          <div role="alert" data-testid="agent-blocking-conditions" className="mt-2 space-y-1">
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
        )}
        {updatePending && (
          <div
            role="status"
            data-testid="agent-update-pending"
            className="mt-2 inline-flex flex-wrap items-center gap-2 px-2.5 py-1 rounded-md bg-amber-50 dark:bg-amber-950/40 border border-amber-200 dark:border-amber-800 text-xs text-amber-700 dark:text-amber-300"
          >
            <span>{updatePending.message}</span>
            <button
              type="button"
              onClick={() => ctx.extras.setUpdateOpen(true)}
              className="px-2 py-0.5 rounded font-medium border border-amber-300 dark:border-amber-700 hover:bg-amber-100 transition-colors"
            >
              Update Now
            </button>
          </div>
        )}
      </>
    );
  },
  tabs: agentTabs,
  renderOverview: (ctx) => <AgentOverview agent={ctx.item} />,
  dialogs: (ctx) => [
    <ConfirmDialog
      key="update"
      open={ctx.extras.updateOpen}
      title="Update Now"
      message="The agent is restarted immediately. Running jobs are interrupted and resumed afterwards."
      confirmLabel="Update Now"
      variant="warning"
      onConfirm={async () => {
        ctx.extras.setUpdateOpen(false);
        try {
          await api.updateAgentNow(ctx.namespace!, ctx.name);
          ctx.addToast('Agent update started', 'success');
          ctx.refetch();
        } catch (err) {
          ctx.addToast(`Could not start the update: ${(err as Error).message}`, 'error');
        }
      }}
      onCancel={() => ctx.extras.setUpdateOpen(false)}
    />,
  ],
};

export const agentsKind: ResourceDetailKindSpec<Agent> = {
  id: 'agents',
  label: 'Agent',
  noun: 'agent',
  title: 'Agents',
  subtitle: 'Agents with their jobs and sessions.',
  filterPlaceholder: 'Filter agents by name',
  defaultSort: ['name', 'asc'],
  queryKey: 'agents',
  useList: ({ namespace, isAllNamespaces, filters }) => {
    const [templateFilter] = useListParam('template');
    const [statusFilter] = useListParam('status');
    const templateOptions = useFilterOptions('templates-for-filter', namespace, () =>
      (isAllNamespaces
        ? api.listAllAgentTemplates({ limit: 100, sortOrder: 'asc' })
        : api.listAgentTemplates(namespace, { limit: 100, sortOrder: 'asc' })
      ).then((r) => r.templates.map((t) => t.name)),
    );
    const { data, isLoading, error, refetch } = useListAll<Agent>(
      ['agents', namespace, templateFilter.join(','), filters.name, filters.labelSelector],
      (offset) => {
        const params = {
          name: filters.name || undefined,
          labelSelector:
            addLabel(filters.labelSelector || '', LABEL_AGENT_TEMPLATE, templateFilter) ||
            undefined,
          limit: LIST_PAGE_SIZE,
          offset,
          sortOrder: 'desc' as const,
        };
        return (isAllNamespaces ? api.listAllAgents(params) : api.listAgents(namespace, params)).then(
          (res) => ({ items: res.agents, total: res.total }),
        );
      },
      {
        refetchInterval: (q) =>
          q.state.data?.some((a) => !a.serverStatus?.suspended && !a.serverStatus?.ready)
            ? 5000
            : 15000,
      },
    );
    const rows = useMemo(
      () =>
        statusFilter.length === 0
          ? data || []
          : (data || []).filter((a) => statusFilter.includes(getAgentStatus(a))),
      [data, statusFilter],
    );
    return {
      rows,
      isLoading,
      error,
      onRetry: () => void refetch(),
      selects: [
        { param: 'status', label: 'State', options: STATUS_OPTIONS },
        { param: 'template', label: 'Template', options: templateOptions },
      ],
    };
  },
  columns: (_rows, isAllNamespaces) => [
    nameLink((a) => `/agents/${a.namespace}/${a.name}`, (a) => a.name, (a) => a.name),
    ...nsCol<Agent>(isAllNamespaces, (a) => a.namespace),
    {
      key: 'engine',
      label: 'Engine',
      mobileLabel: 'Engine',
      sortValue: (a) => engineDisplayName(a.engine || 'opencode'),
      render: (a) => (
        <span className="text-xs font-mono text-stone-700">
          <EngineLabel engine={a.engine || 'opencode'} />
        </span>
      ),
    },
    {
      key: 'hosts',
      label: 'Hosts',
      hideBelow: 'md',
      mobileLabel: 'Hosts',
      sortValue: (a) => formatHosts(a.hosts),
      render: (a) => <span className="text-xs text-stone-600">{formatHosts(a.hosts)}</span>,
    },
    {
      key: 'jobs',
      label: 'Jobs',
      hideBelow: 'md',
      mobileLabel: 'Jobs',
      align: 'right',
      sortValue: (a) => (agentHostsJobs(a) ? (a.runningJobs ?? 0) : -1),
      render: (a) =>
        agentHostsJobs(a) ? (
          <span className="text-xs font-mono text-stone-600 whitespace-nowrap">
            {a.runningJobs ?? '—'} / {a.maxConcurrentJobs ?? '∞'}
          </span>
        ) : (
          none
        ),
    },
    {
      key: 'sessions',
      label: 'Sessions',
      hideBelow: 'md',
      mobileLabel: 'Sessions',
      align: 'right',
      sortValue: (a) => (agentHostsSessions(a) ? (a.sessionsCount ?? 0) : -1),
      render: (a) =>
        agentHostsSessions(a) ? (
          <span className="text-xs font-mono text-stone-600 whitespace-nowrap">
            {a.sessionsCount ?? '—'}
          </span>
        ) : (
          none
        ),
    },
    {
      key: 'state',
      label: 'State',
      mobileRole: 'state',
      sortValue: getAgentStatus,
      render: (a) => (
        <AgentStatusBadge
          suspended={a.serverStatus?.suspended}
          ready={a.serverStatus?.ready}
          deleting={a.serverStatus?.deleting}
        />
      ),
    },
    {
      key: 'team',
      label: 'Team',
      hideBelow: 'lg',
      mobileRole: 'hidden',
      sortValue: (a) => a.teamRef?.name || a.peerGroup || '',
      render: (a) => {
        const team = a.teamRef?.name || a.peerGroup;
        return team ? monoLink(`/teams/${a.namespace}/${team}`, team) : none;
      },
    },
    {
      key: 'projects',
      label: 'Projects',
      hideBelow: 'lg',
      mobileRole: 'hidden',
      sortValue: (a) => a.projects?.length ?? 0,
      render: (a) => {
        const names = (a.projects || []).map((p) => p.name);
        if (names.length === 0) return none;
        return (
          <span
            className="text-xs text-stone-600 truncate max-w-[160px] inline-block align-bottom"
            title={names.join(', ')}
          >
            {names.join(', ')}
          </span>
        );
      },
    },
    ageCol((a) => a.createdAt),
  ],
  getRowKey: (a) => `${a.namespace}/${a.name}`,
  getName: (a) => a.name,
  editPath: (a) => `/agents/${a.namespace}/${a.name}/edit`,
  toggleSuspend: {
    isSuspended: (a) => !!a.serverStatus?.suspended,
    suspend: (a) => api.suspendAgent(a.namespace, a.name),
    resume: (a) => api.resumeAgent(a.namespace, a.name),
  },
  deleteOne: (a) => api.deleteAgent(a.namespace, a.name),
  empty: {
    icon: <AgentIcon />,
    title: 'No Agents Found',
    description: 'Agents run jobs and host sessions.',
    link: { label: 'View Templates', to: '/templates' },
  },
  form: {
    renderCreate: ({ navigate, searchParams }) => (
      <AgentForm
        mode="create"
        initialTemplate={searchParams.get('template') ?? ''}
        initialNamespace={searchParams.get('namespace') || undefined}
        breadcrumbs={[{ label: 'Agents', to: '/agents' }, { label: 'New Agent' }]}
        onSuccess={(a) => navigate(`/agents/${a.namespace}/${a.name}`)}
        onCancel={() => navigate('/agents')}
      />
    ),
    renderEdit: (a, { navigate }) => (
      <AgentForm
        mode="edit"
        initial={a}
        breadcrumbs={[
          { label: 'Agents', to: '/agents' },
          { label: a.name, to: `/agents/${a.namespace}/${a.name}` },
          { label: 'Edit' },
        ]}
        onSuccess={(saved) => navigate(`/agents/${saved.namespace}/${saved.name}`)}
        onCancel={() => navigate(`/agents/${a.namespace}/${a.name}`)}
      />
    ),
    edit: {
      fetchOne: (ns, name) => api.getAgent(ns!, name),
      loadingView: (
        <div className="bg-white rounded-xl border border-stone-200 p-8 text-center text-sm text-stone-500">
          Loading agent...
        </div>
      ),
      retryOnError: true,
    },
  },
  detail: agentsDetail,
};
