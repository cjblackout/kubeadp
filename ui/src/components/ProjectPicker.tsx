import React, { useEffect } from 'react';
import { useQuery } from '@tanstack/react-query';
import { api } from '../api/client';
import Select from './Select';
import { labelClass } from '../lib/formStyles';


interface ProjectPickerProps {
  namespace?: string;
  /** The agent whose attached projects populate the picker. */
  agent: { name: string; projects?: Array<{ name: string }> } | null | undefined;
  project: string;
  onProjectChange: (project: string) => void;
  /** Repository selection; shown only with a handler and a project that has several. */
  repository?: string;
  onRepositoryChange?: (repository: string) => void;
  /** Validation error of the project field. */
  projectError?: string;
}

/**
 * Required project picker for the job, cron job and session forms. The
 * options are the projects attached to the chosen agent; the picker is disabled
 * until an agent is selected and preselects the project when exactly one is
 * attached. A repository picker appears only when the project has several.
 */
export default function ProjectPicker({
  namespace = 'default',
  agent,
  project,
  onProjectChange,
  repository,
  onRepositoryChange,
  projectError,
}: ProjectPickerProps) {
  const hasAgent = Boolean(agent && agent.name);

  const { data: projectsData, isLoading: projectsLoading } = useQuery({
    queryKey: ['projects', namespace],
    queryFn: () => api.listProjects(namespace),
    enabled: !!namespace,
  });

  // The display name of an attached project; the agent response carries only names,
  // so resolve the full project objects of the namespace for their repos and labels.
  const allProjects = projectsData?.projects || [];
  const attachedNames = agent?.projects?.map((p) => p.name) || [];
  const projects = allProjects.filter((p) => attachedNames.includes(p.name));

  const selectedProject = projects.find((p) => p.name === project);
  const repos = selectedProject?.repos || [];
  const showRepository = Boolean(onRepositoryChange && project && repos.length > 1);

  // Preselect the project when exactly one is attached to the chosen agent.
  useEffect(() => {
    if (hasAgent && !project && projects.length === 1) {
      onProjectChange(projects[0].name);
    }
  }, [hasAgent, project, projects, onProjectChange]);

  const handleProjectChange = (next: string) => {
    if (onRepositoryChange) onRepositoryChange('');
    onProjectChange(next);
  };

  return (
    <div className={`grid grid-cols-1 gap-4 ${showRepository ? 'sm:grid-cols-2' : ''}`}>
      <div>
        <label htmlFor="project" className={`${labelClass} after:content-['_*'] after:text-red-500`}>Project</label>
        <Select
          id="project"
          value={project}
          onChange={handleProjectChange}
          required
          disabled={!hasAgent || projectsLoading}
          placeholder={
            !hasAgent
              ? 'Select an agent first'
              : projectsLoading
                ? 'Loading projects...'
                : projects.length === 0
                  ? 'No attached projects'
                  : 'Select a project...'
          }
          options={projects.map((p) => ({
            value: p.name,
            label: p.displayName || p.name,
          }))}
        />
        {projectError && <p className="mt-1 text-xs text-red-600 dark:text-red-400">{projectError}</p>}
      </div>
      {showRepository && (
        <div>
          <label className={labelClass} htmlFor="repository">Repository</label>
          <Select
            id="repository"
            value={repository ?? ''}
            onChange={(next) => onRepositoryChange?.(next)}
            required
            placeholder="Select a repository..."
            options={repos.map((r) => ({ value: r.name, label: r.name }))}
          />
        </div>
      )}
    </div>
  );
}
