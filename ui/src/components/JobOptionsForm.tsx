import React, { useEffect, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { api } from '../api/client';
import Checkbox from './Checkbox';
import CollapsibleSection from './CollapsibleSection';
import ListEditor from './ListEditor';
import ModelPicker from './ModelPicker';
import ProjectPicker from './ProjectPicker';
import Select from './Select';
import TriSelect from './TriSelect';
import { labelClass, monoInputClass as inputClass } from '../lib/formStyles';

/** Worker job options shared by the Job and CronJob forms. */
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
  compactBeforeRetry: '' | 'true' | 'false';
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
  compactBeforeRetry: '',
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
    repository: s.repository ?? '',
    gitRef: s.gitRef ?? '',
    model: s.model ?? '',
    effort: s.effort ?? '',
    plan: s.plan ?? false,
    sandbox: tri(s.sandbox),
    addDirs: (s.addDirs ?? []).join(', '),
    printTimeout: s.printTimeout ?? '',
    proxy: s.proxy ?? '',
    hindsight: tri(h.enabled),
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
    compactBeforeRetry: tri((s.compaction as any)?.beforeRetry),
  };
}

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
    hindsight?: { enabled?: boolean; query?: string; turnSync?: boolean };
    fromPatch?: { text?: string; configMapKeyRef?: { name: string; key?: string; optional?: boolean } };
    fromWorktree?: string;
    maxRuntime?: string;
    stallPolicy?: { enabled?: boolean; threshold?: string; maxRetries?: number; backoff?: string; backoffMax?: string };
    compaction?: { beforeRetry?: boolean };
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
  if (o.hindsight || o.hindsightTurnSync || o.hindsightQuery.trim()) {
    req.hindsight = {
      enabled: o.hindsight ? o.hindsight === 'true' : undefined,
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
  if (o.compactBeforeRetry) {
    req.compaction = { beforeRetry: o.compactBeforeRetry === 'true' };
  }
  return req;
}


interface Props {
  value: JobOptions;
  onChange: (next: JobOptions) => void;
  namespace?: string;
  /** The agent the job runs on; its attached projects populate the picker. */
  agent?: { name: string; projects?: Array<{ name: string }> } | null;
  /** Project, code and model, the effort, or all other options. */
  part: 'source' | 'effort' | 'advanced';
  /** Validation errors of the project and model fields. */
  projectError?: string;
  modelError?: string;
}

export default function JobOptionsForm({ value, onChange, namespace = 'default', agent, part, projectError, modelError }: Props) {
  const [selectedRepo, setSelectedRepo] = useState('');
  // The default branch is only filled in after the user picks a project or a
  // repository; opening a stored object must not add fields to the patch.
  const [sourceTouched, setSourceTouched] = useState(false);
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
    if (!sourceTouched || !effectiveRepo || value.gitRef) return;
    const defaultBranch = branchesData?.default || repos.find((r) => r.name === effectiveRepo)?.defaultBranch;
    if (defaultBranch) {
      onChange({ ...value, gitRef: defaultBranch });
    }
  }, [branchesData, effectiveRepo, repos, value, onChange, sourceTouched]);

  const handleProjectChange = (nextProject: string) => {
    const proj = projects.find((p) => p.name === nextProject);
    const singleRepo = proj && proj.repos.length === 1 ? proj.repos[0].name : '';
    setSelectedRepo(singleRepo);
    setSourceTouched(true);
    onChange({ ...value, project: nextProject, repository: '', gitRef: '' });
  };

  const handleRepoChange = (nextRepo: string) => {
    setSelectedRepo(nextRepo);
    setSourceTouched(true);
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

  const triDefault: Record<'sandbox' | 'hindsight' | 'hindsightTurnSync' | 'stallPolicyEnabled' | 'compactBeforeRetry', 'On' | 'Off'> = {
    sandbox: 'Off',
    hindsight: 'Off',
    hindsightTurnSync: 'Off',
    stallPolicyEnabled: 'On',
    compactBeforeRetry: 'On',
  };
  const tri = (key: 'sandbox' | 'hindsight' | 'hindsightTurnSync' | 'stallPolicyEnabled' | 'compactBeforeRetry', label: string) => (
    <TriSelect
      id={`job-${key}`}
      value={value[key]}
      onChange={(v) => set(key, v)}
      label={label}
      effectiveDefault={triDefault[key]}
    />
  );

  if (part === 'source') {
    return (
      <div className="space-y-4">
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          <ProjectPicker
            namespace={namespace}
            agent={agent}
            project={value.project}
            onProjectChange={handleProjectChange}
            repository={value.repository}
            onRepositoryChange={handleRepoChange}
            projectError={projectError}
          />
          <div>
            <label className={labelClass} htmlFor="job-gitRef">Branch</label>
            <Select
              id="job-gitRef"
              value={value.gitRef}
              onChange={(v) => set('gitRef', v)}
              disabled={!effectiveRepo || branchesLoading}
              placeholder={
                !value.project
                  ? 'Select a project first'
                  : !effectiveRepo
                    ? 'Select a repository first'
                    : branchesLoading
                      ? 'Loading branches'
                      : 'Select branch'
              }
              options={(branchesData?.branches || []).map((b) => ({ value: b, label: b }))}
            />
            {branchesError && (
              <p className="mt-1 text-xs text-red-600">Failed to load branches.</p>
            )}
          </div>
          <ModelPicker
            id="job-model"
            namespace={namespace}
            agent={agent?.name}
            value={value.model}
            onChange={(model) => set('model', model)}
            error={modelError}
          />
        </div>
      </div>
    );
  }
  if (part === 'effort') {
    return (
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
        {text('effort', 'Effort Level', 'e.g. low, medium, high')}
      </div>
    );
  }
  return (
    <div className="space-y-3">
      <CollapsibleSection id="job-sub-source" level="subsection" title="Start From">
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
      <CollapsibleSection id="job-sub-execution" level="subsection" title="Execution">
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          {text('maxRuntime', 'Max Runtime', 'e.g. 30m, 2h (default: unlimited)')}
          {text('printTimeout', 'Print Timeout', 'e.g. 30s, 5m')}
          {text('proxy', 'Proxy', 'http://proxy:3128')}
          {tri('sandbox', 'Engine Sandbox')}
        </div>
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
        <Checkbox
          id="job-plan"
          checked={value.plan}
          onChange={(checked) => set('plan', checked)}
          label="Plan Mode (read-only plan before execution)"
        />
      </CollapsibleSection>
      <CollapsibleSection id="job-sub-memory" level="subsection" title="Hindsight Memory">
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          {tri('hindsight', 'Hindsight Memory')}
          {tri('hindsightTurnSync', 'Per-Turn Hindsight Sync')}
          {text('hindsightQuery', 'Hindsight Query', 'initial memory query (optional)')}
        </div>
      </CollapsibleSection>
      <CollapsibleSection id="job-sub-stall" level="subsection" title="Stall Policy">
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          {tri('stallPolicyEnabled', 'Stall Detection')}
          {text('stallPolicyThreshold', 'Threshold', 'e.g. 20m (default)')}
          {text('stallPolicyMaxRetries', 'Max Retries', 'e.g. 2 (default)')}
          {text('stallPolicyBackoff', 'Backoff', 'e.g. 1m (default)')}
          {text('stallPolicyBackoffMax', 'Backoff Max', 'e.g. 10m (default)')}
        </div>
      </CollapsibleSection>
      <CollapsibleSection id="job-sub-compaction" level="subsection" title="Compaction">
        <div>
          {tri('compactBeforeRetry', 'Compact Before Retry')}
          <p className="mt-1 text-xs text-stone-500">
            By default the agent compacts the conversation before it is restarted. Turn it off for this job to retry without compacting.
          </p>
        </div>
      </CollapsibleSection>
    </div>
  );
}

/** The values of the advanced part, for its counter. */
export const jobOptionsAdvancedValues = ({
  project: _project,
  repository: _repository,
  gitRef: _gitRef,
  model: _model,
  effort: _effort,
  ...rest
}: JobOptions): unknown[] => Object.values(rest);
