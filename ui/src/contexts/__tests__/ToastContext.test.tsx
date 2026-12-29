import { act, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ToastProvider, useToast } from '../ToastContext';

function Probe() {
  const { toasts, addToast } = useToast();
  return (
    <>
      <button onClick={() => addToast('Saved')}>Add</button>
      <output>{toasts.map((t) => t.message).join(',')}</output>
    </>
  );
}

describe('ToastProvider', () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it('dismisses a toast after four seconds', () => {
    render(<ToastProvider><Probe /></ToastProvider>);
    act(() => screen.getByRole('button').click());
    expect(screen.getByRole('status')).toHaveTextContent('Saved');
    act(() => vi.advanceTimersByTime(4000));
    expect(screen.getByRole('status')).toBeEmptyDOMElement();
  });

  it('leaves no timer behind when it is unmounted', () => {
    const { unmount } = render(<ToastProvider><Probe /></ToastProvider>);
    act(() => screen.getByRole('button').click());
    expect(vi.getTimerCount()).toBeGreaterThan(0);
    unmount();
    expect(vi.getTimerCount()).toBe(0);
  });
});
