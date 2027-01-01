import React, { useState } from 'react';
import { describe, it, expect, beforeEach } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { renderWithProviders } from '../../test/utils';
import { JobSourceFields, cleanJobSpec, type JobSpecInput } from '../../forms/jobSections';
import { specPatch } from '../../forms/spec';

const STORED_JOB_SPEC: JobSpecInput = {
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
  hindsight: { enabled: true, query: 'recall', turnSync: true },
  fromPatch: { configMapKeyRef: { name: 'patch-cm', key: 'p1', optional: true } },
  fromWorktree: '/wt/feature',
  maxRuntime: '2h',
  stallPolicy: { enabled: true, threshold: '20m', maxRetries: 3, backoff: '1m', backoffMax: '10m' },
  timeout: '30m',
};

function Wrapper({ agent }: { agent?: { name: string; projects?: Array<{ name: string }> } }) {
  const [spec, setSpec] = useState<JobSpecInput>({});
  return <JobSourceFields spec={spec} onChange={setSpec} namespace="default" agent={agent} />;
}

const agent = { name: 'claude-dev', projects: [{ name: 'backend' }] };

function StoredWrapper() {
  const [spec, setSpec] = useState<JobSpecInput>({ project: 'backend', repository: 'worker' });
  return <JobSourceFields spec={spec} onChange={setSpec} namespace="default" agent={agent} />;
}

describe('JobSourceFields', () => {
  beforeEach(() => {
    localStorage.clear();
  });

  it('disables the project picker until an agent is selected', () => {
    renderWithProviders(<Wrapper />);
    const projectBtn = document.getElementById('project')!;
    expect(projectBtn).toBeDisabled();
    expect(projectBtn).toHaveTextContent('Select an agent first');
    expect(document.getElementById('job-model')).toBeDisabled();
  });

  it('cascades project -> repository -> branch and preselects default branch', async () => {
    const user = userEvent.setup();
    renderWithProviders(<Wrapper agent={agent} />);

    const projectBtn = document.getElementById('project')!;
    await waitFor(() => expect(projectBtn).not.toBeDisabled());
    await user.click(projectBtn);
    await user.click(screen.getByRole('option', { name: 'Backend Services' }));

    const repoBtn = await screen.findByRole('button', { name: 'Context' });
    expect(repoBtn).not.toBeDisabled();
    await user.click(repoBtn);
    await user.click(screen.getByRole('option', { name: 'worker' }));

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Branch' })).toHaveTextContent('develop');
    });
  });

  it('does not preselect the default branch for a stored project', async () => {
    const user = userEvent.setup();
    renderWithProviders(<StoredWrapper />);
    const branchBtn = await screen.findByRole('button', { name: 'Branch' });
    await waitFor(() => expect(branchBtn).not.toBeDisabled());
    await user.click(branchBtn);
    await screen.findByRole('option', { name: 'develop' });
    expect(branchBtn).not.toHaveTextContent('develop');
    await user.click(branchBtn);
    await user.click(screen.getByRole('button', { name: 'Context' }));
    await user.click(screen.getByRole('option', { name: 'worker' }));
    await waitFor(() => expect(branchBtn).toHaveTextContent('develop'));
  });
});

describe('Job round-trip (stored spec -> cleanJobSpec -> patch)', () => {
  it('round-trips an unchanged job spec to an empty worker patch', () => {
    expect(specPatch(STORED_JOB_SPEC, cleanJobSpec(STORED_JOB_SPEC))).toEqual({});
  });

  it('patches only the changed field when one option changes', () => {
    const next = cleanJobSpec({ ...STORED_JOB_SPEC, model: 'gemini-2.0-flash' });
    expect(specPatch(STORED_JOB_SPEC, next)).toEqual({ model: 'gemini-2.0-flash' });
  });
});

describe('Job compaction (compact before retry)', () => {
  it('keeps explicit On and Off and omits undefined', () => {
    expect(cleanJobSpec({ compaction: { beforeRetry: true } }).compaction).toEqual({ beforeRetry: true });
    expect(cleanJobSpec({ compaction: { beforeRetry: false } }).compaction).toEqual({ beforeRetry: false });
    expect(cleanJobSpec({ compaction: {} }).compaction).toBeUndefined();
  });
});
