// Copyright Contributors to the kubeadp project
import { renderHook } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { useDropdownPosition } from '../useDropdownPosition';

function leftFor(rect: { left: number; right: number }) {
  const el = document.createElement('button');
  vi.spyOn(el, 'getBoundingClientRect').mockReturnValue({
    ...rect,
    width: rect.right - rect.left,
    top: 100,
    bottom: 130,
  } as DOMRect);
  const trigger = { current: el };
  const { result } = renderHook(() =>
    useDropdownPosition(trigger, true, { minWidth: 192, matchWidth: false }),
  );
  return result.current.style.left;
}

describe('useDropdownPosition', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('starts at the trigger and ends with it when there is no room to the right', () => {
    vi.stubGlobal('innerWidth', 1440);
    expect(leftFor({ left: 300, right: 370 })).toBe(300);
    expect(leftFor({ left: 1331, right: 1400 })).toBe(1400 - 192);
  });

  it('stays inside a narrow window', () => {
    vi.stubGlobal('innerWidth', 180);
    expect(leftFor({ left: 100, right: 170 })).toBe(8);
  });
});
