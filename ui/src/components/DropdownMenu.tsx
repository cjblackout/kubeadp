// Copyright Contributors to the kubeadp project

import React, { useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { useDropdownPosition } from '../hooks/useDropdownPosition';

export interface DropdownMenuItem {
  label: string;
  onSelect: () => void;
  disabled?: boolean;
  /** Small note behind the label, e.g. "emulated". */
  note?: string;
  danger?: boolean;
}

interface DropdownMenuProps {
  items: DropdownMenuItem[];
  /** Accessible name of the trigger. */
  label: string;
  /** Accessible name of the open menu. */
  menuLabel: string;
  title?: string;
  disabled?: boolean;
  triggerClassName: string;
  className?: string;
  children: React.ReactNode;
}

/** A button that opens a menu: arrow keys, Home, End, Escape and outside clicks work. */
export default function DropdownMenu({
  items,
  label,
  menuLabel,
  title,
  disabled = false,
  triggerClassName,
  className = 'relative inline-block',
  children,
}: DropdownMenuProps) {
  const [open, setOpen] = useState(false);
  const [activeIndex, setActiveIndex] = useState(0);
  const containerRef = useRef<HTMLDivElement>(null);
  const buttonRef = useRef<HTMLButtonElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const itemRefs = useRef<Array<HTMLButtonElement | null>>([]);

  const { style } = useDropdownPosition(buttonRef, open, {
    minWidth: 192,
    matchWidth: false,
    maxHeight: 400,
    gap: 8,
  });

  useEffect(() => {
    if (!open) return;
    const onMouseDown = (e: MouseEvent) => {
      const target = e.target as Node;
      if (!containerRef.current?.contains(target) && !menuRef.current?.contains(target)) setOpen(false);
    };
    document.addEventListener('mousedown', onMouseDown);
    return () => document.removeEventListener('mousedown', onMouseDown);
  }, [open]);

  useEffect(() => {
    if (open) itemRefs.current[activeIndex]?.focus();
  }, [open, activeIndex]);

  const handleKeyDown = (e: React.KeyboardEvent) => {
    if (!open) {
      if (e.key === 'ArrowDown') {
        e.preventDefault();
        setActiveIndex(0);
        setOpen(true);
      }
      return;
    }
    const count = items.length;
    const move: Record<string, (i: number) => number> = {
      ArrowDown: (i) => (i + 1) % count,
      ArrowUp: (i) => (i - 1 + count) % count,
      Home: () => 0,
      End: () => count - 1,
    };
    if (move[e.key]) {
      e.preventDefault();
      setActiveIndex(move[e.key]);
    } else if (e.key === 'Escape') {
      e.preventDefault();
      setOpen(false);
      buttonRef.current?.focus();
    } else if (e.key === 'Tab') {
      setOpen(false);
    }
  };

  return (
    <div ref={containerRef} className={className} onKeyDown={handleKeyDown}>
      <button
        ref={buttonRef}
        type="button"
        aria-label={label}
        aria-haspopup="menu"
        aria-expanded={open}
        title={title}
        disabled={disabled}
        onClick={() => {
          setActiveIndex(0);
          setOpen((v) => !v);
        }}
        className={triggerClassName}
      >
        {children}
      </button>
      {open &&
        createPortal(
          <div
            ref={menuRef}
            role="menu"
            aria-label={menuLabel}
            style={style}
            data-portal="true"
            className="w-48 max-h-[400px] overflow-y-auto rounded-lg bg-white border border-stone-200 shadow-lg py-1"
          >
            {items.map((item, idx) => (
              <button
                key={item.label}
                ref={(el) => {
                  itemRefs.current[idx] = el;
                }}
                type="button"
                role="menuitem"
                aria-disabled={item.disabled || undefined}
                onClick={() => {
                  if (item.disabled) return;
                  setOpen(false);
                  buttonRef.current?.focus();
                  item.onSelect();
                }}
                className={`w-full text-left px-3 py-2 text-sm hover:bg-stone-100 focus:bg-stone-100 focus:outline-none aria-disabled:opacity-50 aria-disabled:cursor-not-allowed ${
                  item.danger ? 'text-red-600' : 'text-stone-700'
                }`}
              >
                {item.label}
                {item.note && <span className="ml-1.5 text-xs text-stone-500">({item.note})</span>}
              </button>
            ))}
          </div>,
          document.body,
        )}
    </div>
  );
}
