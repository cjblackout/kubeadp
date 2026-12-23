import React, { useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useQuery, useQueries, useQueryClient } from '@tanstack/react-query';
import api, { Project } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { useFilterState, useSortState } from '../hooks/useFilterState';
import EmptyState from '../components/EmptyState';
import ResourceFilter from '../components/ResourceFilter';
import TimeAgo from '../components/TimeAgo';
import ConfirmDialog from '../components/ConfirmDialog';
import ResourceTable, {
  ResourceColumn,
  RowActionButton,
  RowActionLink,
  EditActionIcon,
  DeleteActionIcon,
} from '../components/ResourceTable';

const FolderIcon = () => (
  <svg
    className="w-7 h-7 text-stone-400"
    viewBox="0 0 24 24"
    fill="none"
    stroke="currentColor"
    strokeWidth="1.5"
    strokeLinecap="round"
    strokeLinejoin="round"
  >
    <path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z" />
  </svg>
);

interface ProjectRow {
  project: Project;
  namespace: string;
}

export const ProjectsPage: React.FC = () => {
  const { namespace, isAllNamespaces } = useNamespace();
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [filters, setFilters] = useFilterState();
  const [sort, toggleSort] = useSortState('name', 'asc');
  const [deleteTarget, setDeleteTarget] = useState<ProjectRow | null>(null);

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
              {project.displayName || project.name}
            </Link>
            {project.displayName && project.displayName !== project.name && (
              <span className="ml-2 text-xs font-mono text-stone-400">{project.name}</span>
            )}
          </div>
        ),
      },
    ];
    if (isAllNamespaces) {
      cols.push({
        key: 'namespace',
        label: 'Namespace',
        mobileLabel: 'NS',
        sortValue: (r) => r.namespace,
        render: (r) => <span className="text-stone-500 text-xs font-mono">{r.namespace}</span>,
      });
    }
    cols.push(
      {
        key: 'state',
        label: 'State',
        mobileRole: 'state',
        sortValue: (r) => (r.project.valid ? 'Valid' : 'Pending'),
        render: ({ project }) => (
          <span
            className={`px-2 py-0.5 rounded-full text-xs font-medium whitespace-nowrap ${
              project.valid
                ? 'bg-emerald-50 text-emerald-700'
                : 'bg-amber-50 text-amber-700'
            }`}
          >
            {project.valid ? 'Valid' : 'Pending'}
          </span>
        ),
      },
      {
        key: 'repos',
        label: 'Repositories',
        mobileLabel: 'Repos',
        align: 'right',
        sortValue: (r) => r.project.spec?.repos?.length ?? r.project.repos?.length ?? 0,
        render: ({ project }) => (
          <span className="text-xs font-mono text-stone-600">
            {project.spec?.repos?.length ?? project.repos?.length ?? 0}
          </span>
        ),
      },
      {
        key: 'agents',
        label: 'Agents',
        mobileLabel: 'Agents',
        align: 'right',
        sortValue: (r) => r.project.agents?.length ?? 0,
        render: ({ project }) => (
          <span className="text-xs font-mono text-stone-600">
            {project.agents?.length ?? 0}
          </span>
        ),
      },
      {
        key: 'age',
        label: 'Age',
        mobileLabel: 'Age',
        sortValue: (r) => (r.project.createdAt ? new Date(r.project.createdAt).getTime() : 0),
        render: ({ project }) => (
          <span className="text-xs text-stone-500">
            {project.createdAt ? <TimeAgo date={project.createdAt} /> : '—'}
          </span>
        ),
      }
    );
    return cols;
  }, [isAllNamespaces]);

  const handleDelete = async () => {
    if (!deleteTarget) return;
    try {
      await api.deleteProject(deleteTarget.namespace, deleteTarget.project.name);
      addToast(`Project ${deleteTarget.project.name} deleted`, 'success');
      queryClient.invalidateQueries({ queryKey: ['projects'] });
    } catch (err) {
      addToast(`Failed to delete project: ${(err as Error).message}`, 'error');
    } finally {
      setDeleteTarget(null);
    }
  };

  return (
    <div className="animate-fade-in">
      <div className="sm:flex sm:items-center sm:justify-between gap-4 mb-6">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">
            Projects
          </h2>
          <p className="mt-1 text-sm text-stone-500">
            Named collections of contexts, plugins, credentials, and memory defaults.
          </p>
        </div>
        <Link
          to="/projects/create"
          className="mt-4 sm:mt-0 inline-flex items-center gap-1.5 px-4 py-2.5 text-sm font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 transition-colors shadow-sm"
        >
          <svg className="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
            <path d="M12 5v14M5 12h14" strokeLinecap="round" />
          </svg>
          Create Project
        </Link>
      </div>

      <div className="mb-4">
        <ResourceFilter
          filters={filters}
          onFilterChange={setFilters}
          placeholder="Filter projects by name or description..."
        />
      </div>

      <ResourceTable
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
            description="Create a project to share repositories, contexts, skills, and credentials across agents."
            action={{ label: 'Create Project', to: '/projects/create' }}
          />
        }
        rowActions={(r) => (
          <>
            <RowActionLink to={`/projects/${r.namespace}/${r.project.name}/edit`} title={`Edit ${r.project.name}`}>
              <EditActionIcon />
            </RowActionLink>
            <RowActionButton
              variant="danger"
              title={`Delete ${r.project.name}`}
              onClick={() => setDeleteTarget(r)}
            >
              <DeleteActionIcon />
            </RowActionButton>
          </>
        )}
      />

      <ConfirmDialog
        open={deleteTarget !== null}
        title="Delete Project"
        message={`Are you sure you want to delete project "${deleteTarget?.project.name}"? This action cannot be undone.`}
        confirmLabel="Delete"
        variant="danger"
        onConfirm={handleDelete}
        onCancel={() => setDeleteTarget(null)}
      />
    </div>
  );
};

export default ProjectsPage;
