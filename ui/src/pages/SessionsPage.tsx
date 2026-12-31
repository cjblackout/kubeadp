// Copyright Contributors to the kubeadp project

import { useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import api, { type AgentSession } from '../api/client';
import { PlayIcon, RestartIcon, StopIcon } from '../components/ActionIconButtons';
import { useBatchSelection } from '../components/BatchSelection';
import ConfirmDialog from '../components/ConfirmDialog';
import CreateButton from '../components/CreateButton';
import { DisplayName } from '../components/DisplayName';
import EmptyState, { SessionIcon } from '../components/EmptyState';
import { EngineLabel } from '../components/EngineLabel';
import ResourceFilter from '../components/ResourceFilter';
import ResourceTable, { DeleteActionIcon, EditActionIcon, ResourceColumn, RowActionButton, RowActionLink } from '../components/ResourceTable';
import TimeAgo from '../components/TimeAgo';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { useFilterState, useListParam, useSortState } from '../hooks/useFilterState';
import { LIST_PAGE_SIZE, useListAll } from '../hooks/useListAll';
import { usePendingRows } from '../hooks/usePendingRows';

type SessionAction = 'start' | 'stop' | 'restart' | 'delete';

const ACTIONS: Record<SessionAction, { run: (ns: string, name: string) => Promise<unknown>; done: string }> = {
  start: { run: (ns, name) => api.startAgentSession(ns, name), done: 'started' },
  stop: { run: (ns, name) => api.stopAgentSession(ns, name), done: 'stopped' },
  restart: { run: (ns, name) => api.restartAgentSession(ns, name), done: 'restarted' },
  delete: { run: (ns, name) => api.deleteAgentSession(ns, name), done: 'deleted' },
};

/** What is asked before a session is interrupted or deleted. */
const QUESTIONS = {
  stop: { label: 'Stop', effect: 'The running turn is interrupted.' },
  restart: { label: 'Restart', effect: 'The running turn is interrupted.' },
  delete: { label: 'Delete', effect: 'The folder of the session is deleted; commits that were not pushed are lost.' },
};

const STATE_DOTS: Record<string, string> = {
  Running: 'bg-emerald-500',
  Stopped: 'bg-amber-400',
  Failed: 'bg-red-500',
};

/** The state of a session as a dot; the word is its tooltip and accessible name. */
function StateDot({ phase }: { phase: string }) {
  return (
    <span role="img" aria-label={phase} title={phase} className={`inline-block h-2 w-2 shrink-0 rounded-full ${STATE_DOTS[phase] ?? 'bg-stone-400'}`} />
  );
}

export default function SessionsPage() {
  const { namespace, isAllNamespaces } = useNamespace();
  const { addToast } = useToast();
  const queryClient = useQueryClient();
  const [filters] = useFilterState();
  const [stateFilter] = useListParam('state');
  const [agentFilter] = useListParam('agent');
  const [sort, toggleSort] = useSortState('created', 'desc');
  const [question, setQuestion] = useState<{ kind: 'stop' | 'restart' | 'delete'; session: AgentSession } | null>(null);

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

  const actionPending = usePendingRows(
    ['session-action'],
    ({ session }: { session: AgentSession }) => `${session.namespace}/${session.name}`,
  );
  const action = useMutation({
    mutationKey: ['session-action'],
    mutationFn: ({ kind, session }: { kind: SessionAction; session: AgentSession }) =>
      ACTIONS[kind].run(session.namespace, session.name),
    onSuccess: (result, { kind, session }) => {
      const restarting = kind === 'restart' && (result as AgentSession | undefined)?.phase === 'Restarting';
      addToast(
        restarting
          ? `Session "${session.name}" restart started`
          : `Session "${session.name}" ${ACTIONS[kind].done}`,
        restarting ? 'info' : 'success',
      );
      queryClient.invalidateQueries({ queryKey: ['agent-sessions'] });
    },
    onError: (err: Error) => addToast(`Failed: ${err.message}`, 'error'),
    // The question of another session stays open.
    onSettled: (_result, _error, { session }) => setQuestion((open) => (open?.session.name === session.name && open.session.namespace === session.namespace ? null : open)),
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
          <span className="inline-flex min-w-0 max-w-full items-center gap-2">
            <StateDot phase={s.phase || 'Pending'} />
            <Link
              to={`/agents/${s.namespace}/${s.agentName}?session=${encodeURIComponent(s.name)}`}
              className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors truncate"
            >
              <DisplayName name={s.name} displayName={s.displayName} />
            </Link>
            {s.lastHealthResult === 'not-logged-in' && (
              <span
                className="inline-flex shrink-0 items-center rounded bg-amber-100 px-1.5 py-0.5 text-[11px] font-medium text-amber-800"
                title="Sign in on the Auth tab of the Agent"
              >
                Signed out
              </span>
            )}
          </span>
        ),
      },
      {
        key: 'namespace',
        label: 'Namespace',
        mobileLabel: 'Namespace',
        sortValue: (s) => s.namespace,
        render: (s) => <span className="text-stone-400 font-mono text-xs">{s.namespace}</span>,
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
        render: (s) => (
          <span className="text-xs text-stone-500">
            <TimeAgo age date={s.createdAt} />
          </span>
        ),
      },
    ];
    return isAllNamespaces ? cols : cols.filter((c) => c.key !== 'namespace');
  }, [isAllNamespaces]);

  const selection = useBatchSelection({
    noun: 'session',
    rows,
    keyOf: (s) => `${s.namespace}/${s.name}`,
    nameOf: (s) => s.displayName || s.name,
    actions: [
      { label: 'Start', done: ACTIONS.start.done, run: (s) => ACTIONS.start.run(s.namespace, s.name) },
      { label: 'Stop', done: ACTIONS.stop.done, run: (s) => ACTIONS.stop.run(s.namespace, s.name), warning: 'Running turns are interrupted.' },
      { label: 'Restart', done: ACTIONS.restart.done, run: (s) => ACTIONS.restart.run(s.namespace, s.name), warning: 'Running turns are interrupted.' },
      {
        label: 'Delete',
        done: ACTIONS.delete.done,
        run: (s) => ACTIONS.delete.run(s.namespace, s.name),
        warning: 'The folders of the sessions are deleted; commits that were not pushed are lost.',
        danger: true,
      },
    ],
    view: JSON.stringify([isAllNamespaces, namespace, stateFilter, agentFilter, filters]),
    onDone: () => queryClient.invalidateQueries({ queryKey: ['agent-sessions'] }),
  });

  const rowActions = (s: AgentSession) => {
    const button = (kind: SessionAction, title: string, icon: React.ReactNode) => (
      <RowActionButton
        title={`${title} ${s.name}`}
        onClick={() => (kind === 'start' ? action.mutate({ kind, session: s }) : setQuestion({ kind, session: s }))}
        disabled={actionPending(`${s.namespace}/${s.name}`)}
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
        <RowActionButton variant="danger" title={`Delete ${s.name}`} onClick={() => setQuestion({ kind: 'delete', session: s })}>
          <DeleteActionIcon />
        </RowActionButton>
      </>
    );
  };

  return (
    <div className="animate-fade-in">
      <div className="sm:flex sm:items-center sm:justify-between gap-4 mb-6">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">Sessions</h2>
          <p className="mt-1 text-sm text-stone-500">Interactive terminals on agents.</p>
        </div>
        <div className="mt-4 flex items-center gap-2 sm:mt-0">
          <CreateButton items={[{ label: 'Session', to: '/sessions/create' }]} />
          {selection.toggle}
        </div>
      </div>

      <div className="mb-4">
        <ResourceFilter
          placeholder="Filter sessions by name"
          hideLabels
          selects={[
            { param: 'state', label: 'State', options: states.map((v) => ({ value: v, label: v })) },
            { param: 'agent', label: 'Agent', options: agentNames.map((v) => ({ value: v, label: v })) },
          ]}
        />
      </div>

      <ResourceTable
        paged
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
        {...selection.table}
        rowActions={rowActions}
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
      />

      {selection.dialog}

      <ConfirmDialog
        open={question !== null}
        title={question ? `${QUESTIONS[question.kind].label} Session` : ''}
        message={
          question && (
            <>
              {QUESTIONS[question.kind].label} session <DisplayName name={question.session.name} displayName={question.session.displayName} />? {QUESTIONS[question.kind].effect}
            </>
          )
        }
        confirmLabel={question ? QUESTIONS[question.kind].label : undefined}
        variant={question?.kind === 'delete' ? 'danger' : 'warning'}
        busy={action.isPending}
        onConfirm={() => question && action.mutate(question)}
        onCancel={() => setQuestion(null)}
      />
    </div>
  );
}
