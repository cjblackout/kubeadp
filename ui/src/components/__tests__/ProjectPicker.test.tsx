import React, { useState } from 'react';
import { describe, it, expect, vi } from 'vitest';
import { screen, waitFor, act } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { renderWithProviders } from '../../test/utils';
import ProjectPicker from '../ProjectPicker';

function Wrapper({
  agent,
  project,
  repository,
}: {
  agent?: { name: string; projects?: Array<{ name: string }> } | null;
  project?: string;
  repository?: string;
}) {
  const [p, setP] = useState(project || '');
  const [r, setR] = useState(repository || '');
  return (
    <ProjectPicker
      namespace="default"
      agent={agent}
      project={p}
      onProjectChange={setP}
      repository={r}
      onRepositoryChange={setR}
    />
  );
}

describe('ProjectPicker', () => {
  it('is disabled with a hint before an agent is chosen', () => {
    renderWithProviders(<Wrapper agent={null} />);
    expect(screen.getByRole('button', { name: 'Project' })).toBeDisabled();
    expect(screen.getByText('Select an agent first')).toBeInTheDocument();
  });

  it('preselects the project when exactly one is attached', async () => {
    renderWithProviders(<Wrapper agent={{ name: 'ag', projects: [{ name: 'backend' }] }} />);
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Project' })).toHaveTextContent('Backend Services'),
    );
  });

  it('offers the projects attached to the agent, not all namespace projects', async () => {
    const user = userEvent.setup();
    renderWithProviders(
      <Wrapper agent={{ name: 'ag', projects: [{ name: 'backend' }] }} />,
    );
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Project' })).not.toBeDisabled(),
    );
    await user.click(screen.getByRole('button', { name: 'Project' }));
    // mockProjects: web + backend; only attached (backend) must be offered.
    expect(screen.getByRole('option', { name: 'Backend Services' })).toBeInTheDocument();
    expect(screen.queryByRole('option', { name: 'Web App' })).not.toBeInTheDocument();
  });

  it('shows a repository picker when the project has several repositories', async () => {
    const user = userEvent.setup();
    renderWithProviders(
      <Wrapper agent={{ name: 'ag', projects: [{ name: 'backend' }] }} />,
    );
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Project' })).toHaveTextContent('Backend Services'),
    );
    // backend has two repositories (api-server, worker) -> Repository appears.
    expect(screen.getByRole('button', { name: 'Repository' })).toBeInTheDocument();
  });

  it('does not show a repository picker when the project has one or no repositories', async () => {
    renderWithProviders(
      <Wrapper agent={{ name: 'ag', projects: [{ name: 'web' }] }} />,
    );
    // web has a single repository (webapp) -> no Repository picker.
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Project' })).toHaveTextContent('Web App'),
    );
    expect(screen.queryByRole('button', { name: 'Repository' })).not.toBeInTheDocument();
  });
});
