import { useQuery } from '@tanstack/react-query';
import { api } from '../api/client';
import Choice, { choices } from './Choice';

interface KeyPickerProps {
  id?: string;
  kind: 'secret' | 'configmap';
  namespace?: string;
  /** Name of the Secret or ConfigMap. */
  name?: string;
  value: string;
  onChange: (key: string) => void;
  /** Label of the empty choice, when a key is optional. */
  emptyLabel?: string;
  example?: string;
  disabled?: boolean;
  'aria-label'?: string;
}

/** One key of a Secret or ConfigMap. Only the names of the keys are read. */
export default function KeyPicker({ kind, namespace, name, ...choice }: KeyPickerProps) {
  const { data, isLoading } = useQuery({
    queryKey: ['reference-keys', kind, namespace, name],
    queryFn: () => api.listReferenceKeys(namespace!, kind === 'secret' ? 'secrets' : 'configmaps', name!),
    enabled: Boolean(namespace && name),
    retry: false,
    staleTime: 30_000,
  });
  return <Choice {...choice} options={choices(data?.items ?? [])} loading={isLoading} placeholder="Select a key" />;
}
