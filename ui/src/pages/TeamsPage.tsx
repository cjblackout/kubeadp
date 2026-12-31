import React, { useMemo } from 'react';
import { Link } from 'react-router-dom';
import { useQuery, useQueries } from '@tanstack/react-query';
import api, { Team } from '../api/client';
import { DisplayName } from '../components/DisplayName';
import StatusBadge from '../components/StatusBadge';
import { useNamespace } from '../contexts/NamespaceContext';
import { useFilterState, useSortState } from '../hooks/useFilterState';
import EmptyState, { UsersIcon } from '../components/EmptyState';
import { teamHealth } from '../utils/teamHealth';
import { type ResourceColumn } from '../components/ResourceTable';
import ResourceListPage, { namespaceColumn, ageColumn } from '../components/ResourceListPage';

interface TeamRow {
  team: Team;
  namespace: string;
}

function teamPolicyLabel(team: Team): string {
  const a2a = team.spec?.a2a;
  if (!a2a) return 'Default';
  if (a2a.enabled === false) return 'Disabled';
  return 'Enabled';
}

function TeamsPage() {
  const { namespace, isAllNamespaces } = useNamespace();
  const [filters] = useFilterState();
  const [sort, toggleSort] = useSortState('name', 'asc');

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

  const allTeams: TeamRow[] = [];
  const seenTeams = new Set<string>();
  const pushTeam = (team: Team, ns: string) => {
    const itemNs = team.namespace || ns;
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

  const filtered = allTeams.filter((t) => {
    const q = filters.name.toLowerCase();
    if (!q) return true;
    return (
      t.team.group.toLowerCase().includes(q) ||
      (t.team.displayName || '').toLowerCase().includes(q) ||
      t.namespace.toLowerCase().includes(q)
    );
  });

  const columns = useMemo<ResourceColumn<TeamRow>[]>(() => {
    const cols: ResourceColumn<TeamRow>[] = [
      {
        key: 'name',
        label: 'Name',
        mobileRole: 'name',
        sortValue: (r) => r.team.displayName || r.team.group,
        render: ({ team, namespace: ns }) => (
          <div className="min-w-0">
            <Link
              to={`/teams/${ns}/${team.group}`}
              className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors"
            >
              <DisplayName name={team.group} displayName={team.displayName} />
            </Link>
          </div>
        ),
      },
    ];
    if (isAllNamespaces) cols.push(namespaceColumn((r) => r.namespace));
    cols.push(
      {
        key: 'state',
        label: 'State',
        mobileRole: 'state',
        sortValue: (r) => teamHealth(r.team).status,
        render: ({ team }) => {
          const health = teamHealth(team);
          return <StatusBadge phase={health.status} tone={health.tone} />;
        },
      },
      {
        key: 'members',
        label: 'Members',
        mobileLabel: 'Members',
        align: 'right',
        sortValue: (r) => r.team.members.length,
        render: ({ team }) => <span className="text-xs font-mono text-stone-600">{team.members.length}</span>,
      },
      {
        key: 'sessionHosts',
        label: 'Session Hosts',
        hideBelow: 'md',
        mobileLabel: 'Sessions',
        align: 'right',
        sortValue: (r) => r.team.members.filter((m) => m.hosts?.includes('sessions')).length,
        render: ({ team }) => (
          <span className="text-xs font-mono text-stone-600">
            {team.members.filter((m) => m.hosts?.includes('sessions')).length}
          </span>
        ),
      },
      {
        key: 'policy',
        label: 'Policy',
        hideBelow: 'lg',
        mobileRole: 'hidden',
        sortValue: (r) => teamPolicyLabel(r.team),
        render: ({ team }) => <span className="text-xs text-stone-600">{teamPolicyLabel(team)}</span>,
      },
      ageColumn((r) => r.team.createdAt),
    );
    return cols;
  }, [isAllNamespaces]);

  return (
    <ResourceListPage
      title="Teams"
      description="Groups of cooperating agents."
      createItems={[{ label: 'Team', to: '/teams/create' }]}
      filterProps={{ placeholder: 'Filter teams by name or namespace' }}
      rows={filtered}
      columns={columns}
      getRowKey={(r) => `${r.namespace}/${r.team.group}`}
      isLoading={isLoading}
      error={error as Error | null}
      errorTitle="Error loading teams"
      onRetry={() => (isAllNamespaces ? namespacesQuery.refetch() : singleQuery.refetch())}
      sortKey={sort.key}
      sortOrder={sort.order}
      onSort={toggleSort}
      ariaLabel="Teams"
      emptyState={
        <EmptyState
          icon={<UsersIcon />}
          title="No Teams"
          description="Groups of cooperating agents."
        />
      }
      editPath={(r) => `/teams/${r.namespace}/${r.team.group}/edit`}
      deleteConfig={{
        title: 'Delete Team',
        label: (r) => r.team.group,
        onDelete: (r) => api.deleteTeam(r.namespace, r.team.group),
        invalidateKeys: [['teams']],
      }}
    />
  );
}

export default TeamsPage;
