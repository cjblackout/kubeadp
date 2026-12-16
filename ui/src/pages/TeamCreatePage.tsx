import { useNavigate } from 'react-router-dom';
import TeamForm from '../components/TeamForm';

function TeamCreatePage() {
  const navigate = useNavigate();

  return (
    <TeamForm
      mode="create"
      onSuccess={(teamName, ns) => navigate(`/teams/${ns}/${teamName}`)}
      onCancel={() => navigate('/teams')}
    />
  );
}

export default TeamCreatePage;
