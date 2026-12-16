import React from 'react';
import { useNavigate } from 'react-router-dom';
import SessionForm from '../components/SessionForm';

export default function SessionCreatePage() {
  const navigate = useNavigate();

  return (
    <SessionForm
      mode="create"
      breadcrumbs={[
        { label: 'Sessions', to: '/sessions' },
        { label: 'New Session' },
      ]}
      onSuccess={(session) =>
        navigate(`/agents/${session.namespace}/${session.agentName}?session=${encodeURIComponent(session.name)}`)
      }
      onCancel={() => navigate('/sessions')}
    />
  );
}
