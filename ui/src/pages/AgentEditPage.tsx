import React from 'react';
import { useNavigate, useParams } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import api from '../api/client';
import AgentForm from '../components/AgentForm';
import { ErrorState } from '../components/ErrorState';

export default function AgentEditPage() {
  const { namespace = '', name = '' } = useParams<{ namespace: string; name: string }>();
  const navigate = useNavigate();

  const { data: agent, isLoading, isError, error, refetch } = useQuery({
    queryKey: ['agent', namespace, name],
    queryFn: () => api.getAgent(namespace, name),
    enabled: !!namespace && !!name,
  });

  if (isLoading) {
    return (
      <div className="bg-white dark:bg-stone-800/60 rounded-xl border border-stone-200 dark:border-stone-700 p-8 text-center text-sm text-stone-500">
        Loading agent...
      </div>
    );
  }

  if (isError || !agent) {
    return (
      <ErrorState
        error={error}
        resource="Agent"
        notFoundDetail={`The agent "${name}" in namespace "${namespace}" does not exist.`}
        breadcrumbs={[{ label: 'Agents', to: '/agents' }, { label: name || '' }]}
        backTo="/agents"
        backLabel="Agents"
        onRetry={() => refetch()}
      />
    );
  }

  return (
    <AgentForm
      mode="edit"
      initial={agent}
      breadcrumbs={[
        { label: 'Agents', to: '/agents' },
        { label: agent.name, to: `/agents/${agent.namespace}/${agent.name}` },
        { label: 'Edit' },
      ]}
      onSuccess={(saved) => navigate(`/agents/${saved.namespace}/${saved.name}`)}
      onCancel={() => navigate(`/agents/${agent.namespace}/${agent.name}`)}
    />
  );
}
