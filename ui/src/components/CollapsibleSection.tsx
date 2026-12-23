import React, { useEffect, useId, useState } from 'react';

export interface CollapsibleSectionProps {
  title: string;
  description?: string;
  defaultOpen?: boolean;
  /** Controlled open state. When provided, onOpenChange is called on toggle. */
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  hasError?: boolean;
  badge?: React.ReactNode;
  children: React.ReactNode;
  className?: string;
  id?: string;
}

export default function CollapsibleSection({
  title,
  description,
  defaultOpen = false,
  open,
  onOpenChange,
  hasError = false,
  badge,
  children,
  className = '',
  id,
}: CollapsibleSectionProps) {
  const isControlled = open !== undefined;
  const [internalOpen, setInternalOpen] = useState(defaultOpen || hasError);
  const isOpen = isControlled ? open : internalOpen;
  // Once shown, the content stays mounted, so that closing a section does not
  // throw away what was typed into an unfinished entry.
  const [shown, setShown] = useState(isOpen);
  if (isOpen && !shown) setShown(true);

  const generatedId = useId();
  const contentId = id ? `${id}-content` : `collapsible-${generatedId}`;

  useEffect(() => {
    if (hasError && !isOpen) {
      if (isControlled) {
        onOpenChange?.(true);
      } else {
        setInternalOpen(true);
      }
    }
  }, [hasError, isOpen, isControlled, onOpenChange]);

  const handleToggle = () => {
    const next = !isOpen;
    if (isControlled) {
      onOpenChange?.(next);
    } else {
      setInternalOpen(next);
    }
  };

  return (
    <section
      id={id}
      className={`rounded-xl border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-800/60 overflow-hidden scroll-mt-20 ${className}`}
    >
      <button
        type="button"
        aria-expanded={isOpen}
        aria-controls={contentId}
        onClick={handleToggle}
        className="w-full flex items-center justify-between px-4 py-3 text-left hover:bg-stone-50 dark:hover:bg-stone-800 transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-primary-500"
      >
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <span className="text-sm font-display font-semibold text-stone-800 dark:text-stone-100">
              {title}
            </span>
            {badge}
            {hasError && (
              <span
                className="inline-block w-2 h-2 rounded-full bg-red-500 shrink-0"
                aria-label="Contains validation error"
              />
            )}
          </div>
          {description && (
            <p className="text-xs text-stone-400 dark:text-stone-400 mt-0.5">{description}</p>
          )}
        </div>
        <svg
          className={`w-4 h-4 text-stone-400 dark:text-stone-400 transition-transform duration-150 shrink-0 ml-2 ${
            isOpen ? 'rotate-180' : ''
          }`}
          viewBox="0 0 20 20"
          fill="currentColor"
          aria-hidden="true"
        >
          <path
            fillRule="evenodd"
            d="M5.23 7.21a.75.75 0 011.06.02L10 11.168l3.71-3.938a.75.75 0 111.08 1.04l-4.25 4.5a.75.75 0 01-1.08 0l-4.25-4.5a.75.75 0 01.02-1.06z"
            clipRule="evenodd"
          />
        </svg>
      </button>
      {shown && (
        <div
          hidden={!isOpen}
          id={contentId}
          className="px-4 py-4 border-t border-stone-100 dark:border-stone-700/70 space-y-4"
        >
          {children}
        </div>
      )}
    </section>
  );
}
