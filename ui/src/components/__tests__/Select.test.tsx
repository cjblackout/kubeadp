import React from 'react';
import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import Select from '../Select';

const fewOptions = [
  { value: 'a', label: 'Alpha' },
  { value: 'b', label: 'Beta' },
  { value: 'c', label: 'Gamma' },
];

const manyOptions = Array.from({ length: 10 }, (_, i) => ({
  value: `opt-${i + 1}`,
  label: `Option ${i + 1}`,
}));

describe('Select', () => {
  it('renders placeholder when no value is selected', () => {
    render(<Select options={fewOptions} value="" onChange={() => {}} placeholder="Select a value" />);
    expect(screen.getByRole('button')).toHaveTextContent('Select a value');
  });

  it('does not show search box when options <= 8', () => {
    render(<Select options={fewOptions} value="" onChange={() => {}} />);
    fireEvent.click(screen.getByRole('button'));
    expect(screen.queryByPlaceholderText('Search')).not.toBeInTheDocument();
  });

  it('shows search box when options > 8 and filters options', () => {
    render(<Select options={manyOptions} value="" onChange={() => {}} />);
    fireEvent.click(screen.getByRole('button'));
    const search = screen.getByPlaceholderText('Search');
    expect(search).toBeInTheDocument();

    fireEvent.change(search, { target: { value: 'Option 10' } });
    expect(screen.getByRole('option', { name: 'Option 10' })).toBeInTheDocument();
    expect(screen.queryByRole('option', { name: 'Option 2' })).not.toBeInTheDocument();
  });

  it('calls onChange when an option is clicked', () => {
    const onChange = vi.fn();
    render(<Select options={fewOptions} value="" onChange={onChange} />);
    fireEvent.click(screen.getByRole('button'));
    fireEvent.click(screen.getByRole('option', { name: 'Beta' }));
    expect(onChange).toHaveBeenCalledWith('b');
  });

  it('supports keyboard navigation with ArrowDown, Enter, and Escape', () => {
    const onChange = vi.fn();
    render(<Select options={fewOptions} value="a" onChange={onChange} />);
    const trigger = screen.getByRole('button');

    // Open with ArrowDown
    fireEvent.keyDown(trigger, { key: 'ArrowDown' });
    expect(screen.getByRole('listbox')).toBeInTheDocument();

    // Move down from 'a' (index 0) to 'b' (index 1) and press Enter
    fireEvent.keyDown(trigger, { key: 'ArrowDown' });
    fireEvent.keyDown(trigger, { key: 'Enter' });
    expect(onChange).toHaveBeenCalledWith('b');

    // Reopen and close with Escape
    fireEvent.keyDown(trigger, { key: 'Enter' });
    expect(screen.getByRole('listbox')).toBeInTheDocument();
    fireEvent.keyDown(trigger, { key: 'Escape' });
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument();
  });

  it('portals the listbox into document.body outside overflow-hidden containers', () => {
    const onChange = vi.fn();
    const { container } = render(
      <div className="overflow-hidden" data-testid="clipped-card">
        <Select options={fewOptions} value="" onChange={onChange} />
      </div>,
    );
    fireEvent.click(screen.getByRole('button'));
    const listbox = screen.getByRole('listbox');
    expect(listbox.parentElement).toBe(document.body);
    expect(container.contains(listbox)).toBe(false);
    expect(listbox).toHaveAttribute('data-portal', 'true');

    fireEvent.click(screen.getByRole('option', { name: 'Gamma' }));
    expect(onChange).toHaveBeenCalledWith('c');
  });
});
