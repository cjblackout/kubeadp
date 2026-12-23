import { useNavigate, useParams } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import api from '../api/client';
import CronJobForm from '../components/CronJobForm';
import { DetailSkeleton } from '../components/Skeleton';
import { ErrorState } from '../components/ErrorState';

function CronJobEditPage() {
  const { namespace, name } = useParams<{ namespace: string; name: string }>();
  const navigate = useNavigate();

  const { data: cronJob, isLoading, error } = useQuery({
    queryKey: ['cronjob', namespace, name],
    queryFn: () => api.getCronJob(namespace!, name!),
    enabled: !!namespace && !!name,
  });

  if (isLoading) return <DetailSkeleton />;

  if (!cronJob) {
    return (
      <ErrorState
        error={error}
        resource="CronJob"
        notFoundDetail={`The CronJob "${name}" in namespace "${namespace}" does not exist.`}
        breadcrumbs={[{ label: 'Scheduled Jobs', to: '/cronjobs' }, { label: name || '' }]}
        backTo="/cronjobs"
        backLabel="Scheduled Jobs"
      />
    );
  }

  return (
    <CronJobForm
      mode="edit"
      initial={cronJob}
      onSuccess={(updated) => navigate(`/cronjobs/${updated.namespace}/${updated.name}`)}
      onCancel={() => navigate(`/cronjobs/${cronJob.namespace}/${cronJob.name}`)}
    />
  );
}

export default CronJobEditPage;
