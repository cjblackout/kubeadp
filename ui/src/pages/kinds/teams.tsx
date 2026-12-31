// Copyright Contributors to the kubeadp project

import api, { type Team } from '../../api/client';
import { DisplayName } from '../../components/DisplayName';
import { TeamIcon } from '../../components/EmptyState';
import { DeleteActionIcon } from '../../components/ResourceTable';
import TeamForm from '../../components/TeamForm';
import { teamHealth } from '../../utils/teamHealth';
import { ageCol, countCol, nameCol, nsCol, stateCol, textCol } from './columns';
import type { NsRow, ResourceKindSpec } from './types';

const teamPolicy = (team: Team) => (!team.spec?.a2a ? 'Default' : team.spec.a2a.enabled === false ? 'Disabled' : 'Enabled');

export const teamsKind: ResourceKindSpec<NsRow<Team>> = {
  id: 'teams', label: 'Team', noun: 'team', title: 'Teams', subtitle: 'Groups of cooperating agents.',
  filterPlaceholder: 'Filter teams by name or namespace', defaultSort: ['name', 'asc'], queryKey: 'teams',
  source: {
    mode: 'namespaced',
    fetch: (ns) => api.listTeams(ns, { limit: 100 }).then((r) => ({ items: (r.teams || []).map((item) => ({ item, namespace: item.namespace || ns })) })),
    search: (r) => [r.item.group, r.item.displayName || '', r.namespace],
  },
  columns: (_rows, isAllNamespaces) => [
    nameCol((r) => `/teams/${r.namespace}/${r.item.group}`, (r) => <DisplayName name={r.item.group} displayName={r.item.displayName} />, (r) => r.item.displayName || r.item.group),
    ...nsCol<NsRow<Team>>(isAllNamespaces, (r) => r.namespace),
    stateCol((r) => { const h = teamHealth(r.item); return { phase: h.status, tone: h.tone }; }),
    countCol('members', 'Members', (r) => r.item.members.length),
    countCol('sessionHosts', 'Session Hosts', (r) => r.item.members.filter((m) => m.hosts?.includes('sessions')).length, { hideBelow: 'md', mobileLabel: 'Sessions' }),
    textCol('policy', 'Policy', (r) => teamPolicy(r.item), { hideBelow: 'lg', mobileRole: 'hidden' }),
    ageCol((r) => r.item.createdAt),
  ],
  getRowKey: (r) => `${r.namespace}/${r.item.group}`,
  getName: (r) => r.item.group,
  editPath: (r) => `/teams/${r.namespace}/${r.item.group}/edit`,
  actions: [
    { id: 'delete', label: 'Delete', done: 'deleted', icon: <DeleteActionIcon />, variant: 'danger', run: (r) => api.deleteTeam(r.namespace, r.item.group), confirm: {}, batch: { warning: 'This action cannot be undone.' } },
  ],
  empty: { icon: <TeamIcon />, title: 'No Teams', description: 'Groups of cooperating agents.' },
  form: {
    renderCreate: ({ navigate, searchParams }) => <TeamForm mode="create" namespace={searchParams.get('namespace') || undefined} onSuccess={(n, ns) => navigate(`/teams/${ns}/${n}`)} onCancel={() => navigate('/teams')} />,
    renderEdit: (r, { navigate, namespace, name }) => <TeamForm mode="edit" initial={r.item} namespace={namespace} onSuccess={(tn, ns) => navigate(`/teams/${ns}/${tn}`)} onCancel={() => navigate(`/teams/${namespace}/${name}`)} />,
    edit: { paramName: 'group', fetchOne: async (ns, group) => ({ item: await api.getTeam(ns!, group), namespace: ns! }) },
  },
};
