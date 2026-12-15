import React, { useEffect, useMemo, useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, {
  CreateAgentRequest,
  CredentialInfo,
  engineDisplayName,
} from '../api/client';
import { useToast } from '../contexts/ToastContext';
import Breadcrumbs from '../components/Breadcrumbs';
import Checkbox from '../components/Checkbox';
import MultiSelect from '../components/MultiSelect';
import Select from '../components/Select';

const labelClass = 'block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5';
const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-900 shadow-sm text-sm text-stone-700 dark:text-stone-200 focus:outline-none focus:ring-2 focus:ring-primary-500/30 focus:border-primary-500';
const monoInputClass = `${inputClass} font-mono`;
const sectionCardClass =
  'bg-white dark:bg-stone-900 rounded-xl border border-stone-200/80 dark:border-stone-800 shadow-card p-6 space-y-4 scroll-mt-20';

interface ExtraPortRow {
  name: string;
  port: string;
  protocol: string;
}

interface SkillRow {
  name: string;
  repository: string;
  ref: string;
  path: string;
}

interface PluginRow {
  name: string;
  target: 'server' | 'tui';
}

const SECTIONS = [
  { id: 'section-identity', label: 'Identity' },
  { id: 'section-engine', label: 'Engine and Model' },
  { id: 'section-projects-team', label: 'Projects and Team' },
  { id: 'section-storage', label: 'Storage' },
  { id: 'section-resources-pod', label: 'Resources and Pod' },
  { id: 'section-network-ports', label: 'Network and Ports' },
  { id: 'section-credentials', label: 'Credentials' },
  { id: 'section-contexts-skills-plugins', label: 'Contexts, Skills, and Plugins' },
  { id: 'section-quota', label: 'Quota' },
  { id: 'section-standby-lifecycle', label: 'Standby and Lifecycle' },
  { id: 'section-advanced', label: 'Advanced' },
] as const;

export default function AgentEditPage() {
  const { namespace = '', name = '' } = useParams<{ namespace: string; name: string }>();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { addToast } = useToast();

  const { data: agent, isLoading, isError, error } = useQuery({
    queryKey: ['agent', namespace, name],
    queryFn: () => api.getAgent(namespace, name),
    enabled: !!namespace && !!name,
  });

  const { data: serviceAccountsData } = useQuery({
    queryKey: ['serviceaccounts', namespace],
    queryFn: () => api.listServiceAccounts(namespace),
    enabled: !!namespace,
  });

  const { data: projectsData } = useQuery({
    queryKey: ['projects', namespace],
    queryFn: () => api.listProjects(namespace),
    enabled: !!namespace,
  });

  const { data: teamsData } = useQuery({
    queryKey: ['teams', namespace],
    queryFn: () => api.listTeams(namespace),
    enabled: !!namespace,
  });

  const { data: templatesData } = useQuery({
    queryKey: ['agentTemplates', namespace],
    queryFn: () => api.listAgentTemplates(namespace),
    enabled: !!namespace,
  });

  // Identity
  const [templateName, setTemplateName] = useState('');
  const [profile, setProfile] = useState('');

  // Engine and Model
  const [engine, setEngine] = useState<'opencode' | 'antigravity' | 'claude-code' | ''>('');
  const [workspaceDir, setWorkspaceDir] = useState('');
  const [maxConcurrentJobs, setMaxConcurrentJobs] = useState('');

  // Projects and Team
  const [projects, setProjects] = useState<string[]>(['default']);
  const [teamName, setTeamName] = useState('');

  // Storage
  const [sessionsSize, setSessionsSize] = useState('');
  const [sessionsStorageClass, setSessionsStorageClass] = useState('');
  const [workspaceSize, setWorkspaceSize] = useState('');
  const [workspaceStorageClass, setWorkspaceStorageClass] = useState('');

  // Resources and Pod
  const [serviceAccountName, setServiceAccountName] = useState('');
  const [imagePullSecrets, setImagePullSecrets] = useState<string[]>([]);
  const [newPullSecret, setNewPullSecret] = useState('');

  // Network and Ports
  const [port, setPort] = useState('');
  const [extraPorts, setExtraPorts] = useState<ExtraPortRow[]>([]);
  const [httpProxy, setHttpProxy] = useState('');
  const [httpsProxy, setHttpsProxy] = useState('');
  const [noProxy, setNoProxy] = useState('');
  const [caBundle, setCaBundle] = useState('');
  const [webTerminalEnabled, setWebTerminalEnabled] = useState(true);
  const [webTerminalPort, setWebTerminalPort] = useState('');

  // Credentials
  const [credentials, setCredentials] = useState<CredentialInfo[]>([]);

  // Skills & Plugins
  const [skills, setSkills] = useState<SkillRow[]>([]);
  const [plugins, setPlugins] = useState<PluginRow[]>([]);

  // Quota
  const [maxJobStarts, setMaxJobStarts] = useState('');
  const [windowSeconds, setWindowSeconds] = useState('');

  // Standby and Lifecycle
  const [suspend, setSuspend] = useState(false);
  const [idleTimeout, setIdleTimeout] = useState('');

  // UI state
  const [isDirty, setIsDirty] = useState(false);
  const [showChanges, setShowChanges] = useState(false);
  const [activeSection, setActiveSection] = useState<string>(SECTIONS[0].id);

  useEffect(() => {
    if (!agent) return;
    setTemplateName(agent.templateRef?.name || '');
    setProfile(agent.profile || '');
    setEngine(agent.engine || '');
    setWorkspaceDir(agent.workspaceDir || '');
    setMaxConcurrentJobs(agent.maxConcurrentJobs != null ? String(agent.maxConcurrentJobs) : '');
    setProjects(
      agent.projects && agent.projects.length > 0
        ? agent.projects.map((p) => p.name)
        : ['default'],
    );
    setTeamName(agent.teamRef?.name || '');
    setSessionsSize(agent.persistence?.sessions?.size || '');
    setSessionsStorageClass(agent.persistence?.sessions?.storageClassName || '');
    setWorkspaceSize(agent.persistence?.workspace?.size || '');
    setWorkspaceStorageClass(agent.persistence?.workspace?.storageClassName || '');
    setServiceAccountName(agent.serviceAccountName || '');
    setImagePullSecrets(agent.imagePullSecrets || []);
    setPort(agent.port != null ? String(agent.port) : '');
    setExtraPorts(
      (agent.extraPorts || []).map((ep) => ({
        name: ep.name,
        port: String(ep.port),
        protocol: ep.protocol || 'TCP',
      })),
    );
    setHttpProxy(agent.proxy?.httpProxy || '');
    setHttpsProxy(agent.proxy?.httpsProxy || '');
    setNoProxy(agent.proxy?.noProxy || '');
    setCaBundle(agent.caBundle || '');
    setWebTerminalEnabled(agent.webTerminal?.enabled ?? agent.orchestrator?.webTerminal?.enabled ?? true);
    const termPort = agent.webTerminal?.port ?? agent.orchestrator?.webTerminal?.port;
    setWebTerminalPort(termPort ? String(termPort) : '');
    setCredentials(agent.credentials || []);
    setSkills(
      (agent.skills || []).map((s) => ({
        name: s.name,
        repository: s.git?.repository || '',
        ref: s.git?.ref || '',
        path: s.git?.path || '',
      })),
    );
    setPlugins(
      (agent.plugins || []).map((p) => ({
        name: p.name,
        target: (p.target === 'tui' ? 'tui' : 'server') as 'server' | 'tui',
      })),
    );
    setMaxJobStarts(agent.quota?.maxJobStarts != null ? String(agent.quota.maxJobStarts) : '');
    setWindowSeconds(agent.quota?.windowSeconds != null ? String(agent.quota.windowSeconds) : '');
    setSuspend(Boolean(agent.suspend ?? agent.serverStatus?.suspended));
    setIdleTimeout(agent.standby?.idleTimeout || '');
    setIsDirty(false);
  }, [agent]);

  useEffect(() => {
    if (!isDirty) return;
    const handler = (e: BeforeUnloadEvent) => {
      e.preventDefault();
      e.returnValue = '';
    };
    window.addEventListener('beforeunload', handler);
    return () => window.removeEventListener('beforeunload', handler);
  }, [isDirty]);

  const changes = useMemo(() => {
    if (!agent) return [];
    const list: { field: string; from: string; to: string }[] = [];
    const cmp = (field: string, orig: string, curr: string) => {
      if (orig !== curr) list.push({ field, from: orig || '(unset)', to: curr || '(unset)' });
    };
    cmp('Template', agent.templateRef?.name || '', templateName);
    cmp('Profile', agent.profile || '', profile);
    cmp('AI Engine', agent.engine || '', engine);
    cmp('Workspace Directory', agent.workspaceDir || '', workspaceDir);
    cmp(
      'Max Concurrent Jobs',
      agent.maxConcurrentJobs != null ? String(agent.maxConcurrentJobs) : '',
      maxConcurrentJobs,
    );
    const origProjects = (
      agent.projects && agent.projects.length > 0
        ? agent.projects.map((p) => p.name)
        : ['default']
    ).join(', ');
    cmp('Projects', origProjects, projects.join(', '));
    cmp('Team', agent.teamRef?.name || '', teamName);
    cmp('Sessions Size', agent.persistence?.sessions?.size || '', sessionsSize);
    cmp('Sessions Storage Class', agent.persistence?.sessions?.storageClassName || '', sessionsStorageClass);
    cmp('Workspace Size', agent.persistence?.workspace?.size || '', workspaceSize);
    cmp('Workspace Storage Class', agent.persistence?.workspace?.storageClassName || '', workspaceStorageClass);
    cmp('Service Account', agent.serviceAccountName || '', serviceAccountName);
    cmp('Image Pull Secrets', (agent.imagePullSecrets || []).join(', '), imagePullSecrets.join(', '));
    cmp('Server Port', agent.port != null ? String(agent.port) : '', port);
    cmp('HTTP Proxy', agent.proxy?.httpProxy || '', httpProxy);
    cmp('HTTPS Proxy', agent.proxy?.httpsProxy || '', httpsProxy);
    cmp('No Proxy', agent.proxy?.noProxy || '', noProxy);
    cmp('CA Bundle', agent.caBundle || '', caBundle);
    const origWT = agent.webTerminal?.enabled ?? agent.orchestrator?.webTerminal?.enabled ?? true;
    cmp('Dashboard Terminal', String(origWT), String(webTerminalEnabled));
    cmp('Max Job Starts', agent.quota?.maxJobStarts != null ? String(agent.quota.maxJobStarts) : '', maxJobStarts);
    cmp('Window Seconds', agent.quota?.windowSeconds != null ? String(agent.quota.windowSeconds) : '', windowSeconds);
    cmp('Suspend', String(Boolean(agent.suspend ?? agent.serverStatus?.suspended)), String(suspend));
    cmp('Standby Idle Timeout', agent.standby?.idleTimeout || '', idleTimeout);
    return list;
  }, [
    agent,
    templateName,
    profile,
    engine,
    workspaceDir,
    maxConcurrentJobs,
    projects,
    teamName,
    sessionsSize,
    sessionsStorageClass,
    workspaceSize,
    workspaceStorageClass,
    serviceAccountName,
    imagePullSecrets,
    port,
    httpProxy,
    httpsProxy,
    noProxy,
    caBundle,
    webTerminalEnabled,
    maxJobStarts,
    windowSeconds,
    suspend,
    idleTimeout,
  ]);

  const quotaError =
    (maxJobStarts.trim() !== '' && windowSeconds.trim() === '') ||
    (maxJobStarts.trim() === '' && windowSeconds.trim() !== '')
      ? 'Max Job Starts and Window Seconds must be set together.'
      : '';

  const projectsError = projects.length === 0 ? 'Select at least one project.' : '';

  const updateMutation = useMutation({
    mutationFn: (payload: CreateAgentRequest) => api.updateAgent(namespace, name, payload),
    onSuccess: () => {
      setIsDirty(false);
      queryClient.invalidateQueries({ queryKey: ['agent', namespace, name] });
      addToast(`Agent ${name} updated`, 'success');
      navigate(`/agents/${namespace}/${name}`);
    },
  });

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    if (!agent || projectsError || quotaError) return;
    const payload: CreateAgentRequest = {
      name,
      role: (agent.role as 'worker' | 'orchestrator') || 'worker',
      workspaceDir: workspaceDir.trim() || agent.workspaceDir,
      projects: projects.map((p) => ({ name: p })),
      webTerminal: {
        enabled: webTerminalEnabled,
        ...(webTerminalPort ? { port: parseInt(webTerminalPort, 10) } : {}),
      },
    };
    if (templateName) payload.templateRef = { name: templateName };
    if (engine) payload.engine = engine;
    if (profile.trim()) payload.profile = profile.trim();
    if (maxConcurrentJobs.trim()) payload.maxConcurrentJobs = parseInt(maxConcurrentJobs, 10);
    if (teamName) payload.teamRef = { name: teamName };
    if (serviceAccountName.trim()) payload.serviceAccountName = serviceAccountName.trim();
    if (imagePullSecrets.length > 0) payload.imagePullSecrets = imagePullSecrets;
    if (sessionsSize.trim() || sessionsStorageClass.trim() || workspaceSize.trim() || workspaceStorageClass.trim()) {
      payload.persistence = {
        ...(sessionsSize.trim() || sessionsStorageClass.trim()
          ? {
              sessions: {
                ...(sessionsSize.trim() ? { size: sessionsSize.trim() } : {}),
                ...(sessionsStorageClass.trim() ? { storageClassName: sessionsStorageClass.trim() } : {}),
              },
            }
          : {}),
        ...(workspaceSize.trim() || workspaceStorageClass.trim()
          ? {
              workspace: {
                ...(workspaceSize.trim() ? { size: workspaceSize.trim() } : {}),
                ...(workspaceStorageClass.trim() ? { storageClassName: workspaceStorageClass.trim() } : {}),
              },
            }
          : {}),
      };
    }
    if (port.trim()) payload.port = parseInt(port, 10);
    const validExtraPorts = extraPorts
      .filter((ep) => ep.name.trim() && ep.port.trim())
      .map((ep) => ({
        name: ep.name.trim(),
        port: parseInt(ep.port, 10),
        protocol: ep.protocol || 'TCP',
      }));
    if (validExtraPorts.length > 0) payload.extraPorts = validExtraPorts;
    if (httpProxy.trim() || httpsProxy.trim() || noProxy.trim()) {
      payload.proxy = {
        ...(httpProxy.trim() ? { httpProxy: httpProxy.trim() } : {}),
        ...(httpsProxy.trim() ? { httpsProxy: httpsProxy.trim() } : {}),
        ...(noProxy.trim() ? { noProxy: noProxy.trim() } : {}),
      };
    }
    if (caBundle.trim()) payload.caBundle = caBundle.trim();
    const validCreds = credentials.filter((c) => c.name.trim() && c.secretRef.trim());
    if (validCreds.length > 0) payload.credentials = validCreds;
    const validSkills = skills
      .filter((s) => s.name.trim() && s.repository.trim())
      .map((s) => ({
        name: s.name.trim(),
        git: {
          repository: s.repository.trim(),
          ...(s.ref.trim() ? { ref: s.ref.trim() } : {}),
          ...(s.path.trim() ? { path: s.path.trim() } : {}),
        },
      }));
    if (validSkills.length > 0) payload.skills = validSkills;
    const validPlugins = plugins
      .filter((p) => p.name.trim())
      .map((p) => ({ name: p.name.trim(), target: p.target }));
    if (validPlugins.length > 0) payload.plugins = validPlugins;
    if (maxJobStarts.trim() && windowSeconds.trim()) {
      payload.quota = {
        maxJobStarts: parseInt(maxJobStarts, 10),
        windowSeconds: parseInt(windowSeconds, 10),
      };
    }
    if (suspend) payload.suspend = true;
    if (idleTimeout.trim()) payload.standby = { idleTimeout: idleTimeout.trim() };

    updateMutation.mutate(payload);
  };

  if (isLoading) {
    return <div className="p-6 text-sm text-stone-500">Loading agent...</div>;
  }

  if (isError || !agent) {
    return (
      <div className="p-6 text-sm text-red-600">
        {(error as Error)?.message || 'Failed to load agent.'}
      </div>
    );
  }

  const allProjectNames = Array.from(
    new Set(['default', ...projects, ...(projectsData?.projects || []).map((p) => p.name)]),
  ).sort();

  const errStatus = (updateMutation.error as { status?: number } | null)?.status;
  const errMsg =
    errStatus === 409
      ? 'The agent changed, reload'
      : (updateMutation.error as Error | undefined)?.message;

  return (
    <div className="pb-16">
      <Breadcrumbs
        items={[
          { label: 'Agents', to: '/agents' },
          { label: name, to: `/agents/${namespace}/${name}` },
          { label: 'Edit' },
        ]}
      />

      <div className="mb-6">
        <h2 className="font-display text-xl font-bold text-stone-900 dark:text-stone-100">Agent Settings</h2>
        <p className="text-sm text-stone-400 mt-0.5">
          Saving rolls the agent&apos;s pod when pod-affecting fields change.
        </p>
      </div>

      <div className="lg:grid lg:grid-cols-[220px_1fr] lg:gap-6 items-start">
        {/* Section Navigator */}
        <nav
          aria-label="Settings sections"
          className="hidden lg:block sticky top-6 bg-white dark:bg-stone-900 rounded-xl border border-stone-200/80 dark:border-stone-800 shadow-card p-3 space-y-0.5"
        >
          {SECTIONS.map((sec) => (
            <a
              key={sec.id}
              href={`#${sec.id}`}
              onClick={() => setActiveSection(sec.id)}
              className={`block px-3 py-2 rounded-lg text-xs font-medium transition-colors ${
                activeSection === sec.id
                  ? 'bg-primary-50 dark:bg-primary-950/40 text-primary-700 dark:text-primary-300'
                  : 'text-stone-600 dark:text-stone-400 hover:bg-stone-50 dark:hover:bg-stone-800'
              }`}
            >
              {sec.label}
            </a>
          ))}
        </nav>

        <form onSubmit={handleSubmit} className="space-y-6">
          {/* 1. Identity */}
          <section id="section-identity" className={sectionCardClass}>
            <h3 className="font-display text-base font-semibold text-stone-900 dark:text-stone-100">Identity</h3>
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-4 bg-stone-50 dark:bg-stone-800/60 p-4 rounded-lg border border-stone-200 dark:border-stone-700">
              <div>
                <span className={labelClass}>Namespace</span>
                <div className="text-sm font-mono text-stone-700 dark:text-stone-200">{namespace}</div>
              </div>
              <div>
                <span className={labelClass}>Name</span>
                <div className="text-sm font-mono text-stone-700 dark:text-stone-200">{name}</div>
              </div>
              <div>
                <span className={labelClass}>Role</span>
                <div className="text-sm font-mono text-stone-700 dark:text-stone-200">{agent.role || 'worker'}</div>
              </div>
              <p className="sm:col-span-3 text-xs text-stone-400">
                Name, namespace, and role are immutable after creation.
              </p>
            </div>

            <div>
              <label htmlFor="edit-template" className={labelClass}>Agent Template</label>
              <Select
                id="edit-template"
                value={templateName}
                onChange={(v) => {
                  setTemplateName(v);
                  setIsDirty(true);
                }}
                options={[
                  { value: '', label: 'None' },
                  ...(templatesData?.templates || []).map((t) => ({ value: t.name, label: t.name })),
                ]}
                placeholder="None"
              />
            </div>

            <div>
              <label htmlFor="edit-profile" className={labelClass}>Profile</label>
              <textarea
                id="edit-profile"
                value={profile}
                onChange={(e) => {
                  setProfile(e.target.value);
                  setIsDirty(true);
                }}
                rows={3}
                className={inputClass}
              />
            </div>
          </section>

          {/* 2. Engine and Model */}
          <section id="section-engine" className={sectionCardClass}>
            <h3 className="font-display text-base font-semibold text-stone-900 dark:text-stone-100">Engine and Model</h3>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <div>
                <label htmlFor="edit-engine" className={labelClass}>AI Engine</label>
                <Select
                  id="edit-engine"
                  value={engine || 'opencode'}
                  onChange={(v) => {
                    setEngine(v as 'opencode' | 'antigravity' | 'claude-code');
                    setIsDirty(true);
                  }}
                  options={['opencode', 'antigravity', 'claude-code'].map((id) => ({
                    value: id,
                    label: engineDisplayName(id),
                  }))}
                />
              </div>
              <div>
                <label htmlFor="edit-workspaceDir" className={labelClass}>Workspace Directory</label>
                <input
                  id="edit-workspaceDir"
                  type="text"
                  value={workspaceDir}
                  onChange={(e) => {
                    setWorkspaceDir(e.target.value);
                    setIsDirty(true);
                  }}
                  className={monoInputClass}
                />
              </div>
              {agent.role !== 'orchestrator' && (
                <div>
                  <label htmlFor="edit-maxConcurrentJobs" className={labelClass}>Max Concurrent Jobs</label>
                  <input
                    id="edit-maxConcurrentJobs"
                    type="number"
                    min={1}
                    value={maxConcurrentJobs}
                    onChange={(e) => {
                      setMaxConcurrentJobs(e.target.value);
                      setIsDirty(true);
                    }}
                    placeholder="Unlimited"
                    className={monoInputClass}
                  />
                </div>
              )}
            </div>
          </section>

          {/* 3. Projects and Team */}
          <section id="section-projects-team" className={sectionCardClass}>
            <h3 className="font-display text-base font-semibold text-stone-900 dark:text-stone-100">Projects and Team</h3>
            <div>
              <span className={labelClass}>Projects</span>
              <div className="flex flex-wrap items-center gap-2 mb-2">
                {projects.map((proj) => (
                  <Link
                    key={proj}
                    to={`/projects/${namespace}/${proj}`}
                    className="inline-flex items-center px-2.5 py-1 rounded-full text-xs font-mono bg-stone-100 dark:bg-stone-800 text-stone-700 dark:text-stone-200 border border-stone-200 dark:border-stone-700 hover:border-primary-300"
                  >
                    {proj}
                  </Link>
                ))}
              </div>
              <MultiSelect
                label="Projects"
                allLabel="Select projects"
                options={allProjectNames.map((p) => ({ value: p, label: p }))}
                selected={projects}
                onChange={(next) => {
                  setProjects(next);
                  setIsDirty(true);
                }}
              />
              {projectsError && (
                <p className="mt-1.5 text-xs text-red-600" role="alert">
                  {projectsError}
                </p>
              )}
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <div>
                <label htmlFor="edit-team" className={labelClass}>Team</label>
                <Select
                  id="edit-team"
                  value={teamName}
                  onChange={(v) => {
                    setTeamName(v);
                    setIsDirty(true);
                  }}
                  options={[
                    { value: '', label: 'None' },
                    ...(teamsData?.teams || []).map((t) => ({ value: t.group, label: t.group })),
                  ]}
                  placeholder="None"
                />
              </div>
            </div>
          </section>

          {/* 4. Storage */}
          <section id="section-storage" className={sectionCardClass}>
            <h3 className="font-display text-base font-semibold text-stone-900 dark:text-stone-100">Storage</h3>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <div>
                <label htmlFor="edit-sessionsSize" className={labelClass}>Sessions Volume Size</label>
                <input
                  id="edit-sessionsSize"
                  type="text"
                  value={sessionsSize}
                  onChange={(e) => {
                    setSessionsSize(e.target.value);
                    setIsDirty(true);
                  }}
                  placeholder="1Gi"
                  className={monoInputClass}
                />
              </div>
              <div>
                <label htmlFor="edit-sessionsStorageClass" className={labelClass}>Sessions Storage Class</label>
                <input
                  id="edit-sessionsStorageClass"
                  type="text"
                  value={sessionsStorageClass}
                  onChange={(e) => {
                    setSessionsStorageClass(e.target.value);
                    setIsDirty(true);
                  }}
                  placeholder="Cluster default"
                  className={monoInputClass}
                />
              </div>
              <div>
                <label htmlFor="edit-workspaceSize" className={labelClass}>Workspace Volume Size</label>
                <input
                  id="edit-workspaceSize"
                  type="text"
                  value={workspaceSize}
                  onChange={(e) => {
                    setWorkspaceSize(e.target.value);
                    setIsDirty(true);
                  }}
                  placeholder="10Gi"
                  className={monoInputClass}
                />
              </div>
              <div>
                <label htmlFor="edit-workspaceStorageClass" className={labelClass}>Workspace Storage Class</label>
                <input
                  id="edit-workspaceStorageClass"
                  type="text"
                  value={workspaceStorageClass}
                  onChange={(e) => {
                    setWorkspaceStorageClass(e.target.value);
                    setIsDirty(true);
                  }}
                  placeholder="Cluster default"
                  className={monoInputClass}
                />
              </div>
            </div>
          </section>

          {/* 5. Resources and Pod */}
          <section id="section-resources-pod" className={sectionCardClass}>
            <h3 className="font-display text-base font-semibold text-stone-900 dark:text-stone-100">Resources and Pod</h3>
            <div>
              <label htmlFor="edit-serviceAccountName" className={labelClass}>Service Account</label>
              <Select
                id="edit-serviceAccountName"
                value={serviceAccountName}
                onChange={(v) => {
                  setServiceAccountName(v);
                  setIsDirty(true);
                }}
                options={[
                  { value: '', label: 'default' },
                  ...(serviceAccountsData?.serviceAccounts || [])
                    .filter((sa) => sa.name !== 'default')
                    .map((sa) => ({ value: sa.name, label: sa.name })),
                ]}
                placeholder="default"
              />
              <Link to="/service-accounts" className="mt-1 inline-block text-xs text-primary-600 hover:underline">
                Create a service account
              </Link>
            </div>

            <div>
              <span className={labelClass}>Image Pull Secrets</span>
              <div className="space-y-2">
                {imagePullSecrets.map((sec, idx) => (
                  <div key={idx} className="flex items-center gap-2">
                    <span className="flex-1 px-3 py-1.5 rounded-lg bg-stone-50 dark:bg-stone-800 border border-stone-200 dark:border-stone-700 font-mono text-xs text-stone-700 dark:text-stone-200">
                      {sec}
                    </span>
                    <button
                      type="button"
                      onClick={() => {
                        setImagePullSecrets((prev) => prev.filter((_, i) => i !== idx));
                        setIsDirty(true);
                      }}
                      className="px-2.5 py-1.5 text-xs text-red-600 hover:bg-red-50 rounded-lg"
                    >
                      Remove
                    </button>
                  </div>
                ))}
                <div className="flex items-center gap-2">
                  <input
                    type="text"
                    value={newPullSecret}
                    onChange={(e) => setNewPullSecret(e.target.value)}
                    placeholder="Secret name"
                    aria-label="New image pull secret"
                    className={monoInputClass}
                  />
                  <button
                    type="button"
                    onClick={() => {
                      const trimmed = newPullSecret.trim();
                      if (!trimmed) return;
                      setImagePullSecrets((prev) => [...prev, trimmed]);
                      setNewPullSecret('');
                      setIsDirty(true);
                    }}
                    className="px-3 py-2 text-xs font-medium text-stone-700 dark:text-stone-200 bg-stone-100 dark:bg-stone-800 hover:bg-stone-200 dark:hover:bg-stone-700 rounded-lg shrink-0"
                  >
                    Add Secret
                  </button>
                </div>
              </div>
            </div>
          </section>

          {/* 6. Network and Ports */}
          <section id="section-network-ports" className={sectionCardClass}>
            <h3 className="font-display text-base font-semibold text-stone-900 dark:text-stone-100">Network and Ports</h3>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <div>
                <label htmlFor="edit-port" className={labelClass}>Server Port</label>
                <input
                  id="edit-port"
                  type="number"
                  value={port}
                  onChange={(e) => {
                    setPort(e.target.value);
                    setIsDirty(true);
                  }}
                  placeholder="4096"
                  className={monoInputClass}
                />
              </div>
              <div>
                <label htmlFor="edit-caBundle" className={labelClass}>CA Bundle ConfigMap</label>
                <input
                  id="edit-caBundle"
                  type="text"
                  value={caBundle}
                  onChange={(e) => {
                    setCaBundle(e.target.value);
                    setIsDirty(true);
                  }}
                  placeholder="Optional ConfigMap name"
                  className={monoInputClass}
                />
              </div>
              <div>
                <label htmlFor="edit-httpProxy" className={labelClass}>HTTP Proxy</label>
                <input
                  id="edit-httpProxy"
                  type="text"
                  value={httpProxy}
                  onChange={(e) => {
                    setHttpProxy(e.target.value);
                    setIsDirty(true);
                  }}
                  placeholder="http://proxy.example.org:8080"
                  className={monoInputClass}
                />
              </div>
              <div>
                <label htmlFor="edit-httpsProxy" className={labelClass}>HTTPS Proxy</label>
                <input
                  id="edit-httpsProxy"
                  type="text"
                  value={httpsProxy}
                  onChange={(e) => {
                    setHttpsProxy(e.target.value);
                    setIsDirty(true);
                  }}
                  placeholder="http://proxy.example.org:8080"
                  className={monoInputClass}
                />
              </div>
              <div className="sm:col-span-2">
                <label htmlFor="edit-noProxy" className={labelClass}>No Proxy</label>
                <input
                  id="edit-noProxy"
                  type="text"
                  value={noProxy}
                  onChange={(e) => {
                    setNoProxy(e.target.value);
                    setIsDirty(true);
                  }}
                  placeholder="localhost,127.0.0.1,.example.org"
                  className={monoInputClass}
                />
              </div>
            </div>

            <div className="space-y-2 pt-2">
              <div className="flex items-center justify-between">
                <span className={labelClass}>Extra Ports</span>
                <button
                  type="button"
                  onClick={() => {
                    setExtraPorts((prev) => [...prev, { name: '', port: '', protocol: 'TCP' }]);
                    setIsDirty(true);
                  }}
                  className="text-xs font-medium text-primary-600 hover:underline"
                >
                  + Add Port
                </button>
              </div>
              {extraPorts.map((ep, idx) => (
                <div key={idx} className="grid grid-cols-1 sm:grid-cols-[1fr_100px_100px_auto] gap-2 items-center">
                  <input
                    type="text"
                    placeholder="Name"
                    value={ep.name}
                    onChange={(e) => {
                      const next = [...extraPorts];
                      next[idx] = { ...next[idx], name: e.target.value };
                      setExtraPorts(next);
                      setIsDirty(true);
                    }}
                    className={monoInputClass}
                  />
                  <input
                    type="number"
                    placeholder="Port"
                    value={ep.port}
                    onChange={(e) => {
                      const next = [...extraPorts];
                      next[idx] = { ...next[idx], port: e.target.value };
                      setExtraPorts(next);
                      setIsDirty(true);
                    }}
                    className={monoInputClass}
                  />
                  <Select
                    value={ep.protocol}
                    onChange={(v) => {
                      const next = [...extraPorts];
                      next[idx] = { ...next[idx], protocol: v };
                      setExtraPorts(next);
                      setIsDirty(true);
                    }}
                    options={[
                      { value: 'TCP', label: 'TCP' },
                      { value: 'UDP', label: 'UDP' },
                    ]}
                  />
                  <button
                    type="button"
                    onClick={() => {
                      setExtraPorts((prev) => prev.filter((_, i) => i !== idx));
                      setIsDirty(true);
                    }}
                    className="px-2 py-1.5 text-xs text-red-600 hover:bg-red-50 rounded-lg"
                  >
                    Remove
                  </button>
                </div>
              ))}
            </div>

            <div className="pt-2 border-t border-stone-100 dark:border-stone-800 space-y-3">
              <Checkbox
                id="edit-webTerminalEnabled"
                checked={webTerminalEnabled}
                onChange={(checked) => {
                  setWebTerminalEnabled(checked);
                  setIsDirty(true);
                }}
                label="Dashboard Terminal"
                hint="Show an embedded terminal on the agent page. Access follows your dashboard sign-in."
              />
              {webTerminalEnabled && (
                <div className="max-w-xs">
                  <label htmlFor="edit-webTerminalPort" className={labelClass}>Terminal Port</label>
                  <input
                    id="edit-webTerminalPort"
                    type="number"
                    value={webTerminalPort}
                    onChange={(e) => {
                      setWebTerminalPort(e.target.value);
                      setIsDirty(true);
                    }}
                    placeholder="Default"
                    className={monoInputClass}
                  />
                </div>
              )}
            </div>
          </section>

          {/* 7. Credentials */}
          <section id="section-credentials" className={sectionCardClass}>
            <div className="flex items-center justify-between">
              <h3 className="font-display text-base font-semibold text-stone-900 dark:text-stone-100">Credentials</h3>
              <button
                type="button"
                onClick={() => {
                  setCredentials((prev) => [...prev, { name: '', secretRef: '', env: '', mountPath: '' }]);
                  setIsDirty(true);
                }}
                className="text-xs font-medium text-primary-600 hover:underline"
              >
                + Add Credential
              </button>
            </div>
            {credentials.length === 0 ? (
              <p className="text-xs text-stone-400">No credentials configured.</p>
            ) : (
              <div className="space-y-3">
                {credentials.map((cred, idx) => (
                  <div key={idx} className="grid grid-cols-1 sm:grid-cols-4 gap-2 items-center p-3 rounded-lg bg-stone-50 dark:bg-stone-800/60 border border-stone-200 dark:border-stone-700">
                    <input
                      type="text"
                      placeholder="Name"
                      value={cred.name}
                      onChange={(e) => {
                        const next = [...credentials];
                        next[idx] = { ...next[idx], name: e.target.value };
                        setCredentials(next);
                        setIsDirty(true);
                      }}
                      className={monoInputClass}
                    />
                    <input
                      type="text"
                      placeholder="Secret Name"
                      value={cred.secretRef}
                      onChange={(e) => {
                        const next = [...credentials];
                        next[idx] = { ...next[idx], secretRef: e.target.value };
                        setCredentials(next);
                        setIsDirty(true);
                      }}
                      className={monoInputClass}
                    />
                    <input
                      type="text"
                      placeholder="Env Var (optional)"
                      value={cred.env || ''}
                      onChange={(e) => {
                        const next = [...credentials];
                        next[idx] = { ...next[idx], env: e.target.value };
                        setCredentials(next);
                        setIsDirty(true);
                      }}
                      className={monoInputClass}
                    />
                    <div className="flex items-center gap-2">
                      <input
                        type="text"
                        placeholder="Mount Path (optional)"
                        value={cred.mountPath || ''}
                        onChange={(e) => {
                          const next = [...credentials];
                          next[idx] = { ...next[idx], mountPath: e.target.value };
                          setCredentials(next);
                          setIsDirty(true);
                        }}
                        className={monoInputClass}
                      />
                      <button
                        type="button"
                        onClick={() => {
                          setCredentials((prev) => prev.filter((_, i) => i !== idx));
                          setIsDirty(true);
                        }}
                        className="px-2 py-1.5 text-xs text-red-600 hover:bg-red-50 rounded-lg shrink-0"
                      >
                        Remove
                      </button>
                    </div>
                  </div>
                ))}
              </div>
            )}
          </section>

          {/* 8. Contexts, Skills, and Plugins */}
          <section id="section-contexts-skills-plugins" className={sectionCardClass}>
            <h3 className="font-display text-base font-semibold text-stone-900 dark:text-stone-100">
              Contexts, Skills, and Plugins
            </h3>

            <div className="space-y-2">
              <div className="flex items-center justify-between">
                <span className={labelClass}>Skills</span>
                <button
                  type="button"
                  onClick={() => {
                    setSkills((prev) => [...prev, { name: '', repository: '', ref: '', path: '' }]);
                    setIsDirty(true);
                  }}
                  className="text-xs font-medium text-primary-600 hover:underline"
                >
                  + Add Skill
                </button>
              </div>
              {skills.map((s, idx) => (
                <div key={idx} className="grid grid-cols-1 sm:grid-cols-[1fr_1.5fr_100px_1fr_auto] gap-2 items-center">
                  <input
                    type="text"
                    placeholder="Skill Name"
                    value={s.name}
                    onChange={(e) => {
                      const next = [...skills];
                      next[idx] = { ...next[idx], name: e.target.value };
                      setSkills(next);
                      setIsDirty(true);
                    }}
                    className={monoInputClass}
                  />
                  <input
                    type="text"
                    placeholder="Git Repository URL"
                    value={s.repository}
                    onChange={(e) => {
                      const next = [...skills];
                      next[idx] = { ...next[idx], repository: e.target.value };
                      setSkills(next);
                      setIsDirty(true);
                    }}
                    className={monoInputClass}
                  />
                  <input
                    type="text"
                    placeholder="Ref"
                    value={s.ref}
                    onChange={(e) => {
                      const next = [...skills];
                      next[idx] = { ...next[idx], ref: e.target.value };
                      setSkills(next);
                      setIsDirty(true);
                    }}
                    className={monoInputClass}
                  />
                  <input
                    type="text"
                    placeholder="Path"
                    value={s.path}
                    onChange={(e) => {
                      const next = [...skills];
                      next[idx] = { ...next[idx], path: e.target.value };
                      setSkills(next);
                      setIsDirty(true);
                    }}
                    className={monoInputClass}
                  />
                  <button
                    type="button"
                    onClick={() => {
                      setSkills((prev) => prev.filter((_, i) => i !== idx));
                      setIsDirty(true);
                    }}
                    className="px-2 py-1.5 text-xs text-red-600 hover:bg-red-50 rounded-lg"
                  >
                    Remove
                  </button>
                </div>
              ))}
            </div>

            <div className="space-y-2 pt-3 border-t border-stone-100 dark:border-stone-800">
              <div className="flex items-center justify-between">
                <span className={labelClass}>Plugins</span>
                <button
                  type="button"
                  onClick={() => {
                    setPlugins((prev) => [...prev, { name: '', target: 'server' }]);
                    setIsDirty(true);
                  }}
                  className="text-xs font-medium text-primary-600 hover:underline"
                >
                  + Add Plugin
                </button>
              </div>
              {plugins.map((p, idx) => (
                <div key={idx} className="grid grid-cols-1 sm:grid-cols-[1fr_140px_auto] gap-2 items-center">
                  <input
                    type="text"
                    placeholder="npm package specifier"
                    value={p.name}
                    onChange={(e) => {
                      const next = [...plugins];
                      next[idx] = { ...next[idx], name: e.target.value };
                      setPlugins(next);
                      setIsDirty(true);
                    }}
                    className={monoInputClass}
                  />
                  <Select
                    value={p.target}
                    onChange={(v) => {
                      const next = [...plugins];
                      next[idx] = { ...next[idx], target: v as 'server' | 'tui' };
                      setPlugins(next);
                      setIsDirty(true);
                    }}
                    options={[
                      { value: 'server', label: 'Server' },
                      { value: 'tui', label: 'TUI' },
                    ]}
                  />
                  <button
                    type="button"
                    onClick={() => {
                      setPlugins((prev) => prev.filter((_, i) => i !== idx));
                      setIsDirty(true);
                    }}
                    className="px-2 py-1.5 text-xs text-red-600 hover:bg-red-50 rounded-lg"
                  >
                    Remove
                  </button>
                </div>
              ))}
            </div>
          </section>

          {/* 9. Quota */}
          <section id="section-quota" className={sectionCardClass}>
            <h3 className="font-display text-base font-semibold text-stone-900 dark:text-stone-100">Quota</h3>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <div>
                <label htmlFor="edit-maxJobStarts" className={labelClass}>Max Job Starts</label>
                <input
                  id="edit-maxJobStarts"
                  type="number"
                  min={1}
                  value={maxJobStarts}
                  onChange={(e) => {
                    setMaxJobStarts(e.target.value);
                    setIsDirty(true);
                  }}
                  placeholder="Unlimited"
                  className={monoInputClass}
                />
              </div>
              <div>
                <label htmlFor="edit-windowSeconds" className={labelClass}>Window Seconds</label>
                <input
                  id="edit-windowSeconds"
                  type="number"
                  min={60}
                  max={86400}
                  value={windowSeconds}
                  onChange={(e) => {
                    setWindowSeconds(e.target.value);
                    setIsDirty(true);
                  }}
                  placeholder="3600"
                  className={monoInputClass}
                />
              </div>
            </div>
            {quotaError && (
              <p className="text-xs text-red-600" role="alert">
                {quotaError}
              </p>
            )}
          </section>

          {/* 10. Standby and Lifecycle */}
          <section id="section-standby-lifecycle" className={sectionCardClass}>
            <h3 className="font-display text-base font-semibold text-stone-900 dark:text-stone-100">
              Standby and Lifecycle
            </h3>
            <Checkbox
              id="edit-suspend"
              checked={suspend}
              onChange={(checked) => {
                setSuspend(checked);
                setIsDirty(true);
              }}
              label="Suspend Agent"
              hint="Scale the agent deployment to 0 replicas while preserving configuration and storage."
            />
            <div className="max-w-xs">
              <label htmlFor="edit-idleTimeout" className={labelClass}>Standby Idle Timeout</label>
              <input
                id="edit-idleTimeout"
                type="text"
                value={idleTimeout}
                onChange={(e) => {
                  setIdleTimeout(e.target.value);
                  setIsDirty(true);
                }}
                placeholder="e.g. 30m, 1h"
                className={monoInputClass}
              />
            </div>
          </section>

          {/* 11. Advanced */}
          <section id="section-advanced" className={sectionCardClass}>
            <h3 className="font-display text-base font-semibold text-stone-900 dark:text-stone-100">Advanced</h3>
            <p className="text-xs text-stone-500">
              {agent.contextsCount} context(s) configured on this agent. Contexts and low-level Pod overrides are managed via Project settings or Kubernetes manifests.
            </p>
          </section>

          {updateMutation.isError && errMsg && (
            <div className="bg-red-50 border border-red-200 rounded-lg p-4">
              <p className="text-red-700 text-sm">{errMsg}</p>
            </div>
          )}

          {/* Changes Summary Panel */}
          {showChanges && (
            <div
              data-testid="agent-edit-changes-summary"
              className="bg-stone-50 dark:bg-stone-800/80 border border-stone-200 dark:border-stone-700 rounded-xl p-4 space-y-2"
            >
              <h4 className="text-xs font-display font-semibold text-stone-700 dark:text-stone-200 uppercase tracking-wider">
                Changes ({changes.length})
              </h4>
              {changes.length === 0 ? (
                <p className="text-xs text-stone-500">No changes made yet.</p>
              ) : (
                <ul className="space-y-1 text-xs font-mono">
                  {changes.map((c) => (
                    <li key={c.field} className="text-stone-700 dark:text-stone-200">
                      <span className="font-semibold">{c.field}:</span>{' '}
                      <span className="text-stone-400 line-through">{c.from}</span> →{' '}
                      <span className="text-primary-700 dark:text-primary-300">{c.to}</span>
                    </li>
                  ))}
                </ul>
              )}
            </div>
          )}

          {/* Sticky Action Bar */}
          <div className="sticky bottom-0 z-20 flex flex-wrap items-center justify-between gap-3 px-5 py-3.5 bg-white/95 dark:bg-stone-900/95 backdrop-blur border border-stone-200 dark:border-stone-800 rounded-xl shadow-card">
            <button
              type="button"
              onClick={() => setShowChanges((v) => !v)}
              className="text-xs font-medium text-stone-600 dark:text-stone-300 hover:text-stone-900 dark:hover:text-stone-100 underline"
            >
              {showChanges ? 'Hide Changes' : `Changes (${changes.length})`}
            </button>
            <div className="flex items-center space-x-3">
              <Link
                to={`/agents/${namespace}/${name}`}
                className="px-4 py-2 text-sm font-medium text-stone-600 dark:text-stone-300 bg-white dark:bg-stone-900 shadow-ring rounded-lg"
              >
                Cancel
              </Link>
              <button
                type="submit"
                disabled={updateMutation.isPending || Boolean(projectsError) || Boolean(quotaError)}
                className="px-5 py-2 text-sm font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-40"
              >
                {updateMutation.isPending ? 'Saving...' : 'Save Changes'}
              </button>
            </div>
          </div>
        </form>
      </div>
    </div>
  );
}
