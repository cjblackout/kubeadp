import { useNavigate } from 'react-router-dom';
import CronJobForm from '../components/CronJobForm';

function CronJobCreatePage() {
  const navigate = useNavigate();

  return (
    <CronJobForm
      mode="create"
      onSuccess={(cj) => navigate(`/cronjobs/${cj.namespace}/${cj.name}`)}
      onCancel={() => navigate('/cronjobs')}
    />
  );
}

export default CronJobCreatePage;
