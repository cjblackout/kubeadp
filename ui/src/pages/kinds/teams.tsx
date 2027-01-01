// Copyright Contributors to the kubeadp project

import React, { useMemo } from 'react';
import { Link } from 'react-router-dom';
import api, { type Job, type Team, formatHosts } from '../../api/client';
import { DisplayName } from '../../components/DisplayName';
import StatusBadge from '../../components/StatusBadge';
import TeamForm from '../../components/TeamForm';
import { teamHealth } from '../../utils/teamHealth';
import AgentStatusBadge from '../../components/AgentStatusBadge';
import { EngineLabel } from '../../components/EngineLabel';
import { jobStateLabel } from '../../utils/jobStatus';
import { useListAll, LIST_PAGE_SIZE } from '../../hooks/useListAll';
import MessagingCard from '../../components/messaging/MessagingCard';
import SessionDrawer from '../../components/SessionDrawer';
import AgentJobsTable from '../../components/AgentJobsTable';
import { resourceToYaml } from '../../lib/yaml';
import { ActionIconButton, RestartIcon } from '../../components/ActionIconButtons';
import { ResourceTable, type ResourceColumn } from '../../components/ResourceTable';
import { ageCol, countCol, nameLink, nsCol, useNamespacedList } from './columns';
import type { NsRow, ResourceKindSpec } from './types';

const UsersIcon = () => (
  <svg
    className="w-7 h-7 text-stone-400"
    viewBox="0 0 24 24"
    fill="none"
    stroke="currentColor"
    strokeWidth="1.5"
    strokeLinecap="round"
    strokeLinejoin="round"
  >
    <path d="M17 21v-2a4 4 0 0 0-4-4H5a4 4 0 0 0-4 4v2" />
    <circle cx="9" cy="7" r="4" />
    <path d="M23 21v-2a4 4 0 0 0-3-3.87M16 3.13a4 4 0 0 1 0 7.75" />
  </svg>
);

function teamPolicyLabel(team: Team): string {
  const a2a = team.spec?.a2a;
  if (!a2a) return 'Default';
  return a2a.enabled === false ? 'Disabled' : 'Enabled';
}

function teamPolicyLabel(team: Team): string {
  const a2a = team.spec?.a2a;
  if (!a2a) return 'Default';
  return a2a.enabled === false ? 'Disabled' : 'Enabled';
}

function memberColumns(ns: string): ResourceColumn<Team['members'][number]>[] {
  return [
    {
      key: 'name',
      label: 'Name',
      mobileRole: 'name',
      render: (m) => (
        <Link to={`/agents/${ns}/${m.name}`} className="font-medium text-primary-600 hover:text-primary-700 hover:underline">
          {m.name}
        </Link>
      ),
    },
    {
      key: 'hosts',
      label: 'Hosts',
      mobileLabel: 'Hosts',
      render: (m) => <span className="text-stone-600">{formatHosts(m.hosts)}</span>,
    },
    {
      key: 'engine',
      label: 'Engine',
      render: (m) => {
        const engine = m.engine || m.sessions?.[0]?.engine;
        return engine ? <EngineLabel engine={engine} /> : '—';
      },
    },
    {
      key: 'activeJobs',
      label: 'Active Jobs',
      mobileLabel: 'Jobs',
      align: 'right',
      render: (m) => <span className="text-stone-600">{m.activeJobs}</span>,
    },
    {
      key: 'status',
      label: 'Status',
      mobileRole: 'state',
      render: (m) => <AgentStatusBadge suspended={m.suspended} ready={m.ready} />,
    },
  ];
}

function TeamOverview({ row }: { row: NsRow<Team> }) {
  const team = row.item;
  const ns = row.namespace;
  const memberHosts = team.members.map((m) => m.hosts || []);
  const sessionHostNames = team.members.filter((m) => m.hosts?.includes('sessions')).map((m) => m.name);
  const jobHostNames = team.members.filter((m) => m.hosts?.includes('jobs')).map((m) => m.name);

  const jobs = useListAll<Job>(
    ['jobs', ns, 'team', team.group],
    (offset) => api.listJobs(ns, { limit: LIST_PAGE_SIZE, offset }).then((res) => ({ items: res.jobs, total: res.total })),
    { enabled: Boolean(ns) && jobHostNames.length > 0, refetchInterval: 5000 },
  );
  void memberHosts;

  const teamJobRows = useMemo(() => {
    if (!jobs.data) return [];
    const byJob = new Map<string, { agent: string; name: string }>();
    for (const m of team.members) {
      for (const s of m.sessions || []) {
        for (const jn of s.jobs || []) byJob.set(jn, { agent: m.name, name: s.name });
      }
    }
    return jobs.data
      .filter((j) => (j as { agentRef?: { name?: string } }).agentRef?.name && jobHostNames.includes((j as { agentRef?: { name?: string } }).agentRef!.name!))
      .sort(
        (a, b) =>
          (b.startTime || b.createdAt || '').localeCompare(a.startTime || a.createdAt || '') || a.name.localeCompare(b.name),
      )
      .map((j) => ({
        key: j.name,
        crName: j.name,
        displayName: j.displayName,
        agentName: (j as { agentRef?: { name?: string } }).agentRef?.name,
        startedBy: byJob.get(j.name),
        localJobId: j.jobId,
        status: jobStateLabel(j),
        engine: (j as { worker?: { engine?: string } }).worker?.engine,
        startedAt: j.startTime,
        completedAt: j.completionTime,
        duration: j.duration,
      }));
  }, [jobs.data, team.members, jobHostNames]);

  const health = teamHealth(team);
  const effectiveSpec = team.spec ?? {};

  return (
    <React.Fragment>
      <div className="grid grid-cols-2 sm:grid-cols-4 gap-4">
        {[
          {
            label: 'Health',
            value: health.status,
            className: health.textClass,
            extra:
              health.status !== 'Healthy'
                ? health.reason + (health.notReadyMembers.length ? ` (not ready: ${health.notReadyMembers.join(', ')})` : '')
                : undefined,
          },
          { label: 'Running Jobs', value: team.jobs.running },
          { label: 'Queued Jobs', value: team.jobs.queued },
        ].map((c) => (
          <div key={c.label} className="bg-stone-50 rounded-xl p-4 border border-stone-100">
            <p className="text-[11px] font-display font-medium text-stone-500">{c.label}</p>
            <p className={`font-display text-lg font-semibold mt-1 ${c.className ?? 'text-stone-900'}`}>{c.value}</p>
            {c.extra && <p className="text-xs text-stone-500 mt-1">{c.extra}</p>}
          </div>
        ))}
      </div>

      <div>
        <MessagingCard namespace={ns} team={team.group} />
      </div>

      {effectiveSpec && (effectiveSpec.description || effectiveSpec.a2a) && effectiveSpec.a2a && (
        <div className="bg-stone-50 rounded-xl p-5 border border-stone-100">
          <h3 className="font-display text-sm font-semibold text-stone-800 mb-3">Messaging</h3>
          <dl className="grid grid-cols-2 gap-4 text-sm">
            <div>
              <dt className="text-xs text-stone-500">Enabled</dt>
              <dd className="font-medium text-stone-800 mt-0.5">{effectiveSpec.a2a.enabled !== false ? 'Yes' : 'No'}</dd>
            </div>
          </dl>
        </div>
      )}

      <div className="bg-white border border-stone-100 rounded-xl overflow-hidden">
        <div className="flex items-center justify-between px-5 py-3 border-b border-stone-100">
          <h3 className="font-display text-sm font-semibold text-stone-800">
            Agents
            <span className="ml-2 text-xs font-normal text-stone-400">{team.members.length} {team.members.length === 1 ? 'member' : 'members'}</span>
          </h3>
        </div>
        {team.members.length === 0 ? (
          <p className="px-5 py-4 text-sm text-stone-500">No members in this team.</p>
        ) : (
          <ResourceTable<Team['members'][number]>
            rows={team.members}
            columns={memberColumns(ns)}
            getRowKey={(m) => m.name}
            emptyState={null}
            ariaLabel="Agents"
          />
        )}
      </div>

      {sessionHostNames.length > 0 && (
        <div className="bg-stone-50 rounded-xl p-5 border border-stone-100">
          <div className="flex items-center justify-between mb-3">
            <h3 className="font-display text-sm font-semibold text-stone-800">Sessions</h3>
            <Link to="/sessions" className="text-xs font-medium text-primary-600 hover:underline">
              View All
            </Link>
          </div>
          <SessionDrawer
            namespace={ns}
            agentNames={sessionHostNames}
            showAgentColumn
            showHeader={false}
            emptyMessage="No sessions in this team."
          />
        </div>
      )}

      {jobHostNames.length > 0 && (
        <div className="bg-stone-50 rounded-xl p-5 border border-stone-100">
          <div className="flex items-center justify-between mb-3">
            <h3 className="font-display text-sm font-semibold text-stone-800">
              Jobs
              <span className="ml-2 text-xs font-normal text-stone-400">{teamJobRows.length}</span>
            </h3>
            <div className="flex items-center gap-2">
              <ActionIconButton label="Refresh" onClick={() => jobs.refetch()}>
                <RestartIcon />
              </ActionIconButton>
              <Link to="/jobs" className="text-xs font-medium text-primary-600 hover:underline">
                View All
              </Link>
            </div>
          </div>
          {jobs.isLoading ? (
            <p className="text-sm text-stone-500">Loading jobs...</p>
          ) : jobs.error ? (
            <p className="text-sm text-red-600">Could not load jobs: {(jobs.error as Error).message}</p>
          ) : (
            <AgentJobsTable
              namespace={ns}
              rows={teamJobRows}
              showAgentColumn
              emptyMessage="No jobs in this team."
            />
          )}
        </div>
      )}
    </React.Fragment>
  );
}

export const teamsKind: ResourceKindSpec<NsRow<Team>> = {
  id: 'teams',
  label: 'Team',
  noun: 'team',
  title: 'Teams',
  subtitle: 'Groups of cooperating agents.',
  filterPlaceholder: 'Filter teams by name or namespace',
  defaultSort: ['name', 'asc'],
  queryKey: 'teams',
  editQueryKey: 'team',
  useList: ({ namespace, isAllNamespaces, filters }) =>
    useNamespacedList(
      'teams',
      namespace,
      isAllNamespaces,
      (ns) => api.listTeams(ns, { limit: 100 }),
      (res) => res.teams || [],
      (t, ns) => `${t.namespace || ns}/${t.group}`,
      (t, ns, q) =>
        t.group.toLowerCase().includes(q) ||
        (t.displayName || '').toLowerCase().includes(q) ||
        ns.toLowerCase().includes(q),
      filters.name,
    ),
  columns: (_rows, isAllNamespaces) => [
    nameLink(
      (r) => `/teams/${r.namespace}/${r.item.group}`,
      (r) => <DisplayName name={r.item.group} displayName={r.item.displayName} />,
      (r) => r.item.displayName || r.item.group,
    ),
    ...nsCol<NsRow<Team>>(isAllNamespaces, (r) => r.namespace),
    {
      key: 'state',
      label: 'State',
      mobileRole: 'state',
      sortValue: (r) => teamHealth(r.item).status,
      render: ({ item }) => {
        const health = teamHealth(item);
        return <StatusBadge phase={health.status} tone={health.tone} />;
      },
    },
    countCol('members', 'Members', (r) => r.item.members.length),
    {
      key: 'sessionHosts',
      label: 'Session Hosts',
      hideBelow: 'md',
      mobileLabel: 'Sessions',
      align: 'right',
      sortValue: (r) => r.item.members.filter((m) => m.hosts?.includes('sessions')).length,
      render: ({ item }) => (
        <span className="text-xs font-mono text-stone-600">
          {item.members.filter((m) => m.hosts?.includes('sessions')).length}
        </span>
      ),
    },
    {
      key: 'policy',
      label: 'Policy',
      hideBelow: 'lg',
      mobileRole: 'hidden',
      sortValue: (r) => teamPolicyLabel(r.item),
      render: ({ item }) => <span className="text-xs text-stone-600">{teamPolicyLabel(item)}</span>,
    },
    ageCol((r) => r.item.createdAt),
  ],
  getRowKey: (r) => `${r.namespace}/${r.item.group}`,
  getName: (r) => r.item.group,
  selection: {
    actions: [
      {
        label: 'Delete',
        done: 'deleted',
        run: (r) => api.deleteTeam(r.namespace, r.item.group),
        warning: 'This action cannot be undone.',
        danger: true,
      },
    ],
  },
  editPath: (r) => `/teams/${r.namespace}/${r.item.group}/edit`,
  deleteOne: (r) => api.deleteTeam(r.namespace, r.item.group),
  empty: {
    icon: <UsersIcon />,
    title: 'No Teams',
    description: 'Groups of cooperating agents.',
  },
  form: {
    renderCreate: ({ navigate, searchParams }) => (
      <TeamForm
        mode="create"
        namespace={searchParams.get('namespace') || undefined}
        onSuccess={(name, ns) => navigate(`/teams/${ns}/${name}`)}
        onCancel={() => navigate('/teams')}
      />
    ),
    renderEdit: (r, { navigate, namespace, name }) => (
      <TeamForm
        mode="edit"
        initial={r.item}
        namespace={namespace}
        onSuccess={(teamName, ns) => navigate(`/teams/${ns}/${teamName}`)}
        onCancel={() => navigate(`/teams/${namespace}/${name}`)}
      />
    ),
    edit: {
      paramName: 'group',
      fetchOne: async (ns, group) => ({ item: await api.getTeam(ns!, group), namespace: ns! }),
    },
  },
  detail: {
    queryKey: (ns, group) => ['team', ns, group],
    load: async (ns, group) => ({ item: await api.getTeam(ns!, group), namespace: ns! }),
    enabled: (ns, group) => Boolean(ns) && Boolean(group),
    getName: (r) => r.item.group,
    getDisplayName: (r) => r.item.displayName,
    namespaceChip: (ctx) => ctx.namespace,
    breadcrumbs: (label) => [{ label: 'Teams', to: '/teams' }, { label }],
    backTo: '/teams',
    backLabel: 'Teams',
    notFoundResource: 'Team',
    notFoundDetail: (group, ns) => `Team "${group}" not found in namespace "${ns}".`,
    deleteOne: (ns, group) => api.deleteTeam(ns!, group),
    deleteTitle: 'Delete Team',
    deleteMessage: (ctx) =>
      `This removes the team "${ctx.name}" in "${ctx.namespace}" and its shared group secret. Agents that are still members block the deletion and stay in the team until they leave it.`,
    deleteToastMessage: (r) => `Team "${r.item.group}" deleted`,
    deleteErrorPrefix: 'Failed to delete team: ',
    deleteNavigate: '/teams',
    deleteInvalidate: ['teams'],
    actionButtons: (ctx) => [
      <ActionIconButton key="refresh" label="Refresh" onClick={() => ctx.refetch()}>
        <RestartIcon />
      </ActionIconButton>,
    ],
    raw: {
      queryKey: (ns, group) => ['team', ns, group],
      loadYaml: (_ns, _g, row) =>
        Promise.resolve(
          resourceToYaml({
            apiVersion: 'kubeadp.io/v1alpha1',
            kind: 'Team',
            metadata: { name: row.item.group, namespace: row.namespace },
            spec: row.item.spec ?? {},
            status: {
              ...(row.item.members ? { members: row.item.members.length } : {}),
              ...(row.item.conditions ? { conditions: row.item.conditions } : {}),
            },
          }),
        ),
      resource: 'Team',
      subtitle: (ns, group) => `${ns}/${group}`,
    },
    editPath: (ctx) => `/teams/${ctx.namespace}/${ctx.name}/edit`,
    renderOverview: ({ item: row }) => <TeamOverview row={row} />,
  },
};
