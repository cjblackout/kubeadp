import { useNavigate } from 'react-router-dom';
import api from '../api/client';
import AgentTemplateForm from '../components/AgentTemplateForm';
import ResourceEditPage from '../components/ResourceEditPage';

export default function AgentTemplateEditPage() {
  const navigate = useNavigate();
  return (
    <ResourceEditPage
      queryKeyPrefix="agent-template"
      resource="Template"
      plural="Templates"
      basePath="/templates"
      notFoundNoun="agent template"
      fetchOne={(ns, name) => api.getAgentTemplate(ns, name)}
      renderForm={(tmpl) => (
        <AgentTemplateForm
          mode="edit"
          initial={tmpl}
          onSuccess={(updated) => navigate(`/templates/${updated.namespace}/${updated.name}`)}
          onCancel={() => navigate(`/templates/${tmpl.namespace}/${tmpl.name}`)}
        />
      )}
    />
  );
}
