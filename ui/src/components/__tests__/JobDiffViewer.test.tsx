import { describe, it, expect, vi, afterEach } from 'vitest';
import { screen } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import JobDiffViewer from '../JobDiffViewer';
import api, { ApiError } from '../../api/client';

describe('JobDiffViewer', () => {
  afterEach(() => vi.restoreAllMocks());

  it('renders the diff', async () => {
    vi.spyOn(api, 'getJobDiff').mockResolvedValue('diff --git a/a.go b/a.go\n+hello');
    renderWithProviders(<JobDiffViewer namespace="default" name="job-1" />);
    expect(await screen.findByText('diff --git a/a.go b/a.go')).toBeInTheDocument();
    expect(screen.getByText('+hello')).toBeInTheDocument();
  });

  it('shows a diff that is too large to serve with the remedy, not an error code', async () => {
    const message =
      "the diff of this job is larger than the 16 MiB limit served by the operator; " +
      "inspect the changes in the job's file list, or read the full patch on the Agent with kubeadp-cli job diff <job-id>";
    vi.spyOn(api, 'getJobDiff').mockRejectedValue(new ApiError(413, message, 'DiffTooLarge'));
    renderWithProviders(<JobDiffViewer namespace="default" name="job-2" />);

    const line = await screen.findByText(/16 MiB limit served by the operator/);
    expect(line).toHaveTextContent('kubeadp-cli job diff');
    expect(line).toHaveTextContent("the job's file list");
    expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument();
    expect(screen.queryByText(/No changes in the worktree/)).not.toBeInTheDocument();
  });
});
