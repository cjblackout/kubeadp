// Copyright Contributors to the kubeadp project

import api, { type Project } from '../../api/client';
import { DisplayName } from '../../components/DisplayName';
import { ProjectIcon } from '../../components/EmptyState';
import ProjectForm from '../../components/ProjectForm';
import StatusBadge from '../../components/StatusBadge';
import { ageCol, countCol, nameLink, nsCol, useNamespacedList } from './columns';
import type { NsRow, ResourceKindSpec } from './types';

const contextCount = (p: Project) =>
  (p.spec?.repos ?? p.repos ?? []).length +
  (p.spec?.contexts?.length ?? 0) +
  (p.spec?.skills?.length ?? 0);

export const projectsKind: ResourceKindSpec<NsRow<Project>> = {
  id: 'projects',
  label: 'Project',
  noun: 'project',
  title: 'Projects',
  subtitle: 'Contexts, skills, credentials and memory shared by agents.',
  filterPlaceholder: 'Filter projects by name or description',
  defaultSort: ['name', 'asc'],
  queryKey: 'projects',
  useList: ({ namespace, isAllNamespaces, filters }) =>
    useNamespacedList(
      'projects',
      namespace,
      isAllNamespaces,
      (ns) => api.listProjects(ns),
      (res) => res.projects || [],
      (p, ns) => `${p.namespace || ns}/${p.name}`,
      (p, ns, q) =>
        p.name.toLowerCase().includes(q) ||
        (p.displayName || '').toLowerCase().includes(q) ||
        (p.description || '').toLowerCase().includes(q) ||
        ns.toLowerCase().includes(q),
      filters.name,
    ),
  columns: (_rows, isAllNamespaces) => [
    nameLink(
      (r) => `/projects/${r.namespace}/${r.item.name}`,
      (r) => <DisplayName name={r.item.name} displayName={r.item.displayName} />,
      (r) => r.item.displayName || r.item.name,
    ),
    ...nsCol<NsRow<Project>>(isAllNamespaces, (r) => r.namespace),
    {
      key: 'state',
      label: 'State',
      mobileRole: 'state',
      sortValue: (r) => (r.item.valid ? 'Valid' : 'Pending'),
      render: ({ item }) => (
        <StatusBadge phase={item.valid ? 'Valid' : 'Pending'} tone={item.valid ? 'ok' : 'warn'} />
      ),
    },
    countCol('contexts', 'Contexts', (r) => contextCount(r.item)),
    countCol('agents', 'Agents', (r) => r.item.agents?.length ?? 0),
    ageCol((r) => r.item.createdAt),
  ],
  getRowKey: (r) => `${r.namespace}/${r.item.name}`,
  getName: (r) => r.item.name,
  selection: {
    actions: [
      {
        label: 'Delete',
        done: 'deleted',
        run: (r) => api.deleteProject(r.namespace, r.item.name),
        warning: 'This action cannot be undone.',
        danger: true,
      },
    ],
  },
  editPath: (r) => `/projects/${r.namespace}/${r.item.name}/edit`,
  deleteOne: (r) => api.deleteProject(r.namespace, r.item.name),
  empty: {
    icon: <ProjectIcon />,
    title: 'No Projects',
    description: 'Contexts, skills, credentials and memory shared by agents.',
  },
  form: {
    renderCreate: ({ navigate, searchParams }) => (
      <ProjectForm
        mode="create"
        namespace={searchParams.get('namespace') || undefined}
        onSuccess={(p, ns) => navigate(`/projects/${ns}/${p.name}`)}
        onCancel={() => navigate('/projects')}
      />
    ),
    renderEdit: (r, { navigate }) => (
      <ProjectForm
        mode="edit"
        initial={r.item}
        onSuccess={(updated, ns) => navigate(`/projects/${ns}/${updated.name}`)}
        onCancel={() => navigate(`/projects/${r.item.namespace}/${r.item.name}`)}
      />
    ),
    edit: {
      fetchOne: async (ns, name) => ({ item: await api.getProject(ns!, name), namespace: ns! }),
    },
  },
};
