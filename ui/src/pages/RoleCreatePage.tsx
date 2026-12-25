// Copyright Contributors to the kubeadp project
import { useNavigate, useSearchParams } from 'react-router-dom';
import RoleForm from '../components/RoleForm';
import { roleDetailPath } from '../utils/roleRoutes';

export default function RoleCreatePage() {
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const initialNamespace = searchParams.get('namespace') || undefined;

  return (
    <RoleForm
      mode="create"
      namespace={initialNamespace}
      onSuccess={(item) => navigate(roleDetailPath(item))}
      onCancel={() => navigate('/roles')}
    />
  );
}
