import React, { useEffect, useMemo, useState } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';
import { useSearchParams } from 'react-router-dom';
import api, { CreateJobRequest, Job } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import FormShell, { FormSectionConfig } from './FormShell';
import AccessFormSection, { useAccessConfirm } from './AccessFormSection';
import JobOptionsForm, { JobOptions, emptyJobOptions, jobOptionsToRequest } from './JobOptionsForm';
import Select from './Select';
import QuotaCreateWarning from './QuotaCreateWarning';

type SourceType = 'agent' | 'template';

export interface JobFormProps {
  onSuccess: (job: Job) => void;
  onCancel: () => void;
}

const labelClass =
  'block text-[11px] font-display font-medium text-stone-500 dark:text-stone-400 uppercase tracking-wider mb-1.5';
const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-900 shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 dark:text-stone-200 placeholder:text-stone-400';
const monoInputClass = `${inputClass} font-mono placeholder:font-body`;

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
  const [description, setDescription] = useState('');
  const [attachJobId, setAttachJobId] = useState('');
  const [showValidation, setShowValidation] = useState(false);
  const [timeout, setTimeout] = useState('');
  const [sourceType, setSourceType] = useState<SourceType>('agent');
  const [selectedAgent, setSelectedAgent] = useState('');
  const [selectedTemplate, setSelectedTemplate] = useState('');
  const [jobOptions, setJobOptions] = useState<JobOptions>(emptyJobOptions);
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

  const { data: templatesData } = useQuery({
    queryKey: ['agenttemplates'],
    queryFn: () => api.listAllAgentTemplates(),
  });

  const [selectedAgentNs, selectedAgentName] = selectedAgent.includes('/')
    ? selectedAgent.split('/', 2)
    : [namespace, selectedAgent];

  const { data: workerJobsData, isLoading: workerJobsLoading } = useQuery({
    queryKey: ['agent-worker-jobs', selectedAgentNs, selectedAgentName],
    queryFn: () => api.getAgentWorkerJobs(selectedAgentNs, selectedAgentName),
    enabled: sourceType === 'agent' && !!selectedAgentName,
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
      setSourceType('agent');
      setSelectedAgent(agentParam);
      const agentNs = agentParam.split('/')[0];
      if (agentNs) setNamespace(agentNs);
    }
    const templateParam = searchParams.get('template');
    if (templateParam) {
      setSourceType('template');
      setSelectedTemplate(templateParam);
      const templateNs = templateParam.split('/')[0];
      if (templateNs) setNamespace(templateNs);
    }
  }, [searchParams]);

  useEffect(() => {
    if (rerunJob) {
      if (rerunJob.description) setDescription(rerunJob.description);
      if (rerunJob.agentRef) {
        setSourceType('agent');
        setSelectedAgent(`${rerunJob.namespace}/${rerunJob.agentRef.name}`);
        setNamespace(rerunJob.namespace);
      }
      if (rerunJob.templateRef) {
        setSourceType('template');
        setSelectedTemplate(`${rerunJob.namespace}/${rerunJob.templateRef.name}`);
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
    if (sourceType !== 'agent' || !selectedAgent) return undefined;
    return agentsData?.agents.find((a) => `${a.namespace}/${a.name}` === selectedAgent);
  }, [sourceType, selectedAgent, agentsData?.agents]);

  const availableTemplates = useMemo(() => {
    if (!templatesData?.templates) return [];
    return templatesData.templates.filter((t) => t.namespace === namespace);
  }, [templatesData?.templates, namespace]);

  const handleNamespaceChange = (newNamespace: string) => {
    setNamespace(newNamespace);
    setGlobalNamespace(newNamespace);
    if (selectedAgent) {
      const agent = agentsData?.agents.find((a) => `${a.namespace}/${a.name}` === selectedAgent);
      if (agent && agent.namespace !== newNamespace) setSelectedAgent('');
    }
    if (selectedTemplate) {
      const tmpl = templatesData?.templates.find(
        (t) => `${t.namespace}/${t.name}` === selectedTemplate,
      );
      if (tmpl && tmpl.namespace !== newNamespace) setSelectedTemplate('');
    }
  };

  const handleSourceTypeChange = (newType: SourceType) => {
    setSourceType(newType);
    if (newType === 'agent') {
      setSelectedTemplate('');
    } else {
      setSelectedAgent('');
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
    if (sourceType === 'agent' && !selectedAgent) e.target = 'Select an Agent';
    if (sourceType === 'template' && !selectedTemplate) e.target = 'Select an Agent Template';
    if (!description.trim() && !(attachJobId.trim() && sourceType === 'agent')) {
      e.description = 'Description is required unless attaching an existing worker job.';
    }
    return e;
  }, [namespace, sourceType, selectedAgent, selectedTemplate, description, attachJobId]);

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    if (Object.keys(errors).length > 0) return;

    const job: CreateJobRequest = {};
    if (name.trim()) job.name = name.trim();
    if (description) job.description = description;
    if (attachJobId && sourceType === 'agent') job.attach = { jobId: attachJobId.trim() };
    if (timeout.trim()) job.timeout = timeout.trim();
    if ((access.roles?.length ?? 0) > 0 || (access.rules?.length ?? 0) > 0) {
      job.access = access;
    }

    Object.assign(job, jobOptionsToRequest(jobOptions));

    if (sourceType === 'agent' && selectedAgent) {
      const agent = agentsData?.agents.find((a) => `${a.namespace}/${a.name}` === selectedAgent);
      if (agent) job.agentRef = { name: agent.name };
    }

    if (sourceType === 'template' && selectedTemplate) {
      const tmpl = templatesData?.templates.find(
        (t) => `${t.namespace}/${t.name}` === selectedTemplate,
      );
      if (tmpl) job.templateRef = { name: tmpl.name };
    }

    confirmAccess(access, namespace, undefined, () => {
      createMutation.mutate(job);
    });
  };

  const validationSummary = showValidation ? Object.values(errors) : [];
  const isDirty = Boolean(name || description || selectedAgent || selectedTemplate || timeout || attachJobId);

  const sections: FormSectionConfig[] = [
    {
      id: 'section-basics',
      title: 'Job Basics',
      description: 'Target agent or template, prompt, and optional job name.',
      hasError: showValidation && Boolean(errors.namespace || errors.target || errors.description),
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
              <label htmlFor="name" className={labelClass}>
                Job Name <span className="normal-case tracking-normal text-stone-400">(optional)</span>
              </label>
              <input
                type="text"
                id="name"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="Auto-generated if left empty"
                className={monoInputClass}
              />
            </div>
          </div>

          <div>
            <span className={labelClass}>Execution Target</span>
            <div className="inline-flex rounded-lg border border-stone-200 dark:border-stone-700 p-0.5 bg-stone-50 dark:bg-stone-800/60 mb-3">
              <button
                type="button"
                onClick={() => handleSourceTypeChange('agent')}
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
                onClick={() => handleSourceTypeChange('template')}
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
                  <p className="mt-1 text-xs text-stone-400 dark:text-stone-500">
                    {availableAgents.length} {availableAgents.length === 1 ? 'agent' : 'agents'} available
                  </p>
                )}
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
                  placeholder={
                    !namespace
                      ? 'Select a namespace first...'
                      : availableTemplates.length === 0
                        ? 'No templates in this namespace'
                        : 'Select a template...'
                  }
                />
                {showValidation && errors.target && (
                  <p className="mt-1 text-xs text-red-600 dark:text-red-400">{errors.target}</p>
                )}
              </div>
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
            <p className="mt-1.5 text-xs text-stone-400 dark:text-stone-500">
              Jobs are immutable after creation; use Retry with a new prompt on the Job detail page to iterate.
            </p>
          </div>
        </div>
      ),
    },
    {
      id: 'section-scheduling',
      title: 'Scheduling and Attach',
      description: 'Optional timeout or attach to an existing worker job.',
      render: () => (
        <div className="space-y-4">
          {sourceType === 'agent' && (
            <div>
              <label htmlFor="attach-job-id" className={labelClass}>
                Attach Existing Worker Job{' '}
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
                      ? 'Loading worker jobs...'
                      : 'Select a worker job (optional)...'
                }
                options={workerJobOptions}
              />
            </div>
          )}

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
            <p className="mt-1.5 text-xs text-stone-400 dark:text-stone-500">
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
        <JobOptionsForm value={jobOptions} onChange={setJobOptions} namespace={namespace} />
      ),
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
