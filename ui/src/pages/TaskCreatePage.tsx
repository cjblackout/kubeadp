import React, { useState, useMemo, useEffect } from 'react';
import { Link, useNavigate, useSearchParams } from 'react-router-dom';
import { useQuery, useMutation } from '@tanstack/react-query';
import api, { CreateTaskRequest } from '../api/client';
import { useToast } from '../contexts/ToastContext';
import { useNamespace } from '../contexts/NamespaceContext';
import Breadcrumbs from '../components/Breadcrumbs';
import SearchableSelect from '../components/SearchableSelect';

type SourceType = 'agent' | 'template';

function TaskCreatePage() {
  const navigate = useNavigate();
  const { addToast } = useToast();
  const [searchParams] = useSearchParams();
  const { namespace: globalNamespace, isAllNamespaces, setNamespace: setGlobalNamespace } = useNamespace();
  const [namespace, setNamespace] = useState(() => {
    const params = new URLSearchParams(window.location.search);
    const nsParam = params.get('namespace');
    if (nsParam) return nsParam;
    const agentParam = params.get('agent');
    if (agentParam) {
      const agentNs = agentParam.split('/')[0];
      if (agentNs) return agentNs;
    }
    return isAllNamespaces ? 'default' : globalNamespace;
  });
  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [timeout, setTimeout] = useState('');
  const [sourceType, setSourceType] = useState<SourceType>('agent');
  const [selectedAgent, setSelectedAgent] = useState('');
  const [selectedTemplate, setSelectedTemplate] = useState('');

  // Worker task options
  const [project, setProject] = useState('');
  const [gitRef, setGitRef] = useState('');
  const [model, setModel] = useState('');
  const [effort, setEffort] = useState('');
  const [plan, setPlan] = useState(false);
  const [mode, setMode] = useState('');
  const [sandbox, setSandbox] = useState<'' | 'true' | 'false'>('');
  const [addDirs, setAddDirs] = useState('');
  const [printTimeout, setPrintTimeout] = useState('');
  const [proxy, setProxy] = useState('');
  const [jobset, setJobset] = useState('');
  const [hindsightBank, setHindsightBank] = useState('');
  const [hindsight, setHindsight] = useState<'' | 'true' | 'false'>('');
  const [fromPatch, setFromPatch] = useState('');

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

  const rerunTaskName = searchParams.get('rerun');
  const rerunNamespace = searchParams.get('namespace') || namespace;
  const { data: rerunTask } = useQuery({
    queryKey: ['task', rerunNamespace, rerunTaskName],
    queryFn: () => api.getTask(rerunNamespace, rerunTaskName!),
    enabled: !!rerunTaskName,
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
    if (rerunTask) {
      if (rerunTask.description) {
        setDescription(rerunTask.description);
      }
      if (rerunTask.agentRef) {
        setSourceType('agent');
        const agentKey = `${rerunTask.namespace}/${rerunTask.agentRef.name}`;
        setSelectedAgent(agentKey);
        setNamespace(rerunTask.namespace);
      }
      if (rerunTask.templateRef) {
        setSourceType('template');
        const templateKey = `${rerunTask.namespace}/${rerunTask.templateRef.name}`;
        setSelectedTemplate(templateKey);
        setNamespace(rerunTask.namespace);
      }
    }
  }, [rerunTask]);

  const availableAgents = useMemo(() => {
    if (!agentsData?.agents) return [];
    return agentsData.agents.filter((agent) => agent.namespace === namespace);
  }, [agentsData?.agents, namespace]);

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
    mutationFn: (task: CreateTaskRequest) => api.createTask(namespace, task),
    onSuccess: (task) => {
      addToast(`Task "${task.name}" created successfully`, 'success');
      navigate(`/tasks/${task.namespace}/${task.name}`);
    },
    onError: (err: Error) => {
      addToast(`Failed to create task: ${err.message}`, 'error');
    },
  });

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();

    const task: CreateTaskRequest = {};

    if (name) {
      task.name = name;
    }

    if (description) {
      task.description = description;
    }

    if (timeout) {
      task.timeout = timeout;
    }

    if (project) task.project = project;
    if (gitRef) task.gitRef = gitRef;
    if (model) task.model = model;
    if (effort) task.effort = effort;
    if (plan) task.plan = plan;
    if (mode) task.mode = mode;
    if (sandbox) task.sandbox = sandbox === 'true';
    const dirs = addDirs.split(',').map((d) => d.trim()).filter(Boolean);
    if (dirs.length) task.addDirs = dirs;
    if (printTimeout) task.printTimeout = printTimeout;
    if (proxy) task.proxy = proxy;
    if (jobset) task.jobset = jobset;
    if (hindsight || hindsightBank) {
      task.hindsight = { enabled: hindsight ? hindsight === 'true' : undefined, bank: hindsightBank || undefined };
    }
    if (fromPatch.trim()) task.fromPatch = fromPatch;

    if (sourceType === 'agent' && selectedAgent) {
      const agent = agentsData?.agents.find(
        (a) => `${a.namespace}/${a.name}` === selectedAgent
      );
      if (agent) {
        task.agentRef = { name: agent.name };
      }
    }

    if (sourceType === 'template' && selectedTemplate) {
      const tmpl = templatesData?.templates.find(
        (t) => `${t.namespace}/${t.name}` === selectedTemplate
      );
      if (tmpl) {
        task.templateRef = { name: tmpl.name };
      }
    }

    createMutation.mutate(task);
  };

  const isValid = description && (
    (sourceType === 'agent' && selectedAgent) ||
    (sourceType === 'template' && selectedTemplate)
  );

  return (
    <div className="animate-fade-in">
      <Breadcrumbs items={[
        { label: 'Tasks', to: '/tasks' },
        { label: 'Create Task' },
      ]} />

      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card max-w-3xl">
        <div className="px-6 py-5 border-b border-stone-100">
          <h2 className="font-display text-xl font-bold text-stone-900">Create Task</h2>
          <p className="text-sm text-stone-400 mt-0.5">Create a new AI agent task</p>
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
              <SearchableSelect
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
                Name <span className="normal-case tracking-normal text-stone-300">(optional)</span>
              </label>
              <input
                type="text"
                id="name"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="Auto-generated if empty"
                className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 placeholder:text-stone-300"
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
                <SearchableSelect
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
                      Task will run as a job on the running Agent's kubeadp-agent worker. For an interactive shell, open the Agent's Terminal tab or create a Session.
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
                <SearchableSelect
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
                      An ephemeral Pod will be created from this template. The Pod will be cleaned up after the task completes.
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
              required
              placeholder="Describe what you want the AI agent to do..."
              className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 font-mono placeholder:text-stone-300 placeholder:font-body"
            />
            <p className="mt-1.5 text-xs text-stone-400">
              This will be the main instruction for the AI agent
            </p>
          </div>

          <div>
            <label
              htmlFor="timeout"
              className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5"
            >
              Timeout <span className="normal-case tracking-normal text-stone-300">(optional)</span>
            </label>
            <input
              type="text"
              id="timeout"
              value={timeout}
              onChange={(e) => setTimeout(e.target.value)}
              placeholder="e.g. 30m, 1h, 2h30m"
              className="block w-full max-w-xs px-3 py-2 rounded-lg border border-stone-200 shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 font-mono placeholder:text-stone-300 placeholder:font-body"
            />
            <p className="mt-1.5 text-xs text-stone-400">
              Maximum execution time. Timer starts when the task begins running, not when queued. Leave empty for no limit.
            </p>
          </div>

          {/* Job Configuration Options */}
          <div className="border-t border-stone-100 pt-5 space-y-4">
            <h3 className="text-xs font-display font-semibold text-stone-600 uppercase tracking-wider">
              Execution Options
            </h3>
            <div className="grid grid-cols-2 gap-4">
              <div>
                <label className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5">
                  Project
                </label>
                <input
                  type="text"
                  value={project}
                  onChange={(e) => setProject(e.target.value)}
                  placeholder="e.g. backend, frontend"
                  className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm text-sm text-stone-700 font-mono"
                />
              </div>

              <div>
                <label className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5">
                  Git Ref / Base Branch
                </label>
                <input
                  type="text"
                  value={gitRef}
                  onChange={(e) => setGitRef(e.target.value)}
                  placeholder="e.g. main, feat/api"
                  className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm text-sm text-stone-700 font-mono"
                />
              </div>

              <div>
                <label className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5">
                  Model Override
                </label>
                <input
                  type="text"
                  value={model}
                  onChange={(e) => setModel(e.target.value)}
                  placeholder="e.g. claude-3-5-sonnet, gemini-2.0-flash"
                  className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm text-sm text-stone-700 font-mono"
                />
              </div>

              <div>
                <label className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5">
                  Effort Level
                </label>
                <input
                  type="text"
                  value={effort}
                  onChange={(e) => setEffort(e.target.value)}
                  placeholder="e.g. low, medium, high"
                  className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm text-sm text-stone-700 font-mono"
                />
              </div>

              <div>
                <label className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5">
                  Mode
                </label>
                <input
                  type="text"
                  value={mode}
                  onChange={(e) => setMode(e.target.value)}
                  placeholder="e.g. default, ask"
                  className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm text-sm text-stone-700 font-mono"
                />
              </div>

              <div>
                <label className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5">
                  Sandbox
                </label>
                <select
                  value={sandbox}
                  onChange={(e) => setSandbox(e.target.value as '' | 'true' | 'false')}
                  className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm text-sm text-stone-700"
                >
                  <option value="">Default</option>
                  <option value="true">On</option>
                  <option value="false">Off</option>
                </select>
              </div>

              <div>
                <label className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5">
                  Additional Directories
                </label>
                <input
                  type="text"
                  value={addDirs}
                  onChange={(e) => setAddDirs(e.target.value)}
                  placeholder="comma-separated absolute paths"
                  className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm text-sm text-stone-700 font-mono"
                />
              </div>

              <div>
                <label className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5">
                  Print Timeout
                </label>
                <input
                  type="text"
                  value={printTimeout}
                  onChange={(e) => setPrintTimeout(e.target.value)}
                  placeholder="e.g. 30s, 5m"
                  className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm text-sm text-stone-700 font-mono"
                />
              </div>

              <div>
                <label className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5">
                  Proxy
                </label>
                <input
                  type="text"
                  value={proxy}
                  onChange={(e) => setProxy(e.target.value)}
                  placeholder="http://proxy:3128"
                  className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm text-sm text-stone-700 font-mono"
                />
              </div>

              <div>
                <label className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5">
                  Jobset
                </label>
                <input
                  type="text"
                  value={jobset}
                  onChange={(e) => setJobset(e.target.value)}
                  placeholder="jobset id to join"
                  className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm text-sm text-stone-700 font-mono"
                />
              </div>

              <div>
                <label className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5">
                  Hindsight Memory
                </label>
                <select
                  value={hindsight}
                  onChange={(e) => setHindsight(e.target.value as '' | 'true' | 'false')}
                  className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm text-sm text-stone-700"
                >
                  <option value="">Default</option>
                  <option value="true">On</option>
                  <option value="false">Off</option>
                </select>
              </div>

              <div>
                <label className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5">
                  Hindsight Bank
                </label>
                <input
                  type="text"
                  value={hindsightBank}
                  onChange={(e) => setHindsightBank(e.target.value)}
                  placeholder="bank id (default: project)"
                  className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm text-sm text-stone-700 font-mono"
                />
              </div>
            </div>

            <div>
              <label className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5">
                Seed Patch (applied to the worktree before the job)
              </label>
              <textarea
                value={fromPatch}
                onChange={(e) => setFromPatch(e.target.value)}
                rows={4}
                placeholder="git diff / format-patch text (optional)"
                className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm text-xs text-stone-700 font-mono"
              />
            </div>

            <div className="flex items-center gap-6 pt-2">
              <label className="flex items-center gap-2 text-xs font-medium text-stone-700 cursor-pointer">
                <input
                  type="checkbox"
                  checked={plan}
                  onChange={(e) => setPlan(e.target.checked)}
                  className="rounded border-stone-300 text-primary-600 focus:ring-primary-500"
                />
                Plan Mode (read-only plan before execution)
              </label>
            </div>
          </div>

          {createMutation.isError && (
            <div className="bg-red-50 border border-red-200 rounded-lg p-4">
              <p className="text-red-700 text-sm">
                {(createMutation.error as Error).message}
              </p>
            </div>
          )}

          <div className="flex justify-end space-x-3 pt-2">
            <Link
              to="/tasks"
              className="px-4 py-2.5 text-sm font-medium text-stone-600 bg-white shadow-ring rounded-lg hover:shadow-card transition-all"
            >
              Cancel
            </Link>
            <button
              type="submit"
              disabled={createMutation.isPending || !isValid}
              className="px-5 py-2.5 text-sm font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-40 disabled:cursor-not-allowed transition-colors"
            >
              {createMutation.isPending ? 'Creating...' : 'Create Task'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}

export default TaskCreatePage;
