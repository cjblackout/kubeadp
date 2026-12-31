// Copyright Contributors to the kubeadp project

import { useMemo } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import api, { type AgentSession } from '../api/client';
import { PlayIcon, RestartIcon, StopIcon } from '../components/ActionIconButtons';
import { DisplayName } from '../components/DisplayName';
import EmptyState, { SessionIcon } from '../components/EmptyState';
import { EngineLabel } from '../components/EngineLabel';
import { DeleteActionIcon, EditActionIcon, type ResourceColumn, RowActionButton, RowActionLink } from '../components/ResourceTable';
import ResourceListPage, { namespaceColumn } from '../components/ResourceListPage';
import StatusBadge from '../components/StatusBadge';
import TimeAgo from '../components/TimeAgo';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { useFilterState, useListParam, useSortState } from '../hooks/useFilterState';
import { LIST_PAGE_SIZE, useListAll } from '../hooks/useListAll';

type SessionAction = 'start' | 'stop' | 'restart';

const ACTIONS: Record<SessionAction, { run: (ns: string, name: string) => Promise<unknown>; done: string }> = {
  start: { run: (ns, name) => api.startAgentSession(ns, name), done: 'started' },
  stop: { run: (ns, name) => api.stopAgentSession(ns, name), done: 'stopped' },
  restart: { run: (ns, name) => api.restartAgentSession(ns, name), done: 'restarted' },
};

export default function SessionsPage() {
  const { namespace, isAllNamespaces } = useNamespace();
  const { addToast } = useToast();
  const queryClient = useQueryClient();
  const [filters] = useFilterState();
  const [stateFilter] = useListParam('state');
  const [agentFilter] = useListParam('agent');
  const [sort, toggleSort] = useSortState('created', 'desc');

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
    ];
    if (isAllNamespaces) cols.push(namespaceColumn((s) => s.namespace));
    cols.push(
      {
        key: 'state',
        label: 'State',
        mobileRole: 'state',
        sortValue: (s) => s.phase || 'Pending',
        render: (s) => <StatusBadge phase={s.phase || 'Pending'} />,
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
        key: 'created',
        label: 'Age',
        mobileLabel: 'Age',
        sortValue: (s) => (s.createdAt ? new Date(s.createdAt).getTime() : 0),
        render: (s) => <span className="text-xs text-stone-500"><TimeAgo date={s.createdAt} /></span>,
      },
    );
    return cols;
  }, [isAllNamespaces]);

  return (
    <ResourceListPage
      title="Sessions"
      description="Interactive terminals on agents."
      createItems={[{ label: 'Session', to: '/sessions/create' }]}
      filterProps={{
        placeholder: 'Filter sessions by name',
        hideLabels: true,
        selects: [
          { param: 'state', label: 'State', options: states.map((v) => ({ value: v, label: v })) },
          { param: 'agent', label: 'Agent', options: agentNames.map((v) => ({ value: v, label: v })) },
        ],
      }}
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
      rowActions={(s, openDelete) => {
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
            <RowActionLink to={`/sessions/${s.namespace}/${s.name}/edit`} title={`Edit ${s.name}`}>
              <EditActionIcon />
            </RowActionLink>
            <RowActionButton variant="danger" title={`Delete ${s.name}`} onClick={() => openDelete(s)}>
              <DeleteActionIcon />
            </RowActionButton>
          </>
        );
      }}
      emptyState={
        sessions.length > 0 ? (
          <EmptyState icon={<SessionIcon />} title="No Sessions Found" description="No session matches the filter." />
        ) : (
          <EmptyState
            icon={<SessionIcon />}
            title="No Sessions Found"
            description="Interactive terminals on agents."
            link={{ label: 'View Agents', to: '/agents' }}
          />
        )
      }
      deleteConfig={{
        title: 'Delete Session',
        label: (s) => s.name,
        message: (s) => (
          <>
            Delete session <DisplayName name={s.name} displayName={s.displayName} />? The folder of the session is deleted; commits that were not pushed are lost.
          </>
        ),
        onDelete: (s) => api.deleteAgentSession(s.namespace, s.name),
        invalidateKeys: [['agent-sessions']],
      }}
    />
  );
}
