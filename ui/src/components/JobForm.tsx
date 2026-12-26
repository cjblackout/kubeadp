import React, { useEffect, useState } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';
import { useSearchParams } from 'react-router-dom';
import api, { type Job } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { useAccessConfirm } from './AccessFormSection';
import { useAgent } from './AgentPicker';
import FormShell, { openFields } from './FormShell';
import {
  JOB_SPEC_FIELDS,
  jobSpecErrors,
  jobSpecFromStored,
  jobSpecSections,
  jobSpecSummary,
  jobSpecToRequest,
} from './JobSpecForm';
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
  const [state, setState] = useState(() => ({ ...jobSpecFromStored(), agent: searchParams.get('agent') ?? '' }));
  const [showValidation, setShowValidation] = useState(false);
  const { requestConfirm: confirmAccess, accessConfirmDialog } = useAccessConfirm();
  const { agent } = useAgent(state.agent);
  const [namespace, agentName = ''] = state.agent.split('/');

  const rerunName = searchParams.get('rerun');
  const { data: rerun } = useQuery({
    queryKey: ['job', agentNamespace, rerunName],
    queryFn: () => api.getJob(agentNamespace, rerunName!),
    enabled: !!rerunName && !!agentNamespace,
  });
  useEffect(() => {
    if (!rerun) return;
    setState((s) => ({
      ...s,
      prompt: rerun.description ?? s.prompt,
      agent: rerun.agentRef ? `${rerun.namespace}/${rerun.agentRef.name}` : s.agent,
      options: {
        ...s.options,
        project: rerun.project ?? '',
        repository: rerun.repository ?? '',
        model: rerun.model || rerun.worker?.model || '',
      },
    }));
  }, [rerun]);

  const createMutation = useMutation({
    mutationFn: () => api.createJob(namespace, { name: name.trim() || undefined, ...jobSpecToRequest(state) }),
    onSuccess: (job) => {
      addToast(`Job "${job.name}" created successfully`, 'success');
      onSuccess(job);
    },
    onError: (err: Error) => addToast(`Failed to create job: ${err.message}`, 'error'),
  });

  const errors = jobSpecErrors(state);
  const wrongName = nameError(name);
  if (wrongName) errors.name = wrongName;
  const shown: Record<string, string> = showValidation ? errors : {};

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    if (Object.keys(errors).length > 0) return;
    confirmAccess(state.inputs.access, namespace, undefined, () => createMutation.mutate());
  };

  const { task, agent: agentSection, optional } = jobSpecSections({
    value: state,
    onChange: setState,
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
          displayName={state.displayName}
          onDisplayNameChange={(displayName) => setState({ ...state, displayName })}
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
        isDirty={!!(name || state.prompt || state.displayName)}
        open={openFields(errors, { ...JOB_SPEC_FIELDS, name: ['name', 'Name'] })}
        summary={jobSpecSummary(state)}
        formError={createMutation.error?.message ?? null}
      />
      {accessConfirmDialog}
    </>
  );
}
