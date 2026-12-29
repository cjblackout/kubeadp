import { useNavigate, useSearchParams } from 'react-router-dom';
import ProjectForm from '../components/ProjectForm';

function ProjectCreatePage() {
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();

  return (
    <ProjectForm
      mode="create"
      namespace={searchParams.get('namespace') || undefined}
      onSuccess={(proj, ns) => navigate(`/projects/${ns}/${proj.name}`)}
      onCancel={() => navigate('/projects')}
    />
  );
}

export default ProjectCreatePage;
