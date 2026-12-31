import { BrowserRouter, Routes, Route, Navigate } from 'react-router-dom';
import AuthGate from './components/AuthGate';
import Layout from './components/Layout';
import { NamespaceProvider } from './contexts/NamespaceContext';
import DashboardPage from './pages/DashboardPage';
import ResourceFormPage from './pages/ResourceFormPage';
import ResourceListPage from './pages/ResourceListPage';
import { agentsKind } from './pages/kinds/agents';
import { cronjobsKind } from './pages/kinds/cronjobs';
import { jobsKind } from './pages/kinds/jobs';
import { projectsKind } from './pages/kinds/projects';
import { rolesKind } from './pages/kinds/roles';
import { sessionsKind } from './pages/kinds/sessions';
import { teamsKind } from './pages/kinds/teams';
import { templatesKind } from './pages/kinds/templates';
import JobDetailPage from './pages/JobDetailPage';
import AgentDetailPage from './pages/AgentDetailPage';
import AgentTemplateDetailPage from './pages/AgentTemplateDetailPage';
import SessionsRedirectPage from './pages/SessionsRedirectPage';
import AgentMessagingPage from './pages/AgentMessagingPage';
import TeamDetailPage from './pages/TeamDetailPage';
import { ProjectDetailPage } from './pages/ProjectDetailPage';
import CronJobDetailPage from './pages/CronJobDetailPage';
import ConfigPage from './pages/ConfigPage';
import LogsPage from './pages/LogsPage';
import RoleDetailPage from './pages/RoleDetailPage';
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
          <Route path="jobs" element={<ResourceListPage spec={jobsKind} />} />
          <Route path="jobs/create" element={<ResourceFormPage spec={jobsKind} mode="create" />} />
          <Route path="jobs/:namespace/:name" element={<JobDetailPage />} />
          <Route path="cronjobs" element={<ResourceListPage spec={cronjobsKind} />} />
          <Route path="cronjobs/create" element={<ResourceFormPage spec={cronjobsKind} mode="create" />} />
          <Route path="cronjobs/:namespace/:name" element={<CronJobDetailPage />} />
          <Route path="cronjobs/:namespace/:name/edit" element={<ResourceFormPage spec={cronjobsKind} mode="edit" />} />
          <Route path="agents" element={<ResourceListPage spec={agentsKind} />} />
          <Route path="agents/create" element={<ResourceFormPage spec={agentsKind} mode="create" />} />
          <Route path="agents/:namespace/:name" element={<AgentDetailPage />} />
          <Route path="agents/:namespace/:name/edit" element={<ResourceFormPage spec={agentsKind} mode="edit" />} />
          <Route path="service-accounts" element={<Navigate to="/agents" replace />} />
          <Route path="teams" element={<ResourceListPage spec={teamsKind} />} />
          <Route path="messaging" element={<AgentMessagingPage />} />
          <Route path="a2a" element={<Navigate to="/messaging" replace />} />
          <Route path="teams/create" element={<ResourceFormPage spec={teamsKind} mode="create" />} />
          <Route path="teams/:namespace/:group" element={<TeamDetailPage />} />
          <Route path="teams/:namespace/:group/edit" element={<ResourceFormPage spec={teamsKind} mode="edit" />} />
          <Route path="projects" element={<ResourceListPage spec={projectsKind} />} />
          <Route path="projects/create" element={<ResourceFormPage spec={projectsKind} mode="create" />} />
          <Route path="projects/:namespace/:name" element={<ProjectDetailPage />} />
          <Route path="projects/:namespace/:name/edit" element={<ResourceFormPage spec={projectsKind} mode="edit" />} />
          <Route path="templates" element={<ResourceListPage spec={templatesKind} />} />
          <Route path="templates/create" element={<ResourceFormPage spec={templatesKind} mode="create" />} />
          <Route path="templates/:namespace/:name" element={<AgentTemplateDetailPage />} />
          <Route path="templates/:namespace/:name/edit" element={<ResourceFormPage spec={templatesKind} mode="edit" />} />
          <Route path="sessions" element={<ResourceListPage spec={sessionsKind} />} />
          <Route path="sessions/create" element={<ResourceFormPage spec={sessionsKind} mode="create" />} />
          <Route path="sessions/:namespace/:name/edit" element={<ResourceFormPage spec={sessionsKind} mode="edit" />} />
          <Route path="sessions/:namespace/:name" element={<SessionsRedirectPage />} />
          <Route path="config" element={<ConfigPage />} />
          <Route path="logs" element={<LogsPage />} />
          <Route path="roles" element={<ResourceListPage spec={rolesKind} />} />
          <Route path="roles/create" element={<ResourceFormPage spec={rolesKind} mode="create" />} />
          <Route path="roles/cluster/:name" element={<RoleDetailPage />} />
          <Route path="roles/cluster/:name/edit" element={<ResourceFormPage spec={rolesKind} mode="edit" />} />
          <Route path="roles/:namespace/:name" element={<RoleDetailPage />} />
          <Route path="roles/:namespace/:name/edit" element={<ResourceFormPage spec={rolesKind} mode="edit" />} />
          <Route path="*" element={<NotFoundPage />} />
        </Route>
      </Routes>
      </NamespaceProvider>
    </BrowserRouter>
  );
}

export default App;
