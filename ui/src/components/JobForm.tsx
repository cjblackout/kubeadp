import React, { useEffect, useState } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';
import { useSearchParams } from 'react-router-dom';
import api, { type Job } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { JOB_SPEC_FIELDS, cleanJobSpec, jobSections, jobSpecErrors, type JobSpecInput } from '../forms/jobSections';
import { useAccessConfirm } from './AccessFormSection';
import { useAgent } from './AgentPicker';
import FormShell, { openFields } from './FormShell';
import NameField, { nameError } from './NameField';

export interface JobFormProps {
  onSuccess: (job: Job) => void;
  onCancel: () => void;
}

export default function JobForm({ onSuccess, onCancel }: JobFormProps) {
  const { addToast } = useToast();
  const [searchParams] = useSearchParams();
  const { namespace: filter, isAllNamespaces } = useNamespace();
  const agentNamespace = searchParams.get('namespace') ?? (isAllNamespaces ? '' : filter);

  const [name, setName] = useState('');
  const [agentKey, setAgentKey] = useState(() => searchParams.get('agent') ?? '');
  const [spec, setSpec] = useState<JobSpecInput>({});
  const [showValidation, setShowValidation] = useState(false);
  const { requestConfirm: confirmAccess, accessConfirmDialog } = useAccessConfirm();
  const { agent } = useAgent(agentKey);
  const [namespace, agentName = ''] = agentKey.split('/');

  const rerunName = searchParams.get('rerun');
  const { data: rerun } = useQuery({
    queryKey: ['job', agentNamespace, rerunName],
    queryFn: () => api.getJob(agentNamespace, rerunName!),
    enabled: !!rerunName && !!agentNamespace,
  });
  useEffect(() => {
    if (!rerun) return;
    if (rerun.agentRef) setAgentKey(`${rerun.namespace}/${rerun.agentRef.name}`);
    setSpec((s) => ({
      ...s,
      description: rerun.description ?? s.description,
      project: rerun.project ?? '',
      repository: rerun.repository ?? '',
      model: rerun.model || rerun.worker?.model || '',
    }));
  }, [rerun]);

  const createMutation = useMutation({
    mutationFn: () => api.createJob(namespace, { ...cleanJobSpec(spec, agentName), name: name.trim() || undefined }),
    onSuccess: (job) => {
      addToast(`Job "${job.displayName || job.name}" created`, 'success');
      onSuccess(job);
    },
    onError: (err: Error) => addToast(`Failed to create job: ${err.message}`, 'error'),
  });

  const errors = jobSpecErrors(spec, agentKey);
  const wrongName = nameError(name);
  if (wrongName) errors.name = wrongName;
  const shown: Record<string, string> = showValidation ? errors : {};

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    if (Object.keys(errors).length > 0) return;
    confirmAccess(spec.access ?? {}, namespace, undefined, () => createMutation.mutate());
  };

  const { task, agent: agentSection, optional } = jobSections({
    spec,
    onChange: setSpec,
    agentKey,
    onAgentKeyChange: setAgentKey,
    agentNamespace,
    agent,
    errors: shown,
    promptPlaceholder: 'Fix the login redirect in src/auth and add a test for it.',
    names: (
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
        <NameField
          id="displayName"
          nameId="name"
          resource="jobs"
          namespace={namespace}
          agent={agentName}
          displayName={spec.displayName ?? ''}
          onDisplayNameChange={(displayName) => setSpec({ ...spec, displayName })}
          name={name}
          onNameChange={setName}
          placeholder="Login fix"
          nameError={shown.name}
        />
      </div>
    ),
  });

  return (
    <>
      <FormShell
        kind="job"
        mode="create"
        title="New Job"
        subtitle="Single run with one prompt. Jobs are immutable after creation and can be retried with a new prompt."
        breadcrumbs={[{ label: 'Jobs', to: '/jobs' }, { label: 'New Job' }]}
        sections={[task, agentSection, ...optional]}
        onSubmit={handleSubmit}
        onCancel={onCancel}
        submitLabel="Create"
        isSubmitting={createMutation.isPending}
        isDirty={!!(name || spec.description || spec.displayName)}
        open={openFields(errors, { ...JOB_SPEC_FIELDS, name: ['name', 'Name'] })}
        formError={createMutation.error?.message ?? null}
      />
      {accessConfirmDialog}
    </>
  );
}
