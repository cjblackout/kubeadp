import { describe, it, expect, vi } from 'vitest';
import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import api from '../../api/client';
import { server } from '../../mocks/server';
import { columnTexts } from '../../test/forms';
import { renderWithProviders } from '../../test/utils';
import ResourceDetailPage from '../ResourceDetailPage';
import { jobsKind } from '../kinds/jobs';
import { Route, Routes } from 'react-router-dom';

// Mock TimeAgo to avoid timing issues
vi.mock('../../components/TimeAgo', () => ({
  default: ({ date }: { date: string }) => <span>{date}</span>,
}));

// Mock LogViewer to avoid SSE complexity in tests
vi.mock('../../components/LogViewer', () => ({
  default: ({ jobName }: { jobName: string }) => (
    <div data-testid="log-viewer">LogViewer for {jobName}</div>
  ),
}));

// Mock RawYamlPanel to simplify tests
vi.mock('../../components/RawYamlPanel', () => ({
  default: ({ value }: { value: string }) => <pre data-testid="raw-yaml-panel">{value}</pre>,
}));

function renderJobDetailPage(namespace: string, name: string) {
  return renderWithProviders(
    <Routes>
      <Route path="/jobs/:namespace/:name" element={<ResourceDetailPage spec={jobsKind} />} />
    </Routes>,
    { initialEntries: [`/jobs/${namespace}/${name}`] }
  );
}

describe('JobDetailPage', () => {
  it('renders job details from API', async () => {
    renderJobDetailPage('default', 'fix-auth-bug');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Auth hotfix' })).toBeInTheDocument();
    });

    // D3: the project from the spec is shown as a link to the project page.
    const projectLink = screen.getByRole('link', { name: 'web' });
    expect(projectLink).toHaveAttribute('href', '/projects/default/web');

    // Namespace is displayed on the page
    const namespaceElements = screen.getAllByText('default');
    expect(namespaceElements.length).toBeGreaterThan(0);
  });

  it('shows agent reference as link', async () => {
    renderJobDetailPage('default', 'fix-auth-bug');

    await waitFor(() => {
      const agentLink = screen.getByText('opencode-agent');
      expect(agentLink.closest('a')).toHaveAttribute('href', '/agents/default/opencode-agent');
    });
  });

  it('shows duration', async () => {
    renderJobDetailPage('default', 'fix-auth-bug');

    await waitFor(() => {
      expect(screen.getByText('5m 30s')).toBeInTheDocument();
    });
  });

  it('shows labels when present', async () => {
    renderJobDetailPage('default', 'fix-auth-bug');

    await waitFor(() => {
      expect(screen.getByText('auth-service')).toBeInTheDocument();
      expect(screen.getByText('backend')).toBeInTheDocument();
    });
  });

  it('shows conditions when present', async () => {
    renderJobDetailPage('default', 'add-user-profile');

    const condBtn = await screen.findByRole('button', { name: /Conditions/i });
    if (condBtn.getAttribute('aria-expanded') === 'false') {
      fireEvent.click(condBtn);
    }
    expect(screen.getByText('Ready')).toBeInTheDocument();
    expect(screen.getByText('True')).toBeInTheDocument();
  });

  it('shows description when present', async () => {
    renderJobDetailPage('default', 'fix-auth-bug');

    await waitFor(() => {
      expect(screen.getByText('Fix authentication bug in login flow causing 401 errors for OAuth users')).toBeInTheDocument();
    });
  });

  it('shows the effective settings table with name, type, and source', async () => {
    renderJobDetailPage('default', 'fix-auth-bug');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Effective Settings' })).toBeInTheDocument();
    });

    // One row per effective setting, plus the header row.
    expect(screen.getAllByRole('row')).toHaveLength(6);
    expect(screen.getByRole('columnheader', { name: 'Name' })).toBeInTheDocument();
    expect(screen.getByRole('columnheader', { name: 'Type' })).toBeInTheDocument();
    expect(screen.getByRole('columnheader', { name: 'Source' })).toBeInTheDocument();

    // Sources are shown Title Case
    expect(columnTexts(2)).toEqual(['Project', 'Agent', 'Project', 'Job', 'Config']);
  });

  it('renders LogViewer for running jobs', async () => {
    const user = userEvent.setup();
    renderJobDetailPage('default', 'fix-auth-bug');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Auth hotfix' })).toBeInTheDocument();
    });

    // Click the Logs tab
    await user.click(screen.getByRole('button', { name: /Logs/i }));

    await waitFor(() => {
      expect(screen.getByTestId('log-viewer')).toBeInTheDocument();
    });
  });

  it('opens Raw drawer from header button', async () => {
    const user = userEvent.setup();
    renderJobDetailPage('default', 'fix-auth-bug');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Auth hotfix' })).toBeInTheDocument();
    });

    await user.click(screen.getByRole('button', { name: 'Raw' }));

    await waitFor(() => {
      expect(screen.getByRole('dialog', { name: 'Raw' })).toBeInTheDocument();
      expect(screen.getByTestId('raw-yaml-panel')).toBeInTheDocument();
    });
  });

  it('shows Stop button for running jobs', async () => {
    renderJobDetailPage('default', 'fix-auth-bug');

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Stop' })).toBeInTheDocument();
    });
  });

  it('shows Stop button for waiting jobs', async () => {
    renderJobDetailPage('staging', 'deploy-staging');

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Stop' })).toBeInTheDocument();
    });
  });

  it('does not show Stop button for completed jobs', async () => {
    renderJobDetailPage('default', 'add-user-profile');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'add-user-profile' })).toBeInTheDocument();
    });

    expect(screen.queryByRole('button', { name: 'Stop' })).not.toBeInTheDocument();
  });

  it('shows Delete button', async () => {
    renderJobDetailPage('default', 'fix-auth-bug');

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Delete' })).toBeInTheDocument();
    });
  });

  it('offers to run the job again', async () => {
    renderJobDetailPage('default', 'fix-auth-bug');
    expect(await screen.findByRole('button', { name: 'Rerun' })).toBeInTheDocument();
  });

  it('asks before it stops a job', async () => {
    const user = userEvent.setup();
    const stop = vi.spyOn(api, 'stopJob').mockResolvedValue({} as never);
    renderJobDetailPage('default', 'fix-auth-bug');
    await user.click(await screen.findByRole('button', { name: 'Stop' }));
    expect(stop).not.toHaveBeenCalled();
    await user.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Stop' }));
    expect(stop).toHaveBeenCalledWith('default', 'fix-auth-bug');
  });

  it('opens confirm dialog when Delete is clicked', async () => {
    const user = userEvent.setup();
    renderJobDetailPage('default', 'fix-auth-bug');

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Delete' })).toBeInTheDocument();
    });

    await user.click(screen.getByRole('button', { name: 'Delete' }));

    // Confirm dialog should appear
    expect(screen.getByText('Delete Job')).toBeInTheDocument();
    expect(screen.getByText(/Are you sure you want to delete job/)).toBeInTheDocument();
  });

  it('calls delete API when confirmed', async () => {
    const user = userEvent.setup();
    let deleteCalled = false;

    server.use(
      http.delete('/api/v1/namespaces/default/jobs/fix-auth-bug', () => {
        deleteCalled = true;
        return new HttpResponse(null, { status: 204 });
      })
    );

    renderJobDetailPage('default', 'fix-auth-bug');

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Delete' })).toBeInTheDocument();
    });

    // Click Delete button to open dialog
    await user.click(screen.getByRole('button', { name: 'Delete' }));

    // Find the confirm "Delete" button inside the dialog
    const dialog = screen.getByText('Delete Job').closest('dialog')!;
    const confirmButton = dialog.querySelector('button.bg-red-600') ||
      Array.from(dialog.querySelectorAll('button')).find(
        (btn) => btn.className.includes('bg-red')
      );

    if (confirmButton) {
      await user.click(confirmButton);
    }

    await waitFor(() => {
      expect(deleteCalled).toBe(true);
    });
  });

  it('shows error state when job is not found', async () => {
    renderJobDetailPage('default', 'nonexistent-job');

    await waitFor(() => {
      expect(screen.getByText(/not found/i)).toBeInTheDocument();
    });
  });

  it('shows breadcrumbs navigation', async () => {
    renderJobDetailPage('default', 'fix-auth-bug');

    await waitFor(() => {
      const breadcrumbNav = screen.getByLabelText('Breadcrumb');
      expect(breadcrumbNav).toBeInTheDocument();
      expect(breadcrumbNav.textContent).toContain('Jobs');
    });
  });

  it('shows a held-for-quota banner with a Start Anyway action', async () => {
    renderJobDetailPage('default', 'quota-held-job');

    await waitFor(() => {
      const banner = screen.getByRole('alert');
      expect(banner).toHaveTextContent(/Held for quota:/);
      expect(banner).toHaveTextContent(/Starts automatically when the quota allows it/);
    });
    expect(await screen.findByRole('button', { name: 'Start Anyway' })).toBeInTheDocument();
    expect(screen.queryByText(/Denied by quota/)).not.toBeInTheDocument();
  });

  it('posts quota-override when Start Anyway is clicked', async () => {
    const user = userEvent.setup();
    let overrideCalled = false;
    server.use(
      http.post('/api/v1/namespaces/default/jobs/quota-held-job/quota-override', () => {
        overrideCalled = true;
        return HttpResponse.json({ overridden: true });
      })
    );

    renderJobDetailPage('default', 'quota-held-job');

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Start Anyway' })).toBeInTheDocument();
    });

    await user.click(screen.getByRole('button', { name: 'Start Anyway' }));

    await waitFor(() => {
      expect(overrideCalled).toBe(true);
    });
  });

  it('hides Start Anyway when the user has no quota-override right', async () => {
    server.use(
      http.get('/api/v1/namespaces/default/jobs/quota-held-job/quota-override/right', () => {
        return HttpResponse.json({ allowed: false });
      })
    );

    renderJobDetailPage('default', 'quota-held-job');

    await waitFor(() => {
      expect(screen.getByRole('alert')).toHaveTextContent(/Held for quota:/);
    });
    expect(screen.queryByRole('button', { name: 'Start Anyway' })).not.toBeInTheDocument();
  });

  it('shows a denied-by-quota banner without the override action', async () => {
    renderJobDetailPage('default', 'quota-denied-job');

    await waitFor(() => {
      expect(screen.getByRole('alert')).toHaveTextContent(/Denied by quota \(strict\):/);
    });
    expect(screen.queryByRole('button', { name: 'Start Anyway' })).not.toBeInTheDocument();
  });

  it('shows no quota banner for a normal job', async () => {
    renderJobDetailPage('default', 'fix-auth-bug');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Auth hotfix' })).toBeInTheDocument();
    });

    expect(screen.queryByText(/Held for quota:/)).not.toBeInTheDocument();
    expect(screen.queryByText(/Denied by quota/)).not.toBeInTheDocument();
  });

  it('shows one lost explanation, no error banner and no worker endpoints for a lost job', async () => {
    const capsRequests: string[] = [];
    const logRequests: string[] = [];
    server.use(
      http.get('/api/v1/namespaces/default/agents/opencode-agent/worker/capabilities', () => {
        capsRequests.push('capabilities');
        return HttpResponse.json({});
      }),
      http.get('/api/v1/namespaces/default/jobs/lost-demo-job/logs', () => {
        logRequests.push('logs');
        return HttpResponse.json({});
      }),
      http.get('/api/v1/namespaces/default/jobs/lost-demo-job', () =>
        HttpResponse.json({
          name: 'lost-demo-job',
          namespace: 'default',
          phase: 'Failed',
          agentRef: { name: 'opencode-agent' },
          createdAt: '2026-03-31T05:55:00Z',
          startTime: '2026-03-31T06:00:00Z',
          completionTime: '2026-03-31T06:30:00Z',
          jobId: 'wjob-1',
          worker: { status: 'lost', engine: 'opencode' },
          conditions: [
            { type: 'JobLost', status: 'True', reason: 'Lost', message: 'Job wjob-1 lost: worker unreachable beyond grace period without persistence' },
          ],
        }),
      ),
    );

    renderJobDetailPage('default', 'lost-demo-job');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'lost-demo-job' })).toBeInTheDocument();
    });

    // The worker job panel is the single lost explanation (jobId is set, so it renders).
    const lostBanners = screen.getAllByTestId('worker-job-lost-banner');
    expect(lostBanners.length).toBe(1);
    // No error-style banner and no duplicate lost explanation in the conditions list.
    expect(screen.queryByRole('alert')).toBeNull();
    expect(screen.queryByText(/Worker job record was lost/)).not.toBeInTheDocument();
    expect(screen.queryByText(/worker unreachable beyond grace period/i)).not.toBeInTheDocument();
    // Worker actions are disabled without an error banner.
    expect(screen.getByTitle(/Run actions are unavailable/i)).toBeInTheDocument();
    // No worker endpoints are called for a lost job.
    await new Promise((r) => setTimeout(r, 100));
    expect(capsRequests).toEqual([]);
    expect(logRequests).toEqual([]);
  });

  it('renders a Tracker Task link for http and https URLs', async () => {
    server.use(
      http.get('/api/v1/namespaces/default/jobs/tracker-link-job', () =>
        HttpResponse.json({
          name: 'tracker-link-job',
          namespace: 'default',
          phase: 'Running',
          createdAt: '2026-03-31T05:55:00Z',
          trackerTask: '42',
          trackerUrl: 'https://tasks.example.com/tasks/42',
        }),
      ),
    );

    renderJobDetailPage('default', 'tracker-link-job');

    const link = await screen.findByRole('link', { name: /Tracker Task 42/i });
    expect(link).toHaveAttribute('href', 'https://tasks.example.com/tasks/42');
    expect(link).toHaveAttribute('target', '_blank');
  });

  it('does not render non-http tracker URLs as a link', async () => {
    server.use(
      http.get('/api/v1/namespaces/default/jobs/tracker-unsafe-job', () =>
        HttpResponse.json({
          name: 'tracker-unsafe-job',
          namespace: 'default',
          phase: 'Running',
          createdAt: '2026-03-31T05:55:00Z',
          trackerTask: '99',
          trackerUrl: 'javascript:alert(1)',
        }),
      ),
    );

    renderJobDetailPage('default', 'tracker-unsafe-job');

    const container = await screen.findByTestId('job-tracker-task');
    expect(container).toHaveTextContent('99');
    expect(screen.queryByRole('link', { name: /Tracker Task/i })).not.toBeInTheDocument();
  });

  it('omits the Job ID summary row when the job has no jobId', async () => {
    // fix-auth-bug carries no jobId in the mock data.
    renderJobDetailPage('default', 'fix-auth-bug');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Auth hotfix' })).toBeInTheDocument();
    });

    // A job without a jobId must not render the "Job ID" row at all.
    expect(screen.queryByTestId('job-local-id')).not.toBeInTheDocument();
    expect(screen.queryByText('Job ID')).not.toBeInTheDocument();
  });

  it('shows the Job ID summary row when the job has a jobId', async () => {
    server.use(
      http.get('/api/v1/namespaces/default/jobs/jobid-job', () =>
        HttpResponse.json({
          name: 'jobid-job',
          namespace: 'default',
          phase: 'Running',
          jobId: 'wjob-77',
          createdAt: '2026-03-31T05:55:00Z',
        }),
      ),
    );

    renderJobDetailPage('default', 'jobid-job');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'jobid-job' })).toBeInTheDocument();
    });

    expect(screen.getByTestId('job-local-id')).toHaveTextContent('wjob-77');
  });

  it('hides the repository sub-line when it equals the project name', async () => {
    server.use(
      http.get('/api/v1/namespaces/default/jobs/repo-equal-job', () =>
        HttpResponse.json({
          name: 'repo-equal-job',
          namespace: 'default',
          phase: 'Running',
          project: 'myrepo',
          repository: 'myrepo',
          createdAt: '2026-03-31T05:55:00Z',
        }),
      ),
    );

    renderJobDetailPage('default', 'repo-equal-job');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'repo-equal-job' })).toBeInTheDocument();
    });

    // The project link is rendered once; the repository is not duplicated as a
    // sub-line when it equals the project name.
    expect(screen.getAllByText('myrepo')).toHaveLength(1);
  });

  it('labels the display-name input in the Edit Display Name dialog', async () => {
    const user = userEvent.setup();
    renderJobDetailPage('default', 'fix-auth-bug');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Auth hotfix' })).toBeInTheDocument();
    });

    await user.click(screen.getByRole('button', { name: 'Edit Display Name' }));

    const input = screen.getByLabelText('Display Name');
    expect(input).toBeInTheDocument();
    expect(input).toHaveAttribute('id', 'job-display-name-input');
  });

  it('surfaces the mutation error text in the Edit Display Name dialog', async () => {
    const user = userEvent.setup();
    vi.spyOn(api, 'patchJobDisplayName').mockRejectedValue(new Error('update failed'));
    renderJobDetailPage('default', 'fix-auth-bug');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Auth hotfix' })).toBeInTheDocument();
    });

    await user.click(screen.getByRole('button', { name: 'Edit Display Name' }));
    await user.type(screen.getByLabelText('Display Name'), 'new name');
    await user.click(screen.getByRole('button', { name: 'Save' }));

    await waitFor(() => {
      expect(screen.getByText('update failed')).toBeInTheDocument();
    });
  });

  it('labels the todo tab "To-Do List"', async () => {
    renderJobDetailPage('default', 'fix-auth-bug');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Auth hotfix' })).toBeInTheDocument();
    });

    expect(screen.getByRole('button', { name: 'To-Do List' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Todo' })).not.toBeInTheDocument();
  });

  it('keeps the Actions menu in the header across tabs', async () => {
    const user = userEvent.setup();
    renderJobDetailPage('default', 'fix-auth-bug');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Auth hotfix' })).toBeInTheDocument();
    });

    expect(screen.getByRole('button', { name: 'Actions' })).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Diff' }));

    await waitFor(() => {
      expect(screen.getByTestId('detail-tab-content')).toBeInTheDocument();
    });
    expect(screen.getByRole('button', { name: 'Actions' })).toBeInTheDocument();
  });

  it('pads the diff tab content with the default and the transcript with p-4', async () => {
    const user = userEvent.setup();
    renderJobDetailPage('default', 'fix-auth-bug');

    await waitFor(() => {
      expect(screen.getByRole('heading', { name: 'Auth hotfix' })).toBeInTheDocument();
    });

    await user.click(screen.getByRole('button', { name: 'Diff' }));
    expect(screen.getByTestId('detail-tab-content')).toHaveClass('px-6', 'py-5');

    await user.click(screen.getByRole('button', { name: 'Transcript' }));
    expect(screen.getByTestId('detail-tab-content')).toHaveClass('p-4');
  });
});
