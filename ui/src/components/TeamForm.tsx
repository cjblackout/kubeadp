import React, { useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import api, { type Team, type TeamSpec } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { specChanges, text } from '../forms/spec';
import Checkbox from './Checkbox';
import FormShell, { openFields } from './FormShell';
import IdentityFields from './IdentityFields';
import { nameError } from './NameField';

export interface TeamFormProps {
  mode: 'create' | 'edit';
  initial?: Team;
  namespace?: string;
  onSuccess: (teamName: string, namespace: string) => void;
  onCancel: () => void;
}

export default function TeamForm({ mode, initial, namespace: fixedNamespace, onSuccess, onCancel }: TeamFormProps) {
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const { formNamespace } = useNamespace();
  const isEdit = mode === 'edit';
  const stored: TeamSpec = initial?.spec ?? {
    displayName: initial?.displayName,
    description: initial?.description,
  };

  const [namespace, setNamespace] = useState(fixedNamespace || formNamespace);
  const [name, setName] = useState(initial?.group ?? '');
  const [spec, setSpec] = useState(stored);
  const [showValidation, setShowValidation] = useState(false);

  const buildSpec = (): TeamSpec => ({
    displayName: text(spec.displayName ?? ''),
    description: text(spec.description ?? ''),
    a2a: spec.a2a?.enabled === undefined ? undefined : { enabled: spec.a2a.enabled },
  });
  const [original] = useState(buildSpec);
  const changes = isEdit ? specChanges(original, buildSpec()) : [];

  const errors: Record<string, string> = {};
  if (!isEdit && !name.trim()) errors.name = 'Name is required.';
  else if (!isEdit && nameError(name)) errors.name = nameError(name)!;

  const mutation = useMutation({
    mutationFn: () =>
      isEdit
        ? api.updateTeam(namespace, name, buildSpec())
        : api.createTeam(namespace, { name: name.trim(), ...buildSpec() }),
    onSuccess: () => {
      const team = name.trim();
      queryClient.invalidateQueries({ queryKey: ['teams'] });
      queryClient.invalidateQueries({ queryKey: ['team', namespace, team] });
      addToast(`Team "${team}" ${isEdit ? 'updated' : 'created'} successfully`, 'success');
      onSuccess(team, namespace);
    },
    onError: (err: Error) => addToast(`Failed to ${isEdit ? 'update' : 'create'} team: ${err.message}`, 'error'),
  });

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    if (Object.keys(errors).length === 0) mutation.mutate();
  };

  const messages = spec.a2a?.enabled !== false;
  return (
    <FormShell
      kind="team"
      mode={mode}
      title={isEdit ? `Edit ${name}` : 'New Team'}
      subtitle="Group of cooperating agents. Membership is configured on the agent."
      breadcrumbs={
        isEdit
          ? [
              { label: 'Teams', to: '/teams' },
              { label: namespace, isNamespace: true },
              { label: name, to: `/teams/${namespace}/${name}` },
              { label: 'Edit' },
            ]
          : [{ label: 'Teams', to: '/teams' }, { label: 'New Team' }]
      }
      sections={[
        {
          id: 'section-identity',
          title: 'Team',
          hasError: showValidation && !!errors.name,
          render: () => (
            <div className="space-y-4">
              <IdentityFields
                isEdit={isEdit}
                name={name}
                onNameChange={setName}
                nameError={showValidation ? errors.name : undefined}
                namePlaceholder="platform"
                namespace={namespace}
                onNamespaceChange={setNamespace}
                namespaceHint="Agents of this namespace can join."
                displayName={spec.displayName ?? ''}
                onDisplayNameChange={(displayName) => setSpec((s) => ({ ...s, displayName }))}
                displayNameId="team-displayName"
                displayNamePlaceholder="Platform"
                description={spec.description ?? ''}
                onDescriptionChange={(description) => setSpec((s) => ({ ...s, description }))}
                descriptionId="team-description"
              />
              <Checkbox
                id="team-a2a-enabled"
                checked={messages}
                onChange={(enabled) => setSpec((s) => ({ ...s, a2a: { ...s.a2a, enabled } }))}
                label="Messaging Between Members"
                hint="When disabled, members are also hidden from each other in the directory."
              />
            </div>
          ),
        },
      ]}
      onSubmit={handleSubmit}
      onCancel={onCancel}
      submitLabel={isEdit ? 'Save Changes' : 'Create'}
      isSubmitting={mutation.isPending}
      isDirty={isEdit ? changes.length > 0 : Boolean(name || spec.displayName)}
      changes={changes}
      open={openFields(errors, { name: ['name', 'Name'] })}
      summary={`${namespace}/${name} · ${messages ? 'messaging between members allowed' : 'messaging between members disabled'}`}
      formError={mutation.error?.message ?? null}
    />
  );
}
