import { useLayoutEffect, useState, useCallback } from 'react';

export interface DropdownPositionOptions {
  /** Minimum width in pixels for the floating menu. */
  minWidth?: number;
  /** Whether to match the trigger element's width (at least minWidth). */
  matchWidth?: boolean;
  /** Preferred maximum height of the menu in pixels. */
  maxHeight?: number;
  /** Gap in pixels between trigger and menu. */
  gap?: number;
}

export interface DropdownPosition {
  style: React.CSSProperties;
  maxListHeight: number;
  placement: 'bottom' | 'top';
}

const VIEWPORT_PADDING = 8;

export function useDropdownPosition(
  triggerRef: React.RefObject<HTMLElement | null>,
  isOpen: boolean,
  options: DropdownPositionOptions = {},
): DropdownPosition {
  const { minWidth = 140, matchWidth = true, maxHeight = 260, gap = 4 } = options;

  const [pos, setPos] = useState<DropdownPosition>({
    style: { position: 'fixed', top: 0, left: 0, minWidth, zIndex: 9999 },
    maxListHeight: Math.min(200, maxHeight),
    placement: 'bottom',
  });

  const update = useCallback(() => {
    const el = triggerRef.current;
    if (!el) return;

    const rect = el.getBoundingClientRect();
    const vw = window.innerWidth || 1024;
    const vh = window.innerHeight || 768;

    const spaceBelow = Math.max(0, vh - rect.bottom - gap - VIEWPORT_PADDING);
    const spaceAbove = Math.max(0, rect.top - gap - VIEWPORT_PADDING);

    const flipUp = spaceBelow < Math.min(maxHeight, 180) && spaceAbove > spaceBelow;
    const placement: 'bottom' | 'top' = flipUp ? 'top' : 'bottom';
    const availableHeight = flipUp ? spaceAbove : spaceBelow;
    const maxListHeight = Math.max(80, Math.min(maxHeight, availableHeight - 16));

    const width = matchWidth ? Math.max(rect.width, minWidth) : minWidth;
    let left = rect.left;
    if (left + width > vw - VIEWPORT_PADDING) {
      // No room to the right: end where the trigger ends.
      left = Math.min(rect.right, vw - VIEWPORT_PADDING) - width;
    }
    if (left < VIEWPORT_PADDING) {
      left = VIEWPORT_PADDING;
    }

    const style: React.CSSProperties = {
      position: 'fixed',
      left,
      zIndex: 9999,
      ...(matchWidth ? { width: Math.max(rect.width, minWidth) } : { minWidth }),
      ...(flipUp
        ? { bottom: Math.max(VIEWPORT_PADDING, vh - rect.top + gap) }
        : { top: rect.bottom + gap }),
    };

    setPos({ style, maxListHeight, placement });
  }, [triggerRef, minWidth, matchWidth, maxHeight, gap]);

  useLayoutEffect(() => {
    if (!isOpen) return;
    update();

    const handleUpdate = () => update();
    window.addEventListener('resize', handleUpdate);
    window.addEventListener('scroll', handleUpdate, true);
    return () => {
      window.removeEventListener('resize', handleUpdate);
      window.removeEventListener('scroll', handleUpdate, true);
    };
  }, [isOpen, update]);

  return pos;
}
