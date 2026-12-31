import React, { useEffect, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import api from '../api/client';
import FormField from './FormField';
import ProjectPicker from './ProjectPicker';
import Select from './Select';

export interface Source {
  project: string;
  repository: string;
  branch: string;
}

interface SourcePickerProps {
  /** Id of the branch field. */
  branchId: string;
  namespace: string;
  /** The agent whose attached projects populate the picker. */
  agent?: { name: string; projects?: Array<{ name: string }> } | null;
  value: Source;
  onChange: (next: Source) => void;
  projectError?: string;
}

/** Project, context and branch a job or session starts from, as cells of the grid of the form. */
export default function SourcePicker({ branchId, namespace, agent, value, onChange, projectError }: SourcePickerProps) {
  // The default branch is only filled in after the user picks a project or a
  // context; opening a stored object must not add fields to the patch.
  const [touched, setTouched] = useState(false);

  const { data: projectsData } = useQuery({
    queryKey: ['projects', namespace],
    queryFn: () => api.listProjects(namespace),
    enabled: !!namespace,
  });
  const repos = projectsData?.projects?.find((p) => p.name === value.project)?.repos ?? [];
  const repo = value.repository || (repos.length === 1 ? repos[0].name : '');

  const { data: branches, isLoading, isError } = useQuery({
    queryKey: ['project-repo-branches', namespace, value.project, repo],
    queryFn: () => api.listProjectRepoBranches(namespace, value.project, repo),
    enabled: !!namespace && !!value.project && !!repo,
  });

  useEffect(() => {
    if (!touched || !repo || value.branch) return;
    const branch = branches?.default || repos.find((r) => r.name === repo)?.defaultBranch;
    if (branch) onChange({ ...value, branch });
  }, [branches, repo, repos, value, onChange, touched]);

  const names = branches?.branches ?? [];
  const pick = (next: Source) => {
    setTouched(true);
    onChange(next);
  };

  return (
    <>
      <ProjectPicker
        namespace={namespace}
        agent={agent}
        project={value.project}
        onProjectChange={(project) => pick({ project, repository: '', branch: '' })}
        repository={value.repository}
        onRepositoryChange={(repository) => pick({ ...value, repository, branch: '' })}
        projectError={projectError}
      />
      {(repo || value.branch) && (
        <FormField
          id={branchId}
          label="Branch"
          error={isError ? 'The branches could not be loaded.' : undefined}
          hint={repos.length === 1 ? `Context: ${repos[0].name}` : undefined}
        >
          <Select
            id={branchId}
            value={value.branch}
            onChange={(branch) => onChange({ ...value, branch })}
            disabled={!repo || isLoading}
            placeholder={isLoading ? 'Loading branches' : 'Default branch'}
            options={(value.branch && !names.includes(value.branch) ? [value.branch, ...names] : names).map((b) => ({
              value: b,
              label: b,
            }))}
          />
        </FormField>
      )}
    </>
  );
}
