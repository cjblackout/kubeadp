import { useNavigate } from 'react-router-dom';
import JobForm from '../components/JobForm';

function JobCreatePage() {
  const navigate = useNavigate();

  return (
    <JobForm
      onSuccess={(job) => navigate(`/jobs/${job.namespace}/${job.name}`)}
      onCancel={() => navigate('/jobs')}
    />
  );
}

export default JobCreatePage;
