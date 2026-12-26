import React, { useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import api, { type Project, type ProjectSpec } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { list, specChanges, specPatch, text } from '../forms/spec';
import { pruned, specFields } from '../forms/specFields';
import ContextsEditor from './ContextsEditor';
import CredentialsEditor from './CredentialsEditor';
import FormShell, { openFields, type FormSectionConfig } from './FormShell';
import IdentityFields from './IdentityFields';
import { nameError } from './NameField';
import PluginsEditor, { pluginRows, pluginSpecs } from './PluginsEditor';
import { INPUT_GROUP, SETTINGS_GROUP, runInputSections, runInputsFromSpec, runInputsToSpec, type RunInputsSpec } from './RunInputs';

export interface ProjectFormProps {
  mode: 'create' | 'edit';
  initial?: Project;
  namespace?: string;
  onSuccess: (proj: Project, namespace: string) => void;
  onCancel: () => void;
}

const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? '' : 's'}`;

export default function ProjectForm({ mode, initial, namespace: fixedNamespace, onSuccess, onCancel }: ProjectFormProps) {
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const { formNamespace } = useNamespace();
  const isEdit = mode === 'edit';
  const stored: ProjectSpec = initial?.spec ?? {
    displayName: initial?.displayName,
    description: initial?.description,
  };

  const [namespace, setNamespace] = useState(initial?.namespace ?? fixedNamespace ?? formNamespace);
  const [name, setName] = useState(initial?.name ?? '');
  const [spec, setSpec] = useState(stored);
  const [inputs, setInputs] = useState(() => runInputsFromSpec(stored as RunInputsSpec));
  const [plugins, setPlugins] = useState(() => pluginRows(stored.plugins));
  const [showValidation, setShowValidation] = useState(false);
  const set = (part: Partial<ProjectSpec>) => setSpec((s) => ({ ...s, ...part }));

  const buildSpec = (): ProjectSpec => {
    const { access: _none, ...given } = runInputsToSpec(inputs);
    return {
      ...spec,
      ...(given as Partial<ProjectSpec>),
      displayName: text(spec.displayName ?? ''),
      description: text(spec.description ?? ''),
      repos: list(spec.repos ?? []),
      externalSecrets: list(spec.externalSecrets ?? []),
      plugins: pluginSpecs(plugins) as ProjectSpec['plugins'],
      hindsight: pruned(spec.hindsight),
    };
  };
  const [original] = useState(buildSpec);
  const changes = isEdit ? specChanges(original, buildSpec()) : [];

  const errors: Record<string, string> = {};
  if (!isEdit && !name.trim()) errors.name = 'Name is required.';
  else if (!isEdit && nameError(name)) errors.name = nameError(name)!;

  const mutation = useMutation({
    mutationFn: () =>
      initial
        ? api.patchProject(namespace, initial.name, {
            generation: initial.generation,
            spec: specPatch(original, buildSpec()),
          })
        : api.createProject(namespace, { name: name.trim(), ...buildSpec() }),
    onSuccess: (proj) => {
      const ns = proj.namespace || namespace;
      queryClient.invalidateQueries({ queryKey: ['projects'] });
      queryClient.invalidateQueries({ queryKey: ['project', ns, proj.name] });
      addToast(`Project "${proj.name}" ${isEdit ? 'updated' : 'created'} successfully`, 'success');
      onSuccess(proj, ns);
    },
    onError: (err: Error) => addToast(`Failed to ${isEdit ? 'update' : 'create'} project: ${err.message}`, 'error'),
  });

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    if (Object.keys(errors).length === 0) mutation.mutate();
  };

  const f = specFields({ spec, onChange: setSpec, namespace });
  const given = runInputSections({
    value: inputs,
    onChange: setInputs,
    namespace,
    noun: 'jobs and sessions',
    idPrefix: 'project',
  });

  const sections: FormSectionConfig[] = [
    {
      id: 'section-identity',
      title: 'Project',
      description: 'Name and namespace.',
      hasError: showValidation && !!errors.name,
      render: () => (
        <IdentityFields
          isEdit={isEdit}
          name={name}
          onNameChange={setName}
          nameError={showValidation ? errors.name : undefined}
          namePlaceholder="web-app"
          namespace={namespace}
          onNamespaceChange={setNamespace}
          namespaceHint="Available to agents of this namespace."
          displayName={spec.displayName ?? ''}
          onDisplayNameChange={(displayName) => set({ displayName })}
          displayNameId="project-displayName"
          displayNamePlaceholder="Web App"
          description={spec.description ?? ''}
          onDescriptionChange={(description) => set({ description })}
          descriptionId="project-description"
        />
      ),
    },
    {
      id: 'section-contexts',
      title: 'Contexts',
      description: 'Repositories, files, text and web pages for jobs and sessions. Default: an empty repository.',
      render: () => (
        <ContextsEditor
          items={inputs.contexts}
          onChange={(contexts) => setInputs((current) => ({ ...current, contexts }))}
          repositories={{ items: spec.repos ?? [], onChange: (repos) => set({ repos }) }}
          namespace={namespace}
        />
      ),
    },
    given.instructions,
    given.skills,
    given.mcpServers,
    {
      ...given.credentials,
      description: 'Secrets of the cluster and of external stores for jobs and sessions.',
      setCount: inputs.credentials.length + (spec.externalSecrets?.length ?? 0),
      render: () => (
        <CredentialsEditor
          items={inputs.credentials}
          onChange={(credentials) => setInputs((current) => ({ ...current, credentials }))}
          namespace={namespace}
          external={{ items: spec.externalSecrets ?? [], onChange: (externalSecrets) => set({ externalSecrets }), project: name }}
        />
      ),
    },
    {
      id: 'section-plugins',
      group: INPUT_GROUP,
      title: 'Plugins',
      description: 'OpenCode plugins from the npm registry.',
      setCount: plugins.length,
      render: () => <PluginsEditor items={plugins} onChange={setPlugins} />,
    },
    given.sandbox,
    {
      id: 'section-hindsight',
      group: SETTINGS_GROUP,
      title: 'Memory',
      description: 'Persistent memory across jobs and sessions.',
      setCount: f.count('hindsight'),
      render: () => (
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          {f.onOff({ path: 'hindsight.enabled', label: 'Memory', default: 'inherited from agent' })}
          {f.code({ path: 'hindsight.bank', label: 'Memory Bank', hint: 'Shared by all projects with the same bank.', placeholder: initial?.hindsightBank || name || 'web-app' })}
          {f.onOff({ path: 'hindsight.autoRecall', label: 'Automatic Recall', default: 'inherited from agent' })}
          {f.onOff({ path: 'hindsight.autoRetain', label: 'Automatic Retention', default: 'inherited from agent' })}
          {f.onOff({ path: 'hindsight.turnSync', label: 'Save After Each Turn', default: 'inherited from agent' })}
          {f.code({ path: 'hindsight.tag', label: 'Tag', hint: 'Assigned to saved entries and used as recall filter.', placeholder: 'backend' })}
        </div>
      ),
    },
  ];

  const contexts = (spec.repos?.length ?? 0) + inputs.contexts.length;
  return (
    <FormShell
      kind="project"
      mode={mode}
      title={initial ? `Edit ${initial.name}` : 'New Project'}
      subtitle="Contexts and shared configuration of jobs and sessions."
      breadcrumbs={
        initial
          ? [
              { label: 'Projects', to: '/projects' },
              { label: namespace, isNamespace: true },
              { label: initial.name, to: `/projects/${namespace}/${initial.name}` },
              { label: 'Edit' },
            ]
          : [{ label: 'Projects', to: '/projects' }, { label: 'New Project' }]
      }
      sections={sections}
      onSubmit={handleSubmit}
      onCancel={onCancel}
      submitLabel={isEdit ? 'Save Changes' : 'Create'}
      isSubmitting={mutation.isPending}
      isDirty={isEdit ? changes.length > 0 : Boolean(name || spec.displayName)}
      changes={changes}
      open={openFields(errors, { name: ['name', 'Name'] })}
      summary={`${namespace}/${name} · ${contexts ? plural(contexts, 'context') : 'empty repository'}`}
      formError={mutation.error?.message ?? null}
    />
  );
}
