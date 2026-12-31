import React, { useMemo } from 'react';
import { Link, useParams } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import api, { Job, type Team, formatHosts } from '../api/client';
import { DisplayName, displayNameText } from '../components/DisplayName';
import AgentStatusBadge from '../components/AgentStatusBadge';
import { EngineLabel } from '../components/EngineLabel';
import { teamHealth } from '../utils/teamHealth';
import { jobStateLabel } from '../utils/jobStatus';
import MessagingCard from '../components/messaging/MessagingCard';
import SessionDrawer from '../components/SessionDrawer';
import AgentJobsTable from '../components/AgentJobsTable';
import { LIST_PAGE_SIZE, useListAll } from '../hooks/useListAll';
import { resourceToYaml } from '../lib/yaml';
import { ActionIconButton, RestartIcon } from '../components/ActionIconButtons';
import { ResourceTable, type ResourceColumn } from '../components/ResourceTable';
import ResourceDetailPage, { DetailCard } from '../components/ResourceDetailPage';

type TeamMember = Team['members'][number];

const memberColumns = (namespace: string): ResourceColumn<TeamMember>[] => [
  {
    key: 'name',
    label: 'Name',
    mobileRole: 'name',
    render: (m) => (
      <Link to={`/agents/${namespace}/${m.name}`} className="font-medium text-stone-800 hover:text-primary-600 transition-colors">
        {m.name}
      </Link>
    ),
  },
  { key: 'hosts', label: 'Hosts', mobileLabel: 'Hosts', render: (m) => <span className="text-stone-600">{formatHosts(m.hosts)}</span> },
  {
    key: 'engine',
    label: 'Engine',
    render: (m) => {
      const engine = m.engine || m.sessions?.[0]?.engine;
      return (
        <span className="font-mono text-xs text-stone-500">
          {engine ? <EngineLabel engine={engine} /> : '—'}
          {m.engineSource === 'default' && <span className="text-stone-400 ml-1">(default)</span>}
        </span>
      );
    },
  },
  {
    key: 'jobs',
    label: 'Active Jobs',
    mobileLabel: 'Active Jobs',
    render: (m) => <span className="text-xs text-stone-500">{m.activeJobs}</span>,
  },
  { key: 'status', label: 'Status', mobileRole: 'state', render: (m) => <AgentStatusBadge suspended={m.suspended} ready={m.ready} /> },
];

function TeamDetailPage() {
  const { namespace = '', group = '' } = useParams<{ namespace: string; group: string }>();

  const { data: team, isLoading, error, refetch } = useQuery({
    queryKey: ['team', namespace, group],
    queryFn: () => api.getTeam(namespace, group),
    refetchInterval: 5000,
  });

  const sessionHostNames = useMemo(
    () => (team?.members ?? []).filter((m) => m.hosts?.includes('sessions')).map((m) => m.name),
    [team],
  );
  const jobHostNames = useMemo(
    () => (team?.members ?? []).filter((m) => m.hosts?.includes('jobs')).map((m) => m.name),
    [team],
  );

  const {
    data: jobsData,
    isLoading: jobsLoading,
    error: jobsError,
    refetch: refetchJobs,
  } = useListAll<Job>(
    ['jobs', namespace, 'team', group],
    (offset) =>
      api.listJobs(namespace, { limit: LIST_PAGE_SIZE, offset }).then((res) => ({
        items: res.jobs,
        total: res.total,
      })),
    { enabled: !!namespace && jobHostNames.length > 0, refetchInterval: 5000 },
  );

  // Which session started a job is known to the team, not to the job.
  const startedBy = useMemo(() => {
    const byJob = new Map<string, { agent: string; name: string }>();
    for (const member of team?.members ?? []) {
      for (const session of member.sessions ?? []) {
        for (const job of session.jobs ?? []) {
          byJob.set(job.name, { agent: member.name, name: session.name });
        }
      }
    }
    return byJob;
  }, [team]);

  const teamJobRows = useMemo(() => {
    const allowed = new Set(jobHostNames);
    return (jobsData ?? [])
      .filter((j) => j.agentRef?.name && allowed.has(j.agentRef.name))
      .sort((a, b) => {
        const ta = new Date(a.startTime || a.createdAt || 0).getTime();
        const tb = new Date(b.startTime || b.createdAt || 0).getTime();
        return tb - ta || a.name.localeCompare(b.name);
      })
      .map((j) => ({
        key: `${j.namespace}/${j.name}`,
        crName: j.name,
        displayName: j.displayName,
        agentName: j.agentRef?.name,
        startedBy: startedBy.get(j.name),
        localJobId: j.jobId,
        status: jobStateLabel(j),
        engine: j.worker?.engine,
        startedAt: j.startTime || j.createdAt,
        completedAt: j.completionTime,
        duration: j.duration,
      }));
  }, [jobsData, jobHostNames, startedBy]);

  const health = team ? teamHealth(team) : null;

  return (
    <ResourceDetailPage
      breadcrumbs={[
        { label: 'Teams', to: '/teams' },
        { label: team ? displayNameText(team.group, team.displayName) : group },
      ]}
      isLoading={isLoading}
      notFound={!team}
      error={error}
      errorResource="Team"
      notFoundDetail={`Team "${group}" not found in namespace "${namespace}".`}
      backTo="/teams"
      backLabel="Teams"
      title={team && <DisplayName name={team.group} displayName={team.displayName} />}
      namespace={namespace}
      actions={
        <ActionIconButton label="Refresh" onClick={() => refetch()}>
          <RestartIcon />
        </ActionIconButton>
      }
      rawAction={
        team
          ? {
              queryKey: ['team', namespace, group],
              loadYaml: () =>
                resourceToYaml({
                  apiVersion: 'kubeadp.io/v1alpha1',
                  kind: 'Team',
                  metadata: { name: team.group, namespace },
                  spec: team.spec,
                  status: {
                    ...(team.members ? { members: team.members.length } : {}),
                    ...(team.conditions ? { conditions: team.conditions } : {}),
                  },
                }),
              resource: 'Team',
              subtitle: `${namespace}/${team.group}`,
            }
          : undefined
      }
      editTo={team ? `/teams/${namespace}/${team.group}/edit` : undefined}
      deleteAction={
        team
          ? {
              title: 'Delete Team',
              message: `This removes the team "${group}" in "${namespace}" and its shared group secret. Agents that are still members block the deletion and stay in the team until they leave it.`,
              onDelete: () => api.deleteTeam(namespace, group),
              successMessage: `Team "${group}" deleted`,
              navigateTo: '/teams',
              invalidateKeys: [['teams', namespace]],
            }
          : undefined
      }
    >
      {team && health && (
        <div className="p-6 space-y-6">
          <div className="grid grid-cols-2 sm:grid-cols-4 gap-4">
            <div className="bg-stone-50 rounded-xl p-4 border border-stone-100">
              <p className="text-[11px] font-display font-medium text-stone-500">Health</p>
              <p className={`font-display text-lg font-semibold mt-1 ${health.textClass}`}>{health.status}</p>
              {health.status !== 'Healthy' && (
                <p className="mt-1 text-xs text-stone-500">
                  {health.reason}
                  {health.notReadyMembers.length > 0 && <> (not ready: {health.notReadyMembers.join(', ')})</>}
                </p>
              )}
            </div>
            <div className="bg-stone-50 rounded-xl p-4 border border-stone-100">
              <p className="text-[11px] font-display font-medium text-stone-500">Running Jobs</p>
              <p className="font-display text-lg font-semibold text-stone-900 mt-1">{team.jobs.running}</p>
            </div>
            <div className="bg-stone-50 rounded-xl p-4 border border-stone-100">
              <p className="text-[11px] font-display font-medium text-stone-500">Queued Jobs</p>
              <p className="font-display text-lg font-semibold text-stone-900 mt-1">{team.jobs.queued}</p>
            </div>
          </div>

          <MessagingCard namespace={namespace} team={team.group} />

          {team.spec?.a2a && (
            <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
              <DetailCard title="Messaging">
                <dl className="space-y-1.5 text-sm">
                  <div className="flex justify-between">
                    <dt className="text-stone-500">Enabled</dt>
                    <dd className="text-stone-800">{team.spec.a2a.enabled !== false ? 'Yes' : 'No'}</dd>
                  </div>
                </dl>
              </DetailCard>
            </div>
          )}

          <DetailCard
            tone="white"
            title="Agents"
            action={
              <span className="text-xs text-stone-400">
                {team.members.length} {team.members.length === 1 ? 'member' : 'members'}
              </span>
            }
          >
            {team.members.length === 0 ? (
              <p className="px-5 py-6 text-sm text-stone-500">No members in this team.</p>
            ) : (
              <ResourceTable<TeamMember>
                rows={team.members}
                columns={memberColumns(namespace)}
                getRowKey={(m) => m.name}
                emptyState={null}
                ariaLabel="Agents"
              />
            )}
          </DetailCard>

          {sessionHostNames.length > 0 && (
            <DetailCard
              tone="white"
              title="Sessions"
              action={
                <Link to="/sessions" className="text-xs font-medium text-primary-600 hover:text-primary-700 dark:text-primary-400">
                  View All
                </Link>
              }
            >
              <SessionDrawer
                namespace={namespace}
                agentNames={sessionHostNames}
                showAgentColumn
                showHeader={false}
                emptyMessage="No sessions in this team."
              />
            </DetailCard>
          )}

          {jobHostNames.length > 0 && (
            <DetailCard
              tone="white"
              title="Jobs"
              badge={<span className="text-xs text-stone-400">{teamJobRows.length}</span>}
              action={
                <div className="flex items-center gap-3">
                  <button
                    type="button"
                    onClick={() => refetchJobs()}
                    className="px-2.5 py-1 text-xs text-stone-600 bg-stone-100 hover:bg-stone-200 rounded font-medium transition-colors"
                  >
                    Refresh
                  </button>
                  <Link to="/jobs" className="text-xs font-medium text-primary-600 hover:text-primary-700 dark:text-primary-400">
                    View All
                  </Link>
                </div>
              }
            >
              <div className="p-4">
                {jobsLoading ? (
                  <p className="text-xs text-stone-400">Loading jobs...</p>
                ) : jobsError ? (
                  <div className="bg-red-50 dark:bg-red-900/20 border border-red-200 dark:border-red-800 rounded-lg p-4">
                    <p className="text-red-700 dark:text-red-300 text-sm">
                      Could not load jobs: {(jobsError as Error).message}
                    </p>
                  </div>
                ) : (
                  <AgentJobsTable
                    namespace={namespace}
                    rows={teamJobRows}
                    showAgentColumn
                    emptyMessage="No jobs in this team."
                  />
                )}
              </div>
            </DetailCard>
          )}
        </div>
      )}
    </ResourceDetailPage>
  );
}

export default TeamDetailPage;
