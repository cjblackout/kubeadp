import { useQuery } from '@tanstack/react-query';
import { api } from '../api/client';
import { choices } from './Choice';
import ListEditor from './ListEditor';

interface PullSecretsEditorProps {
  id: string;
  /** Without a namespace, as in the settings of the cluster, the names are typed. */
  namespace?: string;
  values: string[];
  onChange: (names: string[]) => void;
}

/** Secrets with the credentials of an image registry. */
export default function PullSecretsEditor({ id, namespace, values, onChange }: PullSecretsEditorProps) {
  const { data } = useQuery({
    queryKey: ['reference-picker', 'secret', namespace],
    queryFn: async () => (await api.listReferences(namespace!, 'secrets')).items ?? [],
    enabled: Boolean(namespace),
    retry: false,
    staleTime: 30_000,
  });
  return (
    <ListEditor id={id} values={values} onChange={onChange} options={choices(data ?? [])} placeholder="registry-secret" addLabel="Add Secret" mono />
  );
}
