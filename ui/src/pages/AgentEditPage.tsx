import { useNavigate } from 'react-router-dom';
import api from '../api/client';
import AgentForm from '../components/AgentForm';
import ResourceEditPage from '../components/ResourceEditPage';

export default function AgentEditPage() {
  const navigate = useNavigate();
  return (
    <ResourceEditPage
      queryKeyPrefix="agent"
      resource="Agent"
      plural="Agents"
      basePath="/agents"
      fetchOne={(ns, name) => api.getAgent(ns, name)}
      renderForm={(agent) => (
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
      )}
    />
  );
}
