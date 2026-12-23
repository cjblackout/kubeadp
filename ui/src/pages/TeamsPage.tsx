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
      className="block bg-white rounded-xl border-0 overflow-hidden shadow-card hover:shadow-card-hover transition-all p-5 group focus:outline-none focus:ring-2 focus:ring-primary-500"
    >
      <div className="flex items-start justify-between gap-2">
        <div className="flex items-start gap-2 min-w-0">
          <span className={`inline-block w-2 h-2 mt-1.5 rounded-full shrink-0 ${health.dotClass}`} />
          <h3 className="text-sm font-semibold text-stone-800 group-hover:text-stone-900 break-words sm:truncate">
            {team.displayName || team.group}
          </h3>
        </div>
        {team.suspend && (
          <span className="px-2 py-0.5 rounded-full text-xs font-medium whitespace-nowrap bg-amber-100 text-amber-700 shrink-0">
            Suspended
          </span>
        )}
      </div>

      {team.displayName && team.displayName !== team.group && (
        <p className="text-xs font-mono text-stone-400 mt-0.5">{team.group}</p>
      )}
      {team.description && (
        <p className="mt-2.5 text-xs text-stone-500 line-clamp-2 leading-relaxed">
          {team.description}
        </p>
      )}

      <div className="mt-4 grid grid-cols-2 gap-x-4 gap-y-1.5 text-xs">
        <div className="flex items-center justify-between">
          <span className="text-stone-400">Members</span>
          <span className="font-mono text-stone-600">{members}</span>
        </div>
        <div className="flex items-center justify-between">
          <span className="text-stone-400">Orchestrators</span>
          <span className="font-mono text-stone-600">{orchestrators}</span>
        </div>
        <div className="flex items-center justify-between">
          <span className="text-stone-400">Running</span>
          <span className="font-mono text-stone-600">{team.jobs.running}</span>
        </div>
        <div className="flex items-center justify-between">
          <span className="text-stone-400">Queued</span>
          <span className="font-mono text-stone-600">{team.jobs.queued}</span>
        </div>
        <div className="flex items-center justify-between">
          <span className="text-stone-400">Adopted</span>
          <span className="font-mono text-stone-600">{team.jobs.adopted}</span>
        </div>
        <div className="flex items-center justify-between">
          <span className="text-stone-400">Health</span>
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
  const seenTeams = new Set<string>();
  const pushTeam = (team: Team, ns: string) => {
    const itemNs = (team as { namespace?: string }).namespace || ns;
    const key = `${itemNs}/${team.group}`;
    if (seenTeams.has(key)) return;
    seenTeams.add(key);
    allTeams.push({ team, namespace: itemNs });
  };
  if (isAllNamespaces) {
    perNsQueries.forEach((q, i) => {
      (q.data?.teams || []).forEach((team) => pushTeam(team, namespaces[i]));
    });
  } else {
    (singleQuery.data?.teams || []).forEach((team) => pushTeam(team, namespace));
  }

  const filtered = allTeams.filter(
    (t) =>
      t.team.group.toLowerCase().includes(searchTerm.toLowerCase()) ||
      (t.team.displayName || '').toLowerCase().includes(searchTerm.toLowerCase()) ||
      t.namespace.toLowerCase().includes(searchTerm.toLowerCase())
  );

  return (
    <div className="animate-fade-in">
      <div className="sm:flex sm:items-center sm:justify-between gap-4 mb-6 [&>a:last-child]:mt-4 sm:[&>a:last-child]:mt-0">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">
            Teams
          </h2>
          <p className="mt-1 text-sm text-stone-500">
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

      <div className="mb-4">
        <ResourceFilter
          filters={{ name: searchTerm, labelSelector: '' }}
          onFilterChange={(f) => setSearchTerm(f.name)}
          placeholder="Filter teams by name or namespace..."
        />
      </div>

      {isLoading ? (
        <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
          <TableSkeleton rows={4} cols={4} />
        </div>
      ) : error ? (
        <div className="bg-red-50 border border-red-200 rounded-xl p-5">
          <p className="text-red-700 text-sm">
            Error loading teams: {(error as Error).message}
          </p>
        </div>
      ) : filtered.length === 0 ? (
        <div className="bg-white rounded-xl border-0 shadow-card">
          <EmptyState
            icon={<UsersIcon />}
            title="No Teams"
            description="Create a team or assign the same team name to Agents to group them together."
            action={{ label: 'Create Team', to: '/teams/create' }}
          />
        </div>
      ) : (
        <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-4">
          {filtered.map(({ team, namespace: ns }) => (
            <TeamCard key={`${ns}/${team.group}`} team={team} namespace={ns} />
          ))}
        </div>
      )}
    </div>
  );
}

export default TeamsPage;
