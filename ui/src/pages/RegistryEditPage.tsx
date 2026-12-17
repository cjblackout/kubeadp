import { useNavigate, useParams } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import api from '../api/client';
import RegistryForm from '../components/RegistryForm';
import { DetailSkeleton } from '../components/Skeleton';
import { ErrorState } from '../components/ErrorState';

function RegistryEditPage() {
  const { namespace, name } = useParams<{ namespace: string; name: string }>();
  const navigate = useNavigate();

  const { data: registry, isLoading, error } = useQuery({
    queryKey: ['registry', namespace, name],
    queryFn: () => api.getRegistry(namespace!, name!),
    enabled: !!namespace && !!name,
  });

  if (isLoading) return <DetailSkeleton />;

  if (!registry) {
    return (
      <ErrorState
        error={error}
        resource="Registry"
        notFoundDetail={`The registry "${name}" in namespace "${namespace}" does not exist.`}
        breadcrumbs={[{ label: 'Registries', to: '/registries' }, { label: name || '' }]}
        backTo="/registries"
        backLabel="Registries"
      />
    );
  }

  return (
    <RegistryForm
      mode="edit"
      initial={registry}
      onSuccess={(updated) => navigate(`/registries/${updated.namespace}/${updated.name}`)}
      onCancel={() => navigate(`/registries/${registry.namespace}/${registry.name}`)}
    />
  );
}

export default RegistryEditPage;
