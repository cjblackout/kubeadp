import React, { useState } from 'react';
import { Link } from 'react-router-dom';
import { useQuery, useQueries } from '@tanstack/react-query';
import api, { Project } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import EmptyState from '../components/EmptyState';
import ResourceFilter from '../components/ResourceFilter';
import { TableSkeleton } from '../components/Skeleton';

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

function ProjectCard({ project, namespace }: { project: Project; namespace: string }) {
  const repoCount = project.spec?.repos?.length ?? project.repos?.length ?? 0;
  const agentCount = project.agents?.length ?? 0;
  const contextCount = repoCount + (project.spec?.contexts?.length ?? 0) + (project.spec?.skills?.length ?? 0);
  const credentialCount = (project.spec?.credentials?.length ?? 0) + (project.spec?.externalSecrets?.length ?? 0);

  return (
    <Link
      to={`/projects/${namespace}/${project.name}`}
      className="block bg-white rounded-xl border-0 overflow-hidden shadow-card hover:shadow-card-hover transition-all p-5 group focus:outline-none focus:ring-2 focus:ring-primary-500"
    >
      <div className="flex items-start justify-between gap-2">
        <div className="flex items-start gap-2 min-w-0">
          <span
            className={`inline-block w-2 h-2 mt-1.5 rounded-full shrink-0 ${
              project.valid ? 'bg-emerald-500' : 'bg-amber-500'
            }`}
            title={project.valid ? 'Valid' : 'Pending validation'}
          />
          <h3 className="text-sm font-semibold text-stone-800 group-hover:text-stone-900 break-words sm:truncate">
            {project.displayName || project.name}
          </h3>
        </div>
        <span
          className={`px-2 py-0.5 rounded-full text-xs font-medium whitespace-nowrap shrink-0 ${
            project.valid
              ? 'bg-emerald-50 text-emerald-700'
              : 'bg-amber-50 text-amber-700'
          }`}
        >
          {project.valid ? 'Valid' : 'Pending'}
        </span>
      </div>

      {project.displayName && project.displayName !== project.name && (
        <p className="text-xs font-mono text-stone-400 mt-0.5">{project.name}</p>
      )}

      {project.description && (
        <p className="mt-2.5 text-xs text-stone-500 line-clamp-2 leading-relaxed">
          {project.description}
        </p>
      )}

      <div className="mt-4 pt-3 border-t border-stone-100 flex items-center justify-between text-xs text-stone-500">
        <span>
          {contextCount} context(s) · {agentCount} agent(s)
        </span>
        {credentialCount > 0 && (
          <span>{credentialCount} credential(s)</span>
        )}
      </div>
    </Link>
  );
}

export const ProjectsPage: React.FC = () => {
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

  const allProjects: Array<{ project: Project; namespace: string }> = [];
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
    const q = searchTerm.toLowerCase();
    return (
      project.name.toLowerCase().includes(q) ||
      (project.displayName || '').toLowerCase().includes(q) ||
      (project.description || '').toLowerCase().includes(q) ||
      ns.toLowerCase().includes(q)
    );
  });

  return (
    <div className="animate-fade-in">
      <div className="sm:flex sm:items-center sm:justify-between gap-4 mb-6 [&>a:last-child]:mt-4 sm:[&>a:last-child]:mt-0">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">
            Projects
          </h2>
          <p className="mt-1 text-sm text-stone-500">
            Named collections of contexts, plugins, credentials, and Hindsight memory defaults.
          </p>
        </div>
        <Link
          to="/projects/create"
          className="inline-flex items-center gap-1.5 px-4 py-2.5 text-sm font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 transition-colors shadow-sm"
        >
          <svg className="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
            <path d="M12 5v14M5 12h14" strokeLinecap="round" />
          </svg>
          Create Project
        </Link>
      </div>

      <div className="mb-4">
        <ResourceFilter
          filters={{ name: searchTerm, labelSelector: '' }}
          onFilterChange={(f) => setSearchTerm(f.name)}
          placeholder="Filter projects by name or description..."
        />
      </div>

      {isLoading ? (
        <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
          <TableSkeleton rows={4} cols={4} />
        </div>
      ) : error ? (
        <div className="bg-red-50 border border-red-200 rounded-xl p-5">
          <p className="text-red-700 text-sm">
            Error loading projects: {(error as Error).message}
          </p>
        </div>
      ) : filtered.length === 0 ? (
        <div className="bg-white rounded-xl border-0 shadow-card">
          <EmptyState
            icon={<FolderIcon />}
            title="No Projects"
            description="Create a project to share repositories, contexts, skills and credentials across Agents."
            action={{ label: 'Create Project', to: '/projects/create' }}
          />
        </div>
      ) : (
        <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-4">
          {filtered.map(({ project, namespace: ns }) => (
            <ProjectCard key={`${ns}/${project.name}`} project={project} namespace={ns} />
          ))}
        </div>
      )}
    </div>
  );
};

export default ProjectsPage;
