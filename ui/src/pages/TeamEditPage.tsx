import { useNavigate, useParams } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import api from '../api/client';
import TeamForm from '../components/TeamForm';
import { DetailSkeleton } from '../components/Skeleton';
import { ErrorState } from '../components/ErrorState';

function TeamEditPage() {
  const { namespace, group } = useParams<{ namespace: string; group: string }>();
  const navigate = useNavigate();

  const { data: team, isLoading, error } = useQuery({
    queryKey: ['team', namespace, group],
    queryFn: () => api.getTeam(namespace!, group!),
    enabled: !!namespace && !!group,
  });

  if (isLoading) return <DetailSkeleton />;

  if (!team) {
    return (
      <ErrorState
        error={error}
        resource="Team"
        notFoundDetail={`The team "${group}" in namespace "${namespace}" does not exist.`}
        breadcrumbs={[{ label: 'Teams', to: '/teams' }, { label: group || '' }]}
        backTo="/teams"
        backLabel="Teams"
      />
    );
  }

  return (
    <TeamForm
      mode="edit"
      initial={team}
      namespace={namespace}
      onSuccess={(teamName, ns) => navigate(`/teams/${ns}/${teamName}`)}
      onCancel={() => navigate(`/teams/${namespace}/${group}`)}
    />
  );
}

export default TeamEditPage;
