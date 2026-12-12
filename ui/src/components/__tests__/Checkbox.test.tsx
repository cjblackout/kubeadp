import React from 'react';
import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import Checkbox from '../Checkbox';

describe('Checkbox', () => {
  it('renders label, hint, and toggles checked state', () => {
    const onChange = vi.fn();
    render(
      <Checkbox
        id="test-cb"
        checked={false}
        onChange={onChange}
        label="Sessions"
        hint="Persist conversation history"
      />,
    );

    const cb = screen.getByRole('checkbox', { name: /Sessions/i });
    expect(cb).not.toBeChecked();
    expect(screen.getByText('Persist conversation history')).toBeInTheDocument();

    fireEvent.click(cb);
    expect(onChange).toHaveBeenCalledWith(true);
  });

  it('respects disabled state', () => {
    render(<Checkbox checked={true} onChange={() => {}} label="Disabled" disabled />);
    expect(screen.getByRole('checkbox', { name: 'Disabled' })).toBeDisabled();
  });
});
