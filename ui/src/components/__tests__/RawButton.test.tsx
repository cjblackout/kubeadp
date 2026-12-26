import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import RawButton from '../RawButton';

vi.mock('../RawYamlPanel', () => ({
  default: ({ value }: { value: string }) => (
    <pre data-testid="raw-yaml-panel">{value}</pre>
  ),
}));

function renderWithProviders(ui: React.ReactElement) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>
  );
}

describe('RawButton', () => {
  beforeEach(() => {
    window.history.replaceState(null, '', '/');
  });

  afterEach(() => {
    window.history.replaceState(null, '', '/');
    vi.restoreAllMocks();
  });

  it('opens the Raw drawer, renders loader YAML, copies, and closes', async () => {
    const user = userEvent.setup();
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText },
      configurable: true,
    });

    const loadYaml = vi.fn().mockResolvedValue('apiVersion: kubeadp.io/v1alpha1\nkind: Job\n');

    renderWithProviders(
      <RawButton queryKey={['test-job']} loadYaml={loadYaml} resource="Job" subtitle="default/my-job" />
    );

    const trigger = screen.getByRole('button', { name: 'Raw' });
    expect(trigger).toBeInTheDocument();

    // Icon-only trigger: shared detail icon button with accessible name,
    // tooltip and a stable test id.
    expect(trigger).toHaveAttribute('title', 'Raw');
    expect(trigger).toHaveAttribute('data-testid', 'raw-button');
    expect(trigger.querySelector('svg')).toBeInTheDocument();

    await user.click(trigger);

    const dialog = await screen.findByRole('dialog', { name: 'Raw' });
    expect(dialog).toBeInTheDocument();

    await waitFor(() => {
      expect(screen.getByTestId('raw-yaml-panel')).toHaveTextContent('kind: Job');
    });
    expect(loadYaml).toHaveBeenCalledTimes(1);

    await user.click(screen.getByRole('button', { name: 'Copy' }));
    expect(writeText).toHaveBeenCalledWith('apiVersion: kubeadp.io/v1alpha1\nkind: Job\n');
    expect(screen.getByRole('button', { name: 'Copied' })).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Close' }));
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

  it('shows ErrorState when loading YAML fails', async () => {
    const user = userEvent.setup();
    const loadYaml = vi.fn().mockRejectedValue(new Error('network failure'));

    renderWithProviders(
      <RawButton queryKey={['test-err']} loadYaml={loadYaml} resource="Agent" />
    );

    await user.click(screen.getByRole('button', { name: 'Raw' }));

    await waitFor(() => {
      expect(screen.getByText('Connection Problem')).toBeInTheDocument();
      expect(screen.getByText('network failure')).toBeInTheDocument();
    });
    expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument();
  });

  it('opens automatically when URL hash is #yaml and clears hash on close', async () => {
    const user = userEvent.setup();
    window.history.replaceState(null, '', '/jobs/default/demo#yaml');
    const loadYaml = vi.fn().mockResolvedValue('kind: Job\n');

    renderWithProviders(
      <RawButton queryKey={['test-hash']} loadYaml={loadYaml} resource="Job" />
    );

    expect(await screen.findByRole('dialog', { name: 'Raw' })).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByTestId('raw-yaml-panel')).toHaveTextContent('kind: Job');
    });

    await user.keyboard('{Escape}');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(window.location.hash).toBe('');
  });
});
