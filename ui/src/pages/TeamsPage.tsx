import React, { useState } from 'react';
import { Link } from 'react-router-dom';
import { useQuery, useQueries } from '@tanstack/react-query';
import api, { Team } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import EmptyState from '../components/EmptyState';
import { TableSkeleton } from '../components/Skeleton';

const UsersIcon = () => (
  <svg className="w-7 h-7 text-stone-400" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round">
    <path d="M17 21v-2a4 4 0 0 0-4-4H5a4 4 0 0 0-4 4v2" />
    <circle cx="9" cy="7" r="4" />
    <path d="M23 21v-2a4 4 0 0 0-3-3.87M16 3.13a4 4 0 0 1 0 7.75" />
  </svg>
);

function HealthDot({ valid }: { valid: boolean }) {
  return (
    <span
      className={`inline-block w-2.5 h-2.5 rounded-full ${valid ? 'bg-emerald-500' : 'bg-amber-500'}`}
      title={valid ? 'All members ready' : 'Some members not ready'}
    />
  );
}

function TeamCard({ team, namespace }: { team: Team; namespace: string }) {
  const members = team.members.length;
  const orchestrators = team.members.filter((m) => m.role === 'orchestrator').length;
  return (
    <Link
      to={`/teams/${namespace}/${team.group}`}
      className="block bg-white rounded-xl shadow-card hover:shadow-md transition-all p-5 focus:outline-none focus:ring-2 focus:ring-primary-500"
    >
      <div className="flex items-center gap-2 mb-3">
        <HealthDot valid={team.valid} />
        <h3 className="font-display text-base font-semibold text-stone-900">{team.group}</h3>
      </div>
      <div className="grid grid-cols-2 gap-x-4 gap-y-2 text-sm">
        <div className="flex items-center justify-between">
          <span className="text-stone-500">Members</span>
          <span className="font-medium text-stone-800">{members}</span>
        </div>
        <div className="flex items-center justify-between">
          <span className="text-stone-500">Orchestrators</span>
          <span className="font-medium text-stone-800">{orchestrators}</span>
        </div>
        <div className="flex items-center justify-between">
          <span className="text-stone-500">Running</span>
          <span className="font-medium text-stone-800">{team.jobs.running}</span>
        </div>
        <div className="flex items-center justify-between">
          <span className="text-stone-500">Queued</span>
          <span className="font-medium text-stone-800">{team.jobs.queued}</span>
        </div>
        <div className="flex items-center justify-between">
          <span className="text-stone-500">Adopted</span>
          <span className="font-medium text-stone-800">{team.jobs.adopted}</span>
        </div>
        <div className="flex items-center justify-between">
          <span className="text-stone-500">Health</span>
          <span className={`font-medium ${team.valid ? 'text-emerald-600' : 'text-amber-600'}`}>
            {team.valid ? 'Ready' : 'Not Ready'}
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

  const error = isAllNamespaces ? namespacesQuery.error || null : singleQuery.error;

  let allTeams: Array<{ team: Team; namespace: string }> = [];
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
      t.namespace.toLowerCase().includes(searchTerm.toLowerCase())
  );

  return (
    <div className="space-y-6 animate-fade-in">
      <div>
        <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">Teams</h2>
        <p className="mt-1 text-sm text-stone-500">
          Groups of Agents that share a peer group, an orchestrator and its workers, and their jobs
        </p>
      </div>

      <div className="flex items-center gap-3">
        <input
          type="text"
          value={searchTerm}
          onChange={(e) => setSearchTerm(e.target.value)}
          placeholder="Filter teams by name or namespace..."
          className="block w-64 px-3 py-2 rounded-lg border border-stone-200 text-sm placeholder:text-stone-300 focus:border-primary-500 focus:ring-primary-500 bg-white"
        />
      </div>

      {isLoading ? (
        <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
          <TableSkeleton rows={4} cols={4} />
        </div>
      ) : error ? (
        <div className="bg-red-50 border border-red-200 rounded-xl p-5">
          <p className="text-red-700 text-sm">Error loading teams: {(error as Error).message}</p>
        </div>
      ) : filtered.length === 0 ? (
        <EmptyState
          icon={<UsersIcon />}
          title="No teams yet"
          description="A team is the Agents of a namespace that share the same spec.peerGroup — typically one orchestrator and its workers, authenticating under one shared Secret — so set peerGroup on your Agents to form one."
        >
          <p className="mt-4 text-sm">
            <a
              href="/docs/features/agent-roles"
              className="text-primary-600 hover:text-primary-700 hover:underline focus:outline-none focus:ring-2 focus:ring-primary-500 rounded"
            >
              Read about agent roles and teams
            </a>
          </p>
        </EmptyState>
      ) : (
        <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
          {filtered.map(({ team, namespace }) => (
            <TeamCard key={`${namespace}/${team.group}`} team={team} namespace={namespace} />
          ))}
        </div>
      )}
    </div>
  );
}

export default TeamsPage;
