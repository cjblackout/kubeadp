import React, { useEffect, useMemo, useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, { TeamMember, TeamSession, TeamSpec, engineDisplayName } from '../api/client';
import Breadcrumbs from '../components/Breadcrumbs';
import StatusBadge from '../components/StatusBadge';
import { teamHealth } from '../utils/teamHealth';
import { DetailSkeleton } from '../components/Skeleton';
import { runningNumberClass } from '../utils/jobStatus';
import { useToast } from '../contexts/ToastContext';
import TeamSpecForm, { cleanTeamSpec, validateTeamSpec } from '../components/TeamSpecForm';

function jobStateClass(state: string) {
  switch (state) {
    case 'Running':
      return runningNumberClass;
    case 'Pending':
    case 'Queued':
      return 'text-amber-600';
    case 'Completed':
    case 'Succeeded':
      return 'text-stone-500';
    case 'Failed':
    case 'Error':
      return 'text-rose-600';
    default:
      return 'text-stone-500';
  }
}

function SessionNode({ session, ns, agentName }: { session: TeamSession; ns: string; agentName: string }) {
  return (
    <li className="relative pl-6">
      <span className="absolute left-0 top-1.5 w-3.5 h-px bg-stone-300" />
      <div className="flex flex-wrap items-center gap-2 text-sm">
        <Link
          to={`/agents/${ns}/${agentName}?session=${session.name}`}
          className="font-medium text-stone-800 hover:text-primary-600 transition-colors focus:outline-none focus:ring-2 focus:ring-primary-500 rounded"
        >
          {session.name}
        </Link>
        <StatusBadge phase={session.phase} />
        {session.engine && (
          <span className="text-xs font-mono text-stone-400">{engineDisplayName(session.engine)}</span>
        )}
        {(session.restarts ?? 0) > 0 && (
          <span className="text-xs text-stone-400">{session.restarts} restarts</span>
        )}
      </div>
      {(session.jobs?.length ?? 0) > 0 && (
        <ul className="mt-1.5 ml-3 border-l border-stone-200 pl-4 space-y-0.5">
          {session.jobs!.map((j) => (
            <li key={j.name} className="text-sm flex items-center gap-2">
              <Link
                to={`/jobs/${ns}/${j.name}`}
                className="text-stone-600 hover:text-primary-600 transition-colors focus:outline-none focus:ring-2 focus:ring-primary-500 rounded"
              >
                {j.name}
              </Link>
              <span className={`text-xs font-mono ${jobStateClass(j.state)}`}>{j.state}</span>
            </li>
          ))}
        </ul>
      )}
    </li>
  );
}

function MemberNode({ member, ns }: { member: TeamMember; ns: string }) {
  const orchestrator = member.role === 'orchestrator';
  return (
    <li className="py-3">
      <div className="flex flex-wrap items-center gap-2">
        <span
          className={`inline-block w-2 h-2 rounded-full ${member.ready ? 'bg-emerald-500' : 'bg-stone-300'}`}
          title={member.ready ? 'Ready' : 'Not ready'}
        />
        <Link
          to={`/agents/${ns}/${member.name}`}
          className="font-medium text-stone-800 hover:text-primary-600 transition-colors focus:outline-none focus:ring-2 focus:ring-primary-500 rounded"
        >
          {member.name}
        </Link>
        <span
          className={`px-2 py-0.5 rounded text-xs font-semibold ${
            orchestrator
              ? 'bg-indigo-100 text-indigo-700'
              : 'bg-stone-100 text-stone-600'
          }`}
        >
          {member.role}
        </span>
        {member.suspended && (
          <span className="px-2 py-0.5 rounded text-xs font-semibold bg-amber-100 text-amber-700">
            suspended
          </span>
        )}
        <span className="text-xs text-stone-400">
          {member.ready ? 'ready' : 'not ready'} · {member.activeJobs} active job
          {member.activeJobs === 1 ? '' : 's'}
        </span>
      </div>
      {orchestrator && (member.sessions?.length ?? 0) > 0 && (
        <ul className="mt-2 ml-3 border-l border-stone-200 pl-4 space-y-2">
          {member.sessions!.map((s) => (
            <SessionNode key={s.name} session={s} ns={ns} agentName={member.name} />
          ))}
        </ul>
      )}
    </li>
  );
}

function TeamDetailPage() {
  const { namespace = '', group = '' } = useParams<{ namespace: string; group: string }>();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { addToast } = useToast();

  const [activeTab, setActiveTab] = useState<'overview' | 'settings'>('overview');
  const [spec, setSpec] = useState<TeamSpec>({});
  const [validationErrors, setValidationErrors] = useState<string[]>([]);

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

  if (error) {
    return (
      <div className="bg-red-50 border border-red-200 rounded-xl p-5">
        <p className="text-red-700 text-sm">
          Error loading team: {(error as Error).message}
        </p>
      </div>
    );
  }

  if (!team) {
    return (
      <div className="bg-white rounded-xl border-0 shadow-card p-8 text-center text-stone-500">
        <p>Team "{group}" not found in namespace "{namespace}".</p>
      </div>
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
            <div className="min-w-[60%] sm:min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
                <h2 className="font-display text-xl font-bold text-stone-900">
                  {team.group}
                </h2>
                {team.suspend && (
                  <span className="px-2 py-0.5 rounded-full text-xs font-medium bg-amber-100 text-amber-700">
                    Suspended
                  </span>
                )}
              </div>
              <p className="text-xs text-stone-400 mt-0.5 font-mono">
                {team.members.length} member{team.members.length === 1 ? '' : 's'} · {namespace}
                {team.displayName && team.displayName !== team.group ? ` · ${team.displayName}` : ''}
              </p>
            </div>
            <div className="flex items-center gap-2 shrink-0">
              <button
                type="button"
                onClick={() => refetch()}
                className="px-3 py-1.5 text-xs font-medium text-stone-700 bg-white border border-stone-200 hover:bg-stone-50 rounded-lg transition-colors"
              >
                Refresh
              </button>
              <button
                type="button"
                onClick={() => deleteMutation.mutate()}
                disabled={deleteMutation.isPending}
                className="px-3 py-1.5 text-xs font-medium text-rose-700 bg-rose-50 hover:bg-rose-100 rounded-lg transition-colors disabled:opacity-50"
              >
                {deleteMutation.isPending ? 'Deleting...' : 'Delete Team'}
              </button>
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

              {/* Spec summary if configured */}
              {effectiveSpec && (effectiveSpec.description || effectiveSpec.a2a || effectiveSpec.defaults) && (
                <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
                  {effectiveSpec.a2a && (
                    <div className="bg-stone-50 rounded-xl p-5 border border-stone-100">
                      <h3 className="font-display text-sm font-semibold text-stone-800 mb-3">
                        A2A Policy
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

              {/* Topology */}
              <div className="bg-stone-50 rounded-xl p-5 border border-stone-100">
                <h3 className="font-display text-sm font-semibold text-stone-800 mb-4">
                  Topology
                </h3>
                {team.members.length === 0 ? (
                  <p className="text-sm text-stone-500">No members in this team.</p>
                ) : (
                  <div className="space-y-6">
                    {orchestrators.length > 0 && (
                      <div>
                        <p className="text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-2">
                          Orchestrators
                        </p>
                        <ul>
                          {orchestrators.map((m) => (
                            <MemberNode key={m.name} member={m} ns={namespace} />
                          ))}
                        </ul>
                      </div>
                    )}
                    {workers.length > 0 && (
                      <div>
                        <p className="text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-2">
                          Workers
                        </p>
                        <ul>
                          {workers.map((m) => (
                            <MemberNode key={m.name} member={m} ns={namespace} />
                          ))}
                        </ul>
                      </div>
                    )}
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
    </div>
  );
}

export default TeamDetailPage;
