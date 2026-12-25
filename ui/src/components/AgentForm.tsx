import React, { useEffect, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, {
  Agent,
  AgentRole,
  AgentSpecInput,
  AssemblyPluginInput,
  MCPServerInput,
  AssemblySkillInput,
  CredentialSpec,
  DeletionPolicy,
  engineDisplayName,
  type ContextItem,
} from '../api/client';
import { useToast } from '../contexts/ToastContext';
import { useNamespace } from '../contexts/NamespaceContext';
import FormShell, { FormSectionConfig } from './FormShell';
import Checkbox from './Checkbox';
import Select from './Select';
import { StorageSection } from './StorageSection';
import MultiSelect from './MultiSelect';
import ReferencePicker from './ReferencePicker';
import ListEditor from './ListEditor';
import ItemEditorTable, { ItemEditorColumn } from './ItemEditorTable';
import ContextsEditor, { cleanContextItem } from './ContextsEditor';
import EngineTermsFields, { engineHasTermsScreen } from './EngineTermsFields';
import {
  AdvancedOrchestratorFields,
  AdvancedOrchestratorValue,
  AdvancedWorkerFields,
  AdvancedWorkerValue,
  QuotaProviderEditor,
  QuotaProviderValue,
  advancedOrchestratorFromSpec,
  advancedOrchestratorToSpec,
  advancedWorkerFromSpec,
  advancedWorkerToSpec,
  configRefFromSpec,
  quotaProviderFromSpec,
  quotaProviderToSpec,
  shareFromSpec,
} from './AdvancedAgentConfig';
import { BreadcrumbItem } from './Breadcrumbs';
import { filled, list, number, specPatch, text } from '../forms/spec';
import { PodSpecEditor, clonePodSpec, diffPodSpec, invalidYamlError, type AgentPodSpec, type InvalidYaml } from './pod';
import { templateMismatch, templateScope } from '../utils/templates';

const labelClass =
  'block text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider mb-1.5';
const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 bg-white shadow-sm text-sm text-stone-700 focus:outline-none focus:ring-2 focus:ring-primary-500/30 focus:border-primary-500 disabled:bg-stone-50 disabled:text-stone-400';
const monoInputClass = `${inputClass} font-mono`;
const errorInputClass =
  'block w-full px-3 py-2 rounded-lg border border-red-500 bg-white shadow-sm text-sm text-stone-700 focus:outline-none focus:ring-2 focus:ring-red-500/30 focus:border-red-500';

interface ExtraPortRow {
  name: string;
  port: string;
  protocol: string;
}

interface SkillRow {
  source?: AssemblySkillInput;
  name: string;
  repository: string;
  ref: string;
  path: string;
  depth?: string;
  recurseSubmodules: boolean;
  secretRefName?: string;
}

interface PluginRow {
  source?: AssemblyPluginInput;
  name: string;
  target: 'server' | 'tui';
  options?: string;
}

interface MCPServerRow {
  source?: MCPServerInput;
  name: string;
  pkg: string;
  args: string;
  env: string;
}

interface CredentialRow {
  name: string;
  secretRef: { name: string; key?: string };
  mountPath?: string;
  env?: string;
  fileMode?: string;
}

export interface AgentFormProps {
  mode: 'create' | 'edit';
  initial?: Agent;
  initialNamespace?: string;
  initialTemplate?: string;
  breadcrumbs?: BreadcrumbItem[];
  onSuccess: (agent: Agent) => void;
  onCancel: () => void;
}

const DNS_NAME_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

export default function AgentForm({
  mode,
  initial,
  initialNamespace,
  initialTemplate = '',
  breadcrumbs,
  onSuccess,
  onCancel,
}: AgentFormProps) {
  const { addToast } = useToast();
  const queryClient = useQueryClient();
  const { namespace: globalNamespace, isAllNamespaces } = useNamespace();

  const isEdit = mode === 'edit';
  const stored: AgentSpecInput = initial?.spec ?? {};

  // Namespace & Identity
  const [selectedNamespace, setSelectedNamespace] = useState(
    initial?.namespace ?? initialNamespace ?? (isAllNamespaces ? 'default' : globalNamespace || 'default'),
  );
  const [name, setName] = useState(initial?.name ?? '');
  const [role, setRole] = useState<AgentRole>(stored.role ?? 'worker');
  const [templateName, setTemplateName] = useState(
    stored.templateRef?.name ?? (initialTemplate.includes('/') ? initialTemplate.split('/')[1] : initialTemplate),
  );
  const [omit, setOmit] = useState<string[]>(stored.templateRef?.omit ?? []);
  const [profile, setProfile] = useState(stored.profile ?? '');
  const [kubeadpImage, setKubeadpImage] = useState(stored.kubeadpImage ?? '');

  // Engine and Model
  const [engine, setEngine] = useState<'opencode' | 'antigravity' | 'claude-code' | ''>(
    stored.engine ?? '',
  );
  const [termsAccepted, setTermsAccepted] = useState(stored.engineTerms?.accepted ?? false);
  const [dataSharing, setDataSharing] = useState(stored.engineTerms?.dataSharing ?? false);
  const [workspaceDir, setWorkspaceDir] = useState(
    stored.workspaceDir ?? '',
  );
  const [maxConcurrentJobs, setMaxConcurrentJobs] = useState(
    stored.maxConcurrentJobs ? String(stored.maxConcurrentJobs) : '',
  );

  // Worker settings
  const [maxParallel, setMaxParallel] = useState(
    stored.worker?.maxParallel ? String(stored.worker.maxParallel) : '',
  );
  const [gcMaxAgeDays, setGcMaxAgeDays] = useState(
    stored.worker?.gcMaxAgeDays ? String(stored.worker.gcMaxAgeDays) : '',
  );
  const [stallMinutes, setStallMinutes] = useState(
    stored.worker?.stallMinutes ? String(stored.worker.stallMinutes) : '',
  );
  const [defaultModel, setDefaultModel] = useState(stored.worker?.defaultModel ?? '');
  const [defaultEffort, setDefaultEffort] = useState(stored.worker?.defaultEffort ?? '');
  const [defaultBaseBranch, setDefaultBaseBranch] = useState(
    stored.worker?.defaultBaseBranch ?? '',
  );
  const [maxRuntime, setMaxRuntime] = useState(stored.worker?.maxRuntime ?? '');
  const [sandboxROPaths, setSandboxROPaths] = useState<string[]>(
    stored.worker?.sandbox?.roPaths ?? [],
  );
  const [sandboxEnvAllow, setSandboxEnvAllow] = useState<string[]>(
    stored.worker?.sandbox?.envAllow ?? [],
  );

  // Orchestrator settings
  const [previewPortStart, setPreviewPortStart] = useState(
    stored.orchestrator?.preview?.portStart
      ? String(stored.orchestrator.preview.portStart)
      : '',
  );
  const [previewPortEnd, setPreviewPortEnd] = useState(
    stored.orchestrator?.preview?.portEnd ? String(stored.orchestrator.preview.portEnd) : '',
  );
  const [a2aLabels, setA2aLabels] = useState<string[]>(
    stored.orchestrator?.a2a?.labels
      ? Object.entries(stored.orchestrator.a2a.labels).map(([k, v]) => `${k}=${v}`)
      : [],
  );

  // Advanced worker configuration
  const [advWorker, setAdvWorker] = useState<AdvancedWorkerValue>(() =>
    advancedWorkerFromSpec(stored.worker),
  );

  // Advanced orchestrator configuration
  const [advOrchestrator, setAdvOrchestrator] = useState<AdvancedOrchestratorValue>(() =>
    advancedOrchestratorFromSpec(stored.orchestrator),
  );

  // Config reference
  const [configRefKind, setConfigRefKind] = useState<'configMapRef' | 'secretRef'>(
    stored.configRef?.secretRef?.name ? 'secretRef' : 'configMapRef',
  );
  const storedConfigRef = configRefFromSpec(stored.configRef);
  const [configRefName, setConfigRefName] = useState(storedConfigRef.name);
  const [configRefKey, setConfigRefKey] = useState(storedConfigRef.key);

  // Instructions
  const [instructionsGlobalName, setInstructionsGlobalName] = useState(
    stored.instructions?.global?.name ?? '',
  );
  const [instructionsGlobalKey, setInstructionsGlobalKey] = useState(
    stored.instructions?.global?.key ?? '',
  );
  const [instructionsGlobalOptional, setInstructionsGlobalOptional] = useState(
    Boolean(stored.instructions?.global?.optional),
  );
  const [instructionsSessionsFrom, setInstructionsSessionsFrom] = useState(
    stored.instructions?.sessionsFrom?.name ?? '',
  );

  // Share
  const shareInit = shareFromSpec(stored.share);
  const [shareEnabled, setShareEnabled] = useState(shareInit.enabled);
  const [shareExpiresAt, setShareExpiresAt] = useState(shareInit.expiresAt);
  const [shareAllowedIPs, setShareAllowedIPs] = useState<string[]>(shareInit.allowedIPs);

  // Quota provider
  const [quotaProvider, setQuotaProvider] = useState<QuotaProviderValue>(() =>
    quotaProviderFromSpec((stored.quota?.provider ?? undefined) as Record<string, unknown> | undefined),
  );

  // Projects and Team
  const [projects, setProjects] = useState<string[]>(() => {
    const incoming = initial?.projects ?? stored.projects;
    const init = incoming?.map((p) => p.name).filter(Boolean) ?? [];
    return init;
  });
  const [teamName, setTeamName] = useState(stored.teamRef?.name ?? '');

  // Storage: undefined means "not set by the agent / inherit from template".
  const [sessionsSize, setSessionsSize] = useState<string | undefined>(
    stored.persistence?.sessions?.size,
  );
  const [sessionsStorageClass, setSessionsStorageClass] = useState<string | undefined>(
    stored.persistence?.sessions?.storageClassName,
  );
  const [sessionsDeletionPolicy, setSessionsDeletionPolicy] = useState<DeletionPolicy | undefined>(
    stored.persistence?.sessions?.deletionPolicy,
  );
  const [workspaceSize, setWorkspaceSize] = useState<string | undefined>(
    stored.persistence?.workspace?.size,
  );
  const [workspaceStorageClass, setWorkspaceStorageClass] = useState<string | undefined>(
    stored.persistence?.workspace?.storageClassName,
  );
  const [workspaceDeletionPolicy, setWorkspaceDeletionPolicy] = useState<DeletionPolicy | undefined>(
    stored.persistence?.workspace?.deletionPolicy,
  );

  // Resources and Pod
  const [imagePullSecrets, setImagePullSecrets] = useState<string[]>(
    (stored.imagePullSecrets ?? []).map((s) => s.name),
  );
  const [podSpec, setPodSpec] = useState<AgentPodSpec | undefined>(() =>
    clonePodSpec(stored.podSpec),
  );

  const [invalidYaml, setInvalidYaml] = useState<InvalidYaml>({});

  // Network and Ports
  const [port, setPort] = useState(stored.port ? String(stored.port) : '');
  const [webTerminalEnabled, setWebTerminalEnabled] = useState(
    stored.webTerminal ? stored.webTerminal.enabled : true,
  );
  const [webTerminalPort, setWebTerminalPort] = useState(
    stored.webTerminal?.port ? String(stored.webTerminal.port) : '',
  );
  const [extraPorts, setExtraPorts] = useState<ExtraPortRow[]>(
    (stored.extraPorts ?? []).map((p) => ({
      name: p.name,
      port: String(p.port),
      protocol: p.protocol || 'TCP',
    })),
  );
  const [httpProxy, setHttpProxy] = useState(stored.proxy?.httpProxy ?? '');
  const [httpsProxy, setHttpsProxy] = useState(stored.proxy?.httpsProxy ?? '');
  const [noProxy, setNoProxy] = useState(stored.proxy?.noProxy ?? '');
  const [caBundleKind, setCaBundleKind] = useState<'configMapRef' | 'secretRef'>(
    stored.caBundle?.secretRef ? 'secretRef' : 'configMapRef',
  );
  const storedCaBundle = stored.caBundle?.configMapRef ?? stored.caBundle?.secretRef;
  const [caBundleName, setCaBundleName] = useState(storedCaBundle?.name ?? '');
  const [caBundleKey, setCaBundleKey] = useState(storedCaBundle?.key ?? '');

  // Credentials
  const [credentials, setCredentials] = useState<CredentialRow[]>(
    (stored.credentials ?? []).map((c) => ({
      ...c,
      fileMode: c.fileMode != null ? String(c.fileMode) : '',
    })),
  );

  // Contexts, Skills, and Plugins
  const [contexts, setContexts] = useState<ContextItem[]>(
    (stored.contexts ?? []).map((c) => ({ ...c })),
  );
  const [skills, setSkills] = useState<SkillRow[]>(
    (stored.skills ?? []).map((s) => ({
      source: s,
      name: s.name,
      repository: s.git?.repository ?? '',
      ref: s.git?.ref ?? '',
      path: s.git?.path ?? '',
      depth: s.git?.depth != null ? String(s.git.depth) : '',
      recurseSubmodules: s.git?.recurseSubmodules ?? false,
      secretRefName: s.git?.secretRef?.name ?? '',
    })),
  );
  const [plugins, setPlugins] = useState<PluginRow[]>(
    (stored.plugins ?? []).map((p) => ({
      source: p,
      name: p.name,
      target: p.target === 'tui' ? 'tui' : 'server',
      options: p.options ? JSON.stringify(p.options, null, 2) : '',
    })),
  );
  const [mcpServers, setMcpServers] = useState<MCPServerRow[]>(
    (stored.mcpServers ?? []).map((m) => ({
      source: m,
      name: m.name,
      pkg: m.package,
      args: (m.args ?? []).join(', '),
      env: m.env ? JSON.stringify(m.env, null, 2) : '',
    })),
  );

  // Quota
  const [maxJobStarts, setMaxJobStarts] = useState(
    stored.quota?.maxJobStarts ? String(stored.quota.maxJobStarts) : '',
  );
  const [windowSeconds, setWindowSeconds] = useState(
    stored.quota?.windowSeconds ? String(stored.quota.windowSeconds) : '',
  );

  // Standby and Lifecycle
  const [suspend, setSuspend] = useState(stored.suspend ?? false);
  const [idleTimeout, setIdleTimeout] = useState(stored.standby?.idleTimeout ?? '');
  const [maxWait, setMaxWait] = useState(stored.updatePolicy?.maxWait ?? '');

  // Advanced
  const [configJson, setConfigJson] = useState(
    stored.config ? JSON.stringify(stored.config, null, 2) : '',
  );

  // UI state
  const [showValidation, setShowValidation] = useState(false);
  const [isDirty, setIsDirty] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);

  const effectiveNamespace = selectedNamespace || 'default';

  const { data: namespacesData } = useQuery({
    queryKey: ['namespaces'],
    queryFn: () => api.getNamespaces(),
    enabled: !isEdit,
  });

  const namespaceOptions = useMemo(() => {
    const list = namespacesData?.namespaces || [];
    const set = new Set(list);
    if (effectiveNamespace) set.add(effectiveNamespace);
    return Array.from(set).map((ns) => ({ value: ns, label: ns }));
  }, [namespacesData, effectiveNamespace]);

  const { data: projectsData } = useQuery({
    queryKey: ['projects', effectiveNamespace],
    queryFn: () => api.listProjects(effectiveNamespace),
    enabled: !!effectiveNamespace,
  });

  const { data: teamsData, isLoading: teamsLoading } = useQuery({
    queryKey: ['teams', effectiveNamespace],
    queryFn: () => api.listTeams(effectiveNamespace),
    enabled: !!effectiveNamespace,
  });

  const existingTeamList = useMemo(
    () => (teamsData?.teams ?? []).map((t) => t.group),
    [teamsData],
  );
  const existingTeamNames = useMemo(
    () => new Set(existingTeamList),
    [existingTeamList],
  );
  const teamMissing = Boolean(teamsData && teamName.trim() && !existingTeamNames.has(teamName.trim()));
  const noTeamsInNamespace = Boolean(teamsData && existingTeamList.length === 0);
  const createTeamUrl = `/teams/create?namespace=${encodeURIComponent(effectiveNamespace)}`;

  useEffect(() => {
    if (isEdit || !teamsData) return;
    if (teamName.trim()) return;
    if (existingTeamList.length === 1) {
      setTeamName(existingTeamList[0]);
    } else if (existingTeamList.includes('default')) {
      setTeamName('default');
    }
  }, [isEdit, teamsData, existingTeamList, teamName]);

  const teamOptions = useMemo(() => {
    const opts = existingTeamList.map((t) => ({ value: t, label: t }));
    if (isEdit && teamName.trim() && !existingTeamNames.has(teamName.trim())) {
      opts.unshift({ value: teamName.trim(), label: teamName.trim() });
    }
    return opts;
  }, [existingTeamList, existingTeamNames, isEdit, teamName]);

  const projectOptions = useMemo(() => {
    const names = new Set<string>(projects);
    for (const p of projectsData?.projects ?? []) {
      names.add(p.name);
    }
    return Array.from(names)
      .sort()
      .map((n) => ({ value: n, label: n }));
  }, [projectsData, projects]);

  const markDirty = () => {
    if (!isDirty) setIsDirty(true);
  };

  // Validation
  const fieldErrors = useMemo(() => {
    const errs: Record<string, string> = {};
    if (!isEdit) {
      if (!name.trim()) {
        errs.name = 'Agent name is required.';
      } else if (!DNS_NAME_RE.test(name.trim())) {
        errs.name = 'Name must be lowercase alphanumeric and hyphens (DNS label).';
      }
    }
    if (workspaceDir.trim() && !workspaceDir.trim().startsWith('/')) {
      errs.workspaceDir = 'Workspace directory must be an absolute path starting with /.';
    }
    if (!isEdit) {
      if (!teamName.trim()) {
        errs.teamName = 'Team is required.';
      } else if (teamMissing) {
        errs.teamName = `Team "${teamName.trim()}" does not exist in namespace "${effectiveNamespace}". Create a Team first or pick an existing team.`;
      }
    }
    if (projects.length === 0) {
      errs.projects = 'At least one project is required.';
    }
    if ((maxJobStarts.trim() && !windowSeconds.trim()) || (!maxJobStarts.trim() && windowSeconds.trim())) {
      errs.quota = 'Max Job Starts and Window Seconds must be set together.';
    }
    if (configJson.trim()) {
      try {
        const parsed = JSON.parse(configJson);
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          errs.configJson = 'Inline config must be a JSON object.';
        }
      } catch {
        errs.configJson = 'Inline config must be valid JSON.';
      }
    }
    const podError = invalidYamlError(invalidYaml);
    if (podError) errs.podSpec = podError;
    return errs;
  }, [invalidYaml, isEdit, name, workspaceDir, templateName, teamName, teamMissing, effectiveNamespace, projects, maxJobStarts, windowSeconds, configJson]);

  const { data: templateList } = useQuery({
    queryKey: ['agent-templates', effectiveNamespace],
    queryFn: () => api.listAgentTemplates(effectiveNamespace),
    enabled: !!effectiveNamespace,
  });
  const templates = useMemo(() => templateList?.templates ?? [], [templateList]);
  const fit = { engine, role, team: teamName, projects };
  const selectedTemplate = templates.find((t) => t.name === templateName);
  const { data: selectedTemplateDetail } = useQuery({
    queryKey: ['agent-template', effectiveNamespace, templateName],
    queryFn: () => api.getAgentTemplate(effectiveNamespace, templateName),
    enabled: !!effectiveNamespace && !!templateName,
  });
  const templatePersistence =
    selectedTemplateDetail?.spec?.persistence ?? selectedTemplate?.spec?.persistence;

  // Effective storage values (agent volume -> agent old common -> template volume -> template old common -> default).
  const effectiveSessionsPolicy: DeletionPolicy =
    sessionsDeletionPolicy ??
    stored.persistence?.deletionPolicy ??
    templatePersistence?.sessions?.deletionPolicy ??
    templatePersistence?.deletionPolicy ??
    'Delete';
  const effectiveWorkspacePolicy: DeletionPolicy =
    workspaceDeletionPolicy ??
    stored.persistence?.deletionPolicy ??
    templatePersistence?.workspace?.deletionPolicy ??
    templatePersistence?.deletionPolicy ??
    'Delete';
  const effectiveSessionsSize = sessionsSize ?? templatePersistence?.sessions?.size ?? '';
  const effectiveWorkspaceSize = workspaceSize ?? templatePersistence?.workspace?.size ?? '';
  const effectiveSessionsStorageClass =
    sessionsStorageClass ?? templatePersistence?.sessions?.storageClassName ?? '';
  const effectiveWorkspaceStorageClass =
    workspaceStorageClass ?? templatePersistence?.workspace?.storageClassName ?? '';

  const sessionsDeletionPolicyInherited =
    !!templateName &&
    sessionsDeletionPolicy === undefined &&
    stored.persistence?.deletionPolicy === undefined &&
    !!(templatePersistence?.sessions?.deletionPolicy ?? templatePersistence?.deletionPolicy);
  const workspaceDeletionPolicyInherited =
    !!templateName &&
    workspaceDeletionPolicy === undefined &&
    stored.persistence?.deletionPolicy === undefined &&
    !!(templatePersistence?.workspace?.deletionPolicy ?? templatePersistence?.deletionPolicy);
  const sessionsSizeInherited =
    !!templateName && sessionsSize === undefined && !!templatePersistence?.sessions?.size;
  const workspaceSizeInherited =
    !!templateName && workspaceSize === undefined && !!templatePersistence?.workspace?.size;
  const sessionsStorageClassInherited =
    !!templateName &&
    sessionsStorageClass === undefined &&
    !!templatePersistence?.sessions?.storageClassName;
  const workspaceStorageClassInherited =
    !!templateName &&
    workspaceStorageClass === undefined &&
    !!templatePersistence?.workspace?.storageClassName;
  const templateProblem = selectedTemplate ? templateMismatch(selectedTemplate, fit) : null;
  const offered = templates.filter((t) => t.name === templateName || !templateMismatch(t, fit));
  const hiddenTemplates = templates.length - offered.length;
  const templateOptions = offered.map((t) => ({ value: t.name, label: `${t.name} (${templateScope(t)})` }));
  const omittable = [
    ...(selectedTemplate?.credentials ?? []),
    ...(selectedTemplate?.contexts ?? []),
    ...(selectedTemplate?.skills ?? []),
    ...(selectedTemplate?.plugins ?? []),
    ...(selectedTemplate?.mcpServers ?? []),
  ]
    .map((entry) => entry.name)
    .filter((entry): entry is string => !!entry);

  const validationSummary = useMemo(
    () => (showValidation ? Object.values(fieldErrors) : []),
    [showValidation, fieldErrors],
  );

  // Changes summary for Edit mode
  const changes = useMemo<string[]>(() => {
    if (!isEdit || !initial) return [];
    const list: string[] = [];
    if ((stored.profile ?? '') !== profile) list.push(`Profile: "${stored.profile ?? ''}" → "${profile}"`);
    if ((stored.templateRef?.name ?? '') !== templateName)
      list.push(`Template: "${stored.templateRef?.name ?? ''}" → "${templateName}"`);
    if ((stored.templateRef?.omit ?? []).join() !== omit.join())
      list.push(`Left out from the template: ${omit.join(', ') || 'nothing'}`);
    if ((stored.engine ?? '') !== engine)
      list.push(`Engine: "${stored.engine ?? 'default'}" → "${engine || 'default'}"`);
    if ((stored.engineTerms?.accepted ?? false) !== termsAccepted)
      list.push(`Terms Accepted: ${stored.engineTerms?.accepted ? 'Yes' : 'No'} → ${termsAccepted ? 'Yes' : 'No'}`);
    if ((stored.engineTerms?.dataSharing ?? false) !== dataSharing)
      list.push(`Data Sharing: ${stored.engineTerms?.dataSharing ? 'Yes' : 'No'} → ${dataSharing ? 'Yes' : 'No'}`);
    if ((stored.workspaceDir ?? '') !== workspaceDir)
      list.push(`Workspace Directory: "${stored.workspaceDir ?? ''}" → "${workspaceDir}"`);
    if (String(stored.maxConcurrentJobs ?? '') !== maxConcurrentJobs)
      list.push(`Max Concurrent Jobs: "${stored.maxConcurrentJobs ?? ''}" → "${maxConcurrentJobs}"`);
    if ((stored.teamRef?.name ?? '') !== teamName)
      list.push(`Team: "${stored.teamRef?.name ?? ''}" → "${teamName}"`);
    const initProjects = (
      (initial?.projects ?? stored.projects) && (initial?.projects ?? stored.projects)!.length > 0
        ? (initial?.projects ?? stored.projects)!.map((p) => p.name)
        : []
    ).join(',');
    if (initProjects !== projects.join(','))
      list.push(`Projects: [${initProjects}] → [${projects.join(',')}]`);
    if (sessionsDeletionPolicy !== stored.persistence?.sessions?.deletionPolicy) {
      const from = stored.persistence?.sessions?.deletionPolicy ?? stored.persistence?.deletionPolicy ?? '';
      list.push(`Sessions Deletion Policy: "${from}" → "${sessionsDeletionPolicy ?? ''}"`);
    }
    if (workspaceDeletionPolicy !== stored.persistence?.workspace?.deletionPolicy) {
      const from = stored.persistence?.workspace?.deletionPolicy ?? stored.persistence?.deletionPolicy ?? '';
      list.push(`Workspace Deletion Policy: "${from}" → "${workspaceDeletionPolicy ?? ''}"`);
    }
    if ((stored.persistence?.sessions?.size ?? '') !== (sessionsSize ?? ''))
      list.push(`Sessions Storage Size: "${stored.persistence?.sessions?.size ?? ''}" → "${sessionsSize ?? ''}"`);
    if ((stored.persistence?.workspace?.size ?? '') !== (workspaceSize ?? ''))
      list.push(`Workspace Storage Size: "${stored.persistence?.workspace?.size ?? ''}" → "${workspaceSize ?? ''}"`);
    if (String(stored.port ?? '') !== port)
      list.push(`Port: "${stored.port ?? ''}" → "${port}"`);
    if ((stored.suspend ?? false) !== suspend)
      list.push(`Suspend: ${stored.suspend ? 'true' : 'false'} → ${suspend ? 'true' : 'false'}`);
    if ((stored.standby?.idleTimeout ?? '') !== idleTimeout)
      list.push(`Standby Idle Timeout: "${stored.standby?.idleTimeout ?? ''}" → "${idleTimeout}"`);
    if ((stored.updatePolicy?.maxWait ?? '') !== maxWait)
      list.push(`Maximum Update Delay: "${stored.updatePolicy?.maxWait ?? ''}" → "${maxWait}"`);
    if (JSON.stringify(stored.credentials ?? []) !== JSON.stringify(credentials))
      list.push(`Credentials updated (${credentials.length} items)`);
    list.push(...diffPodSpec(stored.podSpec, podSpec));
    return list;
  }, [
    isEdit,
    initial,
    profile,
    templateName,
    omit,
    engine,
    termsAccepted,
    dataSharing,
    workspaceDir,
    maxConcurrentJobs,
    teamName,
    projects,
    sessionsDeletionPolicy,
    workspaceDeletionPolicy,
    sessionsSize,
    workspaceSize,
    port,
    suspend,
    idleTimeout,
    maxWait,
    credentials,
    podSpec,
  ]);

  // Fields of the stored spec that this form does not show are carried along in
  // every object and list entry, so that editing a neighbour never drops them.
  const buildSpec = (): AgentSpecInput => {
    const isWorker = role === 'worker';
    const labels = Object.fromEntries(
      a2aLabels
        .filter((entry) => entry.indexOf('=') > 0)
        .map((entry) => {
          const idx = entry.indexOf('=');
          return [entry.slice(0, idx).trim(), entry.slice(idx + 1).trim()];
        }),
    );
    const hasPreview = !!previewPortStart.trim() && !!previewPortEnd.trim();
    const effectiveEngine = engine || selectedTemplate?.engine || undefined;
    const includeEngineTerms =
      engineHasTermsScreen(effectiveEngine) &&
      (Boolean(stored.engineTerms) || termsAccepted || dataSharing);

    return {
      role,
      teamRef: text(teamName) ? { name: teamName.trim() } : undefined,
      projects: projects.map((p) => ({ name: p })),
      templateRef: text(templateName)
        ? { name: templateName.trim(), omit: omit.length > 0 ? omit : undefined }
        : undefined,
      profile: text(profile),
      engine: engine || undefined,
      engineTerms: includeEngineTerms
        ? { accepted: termsAccepted, dataSharing }
        : stored.engineTerms && !engineHasTermsScreen(effectiveEngine)
          ? undefined
          : stored.engineTerms,
      kubeadpImage: text(kubeadpImage),
      command: stored.command,
      workspaceDir: text(workspaceDir),
      maxConcurrentJobs: number(maxConcurrentJobs),
      suspend: suspend || undefined,
      updatePolicy: text(maxWait) ? { maxWait: maxWait.trim() } : undefined,
      standby: text(idleTimeout) ? { idleTimeout: idleTimeout.trim() } : undefined,
      persistence: (() => {
        const writeSessionsPolicy =
          sessionsDeletionPolicy !== undefined ||
          stored.persistence?.deletionPolicy !== undefined ||
          (!templateName && !isEdit);
        const writeWorkspacePolicy =
          workspaceDeletionPolicy !== undefined ||
          stored.persistence?.deletionPolicy !== undefined ||
          (!templateName && !isEdit);
        return filled({
          ...stored.persistence,
          deletionPolicy: undefined,
          sessions: filled({
            ...stored.persistence?.sessions,
            deletionPolicy: writeSessionsPolicy
              ? (sessionsDeletionPolicy ?? stored.persistence?.deletionPolicy ?? 'Delete')
              : undefined,
            size: sessionsSize !== undefined ? text(sessionsSize) : undefined,
            storageClassName:
              sessionsStorageClass !== undefined ? text(sessionsStorageClass) : undefined,
          }),
          workspace: filled({
            ...stored.persistence?.workspace,
            deletionPolicy: writeWorkspacePolicy
              ? (workspaceDeletionPolicy ?? stored.persistence?.deletionPolicy ?? 'Delete')
              : undefined,
            size: workspaceSize !== undefined ? text(workspaceSize) : undefined,
            storageClassName:
              workspaceStorageClass !== undefined ? text(workspaceStorageClass) : undefined,
          }),
        });
      })(),
      quota: filled({
        ...stored.quota,
        maxJobStarts: number(maxJobStarts),
        windowSeconds: number(windowSeconds),
        provider: quotaProviderToSpec(quotaProvider),
      }),
      port: number(port),
      extraPorts: list(
        extraPorts
          .filter((p) => p.name.trim() && p.port.trim())
          .map((p) => ({
            name: p.name.trim(),
            port: Number(p.port),
            ...(p.protocol ? { protocol: p.protocol } : {}),
          })),
      ),
      webTerminal: { enabled: webTerminalEnabled, port: number(webTerminalPort) },
      proxy: filled({
        httpProxy: text(httpProxy),
        httpsProxy: text(httpsProxy),
        noProxy: text(noProxy),
      }),
      caBundle: text(caBundleName)
        ? { [caBundleKind]: { name: caBundleName.trim(), key: text(caBundleKey) } }
        : undefined,
      imagePullSecrets: list(imagePullSecrets.map((secret) => ({ name: secret }))),
      credentials: list(
        credentials.map((c) => ({
          name: c.name,
          secretRef: { name: c.secretRef.name.trim(), key: text(c.secretRef.key ?? '') },
          env: text(c.env ?? ''),
          mountPath: text(c.mountPath ?? ''),
          fileMode: (c.fileMode ?? '') !== '' ? Number((c.fileMode as string | undefined) ?? '') : undefined,
        })),
      ),
      contexts: list(contexts.map((c) => cleanContextItem(c))),
      skills: list(
        skills
          .filter((s) => s.name.trim() && s.repository.trim())
          .map((s) => {
            const sdepth = s.depth ?? '';
            return {
              ...s.source,
              name: s.name.trim(),
              git: {
                ...s.source?.git,
                repository: s.repository.trim(),
                ref: text(s.ref),
                path: text(s.path),
                depth: sdepth !== '' ? number(sdepth) : undefined,
                recurseSubmodules: s.recurseSubmodules || undefined,
                secretRef: text(s.secretRefName ?? '')
                  ? { name: (s.secretRefName ?? '').trim() }
                  : undefined,
              },
            };
          }),
      ),
      plugins: list(
        plugins
          .filter((p) => p.name.trim())
          .map((p) => ({
            ...p.source,
            name: p.name.trim(),
            target: p.target,
            options: (p.options ?? '').trim() ? JSON.parse(p.options!) : undefined,
          })),
      ),
      mcpServers: list(
        mcpServers
          .filter((m) => m.name.trim() && m.pkg.trim())
          .map((m) => ({
            ...m.source,
            name: m.name.trim(),
            package: m.pkg.trim(),
            args: m.args
              ? m.args
                  .split(',')
                  .map((a) => a.trim())
                  .filter(Boolean)
              : undefined,
            env: (m.env ?? '').trim() ? JSON.parse(m.env!) : undefined,
          })),
      ),
      worker: isWorker
        ? filled({
            ...advancedWorkerToSpec(stored.worker, advWorker),
            maxParallel: number(maxParallel),
            gcMaxAgeDays: number(gcMaxAgeDays),
            stallMinutes: number(stallMinutes),
            defaultModel: text(defaultModel),
            defaultEffort: text(defaultEffort),
            defaultBaseBranch: text(defaultBaseBranch),
            maxRuntime: text(maxRuntime),
            sandbox: filled({
              ...stored.worker?.sandbox,
              roPaths: list(sandboxROPaths),
              envAllow: list(sandboxEnvAllow),
            }),
          })
        : undefined,
      orchestrator: isWorker
        ? undefined
        : filled({
            ...advancedOrchestratorToSpec(stored.orchestrator, advOrchestrator),
            preview: hasPreview
              ? { portStart: Number(previewPortStart), portEnd: Number(previewPortEnd) }
              : undefined,
            a2a: filled({
              ...stored.orchestrator?.a2a,
              labels: Object.keys(labels).length > 0 ? labels : undefined,
            }),
          }),
      configRef: text(configRefName)
        ? { [configRefKind]: { name: configRefName.trim(), key: text(configRefKey) } }
        : undefined,
      instructions:
        text(instructionsGlobalName) || text(instructionsSessionsFrom)
          ? {
              global: text(instructionsGlobalName)
                ? {
                    name: instructionsGlobalName.trim(),
                    key: text(instructionsGlobalKey),
                    optional: instructionsGlobalOptional || undefined,
                  }
                : undefined,
              sessionsFrom: text(instructionsSessionsFrom)
                ? { name: instructionsSessionsFrom.trim() }
                : undefined,
            }
          : undefined,
      share:
        shareEnabled || text(shareExpiresAt) || shareAllowedIPs.length > 0
          ? {
              enabled: shareEnabled,
              expiresAt: text(shareExpiresAt),
              allowedIPs: list(shareAllowedIPs),
            }
          : undefined,
      config: configJson.trim() ? JSON.parse(configJson) : undefined,
      podSpec,
    };
  };
  const [original] = useState(buildSpec);

  const mutation = useMutation({
    mutationFn: (spec: AgentSpecInput) =>
      isEdit
        ? api.patchAgent(effectiveNamespace, initial!.name, {
            generation: initial!.generation,
            spec: specPatch(original, spec),
          })
        : api.createAgent(effectiveNamespace, name.trim(), spec),
    onSuccess: (saved) => {
      queryClient.invalidateQueries({ queryKey: ['agents'] });
      queryClient.invalidateQueries({ queryKey: ['all-agents'] });
      queryClient.invalidateQueries({ queryKey: ['agent', effectiveNamespace, saved.name] });
      queryClient.invalidateQueries({ queryKey: ['agents-for-session-create'] });
      setIsDirty(false);
      addToast(
        isEdit ? `Agent "${saved.name}" updated` : `Agent "${saved.name}" created`,
        'success',
      );
      onSuccess(saved);
    },
    onError: (err: Error & { status?: number }) => {
      const msg =
        err.status === 409
          ? 'The agent changed, reload'
          : err.message || 'Failed to save agent.';
      setFormError(msg);
      addToast(msg, 'error');
    },
  });

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    setFormError(null);
    if (Object.keys(fieldErrors).length > 0) {
      return;
    }
    mutation.mutate(buildSpec());
  };

  const credentialColumns: ItemEditorColumn<CredentialRow>[] = [
    { key: 'name', header: 'Name', render: (c) => <span className="font-mono">{c.name}</span> },
    { key: 'secretRef', header: 'Secret', render: (c) => <span className="font-mono">{c.secretRef.key ? `${c.secretRef.name}/${c.secretRef.key}` : c.secretRef.name}</span> },
    {
      key: 'target',
      header: 'Target',
      render: (c) => <span className="font-mono">{c.env ? `env:${c.env}` : c.mountPath || '-'}</span>,
    },
  ];

  const sections: FormSectionConfig[] = [
    {
      id: 'section-identity',
      title: 'Identity',
      description: 'Name, namespace, role, template, and human-readable profile.',
      hasError: showValidation && !!fieldErrors.name,
      render: () => (
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          <div>
            <label htmlFor="agent-name" className={labelClass}>
              Name {!isEdit && <span className="text-red-500">*</span>}
            </label>
            <input
              id="agent-name"
              type="text"
              value={name}
              disabled={isEdit}
              onChange={(e) => {
                setName(e.target.value);
                markDirty();
              }}
              placeholder="e.g. code-worker"
              className={showValidation && fieldErrors.name ? errorInputClass : monoInputClass}
            />
            {isEdit && (
              <p className="mt-1 text-xs text-stone-400">
                Agent name is immutable after creation.
              </p>
            )}
            {showValidation && fieldErrors.name && (
              <p className="mt-1 text-xs text-red-600 dark:text-red-400">{fieldErrors.name}</p>
            )}
          </div>

          <div>
            <label htmlFor="agent-namespace" className={labelClass}>
              Namespace
            </label>
            {isEdit ? (
              <>
                <input
                  id="agent-namespace"
                  type="text"
                  value={effectiveNamespace}
                  disabled
                  readOnly
                  className={monoInputClass}
                />
                <p className="mt-1 text-xs text-stone-400">
                  Namespace is immutable after creation.
                </p>
              </>
            ) : (
              <Select
                id="agent-namespace"
                value={effectiveNamespace}
                onChange={(v) => {
                  setSelectedNamespace(v);
                  setTeamName('');
                  markDirty();
                }}
                options={namespaceOptions}
                placeholder="Select namespace..."
                required
              />
            )}
          </div>

          <div>
            <label htmlFor="agent-role" className={labelClass}>
              Role
            </label>
            {isEdit ? (
              <div>
                <input
                  id="agent-role"
                  type="text"
                  value={role === 'orchestrator' ? 'Orchestrator' : 'Worker'}
                  disabled
                  readOnly
                  className={inputClass}
                />
                <p className="mt-1 text-xs text-stone-400">
                  Role is immutable after creation.
                </p>
              </div>
            ) : (
              <Select
                id="agent-role"
                value={role}
                onChange={(v) => {
                  setRole(v as AgentRole);
                  markDirty();
                }}
                options={[
                  { value: 'worker', label: 'Worker' },
                  { value: 'orchestrator', label: 'Orchestrator' },
                ]}
              />
            )}
          </div>

          <div>
            <label htmlFor="agent-template" className={labelClass}>
              Agent Template
            </label>
            <ReferencePicker
              id="agent-template"
              kind="template"
              namespace={effectiveNamespace}
              value={templateName}
              options={templateOptions}
              onChange={(v) => {
                setTemplateName(v);
                setOmit([]);
                markDirty();
              }}
              includeEmpty
              emptyOptionLabel="None"
              emptyHint="No template fits this agent."
            />
            {templateProblem ? (
              <p role="alert" className="mt-1 text-xs text-red-600">
                This template {templateProblem}.
              </p>
            ) : (
              hiddenTemplates > 0 && (
                <p className="mt-1 text-xs text-stone-400">
                  {hiddenTemplates} more for another engine, role, team or project.
                </p>
              )
            )}
          </div>

          {(omittable.length > 0 || omit.length > 0) && (
            <fieldset className="sm:col-span-2">
              <legend className={labelClass}>Taken From the Template</legend>
              <p className="mb-2 text-xs text-stone-400">
                Clear an entry this agent does not need. An entry with the same name in this agent replaces it.
              </p>
              <div className="flex flex-wrap gap-x-5 gap-y-2">
                {[...new Set([...omittable, ...omit])].map((entry) => (
                  <label key={entry} className="inline-flex items-center gap-2 text-sm text-stone-700 break-all">
                    <input
                      type="checkbox"
                      checked={!omit.includes(entry)}
                      onChange={(e) => {
                        setOmit(e.target.checked ? omit.filter((o) => o !== entry) : [...omit, entry]);
                        markDirty();
                      }}
                    />
                    {entry}
                  </label>
                ))}
              </div>
            </fieldset>
          )}

          <div className="sm:col-span-2">
            <label htmlFor="agent-profile" className={labelClass}>
              Profile
            </label>
            <input
              id="agent-profile"
              type="text"
              value={profile}
              onChange={(e) => {
                setProfile(e.target.value);
                markDirty();
              }}
              placeholder="Brief summary of this agent's purpose"
              className={inputClass}
            />
          </div>
        </div>
      ),
    },
    {
      id: 'section-engine',
      title: 'Engine and Model',
      description: 'Execution engine, workspace directory, and role-specific runtime settings.',
      hasError: showValidation && !!fieldErrors.workspaceDir,
      render: () => (
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
            <div>
              <label htmlFor="agent-engine" className={labelClass}>
                Engine
              </label>
              <Select
                id="agent-engine"
                value={engine}
                onChange={(v) => {
                  setEngine(v as 'opencode' | 'antigravity' | 'claude-code' | '');
                  markDirty();
                }}
                options={[
                  {
                    value: '',
                    label: selectedTemplate
                      ? `From the Template (${engineDisplayName(selectedTemplate.engine ?? 'opencode')})`
                      : 'Default',
                  },
                  { value: 'opencode', label: engineDisplayName('opencode') },
                  { value: 'claude-code', label: engineDisplayName('claude-code') },
                  { value: 'antigravity', label: engineDisplayName('antigravity') },
                ]}
              />
            </div>

            <div>
              <label htmlFor="agent-workspace-dir" className={labelClass}>
                Workspace Directory
              </label>
              <input
                id="agent-workspace-dir"
                type="text"
                value={workspaceDir}
                onChange={(e) => {
                  setWorkspaceDir(e.target.value);
                  markDirty();
                }}
                placeholder="/workspace"
                className={
                  showValidation && fieldErrors.workspaceDir ? errorInputClass : monoInputClass
                }
              />
              {showValidation && fieldErrors.workspaceDir && (
                <p className="mt-1 text-xs text-red-600 dark:text-red-400">
                  {fieldErrors.workspaceDir}
                </p>
              )}
            </div>

            <div>
              <label htmlFor="agent-max-concurrent-jobs" className={labelClass}>
                Max Concurrent Jobs
              </label>
              <input
                id="agent-max-concurrent-jobs"
                type="number"
                min={0}
                value={maxConcurrentJobs}
                onChange={(e) => {
                  setMaxConcurrentJobs(e.target.value);
                  markDirty();
                }}
                placeholder="Unlimited"
                className={inputClass}
              />
            </div>

            <div>
              <label htmlFor="agent-image" className={labelClass}>
                Agent Image
              </label>
              <input
                id="agent-image"
                type="text"
                value={kubeadpImage}
                onChange={(e) => {
                  setKubeadpImage(e.target.value);
                  markDirty();
                }}
                placeholder="Defaults to the operator release image"
                className={monoInputClass}
              />
              <p className="mt-1 text-xs text-stone-400">
                The kubeadp-agent image that runs the worker or orchestrator.
              </p>
            </div>
          </div>

          <EngineTermsFields
            engine={engine || selectedTemplate?.engine || undefined}
            value={{ accepted: termsAccepted, dataSharing }}
            onChange={(next) => {
              setTermsAccepted(next.accepted);
              setDataSharing(next.dataSharing);
              markDirty();
            }}
            idPrefix="agent-engine-terms"
          />

          {role === 'worker' && (
            <div className="pt-3 border-t border-stone-100 space-y-4">
              <p className="text-xs font-display font-semibold text-stone-600">
                Worker Settings
              </p>
              <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
                <div>
                  <label htmlFor="worker-default-model" className={labelClass}>
                    Default Model
                  </label>
                  <input
                    id="worker-default-model"
                    type="text"
                    value={defaultModel}
                    onChange={(e) => {
                      setDefaultModel(e.target.value);
                      markDirty();
                    }}
                    placeholder="e.g. gpt-5"
                    className={monoInputClass}
                  />
                </div>
                <div>
                  <label htmlFor="worker-default-effort" className={labelClass}>
                    Default Effort
                  </label>
                  <input
                    id="worker-default-effort"
                    type="text"
                    value={defaultEffort}
                    onChange={(e) => {
                      setDefaultEffort(e.target.value);
                      markDirty();
                    }}
                    placeholder="e.g. medium"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label htmlFor="worker-default-branch" className={labelClass}>
                    Default Base Branch
                  </label>
                  <input
                    id="worker-default-branch"
                    type="text"
                    value={defaultBaseBranch}
                    onChange={(e) => {
                      setDefaultBaseBranch(e.target.value);
                      markDirty();
                    }}
                    placeholder="main"
                    className={monoInputClass}
                  />
                </div>
                <div>
                  <label htmlFor="worker-max-parallel" className={labelClass}>
                    Max Parallel Runs
                  </label>
                  <input
                    id="worker-max-parallel"
                    type="number"
                    min={1}
                    value={maxParallel}
                    onChange={(e) => {
                      setMaxParallel(e.target.value);
                      markDirty();
                    }}
                    className={inputClass}
                  />
                </div>
                <div>
                  <label htmlFor="worker-max-runtime" className={labelClass}>
                    Max Runtime
                  </label>
                  <input
                    id="worker-max-runtime"
                    type="text"
                    value={maxRuntime}
                    onChange={(e) => {
                      setMaxRuntime(e.target.value);
                      markDirty();
                    }}
                    placeholder="e.g. 2h"
                    className={monoInputClass}
                  />
                </div>
                <div>
                  <label htmlFor="worker-stall-minutes" className={labelClass}>
                    Stall Threshold (min)
                  </label>
                  <input
                    id="worker-stall-minutes"
                    type="number"
                    min={1}
                    value={stallMinutes}
                    onChange={(e) => {
                      setStallMinutes(e.target.value);
                      markDirty();
                    }}
                    className={inputClass}
                  />
                </div>
                <div>
                  <label htmlFor="worker-gc-age" className={labelClass}>
                    GC Max Age (days)
                  </label>
                  <input
                    id="worker-gc-age"
                    type="number"
                    min={1}
                    value={gcMaxAgeDays}
                    onChange={(e) => {
                      setGcMaxAgeDays(e.target.value);
                      markDirty();
                    }}
                    className={inputClass}
                  />
                </div>
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                <div>
                  <label className={labelClass}>Sandbox Read-Only Paths</label>
                  <ListEditor
                    values={sandboxROPaths}
                    onChange={(items) => {
                      setSandboxROPaths(items);
                      markDirty();
                    }}
                    placeholder="/opt/tools"
                    addLabel="Add Path"
                    mono
                  />
                </div>
                <div>
                  <label className={labelClass}>Sandbox Allowed Environment</label>
                  <ListEditor
                    values={sandboxEnvAllow}
                    onChange={(items) => {
                      setSandboxEnvAllow(items);
                      markDirty();
                    }}
                    placeholder="MY_VAR"
                    addLabel="Add Variable"
                    mono
                  />
                </div>
              </div>
            </div>
          )}

          {role === 'orchestrator' && (
            <div className="pt-3 border-t border-stone-100 space-y-4">
              <p className="text-xs font-display font-semibold text-stone-600">
                Orchestrator Settings
              </p>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                <div>
                  <label htmlFor="orch-preview-start" className={labelClass}>
                    Preview Port Start
                  </label>
                  <input
                    id="orch-preview-start"
                    type="number"
                    min={1024}
                    max={65535}
                    value={previewPortStart}
                    onChange={(e) => {
                      setPreviewPortStart(e.target.value);
                      markDirty();
                    }}
                    placeholder="18060"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label htmlFor="orch-preview-end" className={labelClass}>
                    Preview Port End
                  </label>
                  <input
                    id="orch-preview-end"
                    type="number"
                    min={1024}
                    max={65535}
                    value={previewPortEnd}
                    onChange={(e) => {
                      setPreviewPortEnd(e.target.value);
                      markDirty();
                    }}
                    placeholder="18079"
                    className={inputClass}
                  />
                </div>
              </div>
              <div>
                <label className={labelClass}>A2A Labels (key=value)</label>
                <ListEditor
                  values={a2aLabels}
                  onChange={(items) => {
                    setA2aLabels(items);
                    markDirty();
                  }}
                  placeholder="tier=primary"
                  addLabel="Add Label"
                  mono
                />
              </div>
            </div>
          )}
        </div>
      ),
    },
    {
      id: 'section-projects-team',
      title: 'Projects and Team',
      description: 'Projects attached to this agent and the team it belongs to.',
      hasError: showValidation && (!!fieldErrors.teamName || !!fieldErrors.projects),
      render: () => (
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          <div>
            <label htmlFor="agent-projects" className={labelClass}>
              Projects <span className="text-red-500">*</span>
            </label>
            <MultiSelect
              id="agent-projects"
              variant="field"
              options={projectOptions}
              selected={projects}
              onChange={(next) => {
                setProjects(next);
                markDirty();
              }}
              label="Projects"
              allLabel="Select project..."
            />
            {showValidation && fieldErrors.projects && (
              <p className="mt-1 text-xs text-red-600 dark:text-red-400">{fieldErrors.projects}</p>
            )}
          </div>

          <div>
            <label htmlFor="agent-team" className={labelClass}>
              Team <span className="text-red-500">*</span>
            </label>
            <Select
              id="agent-team"
              value={teamName}
              onChange={(v) => {
                setTeamName(v);
                markDirty();
              }}
              options={teamOptions}
              placeholder={teamsLoading ? 'Loading teams...' : 'Select team...'}
              required={!isEdit}
              aria-label="Select team"
            />
            {noTeamsInNamespace && (
              <p data-testid="agent-team-empty" className="mt-1.5 text-xs text-stone-500">
                No teams in {effectiveNamespace} yet.{' '}
                <Link to={createTeamUrl} className="underline font-medium text-primary-600 dark:text-primary-400">
                  Create Team
                </Link>
              </p>
            )}
            {showValidation && fieldErrors.teamName && (
              <p data-testid="agent-team-error" className="mt-1 text-xs text-red-600 dark:text-red-400">
                {fieldErrors.teamName}{' '}
                {!isEdit && (
                  <Link to={createTeamUrl} className="underline font-medium">
                    Create Team
                  </Link>
                )}
              </p>
            )}
            {isEdit && teamMissing && (
              <p data-testid="agent-team-missing-warning" className="mt-1 text-xs text-amber-700 dark:text-amber-300">
                Team &ldquo;{teamName.trim()}&rdquo; does not exist in namespace &ldquo;{effectiveNamespace}&rdquo;.{' '}
                <Link to={createTeamUrl} className="underline font-medium">
                  Create Team
                </Link>{' '}
                first or pick an existing team.
              </p>
            )}
          </div>
        </div>
      ),
    },
    {
      id: 'section-storage',
      title: 'Storage',
      description: 'Persistent volume sizes and storage classes for sessions and workspace.',
      render: () => (
        <StorageSection
          namespace={selectedNamespace}
          sessionsSize={effectiveSessionsSize}
          sessionsSizeInherited={sessionsSizeInherited}
          onSessionsSizeChange={(v) => {
            setSessionsSize(v);
            markDirty();
          }}
          sessionsDeletionPolicy={effectiveSessionsPolicy}
          sessionsDeletionPolicyInherited={sessionsDeletionPolicyInherited}
          onSessionsDeletionPolicyChange={(v) => {
            setSessionsDeletionPolicy(v);
            markDirty();
          }}
          sessionsStorageClass={effectiveSessionsStorageClass}
          sessionsStorageClassInherited={sessionsStorageClassInherited}
          onSessionsStorageClassChange={(v) => {
            setSessionsStorageClass(v);
            markDirty();
          }}
          workspaceSize={effectiveWorkspaceSize}
          workspaceSizeInherited={workspaceSizeInherited}
          onWorkspaceSizeChange={(v) => {
            setWorkspaceSize(v);
            markDirty();
          }}
          workspaceDeletionPolicy={effectiveWorkspacePolicy}
          workspaceDeletionPolicyInherited={workspaceDeletionPolicyInherited}
          onWorkspaceDeletionPolicyChange={(v) => {
            setWorkspaceDeletionPolicy(v);
            markDirty();
          }}
          workspaceStorageClass={effectiveWorkspaceStorageClass}
          workspaceStorageClassInherited={workspaceStorageClassInherited}
          onWorkspaceStorageClassChange={(v) => {
            setWorkspaceStorageClass(v);
            markDirty();
          }}
          volumesExist={isEdit}
        />
      ),
    },
    {
      id: 'section-resources-pod',
      title: 'Resources and Pod',
      hasError: showValidation && !!fieldErrors.podSpec,
      description: 'Image pull secrets, compute resources, environment variables, volumes, scheduling, and advanced pod overrides.',
      render: () => (
        <div className="space-y-5">
          <div>
            <label className={labelClass}>Image Pull Secrets</label>
            <ListEditor
              values={imagePullSecrets}
              onChange={(items) => {
                setImagePullSecrets(items);
                markDirty();
              }}
              placeholder="registry-secret"
              addLabel="Add Secret"
              mono
            />
          </div>
          <div className="border-t border-stone-200 pt-4">
            <PodSpecEditor
              value={podSpec}
              onChange={(next) => {
                setPodSpec(next);
                markDirty();
              }}
              namespace={effectiveNamespace}
              schemaKind="Agent"
              onInvalidYamlChange={setInvalidYaml}
            />
          </div>
        </div>
      ),
    },
    {
      id: 'section-network-ports',
      title: 'Network and Ports',
      description: 'Server port, web terminal, extra ports, proxy, and CA bundle.',
      render: () => (
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
            <div>
              <label htmlFor="agent-port" className={labelClass}>
                Server Port
              </label>
              <input
                id="agent-port"
                type="number"
                min={1}
                max={65535}
                value={port}
                onChange={(e) => {
                  setPort(e.target.value);
                  markDirty();
                }}
                placeholder="4096"
                className={inputClass}
              />
            </div>
            <div className="flex items-end pb-2">
              <Checkbox
                id="agent-web-terminal"
                checked={webTerminalEnabled}
                onChange={(checked) => {
                  setWebTerminalEnabled(checked);
                  markDirty();
                }}
                label="Enable Web Terminal"
              />
            </div>
            <div>
              <label htmlFor="agent-web-terminal-port" className={labelClass}>
                Web Terminal Port
              </label>
              <input
                id="agent-web-terminal-port"
                type="number"
                min={1}
                max={65535}
                disabled={!webTerminalEnabled}
                value={webTerminalPort}
                onChange={(e) => {
                  setWebTerminalPort(e.target.value);
                  markDirty();
                }}
                placeholder="8443"
                className={inputClass}
              />
            </div>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
            <div>
              <label htmlFor="agent-http-proxy" className={labelClass}>
                HTTP Proxy
              </label>
              <input
                id="agent-http-proxy"
                type="text"
                value={httpProxy}
                onChange={(e) => {
                  setHttpProxy(e.target.value);
                  markDirty();
                }}
                placeholder="http://proxy.example.org:8080"
                className={monoInputClass}
              />
            </div>
            <div>
              <label htmlFor="agent-https-proxy" className={labelClass}>
                HTTPS Proxy
              </label>
              <input
                id="agent-https-proxy"
                type="text"
                value={httpsProxy}
                onChange={(e) => {
                  setHttpsProxy(e.target.value);
                  markDirty();
                }}
                placeholder="http://proxy.example.org:8080"
                className={monoInputClass}
              />
            </div>
            <div>
              <label htmlFor="agent-no-proxy" className={labelClass}>
                No Proxy
              </label>
              <input
                id="agent-no-proxy"
                type="text"
                value={noProxy}
                onChange={(e) => {
                  setNoProxy(e.target.value);
                  markDirty();
                }}
                placeholder="localhost,127.0.0.1"
                className={monoInputClass}
              />
            </div>
          </div>

          <div>
            <label htmlFor="agent-ca-bundle" className={labelClass}>
              CA Bundle
            </label>
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
              <Select
                aria-label="CA Bundle Source"
                value={caBundleKind}
                onChange={(v) => {
                  setCaBundleKind(v as 'configMapRef' | 'secretRef');
                  markDirty();
                }}
                options={[
                  { value: 'configMapRef', label: 'ConfigMap' },
                  { value: 'secretRef', label: 'Secret' },
                ]}
              />
              <input
                id="agent-ca-bundle"
                type="text"
                value={caBundleName}
                onChange={(e) => {
                  setCaBundleName(e.target.value);
                  markDirty();
                }}
                placeholder="custom-ca-bundle"
                className={monoInputClass}
              />
              <input
                aria-label="CA Bundle Key"
                type="text"
                value={caBundleKey}
                onChange={(e) => {
                  setCaBundleKey(e.target.value);
                  markDirty();
                }}
                placeholder={caBundleKind === 'secretRef' ? 'ca.crt' : 'ca-bundle.crt'}
                className={monoInputClass}
              />
            </div>
          </div>

          <div>
            <label className={labelClass}>Extra Ports</label>
            <ItemEditorTable<ExtraPortRow>
              items={extraPorts}
              onChange={(next) => {
                setExtraPorts(next);
                markDirty();
              }}
              columns={[
                { key: 'name', header: 'Name', render: (r) => <span className="font-mono">{r.name}</span> },
                { key: 'port', header: 'Port', render: (r) => <span className="font-mono">{r.port}</span> },
                { key: 'protocol', header: 'Protocol', render: (r) => r.protocol || 'TCP' },
              ]}
              createDraft={() => ({ name: '', port: '', protocol: 'TCP' })}
              validateDraft={(d: ExtraPortRow) => {
                const errs: string[] = [];
                if (!d.name.trim()) errs.push('Port name is required.');
                if (!d.port.trim() || Number(d.port) <= 0) errs.push('Valid port number is required.');
                return errs;
              }}
              addLabel="Add Port"
              itemLabel="port"
              renderEditor={(draft, setDraft) => (
                <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                  <input
                    type="text"
                    value={draft.name}
                    onChange={(e) => setDraft({ ...draft, name: e.target.value })}
                    placeholder="Port name"
                    className={monoInputClass}
                  />
                  <input
                    type="number"
                    min={1}
                    max={65535}
                    value={draft.port}
                    onChange={(e) => setDraft({ ...draft, port: e.target.value })}
                    placeholder="3000"
                    className={inputClass}
                  />
                  <Select
                    value={draft.protocol}
                    onChange={(v) => setDraft({ ...draft, protocol: v })}
                    options={[
                      { value: 'TCP', label: 'TCP' },
                      { value: 'UDP', label: 'UDP' },
                    ]}
                  />
                </div>
              )}
            />
          </div>
        </div>
      ),
    },
    {
      id: 'section-credentials',
      title: 'Credentials',
      description: 'Secrets mounted as files or exposed as environment variables.',
      render: () => (
        <ItemEditorTable<CredentialRow>
          items={credentials}
          onChange={(next) => {
            setCredentials(next);
            markDirty();
          }}
          columns={credentialColumns}
          createDraft={() => ({ name: '', secretRef: { name: '' }, env: '', mountPath: '', fileMode: '' })}
          validateDraft={(d: CredentialRow) => {
            const errs: string[] = [];
            if (!d.name.trim()) errs.push('Credential name is required.');
            if (!d.secretRef.name.trim()) errs.push('Secret name is required.');
            if (d.env?.trim() && !d.secretRef.key?.trim())
              errs.push('An environment variable needs the key of the Secret.');
            return errs;
          }}
          addLabel="Add Credential"
          itemLabel="credential"
          renderEditor={(draft, setDraft) => (
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <input
                type="text"
                value={draft.name}
                onChange={(e) => setDraft({ ...draft, name: e.target.value })}
                placeholder="Credential name"
                className={monoInputClass}
              />
              <input
                type="text"
                value={draft.secretRef.name}
                onChange={(e) =>
                  setDraft({ ...draft, secretRef: { ...draft.secretRef, name: e.target.value } })
                }
                placeholder="Secret name"
                className={monoInputClass}
              />
              <input
                type="text"
                value={draft.secretRef.key ?? ''}
                onChange={(e) =>
                  setDraft({ ...draft, secretRef: { ...draft.secretRef, key: e.target.value } })
                }
                placeholder="Key in the Secret (all keys when empty)"
                className={monoInputClass}
              />
              <input
                type="text"
                value={draft.env ?? ''}
                onChange={(e) => setDraft({ ...draft, env: e.target.value })}
                placeholder="Environment variable (optional)"
                className={monoInputClass}
              />
              <input
                type="text"
                value={draft.mountPath ?? ''}
                onChange={(e) => setDraft({ ...draft, mountPath: e.target.value })}
                placeholder="Mount path (optional)"
                className={monoInputClass}
              />
              <input
                type="text"
                value={draft.fileMode ?? ''}
                onChange={(e) => setDraft({ ...draft, fileMode: e.target.value })}
                placeholder="File mode, e.g. 0440 (optional)"
                className={monoInputClass}
              />
            </div>
          )}
        />
      ),
    },
    {
      id: 'section-contexts-skills-plugins',
      title: 'Contexts, Skills, and Plugins',
      description: 'External skill repositories and plugins loaded by the agent.',
      render: () => (
        <div className="space-y-5">
          <div>
            <label className={labelClass}>Contexts</label>
            <ContextsEditor
              items={contexts}
              onChange={(next) => {
                setContexts(next);
                markDirty();
              }}
            />
          </div>

          <div>
            <label className={labelClass}>Skills</label>
            <ItemEditorTable<SkillRow>
              items={skills}
              onChange={(next) => {
                setSkills(next);
                markDirty();
              }}
              columns={[
                { key: 'name', header: 'Name', render: (s) => <span className="font-mono">{s.name}</span> },
                { key: 'repository', header: 'Repository', render: (s) => <span className="font-mono">{s.repository}</span> },
                { key: 'ref', header: 'Ref', render: (s) => s.ref || 'default' },
              ]}
              createDraft={() => ({ name: '', repository: '', ref: '', path: '', depth: '', recurseSubmodules: false, secretRefName: '' })}
              validateDraft={(d: SkillRow) => {
                const errs: string[] = [];
                if (!d.name.trim()) errs.push('Skill name is required.');
                if (!d.repository.trim()) errs.push('Repository URL is required.');
                return errs;
              }}
              addLabel="Add Skill"
              itemLabel="skill"
              renderEditor={(draft, setDraft) => (
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  <input
                    type="text"
                    value={draft.name}
                    onChange={(e) => setDraft({ ...draft, name: e.target.value })}
                    placeholder="Skill name"
                    className={monoInputClass}
                  />
                  <input
                    type="text"
                    value={draft.repository}
                    onChange={(e) => setDraft({ ...draft, repository: e.target.value })}
                    placeholder="https://github.com/org/skills.git"
                    className={monoInputClass}
                  />
                  <input
                    type="text"
                    value={draft.ref}
                    onChange={(e) => setDraft({ ...draft, ref: e.target.value })}
                    placeholder="Branch or tag (optional)"
                    className={monoInputClass}
                  />
                  <input
                    type="text"
                    value={draft.path}
                    onChange={(e) => setDraft({ ...draft, path: e.target.value })}
                    placeholder="Subdirectory path (optional)"
                    className={monoInputClass}
                  />
                  <input
                    type="text"
                    value={draft.depth}
                    onChange={(e) => setDraft({ ...draft, depth: e.target.value })}
                    placeholder="Clone depth (optional)"
                    className={monoInputClass}
                  />
                  <div className="flex items-center">
                    <Checkbox
                      id={`skill-recurse-${draft.name}`}
                      checked={draft.recurseSubmodules}
                      onChange={(checked) => setDraft({ ...draft, recurseSubmodules: checked })}
                      label="Recurse submodules"
                    />
                  </div>
                  <input
                    type="text"
                    value={draft.secretRefName}
                    onChange={(e) => setDraft({ ...draft, secretRefName: e.target.value })}
                    placeholder="Git secret name (optional)"
                    className={monoInputClass}
                  />
                </div>
              )}
            />
          </div>

          <div>
            <label className={labelClass}>Plugins</label>
            <ItemEditorTable<PluginRow>
              items={plugins}
              onChange={(next) => {
                setPlugins(next);
                markDirty();
              }}
              columns={[
                { key: 'name', header: 'Package', render: (p) => <span className="font-mono">{p.name}</span> },
                { key: 'target', header: 'Target', render: (p) => p.target },
              ]}
              createDraft={() => ({ name: '', target: 'server', options: '' })}
              validateDraft={(d: PluginRow) => {
                const errs: string[] = [];
                if (!d.name.trim()) {
                  errs.push('Package name is required.');
                }
                if ((d.options ?? '').trim()) {
                  try {
                    const parsed = JSON.parse(d.options as string);
                    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
                      errs.push('Options must be a JSON object.');
                    }
                  } catch {
                    errs.push('Options must be valid JSON.');
                  }
                }
                return errs;
              }}
              addLabel="Add Plugin"
              itemLabel="plugin"
              renderEditor={(draft, setDraft) => (
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  <input
                    type="text"
                    value={draft.name}
                    onChange={(e) => setDraft({ ...draft, name: e.target.value })}
                    placeholder="npm package specifier"
                    className={monoInputClass}
                  />
                  <Select
                    value={draft.target}
                    onChange={(v) => setDraft({ ...draft, target: v as 'server' | 'tui' })}
                    options={[
                      { value: 'server', label: 'Server' },
                      { value: 'tui', label: 'TUI' },
                    ]}
                  />
                  <div className="sm:col-span-2">
                    <label htmlFor="plugin-options" className={labelClass}>
                      Options (JSON)
                    </label>
                    <textarea
                      id="plugin-options"
                      rows={3}
                      value={draft.options}
                      onChange={(e) => setDraft({ ...draft, options: e.target.value })}
                      placeholder='{"key": "value"}'
                      className={monoInputClass}
                    />
                  </div>
                </div>
              )}
            />
          </div>
        </div>
      ),
    },
    {
      id: 'section-mcp-servers',
      title: 'MCP Servers',
      description: 'Model Context Protocol servers attached to this agent.',
      render: () => (
        <div className="space-y-4">
          <div>
            <label className={labelClass}>MCP Servers</label>
            <ItemEditorTable<MCPServerRow>
              items={mcpServers}
              onChange={(next) => {
                setMcpServers(next);
                markDirty();
              }}
              columns={[
                { key: 'name', header: 'Name', render: (m) => <span className="font-mono">{m.name}</span> },
                { key: 'pkg', header: 'Package', render: (m) => <span className="font-mono">{m.pkg}</span> },
              ]}
              createDraft={() => ({ name: '', pkg: '', args: '', env: '' })}
              validateDraft={(d: MCPServerRow) => {
                const errs: string[] = [];
                if (!d.name.trim()) errs.push('Name is required.');
                else if (!/^[a-zA-Z0-9][a-zA-Z0-9_-]*$/.test(d.name.trim()) || d.name.trim().length > 63)
                  errs.push('Name must be 1-63 characters: letters, digits, - and _.');
                if (!d.pkg.trim()) errs.push('Package is required.');
                if (d.env.trim()) {
                  try {
                    const parsed = JSON.parse(d.env);
                    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed))
                      errs.push('Env must be a JSON object.');
                  } catch {
                    errs.push('Env must be valid JSON.');
                  }
                }
                return errs;
              }}
              addLabel="Add MCP Server"
              itemLabel="mcp server"
              renderEditor={(draft, setDraft) => (
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  <div>
                    <label htmlFor="mcp-name" className={labelClass}>
                      Name
                    </label>
                    <input
                      type="text"
                      id="mcp-name"
                      value={draft.name}
                      onChange={(e) => setDraft({ ...draft, name: e.target.value })}
                      placeholder="my-server"
                      className={monoInputClass}
                    />
                  </div>
                  <div>
                    <label htmlFor="mcp-package" className={labelClass}>
                      Package
                    </label>
                    <input
                      type="text"
                      id="mcp-package"
                      value={draft.pkg}
                      onChange={(e) => setDraft({ ...draft, pkg: e.target.value })}
                      placeholder="npm package specifier"
                      className={monoInputClass}
                    />
                  </div>
                  <div className="sm:col-span-2">
                    <label htmlFor="mcp-args" className={labelClass}>
                      Arguments
                    </label>
                    <input
                      type="text"
                      id="mcp-args"
                      value={draft.args}
                      onChange={(e) => setDraft({ ...draft, args: e.target.value })}
                      placeholder="comma-separated, e.g. --port=8080, --verbose"
                      className={monoInputClass}
                    />
                  </div>
                  <div className="sm:col-span-2">
                    <label htmlFor="mcp-env" className={labelClass}>
                      Env (JSON)
                    </label>
                    <textarea
                      id="mcp-env"
                      rows={3}
                      value={draft.env}
                      onChange={(e) => setDraft({ ...draft, env: e.target.value })}
                      placeholder='{"KEY": "value"}'
                      className={monoInputClass}
                    />
                  </div>
                </div>
              )}
            />
          </div>
        </div>
      ),
    },
    {
      id: 'section-quota',
      title: 'Quota',
      description: 'Rate limiting for job starts within a sliding time window.',
      hasError: showValidation && !!fieldErrors.quota,
      render: () => (
        <div className="space-y-2">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div>
              <label htmlFor="quota-max-starts" className={labelClass}>
                Max Job Starts
              </label>
              <input
                id="quota-max-starts"
                type="number"
                min={1}
                value={maxJobStarts}
                onChange={(e) => {
                  setMaxJobStarts(e.target.value);
                  markDirty();
                }}
                placeholder="e.g. 10"
                className={showValidation && fieldErrors.quota ? errorInputClass : inputClass}
              />
            </div>
            <div>
              <label htmlFor="quota-window-seconds" className={labelClass}>
                Window Seconds
              </label>
              <input
                id="quota-window-seconds"
                type="number"
                min={60}
                max={86400}
                value={windowSeconds}
                onChange={(e) => {
                  setWindowSeconds(e.target.value);
                  markDirty();
                }}
                placeholder="e.g. 3600"
                className={showValidation && fieldErrors.quota ? errorInputClass : inputClass}
              />
            </div>
          </div>
          {showValidation && fieldErrors.quota && (
            <p className="text-xs text-red-600 dark:text-red-400">{fieldErrors.quota}</p>
          )}
          <div className="pt-2">
            <p className="block text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider mb-1.5">
              Provider Budgets
            </p>
            <p className="mb-2 text-xs text-stone-400">
              Budgets enforced by the model provider. Leave empty to skip provider quota.
            </p>
            <QuotaProviderEditor value={quotaProvider} onChange={setQuotaProvider} />
          </div>
        </div>
      ),
    },
    {
      id: 'section-standby-lifecycle',
      title: 'Standby and Lifecycle',
      description: 'Manual suspension and automatic idle standby.',
      render: () => (
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4 items-center">
          <Checkbox
            id="agent-suspend"
            checked={suspend}
            onChange={(checked) => {
              setSuspend(checked);
              markDirty();
            }}
            label="Suspend Agent"
          />
          <div>
            <label htmlFor="agent-idle-timeout" className={labelClass}>
              Standby Idle Timeout
            </label>
            <input
              id="agent-idle-timeout"
              type="text"
              value={idleTimeout}
              onChange={(e) => {
                setIdleTimeout(e.target.value);
                markDirty();
              }}
              placeholder="e.g. 30m"
              className={monoInputClass}
            />
          </div>
          <div>
            <label htmlFor="agent-update-max-wait" className={labelClass}>
              Maximum Update Delay
            </label>
            <input
              id="agent-update-max-wait"
              type="text"
              value={maxWait}
              onChange={(e) => {
                setMaxWait(e.target.value);
                markDirty();
              }}
              placeholder="60m"
              className={monoInputClass}
            />
            <p className="text-xs text-stone-500 mt-1">
              A changed image or configuration waits for running jobs, at most this long. 0s updates at once.
            </p>
          </div>
        </div>
      ),
    },
    {
      id: 'section-advanced',
      title: 'Advanced',
      description: 'Engine config reference, instructions, sharing, and worker or orchestrator tuning.',
      hasError: showValidation && !!fieldErrors.configJson,
      render: () => (
        <div className="space-y-6">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div>
              <label htmlFor="advanced-config-ref-kind" className={labelClass}>
                Engine Config Reference
              </label>
              <Select
                id="advanced-config-ref-kind"
                value={configRefKind}
                onChange={(v) => {
                  setConfigRefKind(v as 'configMapRef' | 'secretRef');
                  markDirty();
                }}
                options={[
                  { value: 'configMapRef', label: 'Config Map' },
                  { value: 'secretRef', label: 'Secret' },
                ]}
              />
              <p className="mt-1 text-xs text-stone-400">
                Load the engine config from a ConfigMap or Secret instead of inline JSON.
              </p>
            </div>
            <div>
              <label htmlFor="advanced-config-ref-name" className={labelClass}>
                Reference Name
              </label>
              <input
                id="advanced-config-ref-name"
                type="text"
                value={configRefName}
                onChange={(e) => {
                  setConfigRefName(e.target.value);
                  markDirty();
                }}
                className={monoInputClass}
              />
            </div>
            <div>
              <label htmlFor="advanced-config-ref-key" className={labelClass}>
                Key
              </label>
              <input
                id="advanced-config-ref-key"
                type="text"
                value={configRefKey}
                onChange={(e) => {
                  setConfigRefKey(e.target.value);
                  markDirty();
                }}
                className={monoInputClass}
              />
            </div>
          </div>

          <div>
            <p className={labelClass}>Instructions</p>
            <p className="mb-2 text-xs text-stone-400">
              Global instruction files mounted for every job, from a ConfigMap.
            </p>
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
              <div>
                <label htmlFor="advanced-instructions-global-name" className={labelClass}>
                  Global ConfigMap
                </label>
                <input
                  id="advanced-instructions-global-name"
                  type="text"
                  value={instructionsGlobalName}
                  onChange={(e) => {
                    setInstructionsGlobalName(e.target.value);
                    markDirty();
                  }}
                  className={monoInputClass}
                />
              </div>
              <div>
                <label htmlFor="advanced-instructions-global-key" className={labelClass}>
                  ConfigMap Key
                </label>
                <input
                  id="advanced-instructions-global-key"
                  type="text"
                  value={instructionsGlobalKey}
                  onChange={(e) => {
                    setInstructionsGlobalKey(e.target.value);
                    markDirty();
                  }}
                  className={monoInputClass}
                />
              </div>
              <div className="flex items-end pb-1">
                <Checkbox
                  id="advanced-instructions-global-optional"
                  checked={instructionsGlobalOptional}
                  onChange={(checked) => {
                    setInstructionsGlobalOptional(checked);
                    markDirty();
                  }}
                  label="Optional"
                />
              </div>
            </div>
            <div className="mt-3 max-w-sm">
              <label htmlFor="advanced-instructions-sessions" className={labelClass}>
                Sessions Instructions ConfigMap
              </label>
              <input
                id="advanced-instructions-sessions"
                type="text"
                value={instructionsSessionsFrom}
                onChange={(e) => {
                  setInstructionsSessionsFrom(e.target.value);
                  markDirty();
                }}
                className={monoInputClass}
              />
              <p className="mt-1 text-xs text-stone-400">
                ConfigMap with per-session instruction files.
              </p>
            </div>
          </div>

          <div>
            <p className={labelClass}>Share</p>
            <p className="mb-2 text-xs text-stone-400">
              Allow access to this agent through a shareable terminal link.
            </p>
            <div className="flex items-center gap-3 mb-3">
              <Checkbox
                id="advanced-share-enabled"
                checked={shareEnabled}
                onChange={(checked) => {
                  setShareEnabled(checked);
                  markDirty();
                }}
                label="Enable share link"
              />
            </div>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <div>
                <label htmlFor="advanced-share-expires" className={labelClass}>
                  Expires At
                </label>
                <input
                  id="advanced-share-expires"
                  type="text"
                  value={shareExpiresAt}
                  onChange={(e) => {
                    setShareExpiresAt(e.target.value);
                    markDirty();
                  }}
                  placeholder="e.g. 2027-01-01T00:00:00Z"
                  className={monoInputClass}
                />
              </div>
              <div>
                <label className={labelClass}>Allowed IPs</label>
                <ListEditor
                  values={shareAllowedIPs}
                  onChange={(items) => {
                    setShareAllowedIPs(items);
                    markDirty();
                  }}
                  placeholder="10.0.0.0/8"
                  addLabel="Add CIDR"
                  mono
                />
              </div>
            </div>
          </div>

          <div className="pt-3 border-t border-stone-100">
            {role === 'worker' ? (
              <AdvancedWorkerFields value={advWorker} onChange={setAdvWorker} />
            ) : (
              <AdvancedOrchestratorFields value={advOrchestrator} onChange={setAdvOrchestrator} />
            )}
          </div>

          <div className="pt-3 border-t border-stone-100">
            <label htmlFor="agent-config-json" className={labelClass}>
              Inline Config (JSON)
            </label>
            <textarea
              id="agent-config-json"
              rows={5}
              value={configJson}
              onChange={(e) => {
                setConfigJson(e.target.value);
                markDirty();
              }}
              placeholder='{"model": "opencode/big-pickle"}'
              className={showValidation && fieldErrors.configJson ? errorInputClass : monoInputClass}
            />
            {showValidation && fieldErrors.configJson && (
              <p className="mt-1 text-xs text-red-600 dark:text-red-400">{fieldErrors.configJson}</p>
            )}
          </div>
        </div>
      ),
    },
  ];

  return (
    <FormShell
      kind="agent"
      mode={mode}
      title={isEdit ? `Edit Agent: ${initial?.name ?? ''}` : 'New Agent'}
      subtitle={
        isEdit
          ? 'Update agent configuration. Immutable fields are shown read-only.'
          : 'Configure and deploy a new worker or orchestrator agent.'
      }
      breadcrumbs={breadcrumbs}
      sections={sections}
      onSubmit={handleSubmit}
      onCancel={onCancel}
      submitLabel={isEdit ? 'Save Changes' : 'Create Agent'}
      isSubmitting={mutation.isPending}
      isDirty={isDirty}
      changes={changes}
      validationSummary={validationSummary}
      formError={formError}
    />
  );
}
