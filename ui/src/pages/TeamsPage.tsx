import React, { useState } from 'react';
import { Link } from 'react-router-dom';
import { useQuery, useQueries } from '@tanstack/react-query';
import api, { Team } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import EmptyState from '../components/EmptyState';
import { teamHealth } from '../utils/teamHealth';
import ResourceFilter from '../components/ResourceFilter';
import { TableSkeleton } from '../components/Skeleton';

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

function TeamCard({ team, namespace }: { team: Team; namespace: string }) {
  const members = team.members.length;
  const orchestrators = team.members.filter((m) => m.role === 'orchestrator').length;
  const health = teamHealth(team);

  return (
    <Link
      to={`/teams/${namespace}/${team.group}`}
      className="block bg-white dark:bg-stone-900 rounded-xl shadow-card hover:shadow-md transition-all p-5 border border-stone-100 dark:border-stone-800 focus:outline-none focus:ring-2 focus:ring-primary-500"
    >
      <div className="flex items-center justify-between gap-2 mb-2">
        <div className="flex items-center gap-2 min-w-0">
          <span className={`inline-block w-2.5 h-2.5 rounded-full shrink-0 ${health.dotClass}`} />
          <h3 className="font-display text-base font-semibold text-stone-900 dark:text-stone-100 truncate">
            {team.displayName || team.group}
          </h3>
        </div>
        {team.suspend && (
          <span className="px-2 py-0.5 rounded-full text-xs font-medium bg-amber-100 dark:bg-amber-900/30 text-amber-700 dark:text-amber-300 shrink-0">
            Suspended
          </span>
        )}
      </div>

      {team.displayName && team.displayName !== team.group && (
        <p className="text-xs font-mono text-stone-400 dark:text-stone-500 mb-2">{team.group}</p>
      )}
      {team.description && (
        <p className="text-sm text-stone-500 dark:text-stone-400 line-clamp-2 mb-3">
          {team.description}
        </p>
      )}

      <div className="grid grid-cols-2 gap-x-4 gap-y-2 text-sm">
        <div className="flex items-center justify-between">
          <span className="text-stone-500 dark:text-stone-400">Members</span>
          <span className="font-medium text-stone-800 dark:text-stone-200">{members}</span>
        </div>
        <div className="flex items-center justify-between">
          <span className="text-stone-500 dark:text-stone-400">Orchestrators</span>
          <span className="font-medium text-stone-800 dark:text-stone-200">{orchestrators}</span>
        </div>
        <div className="flex items-center justify-between">
          <span className="text-stone-500 dark:text-stone-400">Running</span>
          <span className="font-medium text-stone-800 dark:text-stone-200">{team.jobs.running}</span>
        </div>
        <div className="flex items-center justify-between">
          <span className="text-stone-500 dark:text-stone-400">Queued</span>
          <span className="font-medium text-stone-800 dark:text-stone-200">{team.jobs.queued}</span>
        </div>
        <div className="flex items-center justify-between">
          <span className="text-stone-500 dark:text-stone-400">Adopted</span>
          <span className="font-medium text-stone-800 dark:text-stone-200">{team.jobs.adopted}</span>
        </div>
        <div className="flex items-center justify-between">
          <span className="text-stone-500 dark:text-stone-400">Health</span>
          <span className={`px-2 py-0.5 rounded-full text-xs font-medium ${health.badgeClass}`}>
            {health.status}
          </span>
        </div>
      </div>
    </Link>
  );
}

function TeamsPage() {
  const { namespace, isAllNamespaces } = useNamespace();
  const [searchTerm, setSearchTerm] = useState('');

  const namespacesQuery = useQuery({
    queryKey: ['namespaces'],
    queryFn: () => api.getNamespaces(),
    enabled: isAllNamespaces,
  });

  const namespaces = namespacesQuery.data?.namespaces || [];

  const perNsQueries = useQueries({
    queries: namespaces.map((ns) => ({
      queryKey: ['teams', ns],
      queryFn: () => api.listTeams(ns, { limit: 100 }),
    })),
  });

  const singleQuery = useQuery({
    queryKey: ['teams', namespace],
    queryFn: () => api.listTeams(namespace, { limit: 100 }),
    enabled: !isAllNamespaces,
  });

  const isLoading = isAllNamespaces
    ? namespacesQuery.isLoading || perNsQueries.some((q) => q.isLoading)
    : singleQuery.isLoading;

  const error = isAllNamespaces
    ? namespacesQuery.error || perNsQueries.find((q) => q.error)?.error || null
    : singleQuery.error;

  const allTeams: Array<{ team: Team; namespace: string }> = [];
  if (isAllNamespaces) {
    perNsQueries.forEach((q, i) => {
      (q.data?.teams || []).forEach((team) => allTeams.push({ team, namespace: namespaces[i] }));
    });
  } else {
    (singleQuery.data?.teams || []).forEach((team) => allTeams.push({ team, namespace }));
  }

  const filtered = allTeams.filter(
    (t) =>
      t.team.group.toLowerCase().includes(searchTerm.toLowerCase()) ||
      (t.team.displayName || '').toLowerCase().includes(searchTerm.toLowerCase()) ||
      t.namespace.toLowerCase().includes(searchTerm.toLowerCase())
  );

  return (
    <div className="space-y-6 animate-fade-in">
      <div className="sm:flex sm:items-center sm:justify-between gap-4 [&>a:last-child]:mt-4 sm:[&>a:last-child]:mt-0">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 dark:text-stone-100 tracking-tight">
            Teams
          </h2>
          <p className="mt-1 text-sm text-stone-500 dark:text-stone-400">
            Teams of Agents that collaborate on shared work.
          </p>
        </div>
        <Link
          to="/teams/create"
          className="inline-flex items-center gap-1.5 px-4 py-2.5 text-sm font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 transition-colors shadow-sm"
        >
          <svg className="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
            <path d="M12 5v14M5 12h14" strokeLinecap="round" />
          </svg>
          Create Team
        </Link>
      </div>

      <ResourceFilter
        filters={{ name: searchTerm, labelSelector: '' }}
        onFilterChange={(f) => setSearchTerm(f.name)}
        placeholder="Filter teams by name or namespace..."
      />

      {isLoading ? (
        <div className="bg-white dark:bg-stone-900 rounded-xl border-0 overflow-hidden shadow-card">
          <TableSkeleton rows={4} cols={4} />
        </div>
      ) : error ? (
        <div className="bg-red-50 dark:bg-red-900/20 border border-red-200 dark:border-red-800 rounded-xl p-5">
          <p className="text-red-700 dark:text-red-300 text-sm">
            Error loading teams: {(error as Error).message}
          </p>
        </div>
      ) : filtered.length === 0 ? (
        <EmptyState
          icon={<UsersIcon />}
          title="No Teams"
          description="Create a team or assign the same team name to Agents to group them together."
        />
      ) : (
        <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
          {filtered.map(({ team, namespace: ns }) => (
            <TeamCard key={`${ns}/${team.group}`} team={team} namespace={ns} />
          ))}
        </div>
      )}
    </div>
  );
}

export default TeamsPage;
