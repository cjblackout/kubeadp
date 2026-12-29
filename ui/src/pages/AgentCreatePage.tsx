import React from 'react';
import { useNavigate, useSearchParams } from 'react-router-dom';
import AgentForm from '../components/AgentForm';

export default function AgentCreatePage() {
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const initialTemplate = searchParams.get('template') ?? '';

  return (
    <AgentForm
      mode="create"
      initialTemplate={initialTemplate}
      initialNamespace={searchParams.get('namespace') || undefined}
      breadcrumbs={[
        { label: 'Agents', to: '/agents' },
        { label: 'New Agent' },
      ]}
      onSuccess={(agent) => navigate(`/agents/${agent.namespace}/${agent.name}`)}
      onCancel={() => navigate('/agents')}
    />
  );
}
