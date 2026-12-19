import React, { useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, { CreateProjectRequest, Project, ProjectSpec } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import FormShell, { FormSectionConfig } from './FormShell';
import Select from './Select';
import ProjectSpecForm, {
  cleanProjectSpec,
  inputClass,
  labelClass,
  validateProjectSpec,
} from './ProjectSpecForm';

export interface ProjectFormProps {
  mode: 'create' | 'edit';
  initial?: Project;
  namespace?: string;
  onSuccess: (proj: Project, namespace: string) => void;
  onCancel: () => void;
}

const readOnlyClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 dark:border-stone-700 bg-stone-50 dark:bg-stone-800/60 text-sm text-stone-500 dark:text-stone-400 font-mono cursor-not-allowed';

export default function ProjectForm({
  mode,
  initial,
  namespace: propNamespace,
  onSuccess,
  onCancel,
}: ProjectFormProps) {
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const { namespace: globalNamespace, isAllNamespaces } = useNamespace();

  const isEdit = mode === 'edit';

  const initialNs = initial?.namespace || propNamespace || '';
  const [selectedNamespace, setSelectedNamespace] = useState(
    initialNs || (isAllNamespaces ? 'default' : globalNamespace || 'default'),
  );
  const [name, setName] = useState(initial?.name || '');
  const [spec, setSpec] = useState<ProjectSpec>(() =>
    initial?.spec
      ? { ...initial.spec }
      : initial
        ? {
            displayName: initial.displayName,
            description: initial.description,
          }
        : {},
  );
  const [validationErrors, setValidationErrors] = useState<string[]>([]);
  const [openDrafts, setOpenDrafts] = useState<string[]>([]);

  const { data: namespacesData } = useQuery({
    queryKey: ['namespaces'],
    queryFn: () => api.getNamespaces(),
    enabled: !isEdit && isAllNamespaces,
  });

  const namespaces = useMemo(() => namespacesData?.namespaces || [], [namespacesData]);

  const mutation = useMutation({
    mutationFn: (data: CreateProjectRequest) =>
      isEdit && initial
        ? api.updateProject(initialNs || selectedNamespace, initial.name, cleanProjectSpec(spec))
        : api.createProject(selectedNamespace, data),
    onSuccess: (proj) => {
      const ns = proj.namespace || selectedNamespace;
      queryClient.invalidateQueries({ queryKey: ['projects'] });
      queryClient.invalidateQueries({ queryKey: ['project', ns, proj.name] });
      addToast(
        isEdit
          ? `Project "${proj.name}" updated successfully`
          : `Project "${proj.name}" created successfully`,
        'success',
      );
      onSuccess(proj, ns);
    },
    onError: (err: Error) => {
      addToast(`Failed to ${isEdit ? 'update' : 'create'} project: ${err.message}`, 'error');
    },
  });

  const changes = useMemo(() => {
    if (!isEdit || !initial) return [];
    const baseSpec = initial.spec || {};
    const list: string[] = [];
    if ((baseSpec.displayName || initial.displayName || '') !== (spec.displayName || '')) {
      list.push('displayName updated');
    }
    if ((baseSpec.description || initial.description || '') !== (spec.description || '')) {
      list.push('description updated');
    }
    if (JSON.stringify(baseSpec.contexts || []) !== JSON.stringify(spec.contexts || [])) {
      list.push('contexts updated');
    }
    if (JSON.stringify(baseSpec.skills || []) !== JSON.stringify(spec.skills || [])) {
      list.push('skills updated');
    }
    if (JSON.stringify(baseSpec.plugins || []) !== JSON.stringify(spec.plugins || [])) {
      list.push('plugins updated');
    }
    if (JSON.stringify(baseSpec.credentials || []) !== JSON.stringify(spec.credentials || [])) {
      list.push('credentials updated');
    }
    if (JSON.stringify(baseSpec.externalSecrets || []) !== JSON.stringify(spec.externalSecrets || [])) {
      list.push('externalSecrets updated');
    }
    return list;
  }, [isEdit, initial, spec]);

  const isDirty = isEdit ? changes.length > 0 : Boolean(name || spec.displayName || spec.description);

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    const errs: string[] = [];
    if (!isEdit && !selectedNamespace) errs.push('Select a namespace');
    if (!isEdit && !name.trim()) errs.push('Enter a project name');
    if (openDrafts.length > 0) {
      errs.push(
        ...openDrafts.map(
          (label) =>
            `You have an unfinished ${label} entry. Add or cancel it before saving the project.`,
        ),
      );
    }
    errs.push(...validateProjectSpec(spec));

    if (errs.length > 0) {
      setValidationErrors(errs);
      return;
    }

    setValidationErrors([]);
    const cleaned = cleanProjectSpec(spec);
    mutation.mutate({ name: isEdit && initial ? initial.name : name.trim(), ...cleaned });
  };

  const sections: FormSectionConfig[] = [
    {
      id: 'section-identity',
      title: 'Identity',
      description: 'Project name and namespace.',
      hasError: validationErrors.some((e) => e.includes('namespace') || e.includes('project name')),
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
                onChange={setSelectedNamespace}
                options={namespaces.map((ns) => ({ value: ns, label: ns }))}
                placeholder="Select namespace..."
                required
              />
            </div>
          )}

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div>
              <label htmlFor="name" className={labelClass}>
                Name {!isEdit && '*'}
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
                  placeholder="my-project"
                  className={inputClass}
                />
              )}
            </div>
          </div>
        </div>
      ),
    },
    {
      id: 'section-spec',
      title: 'Project Configuration',
      description: 'Display name, repositories, contexts, skills, plugins, credentials, and environment.',
      hasError: validationErrors.some((e) => !e.includes('namespace') && !e.includes('project name')),
      render: () => (
        <ProjectSpecForm
          value={spec}
          onChange={setSpec}
          onDraftChange={setOpenDrafts}
        />
      ),
    },
  ];

  const breadcrumbs =
    isEdit && initial
      ? [
          { label: 'Projects', to: '/projects' },
          { label: initialNs || selectedNamespace, isNamespace: true },
          { label: initial.name, to: `/projects/${initialNs || selectedNamespace}/${initial.name}` },
          { label: 'Edit' },
        ]
      : [
          { label: 'Projects', to: '/projects' },
          { label: 'New Project' },
        ];

  return (
    <FormShell
      kind="project"
      mode={mode}
      title={isEdit && initial ? `Edit ${initial.name}` : 'New Project'}
      subtitle="Group repositories, contexts, skills, plugins and credentials under one named project."
      breadcrumbs={breadcrumbs}
      sections={sections}
      onSubmit={handleSubmit}
      onCancel={onCancel}
      submitLabel={isEdit ? 'Save Changes' : 'Create Project'}
      isSubmitting={mutation.isPending}
      isDirty={isDirty}
      changes={changes}
      validationSummary={validationErrors}
    />
  );
}
