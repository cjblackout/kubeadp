// Copyright Contributors to the kubeadp project

import type React from 'react';
import { useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import api, { type AgentSession } from '../../api/client';
import { PlayIcon, RestartIcon, StopIcon } from '../../components/ActionIconButtons';
import ConfirmDialog from '../../components/ConfirmDialog';
import { DisplayName } from '../../components/DisplayName';
import { SessionIcon } from '../../components/EmptyState';
import { EngineLabel } from '../../components/EngineLabel';
import {
  DeleteActionIcon,
  EditActionIcon,
  RowActionButton,
  RowActionLink,
} from '../../components/ResourceTable';
import SessionForm from '../../components/SessionForm';
import { useToast } from '../../contexts/ToastContext';
import { useListParam } from '../../hooks/useFilterState';
import { LIST_PAGE_SIZE, useListAll } from '../../hooks/useListAll';
import { usePendingRows } from '../../hooks/usePendingRows';
import { ageCol, monoLink, none, nsCol } from './columns';
import type { ResourceKindSpec } from './types';

type SessionAction = 'start' | 'stop' | 'restart' | 'delete';

const ACTIONS: Record<SessionAction, { run: (ns: string, name: string) => Promise<unknown>; done: string }> = {
  start: { run: (ns, name) => api.startAgentSession(ns, name), done: 'started' },
  stop: { run: (ns, name) => api.stopAgentSession(ns, name), done: 'stopped' },
  restart: { run: (ns, name) => api.restartAgentSession(ns, name), done: 'restarted' },
  delete: { run: (ns, name) => api.deleteAgentSession(ns, name), done: 'deleted' },
};

const QUESTIONS = {
  stop: { label: 'Stop', effect: 'The running turn is interrupted.' },
  restart: { label: 'Restart', effect: 'The running turn is interrupted.' },
  delete: {
    label: 'Delete',
    effect: 'The folder of the session is deleted; commits that were not pushed are lost.',
  },
};

const STATE_DOTS: Record<string, string> = {
  Running: 'bg-emerald-500',
  Stopped: 'bg-amber-400',
  Failed: 'bg-red-500',
};

const sessionUrl = (s: { namespace: string; agentName: string; name: string }) =>
  `/agents/${s.namespace}/${s.agentName}?session=${encodeURIComponent(s.name)}`;

export const sessionsKind: ResourceKindSpec<AgentSession> = {
  id: 'sessions',
  label: 'Session',
  noun: 'session',
  title: 'Sessions',
  subtitle: 'Interactive terminals on agents.',
  filterPlaceholder: 'Filter sessions by name',
  hideFilterLabels: true,
  defaultSort: ['created', 'desc'],
  queryKey: 'agent-sessions',
  editQueryKey: 'agentsession',
  useList: ({ namespace, isAllNamespaces, filters }) => {
    const [stateFilter] = useListParam('state');
    const [agentFilter] = useListParam('agent');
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
    const search = filters.name.toLowerCase();
    const rows = sessions.filter(
      (s) =>
        (!search ||
          s.name.toLowerCase().includes(search) ||
          (s.displayName ?? '').toLowerCase().includes(search)) &&
        (stateFilter.length === 0 || stateFilter.includes(s.phase || 'Pending')) &&
        (agentFilter.length === 0 || agentFilter.includes(s.agentName)),
    );
    return {
      rows,
      isLoading,
      error,
      filtered: sessions.length > 0,
      selectionView: [stateFilter, agentFilter],
      onRetry: () => void refetch(),
      selects: [
        {
          param: 'state',
          label: 'State',
          options: [...new Set(sessions.map((s) => s.phase || 'Pending'))]
            .sort()
            .map((v) => ({ value: v, label: v })),
        },
        {
          param: 'agent',
          label: 'Agent',
          options: [...new Set(sessions.map((s) => s.agentName))]
            .sort()
            .map((v) => ({ value: v, label: v })),
        },
      ],
    };
  },
  columns: (_rows, isAllNamespaces) => [
    {
      key: 'name',
      label: 'Name',
      mobileRole: 'name',
      sortValue: (s) => s.displayName || s.name,
      render: (s) => (
        <span className="inline-flex min-w-0 max-w-full items-center gap-2">
          <span
            role="img"
            aria-label={s.phase || 'Pending'}
            title={s.phase || 'Pending'}
            className={`inline-block h-2 w-2 shrink-0 rounded-full ${STATE_DOTS[s.phase || 'Pending'] ?? 'bg-stone-400'}`}
          />
          <Link
            to={sessionUrl(s)}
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
    ...nsCol<AgentSession>(isAllNamespaces, (s) => s.namespace, true),
    {
      key: 'project',
      label: 'Project',
      mobileLabel: 'Project',
      hideBelow: 'md',
      sortValue: (s) => s.project || '',
      render: (s) => (s.project ? monoLink(`/projects/${s.namespace}/${s.project}`, s.project) : none),
    },
    {
      key: 'engine',
      label: 'Engine',
      hideBelow: 'md',
      mobileRole: 'hidden',
      sortValue: (s) => s.engine || '',
      render: (s) =>
        s.engine ? <EngineLabel engine={s.engine} className="text-xs font-mono text-stone-600" /> : none,
    },
    {
      key: 'agent',
      label: 'Agent',
      mobileLabel: 'Agent',
      sortValue: (s) => s.agentName,
      render: (s) => monoLink(`/agents/${s.namespace}/${s.agentName}`, s.agentName),
    },
    ageCol((s) => s.createdAt, 'created'),
  ],
  getRowKey: (s) => `${s.namespace}/${s.name}`,
  getName: (s) => s.displayName || s.name,
  selection: {
    actions: [
      { label: 'Start', done: ACTIONS.start.done, run: (s) => ACTIONS.start.run(s.namespace, s.name) },
      {
        label: 'Stop',
        done: ACTIONS.stop.done,
        run: (s) => ACTIONS.stop.run(s.namespace, s.name),
        warning: 'Running turns are interrupted.',
      },
      {
        label: 'Restart',
        done: ACTIONS.restart.done,
        run: (s) => ACTIONS.restart.run(s.namespace, s.name),
        warning: 'Running turns are interrupted.',
      },
      {
        label: 'Delete',
        done: ACTIONS.delete.done,
        run: (s) => ACTIONS.delete.run(s.namespace, s.name),
        warning: 'The folders of the sessions are deleted; commits that were not pushed are lost.',
        danger: true,
      },
    ],
  },
  deleteOne: (s) => api.deleteAgentSession(s.namespace, s.name),
  useExtraRowActions: () => {
    const { addToast } = useToast();
    const queryClient = useQueryClient();
    const [question, setQuestion] = useState<{
      kind: 'stop' | 'restart' | 'delete';
      session: AgentSession;
    } | null>(null);
    const isPending = usePendingRows(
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
        void queryClient.invalidateQueries({ queryKey: ['agent-sessions'] });
      },
      onError: (err: Error) => addToast(`Failed: ${err.message}`, 'error'),
      // The question of another session stays open.
      onSettled: (_r, _e, { session }) =>
        setQuestion((open) =>
          open?.session.name === session.name && open.session.namespace === session.namespace
            ? null
            : open,
        ),
    });
    return {
      isPending,
      trigger: (kind, row) => {
        const session = row as AgentSession;
        if (kind === 'start') action.mutate({ kind: 'start', session });
        else setQuestion({ kind: kind as 'stop' | 'restart' | 'delete', session });
      },
      dialog: (
        <ConfirmDialog
          open={question !== null}
          title={question ? `${QUESTIONS[question.kind].label} Session` : ''}
          message={
            question && (
              <>
                {QUESTIONS[question.kind].label} session{' '}
                <DisplayName name={question.session.name} displayName={question.session.displayName} />?{' '}
                {QUESTIONS[question.kind].effect}
              </>
            )
          }
          confirmLabel={question ? QUESTIONS[question.kind].label : undefined}
          variant={question?.kind === 'delete' ? 'danger' : 'warning'}
          busy={action.isPending}
          onConfirm={() => question && action.mutate(question)}
          onCancel={() => setQuestion(null)}
        />
      ),
    };
  },
  renderRowActions: (s, extra) => {
    const button = (kind: SessionAction, label: string, icon: React.ReactNode) => (
      <RowActionButton
        title={`${label} ${s.name}`}
        onClick={() => extra.trigger(kind, s)}
        disabled={extra.isPending(`${s.namespace}/${s.name}`)}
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
        <RowActionButton variant="danger" title={`Delete ${s.name}`} onClick={() => extra.trigger('delete', s)}>
          <DeleteActionIcon />
        </RowActionButton>
      </>
    );
  },
  empty: {
    icon: <SessionIcon />,
    title: 'No Sessions Found',
    description: 'Interactive terminals on agents.',
    filteredDescription: 'No session matches the filter.',
    link: { label: 'View Agents', to: '/agents' },
  },
  form: {
    renderCreate: ({ navigate }) => (
      <SessionForm
        mode="create"
        breadcrumbs={[{ label: 'Sessions', to: '/sessions' }, { label: 'New Session' }]}
        onSuccess={(s) => navigate(sessionUrl(s))}
        onCancel={() => navigate('/sessions')}
      />
    ),
    renderEdit: (s, { navigate }) => (
      <SessionForm
        mode="edit"
        initial={s}
        namespace={s.namespace}
        breadcrumbs={[
          { label: 'Sessions', to: '/sessions' },
          { label: s.displayName || s.name },
          { label: 'Edit' },
        ]}
        onSuccess={() => navigate(sessionUrl(s))}
        onCancel={() => navigate(sessionUrl(s))}
      />
    ),
    edit: { fetchOne: (ns, name) => api.getAgentSession(ns!, name) },
  },
};
