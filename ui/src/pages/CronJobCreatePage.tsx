import React, { useState, useMemo } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { useQuery, useMutation } from '@tanstack/react-query';
import api, { CreateCronJobRequest } from '../api/client';
import JobOptionsForm, { JobOptions, emptyJobOptions, jobOptionsToRequest } from '../components/JobOptionsForm';
import { useToast } from '../contexts/ToastContext';
import { useNamespace } from '../contexts/NamespaceContext';
import Breadcrumbs from '../components/Breadcrumbs';
import CollapsibleSection from '../components/CollapsibleSection';
import Select from '../components/Select';
import CronScheduleEditor from '../components/CronScheduleEditor';
import QuotaCreateWarning from '../components/QuotaCreateWarning';

type SourceType = 'agent' | 'template';

const COMMON_TIMEZONES = [
  'UTC',
  'America/New_York',
  'America/Chicago',
  'America/Denver',
  'America/Los_Angeles',
  'America/Sao_Paulo',
  'Europe/London',
  'Europe/Berlin',
  'Europe/Paris',
  'Asia/Dubai',
  'Asia/Kolkata',
  'Asia/Shanghai',
  'Asia/Tokyo',
  'Australia/Sydney',
  'Pacific/Auckland',
];

function isValidCron(expr: string): boolean {
  const trimmed = expr.trim();
  if (!trimmed) return false;
  if (/^@(yearly|annually|monthly|weekly|daily|midnight|hourly)$/.test(trimmed)) {
    return true;
  }
  const parts = trimmed.split(/\s+/);
  return parts.length === 5 && parts.every((p) => p.length > 0);
}

function isValidTimeZone(tz: string): boolean {
  if (!tz.trim()) return true;
  try {
    Intl.DateTimeFormat(undefined, { timeZone: tz.trim() });
    return true;
  } catch {
    return false;
  }
}

function CronJobCreatePage() {
  const navigate = useNavigate();
  const { addToast } = useToast();
  const { namespace: globalNamespace, isAllNamespaces, setNamespace: setGlobalNamespace } = useNamespace();
  const [namespace, setNamespace] = useState(() => {
    return isAllNamespaces ? '' : globalNamespace;
  });
  const [name, setName] = useState('');
  const [schedule, setSchedule] = useState('');
  const [timeZone, setTimeZone] = useState('UTC');
  const [concurrencyPolicy, setConcurrencyPolicy] = useState('Forbid');
  const [description, setDescription] = useState('');
  const [sourceType, setSourceType] = useState<SourceType>('agent');
  const [selectedAgent, setSelectedAgent] = useState('');
  const [selectedTemplate, setSelectedTemplate] = useState('');
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [jobOptions, setJobOptions] = useState<JobOptions>(emptyJobOptions);
  const [maxRetainedJobs, setMaxRetainedJobs] = useState(10);
  const [startingDeadlineSeconds, setStartingDeadlineSeconds] = useState<number | ''>('');
  const [showValidation, setShowValidation] = useState(false);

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
    mutationFn: (cronJob: CreateCronJobRequest) => api.createCronJob(namespace, cronJob),
    onSuccess: (ct) => {
      addToast(`CronJob "${ct.name}" created successfully`, 'success');
      navigate(`/cronjobs/${ct.namespace}/${ct.name}`);
    },
    onError: (err: Error) => {
      addToast(`Failed to create CronJob: ${err.message}`, 'error');
    },
  });

  const scheduleValid = isValidCron(schedule);
  const timeZoneValid = isValidTimeZone(timeZone);
  const sourceValid = (sourceType === 'agent' && !!selectedAgent) || (sourceType === 'template' && !!selectedTemplate);

  const missingFields: string[] = [];
  if (!schedule.trim()) {
    missingFields.push('Schedule');
  } else if (!scheduleValid) {
    missingFields.push('Valid cron schedule');
  }
  if (!timeZoneValid) {
    missingFields.push('Valid timezone');
  }
  if (!sourceValid) {
    missingFields.push(sourceType === 'agent' ? 'Agent' : 'Agent Template');
  }
  const isValid = missingFields.length === 0;

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    if (!isValid) {
      setShowValidation(true);
      return;
    }

    const req: CreateCronJobRequest = {
      schedule,
      timeZone: timeZone || undefined,
      concurrencyPolicy,
      ...jobOptionsToRequest(jobOptions),
    };

    if (name) {
      req.name = name;
    }

    if (description) {
      req.description = description;
    }

    if (maxRetainedJobs !== 10) {
      req.maxRetainedJobs = maxRetainedJobs;
    }

    if (startingDeadlineSeconds !== '' && startingDeadlineSeconds > 0) {
      req.startingDeadlineSeconds = startingDeadlineSeconds;
    }

    if (sourceType === 'agent' && selectedAgent) {
      const agent = agentsData?.agents.find(
        (a) => `${a.namespace}/${a.name}` === selectedAgent
      );
      if (agent) {
        req.agentRef = { name: agent.name };
      }
    }

    if (sourceType === 'template' && selectedTemplate) {
      const tmpl = templatesData?.templates.find(
        (t) => `${t.namespace}/${t.name}` === selectedTemplate
      );
      if (tmpl) {
        req.templateRef = { name: tmpl.name };
      }
    }

    createMutation.mutate(req);
  };

  return (
    <div className="animate-fade-in">
      <Breadcrumbs items={[
        { label: 'CronJobs', to: '/cronjobs' },
        { label: 'Create CronJob' },
      ]} />

      <div className="bg-white dark:bg-stone-800/60 rounded-xl border border-stone-200 dark:border-stone-700 shadow-card w-full max-w-3xl">
        <div className="px-6 py-5 border-b border-stone-100">
          <h2 className="font-display text-xl font-bold text-stone-900">New CronJob</h2>
          <p className="text-sm text-stone-400 mt-0.5">Schedule a recurring AI agent job</p>
        </div>

        <form onSubmit={handleSubmit} noValidate className="px-6 py-5 space-y-5">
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

          <CollapsibleSection
            title="Schedule"
            description="Cron expression, timezone, concurrency, and retention"
            defaultOpen={true}
          >
            <div>
              <label
                className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5"
              >
                Cron Expression <span className="text-red-500">*</span>
              </label>
              <div className={showValidation && !scheduleValid ? 'rounded-lg ring-1 ring-red-500 p-2 -m-2' : ''}>
                <CronScheduleEditor
                  value={schedule}
                  onChange={setSchedule}
                  timeZone={timeZone}
                />
              </div>
              {showValidation && !schedule.trim() && (
                <p className="mt-1.5 text-xs text-red-600">Schedule is required.</p>
              )}
              {showValidation && schedule.trim() && !scheduleValid && (
                <p className="mt-1.5 text-xs text-red-600">Enter a valid 5-field cron expression or preset (e.g. 0 * * * *).</p>
              )}
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <div>
                <label
                  htmlFor="timezone"
                  className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5"
                >
                  Timezone
                </label>
                <Select
                  id="timezone"
                  value={timeZone}
                  onChange={setTimeZone}
                  options={COMMON_TIMEZONES.map((tz) => ({ value: tz, label: tz }))}
                  placeholder="Select timezone..."
                  className={showValidation && !timeZoneValid ? 'border-red-500' : undefined}
                />
                {showValidation && !timeZoneValid && (
                  <p className="mt-1 text-xs text-red-600">Invalid IANA timezone.</p>
                )}
                <p className="mt-1.5 text-xs text-stone-400">
                  IANA timezone used to evaluate the cron schedule
                </p>
              </div>

              <div>
                <label
                  htmlFor="maxRetainedJobs"
                  className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5"
                >
                  Max Retained Jobs
                </label>
                <input
                  type="number"
                  id="maxRetainedJobs"
                  value={maxRetainedJobs}
                  onChange={(e) => setMaxRetainedJobs(Number(e.target.value))}
                  min={0}
                  className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700"
                />
                <p className="mt-1.5 text-xs text-stone-400">
                  Number of completed Jobs to retain (blocks new runs when reached)
                </p>
              </div>
            </div>

            <div>
              <label
                htmlFor="concurrencyPolicy"
                className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5"
              >
                Concurrency Policy
              </label>
              <Select
                id="concurrencyPolicy"
                value={concurrencyPolicy}
                onChange={setConcurrencyPolicy}
                options={[
                  { value: 'Forbid', label: 'Forbid - Skip new if previous is still running' },
                  { value: 'Allow', label: 'Allow - Allow concurrent executions' },
                  { value: 'Replace', label: 'Replace - Cancel previous, start new' },
                ]}
              />
              <p className="mt-1.5 text-xs text-stone-400">
                Controls how overlapping scheduled runs are handled
              </p>
            </div>
          </CollapsibleSection>

          <CollapsibleSection
            title="Job Template"
            description="Agent or template, instructions, and job options"
            defaultOpen={true}
          >
            <div>
              <label
                className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5"
              >
                Source <span className="text-red-500">*</span>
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
                    Agent <span className="text-red-500">*</span>
                  </label>
                  <Select
                    id="agent"
                    value={selectedAgent}
                    onChange={setSelectedAgent}
                    required
                    className={showValidation && !selectedAgent ? 'border-red-500' : undefined}
                    options={availableAgents.map((agent) => ({
                      value: `${agent.namespace}/${agent.name}`,
                      label: `${agent.namespace}/${agent.name}`,
                    }))}
                    placeholder={availableAgents.length === 0 ? 'No agents available' : 'Select an agent...'}
                  />
                  {showValidation && !selectedAgent && (
                    <p className="mt-1 text-xs text-red-600">Agent is required.</p>
                  )}
                  <p className="mt-1.5 text-xs text-stone-400">
                    {availableAgents.length === 0
                      ? 'No agents available for this namespace.'
                      : `${availableAgents.length} agent${availableAgents.length !== 1 ? 's' : ''} available`}
                  </p>
                </>
              ) : (
                <>
                  <label
                    htmlFor="template"
                    className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5"
                  >
                    Agent Template <span className="text-red-500">*</span>
                  </label>
                  <Select
                    id="template"
                    value={selectedTemplate}
                    onChange={setSelectedTemplate}
                    required
                    className={showValidation && !selectedTemplate ? 'border-red-500' : undefined}
                    options={availableTemplates.map((tmpl) => ({
                      value: `${tmpl.namespace}/${tmpl.name}`,
                      label: `${tmpl.namespace}/${tmpl.name}`,
                    }))}
                    placeholder={availableTemplates.length === 0 ? 'No templates available' : 'Select a template...'}
                  />
                  {showValidation && !selectedTemplate && (
                    <p className="mt-1 text-xs text-red-600">Agent Template is required.</p>
                  )}
                  <p className="mt-1.5 text-xs text-stone-400">
                    {availableTemplates.length === 0
                      ? 'No templates available for this namespace.'
                      : `${availableTemplates.length} template${availableTemplates.length !== 1 ? 's' : ''} available`}
                  </p>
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
                rows={6}
                placeholder="Describe what you want the AI agent to do on each run..."
                className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 font-mono placeholder:text-stone-300 dark:placeholder:text-stone-400 placeholder:font-body"
              />
              <p className="mt-1.5 text-xs text-stone-400">
                This will be the instruction for each scheduled job execution
              </p>
            </div>

            <JobOptionsForm value={jobOptions} onChange={setJobOptions} namespace={namespace} />
          </CollapsibleSection>

          <CollapsibleSection
            title="Advanced Settings"
            description="Starting deadline for missed schedules"
            defaultOpen={false}
          >
            <div>
              <label
                htmlFor="startingDeadlineSeconds"
                className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5"
              >
                Starting Deadline (seconds)
              </label>
              <input
                type="number"
                id="startingDeadlineSeconds"
                value={startingDeadlineSeconds}
                onChange={(e) => setStartingDeadlineSeconds(e.target.value ? Number(e.target.value) : '')}
                min={0}
                placeholder="No deadline"
                className="block w-full max-w-xs px-3 py-2 rounded-lg border border-stone-200 shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 placeholder:text-stone-300 dark:placeholder:text-stone-400"
              />
              <p className="mt-1.5 text-xs text-stone-400">
                Deadline for starting a missed scheduled job
              </p>
            </div>
          </CollapsibleSection>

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
                Missing: {missingFields.join(', ')}
              </span>
            )}
            <Link
              to="/cronjobs"
              className="px-4 py-2.5 text-sm font-medium text-stone-600 bg-white shadow-ring rounded-lg hover:shadow-card transition-all"
            >
              Cancel
            </Link>
            <button
              type="submit"
              disabled={createMutation.isPending}
              className="px-5 py-2.5 text-sm font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-40 disabled:cursor-not-allowed transition-colors"
            >
              {createMutation.isPending ? 'Creating...' : 'Create CronJob'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}

export default CronJobCreatePage;
