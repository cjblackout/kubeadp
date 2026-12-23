import React, { useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, {
  AgentTemplate,
  AgentTemplateSpecInput,
  engineDisplayName,
} from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import FormShell, { FormSectionConfig } from './FormShell';
import Select from './Select';
import ListEditor from './ListEditor';
import ReferencePicker from './ReferencePicker';
import RegistryAssemblerBanner from './RegistryAssemblerBanner';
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
  'block text-[11px] font-display font-medium text-stone-500 dark:text-stone-400 uppercase tracking-wider mb-1.5';
const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-900 shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 dark:text-stone-200 placeholder:text-stone-400';
const monoInputClass = `${inputClass} font-mono placeholder:font-body`;
const readOnlyClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 dark:border-stone-700 bg-stone-50 dark:bg-stone-800/60 text-sm text-stone-500 dark:text-stone-400 font-mono cursor-not-allowed';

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
  const [workspaceDir, setWorkspaceDir] = useState(stored.workspaceDir || '');
  const [kubeadpImage, setKubeadpImage] = useState(stored.kubeadpImage || '');
  const [command, setCommand] = useState<string[]>(stored.command || []);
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
  const [invalidYaml, setInvalidYaml] = useState<InvalidYaml>({});
  const [maxWait, setMaxWait] = useState(stored.updatePolicy?.maxWait ?? '');
  const [showValidation, setShowValidation] = useState(false);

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

  const buildSpec = (): AgentTemplateSpecInput => ({
    role,
    engine: engine || undefined,
    workspaceDir: text(workspaceDir),
    teamRef: scope === 'team' ? { name: selectedTeam } : undefined,
    projectRef: scope === 'project' ? { name: selectedProject } : undefined,
    kubeadpImage: text(kubeadpImage),
    command: list(command),
    maxConcurrentJobs: number(maxConcurrentJobs),
    worker:
      role === 'worker'
        ? filled({
            ...stored.worker,
            defaultModel: text(defaultModel),
            maxParallel: number(maxParallel),
          })
        : undefined,
    updatePolicy: text(maxWait) ? { maxWait: maxWait.trim() } : undefined,
    podSpec,
  });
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
    if (scope === 'team' && !selectedTeam.trim()) e.scope = 'Select the team the template is for.';
    if (scope === 'team' && !isEdit && teamMissing) {
      e.scope = `Team "${selectedTeam.trim()}" does not exist in namespace "${effectiveNamespace}".`;
    }
    if (scope === 'project' && !selectedProject.trim()) e.scope = 'Select the project the template is for.';
    if (workspaceDir && !workspaceDir.startsWith('/')) {
      e.workspaceDir = 'Workspace directory must be an absolute path starting with /';
    }
    const podError = invalidYamlError(invalidYaml);
    if (podError) e.podSpec = podError;
    return e;
  }, [invalidYaml, isEdit, selectedNamespace, name, scope, selectedTeam, selectedProject, teamMissing, effectiveNamespace, workspaceDir]);

  const changes = useMemo(() => {
    if (!isEdit || !initial) return [];
    const list: string[] = [];
    const next = {
      teamRef: scope === 'team' ? { name: selectedTeam } : undefined,
      projectRef: scope === 'project' ? { name: selectedProject } : undefined,
    };
    if (templateScope(stored) !== templateScope(next)) {
      list.push(`Can be used by: ${templateScope(stored)} -> ${templateScope(next)}`);
    }
    if ((stored.role || 'worker') !== role) {
      list.push(`role: ${stored.role || 'worker'} -> ${role}`);
    }
    if ((stored.engine || 'opencode') !== engine) {
      list.push(`engine: ${stored.engine || 'opencode'} -> ${engine}`);
    }
    if ((stored.workspaceDir || '') !== workspaceDir) {
      list.push(`workspaceDir: ${stored.workspaceDir || ''} -> ${workspaceDir}`);
    }
    if ((stored.kubeadpImage || '') !== kubeadpImage) {
      list.push(`kubeadpImage: ${stored.kubeadpImage || '(default)'} -> ${kubeadpImage || '(default)'}`);
    }
    if (JSON.stringify(stored.command || []) !== JSON.stringify(command)) {
      list.push(`command: ${(stored.command || []).length} -> ${command.length} args`);
    }
    if ((stored.worker?.defaultModel || '') !== defaultModel) {
      list.push(`worker.defaultModel: ${stored.worker?.defaultModel || '(none)'} -> ${defaultModel || '(none)'}`);
    }
    const initParallel = stored.worker?.maxParallel != null ? String(stored.worker.maxParallel) : '';
    if (initParallel !== maxParallel) {
      list.push(`worker.maxParallel: ${initParallel || '(default)'} -> ${maxParallel || '(default)'}`);
    }
    const initMaxJobs = stored.maxConcurrentJobs != null ? String(stored.maxConcurrentJobs) : '';
    if (initMaxJobs !== maxConcurrentJobs) {
      list.push(`maxConcurrentJobs: ${initMaxJobs || '(default)'} -> ${maxConcurrentJobs || '(default)'}`);
    }
    list.push(...diffPodSpec(stored.podSpec, podSpec));
    return list;
  }, [
    isEdit,
    initial,
    scope,
    selectedTeam,
    selectedProject,
    role,
    engine,
    workspaceDir,
    kubeadpImage,
    command,
    defaultModel,
    maxParallel,
    maxConcurrentJobs,
    podSpec,
  ]);

  const isDirty = isEdit ? changes.length > 0 : Boolean(name || defaultModel || kubeadpImage || podSpec);

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    if (Object.keys(errors).length > 0) return;

    mutation.mutate(buildSpec());
  };

  const validationSummary = showValidation ? Object.values(errors) : [];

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
                  <p className="mt-1 text-xs text-stone-400 dark:text-stone-500">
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
        </div>
      ),
    },
    {
      id: 'section-runtime',
      title: 'Resources and Runtime',
      description: 'Workspace directory, service account, container images, and entrypoint.',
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
            <span className={labelClass}>Command</span>
            <ListEditor
              variant="simple"
              values={command}
              onChange={setCommand}
              placeholder="Add command argument..."
              addLabel="Add Argument"
            />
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
      id: 'section-pod-spec',
      title: 'Pod Settings',
      description: 'Compute resources, environment variables, volumes, scheduling, and advanced pod overrides.',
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
      banner={!isEdit ? <RegistryAssemblerBanner outputKind="template" /> : undefined}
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
