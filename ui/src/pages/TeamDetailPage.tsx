import React from 'react';
import { Link, useParams } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import api, { TeamMember, TeamSession, engineDisplayName } from '../api/client';
import Breadcrumbs from '../components/Breadcrumbs';
import StatusBadge from '../components/StatusBadge';
import { teamHealth } from '../utils/teamHealth';
import { DetailSkeleton } from '../components/Skeleton';
import { runningNumberClass } from '../utils/jobStatus';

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
        {session.engine && <span className="text-xs font-mono text-stone-400">{engineDisplayName(session.engine)}</span>}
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
            orchestrator ? 'bg-indigo-100 text-indigo-700' : 'bg-stone-100 text-stone-600'
          }`}
        >
          {member.role}
        </span>
        {member.suspended && (
          <span className="px-2 py-0.5 rounded text-xs font-semibold bg-amber-100 text-amber-700">suspended</span>
        )}
        <span className="text-xs text-stone-400">
          {member.ready ? 'ready' : 'not ready'} · {member.activeJobs} active job{member.activeJobs === 1 ? '' : 's'}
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

  const { data: team, isLoading, error, refetch } = useQuery({
    queryKey: ['team', namespace, group],
    queryFn: () => api.getTeam(namespace, group),
    refetchInterval: 5000,
  });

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
        <p className="text-red-700 text-sm">Error loading team: {(error as Error).message}</p>
      </div>
    );
  }

  if (!team) {
    return (
      <div className="bg-white rounded-xl shadow-card p-8 text-center text-stone-500">
        <p>Team "{group}" not found in namespace "{namespace}".</p>
      </div>
    );
  }

  const orchestrators = team.members.filter((m) => m.role === 'orchestrator');
  const workers = team.members.filter((m) => m.role !== 'orchestrator');

  return (
    <div className="space-y-6 animate-fade-in">
      <Breadcrumbs items={[{ label: 'Teams', to: '/teams' }, { label: team.group }]} />
      <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">{team.group}</h2>
          <p className="mt-1 text-sm text-stone-500">
            {team.members.length} member{team.members.length === 1 ? '' : 's'} · {namespace}
          </p>
        </div>
        <button
          onClick={() => refetch()}
          className="px-3 py-2 text-xs font-medium text-stone-600 bg-stone-100 hover:bg-stone-200 rounded-lg transition-colors"
        >
          Refresh
        </button>
      </div>

      {/* Health + job counts */}
      <div className="grid grid-cols-2 sm:grid-cols-4 gap-4">
        <div className="bg-white rounded-xl shadow-card p-4">
          <p className="text-xs text-stone-500">Health</p>
          {(() => {
            const h = teamHealth(team);
            return (
              <>
                <p className={`font-display text-lg font-semibold ${h.textClass}`}>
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
        <div className="bg-white rounded-xl shadow-card p-4">
          <p className="text-xs text-stone-500">Running jobs</p>
          <p className="font-display text-lg font-semibold text-stone-900">{team.jobs.running}</p>
        </div>
        <div className="bg-white rounded-xl shadow-card p-4">
          <p className="text-xs text-stone-500">Queued jobs</p>
          <p className="font-display text-lg font-semibold text-stone-900">{team.jobs.queued}</p>
        </div>
        <div className="bg-white rounded-xl shadow-card p-4">
          <p className="text-xs text-stone-500">Adopted jobs</p>
          <p className="font-display text-lg font-semibold text-stone-900">{team.jobs.adopted}</p>
        </div>
      </div>

      {/* Topology */}
      <div className="bg-white rounded-xl shadow-card p-5">
        <h3 className="font-display text-base font-semibold text-stone-800 mb-4">Topology</h3>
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
  );
}

export default TeamDetailPage;
