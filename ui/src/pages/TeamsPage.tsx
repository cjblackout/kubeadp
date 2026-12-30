import { DisplayName } from '../components/DisplayName';
import React, { useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useQuery, useQueries, useQueryClient } from '@tanstack/react-query';
import api, { namespacesError, Team } from '../api/client';
import StatusBadge from '../components/StatusBadge';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { useFilterState, useSortState } from '../hooks/useFilterState';
import EmptyState from '../components/EmptyState';
import { teamHealth } from '../utils/teamHealth';
import ResourceFilter from '../components/ResourceFilter';
import TimeAgo from '../components/TimeAgo';
import { useBatchSelection } from '../components/BatchSelection';
import ConfirmDialog from '../components/ConfirmDialog';
import ResourceTable, {
  ResourceColumn,
  RowActionButton,
  RowActionLink,
  EditActionIcon,
  DeleteActionIcon,
} from '../components/ResourceTable';
import CreateButton from '../components/CreateButton';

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
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [filters] = useFilterState();
  const [sort, toggleSort] = useSortState('name', 'asc');
  const [deleteTarget, setDeleteTarget] = useState<TeamRow | null>(null);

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
    ? namespacesQuery.error || namespacesError(perNsQueries)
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
    if (isAllNamespaces) {
      cols.push({
        key: 'namespace',
        label: 'Namespace',
        mobileLabel: 'Namespace',
        sortValue: (r) => r.namespace,
        render: (r) => <span className="text-stone-500 text-xs font-mono">{r.namespace}</span>,
      });
    }
    cols.push(
      {
        key: 'state',
        label: 'State',
        mobileRole: 'state',
        sortValue: (r) => teamHealth(r.team).status,
        render: ({ team }) => {
          const health = teamHealth(team);
          return (
            <StatusBadge phase={health.status} tone={health.tone} />
          );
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
        render: ({ team }) => (
          <span className="text-xs text-stone-600">{teamPolicyLabel(team)}</span>
        ),
      },
      {
        key: 'age',
        label: 'Age',
        mobileLabel: 'Age',
        sortValue: (r) => (r.team.createdAt ? new Date(r.team.createdAt).getTime() : 0),
        render: ({ team }) => (
          <span className="text-xs text-stone-500">
            {team.createdAt ? <TimeAgo age date={team.createdAt} /> : '—'}
          </span>
        ),
      }
    );
    return cols;
  }, [isAllNamespaces]);

  const selection = useBatchSelection({
    noun: 'team',
    rows: filtered,
    keyOf: (r) => `${r.namespace}/${r.team.group}`,
    nameOf: (r) => r.team.group,
    actions: [
      {
        label: 'Delete',
        done: 'deleted',
        run: (r) => api.deleteTeam(r.namespace, r.team.group),
        warning: 'This action cannot be undone.',
        danger: true,
      },
    ],
    view: JSON.stringify([isAllNamespaces, namespace, filters]),
    onDone: () => queryClient.invalidateQueries({ queryKey: ['teams'] }),
  });

  const handleDelete = async () => {
    if (!deleteTarget) return;
    try {
      await api.deleteTeam(deleteTarget.namespace, deleteTarget.team.group);
      addToast(`Team "${deleteTarget.team.group}" deleted`, 'success');
      queryClient.invalidateQueries({ queryKey: ['teams'] });
    } catch (err) {
      addToast(`Failed to delete team: ${(err as Error).message}`, 'error');
    } finally {
      setDeleteTarget(null);
    }
  };

  return (
    <div className="animate-fade-in">
      <div className="sm:flex sm:items-center sm:justify-between gap-4 mb-6">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">
            Teams
          </h2>
          <p className="mt-1 text-sm text-stone-500">
            Groups of cooperating agents.
          </p>
        </div>
        <div className="mt-4 flex items-center gap-2 sm:mt-0">
          <CreateButton items={[{ label: 'Team', to: '/teams/create' }]} />
          {selection.toggle}
        </div>
      </div>

      <div className="mb-4">
        <ResourceFilter
          placeholder="Filter teams by name or namespace"
        />
      </div>

      <ResourceTable
        paged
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
        {...selection.table}
        emptyState={
          <EmptyState
            icon={<UsersIcon />}
            title="No Teams"
            description="Groups of cooperating agents."
          />
        }
        rowActions={(r) => (
          <>
            <RowActionLink to={`/teams/${r.namespace}/${r.team.group}/edit`} title={`Edit ${r.team.group}`}>
              <EditActionIcon />
            </RowActionLink>
            <RowActionButton
              variant="danger"
              title={`Delete ${r.team.group}`}
              onClick={() => setDeleteTarget(r)}
            >
              <DeleteActionIcon />
            </RowActionButton>
          </>
        )}
      />

      {selection.dialog}

      <ConfirmDialog
        open={deleteTarget !== null}
        title="Delete Team"
        message={`Are you sure you want to delete team "${deleteTarget?.team.group}"? This action cannot be undone.`}
        confirmLabel="Delete"
        variant="danger"
        onConfirm={handleDelete}
        onCancel={() => setDeleteTarget(null)}
      />
    </div>
  );
}

export default TeamsPage;
