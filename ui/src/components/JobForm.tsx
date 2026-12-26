import React, { useEffect, useMemo, useState } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';
import { useSearchParams } from 'react-router-dom';
import api, {
  agentHostsJobs,
  CreateJobRequest,
  Job,
  type AssemblySkillInput,
  type ConfigMapKeySelectorInput,
  type ContextItem,
  type RunGrantsInput,
} from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import FormShell, { FormSectionConfig, countSet } from './FormShell';
import AccessFormSection, { useAccessConfirm } from './AccessFormSection';
import JobOptionsForm, { jobOptionsAdvancedValues, JobOptions, emptyJobOptions, jobOptionsToRequest } from './JobOptionsForm';
import ContextsEditor, { cleanContextItem } from './ContextsEditor';
import SkillsEditor from './SkillsEditor';
import MCPServersEditor, { mcpInputsToRows, mcpRowsToInputs, MCPServerRow } from './MCPServersEditor';
import SandboxGrantsEditor from './SandboxGrantsEditor';
import InstructionsEditor from './InstructionsEditor';
import Select from './Select';
import QuotaCreateWarning from './QuotaCreateWarning';
import { toTitleCase } from '../lib/conditions';
import { labelClass, inputClass, monoInputClass } from '../lib/formStyles';

export interface JobFormProps {
  onSuccess: (job: Job) => void;
  onCancel: () => void;
}

const DNS_NAME_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

export default function JobForm({ onSuccess, onCancel }: JobFormProps) {
  const { addToast } = useToast();
  const [searchParams] = useSearchParams();
  const { namespace: globalNamespace, isAllNamespaces } = useNamespace();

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
  const [grants, setGrants] = useState<RunGrantsInput>({});
  const [skills, setSkills] = useState<AssemblySkillInput[]>([]);
  const [mcpServers, setMcpServers] = useState<MCPServerRow[]>([]);
  const [instructions, setInstructions] = useState<ConfigMapKeySelectorInput>({});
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
        const statusLabel = j.status ? toTitleCase(j.status) : 'Unknown';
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
      (agent) => agent.namespace === namespace && agentHostsJobs(agent),
    );
  }, [agentsData?.agents, namespace]);

  const selectedAgentObj = useMemo(() => {
    if (!selectedAgent) return undefined;
    return agentsData?.agents.find((a) => `${a.namespace}/${a.name}` === selectedAgent);
  }, [selectedAgent, agentsData?.agents]);

  // The projects belong to the agent: another agent starts with an empty choice.
  const handleAgentChange = (next: string) => {
    if (next === selectedAgent) return;
    setSelectedAgent(next);
    setJobOptions((o) => ({ ...o, project: '', repository: '', gitRef: '' }));
  };

  const handleNamespaceChange = (newNamespace: string) => {
    setNamespace(newNamespace);
    if (selectedAgent) {
      const agent = agentsData?.agents.find((a) => `${a.namespace}/${a.name}` === selectedAgent);
      if (agent && agent.namespace !== newNamespace) handleAgentChange('');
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
    if (!jobOptions.project) e.project = 'Select a Project';
    if (name.trim() && !DNS_NAME_RE.test(name.trim())) {
      e.name = 'Name must be lowercase alphanumeric and hyphens (DNS label).';
    }
    if (!description.trim() && !attachJobId.trim()) {
      e.description = 'Description is required unless attaching an existing job.';
    }
    return e;
  }, [namespace, selectedAgent, jobOptions.project, name, description, attachJobId]);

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
    if ((grants.roPaths?.length ?? 0) > 0 || (grants.rwPaths?.length ?? 0) > 0 || (grants.env?.length ?? 0) > 0) {
      job.grants = grants;
    }
    if (skills.length > 0) job.skills = skills;
    const mcp = mcpRowsToInputs(mcpServers);
    if (mcp.length > 0) job.mcpServers = mcp;
    const instr = {
      name: instructions.name?.trim() || undefined,
      key: instructions.key?.trim() || undefined,
      optional: instructions.optional,
    };
    if (instr.name || instr.key) job.instructions = instr;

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
  const isDirty = Boolean(
    name || displayName || description || selectedAgent || timeout || attachJobId ||
    contexts.length > 0 || skills.length > 0 || mcpServers.length > 0 ||
    (grants.roPaths?.length ?? 0) > 0 || (grants.rwPaths?.length ?? 0) > 0 || (grants.env?.length ?? 0) > 0 ||
    instructions.name?.trim() || instructions.key?.trim(),
  );

  const sections: FormSectionConfig[] = [
    {
      id: 'section-basics',
      title: 'Job',
      description: 'Agent, project and prompt.',
      hasError: showValidation && Boolean(errors.namespace || errors.target || errors.project || errors.description),
      render: () => (
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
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
                    'Name: …'
                  ) : previewError ? (
                    <span className="text-red-600 dark:text-red-400">
                      {previewError instanceof Error && previewError.message
                        ? previewError.message
                        : 'Could not compute the object name.'}
                    </span>
                  ) : (
                    <>
                      Name:{' '}
                      <code className="font-mono">{previewName || '…'}</code>
                    </>
                  )}
                </p>
              )}
            </div>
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
                label: `${a.namespace}/${a.name}`,
              }))}
              placeholder={
                !namespace
                  ? 'Select a namespace first...'
                  : availableAgents.length === 0
                    ? 'No agents hosting jobs in this namespace'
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
          <JobOptionsForm
            part="source"
            projectError={showValidation ? errors.project : undefined}
            value={jobOptions}
            onChange={setJobOptions}
            namespace={namespace}
            agent={selectedAgentObj}
          />
          <div>
            <label htmlFor="description" className={`${labelClass} after:content-['_*'] after:text-red-500`}>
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
      advanced: {
        setCount: countSet(
          name, timeout, attachJobId,
        ),
        hasError: showValidation && Boolean(errors.name),
        render: () => (
          <div className="space-y-4">
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <div>
                <label htmlFor="name" className={labelClass}>
                  Name <span className="normal-case tracking-normal text-stone-400">(optional)</span>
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
                  className={`${monoInputClass}`}
                />
                <p className="mt-1.5 text-xs text-stone-400">
                  Maximum execution time. Timer starts when the job begins running.
                </p>
              </div>
            </div>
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
          </div>
        ),
      },
    },
    {
      id: 'section-options',
      title: 'Model and Execution',
      description: 'Model of the job and how it runs.',
      render: () => (
        <JobOptionsForm
          part="model"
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
      description: 'Inline sources injected into the job context.',
      render: () => <ContextsEditor items={contexts} onChange={setContexts} />,
    },
    {
      id: 'section-grants',
      title: 'Sandbox Grants',
      description: 'Additional paths and environment variables exposed inside the sandbox.',
      render: () => <SandboxGrantsEditor value={grants} onChange={setGrants} idPrefix="job-grants" />,
    },
    {
      id: 'section-skills',
      title: 'Skills',
      description: 'Git repositories with SKILL.md folders added to the job.',
      render: () => <SkillsEditor items={skills} onChange={setSkills} />,
    },
    {
      id: 'section-mcp-servers',
      title: 'MCP Servers',
      description: 'Model Context Protocol servers attached to the job.',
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
      description: 'A ConfigMap key with instructions for this job.',
      render: () => <InstructionsEditor value={instructions} onChange={setInstructions} idPrefix="job-instructions" />,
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
      submitLabel="Create"
      isSubmitting={createMutation.isPending}
      isDirty={isDirty}
      validationSummary={validationSummary}
      formError={createMutation.isError ? (createMutation.error as Error).message : null}
    />
    {accessConfirmDialog}
    </>
  );
}
