import React, { useEffect, useId, useState } from 'react';

export type CollapsibleLevel = 'section' | 'subsection';

export interface CollapsibleSectionProps {
  title: string;
  /** Shown below the title on top-level sections only (never on sub-sections). */
  description?: string;
  /** Visual level: 'section' (default card) or 'subsection' (lighter nested row). */
  level?: CollapsibleLevel;
  defaultOpen?: boolean;
  /** Controlled open state. When provided, onOpenChange is called on toggle. */
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  hasError?: boolean;
  badge?: React.ReactNode;
  children: React.ReactNode;
  className?: string;
  id?: string;
  /** A row of a card that holds several sections. */
  flat?: boolean;
  /** Always open, without a toggle. */
  fixed?: boolean;
  /** Optional explicit key used to remember sub-section open/closed state in localStorage. */
  persistKey?: string;
}

export function SectionBadge({ children }: { children: React.ReactNode }) {
  return (
    <span className="inline-flex items-center px-1.5 py-0.5 rounded-full text-[11px] font-medium bg-stone-100 text-stone-600 tabular-nums shrink-0">
      {children}
    </span>
  );
}

function subsectionStorageKey(key: string): string {
  return `kubeadp:form-subsections:${key}`;
}

function loadSubsectionOpen(key: string | null): boolean | null {
  if (!key) return null;
  try {
    const raw = localStorage.getItem(subsectionStorageKey(key));
    if (raw === 'true') return true;
    if (raw === 'false') return false;
    return null;
  } catch {
    return null;
  }
}

function saveSubsectionOpen(key: string | null, open: boolean): void {
  if (!key) return;
  try {
    localStorage.setItem(subsectionStorageKey(key), open ? 'true' : 'false');
  } catch {
    // ignore storage errors
  }
}

export default function CollapsibleSection({
  title,
  description,
  level = 'section',
  defaultOpen = false,
  open,
  onOpenChange,
  hasError = false,
  badge,
  children,
  className = '',
  id,
  persistKey,
  flat = false,
  fixed = false,
}: CollapsibleSectionProps) {
  const isSubsection = level === 'subsection';
  const isControlled = fixed || open !== undefined;
  const effectivePersistKey = isSubsection ? (persistKey ?? id ?? null) : null;

  const [internalOpen, setInternalOpen] = useState(() => {
    if (hasError) return true;
    if (isSubsection) {
      const remembered = loadSubsectionOpen(effectivePersistKey);
      if (remembered !== null) return remembered;
      return false;
    }
    return defaultOpen;
  });
  const isOpen = fixed || (isControlled ? !!open : internalOpen);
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
      if (isSubsection) {
        saveSubsectionOpen(effectivePersistKey, next);
      }
    }
  };

  const containerClass = isSubsection
    ? `rounded-lg border border-stone-200/80 bg-stone-50/40 overflow-hidden scroll-mt-20 ${className}`
    : `${flat ? '' : 'rounded-xl border border-stone-200 bg-white overflow-hidden'} scroll-mt-20 ${className}`;

  const buttonClass = isSubsection
    ? 'w-full flex items-center justify-between px-3 py-2 text-left hover:bg-stone-100/70 transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-primary-500'
    : 'w-full flex items-center justify-between px-4 py-3 text-left hover:bg-stone-50 transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-primary-500';

  const titleClass = isSubsection
    ? 'text-[13px] font-semibold text-stone-700'
    : flat
      ? 'text-sm font-medium text-stone-800'
      : 'text-base font-semibold text-stone-900';

  const bodyClass = isSubsection
    ? 'px-3 py-3 border-t border-stone-200/60 bg-white/60 space-y-4'
    : 'px-4 py-4 border-t border-stone-100 space-y-4';

  const header = (
      <div className="min-w-0">
        <div className="flex items-center gap-2">
          <span data-section-title className={titleClass}>{title}</span>
          {badge}
          {hasError && (
            <span
              className="inline-block w-2 h-2 rounded-full bg-red-500 shrink-0"
              aria-label="Contains validation error"
            />
          )}
        </div>
        {!isSubsection && description && (
          <p className="text-xs text-stone-500 mt-0.5">{description}</p>
        )}
      </div>
  );

  if (fixed) {
    return (
      <section id={id} data-collapsible-level={level} className={containerClass}>
        <div className="px-4 pt-4">{header}</div>
        <div id={contentId} className="px-4 py-4 space-y-4">
          {children}
        </div>
      </section>
    );
  }

  return (
    <section id={id} data-collapsible-level={level} className={containerClass}>
      <button
        type="button"
        aria-expanded={isOpen}
        aria-controls={contentId}
        onClick={handleToggle}
        className={buttonClass}
      >
        {header}
        <svg
          className={`w-4 h-4 text-stone-400 transition-transform duration-150 shrink-0 ml-2 ${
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
        <div hidden={!isOpen} id={contentId} className={bodyClass}>
          {children}
        </div>
      )}
    </section>
  );
}
