import React, { useEffect, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, { engineDisplayName, type Agent, type AgentHost, type AgentSpecInput, type AgentTemplate, type AgentTemplateSpecInput } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { specChanges, specPatch, text } from '../forms/spec';
import { namedRef } from '../forms/specFields';
import { useKindSchema } from '../forms/useKindSchema';
import { inputClass, invalidClass, labelClass, monoInputClass } from '../lib/formStyles';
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

export type AgentKind = 'agent' | 'template';

export interface AgentKindFormProps {
  kind: AgentKind;
  mode: 'create' | 'edit';
  /** The stored object; edit requires it. */
  initial?: Agent | AgentTemplate;
  initialNamespace?: string;
  initialTemplate?: string;
  breadcrumbs?: BreadcrumbItem[];
  namespace?: string;
  onSuccess: (saved: unknown) => void;
  onCancel: () => void;
}

const grid = 'grid grid-cols-1 sm:grid-cols-2 gap-4';
const ENGINES = ['opencode', 'claude-code', 'antigravity'] as const;
export const HOSTS: { value: AgentHost; label: string; hint: string }[] = [
  { value: 'jobs', label: 'Jobs', hint: 'Non-interactive runs with a single prompt.' },
  { value: 'sessions', label: 'Sessions', hint: 'Persistent interactive terminals.' },
];

type Scope = 'all' | 'team' | 'project';

/** One form for an agent and for an agent template; most fields and sections are the same. */
export default function AgentKindForm({
  kind,
  mode,
  initial,
  initialNamespace,
  initialTemplate = '',
  breadcrumbs,
  namespace: fixedNamespace,
  onSuccess,
  onCancel,
}: AgentKindFormProps) {
  const isAgent = kind === 'agent';
  const { addToast } = useToast();
  const queryClient = useQueryClient();
  const { formNamespace } = useNamespace();
  const isEdit = mode === 'edit';
  const schema = useKindSchema(isAgent ? 'Agent' : 'AgentTemplate');

  const stored = (initial?.spec ?? {}) as AgentSpecInput & AgentTemplateSpecInput;
  const initialNs = isAgent
    ? initial?.namespace ??
      initialNamespace ??
      (initialTemplate.includes('/') ? initialTemplate.split('/')[0] : formNamespace)
    : (initial?.namespace ?? fixedNamespace ?? formNamespace);

  const [namespace, setNamespace] = useState(initialNs);
  const [name, setName] = useState(initial?.name ?? '');
  const [settings, setSettings] = useState(() =>
    agentSettings(
      isAgent
        ? {
            ...stored,
            projects: (initial as Agent)?.projects ?? stored.projects,
            templateRef: stored.templateRef ?? (initialTemplate ? { name: initialTemplate.split('/').pop()! } : undefined),
          }
        : { ...stored, engine: stored.engine ?? 'opencode' },
    ),
  );
  const [showValidation, setShowValidation] = useState(false);
  const [scope, setScope] = useState<Scope>(
    isAgent ? 'all' : stored.teamRef?.name ? 'team' : stored.projectRef?.name ? 'project' : 'all',
  );
  const { spec } = settings;
  const patch = (part: Partial<typeof spec>) => setSettings((s) => ({ ...s, spec: { ...s.spec, ...part } }));

  const team = spec.teamRef?.name ?? '';
  const project = spec.projectRef?.name ?? '';
  const projects = (spec.projects ?? []).map((p) => p.name);
  const templateName = isAgent ? spec.templateRef?.name ?? '' : '';
  const omit = spec.templateRef?.omit ?? [];

  const { data: projectsData } = useQuery({
    queryKey: ['projects', namespace],
    queryFn: () => api.listProjects(namespace),
    enabled: isAgent && !!namespace,
  });
  const { data: teamsData, isLoading: teamsLoading } = useQuery({
    queryKey: ['teams', namespace],
    queryFn: () => api.listTeams(namespace),
    enabled: !!namespace,
  });
  const { data: templatesData } = useQuery({
    queryKey: ['agent-templates', namespace],
    queryFn: () => api.listAgentTemplates(namespace),
    enabled: isAgent && !!namespace,
  });
  const { data: templateDetail } = useQuery({
    queryKey: ['agent-template', namespace, templateName],
    queryFn: () => api.getAgentTemplate(namespace, templateName),
    enabled: isAgent && !!namespace && !!templateName,
  });

  const teams = useMemo(() => (teamsData?.teams ?? []).map((t) => t.group), [teamsData]);
  const teamMissing = !!teamsData && !!team && !teams.includes(team);
  useEffect(() => {
    if (isEdit || team || teams.length === 0) return;
    const only = teams.length === 1 ? teams[0] : teams.find((t) => t === 'default');
    if (only) patch({ teamRef: { name: only } });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isEdit, team, teams]);

  const templates = templatesData?.templates ?? [];
  const listed = templates.find((t) => t.name === templateName);
  const template = templateName ? (templateDetail?.spec ?? listed?.spec) : undefined;
  const templateEngine = listed?.engine ?? templateDetail?.engine ?? template?.engine;
  const fit = { engine: spec.engine, team, projects };
  const problem = isAgent && listed ? templateMismatch(listed, fit) : undefined;
  const offered = templates.filter((t) => t.name === templateName || !templateMismatch(t, fit));
  const hiddenTemplates = templates.length - offered.length;
  const omittable = [
    ...new Set([...[...(listed?.credentials ?? []), ...(listed?.plugins ?? [])].map((entry) => entry.name), ...omit]),
  ].filter(Boolean);

  const templateHosts = isAgent && listed?.hosts?.length ? listed.hosts : undefined;
  const hosts: AgentHost[] = isAgent
    ? (spec.hosts ?? templateHosts ?? HOSTS.map((h) => h.value))
    : (spec.hosts ?? []);
  const runs = isAgent
    ? { jobs: hosts.includes('jobs'), sessions: hosts.includes('sessions') }
    : { jobs: hosts.length === 0 || hosts.includes('jobs'), sessions: hosts.length === 0 || hosts.includes('sessions') };
  const engine = spec.engine ?? templateEngine ?? 'opencode';

  const buildSpec = (): AgentSpecInput & AgentTemplateSpecInput =>
    isAgent
      ? {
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
        }
      : {
          ...agentSettingsToSpec(settings, runs),
          hosts: hosts.length > 0 ? hosts : undefined,
          engine,
          teamRef: scope === 'team' && team ? { name: team } : undefined,
          projectRef: scope === 'project' && project ? { name: project } : undefined,
          engineTerms: engineHasTermsScreen(engine) ? spec.engineTerms : undefined,
          persistence: persistenceToSpec(spec.persistence, !isEdit),
        };
  const [original] = useState(buildSpec);
  const changes = isEdit ? specChanges(original, buildSpec()) : [];

  const errors: Record<string, string> = agentSettingsErrors(settings);
  if (!isEdit && !name.trim()) errors.name = 'Name is required.';
  if (!isEdit && nameError(name)) errors.name = nameError(name)!;
  if (isAgent) {
    if (projects.length === 0) errors.projects = 'At least one project is required.';
    if (!isEdit && !team) errors.team = 'Team is required.';
    if (!isEdit && teamMissing) errors.team = `Team "${team}" does not exist in namespace "${namespace}".`;
    if (hosts.length === 0) errors.hosts = 'Choose jobs, sessions or both.';
  } else {
    if (scope === 'team' && !team) errors.scope = 'Select the team the template is for.';
    if (scope === 'team' && !isEdit && teamMissing) errors.scope = `Team "${team}" does not exist in namespace "${namespace}".`;
    if (scope === 'project' && !project) errors.scope = 'Select the project the template is for.';
  }
  const shown: Record<string, string> = showValidation ? errors : !isEdit && nameError(name) ? { name: errors.name } : {};

  const message = (err: Error & { status?: number }) =>
    isAgent && isEdit && err.status === 409
      ? 'The agent was modified by another user. Reload the page and repeat the change.'
      : isAgent
        ? err.message || 'The agent could not be saved.'
        : `Failed to ${isEdit ? 'update' : 'create'} template: ${err.message}`;

  const mutation = useMutation({
    mutationFn: () => {
      if (!initial) {
        return isAgent
          ? api.createAgent(namespace, name.trim(), buildSpec())
          : api.createAgentTemplate(namespace, name.trim(), buildSpec());
      }
      return isAgent
        ? api.patchAgent(namespace, initial.name, { generation: (initial as Agent).generation, spec: specPatch(original, buildSpec()) })
        : api.patchAgentTemplate(initial.namespace, initial.name, {
            generation: (initial as AgentTemplate).generation,
            spec: specPatch(original, buildSpec()),
          });
    },
    onSuccess: (saved) => {
      if (isAgent) {
        for (const key of ['agents', 'all-agents', 'agent']) queryClient.invalidateQueries({ queryKey: [key] });
      } else {
        queryClient.invalidateQueries({ queryKey: ['agent-templates'] });
        queryClient.invalidateQueries({ queryKey: ['agent-template'] });
      }
      addToast(
        isAgent
          ? `Agent "${saved.name}" ${isEdit ? 'updated' : 'created'}`
          : `Template "${saved.name}" ${isEdit ? 'updated' : 'created'}`,
        'success',
      );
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
    template: isAgent ? template : undefined,
    namespace,
    schemaKind: isAgent ? 'Agent' : 'AgentTemplate',
    hosts: runs,
    engine,
    errors: shown,
    schema,
    volumesExist: isAgent && isEdit,
    agentName: isAgent ? initial?.name : undefined,
  });
  const f = optional.fields;
  const newTeam = (
    <Link to={`/teams/create?namespace=${encodeURIComponent(namespace)}`} className="font-medium text-primary-600 dark:text-primary-400 underline">
      New Team
    </Link>
  );

  const identity = isAgent ? (
    <div className="space-y-4">
      <div className={grid}>
        <FormField id="agent-name" label="Name" required={!isEdit} error={shown.name} hint={isEdit ? 'Immutable after creation.' : 'Lowercase letters, digits and hyphens.'}>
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
        <FormField
          id="agent-projects"
          label="Projects"
          required
          error={shown.projects}
          hint={
            projectsData && projectsData.projects.length === 0 && projects.length === 0 ? (
              <>
                No projects in {namespace}.{' '}
                <Link to={`/projects/create?namespace=${encodeURIComponent(namespace)}`} className="font-medium text-primary-600 dark:text-primary-400 underline">
                  New Project
                </Link>
              </>
            ) : (
              'Every job and session is assigned to one of them.'
            )
          }
        >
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
  ) : (
    <div className={grid}>
      <FormField id="name" label="Name" required={!isEdit} error={shown.name} hint={isEdit ? 'Immutable after creation.' : 'Lowercase letters, digits and hyphens.'}>
        <input
          type="text"
          id="name"
          value={name}
          disabled={isEdit}
          onChange={(e) => setName(e.target.value.toLowerCase().replace(/\s+/g, '-'))}
          placeholder="web-base"
          className={shown.name ? `${monoInputClass} ${invalidClass}` : monoInputClass}
        />
      </FormField>
      <NamespaceField
        id="namespace"
        value={namespace}
        onChange={(next) => {
          setNamespace(next);
          patch({ teamRef: undefined, projectRef: undefined });
        }}
        isEdit={isEdit}
        hint="Only available to agents of this namespace."
      />
      <FormField id="template-scope" label="Available To">
        <Select
          id="template-scope"
          value={scope}
          onChange={(v) => setScope(v as Scope)}
          options={[
            { value: 'all', label: 'All Agents of the Namespace' },
            { value: 'team', label: 'One Team' },
            { value: 'project', label: 'One Project' },
          ]}
        />
      </FormField>
      {scope === 'team' && (
        <FormField
          id="template-team"
          label="Team"
          required
          error={shown.scope}
          hint={
            teamsData && teams.length === 0 ? (
              <span data-testid="template-team-empty">
                No teams in {namespace}. {newTeam}
              </span>
            ) : teamMissing ? (
              <span data-testid="template-team-missing-warning" className="text-amber-700 dark:text-amber-300">
                Team &ldquo;{team}&rdquo; does not exist in {namespace}.
              </span>
            ) : undefined
          }
        >
          <Select
            id="template-team"
            value={team}
            onChange={(next) => patch({ teamRef: { name: next } })}
            options={[...new Set([...(team ? [team] : []), ...teams])].map((t) => ({ value: t, label: t }))}
            placeholder={teamsLoading ? 'Loading teams' : 'Select a team'}
          />
        </FormField>
      )}
      {scope === 'project' && (
        <FormField id="template-project" label="Project" required error={shown.scope}>
          <ReferencePicker
            id="template-project"
            kind="project"
            namespace={namespace}
            value={project}
            onChange={(next) => patch({ projectRef: { name: next } })}
          />
        </FormField>
      )}
    </div>
  );

  const engineSection = (
    <div className="space-y-4">
      <div className={grid}>
        {isAgent ? (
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
        ) : (
          <FormField id="engine" label="Engine" hint="Only agents with this engine can use the template.">
            <Select
              id="engine"
              value={engine}
              onChange={(next) => patch({ engine: next as AgentTemplateSpecInput['engine'] })}
              options={ENGINES.map((id) => ({ value: id, label: engineDisplayName(id), icon: <EngineLogo engine={id} /> }))}
            />
          </FormField>
        )}
        {isAgent && (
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
        )}
      </div>
      <fieldset>
        <legend className={labelClass}>
          {isAgent ? (
            <>
              Hosted Workloads <span className="text-red-500">*</span>
            </>
          ) : (
            'Hosted Workloads'
          )}
        </legend>
        <div className="flex flex-wrap gap-x-8 gap-y-3">
          {HOSTS.map((h) => (
            <Checkbox
              key={h.value}
              id={`${isAgent ? 'agent' : 'template'}-hosts-${h.value}`}
              checked={hosts.includes(h.value)}
              onChange={(on) => patch({ hosts: on ? [...hosts, h.value] : hosts.filter((x) => x !== h.value) })}
              label={h.label}
              hint={h.hint}
            />
          ))}
        </div>
        {isAgent ? (
          errors.hosts ? (
            <p role="alert" className="mt-1.5 text-xs text-red-600 dark:text-red-400">
              {errors.hosts}
            </p>
          ) : (
            !spec.hosts && templateHosts && <p className="mt-1.5 text-xs text-stone-500">From the template.</p>
          )
        ) : (
          hosts.length === 0 && <p className="mt-1.5 text-xs text-stone-500">None chosen: the agent decides.</p>
        )}
      </fieldset>
      {isAgent && omittable.length > 0 && (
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
        id={isAgent ? 'agent-data-sharing' : 'template-data-sharing'}
        engine={engine}
        checked={isAgent ? (spec.engineTerms ?? template?.engineTerms)?.dataSharing ?? false : spec.engineTerms?.dataSharing ?? false}
        inherited={isAgent ? !spec.engineTerms && !!template?.engineTerms : false}
        onChange={(dataSharing) => patch({ engineTerms: { dataSharing } })}
      />
    </div>
  );

  const sections: FormSectionConfig[] = [
    {
      id: 'section-identity',
      title: isAgent ? 'Agent' : 'Template',
      description: isAgent ? 'Name, projects and team.' : 'Name and availability.',
      hasError: isAgent ? !!shown.name || !!shown.projects || !!shown.team : !!shown.name || !!shown.scope,
      render: () => identity,
    },
    {
      id: 'section-engine',
      title: 'Engine and Workloads',
      description: isAgent ? 'Engine, template and hosted workloads.' : 'Engine and hosted workloads of the agents.',
      hasError: isAgent ? !!shown.hosts : undefined,
      render: () => engineSection,
    },
    optional.jobs,
    optional.sessions,
    optional.quota,
    optional.compaction,
    optional.memory,
    optional.messaging,
    ...(isAgent
      ? [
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
          } as FormSectionConfig,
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
          } as FormSectionConfig,
        ]
      : [optional.credentials]),
    optional.plugins,
    optional.engineConfig,
    optional.image,
    optional.storage,
    optional.resources,
    optional.network,
  ];

  return (
    <FormShell
      kind={isAgent ? 'agent' : 'agenttemplate'}
      mode={mode}
      title={
        isAgent
          ? isEdit
            ? `Edit Agent: ${initial?.name ?? ''}`
            : 'New Agent'
          : initial
            ? `Edit ${initial.name}`
            : 'New Template'
      }
      subtitle={
        isAgent
          ? isEdit
            ? 'Changes that require a restart are applied after running jobs finish.'
            : 'Engine instance that runs jobs and hosts sessions.'
          : isEdit
            ? 'Changes apply to all agents that do not override the value.'
            : 'Shared settings for agents. An agent can override each value.'
      }
      breadcrumbs={
        isAgent
          ? breadcrumbs
          : initial
            ? [
                { label: 'Templates', to: '/templates' },
                { label: initial.name, to: `/templates/${initial.namespace}/${initial.name}` },
                { label: 'Edit' },
              ]
            : [{ label: 'Templates', to: '/templates' }, { label: 'New Template' }]
      }
      sections={sections}
      onSubmit={handleSubmit}
      onCancel={onCancel}
      submitLabel={isEdit ? 'Save Changes' : 'Create'}
      submitDisabled={isAgent ? hosts.length === 0 : undefined}
      isSubmitting={mutation.isPending}
      isDirty={isEdit ? changes.length > 0 : !!name}
      changes={changes}
      open={openFields(errors, {
        name: [isAgent ? 'agent-name' : 'name', 'Name'],
        ...(isAgent
          ? {
              projects: ['agent-projects', 'Projects'],
              team: ['agent-team', 'Team'],
              hosts: ['agent-hosts-jobs', 'Hosted Workloads'],
            }
          : {
              scope: [scope === 'team' ? 'template-team' : 'template-project', scope === 'team' ? 'Team' : 'Project'],
            }),
        ...AGENT_SETTINGS_FIELDS,
      })}
      formError={mutation.error ? message(mutation.error) : null}
    />
  );
}
