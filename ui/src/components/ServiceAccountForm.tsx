import React, { useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import api, { ServiceAccountItem } from '../api/client';
import { useToast } from '../contexts/ToastContext';
import FormShell, { FormSectionConfig } from './FormShell';
import ListEditor from './ListEditor';

const DNS1123_REGEX = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

export interface ServiceAccountFormProps {
  namespace: string;
  onSuccess: (created: ServiceAccountItem) => void;
  onCancel: () => void;
}

export default function ServiceAccountForm({
  namespace,
  onSuccess,
  onCancel,
}: ServiceAccountFormProps) {
  const queryClient = useQueryClient();
  const { addToast } = useToast();

  const [name, setName] = useState('');
  const [nameError, setNameError] = useState<string | null>(null);
  const [labelPairs, setLabelPairs] = useState<string[]>([]);

  const createMutation = useMutation({
    mutationFn: (payload: { name: string; labels?: Record<string, string> }) =>
      api.createServiceAccount(namespace, payload),
    onSuccess: (created) => {
      queryClient.invalidateQueries({ queryKey: ['serviceaccounts', namespace] });
      addToast(`Service account ${created.name} created`, 'success');
      onSuccess(created);
    },
  });

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    const trimmed = name.trim();
    if (!trimmed || trimmed.length > 63 || !DNS1123_REGEX.test(trimmed)) {
      setNameError(
        'Name must be a valid DNS-1123 label (lowercase alphanumeric or "-", max 63 chars).',
      );
      return;
    }
    setNameError(null);
    const labels: Record<string, string> = {};
    labelPairs.forEach((pair) => {
      const [k, ...rest] = pair.split('=');
      if (k && rest.length > 0) labels[k.trim()] = rest.join('=').trim();
    });

    createMutation.mutate({
      name: trimmed,
      ...(Object.keys(labels).length > 0 ? { labels } : {}),
    });
  };

  const sections: FormSectionConfig[] = [
    {
      id: 'section-identity',
      title: 'Identity',
      description: `Kubernetes service account name in namespace "${namespace}".`,
      hasError: Boolean(nameError),
      render: () => (
        <div>
          <label
            htmlFor="sa-name"
            className="block text-[11px] font-display font-medium text-stone-500 dark:text-stone-400 uppercase tracking-wider mb-1.5"
          >
            Name
          </label>
          <input
            id="sa-name"
            type="text"
            value={name}
            onChange={(e) => {
              setName(e.target.value);
              if (nameError) setNameError(null);
            }}
            placeholder="e.g. agent-runner"
            className="block w-full px-3 py-2 rounded-lg border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-900 text-sm text-stone-700 dark:text-stone-200 font-mono"
          />
          {nameError && (
            <p className="mt-1 text-xs text-red-600 dark:text-red-400">{nameError}</p>
          )}
        </div>
      ),
    },
    {
      id: 'section-labels',
      title: 'Labels',
      description: 'Optional Kubernetes labels (key=value).',
      render: () => (
        <ListEditor
          variant="simple"
          values={labelPairs}
          onChange={setLabelPairs}
          placeholder="key=value"
          addLabel="Add Label"
        />
      ),
    },
  ];

  return (
    <FormShell
      kind="serviceaccount"
      mode="create"
      title="New Service Account"
      sections={sections}
      onSubmit={handleSubmit}
      onCancel={onCancel}
      submitLabel="Create"
      isSubmitting={createMutation.isPending}
      isDirty={Boolean(name || labelPairs.length > 0)}
      formError={
        createMutation.isError
          ? (createMutation.error as Error)?.message || 'Failed to create service account.'
          : null
      }
      compact
      className="max-w-xl"
    />
  );
}
