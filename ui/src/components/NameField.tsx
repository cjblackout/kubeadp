import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { api } from '../api/client';
import { useDebouncedValue } from '../hooks/useDebounce';
import { errorClass, hintClass, inputClass, invalidClass, monoInputClass } from '../lib/formStyles';
import FormField from './FormField';

const DNS_NAME_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;
export const nameError = (name: string): string | undefined =>
  name.trim() && !DNS_NAME_RE.test(name.trim()) ? 'Lowercase letters, digits and hyphens only.' : undefined;

interface NameFieldProps {
  id: string;
  nameId: string;
  resource: 'jobs' | 'agentsessions';
  namespace: string;
  agent: string;
  displayName: string;
  onDisplayNameChange: (value: string) => void;
  name: string;
  onNameChange: (value: string) => void;
  required?: boolean;
  placeholder: string;
  /** Names already taken on the agent. */
  taken?: string[];
  error?: string;
  nameError?: string;
}

/**
 * Display name, and the object name the server derives from it. The derived
 * name comes from the server, the console never repeats the rule; it can be
 * replaced by an own one.
 */
export default function NameField(props: NameFieldProps) {
  const { id, nameId, resource, namespace, agent, displayName, name, required, taken = [] } = props;
  const [own, setOwn] = useState(name !== '');
  const wanted = useDebouncedValue(displayName, 300).trim();
  const { data, error: previewError } = useQuery({
    queryKey: ['name-preview', namespace, resource, wanted, agent],
    queryFn: () => api.previewObjectName(namespace, resource, wanted, agent),
    enabled: !!agent && !!wanted && !own,
    retry: false,
  });
  const derived = wanted && agent ? data?.name : undefined;
  // A wrong character shows at once, not only after the first try to save.
  const problem = props.nameError ?? nameError(name);

  return (
    <FormField id={id} label="Display Name" required={required} error={props.error}>
      <input
        id={id}
        type="text"
        value={displayName}
        onChange={(e) => props.onDisplayNameChange(e.target.value)}
        placeholder={props.placeholder}
        className={props.error ? `${inputClass} ${invalidClass}` : inputClass}
      />
      {own ? (
        <div className="mt-2">
          <input
            id={nameId}
            type="text"
            value={name}
            onChange={(e) => props.onNameChange(e.target.value)}
            aria-label="Name"
            placeholder="Object name"
            className={problem ? `${monoInputClass} ${invalidClass}` : monoInputClass}
          />
          {problem ? (
            <p className={errorClass}>{problem}</p>
          ) : (
            <p className={hintClass}>
              Kubernetes object name.{' '}
              <button
                type="button"
                onClick={() => {
                  setOwn(false);
                  props.onNameChange('');
                }}
                className="font-medium text-stone-700 underline underline-offset-2"
              >
                Use Generated Name
              </button>
            </p>
          )}
        </div>
      ) : previewError ? (
        <p className={errorClass}>{previewError.message || 'The name could not be generated.'}</p>
      ) : derived && taken.includes(derived) ? (
        <p className={errorClass}>{`A session named "${derived}" already exists on this agent.`}</p>
      ) : (
        <p className={hintClass}>
          Name: {derived ? <code className="font-mono">{derived}</code> : 'generated'}{' · '}
          <button
            type="button"
            onClick={() => setOwn(true)}
            className="font-medium text-stone-700 underline underline-offset-2"
          >
            Set Name
          </button>
        </p>
      )}
    </FormField>
  );
}
