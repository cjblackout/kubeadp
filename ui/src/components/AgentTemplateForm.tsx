import React, { useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, { engineDisplayName, type AgentHost, type AgentTemplate, type AgentTemplateSpecInput } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { specChanges, specPatch } from '../forms/spec';
import { invalidClass, labelClass, monoInputClass } from '../lib/formStyles';
import { HOSTS } from './AgentForm';
import {
  AGENT_SETTINGS_FIELDS,
  agentSettingSections,
  agentSettings,
  agentSettingsErrors,
  agentSettingsToSpec,
} from './AgentSettings';
import Checkbox from './Checkbox';
import { EngineLogo } from './EngineLabel';
import DataSharingField, { engineHasTermsScreen } from './EngineTermsFields';
import NamespaceField from './NamespaceField';
import FormField from './FormField';
import FormShell, { openFields, type FormSectionConfig } from './FormShell';
import { nameError } from './NameField';
import ReferencePicker from './ReferencePicker';
import Select from './Select';
import { persistenceToSpec } from './StorageSection';

export interface AgentTemplateFormProps {
  mode: 'create' | 'edit';
  initial?: AgentTemplate;
  namespace?: string;
  onSuccess: (tmpl: AgentTemplate) => void;
  onCancel: () => void;
}

type Scope = 'all' | 'team' | 'project';
const grid = 'grid grid-cols-1 sm:grid-cols-2 gap-4';

export default function AgentTemplateForm({
  mode,
  initial,
  namespace: fixedNamespace,
  onSuccess,
  onCancel,
}: AgentTemplateFormProps) {
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const { formNamespace } = useNamespace();
  const isEdit = mode === 'edit';
  const stored: AgentTemplateSpecInput = initial?.spec ?? {};

  const [namespace, setNamespace] = useState(initial?.namespace ?? fixedNamespace ?? formNamespace);
  const [name, setName] = useState(initial?.name ?? '');
  const [scope, setScope] = useState<Scope>(
    stored.teamRef?.name ? 'team' : stored.projectRef?.name ? 'project' : 'all',
  );
  const [settings, setSettings] = useState(() => agentSettings({ ...stored, engine: stored.engine ?? 'opencode' }));
  const [showValidation, setShowValidation] = useState(false);
  const { spec } = settings;
  const patch = (part: Partial<typeof spec>) => setSettings((s) => ({ ...s, spec: { ...s.spec, ...part } }));

  const team = spec.teamRef?.name ?? '';
  const project = spec.projectRef?.name ?? '';
  const engine = spec.engine ?? 'opencode';
  // Without a choice the template leaves it to the agent; the settings of both stay available.
  const hosts: AgentHost[] = spec.hosts ?? [];
  const runs = {
    jobs: hosts.length === 0 || hosts.includes('jobs'),
    sessions: hosts.length === 0 || hosts.includes('sessions'),
  };

  const { data: teamsData, isLoading: teamsLoading } = useQuery({
    queryKey: ['teams', namespace],
    queryFn: () => api.listTeams(namespace),
    enabled: !!namespace,
  });
  const teams = (teamsData?.teams ?? []).map((t) => t.group);
  const teamMissing = !!teamsData && !!team && !teams.includes(team);

  const buildSpec = (): AgentTemplateSpecInput => ({
    ...agentSettingsToSpec(settings, runs),
    hosts: hosts.length > 0 ? hosts : undefined,
    engine,
    teamRef: scope === 'team' && team ? { name: team } : undefined,
    projectRef: scope === 'project' && project ? { name: project } : undefined,
    engineTerms: engineHasTermsScreen(engine) ? spec.engineTerms : undefined,
    persistence: persistenceToSpec(spec.persistence, !isEdit),
  });
  const [original] = useState(buildSpec);
  const changes = isEdit ? specChanges(original, buildSpec()) : [];

  const errors: Record<string, string> = agentSettingsErrors(settings);
  if (!isEdit && !name.trim()) errors.name = 'Name is required.';
  if (!isEdit && nameError(name)) errors.name = nameError(name)!;
  if (scope === 'team' && !team) errors.scope = 'Select the team the template is for.';
  if (scope === 'team' && !isEdit && teamMissing) errors.scope = `Team "${team}" does not exist in namespace "${namespace}".`;
  if (scope === 'project' && !project) errors.scope = 'Select the project the template is for.';
  // A wrong character shows at once, what is missing only after the first try to save.
  const shown: Record<string, string> = showValidation ? errors : !isEdit && nameError(name) ? { name: errors.name } : {};

  const mutation = useMutation({
    mutationFn: () =>
      initial
        ? api.patchAgentTemplate(initial.namespace, initial.name, {
            generation: initial.generation,
            spec: specPatch(original, buildSpec()),
          })
        : api.createAgentTemplate(namespace, name.trim(), buildSpec()),
    onSuccess: (saved) => {
      queryClient.invalidateQueries({ queryKey: ['agent-templates'] });
      queryClient.invalidateQueries({ queryKey: ['agent-template'] });
      addToast(`Template "${saved.name}" ${isEdit ? 'updated' : 'created'} successfully`, 'success');
      onSuccess(saved);
    },
    onError: (err: Error) => addToast(`Failed to ${isEdit ? 'update' : 'create'} template: ${err.message}`, 'error'),
  });

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    if (Object.keys(errors).length === 0) mutation.mutate();
  };

  const optional = agentSettingSections({
    settings,
    onChange: setSettings,
    namespace,
    schemaKind: 'AgentTemplate',
    hosts: runs,
    engine,
    errors: shown,
  });

  const sections: FormSectionConfig[] = [
    {
      id: 'section-identity',
      title: 'Template',
      description: 'Its name, and which agents can use it.',
      hasError: !!shown.name || !!shown.scope,
      render: () => (
        <div className={grid}>
          <FormField
            id="name"
            label="Name"
            required={!isEdit}
            error={shown.name}
            hint={isEdit ? 'Fixed after creation.' : 'Lowercase letters, digits and hyphens.'}
          >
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
            hint="Only agents of this namespace can use it."
          />
          <FormField id="template-scope" label="Can Be Used By">
            <Select
              id="template-scope"
              value={scope}
              onChange={(v) => setScope(v as Scope)}
              options={[
                { value: 'all', label: 'Every Agent of the Namespace' },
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
                    No teams in {namespace}.{' '}
                    <Link
                      to={`/teams/create?namespace=${encodeURIComponent(namespace)}`}
                      className="font-medium text-primary-600 dark:text-primary-400 underline"
                    >
                      New Team
                    </Link>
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
      ),
    },
    {
      id: 'section-engine',
      title: 'Engine and Work',
      description: 'What runs in the agents of this template.',
      render: () => (
        <div className="space-y-4">
          <div className={grid}>
            <FormField id="engine" label="Engine" hint="Agents with another engine cannot use the template.">
              <Select
                id="engine"
                value={engine}
                onChange={(next) => patch({ engine: next as AgentTemplateSpecInput['engine'] })}
                options={['opencode', 'claude-code', 'antigravity'].map((id) => ({
                  value: id,
                  label: engineDisplayName(id),
                  icon: <EngineLogo engine={id} />,
                }))}
              />
            </FormField>
          </div>
          <fieldset>
            <legend className={labelClass}>Runs</legend>
            <div className="flex flex-wrap gap-x-8 gap-y-3">
              {HOSTS.map((h) => (
                <Checkbox
                  key={h.value}
                  id={`template-hosts-${h.value}`}
                  checked={hosts.includes(h.value)}
                  onChange={(on) => patch({ hosts: on ? [...hosts, h.value] : hosts.filter((x) => x !== h.value) })}
                  label={h.label}
                  hint={h.hint}
                />
              ))}
            </div>
            {hosts.length === 0 && <p className="mt-1.5 text-xs text-stone-500">None chosen: the agent decides.</p>}
          </fieldset>
          <DataSharingField
            id="template-data-sharing"
            engine={engine}
            checked={spec.engineTerms?.dataSharing ?? false}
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
    optional.credentials,
    optional.plugins,
    optional.engineConfig,
    optional.image,
    optional.storage,
    optional.resources,
    optional.network,
  ];

  return (
    <FormShell
      kind="agenttemplate"
      mode={mode}
      title={initial ? `Edit ${initial.name}` : 'New Template'}
      subtitle={
        isEdit
          ? 'Agents take a change over unless they set the value themselves.'
          : 'Settings that several agents share. An agent can replace each of them.'
      }
      breadcrumbs={
        initial
          ? [
              { label: 'Templates', to: '/templates' },
              { label: initial.namespace, isNamespace: true },
              { label: initial.name, to: `/templates/${initial.namespace}/${initial.name}` },
              { label: 'Edit' },
            ]
          : [{ label: 'Templates', to: '/templates' }, { label: 'New Template' }]
      }
      sections={sections}
      onSubmit={handleSubmit}
      onCancel={onCancel}
      submitLabel={isEdit ? 'Save Changes' : 'Create'}
      isSubmitting={mutation.isPending}
      isDirty={isEdit ? changes.length > 0 : !!name}
      changes={changes}
      open={openFields(errors, {
        name: ['name', 'Name'],
        scope: [scope === 'team' ? 'template-team' : 'template-project', scope === 'team' ? 'Team' : 'Project'],
        ...AGENT_SETTINGS_FIELDS,
      })}
      summary={[
        engineDisplayName(engine),
        scope === 'team' ? `for team ${team}` : scope === 'project' ? `for project ${project}` : `for every agent in ${namespace}`,
      ].join(' · ')}
      formError={mutation.error?.message ?? null}
    />
  );
}
