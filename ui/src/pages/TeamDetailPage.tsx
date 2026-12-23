import React, { useEffect, useMemo, useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, { TeamSpec, engineDisplayName } from '../api/client';
import Breadcrumbs from '../components/Breadcrumbs';
import { ErrorState } from '../components/ErrorState';
import { teamHealth } from '../utils/teamHealth';
import { DetailSkeleton } from '../components/Skeleton';
import { useToast } from '../contexts/ToastContext';
import TeamSpecForm, { cleanTeamSpec, validateTeamSpec } from '../components/TeamSpecForm';
import RawButton from '../components/RawButton';
import { EditIconButton } from '../components/EditIconButton';
import MessagingCard from '../components/messaging/MessagingCard';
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

  const { data: templatesData } = useQuery({
    queryKey: ['agent-templates', namespace],
    queryFn: () => api.listAgentTemplates(namespace, { limit: 100 }),
    enabled: Boolean(namespace),
  });

  const templateOptions = useMemo(
    () => (templatesData?.templates || []).map((t) => t.name),
    [templatesData]
  );

  useEffect(() => {
    if (team) {
      setSpec(
        team.spec || {
          displayName: team.displayName,
          description: team.description,
          suspend: team.suspend,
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

  const orchestrators = team.members.filter((m) => m.role === 'orchestrator');
  const workers = team.members.filter((m) => m.role !== 'orchestrator');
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
                {team.suspend && (
                  <span className="px-2 py-0.5 rounded-full text-xs font-medium whitespace-nowrap bg-amber-100 text-amber-700">
                    Suspended
                  </span>
                )}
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
                  <p className="text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider">Health</p>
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
                  <p className="text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider">Running jobs</p>
                  <p className="font-display text-lg font-semibold text-stone-900 mt-1">
                    {team.jobs.running}
                  </p>
                </div>
                <div className="bg-stone-50 rounded-xl p-4 border border-stone-100">
                  <p className="text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider">Queued jobs</p>
                  <p className="font-display text-lg font-semibold text-stone-900 mt-1">
                    {team.jobs.queued}
                  </p>
                </div>
                <div className="bg-stone-50 rounded-xl p-4 border border-stone-100">
                  <p className="text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider">Adopted jobs</p>
                  <p className="font-display text-lg font-semibold text-stone-900 mt-1">
                    {team.jobs.adopted}
                  </p>
                </div>
              </div>

              <MessagingCard namespace={namespace} team={team.group} />

              {/* Spec summary if configured */}
              {effectiveSpec && (effectiveSpec.description || effectiveSpec.a2a || effectiveSpec.defaults) && (
                <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
                  {effectiveSpec.a2a && (
                    <div className="bg-stone-50 rounded-xl p-5 border border-stone-100">
                      <h3 className="font-display text-sm font-semibold text-stone-800 mb-3">
                        Messaging Limits
                      </h3>
                      <dl className="space-y-1.5 text-sm">
                        <div className="flex justify-between">
                          <dt className="text-stone-500">Enabled</dt>
                          <dd className="text-stone-800">
                            {effectiveSpec.a2a.enabled !== false ? 'Yes' : 'No'}
                          </dd>
                        </div>
                        {effectiveSpec.a2a.maxMessageBytes !== undefined && (
                          <div className="flex justify-between">
                            <dt className="text-stone-500">Max Message Bytes</dt>
                            <dd className="font-mono text-stone-800">
                              {effectiveSpec.a2a.maxMessageBytes}
                            </dd>
                          </div>
                        )}
                        {effectiveSpec.a2a.rateLimit?.requestsPerMinute !== undefined && (
                          <div className="flex justify-between">
                            <dt className="text-stone-500">Rate Limit</dt>
                            <dd className="font-mono text-stone-800">
                              {effectiveSpec.a2a.rateLimit.requestsPerMinute}/min
                              {effectiveSpec.a2a.rateLimit.burst !== undefined
                                ? ` (burst ${effectiveSpec.a2a.rateLimit.burst})`
                                : ''}
                            </dd>
                          </div>
                        )}
                      </dl>
                    </div>
                  )}

                  {effectiveSpec.defaults && (
                    <div className="bg-stone-50 rounded-xl p-5 border border-stone-100">
                      <h3 className="font-display text-sm font-semibold text-stone-800 mb-3">
                        Member Defaults
                      </h3>
                      <dl className="space-y-1.5 text-sm">
                        {effectiveSpec.defaults.templateRef?.name && (
                          <div className="flex justify-between">
                            <dt className="text-stone-500">Template</dt>
                            <dd className="font-mono text-stone-800">
                              {effectiveSpec.defaults.templateRef.name}
                            </dd>
                          </div>
                        )}
                        {effectiveSpec.defaults.engine && (
                          <div className="flex justify-between">
                            <dt className="text-stone-500">Engine</dt>
                            <dd className="font-mono text-stone-800">
                              {effectiveSpec.defaults.engine}
                            </dd>
                          </div>
                        )}
                        {effectiveSpec.defaults.maxConcurrentJobs !== undefined && (
                          <div className="flex justify-between">
                            <dt className="text-stone-500">Max Concurrent Jobs</dt>
                            <dd className="font-mono text-stone-800">
                              {effectiveSpec.defaults.maxConcurrentJobs}
                            </dd>
                          </div>
                        )}
                        {effectiveSpec.defaults.projects && effectiveSpec.defaults.projects.length > 0 && (
                          <div className="flex justify-between">
                            <dt className="text-stone-500">Projects</dt>
                            <dd className="font-mono text-stone-800">
                              {effectiveSpec.defaults.projects.join(', ')}
                            </dd>
                          </div>
                        )}
                      </dl>
                    </div>
                  )}
                </div>
              )}

              {/* Agents Table */}
              <div className="bg-white dark:bg-stone-800/60 rounded-xl border border-stone-200 dark:border-stone-700 overflow-hidden shadow-card">
                <div className="px-5 py-4 border-b border-stone-100 dark:border-stone-700/70 flex items-center justify-between">
                  <h3 className="font-display text-sm font-semibold text-stone-800 dark:text-stone-100">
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
                    <table className="min-w-full divide-y divide-stone-100 dark:divide-stone-700/70">
                      <thead className="bg-stone-50/70 dark:bg-stone-900/40">
                        <tr>
                          <th className="px-5 py-3 text-left text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider">
                            Name
                          </th>
                          <th className="px-5 py-3 text-left text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider">
                            Role
                          </th>
                          <th className="px-5 py-3 text-left text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider">
                            Status
                          </th>
                          <th className="px-5 py-3 text-left text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider">
                            Engine
                          </th>
                          <th className="px-5 py-3 text-left text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider">
                            Active Jobs
                          </th>
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-stone-100 dark:divide-stone-700/70 bg-white dark:bg-transparent">
                        {[...orchestrators, ...workers].map((m) => {
                          const isOrch = m.role === 'orchestrator';
                          const engine =
                            m.engine || m.sessions?.[0]?.engine || effectiveSpec?.defaults?.engine || 'opencode';
                          return (
                            <tr
                              key={m.name}
                              className="hover:bg-stone-50/70 dark:hover:bg-stone-800/40 transition-colors"
                            >
                              <td className="px-5 py-3.5 whitespace-nowrap text-sm">
                                <Link
                                  to={`/agents/${namespace}/${m.name}`}
                                  className="font-medium text-stone-800 dark:text-stone-100 hover:text-primary-600 transition-colors"
                                >
                                  {m.name}
                                </Link>
                              </td>
                              <td className="px-5 py-3.5 whitespace-nowrap text-sm">
                                <span
                                  className={`px-2 py-0.5 rounded text-xs font-semibold ${
                                    isOrch
                                      ? 'bg-indigo-100 text-indigo-700 dark:bg-indigo-900/40 dark:text-indigo-300'
                                      : 'bg-stone-100 text-stone-600 dark:bg-stone-700 dark:text-stone-300'
                                  }`}
                                >
                                  {m.role}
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
                                  <span className="text-xs font-medium text-stone-700 dark:text-stone-200">
                                    {m.suspended ? 'Suspended' : m.ready ? 'Ready' : 'Not Ready'}
                                  </span>
                                </div>
                              </td>
                              <td className="px-5 py-3.5 whitespace-nowrap text-xs font-mono text-stone-500 dark:text-stone-400">
                                {engineDisplayName(engine)}
                                {m.engineSource === 'default' && (
                                  <span className="text-stone-400 ml-1">(default)</span>
                                )}
                              </td>
                              <td className="px-5 py-3.5 whitespace-nowrap text-xs text-stone-500 dark:text-stone-400">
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

              {/* Topology (Orchestrator Sessions & Adopted Jobs) */}
              <div className="bg-stone-50 dark:bg-stone-800/40 rounded-xl p-5 border border-stone-100 dark:border-stone-700/70">
                <h3 className="font-display text-sm font-semibold text-stone-800 dark:text-stone-100 mb-3">
                  Topology
                </h3>
                {orchestrators.every((o) => (o.sessions?.length ?? 0) === 0) ? (
                  <p className="text-sm text-stone-500">No active orchestrator sessions.</p>
                ) : (
                  <div className="space-y-4">
                    {orchestrators
                      .filter((o) => (o.sessions?.length ?? 0) > 0)
                      .map((o) => (
                        <div key={o.name}>
                          <p className="text-xs font-medium text-stone-500 dark:text-stone-400 mb-1.5">
                            Orchestrator sessions ({o.name})
                          </p>
                          <ul className="ml-3 border-l border-stone-200 dark:border-stone-700 pl-4 space-y-2">
                            {o.sessions!.map((s) => (
                              <li key={s.name} className="space-y-1">
                                <div className="flex flex-wrap items-center gap-2 text-sm">
                                  <Link
                                    to={`/agents/${namespace}/${o.name}?session=${s.name}`}
                                    className="font-medium text-stone-800 dark:text-stone-100 hover:text-primary-600 transition-colors"
                                  >
                                    {s.name}
                                  </Link>
                                  {s.engine && (
                                    <span className="text-xs font-mono text-stone-400">
                                      {engineDisplayName(s.engine)}
                                    </span>
                                  )}
                                  {(s.restarts ?? 0) > 0 && (
                                    <span className="text-xs text-stone-400">
                                      {s.restarts} restarts
                                    </span>
                                  )}
                                </div>
                                {(s.jobs?.length ?? 0) > 0 && (
                                  <ul className="ml-3 border-l border-stone-200 dark:border-stone-700 pl-4 space-y-0.5">
                                    {s.jobs!.map((j) => (
                                      <li key={j.name} className="text-sm flex items-center gap-2">
                                        <Link
                                          to={`/jobs/${namespace}/${j.name}`}
                                          className="text-stone-600 dark:text-stone-300 hover:text-primary-600 transition-colors"
                                        >
                                          {j.name}
                                        </Link>
                                        <span className="text-xs font-mono text-stone-500">
                                          {j.state}
                                        </span>
                                      </li>
                                    ))}
                                  </ul>
                                )}
                              </li>
                            ))}
                          </ul>
                        </div>
                      ))}
                  </div>
                )}
              </div>
            </div>
          ) : (
            <div className="max-w-4xl">
              <form onSubmit={handleSave} className="space-y-6">
                <TeamSpecForm
                  value={spec}
                  onChange={setSpec}
                  templateOptions={templateOptions}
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
