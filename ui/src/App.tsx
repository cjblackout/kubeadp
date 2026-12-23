import { BrowserRouter, Routes, Route, Navigate } from 'react-router-dom';
import AuthGate from './components/AuthGate';
import Layout from './components/Layout';
import { NamespaceProvider } from './contexts/NamespaceContext';
import DashboardPage from './pages/DashboardPage';
import JobsPage from './pages/JobsPage';
import JobDetailPage from './pages/JobDetailPage';
import JobCreatePage from './pages/JobCreatePage';
import AgentsPage from './pages/AgentsPage';
import AgentDetailPage from './pages/AgentDetailPage';
import AgentEditPage from './pages/AgentEditPage';
import AgentCreatePage from './pages/AgentCreatePage';
import AgentTemplatesPage from './pages/AgentTemplatesPage';
import AgentTemplateDetailPage from './pages/AgentTemplateDetailPage';
import AgentTemplateCreatePage from './pages/AgentTemplateCreatePage';
import AgentTemplateEditPage from './pages/AgentTemplateEditPage';
import SessionsPage from './pages/SessionsPage';
import SessionCreatePage from './pages/SessionCreatePage';
import SessionsRedirectPage from './pages/SessionsRedirectPage';
import TeamsPage from './pages/TeamsPage';
import AgentMessagingPage from './pages/AgentMessagingPage';
import TeamDetailPage from './pages/TeamDetailPage';
import TeamEditPage from './pages/TeamEditPage';
import { ProjectsPage } from './pages/ProjectsPage';
import ProjectCreatePage from './pages/ProjectCreatePage';
import ProjectEditPage from './pages/ProjectEditPage';
import { ProjectDetailPage } from './pages/ProjectDetailPage';
import TeamCreatePage from './pages/TeamCreatePage';
import RegistriesPage from './pages/RegistriesPage';
import RegistryCreatePage from './pages/RegistryCreatePage';
import RegistryEditPage from './pages/RegistryEditPage';
import RegistryDetailPage from './pages/RegistryDetailPage';
import RegistryAssemblePage from './pages/RegistryAssemblePage';
import CronJobsPage from './pages/CronJobsPage';
import CronJobCreatePage from './pages/CronJobCreatePage';
import CronJobEditPage from './pages/CronJobEditPage';
import CronJobDetailPage from './pages/CronJobDetailPage';
import ConfigPage from './pages/ConfigPage';
import LogsPage from './pages/LogsPage';
import NotFoundPage from './pages/NotFoundPage';
import ShareTerminalPage from './pages/ShareTerminalPage';

function App() {
  return (
    <BrowserRouter>
      <NamespaceProvider>
      <Routes>
        {/* Share terminal — standalone page, no admin Layout */}
        <Route path="s/:token" element={<ShareTerminalPage />} />

        {/* Admin UI — full Layout with sidebar, protected by AuthGate */}
        <Route
          path="/"
          element={
            <AuthGate>
              <Layout />
            </AuthGate>
          }
        >
          <Route index element={<DashboardPage />} />
          <Route path="jobs" element={<JobsPage />} />
          <Route path="jobs/create" element={<JobCreatePage />} />
          <Route path="jobs/:namespace/:name" element={<JobDetailPage />} />
          <Route path="cronjobs" element={<CronJobsPage />} />
          <Route path="cronjobs/create" element={<CronJobCreatePage />} />
          <Route path="cronjobs/:namespace/:name" element={<CronJobDetailPage />} />
          <Route path="cronjobs/:namespace/:name/edit" element={<CronJobEditPage />} />
          <Route path="agents" element={<AgentsPage />} />
          <Route path="agents/create" element={<AgentCreatePage />} />
          <Route path="agents/:namespace/:name" element={<AgentDetailPage />} />
          <Route path="agents/:namespace/:name/edit" element={<AgentEditPage />} />
          <Route path="service-accounts" element={<Navigate to="/agents" replace />} />
          <Route path="teams" element={<TeamsPage />} />
          <Route path="messaging" element={<AgentMessagingPage />} />
          <Route path="a2a" element={<Navigate to="/messaging" replace />} />
          <Route path="teams/create" element={<TeamCreatePage />} />
          <Route path="teams/new" element={<TeamCreatePage />} />
          <Route path="teams/:namespace/:group" element={<TeamDetailPage />} />
          <Route path="teams/:namespace/:group/edit" element={<TeamEditPage />} />
          <Route path="projects" element={<ProjectsPage />} />
          <Route path="projects/create" element={<ProjectCreatePage />} />
          <Route path="projects/new" element={<ProjectCreatePage />} />
          <Route path="projects/:namespace/:name" element={<ProjectDetailPage />} />
          <Route path="projects/:namespace/:name/edit" element={<ProjectEditPage />} />
          <Route path="templates" element={<AgentTemplatesPage />} />
          <Route path="templates/create" element={<AgentTemplateCreatePage />} />
          <Route path="templates/:namespace/:name" element={<AgentTemplateDetailPage />} />
          <Route path="templates/:namespace/:name/edit" element={<AgentTemplateEditPage />} />
          <Route path="sessions" element={<SessionsPage />} />
          <Route path="sessions/create" element={<SessionCreatePage />} />
          <Route path="sessions/:namespace/:name" element={<SessionsRedirectPage />} />
          <Route path="registries" element={<RegistriesPage />} />
          <Route path="registries/create" element={<RegistryCreatePage />} />
          <Route path="registries/:namespace/:name/assemble" element={<RegistryAssemblePage />} />
          <Route path="registries/:namespace/:name/edit" element={<RegistryEditPage />} />
          <Route path="registries/:namespace/:name" element={<RegistryDetailPage />} />
          <Route path="config" element={<ConfigPage />} />
          <Route path="logs" element={<LogsPage />} />
          <Route path="*" element={<NotFoundPage />} />
        </Route>
      </Routes>
      </NamespaceProvider>
    </BrowserRouter>
  );
}

export default App;
