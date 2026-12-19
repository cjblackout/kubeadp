import React, { useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { useNavigate } from 'react-router-dom';
import { useDropdownPosition } from '../hooks/useDropdownPosition';

export interface CreateMenuItem {
  label: string;
  to: string;
}

export const CREATE_MENU_ITEMS: CreateMenuItem[] = [
  { label: 'Job', to: '/jobs/create' },
  { label: 'CronJob', to: '/cronjobs/create' },
  { label: 'Agent', to: '/agents/create' },
  { label: 'Agent Template', to: '/templates/create' },
  { label: 'Project', to: '/projects/create' },
  { label: 'Team', to: '/teams/create' },
  { label: 'Session', to: '/sessions/create' },
];

export interface CreateMenuProps {
  /** Compact icon-only trigger (e.g. collapsed sidebar rail). */
  collapsed?: boolean;
  /** Stretch trigger to full width of its container. */
  fullWidth?: boolean;
  className?: string;
}

export default function CreateMenu({
  collapsed = false,
  fullWidth = false,
  className = '',
}: CreateMenuProps = {}) {
  const [open, setOpen] = useState(false);
  const [activeIndex, setActiveIndex] = useState(0);
  const containerRef = useRef<HTMLDivElement>(null);
  const buttonRef = useRef<HTMLButtonElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const itemRefs = useRef<Array<HTMLButtonElement | null>>([]);
  const navigate = useNavigate();

  const { style: dropdownStyle } = useDropdownPosition(buttonRef, open, {
    minWidth: 192,
    matchWidth: false,
    maxHeight: 320,
    gap: 8,
  });

  useEffect(() => {
    if (!open) return;
    const onMouseDown = (e: MouseEvent) => {
      const target = e.target as Node;
      if (
        containerRef.current &&
        !containerRef.current.contains(target) &&
        (!menuRef.current || !menuRef.current.contains(target))
      ) {
        setOpen(false);
      }
    };
    document.addEventListener('mousedown', onMouseDown);
    return () => document.removeEventListener('mousedown', onMouseDown);
  }, [open]);

  useEffect(() => {
    if (open) {
      itemRefs.current[activeIndex]?.focus();
    }
  }, [open, activeIndex]);

  const closeAndReturnFocus = () => {
    setOpen(false);
    buttonRef.current?.focus();
  };

  const handleKeyDown = (e: React.KeyboardEvent) => {
    if (!open) {
      if (e.key === 'ArrowDown' || e.key === 'Enter' || e.key === ' ') {
        e.preventDefault();
        setActiveIndex(0);
        setOpen(true);
      }
      return;
    }

    switch (e.key) {
      case 'ArrowDown':
        e.preventDefault();
        setActiveIndex((prev) => (prev + 1) % CREATE_MENU_ITEMS.length);
        break;
      case 'ArrowUp':
        e.preventDefault();
        setActiveIndex((prev) => (prev - 1 + CREATE_MENU_ITEMS.length) % CREATE_MENU_ITEMS.length);
        break;
      case 'Home':
        e.preventDefault();
        setActiveIndex(0);
        break;
      case 'End':
        e.preventDefault();
        setActiveIndex(CREATE_MENU_ITEMS.length - 1);
        break;
      case 'Escape':
        e.preventDefault();
        closeAndReturnFocus();
        break;
    }
  };

  return (
    <div
      ref={containerRef}
      className={`relative ${fullWidth ? 'block w-full' : 'inline-block'} ${className}`}
      onKeyDown={handleKeyDown}
    >
      <button
        ref={buttonRef}
        type="button"
        aria-label="Create"
        aria-haspopup="menu"
        aria-expanded={open}
        title={collapsed ? 'Create' : undefined}
        onClick={() => {
          setActiveIndex(0);
          setOpen((v) => !v);
        }}
        className={`inline-flex items-center justify-center gap-2 ${
          collapsed ? 'px-0' : 'px-4'
        } py-2 text-sm font-medium rounded-lg bg-primary-500 text-white hover:bg-primary-600 transition-all shadow-sm ${
          fullWidth ? 'w-full' : ''
        }`}
      >
        <svg className="w-4 h-4 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5">
          <path d="M12 5v14M5 12h14" strokeLinecap="round" />
        </svg>
        {!collapsed && <span>Create</span>}
      </button>

      {open &&
        createPortal(
          <div
            ref={menuRef}
            role="menu"
            aria-label="Create resource"
            style={dropdownStyle}
            data-portal="true"
            className="w-48 rounded-lg bg-white dark:bg-stone-800 border border-stone-200 dark:border-stone-700 shadow-lg py-1"
          >
            {CREATE_MENU_ITEMS.map((item, idx) => (
              <button
                key={item.to}
                ref={(el) => {
                  itemRefs.current[idx] = el;
                }}
                type="button"
                role="menuitem"
                onClick={() => {
                  setOpen(false);
                  navigate(item.to);
                }}
                className="w-full text-left px-3 py-2 text-sm text-stone-700 dark:text-stone-200 hover:bg-stone-100 dark:hover:bg-stone-700 focus:bg-stone-100 dark:focus:bg-stone-700 focus:outline-none"
              >
                {item.label}
              </button>
            ))}
          </div>,
          document.body,
        )}
    </div>
  );
}
