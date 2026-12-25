import React, { useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, {
  AgentTemplate,
  AgentTemplateSpecInput,
  DeletionPolicy,
  engineDisplayName,
  type ContextItem,
  type MCPServerInput,
} from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import FormShell, { FormSectionConfig } from './FormShell';
import Checkbox from './Checkbox';
import Select from './Select';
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
} from './AdvancedAgentConfig';
import { templateScope } from '../utils/templates';
import { filled, list, number, specPatch, text } from '../forms/spec';
import { PodSpecEditor, clonePodSpec, diffPodSpec, invalidYamlError, type AgentPodSpec, type InvalidYaml } from './pod';

export interface AgentTemplateFormProps {
  mode: 'create' | 'edit';
  initial?: AgentTemplate;
  namespace?: string;
  onSuccess: (tmpl: AgentTemplate) => void;
  onCancel: () => void;
}

const labelClass =
  'block text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider mb-1.5';
const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 bg-white shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 placeholder:text-stone-400';
const monoInputClass = `${inputClass} font-mono placeholder:font-body`;
const readOnlyClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 bg-stone-50 text-sm text-stone-500 font-mono cursor-not-allowed';

interface ExtraPortRow {
  name: string;
  port: string;
  protocol: string;
}

interface SkillRow {
  source?: unknown;
  name: string;
  repository: string;
  ref: string;
  path: string;
  depth?: string;
  recurseSubmodules: boolean;
  secretRefName?: string;
}

interface PluginRow {
  source?: unknown;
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

const DNS_NAME_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

export default function AgentTemplateForm({
  mode,
  initial,
  namespace: propNamespace,
  onSuccess,
  onCancel,
}: AgentTemplateFormProps) {
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const { namespace: globalNamespace, isAllNamespaces } = useNamespace();

  const isEdit = mode === 'edit';
  const stored: AgentTemplateSpecInput = initial?.spec ?? {};

  const [selectedNamespace, setSelectedNamespace] = useState(
    initial?.namespace || propNamespace || (isAllNamespaces ? '' : globalNamespace),
  );
  const [name, setName] = useState(initial?.name || '');
  const [selectedTeam, setSelectedTeam] = useState(stored.teamRef?.name || '');
  const [selectedProject, setSelectedProject] = useState(stored.projectRef?.name || '');
  const [scope, setScope] = useState<'all' | 'team' | 'project'>(
    stored.teamRef?.name ? 'team' : stored.projectRef?.name ? 'project' : 'all',
  );
  const [role, setRole] = useState<'worker' | 'orchestrator'>(
    (stored.role as 'worker' | 'orchestrator') || 'worker',
  );
  const [engine, setEngine] = useState<'opencode' | 'antigravity' | 'claude-code'>(
    stored.engine || 'opencode',
  );
  const [termsAccepted, setTermsAccepted] = useState(stored.engineTerms?.accepted ?? false);
  const [dataSharing, setDataSharing] = useState(stored.engineTerms?.dataSharing ?? false);
  const [workspaceDir, setWorkspaceDir] = useState(stored.workspaceDir || '');
  const [kubeadpImage, setKubeadpImage] = useState(stored.kubeadpImage || '');
  const [defaultModel, setDefaultModel] = useState(stored.worker?.defaultModel || '');
  const [maxParallel, setMaxParallel] = useState(
    stored.worker?.maxParallel != null ? String(stored.worker.maxParallel) : '',
  );
  const [maxConcurrentJobs, setMaxConcurrentJobs] = useState(
    stored.maxConcurrentJobs != null ? String(stored.maxConcurrentJobs) : '',
  );
  const [podSpec, setPodSpec] = useState<AgentPodSpec | undefined>(() =>
    clonePodSpec(stored.podSpec),
  );
  const [contexts, setContexts] = useState<ContextItem[]>(
    (stored.contexts ?? []).map((c) => ({ ...c })),
  );
  const [invalidYaml, setInvalidYaml] = useState<InvalidYaml>({});
  const [maxWait, setMaxWait] = useState(stored.updatePolicy?.maxWait ?? '');
  const [showValidation, setShowValidation] = useState(false);

  // Storage / persistence
  const [sessionsSize, setSessionsSize] = useState(stored.persistence?.sessions?.size ?? '');
  const [sessionsStorageClass, setSessionsStorageClass] = useState(
    stored.persistence?.sessions?.storageClassName ?? '',
  );
  const [workspaceSize, setWorkspaceSize] = useState(stored.persistence?.workspace?.size ?? '');
  const [workspaceStorageClass, setWorkspaceStorageClass] = useState(
    stored.persistence?.workspace?.storageClassName ?? '',
  );
  const [deletionPolicy, setDeletionPolicy] = useState<DeletionPolicy | ''>(
    stored.persistence?.deletionPolicy ?? '',
  );

  // Quota
  const [maxJobStarts, setMaxJobStarts] = useState(
    stored.quota?.maxJobStarts != null ? String(stored.quota.maxJobStarts) : '',
  );
  const [windowSeconds, setWindowSeconds] = useState(
    stored.quota?.windowSeconds != null ? String(stored.quota.windowSeconds) : '',
  );
  const [quotaProvider, setQuotaProvider] = useState<QuotaProviderValue>(() =>
    quotaProviderFromSpec((stored.quota?.provider ?? undefined) as Record<string, unknown> | undefined),
  );

  // Network & ports
  const [webTerminalEnabled, setWebTerminalEnabled] = useState(
    stored.webTerminal ? stored.webTerminal.enabled : true,
  );
  const [webTerminalPort, setWebTerminalPort] = useState(
    stored.webTerminal?.port ? String(stored.webTerminal.port) : '',
  );
  const [extraPorts, setExtraPorts] = useState<ExtraPortRow[]>(() =>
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
  const [imagePullSecrets, setImagePullSecrets] = useState<string[]>(
    (stored.imagePullSecrets ?? []).map((s) => s.name),
  );

  // Credentials, skills, plugins
  const [credentials, setCredentials] = useState<CredentialRow[]>(() =>
    (stored.credentials ?? []).map((c) => ({
      ...c,
      fileMode: c.fileMode != null ? String(c.fileMode) : '',
    })),
  );
  const [skills, setSkills] = useState<SkillRow[]>(() =>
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
  const [plugins, setPlugins] = useState<PluginRow[]>(() =>
    (stored.plugins ?? []).map((p) => ({
      source: p,
      name: p.name,
      target: (p.target ?? 'server') as PluginRow['target'],
      options: p.options ? JSON.stringify(p.options, null, 2) : '',
    })),
  );
  const [mcpServers, setMcpServers] = useState<MCPServerRow[]>(() =>
    (stored.mcpServers ?? []).map((m) => ({
      source: m,
      name: m.name,
      pkg: m.package,
      args: (m.args ?? []).join(', '),
      env: m.env ? JSON.stringify(m.env, null, 2) : '',
    })),
  );

  // Worker advanced
  const [advWorker, setAdvWorker] = useState(() => advancedWorkerFromSpec(stored.worker));
  const [gcMaxAgeDays, setGcMaxAgeDays] = useState(
    stored.worker?.gcMaxAgeDays != null ? String(stored.worker.gcMaxAgeDays) : '',
  );
  const [stallMinutes, setStallMinutes] = useState(
    stored.worker?.stallMinutes != null ? String(stored.worker.stallMinutes) : '',
  );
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

  // Orchestrator advanced
  const [advOrchestrator, setAdvOrchestrator] = useState(() =>
    advancedOrchestratorFromSpec(stored.orchestrator),
  );
  const [previewPortStart, setPreviewPortStart] = useState(
    stored.orchestrator?.preview?.portStart != null
      ? String(stored.orchestrator.preview.portStart)
      : '',
  );
  const [previewPortEnd, setPreviewPortEnd] = useState(
    stored.orchestrator?.preview?.portEnd != null
      ? String(stored.orchestrator.preview.portEnd)
      : '',
  );
  const [a2aLabels, setA2aLabels] = useState<string[]>(() =>
    Object.entries(stored.orchestrator?.a2a?.labels ?? {}).map(([k, v]) => `${k}=${v}`),
  );

  // Config ref + inline config
  const [configRefKind, setConfigRefKind] = useState<'configMapRef' | 'secretRef'>(
    stored.configRef?.secretRef ? 'secretRef' : 'configMapRef',
  );
  const storedConfigRef = configRefFromSpec(stored.configRef);
  const [configRefName, setConfigRefName] = useState(storedConfigRef?.name ?? '');
  const [configRefKey, setConfigRefKey] = useState(storedConfigRef?.key ?? '');
  const [configJson, setConfigJson] = useState(() => {
    if (!stored.config) return '';
    try {
      return JSON.stringify(stored.config, null, 2);
    } catch {
      return '';
    }
  });

  const { data: namespacesData } = useQuery({
    queryKey: ['namespaces'],
    queryFn: () => api.getNamespaces(),
    enabled: !isEdit && isAllNamespaces,
  });

  const namespaces = useMemo(() => namespacesData?.namespaces || [], [namespacesData]);
  const effectiveNamespace = selectedNamespace || 'default';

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
  const teamMissing = Boolean(teamsData && selectedTeam.trim() && !existingTeamNames.has(selectedTeam.trim()));
  const noTeamsInNamespace = Boolean(teamsData && existingTeamList.length === 0);
  const createTeamUrl = `/teams/create?namespace=${encodeURIComponent(effectiveNamespace)}`;

  const teamOptions = useMemo(() => {
    const opts = existingTeamList.map((t) => ({ value: t, label: t }));
    if (isEdit && selectedTeam.trim() && !existingTeamNames.has(selectedTeam.trim())) {
      opts.unshift({ value: selectedTeam.trim(), label: selectedTeam.trim() });
    }
    return opts;
  }, [existingTeamList, existingTeamNames, isEdit, selectedTeam]);

  const isWorker = role === 'worker';

  const buildSpec = (): AgentTemplateSpecInput => {
    const labels = Object.fromEntries(
      a2aLabels
        .filter((entry) => entry.indexOf('=') > 0)
        .map((entry) => {
          const idx = entry.indexOf('=');
          return [entry.slice(0, idx).trim(), entry.slice(idx + 1).trim()];
        }),
    );
    const hasPreview = !!previewPortStart.trim() && !!previewPortEnd.trim();
    const includeEngineTerms =
      engineHasTermsScreen(engine) &&
      (Boolean(stored.engineTerms) || termsAccepted || dataSharing);
    return {
      role,
      engine: engine || undefined,
      engineTerms: includeEngineTerms
        ? { accepted: termsAccepted, dataSharing }
        : undefined,
      workspaceDir: text(workspaceDir),
      teamRef: scope === 'team' ? { name: selectedTeam } : undefined,
      projectRef: scope === 'project' ? { name: selectedProject } : undefined,
      kubeadpImage: text(kubeadpImage),
      command: stored.command,
      maxConcurrentJobs: number(maxConcurrentJobs),
      persistence: filled({
        ...stored.persistence,
        deletionPolicy: deletionPolicy || undefined,
        sessions: filled({
          ...stored.persistence?.sessions,
          size: text(sessionsSize),
          storageClassName: text(sessionsStorageClass),
        }),
        workspace: filled({
          ...stored.persistence?.workspace,
          size: text(workspaceSize),
          storageClassName: text(workspaceStorageClass),
        }),
      }),
      quota: filled({
        ...stored.quota,
        maxJobStarts: number(maxJobStarts),
        windowSeconds: number(windowSeconds),
        provider: quotaProviderToSpec(quotaProvider),
      }),
      webTerminal: { enabled: webTerminalEnabled, port: number(webTerminalPort) },
      extraPorts: list(
        extraPorts
          .filter((p) => p.name.trim() && p.port.trim())
          .map((p) => ({
            name: p.name.trim(),
            port: Number(p.port),
            ...(p.protocol ? { protocol: p.protocol } : {}),
          })),
      ),
      proxy: filled({
        httpProxy: text(httpProxy),
        httpsProxy: text(httpsProxy),
        noProxy: text(noProxy),
      }),
      caBundle: text(caBundleName)
        ? { [caBundleKind]: { name: caBundleName.trim(), key: text(caBundleKey) } }
        : undefined,
      imagePullSecrets: list(imagePullSecrets.map((s) => ({ name: s }))),
      credentials: list(
        credentials.map((c) => ({
          name: c.name,
          secretRef: { name: c.secretRef.name.trim(), key: text(c.secretRef.key ?? '') },
          env: text(c.env ?? ''),
          mountPath: text(c.mountPath ?? ''),
          fileMode:
            (c.fileMode ?? '') !== ''
              ? Number((c.fileMode as string | undefined) ?? '')
              : undefined,
        })),
      ),
      contexts: list(contexts.map((c) => cleanContextItem(c))),
      skills: list(
        skills
          .filter((s) => s.name.trim() && s.repository.trim())
          .map((s) => {
            const sdepth = s.depth ?? '';
            return {
              ...(s.source as object),
              name: s.name.trim(),
              git: {
                ...(s.source as { git?: object })?.git,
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
            ...(p.source as object),
            name: p.name.trim(),
            target: p.target,
            options: (p.options ?? '').trim() ? JSON.parse(p.options!) : undefined,
          })),
      ),
      mcpServers: list(
        mcpServers
          .filter((m) => m.name.trim() && m.pkg.trim())
          .map((m) => ({
            ...(m.source as object),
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
            defaultModel: text(defaultModel),
            maxParallel: number(maxParallel),
            gcMaxAgeDays: number(gcMaxAgeDays),
            stallMinutes: number(stallMinutes),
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
      updatePolicy: text(maxWait) ? { maxWait: maxWait.trim() } : undefined,
      config: configJson.trim() ? JSON.parse(configJson) : undefined,
      podSpec,
    };
  };
  const [original] = useState(buildSpec);

  const mutation = useMutation({
    mutationFn: (spec: AgentTemplateSpecInput) =>
      isEdit && initial
        ? api.patchAgentTemplate(initial.namespace, initial.name, {
            generation: initial.generation,
            spec: specPatch(original, spec),
          })
        : api.createAgentTemplate(selectedNamespace, name.trim(), spec),
    onSuccess: (tmpl) => {
      queryClient.invalidateQueries({ queryKey: ['agent-templates'] });
      queryClient.invalidateQueries({ queryKey: ['agent-template', tmpl.namespace, tmpl.name] });
      addToast(
        isEdit
          ? `Template "${tmpl.name}" updated successfully`
          : `Template "${tmpl.name}" created successfully`,
        'success',
      );
      onSuccess(tmpl);
    },
    onError: (err: Error) => {
      addToast(
        `Failed to ${isEdit ? 'update' : 'create'} template: ${err.message}`,
        'error',
      );
    },
  });

  const errors = useMemo(() => {
    const e: Record<string, string> = {};
    if (!isEdit && !selectedNamespace) e.namespace = 'Namespace is required';
    if (!isEdit && !name.trim()) e.name = 'Template name is required';
    if (!isEdit && name.trim() && !DNS_NAME_RE.test(name.trim())) {
      e.name = 'Letters, numbers and hyphens only; must start and end with a letter or number.';
    }
    if (scope === 'team' && !selectedTeam.trim()) e.scope = 'Select the team the template is for.';
    if (scope === 'team' && !isEdit && teamMissing) {
      e.scope = `Team "${selectedTeam.trim()}" does not exist in namespace "${effectiveNamespace}".`;
    }
    if (scope === 'project' && !selectedProject.trim()) e.scope = 'Select the project the template is for.';
    if (workspaceDir && !workspaceDir.startsWith('/')) {
      e.workspaceDir = 'Workspace directory must be an absolute path starting with /';
    }
    if ((number(maxJobStarts) !== undefined) !== (number(windowSeconds) !== undefined)) {
      e.quota = 'Max Job Starts and Window Seconds must be set together.';
    }
    if (configJson.trim()) {
      try {
        const parsed = JSON.parse(configJson);
        if (Array.isArray(parsed) || parsed === null || typeof parsed !== 'object') {
          e.config = 'Inline config must be a JSON object.';
        }
      } catch {
        e.config = 'Inline config must be valid JSON.';
      }
    }
    const podError = invalidYamlError(invalidYaml);
    if (podError) e.podSpec = podError;
    return e;
  }, [invalidYaml, isEdit, selectedNamespace, name, scope, selectedTeam, selectedProject, teamMissing, effectiveNamespace, workspaceDir, maxJobStarts, windowSeconds, configJson]);

  const changes = useMemo(() => {
    if (!isEdit || !initial) return [];
    const list: string[] = [];
    // scope
    const nextScope = {
      teamRef: scope === 'team' ? { name: selectedTeam } : undefined,
      projectRef: scope === 'project' ? { name: selectedProject } : undefined,
    };
    if (templateScope(stored) !== templateScope(nextScope)) {
      list.push(`Can be used by: ${templateScope(stored)} -> ${templateScope(nextScope)}`);
    }
    if ((stored.role || 'worker') !== role) {
      list.push(`role: ${stored.role || 'worker'} -> ${role}`);
    }
    if ((stored.engine || 'opencode') !== engine) {
      list.push(`engine: ${stored.engine || 'opencode'} -> ${engine}`);
    }
    if ((stored.engineTerms?.accepted ?? false) !== termsAccepted) {
      list.push(`termsAccepted: ${stored.engineTerms?.accepted ? 'true' : 'false'} -> ${termsAccepted ? 'true' : 'false'}`);
    }
    if ((stored.engineTerms?.dataSharing ?? false) !== dataSharing) {
      list.push(`dataSharing: ${stored.engineTerms?.dataSharing ? 'true' : 'false'} -> ${dataSharing ? 'true' : 'false'}`);
    }
    if ((stored.workspaceDir || '') !== workspaceDir) {
      list.push(`workspaceDir: ${stored.workspaceDir || ''} -> ${workspaceDir}`);
    }
    if ((stored.kubeadpImage || '') !== kubeadpImage) {
      list.push(`kubeadpImage: ${stored.kubeadpImage || '(default)'} -> ${kubeadpImage || '(default)'}`);
    }
    if (JSON.stringify(stored.contexts || []) !== JSON.stringify(contexts.map((c) => cleanContextItem(c)))) {
      list.push('contexts changed');
    }
    const initMaxJobs = stored.maxConcurrentJobs != null ? String(stored.maxConcurrentJobs) : '';
    if (initMaxJobs !== maxConcurrentJobs) {
      list.push(`maxConcurrentJobs: ${initMaxJobs || '(default)'} -> ${maxConcurrentJobs || '(default)'}`);
    }
    const initMaxWait = stored.updatePolicy?.maxWait || '';
    if (initMaxWait !== maxWait) {
      list.push(`updatePolicy.maxWait: ${initMaxWait || '(default)'} -> ${maxWait || '(default)'}`);
    }
    let spec: AgentTemplateSpecInput;
    try {
      spec = buildSpec();
    } catch {
      // Invalid JSON in the inline config or a plugin's options: the field
      // errors below name the problem, so stop here instead of crashing.
      return list;
    }
    const nextWorker = spec.worker;
    if ((stored.worker && JSON.stringify(stored.worker) !== JSON.stringify(nextWorker)) ||
        (!stored.worker && nextWorker)) {
      list.push('worker settings changed');
    }
    const nextOrch = spec.orchestrator;
    if ((stored.orchestrator && JSON.stringify(stored.orchestrator) !== JSON.stringify(nextOrch)) ||
        (!stored.orchestrator && nextOrch)) {
      list.push('orchestrator settings changed');
    }
    if ((stored.persistence && JSON.stringify(stored.persistence) !== JSON.stringify(spec.persistence)) ||
        (!stored.persistence && spec.persistence)) {
      list.push('storage changed');
    }
    if ((stored.quota && JSON.stringify(stored.quota) !== JSON.stringify(spec.quota)) ||
        (!stored.quota && spec.quota)) {
      list.push('quota changed');
    }
    if (JSON.stringify(stored.extraPorts || []) !== JSON.stringify(spec.extraPorts || [])) {
      list.push('extra ports changed');
    }
    if ((stored.proxy && JSON.stringify(stored.proxy) !== JSON.stringify(spec.proxy)) ||
        (!stored.proxy && spec.proxy)) {
      list.push('proxy changed');
    }
    if ((stored.caBundle && JSON.stringify(stored.caBundle) !== JSON.stringify(spec.caBundle)) ||
        (!stored.caBundle && spec.caBundle)) {
      list.push('CA bundle changed');
    }
    if (JSON.stringify(stored.imagePullSecrets || []) !== JSON.stringify(spec.imagePullSecrets || [])) {
      list.push('image pull secrets changed');
    }
    if (JSON.stringify(stored.credentials || []) !== JSON.stringify(spec.credentials || [])) {
      list.push('credentials changed');
    }
    if (JSON.stringify(stored.skills || []) !== JSON.stringify(spec.skills || [])) {
      list.push('skills changed');
    }
    if (JSON.stringify(stored.plugins || []) !== JSON.stringify(spec.plugins || [])) {
      list.push('plugins changed');
    }
    if (JSON.stringify(stored.mcpServers || []) !== JSON.stringify(spec.mcpServers || [])) {
      list.push('MCP servers changed');
    }
    const nextWeb = spec.webTerminal;
    // buildSpec always emits a web terminal object, so compare against the
    // form's own baseline (first render) rather than the stored spec.
    if (JSON.stringify(nextWeb) !== JSON.stringify(original.webTerminal)) {
      list.push('web terminal changed');
    }
    if ((stored.configRef && JSON.stringify(stored.configRef) !== JSON.stringify(spec.configRef)) ||
        (!stored.configRef && spec.configRef)) {
      list.push('config ref changed');
    }
    if ((stored.config && JSON.stringify(stored.config) !== JSON.stringify(spec.config)) ||
        (!stored.config && spec.config)) {
      list.push('inline config changed');
    }
    list.push(...diffPodSpec(stored.podSpec, podSpec));
    return list;
  }, [
    isEdit, initial, stored, original, scope, selectedTeam, selectedProject, role, engine, termsAccepted, dataSharing,
    workspaceDir, kubeadpImage, defaultModel, maxParallel, maxConcurrentJobs,
    maxJobStarts, windowSeconds, quotaProvider, credentials, contexts, skills,
    plugins, mcpServers, advWorker, advOrchestrator, gcMaxAgeDays, stallMinutes, defaultEffort,
    defaultBaseBranch, maxRuntime, sandboxROPaths, sandboxEnvAllow,
    sessionsSize, sessionsStorageClass, workspaceSize, workspaceStorageClass,
    deletionPolicy, extraPorts, httpProxy, httpsProxy, noProxy, caBundleKind,
    caBundleName, caBundleKey, imagePullSecrets, webTerminalEnabled,
    webTerminalPort, previewPortStart, previewPortEnd, a2aLabels, configRefKind,
    configRefName, configRefKey, maxWait, configJson, podSpec,
  ]);

  const isDirty = isEdit
    ? changes.length > 0
    : Boolean(name || defaultModel || kubeadpImage || podSpec);

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    if (Object.keys(errors).length > 0) return;

    mutation.mutate(buildSpec());
  };

  const validationSummary = showValidation ? Object.values(errors) : [];

  const credentialColumns: ItemEditorColumn<CredentialRow>[] = [
    { key: 'name', header: 'Name', render: (c) => <span className="font-mono">{c.name}</span> },
    {
      key: 'secretRef',
      header: 'Secret',
      render: (c) => (
        <span className="font-mono">
          {c.secretRef.key ? `${c.secretRef.name}/${c.secretRef.key}` : c.secretRef.name}
        </span>
      ),
    },
    {
      key: 'target',
      header: 'Target',
      render: (c) => <span className="font-mono">{c.env ? `env:${c.env}` : c.mountPath || '-'}</span>,
    },
  ];

  const skillColumns: ItemEditorColumn<SkillRow>[] = [
    { key: 'name', header: 'Name', render: (s) => <span className="font-mono">{s.name}</span> },
    { key: 'repository', header: 'Repository', render: (s) => <span className="font-mono">{s.repository}</span> },
    { key: 'ref', header: 'Ref', render: (s) => s.ref || 'default' },
  ];

  const pluginColumns: ItemEditorColumn<PluginRow>[] = [
    { key: 'name', header: 'Package', render: (p) => <span className="font-mono">{p.name}</span> },
    { key: 'target', header: 'Target', render: (p) => <span>{p.target}</span> },
  ];

  const sections: FormSectionConfig[] = [
    {
      id: 'section-identity',
      title: 'Identity & Role',
      description: 'Name, who can use the template, and the agent role.',
      hasError: showValidation && Boolean(errors.name || errors.namespace || errors.scope),
      render: () => (
        <div className="space-y-4">
          {!isEdit && isAllNamespaces && namespaces.length > 0 && (
            <div>
              <label htmlFor="namespace" className={labelClass}>
                Namespace
              </label>
              <Select
                id="namespace"
                value={selectedNamespace}
                onChange={(v) => {
                  setSelectedNamespace(v);
                  setSelectedTeam('');
                }}
                options={namespaces.map((ns) => ({ value: ns, label: ns }))}
                placeholder="Select namespace..."
                required
              />
              {showValidation && errors.namespace && (
                <p className="mt-1 text-xs text-red-600 dark:text-red-400">{errors.namespace}</p>
              )}
            </div>
          )}

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div>
              <label htmlFor="name" className={labelClass}>
                Name
              </label>
              {isEdit ? (
                <>
                  <input
                    type="text"
                    id="name"
                    value={name}
                    readOnly
                    disabled
                    className={readOnlyClass}
                  />
                  <p className="mt-1 text-xs text-stone-400">
                    Immutable after creation.
                  </p>
                </>
              ) : (
                <>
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
                    placeholder="my-template"
                    className={inputClass}
                  />
                  {showValidation && errors.name && (
                    <p className="mt-1 text-xs text-red-600 dark:text-red-400">{errors.name}</p>
                  )}
                </>
              )}
            </div>

            <div className="space-y-2">
              <label htmlFor="template-scope" className={labelClass}>
                Can Be Used By
              </label>
              <Select
                id="template-scope"
                value={scope}
                onChange={(v) => setScope(v as 'all' | 'team' | 'project')}
                options={[
                  { value: 'all', label: 'Every Agent of the Namespace' },
                  { value: 'team', label: 'One Team' },
                  { value: 'project', label: 'One Project' },
                ]}
                aria-label="Can be used by"
              />
              {scope === 'team' && (
                <Select
                  id="template-team"
                  value={selectedTeam}
                  onChange={setSelectedTeam}
                  options={teamOptions}
                  placeholder={teamsLoading ? 'Loading teams...' : 'Select team...'}
                  aria-label="Select team"
                />
              )}
              {scope === 'project' && (
                <ReferencePicker
                  kind="project"
                  namespace={effectiveNamespace}
                  value={selectedProject}
                  onChange={setSelectedProject}
                />
              )}
              {scope === 'team' && noTeamsInNamespace && (
                <p data-testid="template-team-empty" className="text-xs text-stone-500">
                  No teams in {effectiveNamespace} yet.{' '}
                  <Link to={createTeamUrl} className="underline font-medium text-primary-600">
                    Create Team
                  </Link>
                </p>
              )}
              {scope === 'team' && isEdit && teamMissing && (
                <p data-testid="template-team-missing-warning" className="text-xs text-amber-700">
                  Team &ldquo;{selectedTeam.trim()}&rdquo; does not exist in namespace &ldquo;{effectiveNamespace}&rdquo;.
                </p>
              )}
              {showValidation && errors.scope && (
                <p data-testid="template-scope-error" className="text-xs text-red-600">
                  {errors.scope}
                </p>
              )}
            </div>

            <div>
              <label htmlFor="role" className={labelClass}>
                Role
              </label>
              <Select
                id="role"
                value={role}
                onChange={(v) => {
                  const nextRole = v as 'worker' | 'orchestrator';
                  setRole(nextRole);
                  if (nextRole === 'orchestrator') {
                    setDefaultModel('');
                    setMaxParallel('');
                  }
                }}
                options={[
                  { value: 'worker', label: 'worker' },
                  { value: 'orchestrator', label: 'orchestrator' },
                ]}
              />
            </div>

            <div>
              <label htmlFor="engine" className={labelClass}>
                Default AI Engine
              </label>
              <Select
                id="engine"
                value={engine}
                onChange={(v) => setEngine(v as 'opencode' | 'antigravity' | 'claude-code')}
                options={['opencode', 'antigravity', 'claude-code'].map((id) => ({
                  value: id,
                  label: engineDisplayName(id),
                }))}
              />
            </div>
          </div>
          <EngineTermsFields
            engine={engine}
            value={{ accepted: termsAccepted, dataSharing }}
            onChange={(next) => {
              setTermsAccepted(next.accepted);
              setDataSharing(next.dataSharing);
            }}
            idPrefix="template-engine-terms"
          />
        </div>
      ),
    },
    {
      id: 'section-runtime',
      title: 'Resources and Runtime',
      description: 'Workspace directory, container image, entrypoint, and image pull secrets.',
      hasError: showValidation && Boolean(errors.workspaceDir),
      render: () => (
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div>
              <label htmlFor="workspaceDir" className={labelClass}>
                Workspace Directory
              </label>
              <input
                type="text"
                id="workspaceDir"
                value={workspaceDir}
                onChange={(e) => setWorkspaceDir(e.target.value)}
                placeholder="/workspace"
                className={monoInputClass}
              />
              {showValidation && errors.workspaceDir && (
                <p className="mt-1 text-xs text-red-600 dark:text-red-400">{errors.workspaceDir}</p>
              )}
            </div>

            <div>
              <label htmlFor="kubeadpImage" className={labelClass}>
                Kubeadp Image
              </label>
              <input
                type="text"
                id="kubeadpImage"
                value={kubeadpImage}
                onChange={(e) => setKubeadpImage(e.target.value)}
                placeholder="Default operator release image"
                className={monoInputClass}
              />
            </div>
          </div>

          <div>
            <label htmlFor="imagePullSecrets" className={labelClass}>
              Image Pull Secrets
            </label>
            <ListEditor
              values={imagePullSecrets}
              onChange={setImagePullSecrets}
              placeholder="Secret name for pulling the container image..."
              addLabel="Add Secret"
            />
          </div>
        </div>
      ),
    },
    {
      id: 'section-storage',
      title: 'Storage',
      description: 'Persistent volumes for sessions and the workspace.',
      render: () => (
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div>
              <label htmlFor="storage-sessions-size" className={labelClass}>
                Session Volume Size
              </label>
              <input
                type="text"
                id="storage-sessions-size"
                value={sessionsSize}
                onChange={(e) => setSessionsSize(e.target.value)}
                placeholder="1Gi"
                className={monoInputClass}
              />
            </div>
            <div>
              <label htmlFor="storage-sessions-class" className={labelClass}>
                Session Storage Class
              </label>
              <input
                type="text"
                id="storage-sessions-class"
                value={sessionsStorageClass}
                onChange={(e) => setSessionsStorageClass(e.target.value)}
                placeholder="Cluster default"
                className={monoInputClass}
              />
            </div>
            <div>
              <label htmlFor="storage-workspace-size" className={labelClass}>
                Workspace Volume Size
              </label>
              <input
                type="text"
                id="storage-workspace-size"
                value={workspaceSize}
                onChange={(e) => setWorkspaceSize(e.target.value)}
                placeholder="10Gi"
                className={monoInputClass}
              />
            </div>
            <div>
              <label htmlFor="storage-workspace-class" className={labelClass}>
                Workspace Storage Class
              </label>
              <input
                type="text"
                id="storage-workspace-class"
                value={workspaceStorageClass}
                onChange={(e) => setWorkspaceStorageClass(e.target.value)}
                placeholder="Cluster default"
                className={monoInputClass}
              />
            </div>
          </div>
          <div>
            <label htmlFor="storage-deletion-policy" className={labelClass}>
              Delete Volumes When Agent Is Removed
            </label>
            <Select
              id="storage-deletion-policy"
              value={deletionPolicy}
              onChange={(v) => setDeletionPolicy(v as DeletionPolicy | '')}
              options={[
                { value: '', label: 'Default' },
                { value: 'Delete', label: 'Delete the volumes' },
                { value: 'Retain', label: 'Keep the volumes' },
              ]}
            />
          </div>
        </div>
      ),
    },
    {
      id: 'section-contexts',
      title: 'Contexts',
      description: 'Inline sources injected into the agent context.',
      render: () => (
        <ContextsEditor
          items={contexts}
          onChange={setContexts}
        />
      ),
    },
    {
      id: 'section-skills-plugins',
      title: 'Skills & Plugins',
      description: 'Extra skills from Git repositories and OpenCode plugins.',
      render: () => (
        <div className="space-y-5">
          <div>
            <label className={labelClass}>Skills</label>
            <ItemEditorTable<SkillRow>
              columns={skillColumns}
              items={skills}
              onChange={setSkills}
              createDraft={() => ({
                name: '',
                repository: '',
                ref: '',
                path: '',
                depth: '',
                recurseSubmodules: false,
                secretRefName: '',
              })}
              validateDraft={(s) => {
                const errs: string[] = [];
                if (!s.name.trim()) errs.push('Skill name is required.');
                if (!s.repository.trim()) errs.push('Repository URL is required.');
                return errs;
              }}
              addLabel="Add Skill"
              itemLabel="skill"
              renderEditor={(draft, setDraft) => (
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  <div>
                    <label htmlFor="skill-editor-name" className={labelClass}>Name</label>
                    <input
                      type="text"
                      id="skill-editor-name"
                      value={draft.name}
                      onChange={(e) => setDraft({ ...draft, name: e.target.value })}
                      className={inputClass}
                    />
                  </div>
                  <div>
                    <label htmlFor="skill-editor-repository" className={labelClass}>Repository</label>
                    <input
                      type="text"
                      id="skill-editor-repository"
                      value={draft.repository}
                      onChange={(e) => setDraft({ ...draft, repository: e.target.value })}
                      placeholder="https://github.com/org/skills.git"
                      className={monoInputClass}
                    />
                  </div>
                  <div>
                    <label htmlFor="skill-editor-ref" className={labelClass}>Ref</label>
                    <input
                      type="text"
                      id="skill-editor-ref"
                      value={draft.ref}
                      onChange={(e) => setDraft({ ...draft, ref: e.target.value })}
                      placeholder="Branch or tag"
                      className={monoInputClass}
                    />
                  </div>
                  <div>
                    <label htmlFor="skill-editor-path" className={labelClass}>Path</label>
                    <input
                      type="text"
                      id="skill-editor-path"
                      value={draft.path}
                      onChange={(e) => setDraft({ ...draft, path: e.target.value })}
                      placeholder="Subdirectory path"
                      className={monoInputClass}
                    />
                  </div>
                  <div>
                    <label htmlFor="skill-editor-depth" className={labelClass}>Clone Depth</label>
                    <input
                      type="number"
                      id="skill-editor-depth"
                      min={1}
                      value={draft.depth ?? ''}
                      onChange={(e) => setDraft({ ...draft, depth: e.target.value })}
                      placeholder="Full clone"
                      className={inputClass}
                    />
                  </div>
                  <div className="flex items-end pb-2">
                    <Checkbox
                      id={`skill-recurse-${draft.name}`}
                      checked={draft.recurseSubmodules}
                      onChange={(v) => setDraft({ ...draft, recurseSubmodules: v })}
                      label="Recurse submodules"
                    />
                  </div>
                  <div className="sm:col-span-2">
                    <label htmlFor="skill-editor-secret" className={labelClass}>Git Secret</label>
                    <input
                      type="text"
                      id="skill-editor-secret"
                      value={draft.secretRefName ?? ''}
                      onChange={(e) => setDraft({ ...draft, secretRefName: e.target.value })}
                      placeholder="Secret name for private repositories"
                      className={monoInputClass}
                    />
                  </div>
                </div>
              )}
            />
          </div>

          <div>
            <label className={labelClass}>Plugins</label>
            <ItemEditorTable<PluginRow>
              columns={pluginColumns}
              items={plugins}
              onChange={setPlugins}
              createDraft={() => ({
                name: '',
                target: 'server',
                options: '',
              })}
              validateDraft={(p) => {
                const errs: string[] = [];
                if (!p.name.trim()) errs.push('Package name is required.');
                if ((p.options ?? '').trim()) {
                  try {
                    const parsed = JSON.parse(p.options!);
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
                  <div>
                    <label htmlFor="plugin-editor-name" className={labelClass}>Package</label>
                    <input
                      type="text"
                      id="plugin-editor-name"
                      value={draft.name}
                      onChange={(e) => setDraft({ ...draft, name: e.target.value })}
                      placeholder="npm package specifier"
                      className={monoInputClass}
                    />
                  </div>
                  <div>
                    <label htmlFor="plugin-editor-target" className={labelClass}>Target</label>
                    <Select
                      id="plugin-editor-target"
                      value={draft.target}
                      onChange={(v) => setDraft({ ...draft, target: v as 'server' | 'tui' })}
                      options={[
                        { value: 'server', label: 'Server' },
                        { value: 'tui', label: 'TUI' },
                      ]}
                    />
                  </div>
                  <div className="sm:col-span-2">
                    <label htmlFor="plugin-editor-options" className={labelClass}>Options (JSON)</label>
                    <textarea
                      id="plugin-editor-options"
                      rows={3}
                      value={draft.options ?? ''}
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
      description: 'Model Context Protocol servers attached to agents of this type.',
      render: () => (
        <div className="space-y-4">
          <div>
            <label className={labelClass}>MCP Servers</label>
            <ItemEditorTable<MCPServerRow>
              items={mcpServers}
              onChange={setMcpServers}
              columns={[
                {
                  key: 'name',
                  header: 'Name',
                  render: (m) => <span className="font-mono">{m.name}</span>,
                },
                {
                  key: 'pkg',
                  header: 'Package',
                  render: (m) => <span className="font-mono">{m.pkg}</span>,
                },
              ]}
              createDraft={() => ({ name: '', pkg: '', args: '', env: '' })}
              validateDraft={(d: MCPServerRow) => {
                const errs: string[] = [];
                if (!d.name.trim()) errs.push('Name is required.');
                else if (!/^[a-zA-Z0-9][a-zA-Z0-9_-]*$/.test(d.name.trim()) || d.name.trim().length > 63)
                  errs.push('Name must be 1-63 characters: letters, digits, - and _.');
                if (!d.pkg.trim()) errs.push('Package is required.');
                if ((d.env ?? '').trim()) {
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
                    <label htmlFor="mcp-name" className={labelClass}>Name</label>
                    <input
                      id="mcp-name"
                      type="text"
                      value={draft.name}
                      onChange={(e) => setDraft({ ...draft, name: e.target.value })}
                      placeholder="my-server"
                      className={monoInputClass}
                    />
                  </div>
                  <div>
                    <label htmlFor="mcp-package" className={labelClass}>Package</label>
                    <input
                      id="mcp-package"
                      type="text"
                      value={draft.pkg}
                      onChange={(e) => setDraft({ ...draft, pkg: e.target.value })}
                      placeholder="npm package specifier"
                      className={monoInputClass}
                    />
                  </div>
                  <div className="sm:col-span-2">
                    <label htmlFor="mcp-args" className={labelClass}>Arguments</label>
                    <input
                      id="mcp-args"
                      type="text"
                      value={draft.args}
                      onChange={(e) => setDraft({ ...draft, args: e.target.value })}
                      placeholder="comma-separated, e.g. --port=8080, --verbose"
                      className={monoInputClass}
                    />
                  </div>
                  <div className="sm:col-span-2">
                    <label htmlFor="mcp-env" className={labelClass}>Env (JSON)</label>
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
      id: 'section-credentials',
      title: 'Credentials',
      description: 'Secrets exposed to agents as environment variables or mounted files.',
      render: () => (
        <ItemEditorTable<CredentialRow>
          columns={credentialColumns}
          items={credentials}
          onChange={setCredentials}
          createDraft={() => ({
            name: '',
            secretRef: { name: '', key: '' },
            env: '',
            mountPath: '',
            fileMode: '',
          })}
          validateDraft={(c) => {
            const errs: string[] = [];
            if (!c.name.trim()) errs.push('Credential name is required.');
            if (!c.secretRef.name.trim()) errs.push('Secret name is required.');
            if (c.env?.trim() && !c.secretRef.key?.trim())
              errs.push('An environment variable needs the key of the Secret.');
            return errs;
          }}
          addLabel="Add Credential"
          itemLabel="credential"
          renderEditor={(draft, setDraft) => (
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <div>
                <label htmlFor="cred-editor-name" className={labelClass}>Name</label>
                <input
                  type="text"
                  id="cred-editor-name"
                  value={draft.name}
                  onChange={(e) => setDraft({ ...draft, name: e.target.value })}
                  className={inputClass}
                />
              </div>
              <div>
                <label htmlFor="cred-editor-secret" className={labelClass}>Secret Name</label>
                <input
                  type="text"
                  id="cred-editor-secret"
                  value={draft.secretRef.name}
                  onChange={(e) => setDraft({ ...draft, secretRef: { ...draft.secretRef, name: e.target.value } })}
                  className={monoInputClass}
                />
              </div>
              <div>
                <label htmlFor="cred-editor-key" className={labelClass}>Secret Key</label>
                <input
                  type="text"
                  id="cred-editor-key"
                  value={draft.secretRef.key ?? ''}
                  onChange={(e) => setDraft({ ...draft, secretRef: { ...draft.secretRef, key: e.target.value } })}
                  placeholder="Key in the Secret (all keys when empty)"
                  className={monoInputClass}
                />
              </div>
              <div>
                <label htmlFor="cred-editor-env" className={labelClass}>Environment Variable</label>
                <input
                  type="text"
                  id="cred-editor-env"
                  value={draft.env ?? ''}
                  onChange={(e) => setDraft({ ...draft, env: e.target.value })}
                  placeholder="Environment variable (optional)"
                  className={monoInputClass}
                />
              </div>
              <div>
                <label htmlFor="cred-editor-mount" className={labelClass}>Mount Path</label>
                <input
                  type="text"
                  id="cred-editor-mount"
                  value={draft.mountPath ?? ''}
                  onChange={(e) => setDraft({ ...draft, mountPath: e.target.value })}
                  placeholder="Mount path (optional)"
                  className={monoInputClass}
                />
              </div>
              <div>
                <label htmlFor="cred-editor-filemode" className={labelClass}>File Mode</label>
                <input
                  type="text"
                  id="cred-editor-filemode"
                  value={draft.fileMode ?? ''}
                  onChange={(e) => setDraft({ ...draft, fileMode: e.target.value })}
                  placeholder="File mode, e.g. 0440 (optional)"
                  className={monoInputClass}
                />
              </div>
            </div>
          )}
        />
      ),
    },
    {
      id: 'section-network-ports',
      title: 'Network and Ports',
      description: 'Web terminal, proxies, CA bundle, and extra container ports.',
      render: () => (
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
            <div className="flex items-end pb-2">
              <Checkbox
                id="agent-web-terminal"
                checked={webTerminalEnabled}
                onChange={setWebTerminalEnabled}
                label="Enable Web Terminal"
              />
            </div>
            <div>
              <label htmlFor="agent-web-terminal-port" className={labelClass}>
                Web Terminal Port
              </label>
              <input
                type="number"
                id="agent-web-terminal-port"
                min={1}
                max={65535}
                value={webTerminalPort}
                onChange={(e) => setWebTerminalPort(e.target.value)}
                disabled={!webTerminalEnabled}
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
                type="text"
                id="agent-http-proxy"
                value={httpProxy}
                onChange={(e) => setHttpProxy(e.target.value)}
                placeholder="http://proxy.example.com:8080"
                className={monoInputClass}
              />
            </div>
            <div>
              <label htmlFor="agent-https-proxy" className={labelClass}>
                HTTPS Proxy
              </label>
              <input
                type="text"
                id="agent-https-proxy"
                value={httpsProxy}
                onChange={(e) => setHttpsProxy(e.target.value)}
                placeholder="http://proxy.example.com:8080"
                className={monoInputClass}
              />
            </div>
            <div>
              <label htmlFor="agent-no-proxy" className={labelClass}>
                No Proxy
              </label>
              <input
                type="text"
                id="agent-no-proxy"
                value={noProxy}
                onChange={(e) => setNoProxy(e.target.value)}
                placeholder="localhost,127.0.0.1"
                className={monoInputClass}
              />
            </div>
          </div>

          <div>
            <label htmlFor="ca-bundle" className={labelClass}>
              CA Bundle
            </label>
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
              <Select
                id="ca-bundle"
                value={caBundleKind}
                onChange={(v) => setCaBundleKind(v as 'configMapRef' | 'secretRef')}
                options={[
                  { value: 'configMapRef', label: 'ConfigMap' },
                  { value: 'secretRef', label: 'Secret' },
                ]}
                aria-label="CA Bundle Source"
              />
              <input
                type="text"
                id="agent-ca-bundle"
                value={caBundleName}
                onChange={(e) => setCaBundleName(e.target.value)}
                placeholder="Name of the ConfigMap or Secret"
                className={monoInputClass}
              />
              <input
                type="text"
                aria-label="CA Bundle Key"
                value={caBundleKey}
                onChange={(e) => setCaBundleKey(e.target.value)}
                placeholder={caBundleKind === 'secretRef' ? 'ca.crt' : 'ca-bundle.crt'}
                className={monoInputClass}
              />
            </div>
          </div>

          <div>
            <label className={labelClass}>Extra Ports</label>
            <ItemEditorTable<ExtraPortRow>
              columns={[
                { key: 'name', header: 'Name', render: (p) => <span className="font-mono">{p.name}</span> },
                { key: 'port', header: 'Port', render: (p) => <span>{p.port}</span> },
                { key: 'protocol', header: 'Protocol', render: (p) => <span>{p.protocol}</span> },
              ]}
              items={extraPorts}
              onChange={setExtraPorts}
              createDraft={() => ({ name: '', port: '', protocol: 'TCP' })}
              validateDraft={(p) => {
                const errs: string[] = [];
                if (!p.name.trim()) errs.push('Name is required.');
                if (!p.port.trim() || Number(p.port) <= 0) errs.push('Port must be a positive number.');
                return errs;
              }}
              addLabel="Add Port"
              itemLabel="port"
              renderEditor={(draft, setDraft) => (
                <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                  <div>
                    <label htmlFor="extraport-name" className={labelClass}>Name</label>
                    <input
                      type="text"
                      id="extraport-name"
                      value={draft.name}
                      onChange={(e) => setDraft({ ...draft, name: e.target.value })}
                      className={inputClass}
                    />
                  </div>
                  <div>
                    <label htmlFor="extraport-port" className={labelClass}>Port</label>
                    <input
                      type="number"
                      id="extraport-port"
                      min={1}
                      max={65535}
                      value={draft.port}
                      onChange={(e) => setDraft({ ...draft, port: e.target.value })}
                      placeholder="3000"
                      className={inputClass}
                    />
                  </div>
                  <div>
                    <label htmlFor="extraport-protocol" className={labelClass}>Protocol</label>
                    <Select
                      id="extraport-protocol"
                      value={draft.protocol}
                      onChange={(v) => setDraft({ ...draft, protocol: v })}
                      options={[
                        { value: 'TCP', label: 'TCP' },
                        { value: 'UDP', label: 'UDP' },
                      ]}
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
      description: 'Limits on how many jobs each agent can start.',
      hasError: showValidation && Boolean(errors.quota),
      render: () => (
        <div className="space-y-2">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div>
              <label htmlFor="quota-max-starts" className={labelClass}>
                Max Job Starts
              </label>
              <input
                type="number"
                id="quota-max-starts"
                min={1}
                value={maxJobStarts}
                onChange={(e) => setMaxJobStarts(e.target.value)}
                placeholder="e.g. 10"
                className={inputClass}
              />
            </div>
            <div>
              <label htmlFor="quota-window-seconds" className={labelClass}>
                Window Seconds
              </label>
              <input
                type="number"
                id="quota-window-seconds"
                min={60}
                max={86400}
                value={windowSeconds}
                onChange={(e) => setWindowSeconds(e.target.value)}
                placeholder="e.g. 3600"
                className={inputClass}
              />
            </div>
          </div>
          {showValidation && errors.quota && (
            <p className="text-xs text-red-600 dark:text-red-400">{errors.quota}</p>
          )}
          <div className="pt-2">
            <p className="block text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider mb-1">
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
      id: 'section-worker',
      title: 'Worker & Concurrency',
      description: 'Default model and concurrency limits for worker Agents.',
      hidden: role === 'orchestrator',
      render: () => (
        <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
          <div>
            <label htmlFor="defaultModel" className={labelClass}>
              Default Model
            </label>
            <input
              type="text"
              id="defaultModel"
              value={defaultModel}
              onChange={(e) => setDefaultModel(e.target.value)}
              placeholder="e.g. claude-sonnet-4-5"
              className={monoInputClass}
            />
          </div>
          <div>
            <label htmlFor="maxParallel" className={labelClass}>
              Max Parallel
            </label>
            <input
              type="number"
              id="maxParallel"
              min={1}
              value={maxParallel}
              onChange={(e) => setMaxParallel(e.target.value)}
              placeholder="Default"
              className={inputClass}
            />
          </div>
          <div>
            <label htmlFor="maxConcurrentJobs" className={labelClass}>
              Max Concurrent Jobs
            </label>
            <input
              type="number"
              id="maxConcurrentJobs"
              min={1}
              value={maxConcurrentJobs}
              onChange={(e) => setMaxConcurrentJobs(e.target.value)}
              placeholder="Default"
              className={inputClass}
            />
          </div>
          <div>
            <label htmlFor="updateMaxWait" className={labelClass}>
              Longest Wait Before an Update
            </label>
            <input
              type="text"
              id="updateMaxWait"
              value={maxWait}
              onChange={(e) => setMaxWait(e.target.value)}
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
      description:
        'Engine config reference, worker or orchestrator tuning, and inline config.',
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
                onChange={(v) => setConfigRefKind(v as 'configMapRef' | 'secretRef')}
                options={[
                  { value: 'configMapRef', label: 'Config Map' },
                  { value: 'secretRef', label: 'Secret' },
                ]}
              />
              <p className="mt-1 text-xs text-stone-500">
                Load the engine config from a ConfigMap or Secret instead of inline JSON.
              </p>
            </div>
          </div>
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div>
              <label htmlFor="advanced-config-ref-name" className={labelClass}>
                Reference Name
              </label>
              <input
                type="text"
                id="advanced-config-ref-name"
                value={configRefName}
                onChange={(e) => setConfigRefName(e.target.value)}
                className={monoInputClass}
              />
            </div>
            <div>
              <label htmlFor="advanced-config-ref-key" className={labelClass}>
                Key
              </label>
              <input
                type="text"
                id="advanced-config-ref-key"
                value={configRefKey}
                onChange={(e) => setConfigRefKey(e.target.value)}
                className={monoInputClass}
              />
            </div>
          </div>

          <div className="pt-3 border-t border-stone-100">
            {isWorker ? (
              <AdvancedWorkerFields value={advWorker} onChange={setAdvWorker} />
            ) : (
              <AdvancedOrchestratorFields value={advOrchestrator} onChange={setAdvOrchestrator} />
            )}
          </div>

          {isWorker && (
            <div className="pt-3 border-t border-stone-100">
              <p className={labelClass}>Worker Tuning</p>
              <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
                <div>
                  <label htmlFor="worker-gc-max-age" className={labelClass}>
                    GC Max Age Days
                  </label>
                  <input
                    type="number"
                    id="worker-gc-max-age"
                    min={1}
                    value={gcMaxAgeDays}
                    onChange={(e) => setGcMaxAgeDays(e.target.value)}
                    placeholder="Default"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label htmlFor="worker-stall-minutes" className={labelClass}>
                    Stall Minutes
                  </label>
                  <input
                    type="number"
                    id="worker-stall-minutes"
                    min={1}
                    value={stallMinutes}
                    onChange={(e) => setStallMinutes(e.target.value)}
                    placeholder="Default"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label htmlFor="worker-default-effort" className={labelClass}>
                    Default Effort
                  </label>
                  <input
                    type="text"
                    id="worker-default-effort"
                    value={defaultEffort}
                    onChange={(e) => setDefaultEffort(e.target.value)}
                    placeholder="Default"
                    className={monoInputClass}
                  />
                </div>
                <div>
                  <label htmlFor="worker-default-base-branch" className={labelClass}>
                    Default Base Branch
                  </label>
                  <input
                    type="text"
                    id="worker-default-base-branch"
                    value={defaultBaseBranch}
                    onChange={(e) => setDefaultBaseBranch(e.target.value)}
                    placeholder="Default"
                    className={monoInputClass}
                  />
                </div>
                <div>
                  <label htmlFor="worker-max-runtime" className={labelClass}>
                    Max Runtime
                  </label>
                  <input
                    type="text"
                    id="worker-max-runtime"
                    value={maxRuntime}
                    onChange={(e) => setMaxRuntime(e.target.value)}
                    placeholder="e.g. 30m (default)"
                    className={monoInputClass}
                  />
                </div>
              </div>
              <div className="mt-4 grid grid-cols-1 sm:grid-cols-2 gap-4">
                <div>
                  <label htmlFor="worker-sandbox-ro" className={labelClass}>
                    Sandbox Read-Only Paths
                  </label>
                  <ListEditor
                    values={sandboxROPaths}
                    onChange={setSandboxROPaths}
                    placeholder="Path mounted read-only in the job sandbox..."
                    addLabel="Add Path"
                  />
                </div>
                <div>
                  <label htmlFor="worker-sandbox-env" className={labelClass}>
                    Sandbox Allowed Environment
                  </label>
                  <ListEditor
                    values={sandboxEnvAllow}
                    onChange={setSandboxEnvAllow}
                    placeholder="Environment variable allowed in the sandbox..."
                    addLabel="Add Variable"
                  />
                </div>
              </div>
            </div>
          )}

          {!isWorker && (
            <div className="pt-3 border-t border-stone-100">
              <p className={labelClass}>Orchestrator Tuning</p>
              <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
                <div>
                  <label htmlFor="orch-preview-start" className={labelClass}>
                    Preview Port Start
                  </label>
                  <input
                    type="number"
                    id="orch-preview-start"
                    min={1}
                    max={65535}
                    value={previewPortStart}
                    onChange={(e) => setPreviewPortStart(e.target.value)}
                    placeholder="Default"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label htmlFor="orch-preview-end" className={labelClass}>
                    Preview Port End
                  </label>
                  <input
                    type="number"
                    id="orch-preview-end"
                    min={1}
                    max={65535}
                    value={previewPortEnd}
                    onChange={(e) => setPreviewPortEnd(e.target.value)}
                    placeholder="Default"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label htmlFor="orch-a2a-labels" className={labelClass}>
                    A2A Labels
                  </label>
                  <ListEditor
                    values={a2aLabels}
                    onChange={setA2aLabels}
                    placeholder="key=value"
                    addLabel="Add Label"
                  />
                </div>
              </div>
            </div>
          )}

          <div className="pt-3 border-t border-stone-100">
            <label htmlFor="agent-config-json" className={labelClass}>
              Inline Config
            </label>
            <textarea
              id="agent-config-json"
              rows={5}
              value={configJson}
              onChange={(e) => setConfigJson(e.target.value)}
              placeholder='{"model": "opencode/big-pickle"}'
              className={monoInputClass}
            />
            {showValidation && errors.config && (
              <p className="mt-1 text-xs text-red-600 dark:text-red-400">{errors.config}</p>
            )}
          </div>
        </div>
      ),
    },
    {
      id: 'section-pod-spec',
      title: 'Pod Settings',
      description: 'Compute resources, environment variables, volumes, scheduling, and advanced pod overrides.',
      hasError: showValidation && Boolean(errors.podSpec),
      render: () => (
        <PodSpecEditor
          value={podSpec}
          onChange={setPodSpec}
          namespace={effectiveNamespace}
          schemaKind="AgentTemplate"
          onInvalidYamlChange={setInvalidYaml}
        />
      ),
    },
  ];

  const breadcrumbs = isEdit && initial
    ? [
        { label: 'Agent Templates', to: '/templates' },
        { label: initial.namespace, isNamespace: true },
        { label: initial.name, to: `/templates/${initial.namespace}/${initial.name}` },
        { label: 'Edit' },
      ]
    : [
        { label: 'Agent Templates', to: '/templates' },
        { label: 'New Agent Template' },
      ];

  return (
    <FormShell
      kind="agenttemplate"
      mode={mode}
      title={isEdit && initial ? `Edit ${initial.name}` : 'New Agent Template'}
      subtitle={
        isEdit
          ? 'Update reusable base configuration for Agents'
          : 'Create a reusable base configuration for Agents'
      }
      breadcrumbs={breadcrumbs}
      sections={sections}
      onSubmit={handleSubmit}
      onCancel={onCancel}
      submitLabel={isEdit ? 'Save Changes' : 'Create Template'}
      isSubmitting={mutation.isPending}
      isDirty={isDirty}
      changes={changes}
      validationSummary={validationSummary}
    />
  );
}
