import { useNavigate } from 'react-router-dom';
import AgentTemplateForm from '../components/AgentTemplateForm';

function AgentTemplateCreatePage() {
  const navigate = useNavigate();

  return (
    <AgentTemplateForm
      mode="create"
      onSuccess={(tmpl) => navigate(`/templates/${tmpl.namespace}/${tmpl.name}`)}
      onCancel={() => navigate('/templates')}
    />
  );
}

export default AgentTemplateCreatePage;
