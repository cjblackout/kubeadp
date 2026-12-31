import { useQuery } from '@tanstack/react-query';
import api from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import FormField from './FormField';
import Select from './Select';

interface NamespaceFieldProps {
  id: string;
  value: string;
  onChange: (namespace: string) => void;
  isEdit: boolean;
  hint?: string;
}

/**
 * Where a new object is created. The console asks only while it shows all
 * namespaces; otherwise the chosen one is meant.
 */
export default function NamespaceField({ id, value, onChange, isEdit, hint }: NamespaceFieldProps) {
  const { isAllNamespaces, namespace } = useNamespace();
  const { data } = useQuery({ queryKey: ['namespaces'], queryFn: () => api.getNamespaces(), enabled: !isEdit });
  if (!isEdit && !isAllNamespaces && namespace === value) return null;
  return (
    <FormField id={id} label="Namespace" hint={isEdit ? 'Immutable after creation.' : hint}>
      <Select
        id={id}
        value={value}
        onChange={onChange}
        options={[...new Set([value, ...(data?.namespaces ?? [])])].map((ns) => ({ value: ns, label: ns }))}
        disabled={isEdit}
      />
    </FormField>
  );
}
