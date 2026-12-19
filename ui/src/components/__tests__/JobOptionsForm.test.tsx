import React, { useState } from 'react';
import { describe, it, expect } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { renderWithProviders } from '../../test/utils';
import JobOptionsForm, { emptyJobOptions, JobOptions } from '../JobOptionsForm';

function Wrapper() {
  const [opts, setOpts] = useState<JobOptions>(emptyJobOptions);
  return <JobOptionsForm value={opts} onChange={setOpts} namespace="default" />;
}

describe('JobOptionsForm', () => {
  it('cascades project -> repository -> branch and preselects default branch', async () => {
    const user = userEvent.setup();
    renderWithProviders(<Wrapper />);

    await user.click(screen.getByRole('button', { name: /Source and Project/i }));

    const projectBtn = screen.getByRole('button', { name: 'Project' });
    await waitFor(() => expect(projectBtn).not.toBeDisabled());
    await user.click(projectBtn);

    await user.click(screen.getByRole('option', { name: 'Backend Services' }));

    const repoBtn = screen.getByRole('button', { name: 'Repository' });
    expect(repoBtn).not.toBeDisabled();
    await user.click(repoBtn);
    await user.click(screen.getByRole('option', { name: 'worker' }));

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Branch' })).toHaveTextContent('develop');
    });
  });
});
