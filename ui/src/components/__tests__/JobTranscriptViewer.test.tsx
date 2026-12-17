import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, waitFor, fireEvent } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import JobTranscriptViewer from '../JobTranscriptViewer';
import api from '../../api/client';

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client');
  const mockedApi = {
    ...actual.api,
    getJobLog: vi.fn(),
  };
  return {
    ...actual,
    default: mockedApi,
    api: mockedApi,
  };
});

function renderWithQuery(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
}

describe('JobTranscriptViewer', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('renders readable transcript from JSON event lines and supports Raw toggle', async () => {
    const rawLog = [
      JSON.stringify({ type: 'step_start', sessionID: 'ses_1', part: { type: 'step-start' } }),
      JSON.stringify({ type: 'text', sessionID: 'ses_1', part: { type: 'text', text: 'Inspecting the repository now.' } }),
      JSON.stringify({
        type: 'tool_use',
        sessionID: 'ses_1',
        part: {
          type: 'tool',
          tool: 'bash',
          state: { status: 'completed', input: { command: 'ls -la' }, output: 'README.md' },
        },
      }),
      JSON.stringify({ type: 'step_finish', sessionID: 'ses_1', part: { type: 'step-finish', reason: 'stop' } }),
    ].join('\n');

    vi.mocked(api.getJobLog).mockResolvedValue({ log: rawLog, next_offset: rawLog.length });

    renderWithQuery(<JobTranscriptViewer namespace="default" name="job-1" isRunning={false} />);

    await waitFor(() => expect(screen.getByText('Inspecting the repository now.')).toBeInTheDocument());
    expect(screen.getByText('Step started')).toBeInTheDocument();
    expect(screen.getByText('Step finished (stop)')).toBeInTheDocument();
    expect(screen.getByText('bash')).toBeInTheDocument();
    // Raw JSON should not be shown in formatted mode
    expect(screen.queryByText(/"sessionID":"ses_1"/)).not.toBeInTheDocument();

    // Toggle to Raw
    fireEvent.click(screen.getByRole('button', { name: 'Raw' }));
    expect(screen.getAllByText(/"sessionID":"ses_1"/).length).toBeGreaterThan(0);

    // Toggle back to Formatted
    fireEvent.click(screen.getByRole('button', { name: 'Formatted' }));
    expect(screen.getByText('Inspecting the repository now.')).toBeInTheDocument();
  });
});
