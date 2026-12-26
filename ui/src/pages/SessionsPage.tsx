// Copyright Contributors to the kubeadp project

import { useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import api, { type AgentSession } from '../api/client';
import { PlayIcon, RestartIcon, StopIcon } from '../components/ActionIconButtons';
import ConfirmDialog from '../components/ConfirmDialog';
import CreateButton from '../components/CreateButton';
import { DisplayName } from '../components/DisplayName';
import EmptyState, { SessionIcon } from '../components/EmptyState';
import { EngineLabel } from '../components/EngineLabel';
import MultiSelect from '../components/MultiSelect';
import ResourceFilter from '../components/ResourceFilter';
import ResourceTable, { DeleteActionIcon, ResourceColumn, RowActionButton } from '../components/ResourceTable';
import { RemoteControlBadge, sessionRemoteControlVisible } from '../components/SessionPanel';
import StatusBadge from '../components/StatusBadge';
import TimeAgo from '../components/TimeAgo';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { useFilterState, useListParam, useSortState } from '../hooks/useFilterState';
import { LIST_PAGE_SIZE, useListAll } from '../hooks/useListAll';
import { formatSeconds } from '../utils/time';

type SessionAction = 'start' | 'stop' | 'restart' | 'delete';

const ACTIONS: Record<SessionAction, { run: (ns: string, name: string) => Promise<unknown>; done: string }> = {
  start: { run: (ns, name) => api.startAgentSession(ns, name), done: 'started' },
  stop: { run: (ns, name) => api.stopAgentSession(ns, name), done: 'stopped' },
  restart: { run: (ns, name) => api.restartAgentSession(ns, name), done: 'restarted' },
  delete: { run: (ns, name) => api.deleteAgentSession(ns, name), done: 'deleted' },
};

export default function SessionsPage() {
  const { namespace, isAllNamespaces } = useNamespace();
  const { addToast } = useToast();
  const queryClient = useQueryClient();
  const [filters, setFilters] = useFilterState();
  const [stateFilter, setStateFilter] = useListParam('state');
  const [agentFilter, setAgentFilter] = useListParam('agent');
  const [sort, toggleSort] = useSortState('created', 'desc');
  const [deleteTarget, setDeleteTarget] = useState<AgentSession | null>(null);

  const { data, isLoading, error, refetch } = useListAll<AgentSession>(
    ['agent-sessions', isAllNamespaces ? 'all' : namespace],
    (offset) =>
      (isAllNamespaces
        ? api.listAllAgentSessions({ limit: LIST_PAGE_SIZE, offset })
        : api.listAgentSessions(namespace, { limit: LIST_PAGE_SIZE, offset })
      ).then((res) => ({ items: res.sessions, total: res.total })),
    { refetchInterval: 5000 },
  );
  const sessions = data ?? [];
  const states = [...new Set(sessions.map((s) => s.phase || 'Pending'))].sort();
  const agentNames = [...new Set(sessions.map((s) => s.agentName))].sort();
  const search = filters.name.toLowerCase();
  const rows = sessions.filter(
    (s) =>
      (!search || s.name.toLowerCase().includes(search) || (s.displayName ?? '').toLowerCase().includes(search)) &&
      (stateFilter.length === 0 || stateFilter.includes(s.phase || 'Pending')) &&
      (agentFilter.length === 0 || agentFilter.includes(s.agentName)),
  );

  const action = useMutation({
    mutationFn: ({ kind, session }: { kind: SessionAction; session: AgentSession }) =>
      ACTIONS[kind].run(session.namespace, session.name),
    onSuccess: (_result, { kind, session }) => {
      addToast(`Session "${session.name}" ${ACTIONS[kind].done}`, 'success');
      queryClient.invalidateQueries({ queryKey: ['agent-sessions'] });
    },
    onError: (err: Error) => addToast(`Failed: ${err.message}`, 'error'),
    onSettled: () => setDeleteTarget(null),
  });

  const columns = useMemo<ResourceColumn<AgentSession>[]>(() => {
    const none = <span className="text-xs text-stone-400 font-mono">—</span>;
    const link = (to: string, text: string) => (
      <Link to={to} className="text-xs text-stone-500 hover:text-primary-600 font-mono transition-colors">
        {text}
      </Link>
    );
    const cols: ResourceColumn<AgentSession>[] = [
      {
        key: 'name',
        label: 'Name',
        mobileRole: 'name',
        sortValue: (s) => s.displayName || s.name,
        render: (s) => (
          <Link
            to={`/agents/${s.namespace}/${s.agentName}?session=${encodeURIComponent(s.name)}`}
            className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors truncate"
          >
            <DisplayName name={s.name} displayName={s.displayName} />
          </Link>
        ),
      },
      {
        key: 'namespace',
        label: 'Namespace',
        mobileLabel: 'NS',
        sortValue: (s) => s.namespace,
        render: (s) => <span className="text-stone-400 font-mono text-xs">{s.namespace}</span>,
      },
      {
        key: 'state',
        label: 'State',
        mobileRole: 'state',
        sortValue: (s) => s.phase || 'Pending',
        render: (s) => (
          <div className="flex items-center gap-1.5">
            <StatusBadge phase={s.phase || 'Pending'} />
            {sessionRemoteControlVisible(s.remoteControl) && s.remoteControl && (
              <span className="hidden xl:inline-flex">
                <RemoteControlBadge rc={s.remoteControl} />
              </span>
            )}
          </div>
        ),
      },
      {
        key: 'project',
        label: 'Project',
        mobileLabel: 'Project',
        hideBelow: 'md',
        sortValue: (s) => s.project || '',
        render: (s) => (s.project ? link(`/projects/${s.namespace}/${s.project}`, s.project) : none),
      },
      {
        key: 'engine',
        label: 'Engine',
        hideBelow: 'md',
        mobileRole: 'hidden',
        sortValue: (s) => s.engine || '',
        render: (s) =>
          s.engine ? (
            <div className="flex flex-col gap-0.5">
              <EngineLabel engine={s.engine} className="text-xs font-mono text-stone-600" />
              {s.spec?.model && (
                <span className="text-[11px] text-stone-500 font-mono max-w-[160px] truncate" title={s.spec.model}>
                  {s.spec.model}
                </span>
              )}
            </div>
          ) : (
            none
          ),
      },
      {
        key: 'agent',
        label: 'Agent',
        mobileLabel: 'Agent',
        sortValue: (s) => s.agentName,
        render: (s) => link(`/agents/${s.namespace}/${s.agentName}`, s.agentName),
      },
      {
        key: 'uptime',
        label: 'Uptime',
        hideBelow: 'md',
        mobileLabel: 'Uptime',
        sortValue: (s) => s.uptimeSecs ?? -1,
        render: (s) =>
          s.uptimeSecs != null ? (
            <span className="text-stone-500 font-mono text-xs">{formatSeconds(s.uptimeSecs)}</span>
          ) : (
            none
          ),
      },
      {
        key: 'created',
        label: 'Age',
        mobileLabel: 'Age',
        sortValue: (s) => (s.createdAt ? new Date(s.createdAt).getTime() : 0),
        render: (s) => (
          <span className="text-xs text-stone-500">
            <TimeAgo date={s.createdAt} />
          </span>
        ),
      },
    ];
    return isAllNamespaces ? cols : cols.filter((c) => c.key !== 'namespace');
  }, [isAllNamespaces]);

  const rowActions = (s: AgentSession) => {
    const button = (kind: SessionAction, title: string, icon: React.ReactNode) => (
      <RowActionButton
        title={`${title} ${s.name}`}
        onClick={() => action.mutate({ kind, session: s })}
        disabled={action.isPending}
      >
        {icon}
      </RowActionButton>
    );
    return (
      <>
        {s.phase === 'Running' ? button('stop', 'Stop', <StopIcon />) : button('start', 'Start', <PlayIcon />)}
        {button('restart', 'Restart', <RestartIcon />)}
        <RowActionButton variant="danger" title={`Delete ${s.name}`} onClick={() => setDeleteTarget(s)}>
          <DeleteActionIcon />
        </RowActionButton>
      </>
    );
  };

  const hasOptions = states.length > 1 || agentNames.length > 1 || stateFilter.length > 0 || agentFilter.length > 0;

  return (
    <div className="animate-fade-in">
      <div className="sm:flex sm:items-center sm:justify-between gap-4 mb-6">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">Sessions</h2>
          <p className="mt-1 text-sm text-stone-500">Interactive sessions and the agents that host them.</p>
        </div>
        <CreateButton items={[{ label: 'Session', to: '/sessions/create' }]} className="mt-4 sm:mt-0" />
      </div>

      <div className="mb-4">
        <ResourceFilter
          filters={filters}
          onFilterChange={setFilters}
          placeholder="Filter sessions by name..."
          hideLabels
        >
          {hasOptions && (
            <>
              <MultiSelect
                options={states.map((v) => ({ value: v, label: v }))}
                selected={stateFilter}
                onChange={setStateFilter}
                label="State"
              />
              <MultiSelect
                options={agentNames.map((v) => ({ value: v, label: v }))}
                selected={agentFilter}
                onChange={setAgentFilter}
                label="Agent"
              />
            </>
          )}
        </ResourceFilter>
      </div>

      <ResourceTable
        rows={rows}
        columns={columns}
        getRowKey={(s) => `${s.namespace}/${s.name}`}
        isLoading={isLoading}
        error={error as Error | null}
        errorTitle="Error loading sessions"
        onRetry={() => refetch()}
        sortKey={sort.key}
        sortOrder={sort.order}
        onSort={toggleSort}
        ariaLabel="Sessions"
        rowActions={rowActions}
        emptyState={
          sessions.length > 0 ? (
            <EmptyState icon={<SessionIcon />} title="No Sessions Found" description="No session matches the filter." />
          ) : (
            <EmptyState
              icon={<SessionIcon />}
              title="No Sessions Found"
              description="Interactive terminals of an agent."
              action={{ label: 'New Session', to: '/sessions/create' }}
              secondaryAction={{ label: 'View Agents', to: '/agents' }}
            />
          )
        }
      />

      <ConfirmDialog
        open={deleteTarget !== null}
        title="Delete Session"
        message={
          deleteTarget && (
            <>
              Delete session <DisplayName name={deleteTarget.name} displayName={deleteTarget.displayName} />? This cannot
              be undone.
            </>
          )
        }
        confirmLabel="Delete"
        variant="danger"
        busy={action.isPending}
        onConfirm={() => deleteTarget && action.mutate({ kind: 'delete', session: deleteTarget })}
        onCancel={() => setDeleteTarget(null)}
      />
    </div>
  );
}
