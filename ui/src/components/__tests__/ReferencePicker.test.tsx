import React from 'react';
import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import ReferencePicker from '../ReferencePicker';

function renderWithQuery(ui: React.ReactElement) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

describe('ReferencePicker', () => {
  it('renders static options and selects a value', () => {
    const onChange = vi.fn();
    renderWithQuery(
      <ReferencePicker
        kind="secret"
        namespace="default"
        value=""
        onChange={onChange}
        options={[
          { value: 'git-token', label: 'git-token' },
          { value: 'api-key', label: 'api-key' },
        ]}
      />,
    );
    fireEvent.click(screen.getByRole('button'));
    fireEvent.click(screen.getByRole('option', { name: 'api-key' }));
    expect(onChange).toHaveBeenCalledWith('api-key');
  });

  it('shows empty state hint when no options exist', () => {
    renderWithQuery(
      <ReferencePicker
        kind="secret"
        namespace="default"
        value=""
        onChange={() => {}}
        options={[]}
      />,
    );
    expect(screen.getByText(/No secrets found in default/i)).toBeInTheDocument();
  });

  it('supports Other fallback input when allowCustom is enabled', () => {
    const onChange = vi.fn();
    renderWithQuery(
      <ReferencePicker
        kind="secret"
        namespace="default"
        value=""
        onChange={onChange}
        allowCustom
        options={[{ value: 'git-token', label: 'git-token' }]}
      />,
    );
    fireEvent.click(screen.getByRole('button'));
    fireEvent.click(screen.getByRole('option', { name: 'Other...' }));

    const customInput = screen.getByLabelText('Custom secret');
    fireEvent.change(customInput, { target: { value: 'custom-secret' } });
    expect(onChange).toHaveBeenCalledWith('custom-secret');
  });
});
