import type { ReactNode } from 'react';
import type { Agent, CreateJobRequest } from '../api/client';
import { cleanSpec, INPUT_GROUP, SETTINGS_GROUP, runSections } from './runSections';
import { list, text } from './spec';
import { pruned, specFields, type SpecFields } from './specFields';
import AgentPicker from '../components/AgentPicker';
import EffortSelect from '../components/EffortSelect';
import FormField from '../components/FormField';
import type { FormSectionConfig } from '../components/FormShell';
import ModelPicker from '../components/ModelPicker';
import QuotaCreateWarning from '../components/QuotaCreateWarning';
import Select from '../components/Select';
import SourcePicker from '../components/SourcePicker';
import WorktreePicker from '../components/WorktreePicker';

export type JobSpecInput = CreateJobRequest;

const grid = 'grid grid-cols-1 sm:grid-cols-2 gap-4';

const START = {
  branch: undefined,
  text: { fromPatch: { text: '' } },
  configmap: { fromPatch: { configMapKeyRef: { name: '' } } },
  worktree: { fromWorktree: '' },
};

const START_OPTIONS = [
  { value: 'branch', label: 'Branch' },
  { value: 'text', label: 'Branch with inline patch' },
  { value: 'configmap', label: 'Branch with patch from ConfigMap' },
  { value: 'worktree', label: 'Worktree of another job' },
];

type StartKind = keyof typeof START;

const startOf = (s: JobSpecInput): StartKind =>
  s.fromWorktree !== undefined ? 'worktree' : s.fromPatch?.configMapKeyRef ? 'configmap' : s.fromPatch ? 'text' : 'branch';

export function cleanJobSpec(spec: JobSpecInput, agentName?: string): JobSpecInput {
  const cleaned = cleanSpec(spec);
  const { fromPatch, hindsight, stallPolicy, compaction, addDirs, ...rest } = cleaned;
  const cm = fromPatch?.configMapKeyRef;
  return {
    ...rest,
    displayName: text(spec.displayName ?? ''),
    agentRef: agentName !== undefined ? { name: agentName } : spec.agentRef,
    plan: spec.plan || undefined,
    addDirs: list((addDirs ?? []).map((d) => d.trim()).filter(Boolean)),
    fromPatch: cm?.name?.trim()
      ? { configMapKeyRef: { name: cm.name.trim(), key: text(cm.key ?? ''), optional: cm.optional || undefined } }
      : text(fromPatch?.text ?? '')
        ? { text: fromPatch!.text!.trim() }
        : undefined,
    fromWorktree: text(spec.fromWorktree ?? ''),
    timeout: text(spec.timeout ?? ''),
    maxRuntime: text(spec.maxRuntime ?? ''),
    printTimeout: text(spec.printTimeout ?? ''),
    proxy: text(spec.proxy ?? ''),
    hindsight: pruned(hindsight),
    stallPolicy: pruned(stallPolicy),
    compaction: pruned(compaction),
  };
}

export function jobSpecErrors(spec: JobSpecInput, agentKey: string): Record<string, string> {
  const errors: Record<string, string> = {};
  if (!(spec.description ?? '').trim()) errors.prompt = 'Prompt is required.';
  if (!agentKey) errors.agent = 'Agent is required.';
  if (!spec.project) errors.project = 'Project is required.';
  if (!(spec.model ?? '').trim()) errors.model = 'Model is required.';
  return errors;
}

export const JOB_SPEC_FIELDS: Record<string, [string, string]> = {
  prompt: ['job-description', 'Prompt'],
  agent: ['agent', 'Agent'],
  project: ['project', 'Project'],
  model: ['job-model', 'Model'],
};

interface JobPart {
  spec: JobSpecInput;
  onChange: (next: JobSpecInput) => void;
  f: SpecFields;
  namespace: string;
}

export function JobStartFields({ spec, onChange, f, namespace, agent }: JobPart & { agent?: string }) {
  const start = startOf(spec);
  return (
    <div className="space-y-4">
      <div className={grid}>
        <FormField id="job-start" label="Initial State">
          <Select
            id="job-start"
            value={start}
            options={START_OPTIONS}
            onChange={(next) =>
              onChange({ ...spec, fromPatch: undefined, fromWorktree: undefined, ...START[next as StartKind] })
            }
          />
        </FormField>
        {start === 'worktree' && (
          <FormField id="job-fromWorktree" label="Source Job" hint="The new job starts from the files in the worktree of this job.">
            <WorktreePicker
              id="job-fromWorktree"
              namespace={namespace}
              agent={agent}
              value={spec.fromWorktree ?? ''}
              onChange={(fromWorktree) => onChange({ ...spec, fromWorktree })}
            />
          </FormField>
        )}
      </div>
      {start === 'text' && f.area({ path: 'fromPatch.text', label: 'Patch', hint: 'Output of git diff or git format-patch.', rows: 6 })}
      {start === 'configmap' &&
        f.keyRef({ path: 'fromPatch.configMapKeyRef', label: 'ConfigMap', kind: 'configmap', keyPlaceholder: 'change.patch', optionalLabel: 'Optional Reference' })}
    </div>
  );
}

export const jobLimitFields = (f: SpecFields, engine?: string) => (
  <div className="space-y-4">
    <div className={grid}>
      {f.duration({ path: 'timeout', label: 'Time Limit', hint: 'Stops the job after this runtime. Queue time is excluded. Default: unlimited.', defaultUnit: 'h' })}
      {f.duration({ path: 'maxRuntime', label: 'Maximum Runtime', hint: 'Maximum runtime of one attempt. Default: the time limit.', defaultUnit: 'h' })}
      {(!engine || engine === 'antigravity' || Boolean(f.get('printTimeout'))) &&
        f.duration({ path: 'printTimeout', label: 'Answer Limit', hint: 'Maximum response time of the engine. Antigravity only.' })}
    </div>
    <div className={grid}>
      {f.onOff({ path: 'stallPolicy.enabled', label: 'Automatic Retry of Stalled Jobs', hint: 'Retries jobs without progress up to the configured limit.', default: 'On' })}
      {f.onOff({ path: 'compaction.beforeRetry', label: 'Compact Before Retry', hint: 'Summarizes the conversation before each retry.', default: 'On' })}
      {f.get('stallPolicy.enabled') !== false && (
        <>
          {f.duration({ path: 'stallPolicy.threshold', label: 'Stalled After', hint: 'Time without progress until a retry.', default: '20m' })}
          {f.number({ path: 'stallPolicy.maxRetries', label: 'Retries', hint: 'Maximum number of retries before the job fails.', min: 0, placeholder: 2 })}
          {f.duration({ path: 'stallPolicy.backoff', label: 'Retry Backoff', hint: 'Doubles with each retry.', default: '1m' })}
          {f.duration({ path: 'stallPolicy.backoffMax', label: 'Maximum Backoff', hint: 'Upper limit of the retry backoff.', default: '10m' })}
        </>
      )}
    </div>
  </div>
);

export const jobSandboxFields = (f: SpecFields) => (
  <div className="space-y-4">
    <div className={grid}>
      {f.onOff({ path: 'sandbox', label: 'Engine Sandbox', hint: 'Additional sandbox of the engine within the job sandbox.', default: 'Off' })}
      {f.code({ path: 'proxy', label: 'Proxy', hint: 'Default: the proxy of the agent.', placeholder: 'http://proxy:3128' })}
    </div>
    {f.list({ path: 'addDirs', label: 'Workspace Directories', hint: 'Additional directories in the workspace of the engine.', placeholder: '/opt/extra' })}
  </div>
);

export const jobMemoryFields = (f: SpecFields) => (
  <div className="space-y-4">
    <div className={grid}>
      {f.onOff({ path: 'hindsight.enabled', label: 'Memory', hint: 'Recalls memory before the job and saves it afterwards.', default: 'inherited from project' })}
      {f.onOff({ path: 'hindsight.turnSync', label: 'Save After Each Turn', hint: 'Retains the memory of jobs that do not finish.', default: 'inherited from project' })}
    </div>
    {f.text({ path: 'hindsight.query', label: 'Recall Query', hint: 'Search query before the job. Default: the prompt.', placeholder: 'Decisions on the login flow' })}
  </div>
);

export function JobSourceFields({
  spec,
  onChange,
  namespace,
  agent,
  projectError,
  modelError,
}: {
  spec: JobSpecInput;
  onChange: (next: JobSpecInput) => void;
  namespace: string;
  agent?: { name: string; projects?: Array<{ name: string }> } | null;
  projectError?: string;
  modelError?: string;
}) {
  return (
    <>
      <div className={grid}>
        <SourcePicker
          branchId="job-gitRef"
          namespace={namespace}
          agent={agent}
          value={{ project: spec.project ?? '', repository: spec.repository ?? '', branch: spec.gitRef ?? '' }}
          onChange={({ project, repository, branch }) => onChange({ ...spec, project, repository, gitRef: branch })}
          projectError={projectError}
        />
      </div>
      <div className={grid}>
        <ModelPicker
          id="job-model"
          namespace={namespace}
          agent={agent?.name}
          value={spec.model ?? ''}
          onChange={(model) => onChange({ ...spec, model })}
          error={modelError}
        />
        <FormField id="job-effort" label="Effort" hint="Reasoning effort of the model.">
          <EffortSelect id="job-effort" value={spec.effort ?? ''} onChange={(effort) => onChange({ ...spec, effort: effort || undefined })} />
        </FormField>
      </div>
    </>
  );
}

interface JobSectionsOptions {
  spec: JobSpecInput;
  onChange: (next: JobSpecInput) => void;
  agentKey: string;
  onAgentKeyChange: (next: string) => void;
  agentNamespace: string;
  agent?: Agent;
  errors: Record<string, string>;
  names: ReactNode;
  promptPlaceholder: string;
}

export function jobSections({
  spec,
  onChange,
  agentKey,
  onAgentKeyChange,
  agentNamespace,
  agent,
  errors,
  names,
  promptPlaceholder,
}: JobSectionsOptions): Record<'task' | 'agent', FormSectionConfig> & { optional: FormSectionConfig[] } {
  const namespace = agentKey.split('/')[0] || agentNamespace;
  const f = specFields({ spec, onChange, namespace, idPrefix: 'job-' });
  const inputs = runSections({
    spec,
    onChange,
    namespace,
    noun: 'job',
    idPrefix: 'job',
    sandbox: { fields: jobSandboxFields(f), setCount: f.count('sandbox', 'proxy', 'addDirs') },
  });

  return {
    task: {
      id: 'section-task',
      title: 'Task',
      description: 'Task description for the agent.',
      hasError: !!errors.prompt || !!errors.name,
      render: () => (
        <div className="space-y-4">
          {f.area({
            path: 'description',
            label: 'Prompt',
            required: true,
            error: errors.prompt,
            hint: 'Specify the objective, the affected files and the acceptance criteria.',
            rows: 8,
            placeholder: promptPlaceholder,
          })}
          {names}
          {f.check({ path: 'plan', label: 'Plan Only', hint: 'Creates a plan without modifying files.' })}
        </div>
      ),
    },
    agent: {
      id: 'section-agent',
      title: 'Agent and Project',
      description: 'Agent, project, context, branch and model.',
      hasError: !!errors.agent || !!errors.project || !!errors.model,
      render: () => (
        <div className="space-y-4">
          <div className={grid}>
            <AgentPicker
              id="agent"
              hosts="jobs"
              namespace={agentNamespace}
              value={agentKey}
              onChange={(next) => {
                if (next === agentKey) return;
                onAgentKeyChange(next);
                onChange({ ...spec, project: '', repository: '', gitRef: '', model: '' });
              }}
              error={errors.agent}
            />
          </div>
          {agent && <QuotaCreateWarning quotaStatus={agent.quotaStatus} agentLabel={agent.name} />}
          <JobSourceFields spec={spec} onChange={onChange} namespace={namespace} agent={agent} projectError={errors.project} modelError={errors.model} />
        </div>
      ),
    },
    optional: [
      {
        id: 'section-start',
        group: INPUT_GROUP,
        title: 'Initial State',
        description: 'Initial state from a patch or the worktree of another job.',
        setCount: f.count('fromPatch', 'fromWorktree'),
        render: () => <JobStartFields spec={spec} onChange={onChange} f={f} namespace={namespace} agent={agentKey.split('/')[1]} />,
      },
      inputs.contexts,
      inputs.instructions,
      inputs.skills,
      inputs.mcpServers,
      inputs.credentials,
      {
        id: 'section-limits',
        group: SETTINGS_GROUP,
        title: 'Limits and Retries',
        description: 'Time limits and handling of stalled jobs.',
        setCount: f.count('timeout', 'maxRuntime', 'printTimeout', 'stallPolicy', 'compaction'),
        render: () => jobLimitFields(f, agent?.engine),
      },
      inputs.sandbox,
      {
        id: 'section-hindsight',
        group: SETTINGS_GROUP,
        title: 'Memory',
        description: 'Memory recall and retention in the memory bank of the project.',
        setCount: f.count('hindsight'),
        render: () => jobMemoryFields(f),
      },
      inputs.access,
    ],
  };
}
