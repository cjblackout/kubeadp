import React from 'react';
import { describe, it, expect } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import CollapsibleSection from '../CollapsibleSection';

describe('CollapsibleSection', () => {
  it('is collapsed by default and toggles on click', () => {
    render(
      <CollapsibleSection title="Advanced">
        <div>Secret Field</div>
      </CollapsibleSection>,
    );

    const btn = screen.getByRole('button', { name: /Advanced/i });
    expect(btn).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByText('Secret Field')).not.toBeInTheDocument();

    fireEvent.click(btn);
    expect(btn).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByText('Secret Field')).toBeInTheDocument();

    fireEvent.click(btn);
    expect(btn).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByText('Secret Field')).not.toBeInTheDocument();
  });

  it('opens automatically when hasError is true', () => {
    const { rerender } = render(
      <CollapsibleSection title="Advanced" hasError={false}>
        <div>Error Field</div>
      </CollapsibleSection>,
    );

    expect(screen.queryByText('Error Field')).not.toBeInTheDocument();

    rerender(
      <CollapsibleSection title="Advanced" hasError={true}>
        <div>Error Field</div>
      </CollapsibleSection>,
    );

    expect(screen.getByRole('button', { name: /Advanced/i })).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByText('Error Field')).toBeInTheDocument();
  });
});
