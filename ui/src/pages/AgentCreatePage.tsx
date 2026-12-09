import React, { useState, useMemo, useEffect } from 'react';
import { Link, useNavigate, useSearchParams } from 'react-router-dom';
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import api, { CreateAgentRequest } from '../api/client';
import { useToast } from '../contexts/ToastContext';
import { useNamespace } from '../contexts/NamespaceContext';
import Breadcrumbs from '../components/Breadcrumbs';
import Select from '../components/Select';
import RegistryAssemblerBanner from '../components/RegistryAssemblerBanner';

function AgentCreatePage() {
  const navigate = useNavigate();
  const { addToast } = useToast();
  const [searchParams] = useSearchParams();
  const { namespace: globalNamespace, isAllNamespaces } = useNamespace();

  const [selectedNamespace, setSelectedNamespace] = useState(isAllNamespaces ? '' : globalNamespace);

  // Basic fields
  const [name, setName] = useState('');
  const [role, setRole] = useState<'worker' | 'orchestrator'>('worker');
  const [engine, setEngine] = useState<'opencode' | 'antigravity' | 'claude-code' | ''>('');
  const [profile, setProfile] = useState('');
  const [workspaceDir, setWorkspaceDir] = useState('/workspace');
  const [serviceAccountName, setServiceAccountName] = useState('default');
  // selectedTemplate stores "namespace/name" or "" for no template
  const [selectedTemplate, setSelectedTemplate] = useState('');

  // P0: Images
  const [kubeadpImage, setKubeadpImage] = useState('');
  const [executorImage, setExecutorImage] = useState('');

  // Worker Config
  const [maxParallel, setMaxParallel] = useState('');
  const [gcMaxAgeDays, setGcMaxAgeDays] = useState('');
  const [stallMinutes, setStallMinutes] = useState('');
  const [defaultModel, setDefaultModel] = useState('');
  const [defaultEffort, setDefaultEffort] = useState('');
  const [defaultBaseBranch, setDefaultBaseBranch] = useState('');
  const [maxRuntime, setMaxRuntime] = useState('');
  const [sandboxROPaths, setSandboxROPaths] = useState('');
  const [sandboxEnvAllow, setSandboxEnvAllow] = useState('');

  // Orchestrator Config
  const [webTerminalEnabled, setWebTerminalEnabled] = useState(false);
  const [webTerminalPort, setWebTerminalPort] = useState('');
  const [previewPortStart, setPreviewPortStart] = useState('');
  const [previewPortEnd, setPreviewPortEnd] = useState('');
  const [a2aLabels, setA2aLabels] = useState('');

  const handleRoleChange = (nextRole: 'worker' | 'orchestrator') => {
    setRole(nextRole);
    if (nextRole === 'orchestrator') {
      setMaxParallel('');
      setGcMaxAgeDays('');
      setStallMinutes('');
      setDefaultModel('');
      setDefaultEffort('');
      setDefaultBaseBranch('');
      setMaxRuntime('');
      setSandboxROPaths('');
      setSandboxEnvAllow('');
    } else {
      setWebTerminalEnabled(false);
      setWebTerminalPort('');
      setPreviewPortStart('');
      setPreviewPortEnd('');
      setA2aLabels('');
    }
  };

  // P1: Common configuration
  const [maxConcurrentJobs, setMaxConcurrentJobs] = useState('');
  const [standbyIdleTimeout, setStandbyIdleTimeout] = useState('');
  const [sessionsEnabled, setSessionsEnabled] = useState(false);
  const [sessionsSize, setSessionsSize] = useState('');
  const [workspacePersistEnabled, setWorkspacePersistEnabled] = useState(false);
  const [workspacePersistSize, setWorkspacePersistSize] = useState('');

  // P2: Advanced
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [port, setPort] = useState('');
  const [httpProxy, setHttpProxy] = useState('');
  const [httpsProxy, setHttpsProxy] = useState('');
  const [noProxy, setNoProxy] = useState('');

  const { data: allTemplatesData } = useQuery({
    queryKey: ['all-templates'],
    queryFn: () => api.listAllAgentTemplates({ limit: 200, sortOrder: 'asc' }),
  });

  const allTemplates = useMemo(
    () => allTemplatesData?.templates || [],
    [allTemplatesData]
  );

  // Derive namespace from template selection, or fall back to global
  const namespace = useMemo(() => {
    if (selectedTemplate) {
      const ns = selectedTemplate.split('/')[0];
      if (ns) return ns;
    }
    return isAllNamespaces ? 'default' : globalNamespace;
  }, [selectedTemplate, globalNamespace, isAllNamespaces]);

  // Fetch template details when selected to show inherited values
  const templateParts = selectedTemplate.split('/');
  const { data: templateDetail } = useQuery({
    queryKey: ['agent-template', templateParts[0], templateParts[1]],
    queryFn: () => api.getAgentTemplate(templateParts[0], templateParts[1]),
    enabled: templateParts.length === 2 && !!templateParts[0] && !!templateParts[1],
  });

  const hasTemplate = !!selectedTemplate && !!templateDetail;

  useEffect(() => {
    const templateParam = searchParams.get('template');
    if (templateParam) {
      setSelectedTemplate(templateParam);
    }
  }, [searchParams]);

  // When template changes, clear overrides so inherited values show through
  useEffect(() => {
    setWorkspaceDir('');
    setServiceAccountName('');
    setKubeadpImage('');
    setExecutorImage('');
  }, [selectedTemplate]);

  const queryClient = useQueryClient();
  const createMutation = useMutation({
    mutationFn: (agent: CreateAgentRequest) => api.createAgent(effectiveNamespace, agent),
    onSuccess: (agent) => {
      queryClient.invalidateQueries({ queryKey: ['agents'] });
      queryClient.invalidateQueries({ queryKey: ['all-agents'] });
      queryClient.invalidateQueries({ queryKey: ['agents-for-session-create'] });
      addToast(`Agent "${agent.name}" created successfully`, 'success');
      navigate(`/agents/${agent.namespace}/${agent.name}`);
    },
    onError: (err: Error) => {
      addToast(`Failed to create agent: ${err.message}`, 'error');
    },
  });

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();

    const agent: CreateAgentRequest = { name };

    agent.role = role;
    if (engine) agent.engine = engine;
    if (profile) agent.profile = profile;

    if (selectedTemplate) {
      const templateName = selectedTemplate.split('/')[1];
      if (templateName) {
        agent.templateRef = { name: templateName };
      }
    }

    // Only send fields if user explicitly set them (override)
    if (workspaceDir) agent.workspaceDir = workspaceDir;
    if (serviceAccountName) agent.serviceAccountName = serviceAccountName;
    if (kubeadpImage) agent.kubeadpImage = kubeadpImage;
    if (executorImage) agent.executorImage = executorImage;

    if (role === 'worker') {
      // Worker config
      const workerConfig: any = {};
      if (maxParallel) workerConfig.maxParallel = parseInt(maxParallel, 10);
      if (gcMaxAgeDays) workerConfig.gcMaxAgeDays = parseInt(gcMaxAgeDays, 10);
      if (stallMinutes) workerConfig.stallMinutes = parseInt(stallMinutes, 10);
      if (defaultModel) workerConfig.defaultModel = defaultModel;
      if (defaultEffort) workerConfig.defaultEffort = defaultEffort;
      if (defaultBaseBranch) workerConfig.defaultBaseBranch = defaultBaseBranch;
      if (maxRuntime) workerConfig.maxRuntime = maxRuntime;
      if (sandboxROPaths || sandboxEnvAllow) {
        workerConfig.sandbox = {
          roPaths: sandboxROPaths ? sandboxROPaths.split('\n').map(s => s.trim()).filter(Boolean) : undefined,
          envAllow: sandboxEnvAllow ? sandboxEnvAllow.split('\n').map(s => s.trim()).filter(Boolean) : undefined,
        };
      }
      if (Object.keys(workerConfig).length > 0) {
        agent.worker = workerConfig;
      }
    } else {
      // Orchestrator config
      const orchestratorConfig: NonNullable<CreateAgentRequest['orchestrator']> = {};
      if (webTerminalEnabled || webTerminalPort) {
        orchestratorConfig.webTerminal = {
          enabled: webTerminalEnabled,
          ...(webTerminalPort ? { port: parseInt(webTerminalPort, 10) } : {}),
        };
      }
      if (previewPortStart && previewPortEnd) {
        orchestratorConfig.preview = {
          portStart: parseInt(previewPortStart, 10),
          portEnd: parseInt(previewPortEnd, 10),
        };
      }
      if (a2aLabels.trim()) {
        const labels: Record<string, string> = {};
        for (const line of a2aLabels.split('\n')) {
          const trimmed = line.trim();
          if (!trimmed) continue;
          const idx = trimmed.indexOf('=');
          if (idx > 0) {
            labels[trimmed.slice(0, idx).trim()] = trimmed.slice(idx + 1).trim();
          }
        }
        if (Object.keys(labels).length > 0) {
          orchestratorConfig.a2a = { labels };
        }
      }
      if (Object.keys(orchestratorConfig).length > 0) {
        agent.orchestrator = orchestratorConfig;
      }
    }

    // P1
    if (maxConcurrentJobs) {
      const parsed = parseInt(maxConcurrentJobs, 10);
      if (!isNaN(parsed)) agent.maxConcurrentJobs = parsed;
    }
    if (standbyIdleTimeout) agent.standby = { idleTimeout: standbyIdleTimeout };

    if (sessionsEnabled || workspacePersistEnabled) {
      agent.persistence = {};
      if (sessionsEnabled) {
        agent.persistence.sessions = sessionsSize ? { size: sessionsSize } : {};
      }
      if (workspacePersistEnabled) {
        agent.persistence.workspace = workspacePersistSize ? { size: workspacePersistSize } : {};
      }
    }

    // P2
    if (port) {
      const parsed = parseInt(port, 10);
      if (!isNaN(parsed)) agent.port = parsed;
    }
    if (httpProxy || httpsProxy || noProxy) {
      agent.proxy = {
        httpProxy: httpProxy || undefined,
        httpsProxy: httpsProxy || undefined,
        noProxy: noProxy || undefined,
      };
    }

    createMutation.mutate(agent);
  };

  const { data: namespacesData } = useQuery({
    queryKey: ['namespaces'],
    queryFn: () => api.getNamespaces(),
  });

  // Validation: namespace & name are always required; workspaceDir and serviceAccountName
  // are required only when no template provides them
  const effectiveNamespace = hasTemplate ? selectedTemplate.split('/')[0] : selectedNamespace;
  const effectiveWorkspaceDir = workspaceDir || templateDetail?.workspaceDir || '';
  const effectiveServiceAccount = serviceAccountName || templateDetail?.serviceAccountName || '';
  const isValid = Boolean(effectiveNamespace && name && (hasTemplate || (effectiveWorkspaceDir && effectiveServiceAccount)));
  const missingReason = !effectiveNamespace
    ? 'Select a namespace'
    : !name
      ? 'Enter an agent name'
      : !hasTemplate && !effectiveWorkspaceDir
        ? 'Enter a workspace directory'
        : !hasTemplate && !effectiveServiceAccount
          ? 'Enter a service account'
          : '';

  const labelClass = 'block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5';
  const inputClass = 'block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 placeholder:text-stone-300 dark:placeholder:text-stone-400';
  const monoInputClass = `${inputClass} font-mono placeholder:font-body`;
  const inheritedHint = hasTemplate ? (
    <span className="normal-case tracking-normal text-stone-300 dark:text-stone-400"> (inherited from template)</span>
  ) : null;

  return (
    <div className="animate-fade-in">
      <Breadcrumbs items={[
        { label: 'Agents', to: '/agents' },
        { label: 'Create Agent' },
      ]} />

      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card max-w-3xl">
        <div className="px-6 py-5 border-b border-stone-100">
          <h2 className="font-display text-xl font-bold text-stone-900">Create Agent</h2>
          <p className="text-sm text-stone-400 mt-0.5">Create a new AI agent configuration</p>
        </div>

        <form onSubmit={handleSubmit} className="px-6 py-5 space-y-6">
          <RegistryAssemblerBanner outputKind="agent" />

          {/* Template Selection */}
          <div>
            <label htmlFor="template" className={labelClass}>
              Template <span className="normal-case tracking-normal text-stone-300 dark:text-stone-400">(optional)</span>
            </label>
            <Select
              id="template"
              value={selectedTemplate}
              onChange={setSelectedTemplate}
              options={[
                { value: '', label: 'No template' },
                ...allTemplates.map((tmpl) => ({
                  value: `${tmpl.namespace}/${tmpl.name}`,
                  label: `${tmpl.namespace}/${tmpl.name}`,
                })),
              ]}
              placeholder="No template"
            />
            <p className="mt-1.5 text-xs text-stone-400">
              {allTemplates.length === 0
                ? 'No templates available.'
                : effectiveNamespace
                  ? `Agent will be created in namespace "${effectiveNamespace}".`
                  : 'Select a namespace below.'}
            </p>
          </div>

          {/* Namespace */}
          <div>
            <label htmlFor="agent-namespace" className={labelClass}>
              Namespace <span className="text-red-500">*</span>
            </label>
            <Select
              id="agent-namespace"
              disabled={hasTemplate}
              value={effectiveNamespace}
              onChange={setSelectedNamespace}
              placeholder="Select a namespace..."
              options={(namespacesData?.namespaces || []).map((ns) => ({ value: ns, label: ns }))}
            />
          </div>

          {/* Name & Engine */}
          <div className="grid grid-cols-2 gap-4">
            <div>
              <label htmlFor="name" className={labelClass}>Name</label>
              <input
                type="text"
                id="name"
                value={name}
                onChange={(e) => {
                  const sanitized = e.target.value
                    .toLowerCase()
                    .replace(/\s+/g, '-')
                    .replace(/[^a-z0-9\-.]/g, '');
                  setName(sanitized);
                }}
                required
                placeholder="my-agent"
                className={inputClass}
              />
            </div>
            <div>
              <label htmlFor="role" className={labelClass}>
                Role
              </label>
              <Select
                id="role"
                value={role}
                onChange={(v) => handleRoleChange(v as 'worker' | 'orchestrator')}
                options={[
                  { value: 'worker', label: 'worker' },
                  { value: 'orchestrator', label: 'orchestrator' },
                ]}
              />
            </div>
            <div>
              <label htmlFor="engine" className={labelClass}>
                AI Engine
              </label>
              <Select
                id="engine"
                value={engine}
                onChange={(v) => setEngine(v as any)}
                placeholder="Default (OpenCode)"
                options={[
                  { value: '', label: 'Default (OpenCode)' },
                  { value: 'opencode', label: 'OpenCode' },
                  { value: 'antigravity', label: 'Antigravity' },
                  { value: 'claude-code', label: 'Claude Code' },
                ]}
              />
            </div>
          </div>

          {/* Workspace & ServiceAccount */}
          <div className="grid grid-cols-2 gap-4">
            <div>
              <label htmlFor="workspaceDir" className={labelClass}>
                Workspace Directory{inheritedHint}
              </label>
              <input
                type="text"
                id="workspaceDir"
                value={workspaceDir}
                onChange={(e) => setWorkspaceDir(e.target.value)}
                required={!hasTemplate}
                placeholder={hasTemplate && templateDetail?.workspaceDir ? templateDetail.workspaceDir : '/workspace'}
                className={monoInputClass}
              />
            </div>
            <div>
              <label htmlFor="serviceAccountName" className={labelClass}>
                Service Account{inheritedHint}
              </label>
              <input
                type="text"
                id="serviceAccountName"
                value={serviceAccountName}
                onChange={(e) => setServiceAccountName(e.target.value)}
                required={!hasTemplate}
                placeholder={hasTemplate && templateDetail?.serviceAccountName ? templateDetail.serviceAccountName : 'default'}
                className={monoInputClass}
              />
            </div>
          </div>

          {/* P0: Images */}
          <div className="grid grid-cols-2 gap-4">
            <div>
              <label htmlFor="kubeadpImage" className={labelClass}>
                KubeADP Image{inheritedHint}
              </label>
              <input
                type="text"
                id="kubeadpImage"
                value={kubeadpImage}
                onChange={(e) => setKubeadpImage(e.target.value)}
                placeholder={hasTemplate && (templateDetail?.kubeadpImage || templateDetail?.agentImage) ? (templateDetail.kubeadpImage || templateDetail.agentImage) : 'ghcr.io/cjblackout/kubeadp-agent:2026.12.4'}
                className={monoInputClass}
              />
            </div>
            <div>
              <label htmlFor="executorImage" className={labelClass}>
                Executor Image{inheritedHint}
                <span className="normal-case tracking-normal text-stone-300 dark:text-stone-400"> (custom tools / runtime)</span>
              </label>
              <input
                type="text"
                id="executorImage"
                value={executorImage}
                onChange={(e) => setExecutorImage(e.target.value)}
                placeholder={hasTemplate && templateDetail?.executorImage ? templateDetail.executorImage : 'ghcr.io/cjblackout/kubeadp-devbox:latest'}
                className={monoInputClass}
              />
            </div>
          </div>

          {/* Profile */}
          <div>
            <label htmlFor="profile" className={labelClass}>
              Profile <span className="normal-case tracking-normal text-stone-300 dark:text-stone-400">(optional)</span>
            </label>
            <textarea
              id="profile"
              value={profile}
              onChange={(e) => setProfile(e.target.value)}
              rows={3}
              placeholder="Describe this agent's purpose and capabilities..."
              className={inputClass}
            />
          </div>

          {/* P1: Common Configuration */}
          <div className="border-t border-stone-100 pt-5">
            <h3 className="text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-4">
              Runtime Configuration
            </h3>

            <div className="grid grid-cols-2 gap-4 mb-4">
              <div>
                <label htmlFor="maxConcurrentJobs" className={labelClass}>
                  Max Concurrent Jobs <span className="normal-case tracking-normal text-stone-300 dark:text-stone-400">(optional)</span>
                </label>
                <input
                  type="number"
                  id="maxConcurrentJobs"
                  value={maxConcurrentJobs}
                  onChange={(e) => setMaxConcurrentJobs(e.target.value)}
                  min="1"
                  placeholder="Unlimited"
                  className={inputClass}
                />
              </div>
              <div>
                <label htmlFor="standbyIdleTimeout" className={labelClass}>
                  Standby <span className="normal-case tracking-normal text-stone-300 dark:text-stone-400">(optional)</span>
                </label>
                <input
                  type="text"
                  id="standbyIdleTimeout"
                  value={standbyIdleTimeout}
                  onChange={(e) => setStandbyIdleTimeout(e.target.value)}
                  placeholder="e.g. 30m, 1h"
                  className={monoInputClass}
                />
                <p className="mt-1 text-xs text-stone-400">Auto-suspend after idle, auto-resume on new job</p>
              </div>
            </div>

            {/* Worker Defaults & Sandbox */}
            {role === 'worker' && (
            <div className="mt-4 border-t border-stone-100 pt-4">
              <h4 className="text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider mb-3">
                Worker Configuration
              </h4>
              <div className="grid grid-cols-3 gap-4 mb-3">
                <div>
                  <label htmlFor="maxParallel" className={labelClass}>Max Parallel Jobs</label>
                  <input
                    type="number"
                    id="maxParallel"
                    value={maxParallel}
                    onChange={(e) => setMaxParallel(e.target.value)}
                    min="1"
                    placeholder="4"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label htmlFor="gcMaxAgeDays" className={labelClass}>GC Max Age (Days)</label>
                  <input
                    type="number"
                    id="gcMaxAgeDays"
                    value={gcMaxAgeDays}
                    onChange={(e) => setGcMaxAgeDays(e.target.value)}
                    min="1"
                    placeholder="7"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label htmlFor="stallMinutes" className={labelClass}>Stall Minutes</label>
                  <input
                    type="number"
                    id="stallMinutes"
                    value={stallMinutes}
                    onChange={(e) => setStallMinutes(e.target.value)}
                    min="1"
                    placeholder="15"
                    className={inputClass}
                  />
                </div>
              </div>
              <div className="grid grid-cols-3 gap-4 mb-3">
                <div>
                  <label htmlFor="defaultModel" className={labelClass}>Default Model</label>
                  <input
                    type="text"
                    id="defaultModel"
                    value={defaultModel}
                    onChange={(e) => setDefaultModel(e.target.value)}
                    placeholder="e.g. claude-3-5-sonnet-20241022"
                    className={monoInputClass}
                  />
                </div>
                <div>
                  <label htmlFor="defaultEffort" className={labelClass}>Default Effort</label>
                  <input
                    type="text"
                    id="defaultEffort"
                    value={defaultEffort}
                    onChange={(e) => setDefaultEffort(e.target.value)}
                    placeholder="low, medium, high"
                    className={monoInputClass}
                  />
                </div>
                <div>
                  <label htmlFor="maxRuntime" className={labelClass}>Max Runtime</label>
                  <input
                    type="text"
                    id="maxRuntime"
                    value={maxRuntime}
                    onChange={(e) => setMaxRuntime(e.target.value)}
                    placeholder="e.g. 2h, 45m"
                    className={monoInputClass}
                  />
                </div>
              </div>
              <div className="grid grid-cols-2 gap-4">
                <div>
                  <label htmlFor="sandboxROPaths" className={labelClass}>
                    Sandbox Read-Only Paths <span className="normal-case tracking-normal text-stone-300 dark:text-stone-400">(one per line)</span>
                  </label>
                  <textarea
                    id="sandboxROPaths"
                    value={sandboxROPaths}
                    onChange={(e) => setSandboxROPaths(e.target.value)}
                    rows={2}
                    placeholder="/opt/tools&#10;/etc/ssl"
                    className={monoInputClass}
                  />
                </div>
                <div>
                  <label htmlFor="sandboxEnvAllow" className={labelClass}>
                    Sandbox Allowed Env <span className="normal-case tracking-normal text-stone-300 dark:text-stone-400">(one per line)</span>
                  </label>
                  <textarea
                    id="sandboxEnvAllow"
                    value={sandboxEnvAllow}
                    onChange={(e) => setSandboxEnvAllow(e.target.value)}
                    rows={2}
                    placeholder="PATH&#10;HOME"
                    className={monoInputClass}
                  />
                </div>
              </div>
            </div>
            )}

            {/* Orchestrator Configuration */}
            {role === 'orchestrator' && (
              <div className="mt-4 border-t border-stone-100 pt-4 space-y-4">
                <h4 className="text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider">
                  Orchestrator Configuration
                </h4>
                <div className="flex items-center justify-between gap-3 bg-stone-50 rounded-lg p-3 border border-stone-100">
                  <div>
                    <label className="text-sm font-medium text-stone-700 cursor-pointer">
                      <input
                        type="checkbox"
                        id="webTerminalEnabled"
                        checked={webTerminalEnabled}
                        onChange={(e) => setWebTerminalEnabled(e.target.checked)}
                        className="rounded border-stone-300 text-primary-600 focus:ring-primary-500 mr-2"
                      />
                      Web Terminal (ttyd)
                    </label>
                    <p className="text-xs text-stone-400 mt-0.5 ml-6">Expose a ttyd terminal on the Agent Service</p>
                  </div>
                  {webTerminalEnabled && (
                    <input
                      type="number"
                      id="webTerminalPort"
                      value={webTerminalPort}
                      onChange={(e) => setWebTerminalPort(e.target.value)}
                      min="1"
                      max="65535"
                      placeholder="8443"
                      className="w-24 px-3 py-2 rounded-lg border border-stone-200 shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 font-mono placeholder:text-stone-300 dark:placeholder:text-stone-400 placeholder:font-body"
                    />
                  )}
                </div>
                <div className="grid grid-cols-2 gap-4">
                  <div>
                    <label htmlFor="previewPortStart" className={labelClass}>Preview Port Start</label>
                    <input
                      type="number"
                      id="previewPortStart"
                      value={previewPortStart}
                      onChange={(e) => setPreviewPortStart(e.target.value)}
                      min="1"
                      max="65535"
                      placeholder="e.g. 18060"
                      className={inputClass}
                    />
                  </div>
                  <div>
                    <label htmlFor="previewPortEnd" className={labelClass}>Preview Port End</label>
                    <input
                      type="number"
                      id="previewPortEnd"
                      value={previewPortEnd}
                      onChange={(e) => setPreviewPortEnd(e.target.value)}
                      min="1"
                      max="65535"
                      placeholder="e.g. 18079"
                      className={inputClass}
                    />
                  </div>
                </div>
                <div>
                  <label htmlFor="a2aLabels" className={labelClass}>
                    A2A Service Labels <span className="normal-case tracking-normal text-stone-300 dark:text-stone-400">(optional, key=value per line)</span>
                  </label>
                  <textarea
                    id="a2aLabels"
                    value={a2aLabels}
                    onChange={(e) => setA2aLabels(e.target.value)}
                    rows={2}
                    placeholder="a2a.example.com/agent=true"
                    className={monoInputClass}
                  />
                </div>
              </div>
            )}

            {/* Persistence */}
            <div className="space-y-3">
              <div className="flex items-center justify-between gap-3 bg-stone-50 rounded-lg p-3 border border-stone-100">
                <div>
                  <label className="text-sm font-medium text-stone-700 cursor-pointer">
                    <input
                      type="checkbox"
                      checked={sessionsEnabled}
                      onChange={(e) => setSessionsEnabled(e.target.checked)}
                      className="rounded border-stone-300 text-primary-600 focus:ring-primary-500 mr-2"
                    />
                    Session Persistence
                  </label>
                  <p className="text-xs text-stone-400 mt-0.5 ml-6">Persist conversation history across restarts</p>
                </div>
                {sessionsEnabled && (
                  <input
                    type="text"
                    value={sessionsSize}
                    onChange={(e) => setSessionsSize(e.target.value)}
                    placeholder="1Gi"
                    className="w-24 px-3 py-2 rounded-lg border border-stone-200 shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 font-mono placeholder:text-stone-300 dark:placeholder:text-stone-400 placeholder:font-body"
                  />
                )}
              </div>

              <div className="flex items-center justify-between gap-3 bg-stone-50 rounded-lg p-3 border border-stone-100">
                <div>
                  <label className="text-sm font-medium text-stone-700 cursor-pointer">
                    <input
                      type="checkbox"
                      checked={workspacePersistEnabled}
                      onChange={(e) => setWorkspacePersistEnabled(e.target.checked)}
                      className="rounded border-stone-300 text-primary-600 focus:ring-primary-500 mr-2"
                    />
                    Workspace Persistence
                  </label>
                  <p className="text-xs text-stone-400 mt-0.5 ml-6">Persist workspace files across restarts</p>
                </div>
                {workspacePersistEnabled && (
                  <input
                    type="text"
                    value={workspacePersistSize}
                    onChange={(e) => setWorkspacePersistSize(e.target.value)}
                    placeholder="10Gi"
                    className="w-24 px-3 py-2 rounded-lg border border-stone-200 shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 font-mono placeholder:text-stone-300 dark:placeholder:text-stone-400 placeholder:font-body"
                  />
                )}
              </div>
            </div>
          </div>

          {/* P2: Advanced Configuration (collapsible) */}
          <div className="border-t border-stone-100 pt-5">
            <button
              type="button"
              onClick={() => setShowAdvanced(!showAdvanced)}
              className="flex items-center gap-1.5 text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider hover:text-stone-600 transition-colors"
            >
              <svg
                className={`w-3.5 h-3.5 transition-transform ${showAdvanced ? 'rotate-90' : ''}`}
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                strokeWidth="2"
              >
                <path d="M9 5l7 7-7 7" strokeLinecap="round" strokeLinejoin="round" />
              </svg>
              Advanced Configuration
            </button>

            {showAdvanced && (
              <div className="mt-4 space-y-4">
                {/* Port */}
                <div className="max-w-xs">
                  <label htmlFor="port" className={labelClass}>
                    Server Port <span className="normal-case tracking-normal text-stone-300 dark:text-stone-400">(default: 4096)</span>
                  </label>
                  <input
                    type="number"
                    id="port"
                    value={port}
                    onChange={(e) => setPort(e.target.value)}
                    min="1"
                    max="65535"
                    placeholder="4096"
                    className={inputClass}
                  />
                </div>

                {/* Proxy */}
                <div>
                  <span className={labelClass}>
                    Proxy <span className="normal-case tracking-normal text-stone-300 dark:text-stone-400">(optional)</span>
                  </span>
                  <div className="grid grid-cols-2 gap-4 mt-1.5">
                    <div>
                      <input
                        type="text"
                        value={httpProxy}
                        onChange={(e) => setHttpProxy(e.target.value)}
                        placeholder="HTTP Proxy (e.g. http://proxy:8080)"
                        className={monoInputClass}
                      />
                    </div>
                    <div>
                      <input
                        type="text"
                        value={httpsProxy}
                        onChange={(e) => setHttpsProxy(e.target.value)}
                        placeholder="HTTPS Proxy (e.g. http://proxy:8080)"
                        className={monoInputClass}
                      />
                    </div>
                  </div>
                  <div className="mt-2">
                    <input
                      type="text"
                      value={noProxy}
                      onChange={(e) => setNoProxy(e.target.value)}
                      placeholder="No Proxy (e.g. localhost,127.0.0.1,10.0.0.0/8)"
                      className={monoInputClass}
                    />
                  </div>
                </div>
              </div>
            )}
          </div>

          {/* Error */}
          {createMutation.isError && (
            <div className="bg-red-50 border border-red-200 rounded-lg p-4">
              <p className="text-red-700 text-sm">
                {(createMutation.error as Error).message}
              </p>
            </div>
          )}

          {/* Actions */}
          <div className="pt-2">
            <div className="flex justify-end space-x-3">
              <Link
                to="/agents"
                className="px-4 py-2.5 text-sm font-medium text-stone-600 bg-white shadow-ring rounded-lg hover:shadow-card transition-all"
              >
                Cancel
              </Link>
              <button
                type="submit"
                disabled={createMutation.isPending || !isValid}
                className="px-5 py-2.5 text-sm font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-40 disabled:cursor-not-allowed transition-colors"
              >
                {createMutation.isPending ? 'Creating...' : 'Create Agent'}
              </button>
            </div>
            {!isValid && !createMutation.isPending && missingReason && (
              <p className="text-xs text-stone-500 text-right mt-1.5">{missingReason}</p>
            )}
          </div>
        </form>
      </div>
    </div>
  );
}

export default AgentCreatePage;
