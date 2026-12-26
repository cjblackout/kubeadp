import type { Agent } from '../api/client';
import AgentPicker from './AgentPicker';
import Checkbox from './Checkbox';
import FormField from './FormField';
import type { FormSectionConfig } from './FormShell';
import {
  JobLimitFields,
  JobMemoryFields,
  JobSandboxFields,
  JobSourceFields,
  JobStartFields,
  jobOptionCounts,
  jobOptionsFromSpec,
  jobOptionsToRequest,
  type JobOptions,
} from './JobOptionsForm';
import QuotaCreateWarning from './QuotaCreateWarning';
import {
  INPUT_GROUP,
  SETTINGS_GROUP,
  runInputSections,
  runInputsFromSpec,
  runInputsToSpec,
  type RunInputs,
  type RunInputsSpec,
} from './RunInputs';
import { inputClass, invalidClass } from '../lib/formStyles';

/** The form state of a job spec, shared by the job and the cron job form. */
export interface JobSpecState {
  displayName: string;
  prompt: string;
  /** `namespace/name` of the agent. */
  agent: string;
  options: JobOptions;
  inputs: RunInputs;
}

export function jobSpecFromStored(spec: Record<string, unknown> = {}, namespace = ''): JobSpecState {
  const s = spec as Record<string, any>;
  return {
    displayName: s.displayName ?? '',
    prompt: s.description ?? '',
    agent: s.agentRef?.name ? `${namespace}/${s.agentRef.name}` : '',
    options: jobOptionsFromSpec(spec),
    inputs: runInputsFromSpec(s as RunInputsSpec),
  };
}

/** The job spec of the form; a field without a value is undefined. */
export function jobSpecToRequest(state: JobSpecState) {
  return {
    displayName: state.displayName.trim() || undefined,
    description: state.prompt,
    agentRef: { name: state.agent.split('/')[1] ?? '' },
    ...runInputsToSpec(state.inputs),
    ...jobOptionsToRequest(state.options),
  };
}

export function jobSpecErrors(state: JobSpecState): Record<string, string> {
  const errors: Record<string, string> = {};
  if (!state.prompt.trim()) errors.prompt = 'Prompt is required.';
  if (!state.agent) errors.agent = 'Agent is required.';
  if (!state.options.project) errors.project = 'Project is required.';
  if (!state.options.model.trim()) errors.model = 'Model is required.';
  return errors;
}

/** Control and label of every required field, in the order of the form. */
export const JOB_SPEC_FIELDS: Record<string, [string, string]> = {
  prompt: ['description', 'Prompt'],
  agent: ['agent', 'Agent'],
  project: ['project', 'Project'],
  model: ['job-model', 'Model'],
};

/** "agent · project · branch · model", beside the submit button. */
export function jobSpecSummary({ agent, options }: JobSpecState): string {
  return [agent.split('/')[1], options.project, options.gitRef, options.model].filter(Boolean).join(' · ');
}

interface JobSpecSectionsOptions {
  value: JobSpecState;
  onChange: (next: JobSpecState) => void;
  /** Offer only the agents of this namespace; empty offers all. */
  agentNamespace: string;
  agent?: Agent;
  /** Errors to show at the fields. */
  errors: Record<string, string>;
  /** The names, above the prompt. */
  names: React.ReactNode;
  promptPlaceholder: string;
}

/** The sections of a job spec: what to do, where and how, then everything optional. */
export function jobSpecSections({
  value,
  onChange,
  agentNamespace,
  agent,
  errors,
  names,
  promptPlaceholder,
}: JobSpecSectionsOptions): Record<'task' | 'agent', FormSectionConfig> & { optional: FormSectionConfig[] } {
  const namespace = value.agent.split('/')[0] || agentNamespace;
  const setOptions = (options: JobOptions) => onChange({ ...value, options });
  const part = { value: value.options, onChange: setOptions, namespace };
  const counts = jobOptionCounts(value.options);
  const inputs = runInputSections({
    value: value.inputs,
    onChange: (next) => onChange({ ...value, inputs: next }),
    namespace,
    noun: 'job',
    idPrefix: 'job',
    sandbox: { fields: <JobSandboxFields {...part} />, setCount: counts.sandbox },
  });

  return {
    task: {
      id: 'section-task',
      title: 'Task',
      description: 'Task description for the agent.',
      hasError: !!errors.prompt || !!errors.name,
      render: () => (
        <div className="space-y-4">
          <FormField
            id="description"
            label="Prompt"
            required
            error={errors.prompt}
            hint="Specify the objective, the affected files and the acceptance criteria."
          >
            <textarea
              id="description"
              value={value.prompt}
              onChange={(e) => onChange({ ...value, prompt: e.target.value })}
              rows={8}
              placeholder={promptPlaceholder}
              className={errors.prompt ? `${inputClass} ${invalidClass}` : inputClass}
            />
          </FormField>
          {names}
          <Checkbox
            id="job-plan"
            checked={value.options.plan}
            onChange={(plan) => setOptions({ ...value.options, plan })}
            label="Plan Only"
            hint="Creates a plan without modifying files."
          />
        </div>
      ),
    },
    agent: {
      id: 'section-agent',
      title: 'Agent and Repository',
      description: 'Agent, project, repository and model.',
      hasError: !!errors.agent || !!errors.project || !!errors.model,
      render: () => (
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <AgentPicker
              id="agent"
              hosts="jobs"
              namespace={agentNamespace}
              value={value.agent}
              onChange={(next) => {
                if (next === value.agent) return;
                // Projects and models belong to the agent.
                onChange({
                  ...value,
                  agent: next,
                  options: { ...value.options, project: '', repository: '', gitRef: '', model: '' },
                });
              }}
              error={errors.agent}
            />
          </div>
          {agent && <QuotaCreateWarning quotaStatus={agent.quotaStatus} agentLabel={agent.name} />}
          <JobSourceFields {...part} agent={agent} projectError={errors.project} modelError={errors.model} />
        </div>
      ),
    },
    optional: [
      {
        id: 'section-start',
        group: INPUT_GROUP,
        title: 'Initial State',
        description: 'Initial state from a patch or the worktree of another job.',
        setCount: counts.start,
        render: () => <JobStartFields {...part} agent={value.agent.split('/')[1]} />,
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
        setCount: counts.limits,
        render: () => <JobLimitFields {...part} engine={agent?.engine} />,
      },
      inputs.sandbox,
      {
        id: 'section-hindsight',
        group: SETTINGS_GROUP,
        title: 'Memory',
        description: 'Memory recall and retention in the memory bank of the project.',
        setCount: counts.memory,
        render: () => <JobMemoryFields {...part} />,
      },
      inputs.access,
    ],
  };
}

