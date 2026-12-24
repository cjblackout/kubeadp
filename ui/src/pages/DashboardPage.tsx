import React, { useMemo } from 'react';
import { Link } from 'react-router-dom';
import { useQuery, useQueries } from '@tanstack/react-query';
import api from '../api/client';
import StatusBadge from '../components/StatusBadge';
import AgentStatusBadge from '../components/AgentStatusBadge';
import { DisplayName } from '../components/DisplayName';
import { DashboardSkeleton } from '../components/Skeleton';
import TimeAgo from '../components/TimeAgo';
import { formatCost, formatTokens } from '../components/SessionPanel';
import { useNamespace } from '../contexts/NamespaceContext';
import { runningNumberClass, runningStatCardClasses, successRateColors } from '../utils/jobStatus';

function DashboardPage() {
  const { namespace, isAllNamespaces } = useNamespace();

  // Fetch more jobs for stats (up to 100 recent)
  const { data: jobsData, isLoading: jobsLoading } = useQuery({
    queryKey: ['dashboard-jobs', namespace],
    queryFn: () => isAllNamespaces
      ? api.listAllJobs({ limit: 100 })
      : api.listJobs(namespace, { limit: 100 }),
    refetchInterval: (query) => {
      const jobs = query.state.data?.jobs;
      if (jobs?.some((t) => ['Running', 'Queued', 'Pending'].includes(t.phase))) return 5000;
      return 30000;
    },
  });

  // Per-phase counts come from the server phase filter (limit 1: only the total
  // is needed), so the cards describe the whole cluster, not the 100 newest jobs.
  const DASHBOARD_PHASES = ['Running', 'Queued', 'Completed', 'Failed'] as const;
  const { data: phaseCounts, isLoading: phaseCountsLoading } = useQuery({
    queryKey: ['dashboard-job-phases', isAllNamespaces ? 'all' : namespace],
    queryFn: async () => {
      const results = await Promise.all(
        DASHBOARD_PHASES.map((phase) =>
          isAllNamespaces
            ? api.listAllJobs({ phase, limit: 1 })
            : api.listJobs(namespace, { phase, limit: 1 }),
        ),
      );
      return Object.fromEntries(DASHBOARD_PHASES.map((phase, i) => [phase, results[i].total])) as Record<
        (typeof DASHBOARD_PHASES)[number],
        number
      >;
    },
    refetchInterval: (query) => {
      const data = query.state.data;
      if (data && (data.Running > 0 || data.Queued > 0)) return 5000;
      return 30000;
    },
  });

  const { data: agentsData, isLoading: agentsLoading } = useQuery({
    queryKey: ['dashboard-agents', namespace],
    queryFn: () => isAllNamespaces
      ? api.listAllAgents({ limit: 100 })
      : api.listAgents(namespace, { limit: 100 }),
    refetchInterval: (query) => {
      const agents = query.state.data?.agents;
      if (agents?.some((a) => !a.serverStatus?.suspended && !a.serverStatus?.ready)) return 5000;
      return false;
    },
  });

  const jobs = jobsData?.jobs || [];
  const agents = agentsData?.agents || [];

  // Teams summary: teams are computed from agents/sessions/jobs, so in
  // all-namespaces mode we fetch each namespace's teams and flatten them.
  const teamNamespacesQuery = useQuery({
    queryKey: ['namespaces'],
    queryFn: () => api.getNamespaces(),
    enabled: isAllNamespaces,
  });
  const teamNsList = teamNamespacesQuery.data?.namespaces || [];
  const perNsTeams = useQueries({
    queries: teamNsList.map((ns) => ({
      queryKey: ['teams', ns],
      queryFn: () => api.listTeams(ns, { limit: 100 }),
    })),
  });
  const singleTeams = useQuery({
    queryKey: ['teams', namespace],
    queryFn: () => api.listTeams(namespace, { limit: 100 }),
    enabled: !isAllNamespaces,
  });

  const allTeams = useMemo(() => {
    if (isAllNamespaces) {
      const seen = new Set<string>();
      const result: typeof perNsTeams[number]['data'] extends { teams: (infer T)[] } | undefined ? T[] : never[] = [];
      perNsTeams.forEach((q, i) => {
        const ns = teamNsList[i] || '';
        (q.data?.teams || []).forEach((team) => {
          const key = `${(team as { namespace?: string }).namespace || ns}/${team.group}`;
          if (seen.has(key)) return;
          seen.add(key);
          result.push(team);
        });
      });
      return result;
    }
    return singleTeams.data?.teams || [];
  }, [isAllNamespaces, perNsTeams, singleTeams.data, teamNsList]);

  const teamsLoading = isAllNamespaces
    ? teamNamespacesQuery.isLoading || perNsTeams.some((q) => q.isLoading)
    : singleTeams.isLoading;

  const teamsSummary = useMemo(() => {
    const total = allTeams.length;
    const healthy = allTeams.filter((t) => t.valid).length;
    const running = allTeams.reduce((n, t) => n + (t.jobs?.running || 0), 0);
    return { total, healthy, running };
  }, [allTeams]);

  const jobStats = {
    total: jobsData?.total || 0,
    running: phaseCounts?.Running || 0,
    queued: phaseCounts?.Queued || 0,
    completed: phaseCounts?.Completed || 0,
    failed: phaseCounts?.Failed || 0,
  };

  // Compute aggregate stats from session data
  const aggregateStats = useMemo(() => {
    let totalCost = 0;
    let totalInputTokens = 0;
    let totalOutputTokens = 0;
    let totalCachedTokens = 0;
    let jobsWithSession = 0;

    for (const job of jobs) {
      if (job.session?.summary) {
        jobsWithSession++;
        const s = job.session.summary;
        if (s.cost) totalCost += parseFloat(s.cost) || 0;
        if (s.tokenUsage) {
          totalInputTokens += s.tokenUsage.input || 0;
          totalOutputTokens += s.tokenUsage.output || 0;
          totalCachedTokens += s.tokenUsage.cache || 0;
        }
      }
    }

    const finishedJobs = jobStats.completed + jobStats.failed;
    const successRate = finishedJobs > 0 ? Math.round((jobStats.completed / finishedJobs) * 100) : 0;

    // Bar shares across completed + running + failed (in-flight included).
    const activeTotal = jobStats.completed + jobStats.running + jobStats.failed;
    const completedPct = activeTotal > 0 ? (jobStats.completed / activeTotal) * 100 : 0;
    const runningPct = activeTotal > 0 ? (jobStats.running / activeTotal) * 100 : 0;
    const failedPct = activeTotal > 0 ? (jobStats.failed / activeTotal) * 100 : 0;

    return {
      totalCost,
      totalInputTokens,
      totalOutputTokens,
      totalCachedTokens,
      jobsWithSession,
      successRate,
      finishedJobs,
      activeTotal,
      completedPct,
      runningPct,
      failedPct,
    };
  }, [jobs, jobStats.completed, jobStats.running, jobStats.failed]);

  const statCards = [
    { label: 'Total', value: jobStats.total, color: 'bg-slate-50 border-slate-200 text-slate-700', accent: 'text-slate-900' },
    { label: 'Running', value: jobStats.running, color: runningStatCardClasses.color, accent: runningStatCardClasses.accent },
    { label: 'Queued', value: jobStats.queued, color: 'bg-amber-50/80 border-amber-200 text-amber-700', accent: 'text-amber-900' },
    { label: 'Completed', value: jobStats.completed, color: 'bg-emerald-50/80 border-emerald-200 text-emerald-700', accent: 'text-emerald-900' },
    { label: 'Failed', value: jobStats.failed, color: 'bg-red-50/80 border-red-200 text-red-700', accent: 'text-red-900' },
  ];

  const isLoading = jobsLoading || agentsLoading || phaseCountsLoading;

  return (
    <div className="space-y-8 animate-fade-in">
      <div className="flex items-center justify-between gap-3">
        <div>
          <h1 className="font-display text-2xl font-bold text-stone-900 tracking-tight">Dashboard</h1>
          <p className="text-sm text-stone-500 mt-1">Overview of your AI agent jobs</p>
        </div>
        <Link
          to="/jobs/create"
          className="inline-flex items-center gap-2 px-4 py-2.5 text-sm font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 transition-colors shadow-sm"
        >
          <svg className="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
            <path d="M12 5v14M5 12h14" strokeLinecap="round" />
          </svg>
          New Job
        </Link>
      </div>

      {/* Stats */}
      <div className="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-5 gap-3">
        {statCards.map((stat) => (
          <div
            key={stat.label}
            className={`rounded-xl p-4 border ${stat.color} transition-all hover:shadow-card`}
          >
            <p className="text-xs font-medium uppercase tracking-wider opacity-70">{stat.label}</p>
            <p className={`text-2xl font-display font-bold mt-1 ${stat.accent}`}>
              {isLoading ? '-' : stat.value}
            </p>
          </div>
        ))}
      </div>

      {/* Teams Summary */}
      {!teamsLoading && allTeams.length > 0 && (
        <Link
          to="/teams"
          className="block bg-white rounded-xl border-0 shadow-card p-4 hover:shadow-md transition-all focus:outline-none focus:ring-2 focus:ring-primary-500"
        >
          <div className="flex items-center justify-between gap-3">
            <div className="flex items-center gap-2">
              <span
                className={`inline-block w-2.5 h-2.5 rounded-full ${teamsSummary.healthy === teamsSummary.total ? 'bg-emerald-500' : 'bg-amber-500'}`}
                title={teamsSummary.healthy === teamsSummary.total ? 'All teams ready' : 'Some teams not ready'}
              />
              <p className="text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider">Teams</p>
            </div>
            <span className="text-xs text-stone-500 hover:text-primary-600 transition-colors font-medium">View all</span>
          </div>
          <div className="mt-2 flex items-end gap-x-6 gap-y-1">
            <div>
              <p className="text-2xl font-display font-bold text-stone-900">{teamsSummary.total}</p>
              <p className="text-xs text-stone-400">teams</p>
            </div>
            <div>
              <p className={`text-2xl font-display font-bold ${teamsSummary.healthy === teamsSummary.total ? 'text-emerald-600' : 'text-amber-600'}`}>
                {teamsSummary.healthy}
              </p>
              <p className="text-xs text-stone-400">ready</p>
            </div>
            <div>
              <p className={`text-2xl font-display font-bold ${runningNumberClass}`}>{teamsSummary.running}</p>
              <p className="text-xs text-stone-400">running jobs</p>
            </div>
          </div>
        </Link>
      )}

      {/* Activity Overview */}
      {!isLoading && (
        <div className={`grid grid-cols-1 ${aggregateStats.totalCost > 0 ? 'sm:grid-cols-3' : 'sm:grid-cols-2'} gap-3`}>
          {/* Success Rate */}
          <div className="bg-white rounded-xl border-0 shadow-card p-4">
            <p className="text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider">Success Rate</p>
            <div className="mt-2 flex items-end gap-2">
              <span className="text-2xl font-display font-bold text-stone-900">
                {aggregateStats.finishedJobs > 0 ? `${aggregateStats.successRate}%` : '-'}
              </span>
              {aggregateStats.finishedJobs > 0 && (
                <span className="text-xs text-stone-400 mb-0.5">{aggregateStats.finishedJobs} finished</span>
              )}
            </div>
            <div className="mt-2 h-1.5 bg-stone-100 rounded-full overflow-hidden flex">
              <div
                className={`${successRateColors.completed} rounded-full transition-all duration-500`}
                style={{ width: `${aggregateStats.completedPct}%` }}
              />
              <div
                className={`${successRateColors.running} transition-all duration-500`}
                style={{ width: `${aggregateStats.runningPct}%` }}
              />
              <div
                className={`${successRateColors.failed} rounded-full transition-all duration-500`}
                style={{ width: `${aggregateStats.failedPct}%` }}
              />
            </div>
            <div className="mt-2 flex flex-wrap gap-x-3 gap-y-1">
              <span className="inline-flex items-center gap-1.5 text-[11px] text-stone-500">
                <span className={`inline-block w-2 h-2 rounded-full ${successRateColors.completed}`} />
                {jobStats.completed} completed
              </span>
              <span className="inline-flex items-center gap-1.5 text-[11px] text-stone-500">
                <span className={`inline-block w-2 h-2 rounded-full ${successRateColors.running}`} />
                {jobStats.running} running
              </span>
              <span className="inline-flex items-center gap-1.5 text-[11px] text-stone-500">
                <span className={`inline-block w-2 h-2 rounded-full ${successRateColors.failed}`} />
                {jobStats.failed} failed
              </span>
            </div>
          </div>

          {/* Total Cost - only shown when > 0 */}
          {jobStats.total > 0 && aggregateStats.totalCost > 0 && (
            <div className="bg-white rounded-xl border-0 shadow-card p-4">
              <p className="text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider">Total Cost</p>
              <div className="mt-2">
                <span className="text-2xl font-display font-bold text-stone-900 font-mono">
                  {formatCost(aggregateStats.totalCost.toString())}
                </span>
              </div>
              {aggregateStats.jobsWithSession > 0 && (
                <p className="text-xs text-stone-400 mt-1">across {aggregateStats.jobsWithSession} jobs</p>
              )}
            </div>
          )}

          {/* Total Tokens - horizontal stacked bar, always visible (including empty state) */}
          {(() => {
            const inputTok = aggregateStats.totalInputTokens;
            const cachedTok = aggregateStats.totalCachedTokens;
            const outputTok = aggregateStats.totalOutputTokens;
            const totalTok = inputTok + cachedTok + outputTok;
            const pct = (n: number) => (totalTok > 0 ? Math.round((n / totalTok) * 100) : 0);
            const segments = [
              {
                key: 'input',
                label: 'Input',
                value: inputTok,
                percent: pct(inputTok),
                barClass: 'bg-sky-600 dark:bg-sky-500',
              },
              {
                key: 'cached',
                label: 'Cached',
                value: cachedTok,
                percent: pct(cachedTok),
                barClass: 'bg-amber-500 dark:bg-amber-400',
              },
              {
                key: 'output',
                label: 'Output',
                value: outputTok,
                percent: pct(outputTok),
                barClass: 'bg-emerald-600 dark:bg-emerald-500',
              },
            ];
            return (
              <div className="bg-white rounded-xl border-0 shadow-card p-4">
                <div className="flex items-baseline justify-between gap-2">
                  <p className="text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider">
                    Total Tokens
                  </p>
                  <span className="text-lg font-display font-bold text-stone-900 font-mono">
                    {totalTok > 0 ? formatTokens(totalTok) : '0'}
                  </span>
                </div>
                <div
                  role="img"
                  aria-label={`Total tokens: ${totalTok > 0 ? formatTokens(totalTok) : '0'} (Input ${pct(inputTok)}%, Cached ${pct(cachedTok)}%, Output ${pct(outputTok)}%)`}
                  className="mt-3 h-2.5 w-full bg-stone-100 rounded-full overflow-hidden flex"
                >
                  {totalTok > 0 &&
                    segments.map((seg) =>
                      seg.value > 0 ? (
                        <div
                          key={seg.key}
                          className={`${seg.barClass} h-full transition-all duration-500`}
                          style={{ width: `${(seg.value / totalTok) * 100}%` }}
                          title={`${seg.label}: ${formatTokens(seg.value)} (${seg.percent}%)`}
                        />
                      ) : null,
                    )}
                </div>
                <div className="mt-2.5 flex flex-wrap gap-x-4 gap-y-1">
                  {segments.map((seg) => (
                    <span
                      key={seg.key}
                      className="inline-flex items-center gap-1.5 text-[11px] text-stone-500"
                    >
                      <span className={`inline-block w-2 h-2 rounded-full ${seg.barClass}`} />
                      <span>{seg.label}</span>
                      <span className="font-mono text-stone-700">
                        {seg.value > 0 ? formatTokens(seg.value) : '0'}
                      </span>
                      <span className="text-stone-400">({seg.percent}%)</span>
                    </span>
                  ))}
                </div>
              </div>
            );
          })()}
        </div>
      )}

      <div className="grid grid-cols-1 lg:grid-cols-3 gap-6">
        {/* Recent Jobs */}
        <div className="lg:col-span-2 bg-white rounded-xl border-0 overflow-hidden shadow-card">
          <div className="px-5 py-4 border-b border-stone-100 flex items-center justify-between gap-3">
            <h2 className="font-display text-sm font-semibold text-stone-900">Recent Jobs</h2>
            <Link to="/jobs" className="text-xs text-stone-500 hover:text-primary-600 transition-colors font-medium">
              View all
            </Link>
          </div>
          {isLoading ? (
            <div className="divide-y divide-stone-100">
              {Array.from({ length: 5 }).map((_, i) => (
                <div key={i} className="px-5 py-3.5 flex items-center space-x-4">
                  <div className="animate-pulse bg-stone-100 rounded h-4 w-32" />
                  <div className="animate-pulse bg-stone-100 rounded-full h-5 w-16" />
                  <div className="animate-pulse bg-stone-100 rounded h-4 w-20 ml-auto" />
                </div>
              ))}
            </div>
          ) : jobs.length === 0 ? (
            <div className="px-5 py-10 text-center">
              <div className="inline-flex items-center justify-center w-10 h-10 rounded-xl bg-stone-100 mb-3">
                <svg className="w-5 h-5 text-stone-400" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round">
                  <path d="M9 5H7a2 2 0 0 0-2 2v12a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V7a2 2 0 0 0-2-2h-2" />
                  <rect x="9" y="3" width="6" height="4" rx="1" />
                  <path d="M9 14l2 2 4-4" />
                </svg>
              </div>
              <p className="text-sm font-medium text-stone-700">No jobs yet</p>
              <p className="text-xs text-stone-400 mt-1 max-w-xs mx-auto">Create a job to start running AI agent workflows in your cluster.</p>
              <Link to="/jobs/create" className="inline-flex items-center gap-1.5 mt-3 text-sm text-primary-600 hover:text-primary-700 font-medium">
                <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
                  <path d="M12 5v14M5 12h14" strokeLinecap="round" />
                </svg>
                Create your first job
              </Link>
            </div>
          ) : (
            <ul className="divide-y divide-stone-100">
              {jobs.slice(0, 8).map((job) => (
                <li key={`${job.namespace}/${job.name}`}>
                  <Link
                    to={`/jobs/${job.namespace}/${job.name}`}
                    className="block px-5 py-3 hover:bg-stone-50/80 transition-colors"
                  >
                    <div className="flex items-start sm:items-center justify-between gap-3">
                      <div className="min-w-0 flex-1">
                        <p className="text-sm font-medium text-stone-800 break-words sm:truncate">
                          <DisplayName name={job.name} displayName={job.displayName} />
                        </p>
                        <p className="text-xs text-stone-400 mt-0.5">{job.namespace}</p>
                      </div>
                      <div className="flex items-center gap-3 shrink-0">
                        <StatusBadge phase={job.phase || 'Pending'} />
                        <span className="text-[11px] text-stone-400 whitespace-nowrap">
                          <TimeAgo date={job.createdAt} />
                        </span>
                      </div>
                    </div>
                  </Link>
                </li>
              ))}
            </ul>
          )}
        </div>

        {/* Agents */}
        <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
          <div className="px-5 py-4 border-b border-stone-100 flex items-center justify-between gap-3">
            <h2 className="font-display text-sm font-semibold text-stone-900">Agents</h2>
            <Link to="/agents" className="text-xs text-stone-500 hover:text-primary-600 transition-colors font-medium">
              View all
            </Link>
          </div>
          {agentsLoading ? (
            <div className="px-5 py-8 text-center text-stone-400 text-sm">Loading...</div>
          ) : agents.length === 0 ? (
            <div className="px-5 py-10 text-center">
              <div className="inline-flex items-center justify-center w-10 h-10 rounded-xl bg-stone-100 mb-3">
                <svg className="w-5 h-5 text-stone-400" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round">
                  <rect x="5" y="11" width="14" height="10" rx="2" />
                  <circle cx="9" cy="16" r="1" />
                  <circle cx="15" cy="16" r="1" />
                  <path d="M9 7L9 4M15 7L15 4M12 7L12 2" />
                </svg>
              </div>
              <p className="text-sm font-medium text-stone-700">No agents configured</p>
              <p className="text-xs text-stone-400 mt-1">Agents execute your AI jobs. Set up an agent to get started.</p>
              <Link to="/agents/create" className="inline-flex items-center gap-1.5 mt-3 text-sm text-primary-600 hover:text-primary-700 font-medium">
                <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
                  <path d="M12 5v14M5 12h14" strokeLinecap="round" />
                </svg>
                Create Agent
              </Link>
            </div>
          ) : (
            <ul className="divide-y divide-stone-100">
              {agents.map((agent) => (
                <li key={`${agent.namespace}/${agent.name}`}>
                  <Link
                    to={`/agents/${agent.namespace}/${agent.name}`}
                    className="block px-5 py-3 hover:bg-stone-50/80 transition-colors"
                  >
                    <div className="flex items-start sm:items-center justify-between gap-3">
                      <div className="min-w-0 flex-1">
                        <p className="text-sm font-medium text-stone-800 break-words sm:truncate">
                          {agent.name}
                        </p>
                        <p className="text-xs text-stone-400 mt-0.5">{agent.namespace}</p>
                      </div>
                      <div className="shrink-0">
                        <AgentStatusBadge
                          suspended={agent.serverStatus?.suspended}
                          ready={agent.serverStatus?.ready}
                        />
                      </div>
                    </div>
                  </Link>
                </li>
              ))}
            </ul>
          )}
        </div>
      </div>
    </div>
  );
}

export default DashboardPage;
