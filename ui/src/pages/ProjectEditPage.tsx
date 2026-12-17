import { useNavigate, useParams } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import api from '../api/client';
import ProjectForm from '../components/ProjectForm';
import { DetailSkeleton } from '../components/Skeleton';
import { ErrorState } from '../components/ErrorState';

function ProjectEditPage() {
  const { namespace, name } = useParams<{ namespace: string; name: string }>();
  const navigate = useNavigate();

  const { data: project, isLoading, error } = useQuery({
    queryKey: ['project', namespace, name],
    queryFn: () => api.getProject(namespace!, name!),
    enabled: !!namespace && !!name,
  });

  if (isLoading) return <DetailSkeleton />;

  if (!project) {
    return (
      <ErrorState
        error={error}
        resource="Project"
        notFoundDetail={`The project "${name}" in namespace "${namespace}" does not exist.`}
        breadcrumbs={[{ label: 'Projects', to: '/projects' }, { label: name || '' }]}
        backTo="/projects"
        backLabel="Projects"
      />
    );
  }

  return (
    <ProjectForm
      mode="edit"
      initial={project}
      onSuccess={(updated, ns) => navigate(`/projects/${ns}/${updated.name}`)}
      onCancel={() => navigate(`/projects/${project.namespace}/${project.name}`)}
    />
  );
}

export default ProjectEditPage;
