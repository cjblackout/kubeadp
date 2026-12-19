import React from 'react';
import CollapsibleSection from './CollapsibleSection';

export interface FormSectionProps {
  id?: string;
  title?: string;
  description?: string;
  headerActions?: React.ReactNode;
  /** When true, renders as a collapsible card with arrow toggle. */
  collapsible?: boolean;
  open?: boolean;
  defaultOpen?: boolean;
  onOpenChange?: (open: boolean) => void;
  hasError?: boolean;
  badge?: React.ReactNode;
  children: React.ReactNode;
  className?: string;
}

/**
 * Standard form card container matching the established dashboard card styling.
 * Supports static card mode (default) and collapsible card mode via `collapsible`.
 */
export default function FormSection({
  id,
  title,
  description,
  headerActions,
  collapsible = false,
  open,
  defaultOpen,
  onOpenChange,
  hasError,
  badge,
  children,
  className = '',
}: FormSectionProps) {
  if (collapsible && title) {
    return (
      <CollapsibleSection
        id={id}
        title={title}
        description={description}
        open={open}
        defaultOpen={defaultOpen}
        onOpenChange={onOpenChange}
        hasError={hasError}
        badge={badge}
        className={className}
      >
        {children}
      </CollapsibleSection>
    );
  }

  return (
    <div
      id={id}
      className={`bg-white dark:bg-stone-800/60 rounded-xl border border-stone-200 dark:border-stone-700 shadow-card w-full max-w-3xl ${className}`}
    >
      {(title || description || headerActions) && (
        <div className="px-6 py-5 border-b border-stone-100 dark:border-stone-700/70 flex items-start justify-between gap-4">
          <div>
            {title && (
              <h2 className="font-display text-xl font-bold text-stone-900 dark:text-stone-100">
                {title}
              </h2>
            )}
            {description && (
              <p className="text-sm text-stone-400 dark:text-stone-400 mt-0.5">{description}</p>
            )}
          </div>
          {headerActions && <div className="shrink-0">{headerActions}</div>}
        </div>
      )}
      <div className="px-6 py-5">{children}</div>
    </div>
  );
}
