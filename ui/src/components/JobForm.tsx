import React, { useEffect, useMemo, useState } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';
import { useSearchParams } from 'react-router-dom';
import api, { CreateJobRequest, Job, type ContextItem } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import FormShell, { FormSectionConfig } from './FormShell';
import AccessFormSection, { useAccessConfirm } from './AccessFormSection';
import JobOptionsForm, { JobOptions, emptyJobOptions, jobOptionsToRequest } from './JobOptionsForm';
import ContextsEditor, { cleanContextItem } from './ContextsEditor';
import Select from './Select';
import QuotaCreateWarning from './QuotaCreateWarning';

export interface JobFormProps {
  onSuccess: (job: Job) => void;
  onCancel: () => void;
}

const labelClass =
  'block text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider mb-1.5';
const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 bg-white shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 placeholder:text-stone-400';
const monoInputClass = `${inputClass} font-mono placeholder:font-body`;
const DNS_NAME_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

export default function JobForm({ onSuccess, onCancel }: JobFormProps) {
  const { addToast } = useToast();
  const [searchParams] = useSearchParams();
  const { namespace: globalNamespace, isAllNamespaces, setNamespace: setGlobalNamespace } = useNamespace();

  const [namespace, setNamespace] = useState(() => {
    const nsParam = searchParams.get('namespace');
    if (nsParam) return nsParam;
    const agentParam = searchParams.get('agent');
    if (agentParam) {
      const agentNs = agentParam.split('/')[0];
      if (agentNs) return agentNs;
    }
    return isAllNamespaces ? 'default' : (globalNamespace || 'default');
  });
  const [name, setName] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [description, setDescription] = useState('');
  const [attachJobId, setAttachJobId] = useState('');
  const [showValidation, setShowValidation] = useState(false);
  const [timeout, setTimeout] = useState('');
  const [selectedAgent, setSelectedAgent] = useState('');
  const [jobOptions, setJobOptions] = useState<JobOptions>(emptyJobOptions);
  const [contexts, setContexts] = useState<ContextItem[]>([]);
  const [access, setAccess] = useState<{ roles?: import('../api/client').AccessRoleRef[]; rules?: import('../api/client').AccessRule[] }>({
    roles: [],
    rules: [],
  });
  const { requestConfirm: confirmAccess, accessConfirmDialog } = useAccessConfirm();

  const { data: namespacesData } = useQuery({
    queryKey: ['namespaces'],
    queryFn: () => api.getNamespaces(),
  });

  const { data: agentsData } = useQuery({
    queryKey: ['agents'],
    queryFn: () => api.listAllAgents(),
  });

  const [selectedAgentNs, selectedAgentName] = selectedAgent.includes('/')
    ? selectedAgent.split('/', 2)
    : [namespace, selectedAgent];

  const { data: previewData, isFetching: previewFetching, error: previewError } = useQuery<{ name: string }>({
    queryKey: ['name-preview', namespace, 'jobs', displayName, selectedAgentName],
    queryFn: () =>
      api.previewObjectName(namespace, 'jobs', displayName.trim(), selectedAgentName.trim()),
    enabled: !!selectedAgentName && !!displayName.trim() && !name.trim(),
    retry: false,
  });
  const previewName = name.trim() ? name.trim() : (previewData?.name ?? '');

  const { data: workerJobsData, isLoading: workerJobsLoading } = useQuery({
    queryKey: ['agent-worker-jobs', selectedAgentNs, selectedAgentName],
    queryFn: () => api.getAgentWorkerJobs(selectedAgentNs, selectedAgentName),
    enabled: !!selectedAgentName,
  });

  const workerJobOptions = useMemo(() => {
    const jobs = (workerJobsData || [])
      .filter((j) => j.status?.toLowerCase() !== 'deleted')
      .slice()
      .sort((a, b) => {
        const ta = a.created_at ? Date.parse(a.created_at) : 0;
        const tb = b.created_at ? Date.parse(b.created_at) : 0;
        return tb - ta;
      });
    return [
      { value: '', label: 'None (start a new job)' },
      ...jobs.map((j) => {
        const statusLabel = j.status
          ? j.status.charAt(0).toUpperCase() + j.status.slice(1).toLowerCase()
          : 'Unknown';
        const firstLine = j.prompt?.split('\n')[0]?.trim();
        const label = firstLine
          ? `${j.job_id} — ${statusLabel} — ${firstLine}`
          : `${j.job_id} — ${statusLabel}`;
        return { value: j.job_id, label };
      }),
    ];
  }, [workerJobsData]);

  const rerunJobName = searchParams.get('rerun');
  const rerunNamespace = searchParams.get('namespace') || namespace;
  const { data: rerunJob } = useQuery({
    queryKey: ['job', rerunNamespace, rerunJobName],
    queryFn: () => api.getJob(rerunNamespace, rerunJobName!),
    enabled: !!rerunJobName,
  });

  useEffect(() => {
    const agentParam = searchParams.get('agent');
    if (agentParam) {
      setSelectedAgent(agentParam);
      const agentNs = agentParam.split('/')[0];
      if (agentNs) setNamespace(agentNs);
    }
  }, [searchParams]);

  useEffect(() => {
    if (rerunJob) {
      if (rerunJob.description) setDescription(rerunJob.description);
      if (rerunJob.agentRef) {
        setSelectedAgent(`${rerunJob.namespace}/${rerunJob.agentRef.name}`);
        setNamespace(rerunJob.namespace);
      }
    }
  }, [rerunJob]);

  const availableAgents = useMemo(() => {
    if (!agentsData?.agents) return [];
    return agentsData.agents.filter(
      (agent) => agent.namespace === namespace && agent.role !== 'orchestrator',
    );
  }, [agentsData?.agents, namespace]);

  const selectedAgentObj = useMemo(() => {
    if (!selectedAgent) return undefined;
    return agentsData?.agents.find((a) => `${a.namespace}/${a.name}` === selectedAgent);
  }, [selectedAgent, agentsData?.agents]);

  const handleNamespaceChange = (newNamespace: string) => {
    setNamespace(newNamespace);
    setGlobalNamespace(newNamespace);
    if (selectedAgent) {
      const agent = agentsData?.agents.find((a) => `${a.namespace}/${a.name}` === selectedAgent);
      if (agent && agent.namespace !== newNamespace) setSelectedAgent('');
    }
  };

  const createMutation = useMutation({
    mutationFn: (job: CreateJobRequest) => api.createJob(namespace, job),
    onSuccess: (job) => {
      addToast(`Job "${job.name}" created successfully`, 'success');
      onSuccess(job);
    },
    onError: (err: Error) => {
      addToast(`Failed to create job: ${err.message}`, 'error');
    },
  });

  const errors = useMemo(() => {
    const e: Record<string, string> = {};
    if (!namespace) e.namespace = 'Namespace is required';
    if (!selectedAgent) e.target = 'Select an Agent';
    if (name.trim() && !DNS_NAME_RE.test(name.trim())) {
      e.name = 'Name must be lowercase alphanumeric and hyphens (DNS label).';
    }
    if (!description.trim() && !attachJobId.trim()) {
      e.description = 'Description is required unless attaching an existing job.';
    }
    return e;
  }, [namespace, selectedAgent, name, description, attachJobId]);

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    if (Object.keys(errors).length > 0) return;

    const job: CreateJobRequest = {};
    if (name.trim()) job.name = name.trim();
    if (displayName.trim()) job.displayName = displayName.trim();
    if (description) job.description = description;
    if (attachJobId) job.attach = { jobId: attachJobId.trim() };
    if (timeout.trim()) job.timeout = timeout.trim();
    if ((access.roles?.length ?? 0) > 0 || (access.rules?.length ?? 0) > 0) {
      job.access = access;
    }
    const cleanedContexts = contexts.map((c) => cleanContextItem(c)).filter((c) => c.type && (c.name?.trim() || c.text?.trim() || c.configMap?.name?.trim() || c.git?.repository?.trim() || c.url?.source?.trim() || c.skill?.repository?.trim()));
    if (cleanedContexts.length > 0) job.contexts = cleanedContexts;

    Object.assign(job, jobOptionsToRequest(jobOptions));

    if (selectedAgent) {
      const agent = agentsData?.agents.find((a) => `${a.namespace}/${a.name}` === selectedAgent);
      if (agent) job.agentRef = { name: agent.name };
    }

    confirmAccess(access, namespace, undefined, () => {
      createMutation.mutate(job);
    });
  };

  const validationSummary = showValidation ? Object.values(errors) : [];
  const isDirty = Boolean(name || displayName || description || selectedAgent || timeout || attachJobId || contexts.length > 0);

  const sections: FormSectionConfig[] = [
    {
      id: 'section-basics',
      title: 'Job Basics',
      description: 'Agent, prompt, and optional job name.',
      hasError: showValidation && Boolean(errors.namespace || errors.target || errors.description || errors.name),
      render: () => (
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div>
              <label htmlFor="namespace" className={labelClass}>
                Namespace
              </label>
              <Select
                id="namespace"
                value={namespace}
                onChange={handleNamespaceChange}
                options={(namespacesData?.namespaces || []).map((ns) => ({ value: ns, label: ns }))}
                placeholder="Select namespace..."
                required
              />
              {showValidation && errors.namespace && (
                <p className="mt-1 text-xs text-red-600 dark:text-red-400">{errors.namespace}</p>
              )}
            </div>

            <div>
              <label htmlFor="displayName" className={labelClass}>
                Display Name <span className="normal-case tracking-normal text-stone-400">(optional)</span>
              </label>
              <input
                type="text"
                id="displayName"
                value={displayName}
                onChange={(e) => setDisplayName(e.target.value)}
                placeholder="e.g. Release retro"
                className={inputClass}
              />
              {!name.trim() && displayName.trim() && (
                <p className="mt-1.5 text-xs text-stone-400">
                  {previewFetching ? (
                    'Object name: …'
                  ) : previewError ? (
                    <span className="text-red-600 dark:text-red-400">
                      Display name has no character usable in an object name.
                    </span>
                  ) : (
                    <>
                      Object name:{' '}
                      <code className="font-mono">{previewName || '…'}</code>
                    </>
                  )}
                </p>
              )}
            </div>

            <div>
              <label htmlFor="name" className={labelClass}>
                Job Name <span className="normal-case tracking-normal text-stone-400">(optional)</span>
              </label>
              <input
                type="text"
                id="name"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="Auto-generated if left empty"
                className={`${monoInputClass} ${showValidation && errors.name ? 'border-red-500' : ''}`}
              />
              {showValidation && errors.name && (
                <p className="mt-1 text-xs text-red-600 dark:text-red-400">{errors.name}</p>
              )}
              <p className="mt-1.5 text-xs text-stone-400">
                When set, this exact object name is used instead of the derived one.
              </p>
            </div>
          </div>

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
                label: `${a.namespace}/${a.name}`,
              }))}
              placeholder={
                !namespace
                  ? 'Select a namespace first...'
                  : availableAgents.length === 0
                    ? 'No worker agents in this namespace'
                    : 'Select an agent...'
              }
            />
            {availableAgents.length > 0 && (
              <p className="mt-1 text-xs text-stone-400">
                {availableAgents.length} {availableAgents.length === 1 ? 'agent' : 'agents'} available
              </p>
            )}
            {showValidation && errors.target && (
              <p className="mt-1 text-xs text-red-600 dark:text-red-400">{errors.target}</p>
            )}
          </div>

          {selectedAgentObj && (
            <QuotaCreateWarning
              quotaStatus={selectedAgentObj.quotaStatus}
              agentLabel={selectedAgentObj.name}
            />
          )}

          <div>
            <label htmlFor="description" className={labelClass}>
              Description
            </label>
            <textarea
              id="description"
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              rows={8}
              required={!attachJobId}
              placeholder="Describe what you want the AI agent to do..."
              className={`${monoInputClass} ${
                showValidation && errors.description ? 'border-red-500' : ''
              }`}
            />
            {showValidation && errors.description && (
              <p className="mt-1 text-xs text-red-600 dark:text-red-400">{errors.description}</p>
            )}
            <p className="mt-1.5 text-xs text-stone-400">
              Jobs are immutable after creation; use Retry with a new prompt on the Job detail page to iterate.
            </p>
          </div>
        </div>
      ),
    },
    {
      id: 'section-scheduling',
      title: 'Scheduling and Attach',
      description: 'Optional timeout or attach to an existing job.',
      render: () => (
        <div className="space-y-4">
          <div>
            <label htmlFor="attach-job-id" className={labelClass}>
              Attach Existing Job{' '}
              <span className="normal-case tracking-normal text-stone-400">(optional)</span>
            </label>
            <Select
              id="attach-job-id"
              value={attachJobId}
              onChange={setAttachJobId}
              disabled={!selectedAgent || workerJobsLoading}
              placeholder={
                !selectedAgent
                  ? 'Select an agent first...'
                  : workerJobsLoading
                    ? 'Loading jobs...'
                    : 'Select a job (optional)...'
              }
              options={workerJobOptions}
            />
          </div>

          <div>
            <label htmlFor="timeout" className={labelClass}>
              Timeout <span className="normal-case tracking-normal text-stone-400">(optional)</span>
            </label>
            <input
              type="text"
              id="timeout"
              value={timeout}
              onChange={(e) => setTimeout(e.target.value)}
              placeholder="e.g. 30m, 1h, 2h30m"
              className={`${monoInputClass} max-w-xs`}
            />
            <p className="mt-1.5 text-xs text-stone-400">
              Maximum execution time. Timer starts when the job begins running.
            </p>
          </div>
        </div>
      ),
    },
    {
      id: 'section-options',
      title: 'Worker Options',
      description: 'Project, Git ref, model, effort, sandbox, and Hindsight memory.',
      render: () => (
        <JobOptionsForm value={jobOptions} onChange={setJobOptions} namespace={namespace} agent={selectedAgentObj} />
      ),
    },
    {
      id: 'section-contexts',
      title: 'Contexts',
      description: 'Inline sources injected into the job context.',
      render: () => <ContextsEditor items={contexts} onChange={setContexts} />,
    },
    {
      id: 'section-access',
      title: 'Access',
      description: 'Kubernetes roles and custom rules granted to this job.',
      render: () => (
        <AccessFormSection
          namespace={namespace}
          value={access}
          onChange={setAccess}
          idPrefix="job-access"
        />
      ),
    },
  ];

  return (
    <>
    <FormShell
      kind="job"
      mode="create"
      title="New Job"
      subtitle="Submit a new AI agent job (immutable after creation)"
      breadcrumbs={[
        { label: 'Jobs', to: '/jobs' },
        { label: 'New Job' },
      ]}
      sections={sections}
      onSubmit={handleSubmit}
      onCancel={onCancel}
      submitLabel="Create Job"
      isSubmitting={createMutation.isPending}
      isDirty={isDirty}
      validationSummary={validationSummary}
      formError={createMutation.isError ? (createMutation.error as Error).message : null}
    />
    {accessConfirmDialog}
    </>
  );
}
