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

function select(id: string): HTMLSelectElement {
  return screen.getByLabelText(id) as HTMLSelectElement;
}

describe('CompactionSection tri-state', () => {
  it('renders Auto Compaction and Compact Before Retry as tri-state selects', () => {
    render(<Both value={{}} onChange={() => {}} />);
    const auto = select('Auto Compaction');
    const before = select('Compact Before Retry');
    expect(auto.value).toBe('inherit');
    expect(before.value).toBe('inherit');
    const opts = Array.from(auto.options).map((o) => o.value);
    expect(opts).toEqual(['inherit', 'on', 'off']);
  });

  it('maps an unset value to Inherited and an explicit value to On or Off', () => {
    const { rerender } = render(<Both value={{}} onChange={() => {}} />);
    expect(select('Auto Compaction').value).toBe('inherit');

    rerender(<Both value={{ auto: true }} onChange={() => {}} />);
    expect(select('Auto Compaction').value).toBe('on');

    rerender(<Both value={{ auto: false }} onChange={() => {}} />);
    expect(select('Auto Compaction').value).toBe('off');
  });

  it('reports On and Off through onChange', () => {
    const onChange = vi.fn();
    render(<Both value={{}} onChange={onChange} />);

    fireEvent.change(select('Auto Compaction'), { target: { value: 'on' } });
    expect(onChange).toHaveBeenLastCalledWith({ auto: true });

    fireEvent.change(select('Auto Compaction'), { target: { value: 'off' } });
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
