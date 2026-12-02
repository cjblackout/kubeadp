import { describe, it, expect } from 'vitest';
import { screen, waitFor, fireEvent } from '@testing-library/react';
import { http, HttpResponse } from 'msw';
import { server } from '../../mocks/server';
import { renderWithProviders } from '../../test/utils';
import AgentSessionCreatePage from '../AgentSessionCreatePage';

describe('AgentSessionCreatePage', () => {
  it('lists orchestrators from non-default namespaces and excludes workers', async () => {
    server.use(
      http.get('/api/v1/namespaces', () =>
        HttpResponse.json({ namespaces: ['default', 'team-alpha'] })
      ),
      http.get('/api/v1/agents', () =>
        HttpResponse.json({
          agents: [
            { name: 'alpha-orch', namespace: 'team-alpha', role: 'orchestrator', engine: 'opencode' },
            { name: 'alpha-worker', namespace: 'team-alpha', role: 'worker', engine: 'opencode' },
          ],
        })
      )
    );

    renderWithProviders(<AgentSessionCreatePage />, { initialEntries: ['/sessions/create'] });

    const agentTrigger = screen.getByLabelText('Target Agent');
    fireEvent.click(agentTrigger);
    await waitFor(() => {
      expect(screen.getByRole('option', { name: 'team-alpha/alpha-orch' })).toBeInTheDocument();
    });
    expect(screen.queryByRole('option', { name: /alpha-worker/ })).not.toBeInTheDocument();
  });

  it('preselects namespace and agent from query params', async () => {
    server.use(
      http.get('/api/v1/namespaces', () =>
        HttpResponse.json({ namespaces: ['default', 'team-alpha'] })
      ),
      http.get('/api/v1/namespaces/team-alpha/agents', () =>
        HttpResponse.json({
          agents: [
            { name: 'alpha-orch', namespace: 'team-alpha', role: 'orchestrator', engine: 'opencode' },
          ],
        })
      )
    );

    renderWithProviders(<AgentSessionCreatePage />, {
      initialEntries: ['/sessions/create?namespace=team-alpha&agent=alpha-orch'],
    });

    await waitFor(() => {
      expect(screen.getByLabelText('Namespace')).toHaveTextContent('team-alpha');
      expect(screen.getByLabelText('Target Agent')).toHaveTextContent('alpha-orch');
    });
  });

  it('shows empty state with link to Create Agent when no orchestrators exist', async () => {
    server.use(
      http.get('/api/v1/namespaces', () =>
        HttpResponse.json({ namespaces: ['default'] })
      ),
      http.get('/api/v1/agents', () =>
        HttpResponse.json({
          agents: [{ name: 'only-worker', namespace: 'default', role: 'worker' }],
        })
      )
    );

    renderWithProviders(<AgentSessionCreatePage />, { initialEntries: ['/sessions/create'] });

    await waitFor(() => {
      expect(screen.getByText(/No orchestrator Agents found/)).toBeInTheDocument();
    });
    expect(screen.getByRole('link', { name: 'Create an orchestrator Agent' })).toHaveAttribute(
      'href',
      '/agents/create'
    );
  });
});
