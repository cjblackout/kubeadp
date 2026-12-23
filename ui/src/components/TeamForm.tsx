import React, { useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, { CreateTeamRequest, Team, TeamSpec } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import FormShell, { FormSectionConfig } from './FormShell';
import Select from './Select';
import { inputClass, labelClass } from './ProjectSpecForm';
import TeamSpecForm, { cleanTeamSpec, validateTeamSpec } from './TeamSpecForm';

interface CreatedTeam {
  metadata?: { name?: string; namespace?: string };
  name?: string;
  namespace?: string;
}

export interface TeamFormProps {
  mode: 'create' | 'edit';
  initial?: Team;
  namespace?: string;
  onSuccess: (teamName: string, namespace: string) => void;
  onCancel: () => void;
}

const readOnlyClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 dark:border-stone-700 bg-stone-50 dark:bg-stone-800/60 text-sm text-stone-500 dark:text-stone-400 font-mono cursor-not-allowed';

export default function TeamForm({
  mode,
  initial,
  namespace: propNamespace,
  onSuccess,
  onCancel,
}: TeamFormProps) {
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const { namespace: globalNamespace, isAllNamespaces } = useNamespace();

  const isEdit = mode === 'edit';

  const initialNs = propNamespace || '';
  const initialName = initial?.group || '';
  const initialSpec = initial?.spec;

  const [selectedNamespace, setSelectedNamespace] = useState(
    initialNs || propNamespace || (isAllNamespaces ? 'default' : globalNamespace || 'default'),
  );
  const [name, setName] = useState(initialName);
  const [spec, setSpec] = useState<TeamSpec>(() => (initialSpec ? { ...initialSpec } : {}));
  const [validationErrors, setValidationErrors] = useState<string[]>([]);

  const { data: namespacesData } = useQuery({
    queryKey: ['namespaces'],
    queryFn: () => api.getNamespaces(),
    enabled: !isEdit,
  });

  const namespaces = useMemo(() => namespacesData?.namespaces || [], [namespacesData]);
  const effectiveNamespace = selectedNamespace || 'default';

  const { data: templatesData } = useQuery({
    queryKey: ['agent-templates', effectiveNamespace],
    queryFn: () => api.listAgentTemplates(effectiveNamespace, { limit: 100 }),
    enabled: Boolean(effectiveNamespace),
  });

  const templateOptions = useMemo(
    () => (templatesData?.templates || []).map((t) => t.name),
    [templatesData],
  );

  const mutation = useMutation({
    mutationFn: (data: CreateTeamRequest) =>
      isEdit && initial
        ? api.updateTeam(initialNs, initialName, cleanTeamSpec(spec))
        : api.createTeam(selectedNamespace, data),
    onSuccess: (res) => {
      const team = res as CreatedTeam;
      const teamName = team.metadata?.name || team.name || (isEdit && initial ? initialName : name);
      const teamNs = team.metadata?.namespace || team.namespace || selectedNamespace;
      queryClient.invalidateQueries({ queryKey: ['teams'] });
      queryClient.invalidateQueries({ queryKey: ['team', teamNs, teamName] });
      addToast(
        isEdit
          ? `Team "${teamName}" updated successfully`
          : `Team "${teamName}" created successfully`,
        'success',
      );
      onSuccess(teamName, teamNs);
    },
    onError: (err: Error) => {
      addToast(`Failed to ${isEdit ? 'update' : 'create'} team: ${err.message}`, 'error');
    },
  });

  const changes = useMemo(() => {
    if (!isEdit || !initialSpec) return [];
    const list: string[] = [];
    if ((initialSpec.displayName || '') !== (spec.displayName || '')) list.push('Display name updated');
    if ((initialSpec.description || '') !== (spec.description || '')) list.push('Description updated');
    if (JSON.stringify(initialSpec.a2a || {}) !== JSON.stringify(spec.a2a || {})) list.push('messaging updated');
    if (JSON.stringify(initialSpec.defaults || {}) !== JSON.stringify(spec.defaults || {})) {
      list.push('defaults updated');
    }
    if (JSON.stringify(initialSpec) !== JSON.stringify(spec) && list.length === 0) {
      list.push('team settings updated');
    }
    return list;
  }, [isEdit, initialSpec, spec]);

  const isDirty = isEdit ? changes.length > 0 : Boolean(name || spec.displayName || spec.description);

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    const errs: string[] = [];
    if (!isEdit && !selectedNamespace) errs.push('Select a namespace');
    if (!isEdit && !name.trim()) errs.push('Enter a team name');
    errs.push(...validateTeamSpec(spec));

    if (errs.length > 0) {
      setValidationErrors(errs);
      return;
    }

    setValidationErrors([]);
    const cleaned = cleanTeamSpec(spec);
    mutation.mutate({ name: isEdit && initial ? initialName : name.trim(), ...cleaned });
  };

  const sections: FormSectionConfig[] = [
    {
      id: 'section-identity',
      title: 'Identity',
      description: 'Team name and namespace.',
      hasError: validationErrors.some((e) => e.includes('namespace') || e.includes('team name')),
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
                  placeholder="platform-team"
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
      title: 'Team Configuration',
      description: 'Display name, messaging limits, default template, quota windows, and credential rotation.',
      hasError: validationErrors.some((e) => !e.includes('namespace') && !e.includes('team name')),
      render: () => (
        <TeamSpecForm
          value={spec}
          onChange={setSpec}
          templateOptions={templateOptions}
        />
      ),
    },
  ];

  const breadcrumbs =
    isEdit && initial
      ? [
          { label: 'Teams', to: '/teams' },
          { label: initialNs, isNamespace: true },
          { label: initialName, to: `/teams/${initialNs}/${initialName}` },
          { label: 'Edit' },
        ]
      : [
          { label: 'Teams', to: '/teams' },
          { label: 'New Team' },
        ];

  return (
    <FormShell
      kind="team"
      mode={mode}
      title={isEdit && initial ? `Edit ${initialName}` : 'New Team'}
      subtitle="Group Agents into a team with shared messaging limits, defaults and quota windows."
      breadcrumbs={breadcrumbs}
      sections={sections}
      onSubmit={handleSubmit}
      onCancel={onCancel}
      submitLabel={isEdit ? 'Save Changes' : 'Create Team'}
      isSubmitting={mutation.isPending}
      isDirty={isDirty}
      changes={changes}
      validationSummary={validationErrors}
    />
  );
}
