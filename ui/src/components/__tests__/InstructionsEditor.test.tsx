import { describe, it, expect, vi } from 'vitest';
import { screen, fireEvent, waitFor } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import { pick } from '../../test/forms';
import InstructionsEditor from '../InstructionsEditor';

describe('InstructionsEditor', () => {
  it('edits the ConfigMap and key', async () => {
    const onChange = vi.fn();
    renderWithProviders(<InstructionsEditor value={{}} onChange={onChange} idPrefix="job-instructions" />);
    await pick('job-instructions-name', 'Other');
    fireEvent.change(screen.getByLabelText('Custom config map'), { target: { value: 'my-cm' } });
    await waitFor(() => expect(onChange).toHaveBeenLastCalledWith({ name: 'my-cm' }));
    fireEvent.change(screen.getByPlaceholderText('instructions.md'), {
      target: { value: 'instructions.md' },
    });
    expect(onChange).toHaveBeenLastCalledWith({ key: 'instructions.md' });
  });

  it('toggles the optional flag', () => {
    const onChange = vi.fn();
    const { rerender } = renderWithProviders(<InstructionsEditor value={{ name: 'cm' }} onChange={onChange} />);
    const box = screen.getByRole('checkbox');
    fireEvent.click(box);
    expect(onChange).toHaveBeenLastCalledWith({ name: 'cm', optional: true });
    rerender(<InstructionsEditor value={{ name: 'cm', optional: true }} onChange={onChange} />);
    fireEvent.click(box);
    expect(onChange).toHaveBeenLastCalledWith({ name: 'cm', optional: undefined });
  });

  it('renders the stored values', () => {
    renderWithProviders(<InstructionsEditor value={{ name: 'cm', key: 'k', optional: true }} onChange={() => {}} />);
    expect(screen.getByLabelText('ConfigMap')).toBeInTheDocument();
    expect(screen.getByDisplayValue('k')).toBeInTheDocument();
    expect(screen.getByRole('checkbox')).toBeChecked();
  });
});
