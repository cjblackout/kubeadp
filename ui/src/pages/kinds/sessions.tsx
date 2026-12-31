// Copyright Contributors to the kubeadp project

import { Link } from 'react-router-dom';
import api, { type AgentSession } from '../../api/client';
import { PlayIcon, RestartIcon, StopIcon } from '../../components/ActionIconButtons';
import { DisplayName } from '../../components/DisplayName';
import { SessionIcon } from '../../components/EmptyState';
import { DeleteActionIcon } from '../../components/ResourceTable';
import SessionForm from '../../components/SessionForm';
import { ageCol, engineCol, linkCol, nsCol } from './columns';
import type { ResourceKindSpec } from './types';

const STATE_DOTS: Record<string, string> = { Running: 'bg-emerald-500', Stopped: 'bg-amber-400', Failed: 'bg-red-500' };
const sessionUrl = (s: { namespace: string; agentName: string; name: string }) => `/agents/${s.namespace}/${s.agentName}?session=${encodeURIComponent(s.name)}`;

export const sessionsKind: ResourceKindSpec<AgentSession> = {
  id: 'sessions', label: 'Session', noun: 'session', title: 'Sessions', subtitle: 'Interactive terminals on agents.',
  filterPlaceholder: 'Filter sessions by name', defaultSort: ['created', 'desc'], queryKey: 'agent-sessions',
  source: {
    mode: 'all',
    fetch: (ns, isAll, { limit, offset }) => (isAll ? api.listAllAgentSessions({ limit, offset }) : api.listAgentSessions(ns, { limit, offset })).then((r) => ({ items: r.sessions, total: r.total })),
    poll: () => 5000,
    search: (s) => [s.name, s.displayName ?? ''],
    filters: [
      { param: 'state', label: 'State', value: (s) => s.phase || 'Pending', options: (rows: AgentSession[]) => rows.map((s) => s.phase || 'Pending') },
      { param: 'agent', label: 'Agent', value: (s) => s.agentName, options: (rows: AgentSession[]) => rows.map((s) => s.agentName) },
    ],
  },
  columns: (_rows, isAllNamespaces) => [
    {
      key: 'name', label: 'Name', mobileRole: 'name', sortValue: (s) => s.displayName || s.name,
      render: (s) => (
        <span className="inline-flex min-w-0 max-w-full items-center gap-2">
          <span role="img" aria-label={s.phase || 'Pending'} title={s.phase || 'Pending'} className={`inline-block h-2 w-2 shrink-0 rounded-full ${STATE_DOTS[s.phase || 'Pending'] ?? 'bg-stone-400'}`} />
          <Link to={sessionUrl(s)} className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors truncate">
            <DisplayName name={s.name} displayName={s.displayName} />
          </Link>
          {s.lastHealthResult === 'not-logged-in' && <span className="inline-flex shrink-0 items-center rounded bg-amber-100 px-1.5 py-0.5 text-[11px] font-medium text-amber-800" title="Sign in on the Auth tab of the Agent">Signed out</span>}
        </span>
      ),
    },
    ...nsCol<AgentSession>(isAllNamespaces, (s) => s.namespace, true),
    linkCol('project', 'Project', (s) => s.project, (s, p) => `/projects/${s.namespace}/${p}`, { hideBelow: 'md' }),
    engineCol((s) => s.engine, 'engine', (s) => s.engine || ''),
    linkCol('agent', 'Agent', (s) => s.agentName, (s, a) => `/agents/${s.namespace}/${a}`),
    ageCol((s) => s.createdAt, 'created'),
  ],
  getRowKey: (s) => `${s.namespace}/${s.name}`,
  getName: (s) => s.displayName || s.name,
  editPath: (s) => `/sessions/${s.namespace}/${s.name}/edit`,
  actions: [
    { id: 'start', label: 'Start', done: 'started', icon: <PlayIcon />, when: (s) => s.phase !== 'Running', run: (s) => api.startAgentSession(s.namespace, s.name), batch: true },
    { id: 'stop', label: 'Stop', done: 'stopped', icon: <StopIcon />, when: (s) => s.phase === 'Running', run: (s) => api.stopAgentSession(s.namespace, s.name), confirm: { effect: 'The running turn is interrupted.', variant: 'warning' }, batch: { warning: 'Running turns are interrupted.' } },
    {
      id: 'restart', label: 'Restart', done: 'restarted', icon: <RestartIcon />,
      run: (s) => api.restartAgentSession(s.namespace, s.name),
      confirm: { effect: 'The running turn is interrupted.', variant: 'warning' },
      batch: { warning: 'Running turns are interrupted.' },
      toast: (res, s) => ((res as AgentSession | undefined)?.phase === 'Restarting' ? { text: `Session "${s.name}" restart started`, tone: 'info' } : null),
    },
    {
      id: 'delete', label: 'Delete', done: 'deleted', icon: <DeleteActionIcon />, variant: 'danger',
      run: (s) => api.deleteAgentSession(s.namespace, s.name),
      confirm: { effect: 'The folder of the session is deleted; commits that were not pushed are lost.', variant: 'danger' },
      batch: { warning: 'The folders of the sessions are deleted; commits that were not pushed are lost.' },
    },
  ],
  empty: { icon: <SessionIcon />, title: 'No Sessions Found', description: 'Interactive terminals on agents.', filteredDescription: 'No session matches the filter.', link: { label: 'View Agents', to: '/agents' } },
  form: {
    renderCreate: ({ navigate }) => <SessionForm mode="create" breadcrumbs={[{ label: 'Sessions', to: '/sessions' }, { label: 'New Session' }]} onSuccess={(s) => navigate(sessionUrl(s))} onCancel={() => navigate('/sessions')} />,
    renderEdit: (s, { navigate }) => <SessionForm mode="edit" initial={s} namespace={s.namespace} breadcrumbs={[{ label: 'Sessions', to: '/sessions' }, { label: s.displayName || s.name }, { label: 'Edit' }]} onSuccess={() => navigate(sessionUrl(s))} onCancel={() => navigate(sessionUrl(s))} />,
    edit: { fetchOne: (ns, name) => api.getAgentSession(ns!, name) },
  },
};
