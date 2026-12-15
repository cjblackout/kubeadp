import React, { useState, useMemo, useEffect } from 'react';
import JobOptionsForm, { JobOptions, emptyJobOptions, jobOptionsToRequest } from '../components/JobOptionsForm';
import { Link, useNavigate, useSearchParams } from 'react-router-dom';
import { useQuery, useMutation } from '@tanstack/react-query';
import api, { CreateJobRequest } from '../api/client';
import { useToast } from '../contexts/ToastContext';
import { useNamespace } from '../contexts/NamespaceContext';
import Breadcrumbs from '../components/Breadcrumbs';
import CollapsibleSection from '../components/CollapsibleSection';
import Select from '../components/Select';
import QuotaCreateWarning from '../components/QuotaCreateWarning';

type SourceType = 'agent' | 'template';

function JobCreatePage() {
  const navigate = useNavigate();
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
    return isAllNamespaces ? '' : globalNamespace;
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
        const statusLabel = j.status ? j.status.charAt(0).toUpperCase() + j.status.slice(1).toLowerCase() : 'Unknown';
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
      if (agentNs) {
        setNamespace(agentNs);
      }
    }
    const templateParam = searchParams.get('template');
    if (templateParam) {
      setSourceType('template');
      setSelectedTemplate(templateParam);
      const templateNs = templateParam.split('/')[0];
      if (templateNs) {
        setNamespace(templateNs);
      }
    }
  }, [searchParams]);

  useEffect(() => {
    if (rerunJob) {
      if (rerunJob.description) {
        setDescription(rerunJob.description);
      }
      if (rerunJob.agentRef) {
        setSourceType('agent');
        const agentKey = `${rerunJob.namespace}/${rerunJob.agentRef.name}`;
        setSelectedAgent(agentKey);
        setNamespace(rerunJob.namespace);
      }
      if (rerunJob.templateRef) {
        setSourceType('template');
        const templateKey = `${rerunJob.namespace}/${rerunJob.templateRef.name}`;
        setSelectedTemplate(templateKey);
        setNamespace(rerunJob.namespace);
      }
    }
  }, [rerunJob]);

  const availableAgents = useMemo(() => {
    if (!agentsData?.agents) return [];
    return agentsData.agents.filter((agent) => agent.namespace === namespace && agent.role !== 'orchestrator');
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
      const agent = agentsData?.agents.find(
        (a) => `${a.namespace}/${a.name}` === selectedAgent
      );
      if (agent && agent.namespace !== newNamespace) {
        setSelectedAgent('');
      }
    }
    if (selectedTemplate) {
      const tmpl = templatesData?.templates.find(
        (t) => `${t.namespace}/${t.name}` === selectedTemplate
      );
      if (tmpl && tmpl.namespace !== newNamespace) {
        setSelectedTemplate('');
      }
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
      navigate(`/jobs/${job.namespace}/${job.name}`);
    },
    onError: (err: Error) => {
      addToast(`Failed to create job: ${err.message}`, 'error');
    },
  });

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    if (!isValid) {
      setShowValidation(true);
      const firstId =
        sourceType === 'agent' && !selectedAgent
          ? 'agent'
          : sourceType === 'template' && !selectedTemplate
            ? 'template'
            : 'description';
      const el = document.getElementById(firstId);
      el?.scrollIntoView?.({ behavior: 'smooth', block: 'center' });
      el?.focus();
      return;
    }

    const job: CreateJobRequest = {};

    if (name) {
      job.name = name;
    }

    if (description) {
      job.description = description;
    }

    if (attachJobId && sourceType === 'agent') {
      job.attach = { jobId: attachJobId.trim() };
    }

    if (timeout) {
      job.timeout = timeout;
    }

    Object.assign(job, jobOptionsToRequest(jobOptions));

    if (sourceType === 'agent' && selectedAgent) {
      const agent = agentsData?.agents.find(
        (a) => `${a.namespace}/${a.name}` === selectedAgent
      );
      if (agent) {
        job.agentRef = { name: agent.name };
      }
    }

    if (sourceType === 'template' && selectedTemplate) {
      const tmpl = templatesData?.templates.find(
        (t) => `${t.namespace}/${t.name}` === selectedTemplate
      );
      if (tmpl) {
        job.templateRef = { name: tmpl.name };
      }
    }

    createMutation.mutate(job);
  };

  const isValid = (description || (attachJobId.trim() && sourceType === 'agent')) && (
    (sourceType === 'agent' && selectedAgent) ||
    (sourceType === 'template' && selectedTemplate)
  );

  return (
    <div className="animate-fade-in">
      <Breadcrumbs items={[
        { label: 'Jobs', to: '/jobs' },
        { label: 'Create Job' },
      ]} />

      <div className="bg-white dark:bg-stone-800/60 rounded-xl border border-stone-200 dark:border-stone-700 shadow-card w-full max-w-3xl">
        <div className="px-6 py-5 border-b border-stone-100">
          <h2 className="font-display text-xl font-bold text-stone-900">New Job</h2>
          <p className="text-sm text-stone-400 mt-0.5">Create a new AI agent job</p>
        </div>

        <form onSubmit={handleSubmit} className="px-6 py-5 space-y-5">
          <div className="grid grid-cols-2 gap-4">
            <div>
              <label
                htmlFor="namespace"
                className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5"
              >
                Namespace
              </label>
              <Select
                id="namespace"
                value={namespace}
                onChange={handleNamespaceChange}
                options={namespacesData?.namespaces.map((ns) => ({ value: ns, label: ns })) || []}
                placeholder="Select namespace..."
              />
            </div>

            <div>
              <label
                htmlFor="name"
                className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5"
              >
                Name <span className="normal-case tracking-normal text-stone-300 dark:text-stone-400">(optional)</span>
              </label>
              <input
                type="text"
                id="name"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="Auto-generated if empty"
                className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 placeholder:text-stone-300 dark:placeholder:text-stone-400"
              />
            </div>
          </div>

          <div>
            <label
              className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5"
            >
              Source
            </label>
            <div className="flex rounded-lg border border-stone-200 overflow-hidden mb-3">
              <button
                type="button"
                onClick={() => handleSourceTypeChange('agent')}
                className={`flex-1 px-4 py-2 text-sm font-medium transition-colors ${
                  sourceType === 'agent'
                    ? 'bg-primary-50 text-primary-700 border-r border-stone-200'
                    : 'bg-white text-stone-500 hover:bg-stone-50 border-r border-stone-200'
                }`}
              >
                Agent
              </button>
              <button
                type="button"
                onClick={() => handleSourceTypeChange('template')}
                className={`flex-1 px-4 py-2 text-sm font-medium transition-colors ${
                  sourceType === 'template'
                    ? 'bg-primary-50 text-primary-700'
                    : 'bg-white text-stone-500 hover:bg-stone-50'
                }`}
              >
                Agent Template
              </button>
            </div>

            {sourceType === 'agent' ? (
              <>
                <label
                  htmlFor="agent"
                  className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5"
                >
                  Agent
                </label>
                <Select
                  id="agent"
                  value={selectedAgent}
                  onChange={setSelectedAgent}
                  required
                  options={availableAgents.map((agent) => ({
                    value: `${agent.namespace}/${agent.name}`,
                    label: `${agent.namespace}/${agent.name}`,
                  }))}
                  placeholder={availableAgents.length === 0 ? 'No agents available' : 'Select an agent...'}
                />
                <p className="mt-1.5 text-xs text-stone-400">
                  {availableAgents.length === 0
                    ? 'No agents available for this namespace.'
                    : `${availableAgents.length} agent${availableAgents.length !== 1 ? 's' : ''} available`}
                </p>
                {selectedAgent && (
                  <div className="mt-2 flex items-start gap-2 bg-violet-50 border border-violet-200 rounded-lg px-3 py-2">
                    <svg className="w-4 h-4 text-violet-500 mt-0.5 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
                      <circle cx="12" cy="12" r="10" />
                      <path d="M12 16v-4M12 8h.01" strokeLinecap="round" />
                    </svg>
                    <p className="text-xs text-violet-700">
                      Job will execute on the running Agent. For an interactive shell, open the Agent's Terminal tab or create a Session.
                    </p>
                  </div>
                )}
              </>
            ) : (
              <>
                <label
                  htmlFor="template"
                  className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5"
                >
                  Agent Template
                </label>
                <Select
                  id="template"
                  value={selectedTemplate}
                  onChange={setSelectedTemplate}
                  required
                  options={availableTemplates.map((tmpl) => ({
                    value: `${tmpl.namespace}/${tmpl.name}`,
                    label: `${tmpl.namespace}/${tmpl.name}`,
                  }))}
                  placeholder={availableTemplates.length === 0 ? 'No templates available' : 'Select a template...'}
                />
                <p className="mt-1.5 text-xs text-stone-400">
                  {availableTemplates.length === 0
                    ? 'No templates available for this namespace.'
                    : `${availableTemplates.length} template${availableTemplates.length !== 1 ? 's' : ''} available`}
                </p>
                {selectedTemplate && (
                  <div className="mt-2 flex items-start gap-2 bg-amber-50 border border-amber-200 rounded-lg px-3 py-2">
                    <svg className="w-4 h-4 text-amber-500 mt-0.5 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
                      <circle cx="12" cy="12" r="10" />
                      <path d="M12 16v-4M12 8h.01" strokeLinecap="round" />
                    </svg>
                    <p className="text-xs text-amber-700">
                      An ephemeral Pod will be created from this template. The Pod will be cleaned up after the job completes.
                    </p>
                  </div>
                )}
              </>
            )}
          </div>

          <div>
            <label
              htmlFor="description"
              className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5"
            >
              Description
            </label>
            <textarea
              id="description"
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              rows={12}
              required={!attachJobId}
              placeholder="Describe what you want the AI agent to do..."
              className={`block w-full px-3 py-2 rounded-lg border shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 font-mono placeholder:text-stone-300 dark:placeholder:text-stone-400 placeholder:font-body ${
                showValidation && !description && !(attachJobId.trim() && sourceType === 'agent')
                  ? 'border-red-500'
                  : 'border-stone-200'
              }`}
            />
            {showValidation && !description && !(attachJobId.trim() && sourceType === 'agent') && (
              <p className="mt-1 text-xs text-red-600">Description is required unless attaching an existing worker job.</p>
            )}
            <p className="mt-1.5 text-xs text-stone-400">
              This will be the main instruction for the AI agent
            </p>
          </div>

          <CollapsibleSection
            title="Scheduling and Attach"
            description="Optional timeout or attach to an existing worker job"
          >
            {sourceType === 'agent' && (
              <div>
                <label
                  htmlFor="attach-job-id"
                  className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5"
                >
                  Attach existing worker job <span className="normal-case tracking-normal text-stone-300 dark:text-stone-400">(optional)</span>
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
                {!selectedAgent && (
                  <p className="mt-1.5 text-xs text-stone-400">
                    Choose an Agent above to list its worker jobs.
                  </p>
                )}
              </div>
            )}

            <div>
              <label
                htmlFor="timeout"
                className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5"
              >
                Timeout <span className="normal-case tracking-normal text-stone-300 dark:text-stone-400">(optional)</span>
              </label>
              <input
                type="text"
                id="timeout"
                value={timeout}
                onChange={(e) => setTimeout(e.target.value)}
                placeholder="e.g. 30m, 1h, 2h30m"
                className="block w-full max-w-xs px-3 py-2 rounded-lg border border-stone-200 shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 font-mono placeholder:text-stone-300 dark:placeholder:text-stone-400 placeholder:font-body"
              />
              <p className="mt-1.5 text-xs text-stone-400">
                Maximum execution time. Timer starts when the job begins running, not when queued. Leave empty for no limit.
              </p>
            </div>
          </CollapsibleSection>

          <JobOptionsForm value={jobOptions} onChange={setJobOptions} namespace={namespace} />

          {createMutation.isError && (
            <div className="bg-red-50 border border-red-200 rounded-lg p-4">
              <p className="text-red-700 text-sm">
                {(createMutation.error as Error).message}
              </p>
            </div>
          )}

          {selectedAgentObj && (
            <QuotaCreateWarning
              quotaStatus={selectedAgentObj.quotaStatus}
              agentLabel={selectedAgentObj.name}
            />
          )}

          <div className="flex justify-end items-center space-x-3 pt-2">
            {!isValid && (
              <span className="text-xs text-red-600">
                {((sourceType === 'agent' && !selectedAgent) || (sourceType === 'template' && !selectedTemplate) ? 1 : 0) +
                  (!description && !(attachJobId.trim() && sourceType === 'agent') ? 1 : 0)}{' '}
                required field
                {((sourceType === 'agent' && !selectedAgent) || (sourceType === 'template' && !selectedTemplate) ? 1 : 0) +
                  (!description && !(attachJobId.trim() && sourceType === 'agent') ? 1 : 0) ===
                1
                  ? ''
                  : 's'}{' '}
                missing
              </span>
            )}
            <Link
              to="/jobs"
              className="px-4 py-2.5 text-sm font-medium text-stone-600 bg-white shadow-ring rounded-lg hover:shadow-card transition-all"
            >
              Cancel
            </Link>
            <button
              type="submit"
              disabled={createMutation.isPending}
              className="px-5 py-2.5 text-sm font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-40 disabled:cursor-not-allowed transition-colors"
            >
              {createMutation.isPending ? 'Creating...' : 'Create Job'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}

export default JobCreatePage;
