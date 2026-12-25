import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import InstructionsEditor from '../InstructionsEditor';

describe('InstructionsEditor', () => {
  it('edits the ConfigMap and key', () => {
    const onChange = vi.fn();
    render(<InstructionsEditor value={{}} onChange={onChange} idPrefix="job-instructions" />);
    fireEvent.change(screen.getByPlaceholderText('run-instructions'), { target: { value: 'my-cm' } });
    expect(onChange).toHaveBeenCalledWith({ name: 'my-cm' });
    fireEvent.change(screen.getByPlaceholderText('instructions.md'), {
      target: { value: 'instructions.md' },
    });
    expect(onChange).toHaveBeenLastCalledWith({ key: 'instructions.md' });
  });

  it('toggles the optional flag', () => {
    const onChange = vi.fn();
    const { rerender } = render(<InstructionsEditor value={{ name: 'cm' }} onChange={onChange} />);
    const box = screen.getByRole('checkbox');
    fireEvent.click(box);
    expect(onChange).toHaveBeenLastCalledWith({ name: 'cm', optional: true });
    rerender(<InstructionsEditor value={{ name: 'cm', optional: true }} onChange={onChange} />);
    fireEvent.click(box);
    expect(onChange).toHaveBeenLastCalledWith({ name: 'cm', optional: undefined });
  });

  it('renders the stored values', () => {
    render(<InstructionsEditor value={{ name: 'cm', key: 'k', optional: true }} onChange={() => {}} />);
    expect(screen.getByDisplayValue('cm')).toBeInTheDocument();
    expect(screen.getByDisplayValue('k')).toBeInTheDocument();
    expect(screen.getByRole('checkbox')).toBeChecked();
  });
});
