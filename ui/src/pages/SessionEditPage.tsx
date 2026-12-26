// Copyright Contributors to the kubeadp project

import { useNavigate, useParams } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import api from '../api/client';
import SessionForm from '../components/SessionForm';
import { DetailSkeleton } from '../components/Skeleton';
import { ErrorState } from '../components/ErrorState';

export default function SessionEditPage() {
  const { namespace, name } = useParams<{ namespace: string; name: string }>();
  const navigate = useNavigate();
  const { data: session, isLoading, error } = useQuery({
    queryKey: ['agentsession', namespace, name],
    queryFn: () => api.getAgentSession(namespace!, name!),
    enabled: !!namespace && !!name,
  });

  if (isLoading) return <DetailSkeleton />;
  if (!session) {
    return (
      <ErrorState
        error={error}
        resource="Session"
        notFoundDetail={`The session "${name}" in namespace "${namespace}" does not exist.`}
        breadcrumbs={[{ label: 'Sessions', to: '/sessions' }, { label: name || '' }]}
        backTo="/sessions"
        backLabel="Sessions"
      />
    );
  }

  const back = () => navigate(`/agents/${session.namespace}/${session.agentName}?session=${encodeURIComponent(session.name)}`);
  return (
    <SessionForm
      mode="edit"
      initial={session}
      namespace={session.namespace}
      breadcrumbs={[{ label: 'Sessions', to: '/sessions' }, { label: session.displayName || session.name }, { label: 'Edit' }]}
      onSuccess={back}
      onCancel={back}
    />
  );
}
