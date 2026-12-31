import { useNavigate } from 'react-router-dom';
import api from '../api/client';
import TeamForm from '../components/TeamForm';
import ResourceEditPage from '../components/ResourceEditPage';

export default function TeamEditPage() {
  const navigate = useNavigate();
  return (
    <ResourceEditPage
      queryKeyPrefix="team"
      resource="Team"
      plural="Teams"
      basePath="/teams"
      nameParam="group"
      fetchOne={(ns, group) => api.getTeam(ns, group)}
      renderForm={(team, { namespace, name: group }) => (
        <TeamForm
          mode="edit"
          initial={team}
          namespace={namespace}
          onSuccess={(teamName, ns) => navigate(`/teams/${ns}/${teamName}`)}
          onCancel={() => navigate(`/teams/${namespace}/${group}`)}
        />
      )}
    />
  );
}
