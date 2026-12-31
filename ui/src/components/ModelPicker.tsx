// Copyright Contributors to the kubeadp project

import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { api } from '../api/client';
import { monoInputClass } from '../lib/formStyles';
import Choice, { choices } from './Choice';
import FormField from './FormField';
import Select from './Select';

interface ModelPickerProps {
  id: string;
  namespace: string;
  /** Name of the agent that runs the job or session. */
  agent?: string;
  value: string;
  onChange: (model: string) => void;
  error?: string;
}

const OTHER = '__other__';

/**
 * The mandatory model of a job or session: a dropdown of the models the agent
 * knows. "Other" takes a name, for an agent that cannot list its models
 * (suspended, not signed in) or a model it does not list.
 */
export default function ModelPicker({ id, namespace, agent, value, onChange, error }: ModelPickerProps) {
  const [other, setOther] = useState(false);
  const { data, isLoading } = useQuery({
    queryKey: ['agent-models', namespace, agent],
    queryFn: () => api.getAgentWorkerModels(namespace, agent!),
    enabled: Boolean(agent),
    retry: false,
    staleTime: 60_000,
  });
  const models = Array.isArray(data) ? data : [];
  const listed = models.some((m) => m.id === value);
  const typing = Boolean(agent) && !isLoading && !listed && (other || value !== '');

  return (
    <FormField
      id={id}
      label="Model"
      required
      error={error}
      hint={agent && !isLoading && models.length === 0 ? 'The model list of the agent is unavailable. Select Other to enter a model.' : undefined}
    >
      <Select
        id={id}
        value={typing ? OTHER : value}
        onChange={(next) => {
          setOther(next === OTHER);
          onChange(next === OTHER ? '' : next);
        }}
        options={[
          ...models.map((m) => ({
            value: m.id,
            label: m.name && m.name !== m.id ? `${m.name} (${m.id})` : m.id,
          })),
          { value: OTHER, label: 'Other' },
        ]}
        placeholder={!agent ? 'Select an agent first' : isLoading ? 'Loading models' : 'Select a model'}
        disabled={!agent || isLoading}
        required
      />
      {typing && (
        <input
          type="text"
          value={value}
          onChange={(e) => onChange(e.target.value)}
          required
          placeholder="Model name"
          aria-label="Model name"
          className={`${monoInputClass} mt-1.5`}
        />
      )}
    </FormField>
  );
}

/** A model that may stay empty; without an agent to ask, its name is typed. */
export function OptionalModelPicker({ id, namespace, agent, value, onChange }: Omit<ModelPickerProps, 'error'>) {
  const { data, isLoading } = useQuery({
    queryKey: ['agent-models', namespace, agent],
    queryFn: () => api.getAgentWorkerModels(namespace, agent!),
    enabled: Boolean(agent),
    retry: false,
    staleTime: 60_000,
  });
  return (
    <Choice id={id} value={value} onChange={onChange} options={choices((Array.isArray(data) ? data : []).map((m) => m.id))} emptyLabel="Default" loading={isLoading} />
  );
}
