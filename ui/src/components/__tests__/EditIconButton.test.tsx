import { describe, it, expect } from 'vitest';
import { render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { EditIconButton, detailIconButtonClasses } from '../EditIconButton';
import RawButton from '../RawButton';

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

describe('EditIconButton', () => {
  it('renders as a Link with accessible name and tooltip when `to` is set', () => {
    renderWithProviders(<EditIconButton to="/agents/default/worker/edit" />);

    const link = screen.getByRole('link', { name: 'Edit' });
    expect(link).toHaveAttribute('href', '/agents/default/worker/edit');
    expect(link).toHaveAttribute('title', 'Edit');
    expect(link).toHaveAttribute('data-testid', 'edit-button');
    expect(link.querySelector('svg')).toBeInTheDocument();
  });

  it('renders as a button when onClick is set', () => {
    renderWithProviders(<EditIconButton onClick={() => {}} label="Edit item" />);

    const button = screen.getByRole('button', { name: 'Edit item' });
    expect(button).toHaveAttribute('title', 'Edit item');
    expect(button).toHaveAttribute('data-testid', 'edit-button');
    expect(button.querySelector('svg')).toBeInTheDocument();
  });

  it('shares the exact same trigger classes as the Raw icon button', () => {
    const { container } = renderWithProviders(
      <>
        <EditIconButton to="/x/edit" />
        <RawButton loadYaml={() => 'kind: X'} />
      </>
    );

    const editTrigger = container.querySelector('[data-testid="edit-button"]');
    const rawTrigger = container.querySelector('[data-testid="raw-button"]');
    expect(editTrigger).toHaveClass(...detailIconButtonClasses.split(' '));
    expect(rawTrigger).toHaveClass(...detailIconButtonClasses.split(' '));
    expect(editTrigger?.getAttribute('class')).toBe(rawTrigger?.getAttribute('class'));
  });
});
