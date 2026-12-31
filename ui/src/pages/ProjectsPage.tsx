import React, { useMemo } from 'react';
import { Link } from 'react-router-dom';
import { useQuery, useQueries } from '@tanstack/react-query';
import api, { Project } from '../api/client';
import { DisplayName } from '../components/DisplayName';
import StatusBadge from '../components/StatusBadge';
import { useNamespace } from '../contexts/NamespaceContext';
import { useFilterState, useSortState } from '../hooks/useFilterState';
import EmptyState, { FolderIcon } from '../components/EmptyState';
import { type ResourceColumn } from '../components/ResourceTable';
import ResourceListPage, { namespaceColumn, ageColumn } from '../components/ResourceListPage';

const contextCount = (p: Project) => (p.spec?.repos ?? p.repos ?? []).length + (p.spec?.contexts?.length ?? 0) + (p.spec?.skills?.length ?? 0);

interface ProjectRow {
  project: Project;
  namespace: string;
}

export const ProjectsPage: React.FC = () => {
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
      queryKey: ['projects', ns],
      queryFn: () => api.listProjects(ns),
    })),
  });

  const singleQuery = useQuery({
    queryKey: ['projects', namespace],
    queryFn: () => api.listProjects(namespace),
    enabled: !isAllNamespaces,
  });

  const isLoading = isAllNamespaces
    ? namespacesQuery.isLoading || perNsQueries.some((q) => q.isLoading)
    : singleQuery.isLoading;

  const error = isAllNamespaces
    ? namespacesQuery.error || perNsQueries.find((q) => q.error)?.error || null
    : singleQuery.error;

  const allProjects: ProjectRow[] = [];
  const seenProjects = new Set<string>();
  const pushProject = (project: Project, ns: string) => {
    const itemNs = project.namespace || ns;
    const key = `${itemNs}/${project.name}`;
    if (seenProjects.has(key)) return;
    seenProjects.add(key);
    allProjects.push({ project, namespace: itemNs });
  };
  if (isAllNamespaces) {
    perNsQueries.forEach((q, i) => {
      (q.data?.projects || []).forEach((project) => pushProject(project, namespaces[i]));
    });
  } else {
    (singleQuery.data?.projects || []).forEach((project) => pushProject(project, namespace));
  }

  const filtered = allProjects.filter(({ project, namespace: ns }) => {
    const q = filters.name.toLowerCase();
    if (!q) return true;
    return (
      project.name.toLowerCase().includes(q) ||
      (project.displayName || '').toLowerCase().includes(q) ||
      (project.description || '').toLowerCase().includes(q) ||
      ns.toLowerCase().includes(q)
    );
  });

  const columns = useMemo<ResourceColumn<ProjectRow>[]>(() => {
    const cols: ResourceColumn<ProjectRow>[] = [
      {
        key: 'name',
        label: 'Name',
        mobileRole: 'name',
        sortValue: (r) => r.project.displayName || r.project.name,
        render: ({ project, namespace: ns }) => (
          <div className="min-w-0">
            <Link
              to={`/projects/${ns}/${project.name}`}
              className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors"
            >
              <DisplayName name={project.name} displayName={project.displayName} />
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
        sortValue: (r) => (r.project.valid ? 'Valid' : 'Pending'),
        render: ({ project }) => (
          <StatusBadge phase={project.valid ? 'Valid' : 'Pending'} tone={project.valid ? 'ok' : 'warn'} />
        ),
      },
      {
        key: 'contexts',
        label: 'Contexts',
        mobileLabel: 'Contexts',
        align: 'right',
        sortValue: (r) => contextCount(r.project),
        render: ({ project }) => <span className="text-xs font-mono text-stone-600">{contextCount(project)}</span>,
      },
      {
        key: 'agents',
        label: 'Agents',
        mobileLabel: 'Agents',
        align: 'right',
        sortValue: (r) => r.project.agents?.length ?? 0,
        render: ({ project }) => <span className="text-xs font-mono text-stone-600">{project.agents?.length ?? 0}</span>,
      },
      ageColumn((r) => r.project.createdAt),
    );
    return cols;
  }, [isAllNamespaces]);

  return (
    <ResourceListPage
      title="Projects"
      description="Contexts, skills, credentials and memory shared by agents."
      createItems={[{ label: 'Project', to: '/projects/create' }]}
      filterProps={{ placeholder: 'Filter projects by name or description' }}
      rows={filtered}
      columns={columns}
      getRowKey={(r) => `${r.namespace}/${r.project.name}`}
      isLoading={isLoading}
      error={error as Error | null}
      errorTitle="Error loading projects"
      onRetry={() => (isAllNamespaces ? namespacesQuery.refetch() : singleQuery.refetch())}
      sortKey={sort.key}
      sortOrder={sort.order}
      onSort={toggleSort}
      ariaLabel="Projects"
      emptyState={
        <EmptyState
          icon={<FolderIcon />}
          title="No Projects"
          description="Contexts, skills, credentials and memory shared by agents."
        />
      }
      editPath={(r) => `/projects/${r.namespace}/${r.project.name}/edit`}
      deleteConfig={{
        title: 'Delete Project',
        label: (r) => r.project.name,
        onDelete: (r) => api.deleteProject(r.namespace, r.project.name),
        invalidateKeys: [['projects']],
      }}
    />
  );
};

export default ProjectsPage;
