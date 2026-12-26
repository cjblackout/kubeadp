import React from 'react';
import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { CompactionSection, CompactionSectionProps } from '../CompactionSection';

function Both(props: Omit<CompactionSectionProps, 'part'>) {
  return (
    <>
      <CompactionSection part="basic" {...props} />
      <CompactionSection part="advanced" {...props} />
    </>
  );
}

const select = (label: string) => screen.getByLabelText(label);

describe('CompactionSection tri-state', () => {
  it('shows an unset value as inherited and an explicit one as On or Off', () => {
    const { rerender } = render(<Both value={{}} onChange={() => {}} />);
    expect(select('Auto Compaction')).toHaveTextContent(/^Inherit/);
    expect(select('Compact Before Retry')).toHaveTextContent(/^Inherit/);

    rerender(<Both value={{ auto: true }} onChange={() => {}} />);
    expect(select('Auto Compaction')).toHaveTextContent(/^On$/);

    rerender(<Both value={{ auto: false }} onChange={() => {}} />);
    expect(select('Auto Compaction')).toHaveTextContent(/^Off$/);
  });

  it('reports On and Off through onChange', () => {
    const onChange = vi.fn();
    render(<Both value={{}} onChange={onChange} />);

    fireEvent.click(select('Auto Compaction'));
    expect(screen.getAllByRole('option')).toHaveLength(3);
    fireEvent.click(screen.getByRole('option', { name: 'On' }));
    expect(onChange).toHaveBeenLastCalledWith({ auto: true });

    fireEvent.click(select('Auto Compaction'));
    fireEvent.click(screen.getByRole('option', { name: 'Off' }));
    expect(onChange).toHaveBeenLastCalledWith({ auto: false });
  });

  it('shows the inherited hint for a tri-state field when unset', () => {
    render(
      <Both
        value={{}}
        inherited={{ auto: false, beforeRetry: false }}
        showInherited
        onChange={() => {}}
      />,
    );
    // Both unset tri-state fields (auto and beforeRetry) show their inherited hint.
    expect(screen.getAllByText(/Inherited: Off/)).toHaveLength(2);
  });
});
