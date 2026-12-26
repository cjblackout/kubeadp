import React, { useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, {
  agentHostsJobs,
  CreateCronJobRequest,
  CronJob,
  type AssemblySkillInput,
  type ConfigMapKeySelectorInput,
  type ContextItem,
  type RunGrantsInput,
} from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import FormShell, { FormSectionConfig, countSet } from './FormShell';
import AccessFormSection, { useAccessConfirm } from './AccessFormSection';
import CronScheduleEditor from './CronScheduleEditor';
import JobOptionsForm, {
  jobOptionsAdvancedValues,
  JobOptions,
  jobOptionsToRequest,
  jobOptionsFromSpec,
} from './JobOptionsForm';
import ContextsEditor, { cleanContextItem } from './ContextsEditor';
import SkillsEditor from './SkillsEditor';
import MCPServersEditor, { MCPServerRow, mcpInputsToRows, mcpRowsToInputs } from './MCPServersEditor';
import SandboxGrantsEditor from './SandboxGrantsEditor';
import InstructionsEditor from './InstructionsEditor';
import { specPatch, text, number } from '../forms/spec';
import { validateCronExpression } from '../utils/cron';
import Select from './Select';
import Checkbox from './Checkbox';
import { labelClass, inputClass, monoInputClass } from '../lib/formStyles';


export interface CronJobFormProps {
  mode: 'create' | 'edit';
  initial?: CronJob;
  namespace?: string;
  onSuccess: (cj: CronJob) => void;
  onCancel: () => void;
}

const readOnlyClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 bg-stone-50 text-sm text-stone-500 font-mono cursor-not-allowed';

const COMMON_TIMEZONES = [
  '',
  'UTC',
  'America/New_York',
  'America/Chicago',
  'America/Denver',
  'America/Los_Angeles',
  'Europe/London',
  'Europe/Berlin',
  'Europe/Paris',
  'Asia/Tokyo',
  'Asia/Shanghai',
  'Australia/Sydney',
];

const isWholeNumber = (value: string, min: number): boolean =>
  /^\d+$/.test(value.trim()) && Number(value) >= min;

export default function CronJobForm({
  mode,
  initial,
  namespace: propNamespace,
  onSuccess,
  onCancel,
}: CronJobFormProps) {
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const { formNamespace } = useNamespace();

  const isEdit = mode === 'edit';

  const [namespace, setNamespace] = useState(
    initial?.namespace || propNamespace || formNamespace,
  );
  const [name, setName] = useState(initial?.name || '');
  const [schedule, setSchedule] = useState(initial?.schedule || '0 9 * * 1-5');
  const [timeZone, setTimeZone] = useState(initial?.timeZone || '');
  const [concurrencyPolicy, setConcurrencyPolicy] = useState(
    initial?.concurrencyPolicy || 'Forbid',
  );
  const [maxRetainedJobs, setMaxRetainedJobs] = useState(
    initial?.maxRetainedJobs != null ? String(initial.maxRetainedJobs) : '10',
  );
  const [startingDeadlineSeconds, setStartingDeadlineSeconds] = useState(
    initial?.startingDeadlineSeconds != null ? String(initial.startingDeadlineSeconds) : '',
  );
  const [suspend, setSuspend] = useState(Boolean(initial?.suspend));
  const [skipOnFailure, setSkipOnFailure] = useState(Boolean(initial?.spec?.skipOnFailure));

  const storedJobSpec = (initial?.jobTemplate?.spec ?? {}) as Record<string, any>;
  const [selectedAgent, setSelectedAgent] = useState(
    storedJobSpec.agentRef?.name
      ? `${initial?.namespace}/${storedJobSpec.agentRef.name}`
      : '',
  );
  const [description, setDescription] = useState(
    (storedJobSpec.description as string | undefined) ?? '',
  );
  const [jobOptions, setJobOptions] = useState<JobOptions>(jobOptionsFromSpec(storedJobSpec));

  // The projects belong to the agent: another agent starts with an empty choice.
  const handleAgentChange = (next: string) => {
    if (next === selectedAgent) return;
    setSelectedAgent(next);
    setJobOptions((o) => ({ ...o, project: '', repository: '', gitRef: '', model: '' }));
  };
  const [jobTimeout, setJobTimeout] = useState(String(storedJobSpec.timeout ?? ''));
  const [displayName, setDisplayName] = useState((storedJobSpec.displayName as string | undefined) ?? '');
  const [contexts, setContexts] = useState<ContextItem[]>(
    (storedJobSpec.contexts ?? []).map((c: ContextItem) => ({ ...c })),
  );
  const [access, setAccess] = useState<{ roles?: import('../api/client').AccessRoleRef[]; rules?: import('../api/client').AccessRule[] }>({
    roles: storedJobSpec.access?.roles ?? [],
    rules: storedJobSpec.access?.rules ?? [],
  });
  const [grants, setGrants] = useState<RunGrantsInput>({
    roPaths: storedJobSpec.grants?.roPaths ?? [],
    rwPaths: storedJobSpec.grants?.rwPaths ?? [],
    env: storedJobSpec.grants?.env ?? [],
  });
  const [skills, setSkills] = useState<AssemblySkillInput[]>(
    (storedJobSpec.skills ?? []).map((s: AssemblySkillInput) => ({ ...s })),
  );
  const [mcpServers, setMcpServers] = useState<MCPServerRow[]>(
    mcpInputsToRows(storedJobSpec.mcpServers ?? []),
  );
  const [instructions, setInstructions] = useState<ConfigMapKeySelectorInput>({
    name: storedJobSpec.instructions?.name ?? '',
    key: storedJobSpec.instructions?.key ?? '',
    optional: storedJobSpec.instructions?.optional,
  });
  const { requestConfirm: confirmAccess, accessConfirmDialog } = useAccessConfirm();
  const [showValidation, setShowValidation] = useState(false);

  const { data: namespacesData } = useQuery({
    queryKey: ['namespaces'],
    queryFn: () => api.getNamespaces(),
    enabled: !isEdit,
  });

  const { data: agentsData } = useQuery({
    queryKey: ['agents'],
    queryFn: () => api.listAllAgents(),
  });

  const selectedAgentObj = useMemo(() => {
    if (!selectedAgent) return undefined;
    return (agentsData?.agents || []).find((a) => `${a.namespace}/${a.name}` === selectedAgent);
  }, [selectedAgent, agentsData?.agents]);

  const availableAgents = useMemo(
    () =>
      (agentsData?.agents || []).filter(
        (a) => a.namespace === namespace && agentHostsJobs(a),
      ),
    [agentsData?.agents, namespace],
  );

  const agentName = selectedAgent.includes('/')
    ? selectedAgent.split('/')[1]
    : selectedAgent;

  // The stored spec, used to carry along fields this form does not show so
  // that editing one field never drops its neighbours.
  const buildSpec = (): Record<string, unknown> => {
    const stored = (initial?.spec ?? {}) as Record<string, any>;
    const storedTemplate = stored.jobTemplate ?? {};
    const storedJobSpec = (storedTemplate.spec ?? {}) as Record<string, any>;
    const opts = jobOptionsToRequest(jobOptions);
    const cleanedContexts = contexts
      .map((c) => cleanContextItem(c))
      .filter(
        (c) =>
          c.type &&
          (c.name?.trim() ||
            c.text?.trim() ||
            c.configMap?.name?.trim() ||
            c.git?.repository?.trim() ||
            c.url?.source?.trim() ||
            c.skill?.repository?.trim()),
      );
    const mcp = mcpRowsToInputs(mcpServers);
    const jobSpec: Record<string, unknown> = {
      ...storedJobSpec,
      description,
      agentRef: { name: agentName },
      contexts: cleanedContexts.length > 0 ? cleanedContexts : undefined,
      access:
        (access.roles?.length ?? 0) > 0 || (access.rules?.length ?? 0) > 0 ? access : undefined,
      grants:
        (grants.roPaths?.length ?? 0) > 0 ||
        (grants.rwPaths?.length ?? 0) > 0 ||
        (grants.env?.length ?? 0) > 0
          ? grants
          : undefined,
      skills: skills.length > 0 ? skills : undefined,
      mcpServers: mcp.length > 0 ? mcp : undefined,
      instructions:
        instructions.name || instructions.key
          ? {
              name: instructions.name || undefined,
              key: instructions.key || undefined,
              optional: instructions.optional,
            }
          : undefined,
      ...opts,
    };
    if (jobTimeout.trim()) jobSpec.timeout = jobTimeout.trim();
    if (displayName.trim()) jobSpec.displayName = displayName.trim();
    else delete jobSpec.displayName;
    return {
      ...stored,
      schedule: schedule.trim(),
      concurrencyPolicy,
      suspend,
      skipOnFailure,
      ...(text(timeZone) ? { timeZone: timeZone.trim() } : {}),
      ...(number(startingDeadlineSeconds) != null
        ? { startingDeadlineSeconds: number(startingDeadlineSeconds) }
        : {}),
      ...(number(maxRetainedJobs) != null ? { maxRetainedJobs: number(maxRetainedJobs) } : {}),
      jobTemplate: {
        ...storedTemplate,
        spec: jobSpec,
      },
    };
  };
  const [original] = useState(buildSpec);

  const mutation = useMutation({
    mutationFn: (payload: CreateCronJobRequest) =>
      isEdit && initial
        ? api.patchCronJob(initial.namespace, initial.name, {
            generation: initial.generation,
            spec: specPatch(original, buildSpec()),
          })
        : api.createCronJob(namespace, payload),
    onSuccess: (cj) => {
      queryClient.invalidateQueries({ queryKey: ['cronjobs'] });
      queryClient.invalidateQueries({ queryKey: ['cronjob', cj.namespace, cj.name] });
      addToast(
        isEdit
          ? `Cron job "${cj.name}" updated successfully`
          : `Cron job "${cj.name}" created successfully`,
        'success',
      );
      onSuccess(cj);
    },
    onError: (err: Error) => {
      addToast(`Failed to ${isEdit ? 'update' : 'create'} cron job: ${err.message}`, 'error');
    },
  });

  const errors = useMemo(() => {
    const e: Record<string, string> = {};
    if (!isEdit && !namespace) e.namespace = 'Namespace is required.';
    const cronError = validateCronExpression(schedule);
    if (cronError) e.schedule = cronError;
    if (!selectedAgent) e.target = 'Agent is required.';
    if (!jobOptions.project) e.project = 'Project is required.';
    if (!jobOptions.model.trim()) e.model = 'Model is required.';
    if (!description.trim()) e.description = 'Description is required.';
    if (maxRetainedJobs.trim() && !isWholeNumber(maxRetainedJobs, 1)) {
      e.maxRetainedJobs = 'Must be a whole number of at least 1.';
    }
    if (startingDeadlineSeconds.trim() && !isWholeNumber(startingDeadlineSeconds, 1)) {
      e.startingDeadlineSeconds = 'Must be a whole number of at least 1.';
    }
    return e;
  }, [
    isEdit,
    namespace,
    schedule,
    selectedAgent,
    jobOptions.project,
    jobOptions.model,
    description,
    maxRetainedJobs,
    startingDeadlineSeconds,
  ]);

  const changes = useMemo(() => {
    if (!isEdit || !initial) return [];
    const list: string[] = [];
    if (initial.schedule !== schedule) list.push(`schedule: ${initial.schedule} -> ${schedule}`);
    if ((initial.timeZone || '') !== timeZone) {
      list.push(`timeZone: ${initial.timeZone || 'UTC'} -> ${timeZone || 'UTC'}`);
    }
    if ((initial.concurrencyPolicy || 'Forbid') !== concurrencyPolicy) {
      list.push(`concurrencyPolicy: ${initial.concurrencyPolicy} -> ${concurrencyPolicy}`);
    }
    const initMax = initial.maxRetainedJobs != null ? String(initial.maxRetainedJobs) : '10';
    if (initMax !== maxRetainedJobs) {
      list.push(`maxRetainedJobs: ${initMax} -> ${maxRetainedJobs}`);
    }
    const initDeadline =
      initial.startingDeadlineSeconds != null ? String(initial.startingDeadlineSeconds) : '';
    if (initDeadline !== startingDeadlineSeconds) {
      list.push(
        `startingDeadlineSeconds: ${initDeadline || '(none)'} -> ${startingDeadlineSeconds || '(none)'}`,
      );
    }
    if (Boolean(initial.suspend) !== suspend) {
      list.push(`suspend: ${Boolean(initial.suspend)} -> ${suspend}`);
    }
    if (Boolean(initial.spec?.skipOnFailure) !== skipOnFailure) {
      list.push(`skipOnFailure: ${Boolean(initial.spec?.skipOnFailure)} -> ${skipOnFailure}`);
    }
    if ((storedJobSpec.description as string | undefined) !== description) {
      list.push('jobTemplate.description updated');
    }
    const initTimeout = String(storedJobSpec.timeout ?? '');
    if (initTimeout !== jobTimeout.trim()) {
      list.push(`job timeout: ${initTimeout || '(none)'} -> ${jobTimeout.trim() || '(none)'}`);
    }
    const initOptions = jobOptionsFromSpec(storedJobSpec);
    if (JSON.stringify(jobOptionsToRequest(initOptions)) !== JSON.stringify(jobOptionsToRequest(jobOptions))) {
      list.push('worker options updated');
    }
    const cleanedContexts = contexts.map((c) => cleanContextItem(c));
    const storedContexts = storedJobSpec.contexts ?? [];
    if (JSON.stringify(storedContexts) !== JSON.stringify(cleanedContexts)) {
      list.push(
        `contexts: ${storedContexts.length} -> ${cleanedContexts.filter((c) => c.type && (c.name?.trim() || c.text?.trim() || c.configMap?.name?.trim() || c.git?.repository?.trim() || c.url?.source?.trim() || c.skill?.repository?.trim())).length} contexts`,
      );
    }
    const initAgent = storedJobSpec.agentRef?.name
      ? `${initial.namespace}/${storedJobSpec.agentRef.name}`
      : '';
    if (initAgent !== selectedAgent) {
      list.push(`agentRef: ${initAgent || '(none)'} -> ${selectedAgent || '(none)'}`);
    }
    return list;
  }, [
    isEdit,
    initial,
    schedule,
    timeZone,
    concurrencyPolicy,
    maxRetainedJobs,
    startingDeadlineSeconds,
    suspend,
    skipOnFailure,
    description,
    selectedAgent,
    contexts,
    grants,
    skills,
    mcpServers,
    instructions,
    jobTimeout,
    jobOptions,
  ]);

  const isDirty = isEdit
    ? changes.length > 0
    : Boolean(
        name ||
          description ||
          selectedAgent ||
          contexts.length > 0 ||
          grants.roPaths?.length ||
          grants.rwPaths?.length ||
          grants.env?.length ||
          skills.length > 0 ||
          mcpServers.length > 0 ||
          instructions.name ||
          instructions.key,
      );

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    if (Object.keys(errors).length > 0) return;

    const payload: CreateCronJobRequest = {
      schedule: schedule.trim(),
      concurrencyPolicy,
      suspend,
      skipOnFailure,
      description,
    };
    if (!isEdit && name.trim()) payload.name = name.trim();
    if (timeZone.trim()) payload.timeZone = timeZone.trim();
    if (maxRetainedJobs.trim()) payload.maxRetainedJobs = Number(maxRetainedJobs);
    if (startingDeadlineSeconds.trim()) payload.startingDeadlineSeconds = Number(startingDeadlineSeconds);
    if ((access.roles?.length ?? 0) > 0 || (access.rules?.length ?? 0) > 0) {
      payload.access = access;
    }
    const cleanedContexts = contexts
      .map((c) => cleanContextItem(c))
      .filter(
        (c) =>
          c.type &&
          (c.name?.trim() ||
            c.text?.trim() ||
            c.configMap?.name?.trim() ||
            c.git?.repository?.trim() ||
            c.url?.source?.trim() ||
            c.skill?.repository?.trim()),
      );
    if (cleanedContexts.length > 0) payload.contexts = cleanedContexts;
    if (grants.roPaths?.length || grants.rwPaths?.length || grants.env?.length) {
      payload.grants = grants;
    }
    if (skills.length > 0) payload.skills = skills;
    const mcp = mcpRowsToInputs(mcpServers);
    if (mcp.length > 0) payload.mcpServers = mcp;
    if (instructions.name || instructions.key) {
      payload.instructions = {
        name: instructions.name || undefined,
        key: instructions.key || undefined,
        optional: instructions.optional,
      };
    }

    Object.assign(payload, jobOptionsToRequest(jobOptions));

    if (selectedAgent) {
      payload.agentRef = { name: agentName };
    }
    if (jobTimeout.trim()) payload.timeout = jobTimeout.trim();

    confirmAccess(access, namespace, storedJobSpec.access ?? undefined, () => {
      mutation.mutate(payload);
    });
  };

  const validationSummary = showValidation ? Object.values(errors) : [];

  const sections: FormSectionConfig[] = [
    {
      id: 'section-schedule',
      title: 'Schedule',
      description: 'When the jobs start.',
      hasError: showValidation && Boolean(errors.namespace || errors.schedule),
      render: () => (
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            {!isEdit && (
              <div>
                <label htmlFor="namespace" className={labelClass}>
                  Namespace
                </label>
                <Select
                  id="namespace"
                  value={namespace}
                  onChange={(ns) => {
                    setNamespace(ns);
                    handleAgentChange('');
                  }}
                  options={(namespacesData?.namespaces || []).map((ns) => ({
                    value: ns,
                    label: ns,
                  }))}
                  placeholder="Select namespace..."
                  required
                />
                {showValidation && errors.namespace && (
                  <p className="mt-1 text-xs text-red-600 dark:text-red-400">{errors.namespace}</p>
                )}
              </div>
            )}

            <div>
              <label htmlFor="name" className={labelClass}>
                Name {!isEdit && <span className="normal-case tracking-normal text-stone-400">(optional)</span>}
              </label>
              {isEdit ? (
                <>
                  <input
                    type="text"
                    id="name"
                    value={name}
                    readOnly
                    disabled
                    className={readOnlyClass}
                  />
                  <p className="mt-1 text-xs text-stone-400">
                    Immutable after creation.
                  </p>
                </>
              ) : (
                <input
                  type="text"
                  id="name"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder="nightly-review"
                  className={monoInputClass}
                />
              )}
            </div>
          </div>
          <div>
            <label htmlFor="schedule" className={`${labelClass} after:content-['_*'] after:text-red-500`}>Schedule</label>
            <CronScheduleEditor id="schedule" value={schedule} onChange={setSchedule} timeZone={timeZone} />
            {showValidation && errors.schedule && (
              <p className="mt-1 text-xs text-red-600 dark:text-red-400">{errors.schedule}</p>
            )}
          </div>
          <div className="sm:max-w-xs">
            <div>
              <label htmlFor="timeZone" className={labelClass}>
                Timezone
              </label>
              <Select
                id="timeZone"
                value={timeZone}
                onChange={setTimeZone}
                options={COMMON_TIMEZONES.map((tz) => ({
                  value: tz,
                  label: tz || 'UTC (default)',
                }))}
              />
            </div>
          </div>
          <div>
            <Checkbox
              id="suspend"
              checked={suspend}
              onChange={setSuspend}
              label="Suspend Schedule"
            />
            <p className="mt-1 text-xs text-stone-400">
              Pause future scheduled executions without deleting this cron job.
            </p>
          </div>
        </div>
      ),
      advanced: {
        setCount: countSet(
          concurrencyPolicy !== 'Forbid', maxRetainedJobs !== '10', startingDeadlineSeconds,
          skipOnFailure,
        ),
        hasError: showValidation && Boolean(errors.maxRetainedJobs || errors.startingDeadlineSeconds),
        render: () => (
          <div className="space-y-4">
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <div>
                <label htmlFor="concurrencyPolicy" className={labelClass}>
                  Concurrency Policy
                </label>
                <Select
                  id="concurrencyPolicy"
                  value={concurrencyPolicy}
                  onChange={setConcurrencyPolicy}
                  options={[
                    { value: 'Forbid', label: 'Forbid' },
                    { value: 'Allow', label: 'Allow' },
                    { value: 'Replace', label: 'Replace' },
                  ]}
                />
              </div>
              <div>
                <label htmlFor="maxRetainedJobs" className={labelClass}>
                  Max Retained Jobs
                </label>
                <input
                  type="number"
                  id="maxRetainedJobs"
                  min={1}
                  value={maxRetainedJobs}
                  onChange={(e) => setMaxRetainedJobs(e.target.value)}
                  className={inputClass}
                />
                {showValidation && errors.maxRetainedJobs && (
                  <p className="mt-1 text-xs text-red-600 dark:text-red-400">{errors.maxRetainedJobs}</p>
                )}
              </div>
              <div>
                <label htmlFor="startingDeadlineSeconds" className={labelClass}>
                  Starting Deadline Seconds{' '}
                  <span className="normal-case tracking-normal text-stone-400">(optional)</span>
                </label>
                <input
                  type="number"
                  id="startingDeadlineSeconds"
                  min={1}
                  value={startingDeadlineSeconds}
                  onChange={(e) => setStartingDeadlineSeconds(e.target.value)}
                  placeholder="e.g. 300"
                  className={inputClass}
                />
                {showValidation && errors.startingDeadlineSeconds && (
                  <p className="mt-1 text-xs text-red-600 dark:text-red-400">
                    {errors.startingDeadlineSeconds}
                  </p>
                )}
              </div>
            </div>
            <div>
              <Checkbox
                id="skipOnFailure"
                checked={skipOnFailure}
                onChange={setSkipOnFailure}
                label="Skip Refused Runs"
              />
              <p className="mt-1 text-xs text-stone-400">
                Create no job when the submission is refused, for example over quota.
              </p>
            </div>
          </div>
        ),
      },
    },
    {
      id: 'section-template',
      title: 'Job',
      description: 'Agent, project and prompt of every run.',
      hasError: showValidation && Boolean(errors.target || errors.project || errors.model || errors.description),
      render: () => (
        <div className="space-y-4">
          <div>
            <label htmlFor="displayName" className={labelClass}>
              Display Name <span className="normal-case tracking-normal text-stone-400">(optional)</span>
            </label>
            <input
              type="text"
              id="displayName"
              value={displayName}
              onChange={(e) => setDisplayName(e.target.value)}
              placeholder="e.g. Nightly retro"
              className={inputClass}
            />
          </div>
          <div>
            <label htmlFor="agent" className={`${labelClass} after:content-['_*'] after:text-red-500`}>
              Agent
            </label>
            <Select
              id="agent"
              value={selectedAgent}
              onChange={handleAgentChange}
              options={availableAgents.map((a) => ({
                value: `${a.namespace}/${a.name}`,
                label: a.name,
              }))}
              placeholder="Select an agent..."
            />
            {showValidation && errors.target && (
              <p className="mt-1 text-xs text-red-600 dark:text-red-400">{errors.target}</p>
            )}
          </div>
          <JobOptionsForm
            part="source"
            projectError={showValidation ? errors.project : undefined}
            modelError={showValidation ? errors.model : undefined}
            value={jobOptions}
            onChange={setJobOptions}
            namespace={namespace}
            agent={selectedAgentObj}
          />
          <div>
            <label htmlFor="description" className={`${labelClass} after:content-['_*'] after:text-red-500`}>
              Description / Prompt
            </label>
            <textarea
              id="description"
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              rows={6}
              required
              placeholder="Describe what each cron job should do..."
              className={`${monoInputClass} ${
                showValidation && errors.description ? 'border-red-500' : ''
              }`}
            />
            {showValidation && errors.description && (
              <p className="mt-1 text-xs text-red-600 dark:text-red-400">{errors.description}</p>
            )}
          </div>
        </div>
      ),
      advanced: {
        setCount: countSet(
          jobTimeout,
        ),
        render: () => (
          <div className="sm:max-w-xs">
            <div>
              <label htmlFor="jobTimeout" className={labelClass}>
                Job Timeout{' '}
                <span className="normal-case tracking-normal text-stone-400">(optional)</span>
              </label>
              <input
                type="text"
                id="jobTimeout"
                value={jobTimeout}
                onChange={(e) => setJobTimeout(e.target.value)}
                placeholder="30m (queue time excluded)"
                className={monoInputClass}
              />
            </div>
          </div>
        ),
      },
    },
    {
      id: 'section-options',
      title: 'Execution',
      description: 'Effort, limits and how the job runs.',
      render: () => (
        <JobOptionsForm
          part="effort"
          value={jobOptions}
          onChange={setJobOptions}
          namespace={namespace}
          agent={selectedAgentObj}
        />
      ),
      advanced: {
        setCount: countSet(
          ...jobOptionsAdvancedValues(jobOptions),
        ),
        render: () => (
          <JobOptionsForm
            part="advanced"
            value={jobOptions}
            onChange={setJobOptions}
            namespace={namespace}
            agent={selectedAgentObj}
          />
        ),
      },
    },
    {
      id: 'section-contexts',
      title: 'Contexts',
      description: 'Inline sources injected into the context of every run.',
      render: () => <ContextsEditor items={contexts} onChange={setContexts} />,
    },
    {
      id: 'section-grants',
      title: 'Sandbox Grants',
      description: 'Additional paths and environment variables exposed inside the sandbox.',
      render: () => (
        <SandboxGrantsEditor value={grants} onChange={setGrants} idPrefix="cronjob-grants" />
      ),
    },
    {
      id: 'section-skills',
      title: 'Skills',
      description: 'Git repositories with SKILL.md folders added to every run.',
      render: () => <SkillsEditor items={skills} onChange={setSkills} />,
    },
    {
      id: 'section-mcp-servers',
      title: 'MCP Servers',
      description: 'Model Context Protocol servers attached to every run.',
      render: () => (
        <MCPServersEditor
          items={mcpRowsToInputs(mcpServers)}
          onChange={(inputs) => setMcpServers(mcpInputsToRows(inputs))}
        />
      ),
    },
    {
      id: 'section-instructions',
      title: 'Instructions',
      description: 'A ConfigMap key with instructions for every run.',
      render: () => (
        <InstructionsEditor
          value={instructions}
          onChange={setInstructions}
          idPrefix="cronjob-instructions"
        />
      ),
    },
    {
      id: 'section-access',
      title: 'Access',
      description: 'Kubernetes roles and custom rules granted to jobs created from this schedule.',
      render: () => (
        <AccessFormSection
          namespace={namespace}
          value={access}
          onChange={setAccess}
          idPrefix="cronjob-access"
        />
      ),
    },
  ];

  const breadcrumbs =
    isEdit && initial
      ? [
          { label: 'Cron Jobs', to: '/cronjobs' },
          { label: initial.namespace, isNamespace: true },
          { label: initial.name, to: `/cronjobs/${initial.namespace}/${initial.name}` },
          { label: 'Edit' },
        ]
      : [
          { label: 'Cron Jobs', to: '/cronjobs' },
          { label: 'New Cron Job' },
        ];

  return (
    <>
    <FormShell
      kind="cronjob"
      mode={mode}
      title={isEdit && initial ? `Edit ${initial.name}` : 'New Cron Job'}
      subtitle={
        isEdit
          ? 'Update recurring job schedule and template'
          : 'Schedule recurring AI agent jobs on a cron expression'
      }
      breadcrumbs={breadcrumbs}
      sections={sections}
      onSubmit={handleSubmit}
      onCancel={onCancel}
      submitLabel={isEdit ? 'Save Changes' : 'Create'}
      isSubmitting={mutation.isPending}
      isDirty={isDirty}
      changes={changes}
      validationSummary={validationSummary}
    />
    {accessConfirmDialog}
    </>
  );
}
