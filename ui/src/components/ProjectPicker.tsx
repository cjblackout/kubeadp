import React, { useEffect } from 'react';
import { useQuery } from '@tanstack/react-query';
import { api } from '../api/client';
import { Link } from 'react-router-dom';
import { linkClass } from '../lib/formStyles';
import Select from './Select';
import FormField from './FormField';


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
 * The fields are cells of the grid of the form.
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

  const noProjects = hasAgent && !projectsLoading && projects.length === 0;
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
    <div className="contents">
      <FormField
        id="project"
        label="Project"
        required
        error={noProjects ? undefined : projectError}
        hint={
          noProjects ? (
            <>
              This agent has no project.{' '}
              <Link to={`/agents/${namespace}/${agent!.name}/edit`} className={linkClass}>
                Edit Agent
              </Link>
            </>
          ) : undefined
        }
      >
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
                ? 'Loading projects'
                : projects.length === 0
                  ? 'No attached projects'
                  : 'Select a project'
          }
          options={projects.map((p) => ({
            value: p.name,
            label: p.displayName || p.name,
          }))}
        />
      </FormField>
      {showRepository && (
        <FormField id="repository" label="Repository">
          <Select
            id="repository"
            value={repository ?? ''}
            onChange={(next) => onRepositoryChange?.(next)}
            required
            placeholder="Select a repository"
            options={repos.map((r) => ({ value: r.name, label: r.name }))}
          />
        </FormField>
      )}
    </div>
  );
}
