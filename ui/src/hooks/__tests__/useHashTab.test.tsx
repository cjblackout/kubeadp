import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Link, MemoryRouter } from 'react-router-dom';
import { describe, expect, it } from 'vitest';
import { useHashTab } from '../useHashTab';

const TABS = ['overview', 'logs', 'diff'] as const;

function Page() {
  const [tab, changeTab] = useHashTab(TABS, 'overview');
  return (
    <>
      <p>open: {tab}</p>
      <button onClick={() => changeTab('diff')}>Diff</button>
      <Link to="#logs">Logs</Link>
    </>
  );
}

const renderAt = (address: string) =>
  render(
    <MemoryRouter initialEntries={[address]}>
      <Page />
    </MemoryRouter>,
  );

describe('useHashTab', () => {
  it('opens the tab of the address', () => {
    renderAt('/x#logs');
    expect(screen.getByText('open: logs')).toBeInTheDocument();
  });

  it('falls back for an unknown tab', () => {
    renderAt('/x#other');
    expect(screen.getByText('open: overview')).toBeInTheDocument();
  });

  it('follows a link to a tab, also a second time', async () => {
    renderAt('/x');
    await userEvent.click(screen.getByRole('link', { name: 'Logs' }));
    expect(screen.getByText('open: logs')).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Diff' }));
    expect(screen.getByText('open: diff')).toBeInTheDocument();
    expect(window.location.hash).toBe('#diff');
    await userEvent.click(screen.getByRole('link', { name: 'Logs' }));
    expect(screen.getByText('open: logs')).toBeInTheDocument();
  });
});
