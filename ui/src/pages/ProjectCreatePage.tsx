import { useNavigate } from 'react-router-dom';
import ProjectForm from '../components/ProjectForm';

function ProjectCreatePage() {
  const navigate = useNavigate();

  return (
    <ProjectForm
      mode="create"
      onSuccess={(proj, ns) => navigate(`/projects/${ns}/${proj.name}`)}
      onCancel={() => navigate('/projects')}
    />
  );
}

export default ProjectCreatePage;
