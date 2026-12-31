import { useNavigate, useSearchParams } from 'react-router-dom';
import TeamForm from '../components/TeamForm';

function TeamCreatePage() {
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const initialNamespace = searchParams.get('namespace') || undefined;

  return (
    <TeamForm
      mode="create"
      namespace={initialNamespace}
      onSuccess={(teamName, ns) => navigate(`/teams/${ns}/${teamName}`)}
      onCancel={() => navigate('/teams')}
    />
  );
}

export default TeamCreatePage;
