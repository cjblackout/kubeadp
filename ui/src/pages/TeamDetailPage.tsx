import React, { useEffect, useMemo, useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, { Job, TeamSpec, formatHosts } from '../api/client';
import { EngineLabel } from '../components/EngineLabel';
import Breadcrumbs from '../components/Breadcrumbs';
import { ErrorState } from '../components/ErrorState';
import { teamHealth } from '../utils/teamHealth';
import { jobStateLabel } from '../utils/jobStatus';
import { DetailSkeleton } from '../components/Skeleton';
import { useToast } from '../contexts/ToastContext';
import TeamSpecForm, { cleanTeamSpec, validateTeamSpec } from '../components/TeamSpecForm';
import RawButton from '../components/RawButton';
import { EditIconButton } from '../components/EditIconButton';
import MessagingCard from '../components/messaging/MessagingCard';
import SessionDrawer from '../components/SessionDrawer';
import AgentJobsTable from '../components/AgentJobsTable';
import { LIST_PAGE_SIZE, useListAll } from '../hooks/useListAll';
import { resourceToYaml } from '../lib/yaml';
import ConfirmDialog from '../components/ConfirmDialog';

function TeamDetailPage() {
  const { namespace = '', group = '' } = useParams<{ namespace: string; group: string }>();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { addToast } = useToast();

  const [activeTab, setActiveTab] = useState<'overview' | 'settings'>('overview');
  const [spec, setSpec] = useState<TeamSpec>({});
  const [validationErrors, setValidationErrors] = useState<string[]>([]);
  const [deleteOpen, setDeleteOpen] = useState(false);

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

  useEffect(() => {
    if (team) {
      setSpec(
        team.spec || {
          displayName: team.displayName,
          description: team.description,
        }
      );
    }
  }, [team]);

  const updateMutation = useMutation({
    mutationFn: (nextSpec: TeamSpec) => api.updateTeam(namespace, group, nextSpec),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['team', namespace, group] });
      queryClient.invalidateQueries({ queryKey: ['teams', namespace] });
      addToast(`Team "${group}" updated`, 'success');
    },
    onError: (err: Error) => {
      addToast(`Failed to update team: ${err.message}`, 'error');
    },
  });

  const deleteMutation = useMutation({
    mutationFn: () => api.deleteTeam(namespace, group),
    onSuccess: () => {
      setDeleteOpen(false);
      queryClient.invalidateQueries({ queryKey: ['teams', namespace] });
      addToast(`Team "${group}" deleted`, 'success');
      navigate('/teams');
    },
    onError: (err: Error) => {
      addToast(`Failed to delete team: ${err.message}`, 'error');
    },
  });

  const handleSave = (e: React.FormEvent) => {
    e.preventDefault();
    const errs = validateTeamSpec(spec);
    if (errs.length > 0) {
      setValidationErrors(errs);
      return;
    }
    setValidationErrors([]);
    updateMutation.mutate(cleanTeamSpec(spec));
  };

  if (isLoading) {
    return (
      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
        <DetailSkeleton />
      </div>
    );
  }

  if (error || !team) {
    return (
      <ErrorState
        error={error}
        resource="Team"
        notFoundDetail={`Team "${group}" not found in namespace "${namespace}".`}
        breadcrumbs={[{ label: 'Teams', to: '/teams' }, { label: group || '' }]}
        backTo="/teams"
        backLabel="Teams"
      />
    );
  }

  const effectiveSpec = team.spec;

  return (
    <div className="animate-fade-in">
      <Breadcrumbs
        items={[
          { label: 'Teams', to: '/teams' },
          { label: namespace, isNamespace: true },
          { label: team.group },
        ]}
      />

      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
        {/* Header */}
        <div className="px-6 py-5 border-b border-stone-100">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
                <h2 className="font-display text-xl font-bold text-stone-900 break-words">
                  {team.group}
                </h2>
              </div>
              <p className="text-xs text-stone-400 mt-0.5 font-mono break-words">
                {team.members.length} member{team.members.length === 1 ? '' : 's'} · {namespace}
                {team.displayName && team.displayName !== team.group ? ` · ${team.displayName}` : ''}
              </p>
            </div>
            <div className="flex flex-wrap items-center gap-2 w-full sm:w-auto sm:shrink-0">
              <button
                type="button"
                onClick={() => refetch()}
                className="px-3 py-1.5 text-xs font-medium text-stone-700 bg-white border border-stone-200 hover:bg-stone-50 rounded-lg transition-colors"
              >
                Refresh
              </button>
              <button
                type="button"
                onClick={() => setDeleteOpen(true)}
                disabled={deleteMutation.isPending}
                className="px-3 py-1.5 text-xs font-medium text-rose-700 bg-rose-50 hover:bg-rose-100 rounded-lg transition-colors disabled:opacity-50"
              >
                {deleteMutation.isPending ? 'Deleting...' : 'Delete Team'}
              </button>
              <RawButton
                queryKey={['team', namespace, group]}
                loadYaml={() =>
                  resourceToYaml({
                    apiVersion: 'kubeadp.io/v1alpha1',
                    kind: 'Team',
                    metadata: {
                      name: team.group,
                      namespace,
                    },
                    spec: effectiveSpec,
                    status: {
                      ...(team.members ? { members: team.members.length } : {}),
                      ...(team.conditions ? { conditions: team.conditions } : {}),
                    },
                  })
                }
                resource="Team"
                subtitle={`${namespace}/${team.group}`}
              />
              <EditIconButton to={`/teams/${namespace}/${team.group}/edit`} />
            </div>
          </div>
        </div>

        {/* Tabs */}
        <div className="tabbar">
          <nav className="tabbar-nav">
            <button
              type="button"
              onClick={() => setActiveTab('overview')}
              className={`tab ${activeTab === 'overview' ? 'tab-active' : 'tab-idle'}`}
            >
              Overview
            </button>
            <button
              type="button"
              onClick={() => setActiveTab('settings')}
              className={`tab ${activeTab === 'settings' ? 'tab-active' : 'tab-idle'}`}
            >
              Settings
            </button>
          </nav>
        </div>

        <div className="p-6">
          {activeTab === 'overview' ? (
            <div className="space-y-6">
              {/* Health + job counts */}
              <div className="grid grid-cols-2 sm:grid-cols-4 gap-4">
                <div className="bg-stone-50 rounded-xl p-4 border border-stone-100">
                  <p className="text-[11px] font-display font-medium text-stone-500">Health</p>
                  {(() => {
                    const h = teamHealth(team);
                    return (
                      <>
                        <p className={`font-display text-lg font-semibold mt-1 ${h.textClass}`}>
                          {h.status}
                        </p>
                        {h.status !== 'Healthy' && (
                          <p className="mt-1 text-xs text-stone-500">
                            {h.reason}
                            {h.notReadyMembers.length > 0 && (
                              <> (not ready: {h.notReadyMembers.join(', ')})</>
                            )}
                          </p>
                        )}
                      </>
                    );
                  })()}
                </div>
                <div className="bg-stone-50 rounded-xl p-4 border border-stone-100">
                  <p className="text-[11px] font-display font-medium text-stone-500">Running jobs</p>
                  <p className="font-display text-lg font-semibold text-stone-900 mt-1">
                    {team.jobs.running}
                  </p>
                </div>
                <div className="bg-stone-50 rounded-xl p-4 border border-stone-100">
                  <p className="text-[11px] font-display font-medium text-stone-500">Queued jobs</p>
                  <p className="font-display text-lg font-semibold text-stone-900 mt-1">
                    {team.jobs.queued}
                  </p>
                </div>
              </div>

              <MessagingCard namespace={namespace} team={team.group} />

              {/* Spec summary if configured */}
              {effectiveSpec && (effectiveSpec.description || effectiveSpec.a2a) && (
                <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
                  {effectiveSpec.a2a && (
                    <div className="bg-stone-50 rounded-xl p-5 border border-stone-100">
                      <h3 className="font-display text-sm font-semibold text-stone-800 mb-3">
                        Messaging
                      </h3>
                      <dl className="space-y-1.5 text-sm">
                        <div className="flex justify-between">
                          <dt className="text-stone-500">Enabled</dt>
                          <dd className="text-stone-800">
                            {effectiveSpec.a2a.enabled !== false ? 'Yes' : 'No'}
                          </dd>
                        </div>
                      </dl>
                    </div>
                  )}
                </div>
              )}

              {/* Agents Table */}
              <div className="bg-white rounded-xl border border-stone-200 overflow-hidden shadow-card">
                <div className="px-5 py-4 border-b border-stone-100 flex items-center justify-between">
                  <h3 className="font-display text-sm font-semibold text-stone-800">
                    Agents
                  </h3>
                  <span className="text-xs text-stone-400">
                    {team.members.length} {team.members.length === 1 ? 'member' : 'members'}
                  </span>
                </div>
                {team.members.length === 0 ? (
                  <p className="px-5 py-6 text-sm text-stone-500">No members in this team.</p>
                ) : (
                  <div className="overflow-x-auto">
                    <table className="min-w-full divide-y divide-stone-100">
                      <thead className="bg-stone-50/70">
                        <tr>
                          <th className="px-5 py-3 text-left text-[11px] font-display font-medium text-stone-400">
                            Name
                          </th>
                          <th className="px-5 py-3 text-left text-[11px] font-display font-medium text-stone-400">
                            Hosts
                          </th>
                          <th className="px-5 py-3 text-left text-[11px] font-display font-medium text-stone-400">
                            Status
                          </th>
                          <th className="px-5 py-3 text-left text-[11px] font-display font-medium text-stone-400">
                            Engine
                          </th>
                          <th className="px-5 py-3 text-left text-[11px] font-display font-medium text-stone-400">
                            Active Jobs
                          </th>
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-stone-100 bg-white dark:bg-transparent">
                        {team.members.map((m) => {
                          const engine =
                            m.engine || m.sessions?.[0]?.engine || 'opencode';
                          return (
                            <tr
                              key={m.name}
                              className="hover:bg-stone-50/70 transition-colors"
                            >
                              <td className="px-5 py-3.5 whitespace-nowrap text-sm">
                                <Link
                                  to={`/agents/${namespace}/${m.name}`}
                                  className="font-medium text-stone-800 hover:text-primary-600 transition-colors"
                                >
                                  {m.name}
                                </Link>
                              </td>
                              <td className="px-5 py-3.5 whitespace-nowrap text-sm">
                                <span className="px-2 py-0.5 rounded text-xs font-semibold bg-stone-100 text-stone-600">
                                  {formatHosts(m.hosts)}
                                </span>
                              </td>
                              <td className="px-5 py-3.5 whitespace-nowrap text-sm">
                                <div className="inline-flex items-center gap-2">
                                  <span
                                    className={`inline-block w-2 h-2 rounded-full ${
                                      m.suspended
                                        ? 'bg-amber-500'
                                        : m.ready
                                          ? 'bg-emerald-500'
                                          : 'bg-stone-300'
                                    }`}
                                  />
                                  <span className="text-xs font-medium text-stone-700">
                                    {m.suspended ? 'Suspended' : m.ready ? 'Ready' : 'Not Ready'}
                                  </span>
                                </div>
                              </td>
                              <td className="px-5 py-3.5 whitespace-nowrap text-xs font-mono text-stone-500">
                                <EngineLabel engine={engine} />
                                {m.engineSource === 'default' && (
                                  <span className="text-stone-400 ml-1">(default)</span>
                                )}
                              </td>
                              <td className="px-5 py-3.5 whitespace-nowrap text-xs text-stone-500">
                                {m.activeJobs} active job{m.activeJobs === 1 ? '' : 's'}
                              </td>
                            </tr>
                          );
                        })}
                      </tbody>
                    </table>
                  </div>
                )}
              </div>

              {/* Sessions (only when at least one team agent hosts sessions) */}
              {sessionHostNames.length > 0 && (
                <div className="bg-white rounded-xl border border-stone-200 overflow-hidden shadow-card">
                  <div className="px-5 py-4 border-b border-stone-100 flex items-center justify-between gap-3">
                    <h3 className="font-display text-sm font-semibold text-stone-800">
                      Sessions
                    </h3>
                    <Link
                      to="/sessions"
                      className="text-xs font-medium text-primary-600 hover:text-primary-700 dark:text-primary-400"
                    >
                      View All
                    </Link>
                  </div>
                  <SessionDrawer
                    namespace={namespace}
                    agentNames={sessionHostNames}
                    showAgentColumn
                    showHeader={false}
                    emptyMessage="No sessions for this team yet."
                  />
                </div>
              )}

              {/* Jobs (only when at least one team agent hosts jobs) */}
              {jobHostNames.length > 0 && (
                <div className="bg-white rounded-xl border border-stone-200 overflow-hidden shadow-card">
                  <div className="px-5 py-4 border-b border-stone-100 flex items-center justify-between gap-3">
                    <div className="flex items-center gap-2">
                      <h3 className="font-display text-sm font-semibold text-stone-800">
                        Jobs
                      </h3>
                      <span className="text-xs text-stone-400">
                        {teamJobRows.length}
                      </span>
                    </div>
                    <div className="flex items-center gap-3">
                      <button
                        type="button"
                        onClick={() => refetchJobs()}
                        className="px-2.5 py-1 text-xs text-stone-600 bg-stone-100 hover:bg-stone-200 rounded font-medium transition-colors"
                      >
                        Refresh
                      </button>
                      <Link
                        to="/jobs"
                        className="text-xs font-medium text-primary-600 hover:text-primary-700 dark:text-primary-400"
                      >
                        View All
                      </Link>
                    </div>
                  </div>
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
                        emptyMessage="No jobs for this team yet."
                      />
                    )}
                  </div>
                </div>
              )}
            </div>
          ) : (
            <div className="max-w-4xl">
              <form onSubmit={handleSave} className="space-y-6">
                <TeamSpecForm
                  value={spec}
                  onChange={setSpec}
                />

                {validationErrors.length > 0 && (
                  <div className="bg-red-50 border border-red-200 rounded-lg p-4 space-y-1">
                    {validationErrors.map((err, i) => (
                      <p key={i} className="text-red-700 text-sm">
                        {err}
                      </p>
                    ))}
                  </div>
                )}

                <div className="flex justify-end pt-2 border-t border-stone-100">
                  <button
                    type="submit"
                    disabled={updateMutation.isPending}
                    className="px-5 py-2.5 text-sm font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-40 transition-colors"
                  >
                    {updateMutation.isPending ? 'Saving...' : 'Save'}
                  </button>
                </div>
              </form>
            </div>
          )}
        </div>
      </div>

      <ConfirmDialog
        open={deleteOpen}
        title="Delete Team"
        variant="danger"
        confirmLabel="Delete Team"
        busy={deleteMutation.isPending}
        onConfirm={() => deleteMutation.mutate()}
        onCancel={() => setDeleteOpen(false)}
        message={`This removes the team "${group}" in "${namespace}" and its shared group secret. Agents that are still members block the deletion and stay in the team until they leave it.`}
      />
    </div>
  );
}

export default TeamDetailPage;
