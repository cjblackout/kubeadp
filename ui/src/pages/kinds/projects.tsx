// Copyright Contributors to the kubeadp project

import api, { type Project } from '../../api/client';
import { DisplayName } from '../../components/DisplayName';
import { ProjectIcon } from '../../components/EmptyState';
import ProjectForm from '../../components/ProjectForm';
import { DeleteActionIcon } from '../../components/ResourceTable';
import { ageCol, countCol, nameCol, nsCol, stateCol } from './columns';
import type { NsRow, ResourceKindSpec } from './types';

const contextCount = (p: Project) =>
  (p.spec?.repos ?? p.repos ?? []).length + (p.spec?.contexts?.length ?? 0) + (p.spec?.skills?.length ?? 0);

export const projectsKind: ResourceKindSpec<NsRow<Project>> = {
  id: 'projects', label: 'Project', noun: 'project', title: 'Projects', subtitle: 'Contexts, skills, credentials and memory shared by agents.',
  filterPlaceholder: 'Filter projects by name or description', defaultSort: ['name', 'asc'], queryKey: 'projects',
  source: {
    mode: 'namespaced',
    fetch: (ns) => api.listProjects(ns).then((r) => ({ items: (r.projects || []).map((item) => ({ item, namespace: item.namespace || ns })) })),
    search: (r) => [r.item.name, r.item.displayName || '', r.item.description || '', r.namespace],
  },
  columns: (_rows, isAllNamespaces) => [
    nameCol((r) => `/projects/${r.namespace}/${r.item.name}`, (r) => <DisplayName name={r.item.name} displayName={r.item.displayName} />, (r) => r.item.displayName || r.item.name),
    ...nsCol<NsRow<Project>>(isAllNamespaces, (r) => r.namespace),
    stateCol((r) => ({ phase: r.item.valid ? 'Valid' : 'Pending', tone: r.item.valid ? 'ok' : 'warn' })),
    countCol('contexts', 'Contexts', (r) => contextCount(r.item)),
    countCol('agents', 'Agents', (r) => r.item.agents?.length ?? 0),
    ageCol((r) => r.item.createdAt),
  ],
  getRowKey: (r) => `${r.namespace}/${r.item.name}`,
  getName: (r) => r.item.name,
  editPath: (r) => `/projects/${r.namespace}/${r.item.name}/edit`,
  actions: [
    { id: 'delete', label: 'Delete', done: 'deleted', icon: <DeleteActionIcon />, variant: 'danger', run: (r) => api.deleteProject(r.namespace, r.item.name), confirm: {}, batch: { warning: 'This action cannot be undone.' } },
  ],
  empty: { icon: <ProjectIcon />, title: 'No Projects', description: 'Contexts, skills, credentials and memory shared by agents.' },
  form: {
    renderCreate: ({ navigate, searchParams }) => <ProjectForm mode="create" namespace={searchParams.get('namespace') || undefined} onSuccess={(p, ns) => navigate(`/projects/${ns}/${p.name}`)} onCancel={() => navigate('/projects')} />,
    renderEdit: (r, { navigate }) => <ProjectForm mode="edit" initial={r.item} onSuccess={(u, ns) => navigate(`/projects/${ns}/${u.name}`)} onCancel={() => navigate(`/projects/${r.item.namespace}/${r.item.name}`)} />,
    edit: { fetchOne: async (ns, name) => ({ item: await api.getProject(ns!, name), namespace: ns! }) },
  },
};
