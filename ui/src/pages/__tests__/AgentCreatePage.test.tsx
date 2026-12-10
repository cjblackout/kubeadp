import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, fireEvent, waitFor } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import AgentCreatePage from '../AgentCreatePage';
import api from '../../api/client';

// Mock TimeAgo to avoid timing issues
vi.mock('../../components/TimeAgo', () => ({
  default: ({ date }: { date: string }) => <span>{date}</span>,
}));

describe('AgentCreatePage', () => {
  beforeEach(() => {
    // Clear cookies
    document.cookie.split(';').forEach((c) => {
      document.cookie = c.trim().split('=')[0] + '=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/';
    });
  });

  it('renders page title', () => {
    renderWithProviders(<AgentCreatePage />, { initialEntries: ['/agents/create'] });

    expect(screen.getByRole('heading', { name: 'Create Agent' })).toBeInTheDocument();
  });

  it('renders form fields', () => {
    renderWithProviders(<AgentCreatePage />, { initialEntries: ['/agents/create'] });

    expect(screen.getByText('Name')).toBeInTheDocument();
  });

  it('renders cancel and submit buttons', () => {
    renderWithProviders(<AgentCreatePage />, { initialEntries: ['/agents/create'] });

    const cancelLink = screen.getByText('Cancel');
    expect(cancelLink.closest('a')).toHaveAttribute('href', '/agents');

    const submitButton = screen.getByRole('button', { name: 'Create Agent' });
    expect(submitButton).toBeInTheDocument();
  });

  it('keeps the submit button disabled with an explanation until the required fields are filled', async () => {
    renderWithProviders(<AgentCreatePage />, { initialEntries: ['/agents/create'] });

    const submitButton = screen.getByRole('button', { name: 'Create Agent' });

    // Nothing filled in: disabled, and the missing-field reason is visible.
    expect(submitButton).toBeDisabled();
    expect(screen.getByText('Select a namespace')).toBeInTheDocument();

    // Pick a namespace: the reason advances to the next missing field.
    fireEvent.click(screen.getByLabelText(/Namespace/i));
    await waitFor(() => expect(screen.getByRole('option', { name: 'default' })).toBeInTheDocument());
    fireEvent.click(screen.getByRole('option', { name: 'default' }));
    expect(submitButton).toBeDisabled();
    expect(screen.getByText('Enter an agent name')).toBeInTheDocument();

    // Name + workspace + service account complete: the button becomes enabled.
    fireEvent.change(screen.getByLabelText(/^Name$/i), { target: { value: 'my-agent' } });
    fireEvent.change(screen.getByLabelText(/Workspace Directory/i), { target: { value: '/workspace' } });
    fireEvent.change(screen.getByLabelText(/Service Account/i), { target: { value: 'default' } });
    await waitFor(() => expect(submitButton).not.toBeDisabled());
  });

  it('never sends worker when role switches to orchestrator after filling worker fields', async () => {
    const createSpy = vi.spyOn(api, 'createAgent').mockResolvedValue({
      name: 'orch-1',
      namespace: 'default',
      role: 'orchestrator',
      contextsCount: 0,
      credentialsCount: 0,
      skillsCount: 0,
      pluginsCount: 0,
      createdAt: '2026-01-01T00:00:00Z',
    });

    renderWithProviders(<AgentCreatePage />, { initialEntries: ['/agents/create'] });

    fireEvent.click(screen.getByLabelText(/Namespace/i));
    await waitFor(() => expect(screen.getByRole('option', { name: 'default' })).toBeInTheDocument());
    fireEvent.click(screen.getByRole('option', { name: 'default' }));
    fireEvent.change(screen.getByLabelText(/^Name$/i), { target: { value: 'orch-1' } });
    fireEvent.change(screen.getByLabelText(/Workspace Directory/i), { target: { value: '/workspace' } });
    fireEvent.click(screen.getByRole('button', { name: /Worker and Orchestrator/i }));
    fireEvent.change(screen.getByLabelText(/Service Account/i), { target: { value: 'default' } });

    // Fill worker fields while role is worker
    fireEvent.change(screen.getByLabelText(/Max Parallel Jobs/i), { target: { value: '4' } });
    fireEvent.change(screen.getByLabelText(/Default Model/i), { target: { value: 'claude-3-5-sonnet' } });

    // Switch role to orchestrator
    fireEvent.click(screen.getByLabelText(/^Role$/i));
    fireEvent.click(screen.getByRole('option', { name: 'orchestrator' }));
    expect(screen.queryByLabelText(/Max Parallel Jobs/i)).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Create Agent' }));

    await waitFor(() => expect(createSpy).toHaveBeenCalledTimes(1));
    const payload = createSpy.mock.calls[0][1];
    expect(payload.role).toBe('orchestrator');
    expect(payload.worker).toBeUndefined();
    createSpy.mockRestore();
  });

  it('sends worker fields when role is worker', async () => {
    const createSpy = vi.spyOn(api, 'createAgent').mockResolvedValue({
      name: 'worker-1',
      namespace: 'default',
      role: 'worker',
      contextsCount: 0,
      credentialsCount: 0,
      skillsCount: 0,
      pluginsCount: 0,
      createdAt: '2026-01-01T00:00:00Z',
    });

    renderWithProviders(<AgentCreatePage />, { initialEntries: ['/agents/create'] });

    fireEvent.click(screen.getByLabelText(/Namespace/i));
    await waitFor(() => expect(screen.getByRole('option', { name: 'default' })).toBeInTheDocument());
    fireEvent.click(screen.getByRole('option', { name: 'default' }));
    fireEvent.change(screen.getByLabelText(/^Name$/i), { target: { value: 'worker-1' } });
    fireEvent.change(screen.getByLabelText(/Workspace Directory/i), { target: { value: '/workspace' } });
    fireEvent.click(screen.getByRole('button', { name: /Worker and Orchestrator/i }));
    fireEvent.change(screen.getByLabelText(/Service Account/i), { target: { value: 'default' } });
    fireEvent.change(screen.getByLabelText(/Max Parallel Jobs/i), { target: { value: '6' } });
    fireEvent.change(screen.getByLabelText(/Default Model/i), { target: { value: 'gpt-4o' } });

    fireEvent.click(screen.getByRole('button', { name: 'Create Agent' }));

    await waitFor(() => expect(createSpy).toHaveBeenCalledTimes(1));
    const payload = createSpy.mock.calls[0][1];
    expect(payload.role).toBe('worker');
    expect(payload.worker).toEqual({ maxParallel: 6, defaultModel: 'gpt-4o' });
    createSpy.mockRestore();
  });

  it('sends orchestrator section values when role is orchestrator', async () => {
    const createSpy = vi.spyOn(api, 'createAgent').mockResolvedValue({
      name: 'orch-2',
      namespace: 'default',
      role: 'orchestrator',
      contextsCount: 0,
      credentialsCount: 0,
      skillsCount: 0,
      pluginsCount: 0,
      createdAt: '2026-01-01T00:00:00Z',
    });

    renderWithProviders(<AgentCreatePage />, { initialEntries: ['/agents/create'] });

    fireEvent.click(screen.getByLabelText(/Namespace/i));
    await waitFor(() => expect(screen.getByRole('option', { name: 'default' })).toBeInTheDocument());
    fireEvent.click(screen.getByRole('option', { name: 'default' }));
    fireEvent.change(screen.getByLabelText(/^Name$/i), { target: { value: 'orch-2' } });
    fireEvent.change(screen.getByLabelText(/Workspace Directory/i), { target: { value: '/workspace' } });
    fireEvent.click(screen.getByRole('button', { name: /Worker and Orchestrator/i }));
    fireEvent.change(screen.getByLabelText(/Service Account/i), { target: { value: 'default' } });
    fireEvent.click(screen.getByLabelText(/^Role$/i));
    fireEvent.click(screen.getByRole('option', { name: 'orchestrator' }));

    expect(screen.getByLabelText(/Dashboard terminal/i)).toBeChecked();
    fireEvent.change(screen.getByLabelText(/Preview Port Start/i), { target: { value: '18060' } });
    fireEvent.change(screen.getByLabelText(/Preview Port End/i), { target: { value: '18079' } });
    fireEvent.change(screen.getByLabelText(/A2A Service Labels/i), { target: { value: 'a2a.example.com/agent=true' } });

    fireEvent.click(screen.getByRole('button', { name: 'Create Agent' }));

    await waitFor(() => expect(createSpy).toHaveBeenCalledTimes(1));
    const payload = createSpy.mock.calls[0][1];
    expect(payload.role).toBe('orchestrator');
    expect(payload.orchestrator).toEqual({
      preview: { portStart: 18060, portEnd: 18079 },
      a2a: { labels: { 'a2a.example.com/agent': 'true' } },
    });
    createSpy.mockRestore();
  });
});
