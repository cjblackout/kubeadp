import { describe, it, expect, vi } from 'vitest';
import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { renderWithProviders } from '../../test/utils';
import LogTable, { type LogLine } from '../LogTable';

const lines: LogLine[] = [
  {
    id: '1',
    time: '2026-12-23T10:00:01.123Z',
    level: 'info',
    component: 'server',
    text: 'hello',
    fields: { requestId: 'r-1' },
  },
  { id: '2', time: '2026-12-23T10:00:02.000Z', level: 'error', component: 'server', text: 'boom' },
];

describe('LogTable', () => {
  it('renders one row per line with the expected columns', () => {
    renderWithProviders(<LogTable lines={lines} />);
    expect(screen.getByRole('columnheader', { name: 'Time' })).toBeInTheDocument();
    expect(screen.getByRole('columnheader', { name: 'Level' })).toBeInTheDocument();
    expect(screen.getByRole('columnheader', { name: 'Component' })).toBeInTheDocument();
    expect(screen.getByRole('columnheader', { name: 'Object' })).toBeInTheDocument();
    expect(screen.getByRole('columnheader', { name: 'Text' })).toBeInTheDocument();
    expect(screen.getByText('hello')).toBeInTheDocument();
    expect(screen.getByText('boom')).toBeInTheDocument();
  });

  it('does not render the Agent column by default', () => {
    renderWithProviders(<LogTable lines={lines} />);
    expect(screen.queryByRole('columnheader', { name: 'Agent' })).not.toBeInTheDocument();
  });

  it('renders the Agent column when showAgentColumn is set', () => {
    renderWithProviders(<LogTable lines={[{ ...lines[0], agent: 'agent-alpha' }]} showAgentColumn />);
    expect(screen.getByRole('columnheader', { name: 'Agent' })).toBeInTheDocument();
    expect(screen.getByText('agent-alpha')).toBeInTheDocument();
  });

  it('expands a row to show its fields on click', async () => {
    const user = userEvent.setup();
    renderWithProviders(<LogTable lines={lines} />);
    expect(screen.queryByText('requestId')).not.toBeInTheDocument();
    await user.click(screen.getByText('hello'));
    expect(await screen.findByText('requestId')).toBeInTheDocument();
    expect(screen.getByText('r-1')).toBeInTheDocument();
  });

  it('shows the empty state when there are no lines', () => {
    renderWithProviders(<LogTable lines={[]} />);
    expect(screen.getByText('No log lines.')).toBeInTheDocument();
  });

  it('renders a job link in the Object cell and calls onJobLink without expanding', async () => {
    const user = userEvent.setup();
    const onJobLink = vi.fn();
    renderWithProviders(
      <LogTable
        lines={[{ ...lines[0], job: { namespace: 'default', name: 'job-1' } }]}
        onJobLink={onJobLink}
      />,
    );
    const link = screen.getByRole('button', { name: 'job-1' });
    await user.click(link);
    expect(onJobLink).toHaveBeenCalledTimes(1);
    expect(screen.queryByText('No additional fields.')).not.toBeInTheDocument();
  });

  it('renders a session link in the Object cell and calls onSessionLink', async () => {
    const user = userEvent.setup();
    const onSessionLink = vi.fn();
    renderWithProviders(
      <LogTable
        lines={[{ ...lines[0], session: { namespace: 'default', name: 'sess-1', agentRef: 'agent-a' } }]}
        onSessionLink={onSessionLink}
      />,
    );
    const link = screen.getByRole('button', { name: 'sess-1' });
    await user.click(link);
    expect(onSessionLink).toHaveBeenCalledTimes(1);
  });
});
