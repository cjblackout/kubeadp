import { useNavigate } from 'react-router-dom';
import api from '../api/client';
import CronJobForm from '../components/CronJobForm';
import ResourceEditPage from '../components/ResourceEditPage';

export default function CronJobEditPage() {
  const navigate = useNavigate();
  return (
    <ResourceEditPage
      queryKeyPrefix="cronjob"
      resource="Cron Job"
      plural="Cron Jobs"
      basePath="/cronjobs"
      fetchOne={(ns, name) => api.getCronJob(ns, name)}
      renderForm={(cronJob) => (
        <CronJobForm
          mode="edit"
          initial={cronJob}
          onSuccess={(updated) => navigate(`/cronjobs/${updated.namespace}/${updated.name}`)}
          onCancel={() => navigate(`/cronjobs/${cronJob.namespace}/${cronJob.name}`)}
        />
      )}
    />
  );
}
