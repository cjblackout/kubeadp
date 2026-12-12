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
  const contextCount = project.spec?.contexts?.length ?? 0;
  const skillCount = project.spec?.skills?.length ?? 0;

  return (
    <Link
      to={`/projects/${namespace}/${project.name}`}
      className="block bg-white dark:bg-stone-900 rounded-xl shadow-card hover:shadow-md transition-all p-5 border border-stone-100 dark:border-stone-800 focus:outline-none focus:ring-2 focus:ring-primary-500"
    >
      <div className="flex items-start justify-between gap-2 mb-2">
        <div className="flex items-center gap-2 min-w-0">
          <span
            className={`inline-block w-2.5 h-2.5 rounded-full shrink-0 ${
              project.valid ? 'bg-emerald-500' : 'bg-amber-500'
            }`}
            title={project.valid ? 'Valid' : 'Pending validation'}
          />
          <h3 className="font-display text-base font-semibold text-stone-900 dark:text-stone-100 truncate">
            {project.displayName || project.name}
          </h3>
        </div>
        <span
          className={`px-2 py-0.5 rounded-full text-xs font-medium shrink-0 ${
            project.valid
              ? 'bg-emerald-50 dark:bg-emerald-900/30 text-emerald-700 dark:text-emerald-300'
              : 'bg-amber-50 dark:bg-amber-900/30 text-amber-700 dark:text-amber-300'
          }`}
        >
          {project.valid ? 'Valid' : 'Pending'}
        </span>
      </div>

      {project.displayName && project.displayName !== project.name && (
        <p className="text-xs font-mono text-stone-400 dark:text-stone-500 mb-2">{project.name}</p>
      )}

      {project.description && (
        <p className="text-sm text-stone-500 dark:text-stone-400 line-clamp-2 mb-3">
          {project.description}
        </p>
      )}

      <div className="pt-3 border-t border-stone-100 dark:border-stone-800 flex items-center justify-between text-xs text-stone-500 dark:text-stone-400">
        <span>
          {repoCount} repo(s) · {agentCount} agent(s)
        </span>
        {(contextCount > 0 || skillCount > 0) && (
          <span>
            {contextCount > 0 ? `${contextCount} ctx` : ''}
            {contextCount > 0 && skillCount > 0 ? ' · ' : ''}
            {skillCount > 0 ? `${skillCount} skills` : ''}
          </span>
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
  if (isAllNamespaces) {
    perNsQueries.forEach((q, i) => {
      (q.data?.projects || []).forEach((project) =>
        allProjects.push({ project, namespace: namespaces[i] })
      );
    });
  } else {
    (singleQuery.data?.projects || []).forEach((project) =>
      allProjects.push({ project, namespace })
    );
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
    <div className="space-y-6 animate-fade-in">
      <div className="sm:flex sm:items-center sm:justify-between gap-4 [&>a:last-child]:mt-4 sm:[&>a:last-child]:mt-0">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 dark:text-stone-100 tracking-tight">
            Projects
          </h2>
          <p className="mt-1 text-sm text-stone-500 dark:text-stone-400">
            Named collections of repositories, contexts, skills, plugins and credentials.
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

      <ResourceFilter
        filters={{ name: searchTerm, labelSelector: '' }}
        onFilterChange={(f) => setSearchTerm(f.name)}
        placeholder="Filter projects by name or description..."
      />

      {isLoading ? (
        <div className="bg-white dark:bg-stone-900 rounded-xl border-0 overflow-hidden shadow-card">
          <TableSkeleton rows={4} cols={4} />
        </div>
      ) : error ? (
        <div className="bg-red-50 dark:bg-red-900/20 border border-red-200 dark:border-red-800 rounded-xl p-5">
          <p className="text-red-700 dark:text-red-300 text-sm">
            Error loading projects: {(error as Error).message}
          </p>
        </div>
      ) : filtered.length === 0 ? (
        <EmptyState
          icon={<FolderIcon />}
          title="No Projects"
          description="Create a project to share repositories, contexts, skills and credentials across Agents."
        />
      ) : (
        <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
          {filtered.map(({ project, namespace: ns }) => (
            <ProjectCard key={`${ns}/${project.name}`} project={project} namespace={ns} />
          ))}
        </div>
      )}
    </div>
  );
};

export default ProjectsPage;
