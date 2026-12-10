import { describe, it, expect } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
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
  it('renders distinct colors per kind and folds reasoning by default', () => {
    const { container } = render(<LogView entries={SAMPLE_ENTRIES} mode="transcript" />);
    expect(screen.queryByText('Hidden thought')).toBeNull();
    const rows = container.querySelectorAll('[data-log-kind]');
    expect(rows.length).toBe(SAMPLE_ENTRIES.length);
    const colors = new Set(Array.from(rows).map((r) => (r as HTMLElement).style.color));
    expect(colors.size).toBe(SAMPLE_ENTRIES.length);
  });

  it('expands reasoning and highlights search matches', () => {
    render(<LogView entries={SAMPLE_ENTRIES} mode="transcript" />);
    fireEvent.click(screen.getAllByText('Expand')[0]);
    expect(screen.getByText('Hidden thought')).toBeTruthy();

    const search = screen.getByLabelText('Search logs');
    fireEvent.change(search, { target: { value: 'rate limit' } });
    expect(screen.getByText('Next error (1)')).toBeTruthy();
  });
});
