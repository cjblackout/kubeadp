import React, { useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import api, { type CreateCronJobRequest, type CronJob } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { JOB_SPEC_FIELDS, cleanJobSpec, jobSections, jobSpecErrors, type JobSpecInput } from '../forms/jobSections';
import { SETTINGS_GROUP } from '../forms/runSections';
import { specChanges, specPatch, text } from '../forms/spec';
import { specFields } from '../forms/specFields';
import { inputClass, invalidClass, monoInputClass } from '../lib/formStyles';
import { validateCronExpression } from '../utils/cron';
import { useAccessConfirm } from './AccessFormSection';
import { useAgent } from './AgentPicker';
import CronScheduleEditor from './CronScheduleEditor';
import FormField from './FormField';
import FormShell, { countSet, openFields, type FormSectionConfig } from './FormShell';
import { nameError } from './NameField';
import Select from './Select';

export interface CronJobFormProps {
  mode: 'create' | 'edit';
  initial?: CronJob;
  namespace?: string;
  onSuccess: (cj: CronJob) => void;
  onCancel: () => void;
}

export const OVERLAP: Record<string, { label: string; hint: string }> = {
  Forbid: { label: 'Skip the new run', hint: 'The running job continues. The new run is skipped.' },
  Allow: { label: 'Allow concurrent runs', hint: 'Multiple jobs can run concurrently.' },
  Replace: { label: 'Replace the running job', hint: 'The running job is stopped and replaced by the new run.' },
};

const LOCAL_ZONE = Intl.DateTimeFormat().resolvedOptions().timeZone;

function timeZones(current: string): { value: string; label: string }[] {
  const intl = Intl as unknown as { supportedValuesOf?: (key: string) => string[] };
  const all = intl.supportedValuesOf?.('timeZone') ?? [];
  const zones = [...new Set([LOCAL_ZONE, current, ...all])].filter((z) => z && z !== 'UTC');
  return [
    { value: '', label: 'UTC' },
    ...(current === 'UTC' ? [{ value: 'UTC', label: 'UTC (explicit)' }] : []),
    ...zones.map((z) => ({ value: z, label: z === LOCAL_ZONE ? `${z} (this browser)` : z })),
  ];
}

const wrongCount = (value: unknown) => {
  const s = value == null ? '' : String(value).trim();
  return s && !(/^\d+$/.test(s) && Number(s) >= 1) ? 'Must be a whole number of at least 1.' : undefined;
};

interface CronSpec {
  schedule: string;
  timeZone?: string;
  concurrencyPolicy?: string;
  maxRetainedJobs?: number | string;
  startingDeadlineSeconds?: number | string;
  suspend?: boolean;
  skipOnFailure?: boolean;
  jobTemplate?: { spec?: JobSpecInput };
  [key: string]: unknown;
}

export default function CronJobForm({ mode, initial, namespace: fixedNamespace, onSuccess, onCancel }: CronJobFormProps) {
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const { namespace: filter, isAllNamespaces } = useNamespace();
  const isEdit = mode === 'edit';
  const agentNamespace = initial?.namespace ?? fixedNamespace ?? (isAllNamespaces ? '' : filter);

  const stored = (initial?.spec ?? {}) as Partial<CronSpec>;
  const storedJobSpec = (stored.jobTemplate?.spec ?? initial?.jobTemplate?.spec ?? {}) as JobSpecInput;

  const [name, setName] = useState(initial?.name ?? '');
  const [agentKey, setAgentKey] = useState(() =>
    storedJobSpec.agentRef?.name && initial?.namespace ? `${initial.namespace}/${storedJobSpec.agentRef.name}` : '',
  );
  const [spec, setSpec] = useState<CronSpec>(() => ({
    schedule: initial?.schedule ?? '0 9 * * 1-5',
    timeZone: initial?.timeZone ?? '',
    concurrencyPolicy: initial?.concurrencyPolicy || 'Forbid',
    maxRetainedJobs: initial?.maxRetainedJobs,
    startingDeadlineSeconds: initial?.startingDeadlineSeconds,
    suspend: Boolean(initial?.suspend),
    skipOnFailure: Boolean(stored.skipOnFailure),
    ...stored,
    jobTemplate: { ...stored.jobTemplate, spec: storedJobSpec },
  }));
  const [original] = useState(spec);
  const [showValidation, setShowValidation] = useState(false);
  const { requestConfirm: confirmAccess, accessConfirmDialog } = useAccessConfirm();
  const { agent } = useAgent(agentKey);
  const namespace = initial?.namespace ?? (agentKey.split('/')[0] || agentNamespace);
  const job = spec.jobTemplate?.spec ?? {};
  const setJob = (next: JobSpecInput) => setSpec((s) => ({ ...s, jobTemplate: { ...s.jobTemplate, spec: next } }));

  const cleanCount = (v: unknown) => (v == null || String(v).trim() === '' ? undefined : Number(v));
  const cleanCron = (s: CronSpec) => ({
    ...s,
    schedule: s.schedule.trim(),
    timeZone: text(s.timeZone ?? ''),
    maxRetainedJobs: cleanCount(s.maxRetainedJobs),
    startingDeadlineSeconds: cleanCount(s.startingDeadlineSeconds),
    jobTemplate: { ...s.jobTemplate, spec: cleanJobSpec(s.jobTemplate?.spec ?? {}, agentKey.split('/')[1] ?? '') },
  });

  const mutation = useMutation({
    mutationFn: () => {
      if (initial) {
        return api.patchCronJob(initial.namespace, initial.name, {
          generation: initial.generation,
          spec: specPatch(cleanCron(original), cleanCron(spec)),
        });
      }
      const c = cleanCron(spec);
      const payload: CreateCronJobRequest = {
        name: text(name),
        schedule: c.schedule,
        timeZone: c.timeZone,
        concurrencyPolicy: c.concurrencyPolicy,
        maxRetainedJobs: c.maxRetainedJobs,
        startingDeadlineSeconds: c.startingDeadlineSeconds,
        suspend: c.suspend,
        skipOnFailure: c.skipOnFailure,
        ...c.jobTemplate.spec,
      };
      return api.createCronJob(namespace, payload);
    },
    onSuccess: (cj) => {
      queryClient.invalidateQueries({ queryKey: ['cronjobs'] });
      queryClient.invalidateQueries({ queryKey: ['cronjob', cj.namespace, cj.name] });
      addToast(`Cron job "${cj.name}" ${isEdit ? 'updated' : 'created'}`, 'success');
      onSuccess(cj);
    },
    onError: (err: Error) => addToast(`Failed to ${isEdit ? 'update' : 'create'} cron job: ${err.message}`, 'error'),
  });

  const errors: Record<string, string> = { ...jobSpecErrors(job, agentKey) };
  const wrong: Record<string, string | null | undefined> = {
    schedule: validateCronExpression(spec.schedule),
    name: isEdit ? undefined : nameError(name),
    maxRetainedJobs: wrongCount(spec.maxRetainedJobs),
    startingDeadlineSeconds: wrongCount(spec.startingDeadlineSeconds),
  };
  for (const [key, msg] of Object.entries(wrong)) if (msg) errors[key] = msg;
  const shown: Record<string, string> = showValidation ? errors : {};
  const changes = isEdit ? specChanges(cleanCron(original), cleanCron(spec)) : [];

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    if (Object.keys(errors).length > 0) return;
    confirmAccess(job.access ?? {}, namespace, storedJobSpec.access ?? undefined, () => mutation.mutate());
  };

  const f = specFields({ spec, onChange: setSpec, namespace });
  const nameProblem = shown.name ?? (isEdit ? undefined : nameError(name));
  const { task, agent: agentSection, optional } = jobSections({
    spec: job,
    onChange: setJob,
    agentKey,
    onAgentKeyChange: setAgentKey,
    agentNamespace,
    agent,
    errors: shown,
    promptPlaceholder: 'Review the commits of the last day and list the risky ones.',
    names: (
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
        <FormField id="displayName" label="Job Display Name">
          <input
            type="text"
            id="displayName"
            value={job.displayName ?? ''}
            onChange={(e) => setJob({ ...job, displayName: e.target.value })}
            placeholder="Nightly review"
            className={inputClass}
          />
        </FormField>
        <FormField id="name" label="Name" error={nameProblem} hint={isEdit ? 'Immutable after creation.' : 'Name of the cron job. Default: generated.'}>
          <input
            type="text"
            id="name"
            value={name}
            disabled={isEdit}
            onChange={(e) => setName(e.target.value)}
            placeholder="nightly-review"
            className={nameProblem ? `${monoInputClass} ${invalidClass}` : monoInputClass}
          />
        </FormField>
      </div>
    ),
  });

  const policy = spec.concurrencyPolicy || 'Forbid';
  const sections: FormSectionConfig[] = [
    task,
    {
      id: 'section-schedule',
      title: 'Schedule',
      description: 'Schedule and time zone.',
      hasError: !!shown.schedule,
      render: () => (
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <FormField id="timeZone" label="Time Zone">
              <Select
                id="timeZone"
                value={spec.timeZone ?? ''}
                onChange={(timeZone) => setSpec({ ...spec, timeZone })}
                options={timeZones(spec.timeZone ?? '')}
                placeholder="UTC"
              />
            </FormField>
          </div>
          <FormField id="schedule" label="Frequency" required>
            <CronScheduleEditor id="schedule" value={spec.schedule} onChange={(schedule) => setSpec({ ...spec, schedule })} timeZone={spec.timeZone ?? ''} />
          </FormField>
          {f.check({ path: 'suspend', label: 'Suspended', hint: 'No jobs are created until the schedule is resumed.' })}
        </div>
      ),
    },
    agentSection,
    {
      id: 'section-runs',
      group: SETTINGS_GROUP,
      title: 'Concurrency and History',
      description: 'Concurrent, delayed and rejected runs, and job retention.',
      hasError: !!shown.maxRetainedJobs || !!shown.startingDeadlineSeconds,
      setCount: countSet(policy !== 'Forbid', spec.maxRetainedJobs, spec.startingDeadlineSeconds, spec.skipOnFailure),
      render: () => (
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <FormField id="concurrencyPolicy" label="Concurrency Policy" hint={OVERLAP[policy]?.hint}>
              <Select
                id="concurrencyPolicy"
                value={policy}
                onChange={(concurrencyPolicy) => setSpec({ ...spec, concurrencyPolicy })}
                options={Object.entries(OVERLAP).map(([value, { label }]) => ({ value, label }))}
              />
            </FormField>
            {f.duration({ path: 'startingDeadlineSeconds', label: 'Start Deadline', base: 'seconds', error: shown.startingDeadlineSeconds, hint: 'Runs delayed beyond this time are skipped. Default: unlimited.' })}
            {f.number({ path: 'maxRetainedJobs', label: 'Retained Jobs', min: 1, placeholder: 10, error: shown.maxRetainedJobs, hint: 'Maximum number of retained jobs. New runs are blocked until jobs are deleted.' })}
          </div>
          {f.check({ path: 'skipOnFailure', label: 'Skip Rejected Runs', hint: 'Does not create jobs that would be rejected, for example by quota.' })}
        </div>
      ),
    },
    ...optional,
  ];

  return (
    <>
      <FormShell
        kind="cronjob"
        mode={mode}
        title={initial ? `Edit ${initial.name}` : 'New Cron Job'}
        subtitle={isEdit ? 'Changes take effect with the next run.' : 'Recurring job on a schedule.'}
        breadcrumbs={
          initial
            ? [
                { label: 'Cron Jobs', to: '/cronjobs' },
                { label: initial.name, to: `/cronjobs/${initial.namespace}/${initial.name}` },
                { label: 'Edit' },
              ]
            : [{ label: 'Cron Jobs', to: '/cronjobs' }, { label: 'New Cron Job' }]
        }
        sections={sections}
        onSubmit={handleSubmit}
        onCancel={onCancel}
        submitLabel={isEdit ? 'Save Changes' : 'Create'}
        isSubmitting={mutation.isPending}
        isDirty={isEdit ? changes.length > 0 : !!(name || job.description || job.displayName)}
        changes={changes}
        open={openFields(errors, {
          prompt: JOB_SPEC_FIELDS.prompt,
          name: ['name', 'Name'],
          schedule: ['schedule', 'Schedule'],
          ...JOB_SPEC_FIELDS,
          startingDeadlineSeconds: ['startingDeadlineSeconds', 'Start Deadline'],
          maxRetainedJobs: ['maxRetainedJobs', 'Retained Jobs'],
        })}
        formError={mutation.error?.message ?? null}
      />
      {accessConfirmDialog}
    </>
  );
}
