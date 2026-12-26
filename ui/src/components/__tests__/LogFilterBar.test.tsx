import { describe, it, expect, vi } from 'vitest';
import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { renderWithProviders } from '../../test/utils';
import LogFilterBar from '../LogFilterBar';
import type { LogSourceOption } from '../../utils/logTypes';
import { DEFAULT_FILTERS } from '../../utils/logFilters';

const sources: LogSourceOption[] = [
  { id: 'pod:controller', label: 'Controller · controller', group: 'control', pod: 'controller' },
  { id: 'agent:agent-a', label: 'agent-a', group: 'agents', agent: 'agent-a' },
];

function renderBar(overrides: Partial<React.ComponentProps<typeof LogFilterBar>> = {}) {
  const onApply = vi.fn();
  const utils = renderWithProviders(
    <LogFilterBar
      sources={sources}
      filters={DEFAULT_FILTERS}
      onApply={onApply}
      maxLines={1000}
      previous={false}
      onPreviousChange={vi.fn()}
      present={{ objects: [], jobs: [], sessions: [] }}
      canPrevious={false}
      containers={[]}
      container=""
      onContainerChange={vi.fn()}
      shown={3}
      loaded={10}
      {...overrides}
    />,
  );
  return { onApply, ...utils };
}

describe('LogFilterBar', () => {
  it('renders the controls and the shown/loaded counter', () => {
    renderBar();
    expect(screen.getByRole('button', { name: /Source/ })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /Level/ })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /Time Range/ })).toBeInTheDocument();
    expect(screen.getByLabelText('Object')).toBeInTheDocument();
    expect(screen.getByLabelText('Job')).toBeInTheDocument();
    expect(screen.getByLabelText('Session')).toBeInTheDocument();
    expect(screen.getByLabelText('Text')).toBeInTheDocument();
    expect(screen.getByLabelText('Max Lines')).toHaveTextContent('1000');
    expect(screen.getByTestId('log-line-count')).toHaveTextContent('3 of 10');
  });

  it('shows a removable chip and enables Clear for active filters', async () => {
    const user = userEvent.setup();
    const { onApply } = renderBar({ filters: { ...DEFAULT_FILTERS, object: 'agent-a', minLevel: 'warn' } });

    const chips = await screen.findAllByTestId('log-filter-chip');
    expect(chips.length).toBe(2);
    expect(screen.getByText('Object: agent-a')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Clear' })).toBeEnabled();

    // Removing one chip clears just that filter and keeps the others.
    await user.click(screen.getByText('Object: agent-a'));
    expect(onApply).toHaveBeenCalledWith(
      expect.objectContaining({ object: '', minLevel: 'warn' }),
      1000,
    );
  });

  it('names each chip as the filter it removes, distinct from the source control', () => {
    renderBar({ filters: { ...DEFAULT_FILTERS, sources: ['pod:controller'], minLevel: 'warn' } });
    expect(screen.getByRole('button', { name: 'Remove Filter Source: Controller · controller' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Remove Filter Level: warn' })).toBeInTheDocument();
    // The MultiSelect control keeps its own name.
    expect(screen.getByRole('button', { name: /^Source: ?Controller · controller$/ })).toBeInTheDocument();
  });

  it('marks an invalid regular expression', () => {
    renderBar({ filters: { ...DEFAULT_FILTERS, text: '([a-z', textIsRegex: true } });
    expect(screen.getByText('Invalid regular expression')).toBeInTheDocument();
  });

  it('clears the filters to the defaults', async () => {
    const user = userEvent.setup();
    const { onApply } = renderBar({
      filters: { ...DEFAULT_FILTERS, object: 'x', minLevel: 'error', text: 'y' },
    });
    await user.click(screen.getByRole('button', { name: 'Clear' }));
    expect(onApply).toHaveBeenCalledWith(expect.objectContaining({ object: '', minLevel: 'info' }), 1000);
  });

  it('applies a changed filter only with Apply or Enter', async () => {
    const user = userEvent.setup();
    const { onApply } = renderBar();
    expect(screen.getByRole('button', { name: 'Apply' })).toBeDisabled();
    await user.type(screen.getByLabelText('Object'), 'agent-a');
    expect(onApply).not.toHaveBeenCalled();
    await user.click(screen.getByRole('button', { name: 'Apply' }));
    expect(onApply).toHaveBeenLastCalledWith(expect.objectContaining({ object: 'agent-a' }), 1000);
    await user.type(screen.getByLabelText('Object'), '{Enter}');
    expect(onApply).toHaveBeenCalledTimes(2);
  });
});
