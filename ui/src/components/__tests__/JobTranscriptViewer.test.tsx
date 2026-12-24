import { describe, it, expect, vi, afterEach } from 'vitest';
import { screen, fireEvent } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import JobTranscriptViewer from '../JobTranscriptViewer';
import api, { type LogEntry } from '../../api/client';

const entry = (kind: LogEntry['kind'], text: string, more: Partial<LogEntry> = {}): LogEntry => ({
  plane: 'data',
  level: 'info',
  job_id: 'j1',
  kind,
  text,
  ...more,
});

describe('JobTranscriptViewer', () => {
  afterEach(() => vi.restoreAllMocks());

  it('shows texts, tools and thoughts instead of engine events, and the raw log on demand', async () => {
    vi.spyOn(api, 'getJobTranscript').mockResolvedValue({
      entries: [
        entry('status', 'step_start'),
        entry('reasoning', 'Which files are there?'),
        entry('assistant', 'Inspecting **the ', { step: 'c1/1' }),
        entry('assistant', 'repository**.', { step: 'c1/1' }),
        entry('tool_call', '', { step: 'c1/2', tool: 'run_command', input: { CommandLine: 'ls -la' } }),
        entry('tool_result', 'README.md', { step: 'c1/2', tool: 'run_command' }),
        entry('final', 'Done'),
      ],
      next_offset: 700,
    });
    vi.spyOn(api, 'getJobLog').mockResolvedValue({ log: '{"event":"init"}\n', next_offset: 16 });
    renderWithProviders(<JobTranscriptViewer namespace="default" name="job-1" isRunning={false} />);

    expect((await screen.findByText('the repository')).tagName).toBe('STRONG');
    expect(screen.getAllByText('run_command')).toHaveLength(1);
    expect(screen.getByText('ls -la')).toBeInTheDocument();
    expect(screen.getByText('README.md')).toBeInTheDocument();
    expect(screen.getByText('Thinking')).toBeInTheDocument();
    expect(screen.queryByText('step_start')).not.toBeInTheDocument();
    expect(screen.queryByText('Done')).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Show Raw' }));
    expect(await screen.findByText('{"event":"init"}')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Show Formatted' }));
    expect(screen.getByText('the repository')).toBeInTheDocument();
  });

  it('reads only what is new', async () => {
    const read = vi
      .spyOn(api, 'getJobTranscript')
      .mockResolvedValueOnce({ entries: [entry('assistant', 'First', { step: '1' })], next_offset: 10 })
      .mockResolvedValue({ entries: [entry('assistant', ' and second', { step: '1' })], next_offset: 20 });
    const { rerender } = renderWithProviders(
      <JobTranscriptViewer namespace="default" name="job-2" isRunning />,
    );
    await screen.findByText('First');
    rerender(<JobTranscriptViewer namespace="default" name="job-2" isRunning={false} />);

    expect(await screen.findByText('First and second')).toBeInTheDocument();
    expect(read).toHaveBeenLastCalledWith('default', 'job-2', 10);
  });

  it('reads a long transcript to its end', async () => {
    const read = vi
      .spyOn(api, 'getJobTranscript')
      .mockResolvedValueOnce({ entries: [entry('assistant', 'First', { step: '1' })], next_offset: 10, has_more: true })
      .mockResolvedValue({ entries: [entry('assistant', 'Last', { step: '2' })], next_offset: 20, has_more: false });
    renderWithProviders(<JobTranscriptViewer namespace="default" name="job-3" isRunning={false} />);

    expect(await screen.findByText('Last')).toBeInTheDocument();
    expect(screen.getByText('First')).toBeInTheDocument();
    expect(read).toHaveBeenLastCalledWith('default', 'job-3', 10);
  });
});
