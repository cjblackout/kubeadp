import { describe, it, expect, vi } from 'vitest';
import { fireEvent, screen, waitFor } from '@testing-library/react';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import { openSection, pick } from '../../test/forms';
import ResourceFormPage from '../ResourceFormPage';
import { jobsKind } from '../kinds/jobs';
const JobCreatePage = () => <ResourceFormPage spec={jobsKind} mode="create" />;

// Mock TimeAgo to avoid timing issues
vi.mock('../../components/TimeAgo', () => ({
  default: ({ date }: { date: string }) => <span>{date}</span>,
}));

const render = (query = '?namespace=default') =>
  renderWithProviders(<JobCreatePage />, { initialEntries: [`/jobs/create${query}`] });

const create = () => fireEvent.click(screen.getByRole('button', { name: 'Create' }));
const type = (id: string, value: string) =>
  fireEvent.change(document.getElementById(id)!, { target: { value } });

async function fill(prompt: string) {
  type('job-description', prompt);
  await pick('agent', 'opencode-agent');
  // The only project of the agent is chosen for the user.
  await waitFor(() => expect(document.getElementById('project')).toHaveTextContent('Web App'));
  await pick('job-model', /big-pickle/);
}

function captureJobs() {
  const bodies: Record<string, unknown>[] = [];
  const namespaces: unknown[] = [];
  server.use(
    http.post('/api/v1/namespaces/:namespace/jobs', async ({ request, params }) => {
      bodies.push((await request.json()) as Record<string, unknown>);
      namespaces.push(params.namespace);
      return HttpResponse.json({ name: 'my-job', namespace: 'default', phase: 'Pending', createdAt: new Date().toISOString() });
    }),
  );
  return { bodies, namespaces };
}

describe('JobCreatePage', () => {
  it('asks for the task first and does not ask for a namespace', () => {
    render();
    expect(screen.getByRole('heading', { name: 'New Job' })).toBeInTheDocument();
    const titles = [...document.querySelectorAll('[data-section-title]')].map((e) => e.textContent);
    expect(titles.slice(0, 2)).toEqual(['Task', 'Agent and Project']);
    expect(screen.queryByLabelText('Namespace')).toBeNull();
  });

  it('names what is missing and shows the errors at the fields after submit', () => {
    render();
    expect(screen.getByTestId('form-open-fields')).toHaveTextContent('Required: Prompt, Agent, Project, Model');
    expect(screen.queryByText('Prompt is required.')).toBeNull();
    create();
    expect(screen.getByText('Prompt is required.')).toBeInTheDocument();
  });

  it('offers the agents of all namespaces and creates the job in the one of the agent', async () => {
    const { namespaces } = captureJobs();
    render('');
    await pick('agent', 'opencode-agent');
    expect(await screen.findByText(/namespace default/)).toBeInTheDocument();
    await fill('Fix the bug');
    create();
    await waitFor(() => expect(namespaces).toEqual(['default']));
  });

  it('shows a warn quota warning when the selected agent has a violation', async () => {
    render('?agent=default/opencode-agent');
    // opencode-agent is Warn with a current violation in the mock data
    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent(/are held until/));
    expect(screen.getByRole('status')).toHaveTextContent('opencode-agent');
  });

  it('shows a strict denial warning when the selected agent is exhausted', async () => {
    render('?agent=production/prod-agent');
    // prod-agent is Strict with 0% available in the mock data
    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent(/are rejected/));
  });

  it('submits only what was filled in', async () => {
    const { bodies } = captureJobs();
    render();
    await fill('Fix the bug');
    fireEvent.click(screen.getByRole('button', { name: 'Set Name' }));
    type('name', 'my-job');
    openSection('section-limits');
    type('job-timeout', '2');
    create();
    await waitFor(() => expect(bodies).toHaveLength(1));
    expect(bodies[0]).toMatchObject({
      name: 'my-job',
      description: 'Fix the bug',
      agentRef: { name: 'opencode-agent' },
      project: 'web',
      model: 'opencode/big-pickle',
      timeout: '2h',
    });
    expect(bodies[0]).not.toHaveProperty('access');
    expect(bodies[0]).not.toHaveProperty('contexts');
  });

  it('refuses a wrong object name at the field', async () => {
    render();
    fireEvent.click(screen.getByRole('button', { name: 'Set Name' }));
    type('name', 'My Job');
    create();
    expect(screen.getByText('Lowercase letters, digits and hyphens only.')).toBeInTheDocument();
  });

  it('shows error message when creation fails', async () => {
    server.use(
      http.post('/api/v1/namespaces/:namespace/jobs', () =>
        HttpResponse.json({ message: 'Agent not found' }, { status: 400 }),
      ),
    );
    render();
    await fill('Test');
    create();
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent(/Agent not found/));
  });

  it('renders Cancel', () => {
    render();
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeInTheDocument();
  });
});
