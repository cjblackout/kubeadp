import React, { useEffect, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { api } from '../api/client';
import Checkbox from './Checkbox';
import CollapsibleSection from './CollapsibleSection';
import ListEditor from './ListEditor';
import ProjectPicker from './ProjectPicker';
import Select from './Select';

/** Worker job options shared by the Job and CronJob create forms. */
export interface JobOptions {
  project: string;
  repository: string;
  gitRef: string;
  model: string;
  effort: string;
  plan: boolean;
  sandbox: '' | 'true' | 'false';
  addDirs: string;
  printTimeout: string;
  proxy: string;
  hindsight: '' | 'true' | 'false';
  hindsightBank: string;
  hindsightTurnSync: '' | 'true' | 'false';
  fromPatch: string;
}

export const emptyJobOptions: JobOptions = {
  project: '',
  repository: '',
  gitRef: '',
  model: '',
  effort: '',
  plan: false,
  sandbox: '',
  addDirs: '',
  printTimeout: '',
  proxy: '',
  hindsight: '',
  hindsightBank: '',
  hindsightTurnSync: '',
  fromPatch: '',
};

/** Converts the form state into the request fields (only non-empty values). */
export function jobOptionsToRequest(o: JobOptions) {
  const req: {
    project?: string;
    repository?: string;
    gitRef?: string;
    model?: string;
    effort?: string;
    plan?: boolean;
    sandbox?: boolean;
    addDirs?: string[];
    printTimeout?: string;
    proxy?: string;
    hindsight?: { enabled?: boolean; bank?: string; turnSync?: boolean };
    fromPatch?: string;
  } = {};
  if (o.project) req.project = o.project;
  if (o.repository) req.repository = o.repository;
  if (o.gitRef) req.gitRef = o.gitRef;
  if (o.model) req.model = o.model;
  if (o.effort) req.effort = o.effort;
  if (o.plan) req.plan = true;
  if (o.sandbox) req.sandbox = o.sandbox === 'true';
  const dirs = o.addDirs.split(',').map((d) => d.trim()).filter(Boolean);
  if (dirs.length) req.addDirs = dirs;
  if (o.printTimeout) req.printTimeout = o.printTimeout;
  if (o.proxy) req.proxy = o.proxy;
  if (o.hindsight || o.hindsightBank || o.hindsightTurnSync) {
    req.hindsight = {
      enabled: o.hindsight ? o.hindsight === 'true' : undefined,
      bank: o.hindsightBank || undefined,
      turnSync: o.hindsightTurnSync ? o.hindsightTurnSync === 'true' : undefined,
    };
  }
  if (o.fromPatch.trim()) req.fromPatch = o.fromPatch;
  return req;
}

const labelClass = 'block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5';
const inputClass = 'block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm text-sm text-stone-700 font-mono';

interface Props {
  value: JobOptions;
  onChange: (next: JobOptions) => void;
  namespace?: string;
  /** The agent the job runs on; its attached projects populate the picker. */
  agent?: { name: string; projects?: Array<{ name: string }> } | null;
}

export default function JobOptionsForm({ value, onChange, namespace = 'default', agent }: Props) {
  const [selectedRepo, setSelectedRepo] = useState('');
  const set = <K extends keyof JobOptions>(key: K, v: JobOptions[K]) => onChange({ ...value, [key]: v });

  const {
    data: projectsData,
  } = useQuery({
    queryKey: ['projects', namespace],
    queryFn: () => api.listProjects(namespace),
    enabled: !!namespace,
  });

  const projects = projectsData?.projects || [];
  const selectedProject = projects.find((p) => p.name === value.project);
  const repos = selectedProject?.repos || [];
  const effectiveRepo = value.repository || (repos.length === 1 ? repos[0].name : '');

  const {
    data: branchesData,
    isLoading: branchesLoading,
    isError: branchesError,
  } = useQuery({
    queryKey: ['project-repo-branches', namespace, value.project, effectiveRepo],
    queryFn: () => api.listProjectRepoBranches(namespace, value.project, effectiveRepo),
    enabled: !!namespace && !!value.project && !!effectiveRepo,
  });

  useEffect(() => {
    if (!selectedRepo && repos.length === 1) {
      setSelectedRepo(repos[0].name);
    }
  }, [repos, selectedRepo]);

  useEffect(() => {
    if (!effectiveRepo || value.gitRef) return;
    const defaultBranch = branchesData?.default || repos.find((r) => r.name === effectiveRepo)?.defaultBranch;
    if (defaultBranch) {
      onChange({ ...value, gitRef: defaultBranch });
    }
  }, [branchesData, effectiveRepo, repos, value, onChange]);

  const handleProjectChange = (nextProject: string) => {
    const proj = projects.find((p) => p.name === nextProject);
    const singleRepo = proj && proj.repos.length === 1 ? proj.repos[0].name : '';
    setSelectedRepo(singleRepo);
    onChange({ ...value, project: nextProject, repository: '', gitRef: '' });
  };

  const handleRepoChange = (nextRepo: string) => {
    setSelectedRepo(nextRepo);
    onChange({ ...value, repository: nextRepo, gitRef: '' });
  };

  const text = (key: keyof JobOptions, label: string, placeholder: string) => (
    <div>
      <label className={labelClass} htmlFor={`job-${key}`}>{label}</label>
      <input
        id={`job-${key}`}
        type="text"
        value={value[key] as string}
        onChange={(e) => set(key, e.target.value as never)}
        placeholder={placeholder}
        className={inputClass}
      />
    </div>
  );

  const tri = (key: 'sandbox' | 'hindsight' | 'hindsightTurnSync', label: string) => (
    <div>
      <label className={labelClass} htmlFor={`job-${key}`}>{label}</label>
      <Select
        id={`job-${key}`}
        value={value[key]}
        onChange={(v) => set(key, v as '' | 'true' | 'false')}
        options={[
          { value: '', label: 'Default' },
          { value: 'true', label: 'On' },
          { value: 'false', label: 'Off' },
        ]}
      />
    </div>
  );

  return (
    <div className="space-y-3">
      <CollapsibleSection
        title="Source and Project"
        description="Project workspace, repository, branch, and seed patch"
      >
        <ProjectPicker
          namespace={namespace}
          agent={agent}
          project={value.project}
          onProjectChange={handleProjectChange}
          repository={value.repository}
          onRepositoryChange={handleRepoChange}
        />
        <div className="mt-4">
          <label className={labelClass} htmlFor="job-gitRef">Branch</label>
          <Select
            id="job-gitRef"
            value={value.gitRef}
            onChange={(v) => set('gitRef', v)}
            disabled={!effectiveRepo || branchesLoading}
            placeholder={
              !value.project
                ? 'Select a project first...'
                : !effectiveRepo
                  ? 'Select a repository first...'
                  : branchesLoading
                    ? 'Loading branches...'
                    : 'Select branch...'
            }
            options={(branchesData?.branches || []).map((b) => ({ value: b, label: b }))}
          />
          {branchesError && (
            <p className="mt-1 text-xs text-red-600">Failed to load branches.</p>
          )}
        </div>
        <div className="mt-4">
          <label className={labelClass} htmlFor="job-fromPatch">Seed Patch (applied to the worktree before the job)</label>
          <textarea
            id="job-fromPatch"
            value={value.fromPatch}
            onChange={(e) => set('fromPatch', e.target.value)}
            rows={4}
            placeholder="git diff / format-patch text (optional)"
            className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm text-xs text-stone-700 font-mono"
          />
        </div>
      </CollapsibleSection>

      <CollapsibleSection
        title="Model and Execution"
        description="Model override, effort, sandbox, and plan mode"
      >
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          {text('model', 'Model Override', 'e.g. claude-3-5-sonnet, gemini-2.0-flash')}
          {text('effort', 'Effort Level', 'e.g. low, medium, high')}
          {tri('sandbox', 'Sandbox')}
          {text('printTimeout', 'Print Timeout', 'e.g. 30s, 5m')}
        </div>
        <Checkbox
          id="job-plan"
          checked={value.plan}
          onChange={(checked) => set('plan', checked)}
          label="Plan Mode (read-only plan before execution)"
        />
      </CollapsibleSection>

      <CollapsibleSection
        title="Advanced"
        description="Additional directories, proxy, and Hindsight memory"
      >
        <div className="space-y-4">
          <div>
            <label className={labelClass} htmlFor="job-addDirs">Additional Directories</label>
            <ListEditor
              id="job-addDirs"
              values={value.addDirs.split(',').map((d) => d.trim()).filter(Boolean)}
              onChange={(dirs) => set('addDirs', dirs.join(', '))}
              placeholder="/opt/extra"
              mono
              aria-label="Additional Directories"
            />
          </div>
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            {text('proxy', 'Proxy', 'http://proxy:3128')}
            {tri('hindsight', 'Hindsight Memory')}
            {tri('hindsightTurnSync', 'Per-Turn Hindsight Sync')}
            {text('hindsightBank', 'Hindsight Bank', 'bank id (default: project)')}
          </div>
        </div>
      </CollapsibleSection>
    </div>
  );
}
