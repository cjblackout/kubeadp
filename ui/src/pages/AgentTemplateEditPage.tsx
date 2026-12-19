import { useNavigate, useParams } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import api from '../api/client';
import AgentTemplateForm from '../components/AgentTemplateForm';
import { DetailSkeleton } from '../components/Skeleton';
import { ErrorState } from '../components/ErrorState';

function AgentTemplateEditPage() {
  const { namespace, name } = useParams<{ namespace: string; name: string }>();
  const navigate = useNavigate();

  const { data: tmpl, isLoading, error } = useQuery({
    queryKey: ['agent-template', namespace, name],
    queryFn: () => api.getAgentTemplate(namespace!, name!),
    enabled: !!namespace && !!name,
  });

  if (isLoading) return <DetailSkeleton />;

  if (!tmpl) {
    return (
      <ErrorState
        error={error}
        resource="Agent Template"
        notFoundDetail={`The agent template "${name}" in namespace "${namespace}" does not exist.`}
        breadcrumbs={[{ label: 'Agent Templates', to: '/templates' }, { label: name || '' }]}
        backTo="/templates"
        backLabel="Agent Templates"
      />
    );
  }

  return (
    <AgentTemplateForm
      mode="edit"
      initial={tmpl}
      onSuccess={(updated) => navigate(`/templates/${updated.namespace}/${updated.name}`)}
      onCancel={() => navigate(`/templates/${tmpl.namespace}/${tmpl.name}`)}
    />
  );
}

export default AgentTemplateEditPage;
