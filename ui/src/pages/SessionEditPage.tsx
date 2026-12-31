// Copyright Contributors to the kubeadp project

import { useNavigate } from 'react-router-dom';
import api from '../api/client';
import SessionForm from '../components/SessionForm';
import ResourceEditPage from '../components/ResourceEditPage';

export default function SessionEditPage() {
  const navigate = useNavigate();
  return (
    <ResourceEditPage
      queryKeyPrefix="agentsession"
      resource="Session"
      plural="Sessions"
      basePath="/sessions"
      fetchOne={(ns, name) => api.getAgentSession(ns, name)}
      renderForm={(session) => {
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
      }}
    />
  );
}
