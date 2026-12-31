import { useNavigate } from 'react-router-dom';
import api from '../api/client';
import ProjectForm from '../components/ProjectForm';
import ResourceEditPage from '../components/ResourceEditPage';

export default function ProjectEditPage() {
  const navigate = useNavigate();
  return (
    <ResourceEditPage
      queryKeyPrefix="project"
      resource="Project"
      plural="Projects"
      basePath="/projects"
      fetchOne={(ns, name) => api.getProject(ns, name)}
      renderForm={(project) => (
        <ProjectForm
          mode="edit"
          initial={project}
          onSuccess={(updated, ns) => navigate(`/projects/${ns}/${updated.name}`)}
          onCancel={() => navigate(`/projects/${project.namespace}/${project.name}`)}
        />
      )}
    />
  );
}
