import { useNavigate } from 'react-router-dom';
import RegistryForm from '../components/RegistryForm';

function RegistryCreatePage() {
  const navigate = useNavigate();

  return (
    <RegistryForm
      mode="create"
      onSuccess={(reg) => navigate(`/registries/${reg.namespace}/${reg.name}`)}
      onCancel={() => navigate('/registries')}
    />
  );
}

export default RegistryCreatePage;
