import React from 'react';
import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import Checkbox from '../Checkbox';

describe('Checkbox', () => {
  it('renders checked and unchecked states and calls onChange on label click', () => {
    const onChange = vi.fn();
    render(<Checkbox checked={false} onChange={onChange} label="Enable sandbox" />);

    const input = screen.getByRole('checkbox', { name: 'Enable sandbox' });
    expect(input).not.toBeChecked();

    fireEvent.click(screen.getByText('Enable sandbox'));
    expect(onChange).toHaveBeenCalledWith(true);
  });

  it('supports indeterminate state with aria-checked mixed', () => {
    render(
      <Checkbox
        checked={false}
        indeterminate
        onChange={() => {}}
        aria-label="Select all"
      />
    );

    const input = screen.getByRole('checkbox', { name: 'Select all' }) as HTMLInputElement;
    expect(input.indeterminate).toBe(true);
    expect(input).toHaveAttribute('aria-checked', 'mixed');
  });
});
