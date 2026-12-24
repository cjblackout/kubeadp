import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { LogView } from '../LogView';
import type { LogEntry } from '../../api/client';

const SAMPLE_ENTRIES: LogEntry[] = [
  { plane: 'data', kind: 'prompt', level: 'info', text: 'Fix bug', job_id: 'j1' },
  { plane: 'data', kind: 'reasoning', level: 'debug', text: 'Hidden thought', job_id: 'j1' },
  { plane: 'data', kind: 'tool_call', level: 'info', text: '{"cmd":"ls"}', tool: 'bash', job_id: 'j1' },
  { plane: 'data', kind: 'tool_result', level: 'info', text: 'ok', job_id: 'j1' },
  { plane: 'data', kind: 'assistant', level: 'info', text: 'All done', job_id: 'j1' },
  { plane: 'control', kind: 'quota', level: 'error', text: '429 rate limit', job_id: 'j1' },
];

describe('LogView', () => {
  it('renders level-coloured rows in a dark terminal container and folds reasoning by default', () => {
    const { container } = render(
      <LogView
        entries={SAMPLE_ENTRIES}
        mode="transcript"
        toolbarExtras={<input aria-label="Filter by job ID" placeholder="Filter by job ID..." />}
      />,
    );
    expect(screen.queryByText('Hidden thought')).toBeNull();
    expect(screen.getByLabelText('Filter by job ID')).toBeTruthy();
    const rows = container.querySelectorAll('[data-log-kind]');
    expect(rows.length).toBe(SAMPLE_ENTRIES.length);
    const levels = new Set(Array.from(rows).map((r) => r.getAttribute('data-log-level')));
    expect(levels.has('info')).toBe(true);
    expect(levels.has('debug')).toBe(true);
    expect(levels.has('error')).toBe(true);
    expect(container.querySelector('.always-dark')).toBeTruthy();
  });

  it('expands reasoning and highlights search matches', () => {
    render(<LogView entries={SAMPLE_ENTRIES} mode="transcript" />);
    fireEvent.click(screen.getAllByText('Expand')[0]);
    expect(screen.getByText('Hidden thought')).toBeTruthy();

    const search = screen.getByLabelText('Search logs');
    fireEvent.change(search, { target: { value: 'rate limit' } });
    expect(screen.getByText('Next error (1)')).toBeTruthy();
  });

  it('marks the copy button when the clipboard write is denied', async () => {
    const writeText = vi.fn().mockRejectedValue(new Error('denied'));
    vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } });
    try {
      render(<LogView entries={SAMPLE_ENTRIES} mode="transcript" />);
      fireEvent.click(screen.getAllByTitle('Copy entry')[0]);
      await waitFor(() => expect(screen.getByTitle('Copy failed')).toBeTruthy());
      expect(writeText).toHaveBeenCalledWith('Fix bug');
    } finally {
      vi.unstubAllGlobals();
    }
  });
});
