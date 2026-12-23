import React, { useState } from 'react';
import { describe, it, expect } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { renderWithProviders } from '../../test/utils';
import JobOptionsForm, {
  emptyJobOptions,
  JobOptions,
  jobOptionsFromSpec,
  jobOptionsToRequest,
} from '../JobOptionsForm';
import { specPatch } from '../../forms/spec';

// A stored job spec with every worker option set, as the server returns it.
const STORED_JOB_SPEC: Record<string, unknown> = {
  description: 'nightly',
  agentRef: { name: 'worker-1' },
  contexts: [{ type: 'Text', name: 'note', text: 'hello' }],
  project: 'workspace',
  gitRef: 'develop',
  model: 'claude-3-5-sonnet',
  effort: 'high',
  plan: true,
  sandbox: true,
  addDirs: ['/opt/extra', '/data'],
  printTimeout: '30s',
  proxy: 'http://proxy:3128',
  hindsight: { enabled: true, bank: 'team-a', query: 'recall', turnSync: true },
  fromPatch: { configMapKeyRef: { name: 'patch-cm', key: 'p1', optional: true } },
  fromWorktree: '/wt/feature',
  maxRuntime: '2h',
  stallPolicy: { enabled: true, threshold: '20m', maxRetries: 3, backoff: '1m', backoffMax: '10m' },
  timeout: '30m',
  attach: { jobId: 'job-123' },
};

function Wrapper({ agent }: { agent?: { name: string; projects?: Array<{ name: string }> } }) {
  const [opts, setOpts] = useState<JobOptions>(emptyJobOptions);
  return <JobOptionsForm value={opts} onChange={setOpts} namespace="default" agent={agent} />;
}

const agent = { name: 'claude-dev', projects: [{ name: 'backend' }] };

describe('JobOptionsForm', () => {
  it('disables the project picker until an agent is selected', async () => {
    const user = userEvent.setup();
    renderWithProviders(<Wrapper />);
    await user.click(screen.getByRole('button', { name: /Source and Project/i }));
    const projectBtn = screen.getByRole('button', { name: 'Project' });
    expect(projectBtn).toBeDisabled();
    expect(screen.getByText('Select an agent first')).toBeInTheDocument();
  });

  it('cascades project -> repository -> branch and preselects default branch', async () => {
    const user = userEvent.setup();
    renderWithProviders(<Wrapper agent={agent} />);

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

describe('Job round-trip (stored spec -> form -> patch)', () => {
  it('round-trips an unchanged job spec to an empty worker patch', () => {
    const opts = jobOptionsFromSpec(STORED_JOB_SPEC);
    const built = {
      ...STORED_JOB_SPEC,
      ...jobOptionsToRequest(opts),
    };
    expect(specPatch(STORED_JOB_SPEC, built)).toEqual({});
  });

  it('patches only the changed field when one option changes', () => {
    const opts = {
      ...jobOptionsFromSpec(STORED_JOB_SPEC),
      model: 'gemini-2.0-flash',
    };
    const built = { ...STORED_JOB_SPEC, ...jobOptionsToRequest(opts) };
    expect(specPatch(STORED_JOB_SPEC, built)).toEqual({ model: 'gemini-2.0-flash' });
  });
});
