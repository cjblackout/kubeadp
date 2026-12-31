import { describe, it, expect } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import SessionsRedirectPage from '../SessionsRedirectPage';
import { Route, Routes, useLocation } from 'react-router-dom';

function LocationProbe() {
  const location = useLocation();
  return <div data-testid="location">{location.pathname}{location.search}</div>;
}

function renderRedirect(entry: string) {
  return renderWithProviders(
    <Routes>
      <Route path="/agents" element={<LocationProbe />} />
      <Route path="/agents/:namespace/:name" element={<LocationProbe />} />
      <Route path="/sessions" element={<SessionsRedirectPage />} />
      <Route path="/sessions/create" element={<SessionsRedirectPage />} />
      <Route path="/sessions/:namespace/:name" element={<SessionsRedirectPage />} />
    </Routes>,
    { initialEntries: [entry] }
  );
}

async function redirectedTo() {
  await waitFor(() => {
    const probe = screen.getByTestId('location');
    expect(probe.textContent).not.toMatch(/^\/sessions/);
  });
  return screen.getByTestId('location').textContent ?? '';
}

describe('SessionsRedirectPage', () => {
  it('redirects /sessions to the agents list', async () => {
    renderRedirect('/sessions');
    expect(await redirectedTo()).toBe('/agents');
  });

  it('redirects /sessions/create with namespace and agent to the agent page with the create form', async () => {
    renderRedirect('/sessions/create?namespace=default&agent=orchestrator-agent');
    expect(await redirectedTo()).toBe('/agents/default/orchestrator-agent?create=1');
  });

  it('redirects /sessions/create without an agent to the agents list', async () => {
    renderRedirect('/sessions/create');
    expect(await redirectedTo()).toBe('/agents');
  });

  it('redirects a session URL to its agent page with the session expanded', async () => {
    renderRedirect('/sessions/default/sess-1');
    expect(await redirectedTo()).toBe('/agents/default/orchestrator-agent?session=sess-1');
  });

  it('falls back to the agents list for an unknown session', async () => {
    renderRedirect('/sessions/default/does-not-exist');
    expect(await redirectedTo()).toBe('/agents');
  });
});
