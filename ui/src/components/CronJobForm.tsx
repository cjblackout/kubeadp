import React, { useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, { CreateCronJobRequest, CronJob } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import FormShell, { FormSectionConfig } from './FormShell';
import AccessFormSection, { useAccessConfirm } from './AccessFormSection';
import CronScheduleEditor from './CronScheduleEditor';
import JobOptionsForm, { JobOptions, emptyJobOptions, jobOptionsToRequest } from './JobOptionsForm';
import Select from './Select';
import Checkbox from './Checkbox';

type SourceType = 'agent' | 'template';

export interface CronJobFormProps {
  mode: 'create' | 'edit';
  initial?: CronJob;
  namespace?: string;
  onSuccess: (cj: CronJob) => void;
  onCancel: () => void;
}

const labelClass =
  'block text-[11px] font-display font-medium text-stone-500 dark:text-stone-400 uppercase tracking-wider mb-1.5';
const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-900 shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 dark:text-stone-200 placeholder:text-stone-400';
const monoInputClass = `${inputClass} font-mono placeholder:font-body`;
const readOnlyClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 dark:border-stone-700 bg-stone-50 dark:bg-stone-800/60 text-sm text-stone-500 dark:text-stone-400 font-mono cursor-not-allowed';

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

function isValidCron(expr: string): boolean {
  const trimmed = expr.trim();
  if (!trimmed) return false;
  if (/^@(yearly|annually|monthly|weekly|daily|midnight|hourly)$/.test(trimmed)) return true;
  if (/^@every\s+\d+[smh]$/.test(trimmed)) return true;
  return trimmed.split(/\s+/).length === 5;
}

export default function CronJobForm({
  mode,
  initial,
  namespace: propNamespace,
  onSuccess,
  onCancel,
}: CronJobFormProps) {
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const { namespace: globalNamespace, isAllNamespaces } = useNamespace();

  const isEdit = mode === 'edit';

  const [namespace, setNamespace] = useState(
    initial?.namespace || propNamespace || (isAllNamespaces ? '' : globalNamespace),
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

  const initialSourceType: SourceType = initial?.jobTemplate?.templateRef ? 'template' : 'agent';
  const [sourceType, setSourceType] = useState<SourceType>(initialSourceType);
  const [selectedAgent, setSelectedAgent] = useState(
    initial?.jobTemplate?.agentRef?.name
      ? `${initial.namespace}/${initial.jobTemplate.agentRef.name}`
      : '',
  );
  const [selectedTemplate, setSelectedTemplate] = useState(
    initial?.jobTemplate?.templateRef?.name
      ? `${initial.namespace}/${initial.jobTemplate.templateRef.name}`
      : '',
  );
  const [description, setDescription] = useState(initial?.jobTemplate?.description || '');
  const [jobOptions, setJobOptions] = useState<JobOptions>(emptyJobOptions);
  const [access, setAccess] = useState<{ roles?: import('../api/client').AccessRoleRef[]; rules?: import('../api/client').AccessRule[] }>({
    roles: initial?.jobTemplate?.access?.roles ?? [],
    rules: initial?.jobTemplate?.access?.rules ?? [],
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

  const { data: templatesData } = useQuery({
    queryKey: ['agenttemplates'],
    queryFn: () => api.listAllAgentTemplates(),
  });

  const availableAgents = useMemo(
    () =>
      (agentsData?.agents || []).filter(
        (a) => a.namespace === namespace && a.role !== 'orchestrator',
      ),
    [agentsData?.agents, namespace],
  );

  const availableTemplates = useMemo(
    () => (templatesData?.templates || []).filter((t) => t.namespace === namespace),
    [templatesData?.templates, namespace],
  );

  const mutation = useMutation({
    mutationFn: (payload: CreateCronJobRequest) =>
      isEdit && initial
        ? api.updateCronJob(initial.namespace, initial.name, payload)
        : api.createCronJob(namespace, payload),
    onSuccess: (cj) => {
      queryClient.invalidateQueries({ queryKey: ['cronjobs'] });
      queryClient.invalidateQueries({ queryKey: ['cronjob', cj.namespace, cj.name] });
      addToast(
        isEdit
          ? `CronJob "${cj.name}" updated successfully`
          : `CronJob "${cj.name}" created successfully`,
        'success',
      );
      onSuccess(cj);
    },
    onError: (err: Error) => {
      addToast(`Failed to ${isEdit ? 'update' : 'create'} CronJob: ${err.message}`, 'error');
    },
  });

  const errors = useMemo(() => {
    const e: Record<string, string> = {};
    if (!isEdit && !namespace) e.namespace = 'Namespace is required';
    if (!isValidCron(schedule)) e.schedule = 'Enter a valid 5-field cron expression';
    if (sourceType === 'agent' && !selectedAgent) e.target = 'Select an Agent';
    if (sourceType === 'template' && !selectedTemplate) e.target = 'Select an Agent Template';
    if (!description.trim()) e.description = 'Job description is required';
    return e;
  }, [isEdit, namespace, schedule, sourceType, selectedAgent, selectedTemplate, description]);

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
    if ((initial.jobTemplate?.description || '') !== description) {
      list.push('jobTemplate.description updated');
    }
    const initAgent = initial.jobTemplate?.agentRef?.name
      ? `${initial.namespace}/${initial.jobTemplate.agentRef.name}`
      : '';
    if (sourceType === 'agent' && initAgent !== selectedAgent) {
      list.push(`agentRef: ${initAgent || '(none)'} -> ${selectedAgent || '(none)'}`);
    }
    const initTmpl = initial.jobTemplate?.templateRef?.name
      ? `${initial.namespace}/${initial.jobTemplate.templateRef.name}`
      : '';
    if (sourceType === 'template' && initTmpl !== selectedTemplate) {
      list.push(`templateRef: ${initTmpl || '(none)'} -> ${selectedTemplate || '(none)'}`);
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
    description,
    sourceType,
    selectedAgent,
    selectedTemplate,
  ]);

  const isDirty = isEdit ? changes.length > 0 : Boolean(name || description || selectedAgent || selectedTemplate);

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    if (Object.keys(errors).length > 0) return;

    const payload: CreateCronJobRequest = {
      schedule: schedule.trim(),
      concurrencyPolicy,
      suspend,
      description,
    };
    if (!isEdit && name.trim()) payload.name = name.trim();
    if (timeZone.trim()) payload.timeZone = timeZone.trim();
    if (maxRetainedJobs.trim()) {
      const parsed = parseInt(maxRetainedJobs, 10);
      if (!Number.isNaN(parsed)) payload.maxRetainedJobs = parsed;
    }
    if (startingDeadlineSeconds.trim()) {
      const parsed = parseInt(startingDeadlineSeconds, 10);
      if (!Number.isNaN(parsed)) payload.startingDeadlineSeconds = parsed;
    }
    if ((access.roles?.length ?? 0) > 0 || (access.rules?.length ?? 0) > 0) {
      payload.access = access;
    }

    Object.assign(payload, jobOptionsToRequest(jobOptions));

    if (sourceType === 'agent' && selectedAgent) {
      const agentName = selectedAgent.includes('/') ? selectedAgent.split('/')[1] : selectedAgent;
      payload.agentRef = { name: agentName };
    } else if (sourceType === 'template' && selectedTemplate) {
      const tmplName = selectedTemplate.includes('/')
        ? selectedTemplate.split('/')[1]
        : selectedTemplate;
      payload.templateRef = { name: tmplName };
    }

    confirmAccess(access, namespace, initial?.jobTemplate?.access, () => {
      mutation.mutate(payload);
    });
  };

  const validationSummary = showValidation ? Object.values(errors) : [];

  const sections: FormSectionConfig[] = [
    {
      id: 'section-schedule',
      title: 'Schedule',
      description: 'Cron expression, timezone, concurrency policy, and retention limit.',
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
                    setSelectedAgent('');
                    setSelectedTemplate('');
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
                  <p className="mt-1 text-xs text-stone-400 dark:text-stone-500">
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
            <CronScheduleEditor value={schedule} onChange={setSchedule} />
            {showValidation && errors.schedule && (
              <p className="mt-1 text-xs text-red-600 dark:text-red-400">{errors.schedule}</p>
            )}
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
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
            </div>
          </div>
        </div>
      ),
    },
    {
      id: 'section-template',
      title: 'Job Template',
      description: 'Target agent or template, prompt, and worker options for each scheduled run.',
      hasError: showValidation && Boolean(errors.target || errors.description),
      render: () => (
        <div className="space-y-4">
          <div>
            <span className={labelClass}>Execution Target</span>
            <div className="inline-flex rounded-lg border border-stone-200 dark:border-stone-700 p-0.5 bg-stone-50 dark:bg-stone-800/60 mb-3">
              <button
                type="button"
                onClick={() => {
                  setSourceType('agent');
                  setSelectedTemplate('');
                }}
                className={`px-3 py-1.5 text-xs font-medium rounded-md transition-colors ${
                  sourceType === 'agent'
                    ? 'bg-white dark:bg-stone-900 text-stone-900 dark:text-stone-100 shadow-xs'
                    : 'text-stone-500 dark:text-stone-400 hover:text-stone-700'
                }`}
              >
                Agent
              </button>
              <button
                type="button"
                onClick={() => {
                  setSourceType('template');
                  setSelectedAgent('');
                }}
                className={`px-3 py-1.5 text-xs font-medium rounded-md transition-colors ${
                  sourceType === 'template'
                    ? 'bg-white dark:bg-stone-900 text-stone-900 dark:text-stone-100 shadow-xs'
                    : 'text-stone-500 dark:text-stone-400 hover:text-stone-700'
                }`}
              >
                Agent Template
              </button>
            </div>

            {sourceType === 'agent' ? (
              <div>
                <label htmlFor="agent" className={labelClass}>
                  Agent
                </label>
                <Select
                  id="agent"
                  value={selectedAgent}
                  onChange={setSelectedAgent}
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
            ) : (
              <div>
                <label htmlFor="template" className={labelClass}>
                  Agent Template
                </label>
                <Select
                  id="template"
                  value={selectedTemplate}
                  onChange={setSelectedTemplate}
                  options={availableTemplates.map((t) => ({
                    value: `${t.namespace}/${t.name}`,
                    label: t.name,
                  }))}
                  placeholder="Select a template..."
                />
                {showValidation && errors.target && (
                  <p className="mt-1 text-xs text-red-600 dark:text-red-400">{errors.target}</p>
                )}
              </div>
            )}
          </div>

          <div>
            <label htmlFor="description" className={labelClass}>
              Description / Prompt
            </label>
            <textarea
              id="description"
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              rows={6}
              required
              placeholder="Describe what each scheduled job should do..."
              className={`${monoInputClass} ${
                showValidation && errors.description ? 'border-red-500' : ''
              }`}
            />
            {showValidation && errors.description && (
              <p className="mt-1 text-xs text-red-600 dark:text-red-400">{errors.description}</p>
            )}
          </div>

          <JobOptionsForm value={jobOptions} onChange={setJobOptions} namespace={namespace} />
        </div>
      ),
    },
    {
      id: 'section-advanced',
      title: 'Advanced Settings',
      description: 'Starting deadline and suspend toggle.',
      render: () => (
        <div className="space-y-4">
          <div className="max-w-xs">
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
          </div>
          <div>
            <Checkbox
              id="suspend"
              checked={suspend}
              onChange={setSuspend}
              label="Suspend Schedule"
            />
            <p className="mt-1 text-xs text-stone-400 dark:text-stone-500">
              Pause future scheduled executions without deleting this CronJob.
            </p>
          </div>
        </div>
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
          { label: 'CronJobs', to: '/cronjobs' },
          { label: initial.namespace, isNamespace: true },
          { label: initial.name, to: `/cronjobs/${initial.namespace}/${initial.name}` },
          { label: 'Edit' },
        ]
      : [
          { label: 'CronJobs', to: '/cronjobs' },
          { label: 'New CronJob' },
        ];

  return (
    <>
    <FormShell
      kind="cronjob"
      mode={mode}
      title={isEdit && initial ? `Edit ${initial.name}` : 'New CronJob'}
      subtitle={
        isEdit
          ? 'Update recurring job schedule and template'
          : 'Schedule recurring AI agent jobs on a cron expression'
      }
      breadcrumbs={breadcrumbs}
      sections={sections}
      onSubmit={handleSubmit}
      onCancel={onCancel}
      submitLabel={isEdit ? 'Save Changes' : 'Create CronJob'}
      isSubmitting={mutation.isPending}
      isDirty={isDirty}
      changes={changes}
      validationSummary={validationSummary}
    />
    {accessConfirmDialog}
    </>
  );
}
