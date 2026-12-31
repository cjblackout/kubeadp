// Copyright Contributors to the kubeadp project

import api, { type Team } from '../../api/client';
import { DisplayName } from '../../components/DisplayName';
import { TeamIcon } from '../../components/EmptyState';
import StatusBadge from '../../components/StatusBadge';
import TeamForm from '../../components/TeamForm';
import { teamHealth } from '../../utils/teamHealth';
import { ageCol, countCol, nameLink, nsCol, useNamespacedList } from './columns';
import type { NsRow, ResourceKindSpec } from './types';

function teamPolicyLabel(team: Team): string {
  const a2a = team.spec?.a2a;
  if (!a2a) return 'Default';
  return a2a.enabled === false ? 'Disabled' : 'Enabled';
}

export const teamsKind: ResourceKindSpec<NsRow<Team>> = {
  id: 'teams',
  label: 'Team',
  noun: 'team',
  title: 'Teams',
  subtitle: 'Groups of cooperating agents.',
  filterPlaceholder: 'Filter teams by name or namespace',
  defaultSort: ['name', 'asc'],
  queryKey: 'teams',
  useList: ({ namespace, isAllNamespaces, filters }) =>
    useNamespacedList(
      'teams',
      namespace,
      isAllNamespaces,
      (ns) => api.listTeams(ns, { limit: 100 }),
      (res) => res.teams || [],
      (t, ns) => `${t.namespace || ns}/${t.group}`,
      (t, ns, q) =>
        t.group.toLowerCase().includes(q) ||
        (t.displayName || '').toLowerCase().includes(q) ||
        ns.toLowerCase().includes(q),
      filters.name,
    ),
  columns: (_rows, isAllNamespaces) => [
    nameLink(
      (r) => `/teams/${r.namespace}/${r.item.group}`,
      (r) => <DisplayName name={r.item.group} displayName={r.item.displayName} />,
      (r) => r.item.displayName || r.item.group,
    ),
    ...nsCol<NsRow<Team>>(isAllNamespaces, (r) => r.namespace),
    {
      key: 'state',
      label: 'State',
      mobileRole: 'state',
      sortValue: (r) => teamHealth(r.item).status,
      render: ({ item }) => {
        const health = teamHealth(item);
        return <StatusBadge phase={health.status} tone={health.tone} />;
      },
    },
    countCol('members', 'Members', (r) => r.item.members.length),
    {
      key: 'sessionHosts',
      label: 'Session Hosts',
      hideBelow: 'md',
      mobileLabel: 'Sessions',
      align: 'right',
      sortValue: (r) => r.item.members.filter((m) => m.hosts?.includes('sessions')).length,
      render: ({ item }) => (
        <span className="text-xs font-mono text-stone-600">
          {item.members.filter((m) => m.hosts?.includes('sessions')).length}
        </span>
      ),
    },
    {
      key: 'policy',
      label: 'Policy',
      hideBelow: 'lg',
      mobileRole: 'hidden',
      sortValue: (r) => teamPolicyLabel(r.item),
      render: ({ item }) => <span className="text-xs text-stone-600">{teamPolicyLabel(item)}</span>,
    },
    ageCol((r) => r.item.createdAt),
  ],
  getRowKey: (r) => `${r.namespace}/${r.item.group}`,
  getName: (r) => r.item.group,
  selection: {
    actions: [
      {
        label: 'Delete',
        done: 'deleted',
        run: (r) => api.deleteTeam(r.namespace, r.item.group),
        warning: 'This action cannot be undone.',
        danger: true,
      },
    ],
  },
  editPath: (r) => `/teams/${r.namespace}/${r.item.group}/edit`,
  deleteOne: (r) => api.deleteTeam(r.namespace, r.item.group),
  empty: {
    icon: <TeamIcon />,
    title: 'No Teams',
    description: 'Groups of cooperating agents.',
  },
  form: {
    renderCreate: ({ navigate, searchParams }) => (
      <TeamForm
        mode="create"
        namespace={searchParams.get('namespace') || undefined}
        onSuccess={(name, ns) => navigate(`/teams/${ns}/${name}`)}
        onCancel={() => navigate('/teams')}
      />
    ),
    renderEdit: (r, { navigate, namespace, name }) => (
      <TeamForm
        mode="edit"
        initial={r.item}
        namespace={namespace}
        onSuccess={(teamName, ns) => navigate(`/teams/${ns}/${teamName}`)}
        onCancel={() => navigate(`/teams/${namespace}/${name}`)}
      />
    ),
    edit: {
      paramName: 'group',
      fetchOne: async (ns, group) => ({ item: await api.getTeam(ns!, group), namespace: ns! }),
    },
  },
};
