import React from 'react';
import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import CopyButton from '../CopyButton';

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe('CopyButton', () => {
  it('shows the Copied title after a successful copy and resets after 2 seconds', async () => {
    vi.useFakeTimers();
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal('navigator', { clipboard: { writeText } });
    render(<CopyButton text="hello" />);
    const button = screen.getByTitle('Copy to clipboard');
    await act(async () => {
      fireEvent.click(button);
    });
    expect(writeText).toHaveBeenCalledWith('hello');
    expect(screen.getByTitle('Copied')).toBeTruthy();
    act(() => {
      vi.advanceTimersByTime(2000);
    });
    expect(screen.getByTitle('Copy to clipboard')).toBeTruthy();
  });

  it('shows a failure indicator when the clipboard rejects the write', async () => {
    vi.stubGlobal('navigator', {
      clipboard: { writeText: vi.fn().mockRejectedValue(new Error('denied')) },
    });
    render(<CopyButton text="hello" />);
    await act(async () => {
      fireEvent.click(screen.getByTitle('Copy to clipboard'));
    });
    expect(screen.getByTitle('Copy failed')).toBeTruthy();
  });

  it('shows a failure indicator when the clipboard is unavailable', async () => {
    vi.stubGlobal('navigator', {});
    render(<CopyButton text="hello" />);
    await act(async () => {
      fireEvent.click(screen.getByTitle('Copy to clipboard'));
    });
    expect(screen.getByTitle('Copy failed')).toBeTruthy();
  });
});
