import React, { useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import api, { type CreateCronJobRequest, type CronJob } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { number, specChanges, specPatch, text } from '../forms/spec';
import { inputClass, invalidClass, monoInputClass } from '../lib/formStyles';
import { describeCronExpression, validateCronExpression } from '../utils/cron';
import { useAccessConfirm } from './AccessFormSection';
import { useAgent } from './AgentPicker';
import Checkbox from './Checkbox';
import CronScheduleEditor from './CronScheduleEditor';
import DurationInput from './DurationInput';
import FormField from './FormField';
import FormShell, { countSet, openFields, type FormSectionConfig } from './FormShell';
import {
  JOB_SPEC_FIELDS,
  jobSpecErrors,
  jobSpecFromStored,
  jobSpecSections,
  jobSpecSummary,
  jobSpecToRequest,
} from './JobSpecForm';
import { nameError } from './NameField';
import { SETTINGS_GROUP } from './RunInputs';
import Select from './Select';

export interface CronJobFormProps {
  mode: 'create' | 'edit';
  initial?: CronJob;
  namespace?: string;
  onSuccess: (cj: CronJob) => void;
  onCancel: () => void;
}

const OVERLAP: Record<string, { label: string; hint: string }> = {
  Forbid: { label: 'Skip the new run', hint: 'The running job continues. The new run is skipped.' },
  Allow: { label: 'Allow concurrent runs', hint: 'Multiple jobs can run concurrently.' },
  Replace: { label: 'Replace the running job', hint: 'The running job is stopped and replaced by the new run.' },
};

const LOCAL_ZONE = Intl.DateTimeFormat().resolvedOptions().timeZone;

/** UTC, the zone of the browser, then all others. */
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

const wrongCount = (value: string) =>
  value.trim() && !(/^\d+$/.test(value.trim()) && Number(value) >= 1)
    ? 'Must be a whole number of at least 1.'
    : undefined;

export default function CronJobForm({ mode, initial, namespace: fixedNamespace, onSuccess, onCancel }: CronJobFormProps) {
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const { namespace: filter, isAllNamespaces } = useNamespace();
  const isEdit = mode === 'edit';
  const agentNamespace = initial?.namespace ?? fixedNamespace ?? (isAllNamespaces ? '' : filter);

  const stored = (initial?.spec ?? {}) as Record<string, any>;
  const storedJobSpec = (stored.jobTemplate?.spec ?? initial?.jobTemplate?.spec ?? {}) as Record<string, any>;

  const [name, setName] = useState(initial?.name ?? '');
  const [schedule, setSchedule] = useState(initial?.schedule ?? '0 9 * * 1-5');
  const [timeZone, setTimeZone] = useState(initial?.timeZone ?? '');
  const [concurrencyPolicy, setConcurrencyPolicy] = useState(initial?.concurrencyPolicy || 'Forbid');
  const [maxRetainedJobs, setMaxRetainedJobs] = useState(
    initial?.maxRetainedJobs != null ? String(initial.maxRetainedJobs) : '',
  );
  const [startingDeadlineSeconds, setStartingDeadlineSeconds] = useState(
    initial?.startingDeadlineSeconds != null ? String(initial.startingDeadlineSeconds) : '',
  );
  const [suspend, setSuspend] = useState(Boolean(initial?.suspend));
  const [skipOnFailure, setSkipOnFailure] = useState(Boolean(stored.skipOnFailure));
  const [job, setJob] = useState(() => jobSpecFromStored(storedJobSpec, initial?.namespace));
  const [showValidation, setShowValidation] = useState(false);
  const { requestConfirm: confirmAccess, accessConfirmDialog } = useAccessConfirm();
  const { agent } = useAgent(job.agent);
  const namespace = initial?.namespace ?? (job.agent.split('/')[0] || agentNamespace);

  const scheduleFields = () => ({
    schedule: schedule.trim(),
    timeZone: text(timeZone),
    concurrencyPolicy,
    maxRetainedJobs: number(maxRetainedJobs),
    startingDeadlineSeconds: number(startingDeadlineSeconds),
    suspend,
    skipOnFailure,
  });
  // Fields this form does not show are carried along, so an edit never drops them.
  const buildSpec = () => ({
    ...stored,
    ...scheduleFields(),
    jobTemplate: { ...stored.jobTemplate, spec: { ...storedJobSpec, ...jobSpecToRequest(job) } },
  });
  const [original] = useState(buildSpec);

  const mutation = useMutation({
    mutationFn: () => {
      if (initial) {
        return api.patchCronJob(initial.namespace, initial.name, {
          generation: initial.generation,
          spec: specPatch(original, buildSpec()),
        });
      }
      const payload: CreateCronJobRequest = { name: text(name), ...scheduleFields(), ...jobSpecToRequest(job) };
      return api.createCronJob(namespace, payload);
    },
    onSuccess: (cj) => {
      queryClient.invalidateQueries({ queryKey: ['cronjobs'] });
      queryClient.invalidateQueries({ queryKey: ['cronjob', cj.namespace, cj.name] });
      addToast(`Cron job "${cj.name}" ${isEdit ? 'updated' : 'created'} successfully`, 'success');
      onSuccess(cj);
    },
    onError: (err: Error) => {
      addToast(`Failed to ${isEdit ? 'update' : 'create'} cron job: ${err.message}`, 'error');
    },
  });

  const errors: Record<string, string> = { ...jobSpecErrors(job) };
  const wrong: Record<string, string | null | undefined> = {
    schedule: validateCronExpression(schedule),
    name: isEdit ? undefined : nameError(name),
    maxRetainedJobs: wrongCount(maxRetainedJobs),
    startingDeadlineSeconds: wrongCount(startingDeadlineSeconds),
  };
  for (const [key, message] of Object.entries(wrong)) if (message) errors[key] = message;
  const shown: Record<string, string> = showValidation ? errors : {};
  const changes = isEdit ? specChanges(original, buildSpec()) : [];

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    if (Object.keys(errors).length > 0) return;
    confirmAccess(job.inputs.access, namespace, storedJobSpec.access ?? undefined, () => mutation.mutate());
  };

  const { task, agent: agentSection, optional } = jobSpecSections({
    value: job,
    onChange: setJob,
    agentNamespace,
    agent,
    errors: shown,
    promptPlaceholder: 'Review the commits of the last day and list the risky ones.',
    names: (
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
        <FormField
          id="name"
          label="Name"
          error={shown.name}
          hint={isEdit ? 'Immutable after creation.' : 'Name of the cron job. Default: generated.'}
        >
          <input
            type="text"
            id="name"
            value={name}
            disabled={isEdit}
            onChange={(e) => setName(e.target.value)}
            placeholder="nightly-review"
            className={shown.name ? `${monoInputClass} ${invalidClass}` : monoInputClass}
          />
        </FormField>
        <FormField id="displayName" label="Job Display Name">
          <input
            type="text"
            id="displayName"
            value={job.displayName}
            onChange={(e) => setJob({ ...job, displayName: e.target.value })}
            placeholder="Nightly review"
            className={inputClass}
          />
        </FormField>
      </div>
    ),
  });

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
              <Select id="timeZone" value={timeZone} onChange={setTimeZone} options={timeZones(timeZone)} placeholder="UTC" />
            </FormField>
          </div>
          <FormField id="schedule" label="Frequency" required>
            <CronScheduleEditor id="schedule" value={schedule} onChange={setSchedule} timeZone={timeZone} />
          </FormField>
          <Checkbox
            id="suspend"
            checked={suspend}
            onChange={setSuspend}
            label="Suspended"
            hint="No jobs are created until the schedule is resumed."
          />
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
      setCount: countSet(concurrencyPolicy !== 'Forbid', maxRetainedJobs, startingDeadlineSeconds, skipOnFailure),
      render: () => (
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <FormField id="concurrencyPolicy" label="Concurrency Policy" hint={OVERLAP[concurrencyPolicy]?.hint}>
              <Select
                id="concurrencyPolicy"
                value={concurrencyPolicy}
                onChange={setConcurrencyPolicy}
                options={Object.entries(OVERLAP).map(([value, { label }]) => ({ value, label }))}
              />
            </FormField>
            <FormField
              id="startingDeadlineSeconds"
              label="Start Deadline"
              error={shown.startingDeadlineSeconds}
              hint="Runs delayed beyond this time are skipped. Default: unlimited."
            >
              <DurationInput
                id="startingDeadlineSeconds"
                label="Start Deadline"
                base="seconds"
                value={startingDeadlineSeconds}
                onChange={setStartingDeadlineSeconds}
                invalid={!!shown.startingDeadlineSeconds}
              />
            </FormField>
            <FormField
              id="maxRetainedJobs"
              label="Retained Jobs"
              error={shown.maxRetainedJobs}
              hint="Maximum number of retained jobs. New runs are blocked until jobs are deleted."
            >
              <input
                type="number"
                id="maxRetainedJobs"
                min={1}
                value={maxRetainedJobs}
                onChange={(e) => setMaxRetainedJobs(e.target.value)}
                placeholder="10"
                className={shown.maxRetainedJobs ? `${inputClass} ${invalidClass}` : inputClass}
              />
            </FormField>
          </div>
          <Checkbox
            id="skipOnFailure"
            checked={skipOnFailure}
            onChange={setSkipOnFailure}
            label="Skip Rejected Runs"
            hint="Does not create jobs that would be rejected, for example by quota."
          />
        </div>
      ),
    },
    ...optional,
  ];

  const when = describeCronExpression(schedule);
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
                { label: initial.namespace, isNamespace: true },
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
        isDirty={isEdit ? changes.length > 0 : !!(name || job.prompt || job.displayName)}
        changes={changes}
        open={openFields(errors, {
          prompt: JOB_SPEC_FIELDS.prompt,
          name: ['name', 'Name'],
          schedule: ['schedule', 'Schedule'],
          ...JOB_SPEC_FIELDS,
          startingDeadlineSeconds: ['startingDeadlineSeconds', 'Start Deadline'],
          maxRetainedJobs: ['maxRetainedJobs', 'Retained Jobs'],
        })}
        summary={[when, jobSpecSummary(job)].filter(Boolean).join(' · ')}
        formError={mutation.error?.message ?? null}
      />
      {accessConfirmDialog}
    </>
  );
}
