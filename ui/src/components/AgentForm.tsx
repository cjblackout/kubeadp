import React, { useEffect, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, { engineDisplayName, type Agent, type AgentHost, type AgentSpecInput } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { specChanges, specPatch, text } from '../forms/spec';
import { namedRef } from '../forms/specFields';
import { linkClass, inputClass, invalidClass, labelClass, monoInputClass } from '../lib/formStyles';
import { templateMismatch, templateScope } from '../utils/templates';
import {
  AGENT_SETTINGS_FIELDS,
  TOOLS_GROUP,
  WORK_GROUP,
  agentSettingSections,
  agentSettings,
  agentSettingsErrors,
  agentSettingsToSpec,
} from './AgentSettings';
import type { BreadcrumbItem } from './Breadcrumbs';
import Checkbox from './Checkbox';
import { EngineLogo } from './EngineLabel';
import DataSharingField, { engineHasTermsScreen } from './EngineTermsFields';
import NamespaceField from './NamespaceField';
import FormField from './FormField';
import FormShell, { openFields, type FormSectionConfig } from './FormShell';
import MultiSelect from './MultiSelect';
import { nameError } from './NameField';
import ReferencePicker from './ReferencePicker';
import Select from './Select';
import { persistenceToSpec } from './StorageSection';

export interface AgentFormProps {
  mode: 'create' | 'edit';
  initial?: Agent;
  initialNamespace?: string;
  initialTemplate?: string;
  breadcrumbs?: BreadcrumbItem[];
  onSuccess: (agent: Agent) => void;
  onCancel: () => void;
}

const grid = 'grid grid-cols-1 sm:grid-cols-2 gap-4';
const ENGINES = ['opencode', 'claude-code', 'antigravity'] as const;
export const HOSTS: { value: AgentHost; label: string; hint: string }[] = [
  { value: 'jobs', label: 'Jobs', hint: 'Non-interactive runs with a single prompt.' },
  { value: 'sessions', label: 'Sessions', hint: 'Persistent interactive terminals.' },
];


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
  const { formNamespace } = useNamespace();
  const isEdit = mode === 'edit';
  const stored: AgentSpecInput = initial?.spec ?? {};

  const [namespace, setNamespace] = useState(initial?.namespace ?? initialNamespace ?? formNamespace);
  const [name, setName] = useState(initial?.name ?? '');
  const [settings, setSettings] = useState(() =>
    agentSettings({
      ...stored,
      projects: initial?.projects ?? stored.projects,
      templateRef: stored.templateRef ?? (initialTemplate ? { name: initialTemplate.split('/').pop()! } : undefined),
    }),
  );
  const [showValidation, setShowValidation] = useState(false);
  const { spec } = settings;
  const patch = (part: Partial<AgentSpecInput>) => setSettings((s) => ({ ...s, spec: { ...s.spec, ...part } }));

  const templateName = spec.templateRef?.name ?? '';
  const omit = spec.templateRef?.omit ?? [];
  const team = spec.teamRef?.name ?? '';
  const projects = (spec.projects ?? []).map((p) => p.name);

  const { data: projectsData } = useQuery({
    queryKey: ['projects', namespace],
    queryFn: () => api.listProjects(namespace),
    enabled: !!namespace,
  });
  const { data: teamsData, isLoading: teamsLoading } = useQuery({
    queryKey: ['teams', namespace],
    queryFn: () => api.listTeams(namespace),
    enabled: !!namespace,
  });
  const { data: templatesData } = useQuery({
    queryKey: ['agent-templates', namespace],
    queryFn: () => api.listAgentTemplates(namespace),
    enabled: !!namespace,
  });
  const { data: templateDetail } = useQuery({
    queryKey: ['agent-template', namespace, templateName],
    queryFn: () => api.getAgentTemplate(namespace, templateName),
    enabled: !!namespace && !!templateName,
  });

  const teams = useMemo(() => (teamsData?.teams ?? []).map((t) => t.group), [teamsData]);
  const teamMissing = !!teamsData && !!team && !teams.includes(team);
  // The only team, or the one named "default", is chosen for the user.
  useEffect(() => {
    if (isEdit || team || teams.length === 0) return;
    const only = teams.length === 1 ? teams[0] : teams.find((t) => t === 'default');
    if (only) patch({ teamRef: { name: only } });
  }, [isEdit, team, teams]);

  const templates = templatesData?.templates ?? [];
  const listed = templates.find((t) => t.name === templateName);
  const template = templateName ? (templateDetail?.spec ?? listed?.spec) : undefined;
  const templateEngine = listed?.engine ?? templateDetail?.engine ?? template?.engine;
  const fit = { engine: spec.engine, team, projects };
  const problem = listed && templateMismatch(listed, fit);
  const offered = templates.filter((t) => t.name === templateName || !templateMismatch(t, fit));
  const hiddenTemplates = templates.length - offered.length;
  const omittable = [
    ...new Set([...[...(listed?.credentials ?? []), ...(listed?.plugins ?? [])].map((entry) => entry.name), ...omit]),
  ].filter(Boolean);

  const templateHosts = listed?.hosts?.length ? listed.hosts : undefined;
  const hosts = spec.hosts ?? templateHosts ?? HOSTS.map((h) => h.value);
  const runs = { jobs: hosts.includes('jobs'), sessions: hosts.includes('sessions') };
  const engine = spec.engine ?? templateEngine ?? 'opencode';

  const buildSpec = (): AgentSpecInput => ({
    ...agentSettingsToSpec(settings, runs),
    hosts: spec.hosts,
    profile: text(spec.profile ?? ''),
    teamRef: team ? { name: team } : undefined,
    projects: projects.map((p) => ({ name: p })),
    templateRef: templateName ? { name: templateName, omit: omit.length > 0 ? omit : undefined } : undefined,
    engineTerms: engineHasTermsScreen(engine) ? spec.engineTerms : undefined,
    suspend: spec.suspend || undefined,
    standby: spec.standby?.idleTimeout ? spec.standby : undefined,
    instructions: namedRef(spec.instructions?.global)
      ? { ...spec.instructions, global: namedRef(spec.instructions?.global) }
      : undefined,
    persistence: persistenceToSpec(spec.persistence, !isEdit && !templateName),
  });
  const [original] = useState(buildSpec);
  const changes = isEdit ? specChanges(original, buildSpec()) : [];

  const errors: Record<string, string> = agentSettingsErrors(settings);
  if (!isEdit && !name.trim()) errors.name = 'Name is required.';
  if (!isEdit && nameError(name)) errors.name = nameError(name)!;
  if (projects.length === 0) errors.projects = 'At least one project is required.';
  if (!isEdit && !team) errors.team = 'Team is required.';
  if (!isEdit && teamMissing) errors.team = `Team "${team}" does not exist in namespace "${namespace}".`;
  if (hosts.length === 0) errors.hosts = 'Choose jobs, sessions or both.';
  // A wrong character shows at once, what is missing only after the first try to save.
  const shown: Record<string, string> = showValidation ? errors : !isEdit && nameError(name) ? { name: errors.name } : {};

  const message = (err: Error & { status?: number }) =>
    isEdit && err.status === 409
      ? 'The agent was modified by another user. Reload the page and repeat the change.'
      : err.message || 'The agent could not be saved.';
  const mutation = useMutation({
    mutationFn: () =>
      initial
        ? api.patchAgent(namespace, initial.name, {
            generation: initial.generation,
            spec: specPatch(original, buildSpec()),
          })
        : api.createAgent(namespace, name.trim(), buildSpec()),
    onSuccess: (saved) => {
      for (const key of ['agents', 'all-agents', 'agent']) queryClient.invalidateQueries({ queryKey: [key] });
      addToast(`Agent "${saved.name}" ${isEdit ? 'updated' : 'created'}`, 'success');
      onSuccess(saved);
    },
    onError: (err: Error) => addToast(message(err), 'error'),
  });

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    if (Object.keys(errors).length === 0) mutation.mutate();
  };

  const optional = agentSettingSections({
    settings,
    onChange: setSettings,
    template,
    namespace,
    schemaKind: 'Agent',
    hosts: runs,
    engine,
    errors: shown,
    volumesExist: isEdit,
    agentName: initial?.name,
  });
  const f = optional.fields;
  const newTeam = (
    <Link to={`/teams/create?namespace=${encodeURIComponent(namespace)}`} className={linkClass}>
      New Team
    </Link>
  );

  const sections: FormSectionConfig[] = [
    {
      id: 'section-identity',
      title: 'Agent',
      description: 'Name, projects and team.',
      hasError: !!shown.name || !!shown.projects || !!shown.team,
      render: () => (
        <div className="space-y-4">
          <div className={grid}>
            <FormField
              id="agent-name"
              label="Name"
              required={!isEdit}
              error={shown.name}
              hint={isEdit ? 'Immutable after creation.' : 'Lowercase letters, digits and hyphens.'}
            >
              <input
                id="agent-name"
                type="text"
                value={name}
                disabled={isEdit}
                onChange={(e) => setName(e.target.value)}
                placeholder="web-builder"
                className={shown.name ? `${monoInputClass} ${invalidClass}` : monoInputClass}
              />
            </FormField>
            <NamespaceField
              id="agent-namespace"
              value={namespace}
              onChange={(next) => {
                setNamespace(next);
                patch({ teamRef: undefined, projects: [], templateRef: undefined });
              }}
              isEdit={isEdit}
              hint="Determines the available projects, teams and secrets."
            />
            <FormField id="agent-projects" label="Projects" required error={shown.projects} hint={
                projectsData && projectsData.projects.length === 0 && projects.length === 0 ? (
                  <>
                    No projects in {namespace}.{' '}
                    <Link to={`/projects/create?namespace=${encodeURIComponent(namespace)}`} className={linkClass}>
                      New Project
                    </Link>
                  </>
                ) : (
                  'Every job and session is assigned to one of them.'
                )
              }>
              <MultiSelect
                id="agent-projects"
                variant="field"
                options={[...new Set([...projects, ...(projectsData?.projects ?? []).map((p) => p.name)])]
                  .sort()
                  .map((p) => ({
                    value: p,
                    label: projectsData?.projects?.find((known) => known.name === p)?.displayName || p,
                  }))}
                selected={projects}
                onChange={(next) => patch({ projects: next.map((p) => ({ name: p })) })}
                label="Projects"
                allLabel="Select projects"
              />
            </FormField>
            <FormField
              id="agent-team"
              label="Team"
              required={!isEdit}
              error={shown.team}
              hint={
                teamsData && teams.length === 0 ? (
                  <span data-testid="agent-team-empty">
                    No teams in {namespace}. {newTeam}
                  </span>
                ) : teamMissing ? (
                  <span data-testid="agent-team-missing-warning" className="text-amber-700 dark:text-amber-300">
                    Team &ldquo;{team}&rdquo; does not exist in {namespace}. {newTeam}
                  </span>
                ) : (
                  'Agents of a team can exchange messages.'
                )
              }
            >
              <Select
                id="agent-team"
                value={team}
                onChange={(next) => patch({ teamRef: { name: next } })}
                options={[...new Set([...(team ? [team] : []), ...teams])].map((t) => ({ value: t, label: t }))}
                placeholder={teamsLoading ? 'Loading teams' : 'Select a team'}
              />
            </FormField>
          </div>
          <FormField id="agent-profile" label="Purpose" hint="Visible in lists and to other agents. Optional.">
            <input
              id="agent-profile"
              type="text"
              value={spec.profile ?? ''}
              onChange={(e) => patch({ profile: e.target.value })}
              placeholder="Web application review and maintenance"
              className={inputClass}
            />
          </FormField>
        </div>
      ),
    },
    {
      id: 'section-engine',
      title: 'Engine and Workloads',
      description: 'Engine, template and hosted workloads.',
      hasError: !!shown.hosts,
      render: () => (
        <div className="space-y-4">
          <div className={grid}>
            <FormField
              id="agent-template"
              label="Template"
              error={problem ? `This template ${problem}.` : undefined}
              hint={
                hiddenTemplates > 0
                  ? `${hiddenTemplates} more for another engine, team or project.`
                  : 'Provides the defaults of this agent.'
              }
            >
              <ReferencePicker
                id="agent-template"
                kind="template"
                namespace={namespace}
                value={templateName}
                options={offered.map((t) => ({ value: t.name, label: `${t.name} (${templateScope(t)})` }))}
                onChange={(next) => patch({ templateRef: next ? { name: next } : undefined })}
                includeEmpty
                emptyHint=""
              />
            </FormField>
            <FormField id="agent-engine" label="Engine">
              <Select
                id="agent-engine"
                value={spec.engine ?? ''}
                onChange={(next) => patch({ engine: (next || undefined) as AgentSpecInput['engine'] })}
                options={[
                  {
                    value: '',
                    label: templateName
                      ? `From the Template (${engineDisplayName(templateEngine ?? 'opencode')})`
                      : `Default (${engineDisplayName('opencode')})`,
                    icon: <EngineLogo engine={templateEngine ?? 'opencode'} />,
                  },
                  ...ENGINES.map((id) => ({ value: id, label: engineDisplayName(id), icon: <EngineLogo engine={id} /> })),
                ]}
              />
            </FormField>
          </div>
          <fieldset>
            <legend className={labelClass}>
              Hosted Workloads <span className="text-red-500">*</span>
            </legend>
            <div className="flex flex-wrap gap-x-8 gap-y-3">
              {HOSTS.map((h) => (
                <Checkbox
                  key={h.value}
                  id={`agent-hosts-${h.value}`}
                  checked={hosts.includes(h.value)}
                  onChange={(on) => patch({ hosts: on ? [...hosts, h.value] : hosts.filter((x) => x !== h.value) })}
                  label={h.label}
                  hint={h.hint}
                />
              ))}
            </div>
            {errors.hosts ? (
              <p role="alert" className="mt-1.5 text-xs text-red-600 dark:text-red-400">
                {errors.hosts}
              </p>
            ) : (
              !spec.hosts && templateHosts && <p className="mt-1.5 text-xs text-stone-500">From the template.</p>
            )}
          </fieldset>
          {omittable.length > 0 && (
            <fieldset>
              <legend className={labelClass}>Inherited Lists</legend>
              <div className="flex flex-wrap gap-x-5 gap-y-2">
                {omittable.map((entry) => (
                  <Checkbox
                    key={entry}
                    checked={!omit.includes(entry)}
                    onChange={(on) =>
                      patch({ templateRef: { name: templateName, omit: on ? omit.filter((o) => o !== entry) : [...omit, entry] } })
                    }
                    label={entry}
                  />
                ))}
              </div>
              <p className="mt-1.5 text-xs text-stone-500">Deselect the entries this agent does not use.</p>
            </fieldset>
          )}
          <DataSharingField
            id="agent-data-sharing"
            engine={engine}
            checked={(spec.engineTerms ?? template?.engineTerms)?.dataSharing ?? false}
            inherited={!spec.engineTerms && !!template?.engineTerms}
            onChange={(dataSharing) => patch({ engineTerms: { dataSharing } })}
          />
        </div>
      ),
    },
    optional.jobs,
    optional.sessions,
    optional.quota,
    optional.compaction,
    optional.memory,
    optional.messaging,
    {
      id: 'section-standby-lifecycle',
      group: WORK_GROUP,
      title: 'Suspension and Standby',
      description: 'Manual and automatic suspension of the pod.',
      setCount: f.count('standby') + (spec.suspend ? 1 : 0),
      render: () => (
        <div className="space-y-4">
          {f.check({ path: 'suspend', label: 'Suspended', hint: 'Stops the pod. Jobs are queued, volumes are retained.' })}
          <div className={grid}>
            {f.duration({ path: 'standby.idleTimeout', label: 'Idle Timeout', hint: 'Suspends an idle agent until the next job. Default: disabled.' })}
          </div>
        </div>
      ),
    },
    optional.credentials,
    {
      id: 'section-instructions',
      group: TOOLS_GROUP,
      title: 'Instructions',
      description: 'Instructions for all jobs and sessions of this agent.',
      setCount: Number(!!spec.instructions?.global?.name) + Number(!!spec.sessions?.instructions?.global?.name),
      render: () => (
        <div className="space-y-6">
          {f.keyRef({ path: 'instructions.global', label: 'ConfigMap for Jobs', kind: 'configmap', keyPlaceholder: 'global.md', optionalLabel: 'Optional Reference' })}
          {runs.sessions &&
            f.keyRef({ path: 'sessions.instructions.global', label: 'ConfigMap for Sessions', kind: 'configmap', keyPlaceholder: 'global.md', optionalLabel: 'Optional Reference' })}
        </div>
      ),
    },
    optional.plugins,
    optional.engineConfig,
    optional.image,
    optional.storage,
    optional.resources,
    optional.network,
  ];

  return (
    <FormShell
      kind="agent"
      mode={mode}
      title={isEdit ? `Edit Agent: ${initial?.name ?? ''}` : 'New Agent'}
      subtitle={
        isEdit
          ? 'Changes that require a restart are applied after running jobs finish.'
          : 'Engine instance that runs jobs and hosts sessions.'
      }
      breadcrumbs={breadcrumbs}
      sections={sections}
      onSubmit={handleSubmit}
      onCancel={onCancel}
      submitLabel={isEdit ? 'Save Changes' : 'Create'}
      submitDisabled={hosts.length === 0}
      isSubmitting={mutation.isPending}
      isDirty={isEdit ? changes.length > 0 : !!name}
      changes={changes}
      open={openFields(errors, {
        name: ['agent-name', 'Name'],
        projects: ['agent-projects', 'Projects'],
        team: ['agent-team', 'Team'],
        hosts: ['agent-hosts-jobs', 'Hosted Workloads'],
        ...AGENT_SETTINGS_FIELDS,
      })}
      summary={[
        engineDisplayName(engine),
        runs.jobs && runs.sessions ? 'jobs and sessions' : runs.jobs ? 'jobs' : 'sessions',
        projects.join(', '),
        team && `team ${team}`,
      ]
        .filter(Boolean)
        .join(' · ')}
      formError={mutation.error ? message(mutation.error) : null}
    />
  );
}
