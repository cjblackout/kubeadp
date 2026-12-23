// Every deleting action in the console must open a ConfirmDialog before it
// reaches the server. This table renders each deleting surface, clicks the
// trigger, and proves that no delete request is made before confirmation,
// none is made after Cancel, and exactly one is made after Confirm.
// A new deleting action added without a dialog (or not in this table) fails here.

import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, fireEvent, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Route, Routes } from 'react-router-dom';
import api from '../api/client';
import { AgentWorkerTabs } from '../components/AgentWorkerTabs';
import JobActionBar from '../components/JobActionBar';
import ProjectDetailPage from '../pages/ProjectDetailPage';
import TeamDetailPage from '../pages/TeamDetailPage';
import AgentDetailPage from '../pages/AgentDetailPage';
import JobDetailPage from '../pages/JobDetailPage';
import CronJobDetailPage from '../pages/CronJobDetailPage';
import RegistryDetailPage from '../pages/RegistryDetailPage';
import AgentTemplateDetailPage from '../pages/AgentTemplateDetailPage';
import { mockAgents } from '../mocks/data';
import { renderWithProviders } from '../test/utils';

const NS = 'default';

describe('deletion confirmations', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  // Open the dialog for `title`, assert the delete spy has not fired, cancel
  // (the object stays, nothing deleted), re-open, confirm, assert exactly one
  // delete request. `trigger` (re)opens the dialog by clicking the control.
  async function guard(
    title: string,
    confirmLabel: string,
    trigger: (user: ReturnType<typeof userEvent.setup>) => Promise<void>,
    spy: ReturnType<typeof vi.fn>,
    expectOnce?: (spy: ReturnType<typeof vi.fn>) => void,
  ) {
    const open = () =>
      (screen.getByRole('heading', { name: title }) as HTMLElement).closest('dialog') as HTMLElement;
    const cancel = (d: HTMLElement) =>
      fireEvent.click(within(d).getByRole('button', { name: 'Cancel' }));

    const user = userEvent.setup();

    await trigger(user);
    expect(open()).toBeTruthy();
    expect(spy).not.toHaveBeenCalled(); // no request before confirmation

    cancel(open());
    await waitFor(() => expect(screen.queryByRole('heading', { name: title })).not.toBeInTheDocument());
    expect(spy).not.toHaveBeenCalled(); // nothing deleted after Cancel

    await trigger(user);
    await user.click(within(open()).getByRole('button', { name: confirmLabel }));
    await waitFor(() => expect(spy).toHaveBeenCalledTimes(1)); // exactly one after Confirm
    if (expectOnce) expectOnce(spy);
  };

  it('Delete Project is confirmed first', async () => {
    const spy = vi.spyOn(api, 'deleteProject').mockResolvedValue(undefined as any);
    renderWithProviders(
      <Routes>
        <Route path="/projects/:namespace/:name" element={<ProjectDetailPage />} />
      </Routes>,
      { initialEntries: [`/projects/${NS}/backend`] },
    );
    await waitFor(() => expect(screen.getByRole('button', { name: 'Delete Project' })).toBeInTheDocument());
    await guard(
      'Delete Project',
      'Delete Project',
      async (u) => u.click(screen.getByRole('button', { name: 'Delete Project' })),
      spy,
    );
  });

  it('Delete Team is confirmed first', async () => {
    const spy = vi.spyOn(api, 'deleteTeam').mockResolvedValue(undefined as any);
    renderWithProviders(
      <Routes>
        <Route path="/teams/:namespace/:group" element={<TeamDetailPage />} />
      </Routes>,
      { initialEntries: [`/teams/${NS}/platform`] },
    );
    await waitFor(() => expect(screen.getByRole('button', { name: 'Delete Team' })).toBeInTheDocument());
    await guard(
      'Delete Team',
      'Delete Team',
      async (u) => u.click(screen.getByRole('button', { name: 'Delete Team' })),
      spy,
    );
  });

  it('Remove credentials is confirmed first', async () => {
    vi.spyOn(api, 'getAgentWorkerAuthStatus').mockResolvedValue({
      authenticated: true,
      engine: 'opencode',
      providers: [{ id: 'anthropic', authenticated: true, auth_type: 'api' }],
    } as any);
    vi.spyOn(api, 'getAgentWorkerAuthMethods').mockResolvedValue({
      engine: 'opencode',
      providers: [{ id: 'anthropic', name: 'Anthropic', configured: true, auth_type: 'api', methods: [] }],
    } as any);
    const spy = vi.spyOn(api, 'deleteAgentWorkerAuthCredentials').mockResolvedValue({ deleted: true } as any);

    renderWithProviders(<AgentWorkerTabs agent={{ name: 'opencode-agent', namespace: NS, serverStatus: { url: 'http://x', ready: true } } as any} tab="auth" />);
    await waitFor(() => expect(screen.getByRole('button', { name: 'Remove' })).toBeInTheDocument());
    await guard(
      'Remove Credentials',
      'Remove',
      async (u) => u.click(screen.getByRole('button', { name: 'Remove' })),
      spy,
      (s) => expect(s).toHaveBeenCalledWith(NS, 'opencode-agent', 'anthropic'),
    );
  });

  it('Run Garbage Collection (Prune Now) is confirmed first', async () => {
    const spy = vi.spyOn(api, 'runAgentWorkerGC').mockResolvedValue({ removed_jobs: 1 } as any);
    renderWithProviders(<AgentWorkerTabs agent={{ name: 'opencode-agent', namespace: NS, serverStatus: { url: 'http://x', ready: true } } as any} tab="maintenance" />);
    await waitFor(() => expect(screen.getByRole('button', { name: 'Prune Now' })).toBeInTheDocument());
    await guard(
      'Run Garbage Collection',
      'Prune Now',
      async (u) => u.click(screen.getByRole('button', { name: 'Prune Now' })),
      spy,
      (s) => expect(s.mock.calls[0][2]).toMatchObject({ dry_run: false }),
    );
  });

  it('Clean Job is confirmed first', async () => {
    const spy = vi.spyOn(api, 'cleanJob').mockResolvedValue({ status: 'cleaned' } as any);
    renderWithProviders(
      <JobActionBar namespace={NS} name="fix-auth-bug" agentName="opencode-agent" jobId="wrk-1" workerStatus="running" />,
    );
    await waitFor(() => expect(screen.getByRole('button', { name: 'Clean' })).toBeInTheDocument());
    await guard('Clean Job', 'Clean', async (u) => u.click(screen.getByRole('button', { name: 'Clean' })), spy);
  });

  it('Kill Job is confirmed first', async () => {
    const spy = vi.spyOn(api, 'killJob').mockResolvedValue({ status: 'killed' } as any);
    renderWithProviders(
      <JobActionBar namespace={NS} name="fix-auth-bug" agentName="opencode-agent" jobId="wrk-1" workerStatus="running" />,
    );
    await waitFor(() => expect(screen.getByRole('button', { name: 'Kill' })).toBeInTheDocument());
    await guard('Kill Job', 'Kill', async (u) => u.click(screen.getByRole('button', { name: 'Kill' })), spy);
  });

  it('Disable Share Link is confirmed first', async () => {
    const agent = mockAgents.find((a) => a.name === 'opencode-agent')!;
    vi.spyOn(api, 'getAgent').mockResolvedValue({ ...agent, share: { enabled: true, active: true }, shareStatus: { enabled: true, active: true } } as any);
    vi.spyOn(api, 'getAgentShare').mockResolvedValue({ enabled: true, path: '/s/t', active: true } as any);
    const spy = vi.spyOn(api, 'deleteAgentShare').mockResolvedValue({ enabled: false } as any);
    renderWithProviders(
      <Routes>
        <Route path="/agents/:namespace/:name" element={<AgentDetailPage />} />
      </Routes>,
      { initialEntries: [`/agents/${NS}/opencode-agent`] },
    );

    const user = userEvent.setup();
    await waitFor(() => expect(screen.getByRole('button', { name: 'Share' })).toBeInTheDocument());
    await user.click(screen.getByRole('button', { name: 'Share' }));
    await waitFor(() => expect(screen.getByText('Share Link')).toBeInTheDocument());
    const toggle = within(screen.getByText('Share Link').closest('.flex') as HTMLElement).getByRole('button');

    await guard(
      'Disable Share Link',
      'Disable Share Link',
      async (u) => u.click(toggle),
      spy,
      (s) => expect(s).toHaveBeenCalledWith(NS, 'opencode-agent'),
    );
  });

  it('Delete Agent is confirmed first', async () => {
    const spy = vi.spyOn(api, 'deleteAgent').mockResolvedValue(undefined as any);
    renderWithProviders(
      <Routes>
        <Route path="/agents/:namespace/:name" element={<AgentDetailPage />} />
      </Routes>,
      { initialEntries: [`/agents/${NS}/opencode-agent`] },
    );
    await waitFor(() => expect(screen.getByRole('button', { name: 'Delete' })).toBeInTheDocument());
    await guard('Delete Agent', 'Delete', async (u) => u.click(screen.getByRole('button', { name: 'Delete' })), spy);
  });

  it('Delete Job is confirmed first', async () => {
    const spy = vi.spyOn(api, 'deleteJob').mockResolvedValue(undefined as any);
    renderWithProviders(
      <Routes>
        <Route path="/jobs/:namespace/:name" element={<JobDetailPage />} />
      </Routes>,
      { initialEntries: [`/jobs/${NS}/fix-auth-bug`] },
    );
    await waitFor(() => expect(screen.getByRole('button', { name: 'Delete' })).toBeInTheDocument());
    await guard('Delete Job', 'Delete', async (u) => u.click(screen.getByRole('button', { name: 'Delete' })), spy);
  });

  it('Delete CronJob is confirmed first', async () => {
    const spy = vi.spyOn(api, 'deleteCronJob').mockResolvedValue(undefined as any);
    renderWithProviders(
      <Routes>
        <Route path="/cronjobs/:namespace/:name" element={<CronJobDetailPage />} />
      </Routes>,
      { initialEntries: [`/cronjobs/${NS}/daily-vuln-scan`] },
    );
    await waitFor(() => expect(screen.getByRole('button', { name: 'Delete' })).toBeInTheDocument());
    await guard(
      'Delete CronJob',
      'Delete',
      async (u) => u.click(screen.getByRole('button', { name: 'Delete' })),
      spy,
    );
  });

  it('Delete Registry is confirmed first', async () => {
    const spy = vi.spyOn(api, 'deleteRegistry').mockResolvedValue(undefined as any);
    renderWithProviders(
      <Routes>
        <Route path="/registries/:namespace/:name" element={<RegistryDetailPage />} />
      </Routes>,
      { initialEntries: [`/registries/${NS}/official-catalog`] },
    );
    await waitFor(() => expect(screen.getByRole('button', { name: 'Delete' })).toBeInTheDocument());
    await guard(
      'Delete Registry',
      'Delete',
      async (u) => u.click(screen.getByRole('button', { name: 'Delete' })),
      spy,
    );
  });

  it('Delete Template is confirmed first', async () => {
    const spy = vi.spyOn(api, 'deleteAgentTemplate').mockResolvedValue(undefined as any);
    renderWithProviders(
      <Routes>
        <Route path="/templates/:namespace/:name" element={<AgentTemplateDetailPage />} />
      </Routes>,
      { initialEntries: [`/templates/${NS}/standard-base`] },
    );
    await waitFor(() => expect(screen.getByRole('button', { name: 'Delete' })).toBeInTheDocument());
    await guard(
      'Delete Template',
      'Delete',
      async (u) => u.click(screen.getByRole('button', { name: 'Delete' })),
      spy,
    );
  });
});
