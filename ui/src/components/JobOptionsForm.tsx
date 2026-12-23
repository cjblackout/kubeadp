import React, { useEffect, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { api } from '../api/client';
import Checkbox from './Checkbox';
import CollapsibleSection from './CollapsibleSection';
import ListEditor from './ListEditor';
import Select from './Select';
import TriSelect from './TriSelect';

/** Worker job options shared by the Job and CronJob forms. */
export interface JobOptions {
  project: string;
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
  hindsightQuery: string;
  fromPatch: string;
  fromPatchCMName: string;
  fromPatchCMKey: string;
  fromPatchCMOptional: boolean;
  fromWorktree: string;
  maxRuntime: string;
  stallPolicyEnabled: '' | 'true' | 'false';
  stallPolicyThreshold: string;
  stallPolicyMaxRetries: string;
  stallPolicyBackoff: string;
  stallPolicyBackoffMax: string;
}

export const emptyJobOptions: JobOptions = {
  project: '',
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
  hindsightQuery: '',
  fromPatch: '',
  fromPatchCMName: '',
  fromPatchCMKey: '',
  fromPatchCMOptional: false,
  fromWorktree: '',
  maxRuntime: '',
  stallPolicyEnabled: '',
  stallPolicyThreshold: '',
  stallPolicyMaxRetries: '',
  stallPolicyBackoff: '',
  stallPolicyBackoffMax: '',
};

/** Seeds the form state from a stored job spec (for editing). */
export function jobOptionsFromSpec(spec: Record<string, unknown> | undefined): JobOptions {
  const s = (spec ?? {}) as Record<string, any>;
  const h = s.hindsight ?? {};
  const fp = s.fromPatch ?? {};
  const cm = fp.configMapKeyRef ?? {};
  const sp = s.stallPolicy ?? {};
  const tri = (v: unknown): '' | 'true' | 'false' => (v == null ? '' : v ? 'true' : 'false');
  const num = (v: unknown): string => (v == null ? '' : String(v));
  return {
    project: s.project ?? '',
    gitRef: s.gitRef ?? '',
    model: s.model ?? '',
    effort: s.effort ?? '',
    plan: s.plan ?? false,
    sandbox: tri(s.sandbox),
    addDirs: (s.addDirs ?? []).join(', '),
    printTimeout: s.printTimeout ?? '',
    proxy: s.proxy ?? '',
    hindsight: tri(h.enabled),
    hindsightBank: h.bank ?? '',
    hindsightTurnSync: tri(h.turnSync),
    hindsightQuery: h.query ?? '',
    fromPatch: fp.text ?? '',
    fromPatchCMName: cm.name ?? '',
    fromPatchCMKey: cm.key ?? '',
    fromPatchCMOptional: cm.optional ?? false,
    fromWorktree: s.fromWorktree ?? '',
    maxRuntime: s.maxRuntime ?? '',
    stallPolicyEnabled: tri(sp.enabled),
    stallPolicyThreshold: sp.threshold ?? '',
    stallPolicyMaxRetries: num(sp.maxRetries),
    stallPolicyBackoff: sp.backoff ?? '',
    stallPolicyBackoffMax: sp.backoffMax ?? '',
  };
}

/** Converts the form state into the request fields (only non-empty values). */
export function jobOptionsToRequest(o: JobOptions) {
  const req: {
    project?: string;
    gitRef?: string;
    model?: string;
    effort?: string;
    plan?: boolean;
    sandbox?: boolean;
    addDirs?: string[];
    printTimeout?: string;
    proxy?: string;
    hindsight?: { enabled?: boolean; bank?: string; query?: string; turnSync?: boolean };
    fromPatch?: { text?: string; configMapKeyRef?: { name: string; key?: string; optional?: boolean } };
    fromWorktree?: string;
    maxRuntime?: string;
    stallPolicy?: { enabled?: boolean; threshold?: string; maxRetries?: number; backoff?: string; backoffMax?: string };
  } = {};
  if (o.project) req.project = o.project;
  if (o.gitRef) req.gitRef = o.gitRef;
  if (o.model) req.model = o.model;
  if (o.effort) req.effort = o.effort;
  if (o.plan) req.plan = true;
  if (o.sandbox) req.sandbox = o.sandbox === 'true';
  const dirs = o.addDirs.split(',').map((d) => d.trim()).filter(Boolean);
  if (dirs.length) req.addDirs = dirs;
  if (o.printTimeout) req.printTimeout = o.printTimeout;
  if (o.proxy) req.proxy = o.proxy;
  if (o.hindsight || o.hindsightBank || o.hindsightTurnSync || o.hindsightQuery.trim()) {
    req.hindsight = {
      enabled: o.hindsight ? o.hindsight === 'true' : undefined,
      bank: o.hindsightBank || undefined,
      query: o.hindsightQuery.trim() || undefined,
      turnSync: o.hindsightTurnSync ? o.hindsightTurnSync === 'true' : undefined,
    };
  }
  if (o.fromPatchCMName.trim()) {
    req.fromPatch = {
      configMapKeyRef: {
        name: o.fromPatchCMName.trim(),
        key: o.fromPatchCMKey.trim() || undefined,
        optional: o.fromPatchCMOptional || undefined,
      },
    };
  } else if (o.fromPatch.trim()) {
    req.fromPatch = { text: o.fromPatch.trim() };
  }
  if (o.fromWorktree.trim()) req.fromWorktree = o.fromWorktree.trim();
  if (o.maxRuntime.trim()) req.maxRuntime = o.maxRuntime.trim();
  if (
    o.stallPolicyEnabled ||
    o.stallPolicyThreshold ||
    o.stallPolicyMaxRetries ||
    o.stallPolicyBackoff ||
    o.stallPolicyBackoffMax
  ) {
    req.stallPolicy = {
      enabled: o.stallPolicyEnabled ? o.stallPolicyEnabled === 'true' : undefined,
      threshold: o.stallPolicyThreshold.trim() || undefined,
      maxRetries: o.stallPolicyMaxRetries.trim() ? Number(o.stallPolicyMaxRetries) : undefined,
      backoff: o.stallPolicyBackoff.trim() || undefined,
      backoffMax: o.stallPolicyBackoffMax.trim() || undefined,
    };
  }
  return req;
}

const labelClass = 'block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5';
const inputClass = 'block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm text-sm text-stone-700 font-mono';

interface Props {
  value: JobOptions;
  onChange: (next: JobOptions) => void;
  namespace?: string;
}

export default function JobOptionsForm({ value, onChange, namespace = 'default' }: Props) {
  const [selectedRepo, setSelectedRepo] = useState('');
  const set = <K extends keyof JobOptions>(key: K, v: JobOptions[K]) => onChange({ ...value, [key]: v });

  const {
    data: projectsData,
    isLoading: projectsLoading,
    isError: projectsError,
  } = useQuery({
    queryKey: ['projects', namespace],
    queryFn: () => api.listProjects(namespace),
    enabled: !!namespace,
  });

  const projects = projectsData?.projects || [];
  const selectedProject = projects.find((p) => p.name === value.project);
  const repos = selectedProject?.repos || [];

  const {
    data: branchesData,
    isLoading: branchesLoading,
    isError: branchesError,
  } = useQuery({
    queryKey: ['project-repo-branches', namespace, value.project, selectedRepo],
    queryFn: () => api.listProjectRepoBranches(namespace, value.project, selectedRepo),
    enabled: !!namespace && !!value.project && !!selectedRepo,
  });

  useEffect(() => {
    if (!selectedRepo && repos.length === 1) {
      setSelectedRepo(repos[0].name);
    }
  }, [repos, selectedRepo]);

  useEffect(() => {
    if (!selectedRepo || value.gitRef) return;
    const defaultBranch = branchesData?.default || repos.find((r) => r.name === selectedRepo)?.defaultBranch;
    if (defaultBranch) {
      onChange({ ...value, gitRef: defaultBranch });
    }
  }, [branchesData, selectedRepo, repos, value, onChange]);

  const handleProjectChange = (nextProject: string) => {
    const proj = projects.find((p) => p.name === nextProject);
    const singleRepo = proj && proj.repos.length === 1 ? proj.repos[0].name : '';
    setSelectedRepo(singleRepo);
    onChange({ ...value, project: nextProject, gitRef: '' });
  };

  const handleRepoChange = (nextRepo: string) => {
    setSelectedRepo(nextRepo);
    onChange({ ...value, gitRef: '' });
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

  const triDefault: Record<'sandbox' | 'hindsight' | 'hindsightTurnSync' | 'stallPolicyEnabled', 'On' | 'Off'> = {
    sandbox: 'Off',
    hindsight: 'Off',
    hindsightTurnSync: 'Off',
    stallPolicyEnabled: 'On',
  };
  const tri = (key: 'sandbox' | 'hindsight' | 'hindsightTurnSync' | 'stallPolicyEnabled', label: string) => (
    <TriSelect
      id={`job-${key}`}
      value={value[key]}
      onChange={(v) => set(key, v)}
      label={label}
      effectiveDefault={triDefault[key]}
    />
  );

  return (
    <div className="space-y-3">
      <CollapsibleSection
        title="Source and Project"
        description="Project workspace, repository, branch, and seed patch"
      >
        <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
          <div>
            <label className={labelClass} htmlFor="job-project">Project</label>
            <Select
              id="job-project"
              value={value.project}
              onChange={handleProjectChange}
              disabled={projectsLoading}
              placeholder={projectsLoading ? 'Loading projects...' : 'Select project...'}
              options={projects.map((p) => ({
                value: p.name,
                label: p.displayName || p.name,
              }))}
            />
            {projectsError && (
              <p className="mt-1 text-xs text-red-600">Failed to load projects.</p>
            )}
          </div>
          <div>
            <label className={labelClass} htmlFor="job-repo">Repository</label>
            <Select
              id="job-repo"
              value={selectedRepo}
              onChange={handleRepoChange}
              disabled={!value.project || repos.length === 0}
              placeholder={
                !value.project
                  ? 'Select a project first...'
                  : repos.length === 0
                    ? 'No repositories'
                    : 'Select repository...'
              }
              options={repos.map((r) => ({ value: r.name, label: r.name }))}
            />
          </div>
          <div>
            <label className={labelClass} htmlFor="job-gitRef">Branch</label>
            <Select
              id="job-gitRef"
              value={value.gitRef}
              onChange={(v) => set('gitRef', v)}
              disabled={!selectedRepo || branchesLoading}
              placeholder={
                !selectedRepo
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
        </div>
        <div>
          <label className={labelClass} htmlFor="job-fromPatch">Seed Patch (applied to the worktree before the job)</label>
          <textarea
            id="job-fromPatch"
            value={value.fromPatch}
            onChange={(e) => set('fromPatch', e.target.value)}
            rows={4}
            placeholder="git diff / format-patch text (optional)"
            className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm text-xs text-stone-700 font-mono"
          />
          <p className="mt-1 text-xs text-stone-500">Alternatively pull the patch from a ConfigMap below.</p>
        </div>
        <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
          <div>
            <label className={labelClass} htmlFor="job-fromPatchCMName">Patch ConfigMap</label>
            <input
              id="job-fromPatchCMName"
              type="text"
              value={value.fromPatchCMName}
              onChange={(e) => set('fromPatchCMName', e.target.value)}
              placeholder="configmap name (optional)"
              className={inputClass}
            />
          </div>
          <div>
            <label className={labelClass} htmlFor="job-fromPatchCMKey">Patch Key</label>
            <input
              id="job-fromPatchCMKey"
              type="text"
              value={value.fromPatchCMKey}
              onChange={(e) => set('fromPatchCMKey', e.target.value)}
              placeholder="data key (optional)"
              className={inputClass}
            />
          </div>
          <Checkbox
            id="job-fromPatchCMOptional"
            checked={value.fromPatchCMOptional}
            onChange={(checked) => set('fromPatchCMOptional', checked)}
            label="Patch Optional (continue if missing)"
          />
        </div>
        {text('fromWorktree', 'From Worktree', 'worktree path to start from (optional)')}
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
        description="Additional directories, proxy, Hindsight memory, and stall policy"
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
            {text('maxRuntime', 'Max Runtime', 'e.g. 30m, 2h (default: unlimited)')}
            {tri('hindsight', 'Hindsight Memory')}
            {tri('hindsightTurnSync', 'Per-Turn Hindsight Sync')}
            {text('hindsightBank', 'Hindsight Bank', 'bank id (default: project)')}
            {text('hindsightQuery', 'Hindsight Query', 'initial memory query (optional)')}
          </div>
        </div>
      </CollapsibleSection>

      <CollapsibleSection
        title="Stall Policy"
        description="Retry a stalled job after it makes no progress for the threshold"
      >
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          {tri('stallPolicyEnabled', 'Stall Detection')}
          {text('stallPolicyThreshold', 'Threshold', 'e.g. 20m (default)')}
          {text('stallPolicyMaxRetries', 'Max Retries', 'e.g. 2 (default)')}
          {text('stallPolicyBackoff', 'Backoff', 'e.g. 1m (default)')}
          {text('stallPolicyBackoffMax', 'Backoff Max', 'e.g. 10m (default)')}
        </div>
      </CollapsibleSection>
    </div>
  );
}
