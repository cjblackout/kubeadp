import { describe, it, expect, vi, afterEach } from 'vitest';
import { screen, fireEvent, within } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import JobTranscriptViewer, { RAW_PORTION_BYTES } from '../JobTranscriptViewer';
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
    expect(screen.queryByRole('button', { name: 'Load Previous' })).not.toBeInTheDocument();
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
    expect(read).toHaveBeenLastCalledWith('default', 'job-2', 10, RAW_PORTION_BYTES);
  });

  it('loads the latest log portion first and the earlier one on demand', async () => {
    const reps = RAW_PORTION_BYTES / 4; // 'aaa\n' is 4 bytes, so each portion is one RAW_PORTION_BYTES
    const first = 'aaa\n'.repeat(reps);
    const last = 'bbb\n'.repeat(reps);
    const log = first + last;
    // A server without limit support: every read answers from the offset to the end.
    const read = vi.spyOn(api, 'getJobLog').mockImplementation(async (_ns, _name, offset = 0) => {
      const start = Math.min(offset, log.length);
      return { log: log.slice(start), next_offset: log.length };
    });
    const { container } = renderWithProviders(
      <JobTranscriptViewer namespace="default" name="job-3" isRunning={false} />,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Show Raw' }));

    // The probe (an offset past the end) learns the total; only the latest portion is shown.
    const pre = await vi.waitFor(() => {
      const el = container.querySelector('pre');
      if (!el) throw new Error('pre not rendered yet');
      return el;
    });
    await vi.waitFor(() => expect(pre.textContent).toBe(last));
    expect(read.mock.calls[0]?.[2]).toBe(2 ** 32);
    expect(read.mock.calls[1]?.[2]).toBe(RAW_PORTION_BYTES);

    fireEvent.click(await screen.findByRole('button', { name: 'Load Previous' }));
    // The response covers the earlier portion AND the tail again; only the
    // requested window is kept.
    await vi.waitFor(() => expect(pre.textContent).toBe(first + last));
    expect(screen.queryByRole('button', { name: 'Load Previous' })).not.toBeInTheDocument();
    expect(read.mock.calls[2]?.[2]).toBe(0);
    expect(read.mock.calls[2]?.[3]).toBe(RAW_PORTION_BYTES);
  });

  it('reads a long transcript to its end', async () => {
    const read = vi
      .spyOn(api, 'getJobTranscript')
      .mockResolvedValueOnce({ entries: [entry('assistant', 'First', { step: '1' })], next_offset: 10, has_more: true })
      .mockResolvedValue({ entries: [entry('assistant', 'Last', { step: '2' })], next_offset: 20, has_more: false });
    renderWithProviders(<JobTranscriptViewer namespace="default" name="job-3" isRunning={false} />);

    expect(await screen.findByText('Last')).toBeInTheDocument();
    expect(screen.getByText('First')).toBeInTheDocument();
    expect(read).toHaveBeenLastCalledWith('default', 'job-3', 10, RAW_PORTION_BYTES);
  });
});
