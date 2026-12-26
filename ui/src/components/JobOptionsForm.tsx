import { useEffect, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { api } from '../api/client';
import Checkbox from './Checkbox';
import DurationInput from './DurationInput';
import EffortSelect from './EffortSelect';
import FormField from './FormField';
import { countSet } from './FormShell';
import ListEditor from './ListEditor';
import ModelPicker from './ModelPicker';
import ProjectPicker from './ProjectPicker';
import KeyPicker from './KeyPicker';
import ReferencePicker from './ReferencePicker';
import WorktreePicker from './WorktreePicker';
import Select from './Select';
import TriSelect from './TriSelect';
import { inputClass, monoInputClass } from '../lib/formStyles';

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
  timeout: string;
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
  timeout: '',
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
    timeout: s.timeout ?? '',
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
    timeout?: string;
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
  if (o.timeout.trim()) req.timeout = o.timeout.trim();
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


/** How many values of each optional part are set, for the counters of the form. */
export function jobOptionCounts(o: JobOptions): Record<'start' | 'limits' | 'sandbox' | 'memory', number> {
  return {
    start: countSet(o.fromPatch, o.fromPatchCMName, o.fromWorktree),
    limits: countSet(
      o.timeout, o.maxRuntime, o.printTimeout, o.stallPolicyEnabled, o.stallPolicyThreshold,
      o.stallPolicyMaxRetries, o.stallPolicyBackoff, o.stallPolicyBackoffMax, o.compactBeforeRetry,
    ),
    sandbox: countSet(o.sandbox, o.proxy, o.addDirs),
    memory: countSet(o.hindsight, o.hindsightTurnSync, o.hindsightQuery),
  };
}

interface PartProps {
  value: JobOptions;
  onChange: (next: JobOptions) => void;
  namespace: string;
}

const gridClass = 'grid grid-cols-1 sm:grid-cols-2 gap-4';

/** Project, repository and branch, then the model and its effort. */
export function JobSourceFields({
  value,
  onChange,
  namespace,
  agent,
  projectError,
  modelError,
}: PartProps & {
  /** The agent the job runs on; its attached projects populate the picker. */
  agent?: { name: string; projects?: Array<{ name: string }> } | null;
  projectError?: string;
  modelError?: string;
}) {
  // The default branch is only filled in after the user picks a project or a
  // repository; opening a stored object must not add fields to the patch.
  const [sourceTouched, setSourceTouched] = useState(false);

  const { data: projectsData } = useQuery({
    queryKey: ['projects', namespace],
    queryFn: () => api.listProjects(namespace),
    enabled: !!namespace,
  });
  const repos = projectsData?.projects?.find((p) => p.name === value.project)?.repos ?? [];
  const repo = value.repository || (repos.length === 1 ? repos[0].name : '');

  const { data: branches, isLoading: branchesLoading, isError: branchesError } = useQuery({
    queryKey: ['project-repo-branches', namespace, value.project, repo],
    queryFn: () => api.listProjectRepoBranches(namespace, value.project, repo),
    enabled: !!namespace && !!value.project && !!repo,
  });

  useEffect(() => {
    if (!sourceTouched || !repo || value.gitRef) return;
    const branch = branches?.default || repos.find((r) => r.name === repo)?.defaultBranch;
    if (branch) onChange({ ...value, gitRef: branch });
  }, [branches, repo, repos, value, onChange, sourceTouched]);

  const branchNames = branches?.branches ?? [];
  const showBranch = !!repo || !!value.gitRef;

  return (
    <>
      <div className={gridClass}>
        <ProjectPicker
          namespace={namespace}
          agent={agent}
          project={value.project}
          onProjectChange={(project) => {
            setSourceTouched(true);
            onChange({ ...value, project, repository: '', gitRef: '' });
          }}
          repository={value.repository}
          onRepositoryChange={(repository) => {
            setSourceTouched(true);
            onChange({ ...value, repository, gitRef: '' });
          }}
          projectError={projectError}
        />
        {showBranch && (
          <FormField
            id="job-gitRef"
            label="Branch"
            error={branchesError ? 'The branches could not be loaded.' : undefined}
            hint={repos.length === 1 ? `Context: ${repos[0].name}` : undefined}
          >
            <Select
              id="job-gitRef"
              value={value.gitRef}
              onChange={(gitRef) => onChange({ ...value, gitRef })}
              disabled={!repo || branchesLoading}
              placeholder={branchesLoading ? 'Loading branches' : 'Default branch'}
              options={(value.gitRef && !branchNames.includes(value.gitRef)
                ? [value.gitRef, ...branchNames]
                : branchNames
              ).map((b) => ({ value: b, label: b }))}
            />
          </FormField>
        )}
      </div>
      <div className={gridClass}>
        <ModelPicker
          id="job-model"
          namespace={namespace}
          agent={agent?.name}
          value={value.model}
          onChange={(model) => onChange({ ...value, model })}
          error={modelError}
        />
        <FormField id="job-effort" label="Effort" hint="Reasoning effort of the model.">
          <EffortSelect id="job-effort" value={value.effort} onChange={(effort) => onChange({ ...value, effort })} />
        </FormField>
      </div>
    </>
  );
}

type Start = 'branch' | 'text' | 'configmap' | 'worktree';

/** What the worktree of the job contains at the start. */
export function JobStartFields({ value, onChange, namespace, agent }: PartProps & { agent?: string }) {
  const [start, setStart] = useState<Start>(
    value.fromWorktree ? 'worktree' : value.fromPatchCMName ? 'configmap' : value.fromPatch ? 'text' : 'branch',
  );
  return (
    <div className="space-y-4">
      <div className={gridClass}>
        <FormField id="job-start" label="Initial State">
          <Select
            id="job-start"
            value={start}
            onChange={(next) => {
              setStart(next as Start);
              onChange({
                ...value,
                fromPatch: '',
                fromPatchCMName: '',
                fromPatchCMKey: '',
                fromPatchCMOptional: false,
                fromWorktree: '',
              });
            }}
            options={[
              { value: 'branch', label: 'Branch' },
              { value: 'text', label: 'Branch with inline patch' },
              { value: 'configmap', label: 'Branch with patch from ConfigMap' },
              { value: 'worktree', label: 'Worktree of another job' },
            ]}
          />
        </FormField>
        {start === 'worktree' && (
          <FormField id="job-fromWorktree" label="Source Job" hint="The new job starts from the files in the worktree of this job.">
            <WorktreePicker
              id="job-fromWorktree"
              namespace={namespace}
              agent={agent}
              value={value.fromWorktree}
              onChange={(fromWorktree) => onChange({ ...value, fromWorktree })}
            />
          </FormField>
        )}
      </div>
      {start === 'text' && (
        <FormField id="job-fromPatch" label="Patch" hint="Output of git diff or git format-patch.">
          <textarea
            id="job-fromPatch"
            value={value.fromPatch}
            onChange={(e) => onChange({ ...value, fromPatch: e.target.value })}
            rows={6}
            className={`${monoInputClass} text-xs`}
          />
        </FormField>
      )}
      {start === 'configmap' && (
        <>
          <div className={gridClass}>
            <FormField id="job-fromPatchCMName" label="ConfigMap">
              <ReferencePicker
                id="job-fromPatchCMName"
                kind="configmap"
                namespace={namespace}
                value={value.fromPatchCMName}
                onChange={(fromPatchCMName) => onChange({ ...value, fromPatchCMName })}
                allowCustom
              />
            </FormField>
            <FormField id="job-fromPatchCMKey" label="Key">
              <KeyPicker
                id="job-fromPatchCMKey"
                kind="configmap"
                namespace={namespace}
                name={value.fromPatchCMName}
                value={value.fromPatchCMKey}
                onChange={(fromPatchCMKey) => onChange({ ...value, fromPatchCMKey })}
                example="change.patch"
              />
            </FormField>
          </div>
          <Checkbox
            id="job-fromPatchCMOptional"
            checked={value.fromPatchCMOptional}
            onChange={(fromPatchCMOptional) => onChange({ ...value, fromPatchCMOptional })}
            label="Optional Reference"
          />
        </>
      )}
    </div>
  );
}

/** Time limits, and what happens to a job that makes no progress. */
export function JobLimitFields({ value, onChange, engine }: PartProps & { engine?: string }) {
  const duration = (
    key: 'timeout' | 'maxRuntime' | 'printTimeout' | 'stallPolicyThreshold' | 'stallPolicyBackoff' | 'stallPolicyBackoffMax',
    label: string,
    hint: string,
    defaultValue?: string,
    defaultUnit?: 's' | 'm' | 'h',
  ) => (
    <FormField id={`job-${key}`} label={label} hint={hint}>
      <DurationInput
        id={`job-${key}`}
        label={label}
        value={value[key]}
        onChange={(next) => onChange({ ...value, [key]: next })}
        defaultValue={defaultValue}
        defaultUnit={defaultUnit}
      />
    </FormField>
  );
  return (
    <div className="space-y-4">
      <div className={gridClass}>
        {duration('timeout', 'Time Limit', 'Stops the job after this runtime. Queue time is excluded. Default: unlimited.', undefined, 'h')}
        {duration('maxRuntime', 'Maximum Runtime', 'Maximum runtime of one attempt. Default: the time limit.', undefined, 'h')}
        {(!engine || engine === 'antigravity' || value.printTimeout) &&
          duration('printTimeout', 'Answer Limit', 'Maximum response time of the engine. Antigravity only.')}
      </div>
      <div className={gridClass}>
        <TriSelect
          id="job-stallPolicyEnabled"
          value={value.stallPolicyEnabled}
          onChange={(stallPolicyEnabled) => onChange({ ...value, stallPolicyEnabled })}
          label="Automatic Retry of Stalled Jobs"
          hint="Retries jobs without progress up to the configured limit."
          effectiveDefault="On"
        />
        <TriSelect
          id="job-compactBeforeRetry"
          value={value.compactBeforeRetry}
          onChange={(compactBeforeRetry) => onChange({ ...value, compactBeforeRetry })}
          label="Compact Before Retry"
          hint="Summarizes the conversation before each retry."
          effectiveDefault="On"
        />
        {value.stallPolicyEnabled !== 'false' && (
          <>
            {duration('stallPolicyThreshold', 'Stalled After', 'Time without progress until a retry.', '20m')}
            <FormField id="job-stallPolicyMaxRetries" label="Retries" hint="Maximum number of retries before the job fails.">
              <input
                id="job-stallPolicyMaxRetries"
                type="number"
                min={0}
                value={value.stallPolicyMaxRetries}
                onChange={(e) => onChange({ ...value, stallPolicyMaxRetries: e.target.value })}
                placeholder="2"
                className={inputClass}
              />
            </FormField>
            {duration('stallPolicyBackoff', 'Retry Backoff', 'Doubles with each retry.', '1m')}
            {duration('stallPolicyBackoffMax', 'Maximum Backoff', 'Upper limit of the retry backoff.', '10m')}
          </>
        )}
      </div>
    </div>
  );
}

/** The sandbox of the engine and the network of the job. */
export function JobSandboxFields({ value, onChange }: PartProps) {
  return (
    <div className="space-y-4">
      <div className={gridClass}>
        <TriSelect
          id="job-sandbox"
          value={value.sandbox}
          onChange={(sandbox) => onChange({ ...value, sandbox })}
          label="Engine Sandbox"
          hint="Additional sandbox of the engine within the job sandbox."
          effectiveDefault="Off"
        />
        <FormField id="job-proxy" label="Proxy" hint="Default: the proxy of the agent.">
          <input
            id="job-proxy"
            type="text"
            value={value.proxy}
            onChange={(e) => onChange({ ...value, proxy: e.target.value })}
            placeholder="http://proxy:3128"
            className={monoInputClass}
          />
        </FormField>
      </div>
      <FormField id="job-addDirs" label="Workspace Directories" hint="Additional directories in the workspace of the engine.">
        <ListEditor
          id="job-addDirs"
          values={value.addDirs.split(',').map((d) => d.trim()).filter(Boolean)}
          onChange={(dirs) => onChange({ ...value, addDirs: dirs.join(', ') })}
          placeholder="/opt/extra"
          mono
          aria-label="Workspace Directories"
        />
      </FormField>
    </div>
  );
}

/** Memory of the job; the bank is the one of the project. */
export function JobMemoryFields({ value, onChange }: PartProps) {
  return (
    <div className="space-y-4">
      <div className={gridClass}>
        <TriSelect
          id="job-hindsight"
          value={value.hindsight}
          onChange={(hindsight) => onChange({ ...value, hindsight })}
          label="Memory"
          hint="Recalls memory before the job and saves it afterwards."
          effectiveDefault="inherited from project"
        />
        <TriSelect
          id="job-hindsightTurnSync"
          value={value.hindsightTurnSync}
          onChange={(hindsightTurnSync) => onChange({ ...value, hindsightTurnSync })}
          label="Save After Each Turn"
          hint="Retains the memory of jobs that do not finish."
          effectiveDefault="inherited from project"
        />
      </div>
      <FormField id="job-hindsightQuery" label="Recall Query" hint="Search query before the job. Default: the prompt.">
        <input
          id="job-hindsightQuery"
          type="text"
          value={value.hindsightQuery}
          onChange={(e) => onChange({ ...value, hindsightQuery: e.target.value })}
          placeholder="Decisions on the login flow"
          className={inputClass}
        />
      </FormField>
    </div>
  );
}
