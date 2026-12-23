import React, { useEffect, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { api } from '../api/client';
import Select from './Select';

const labelClass = 'block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5';

interface ProjectPickerProps {
  namespace?: string;
  /** The agent whose attached projects populate the picker. */
  agent: { name: string; projects?: Array<{ name: string }> } | null | undefined;
  project: string;
  onProjectChange: (project: string) => void;
  /** Optional repository selection; shown only when the project has several. */
  repository?: string;
  onRepositoryChange?: (repository: string) => void;
}

/**
 * Required project picker for the job, scheduled job and session forms. The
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
}: ProjectPickerProps) {
  const [selectedRepo, setSelectedRepo] = useState('');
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
  const showRepository = Boolean(project && repos.length > 1);

  // Preselect the project when exactly one is attached to the chosen agent.
  useEffect(() => {
    if (hasAgent && !project && projects.length === 1) {
      onProjectChange(projects[0].name);
    }
  }, [hasAgent, project, projects, onProjectChange]);

  // Preselect the repository when the project has several and none is chosen.
  useEffect(() => {
    if (showRepository && !selectedRepo && !repository) {
      setSelectedRepo(repos[0]?.name || '');
    }
  }, [showRepository, selectedRepo, repository, repos]);

  const handleProjectChange = (next: string) => {
    setSelectedRepo('');
    if (onRepositoryChange) onRepositoryChange('');
    onProjectChange(next);
  };

  const handleRepoChange = (next: string) => {
    setSelectedRepo(next);
    if (onRepositoryChange) onRepositoryChange(next);
  };

  return (
    <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
      <div>
        <label className={labelClass} htmlFor="project">Project</label>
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
      </div>
      {showRepository && (
        <div>
          <label className={labelClass} htmlFor="repository">Repository</label>
          <Select
            id="repository"
            value={repository && repos.some((r) => r.name === repository) ? repository : selectedRepo}
            onChange={handleRepoChange}
            required
            placeholder="Select a repository..."
            options={repos.map((r) => ({ value: r.name, label: r.name }))}
          />
        </div>
      )}
    </div>
  );
}
