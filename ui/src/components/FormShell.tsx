import React, { useCallback, useEffect, useMemo, useState } from 'react';
import Breadcrumbs, { BreadcrumbItem } from './Breadcrumbs';
import CollapsibleSection from './CollapsibleSection';

export interface FormSectionConfig {
  id: string;
  title: string;
  description?: string;
  hasError?: boolean;
  badge?: React.ReactNode;
  hidden?: boolean;
  render: () => React.ReactNode;
}

export interface FormShellProps {
  /** Resource kind identifier used to persist section collapse state per kind. */
  kind: string;
  mode: 'create' | 'edit';
  title: string;
  subtitle?: string;
  breadcrumbs?: BreadcrumbItem[];
  headerActions?: React.ReactNode;
  banner?: React.ReactNode;
  sections: FormSectionConfig[];
  onSubmit: (e: React.FormEvent) => void;
  onCancel: () => void;
  submitLabel?: string;
  cancelLabel?: string;
  isSubmitting?: boolean;
  submitDisabled?: boolean;
  isDirty?: boolean;
  /** Human-readable list of changed fields shown in the edit "Changes" summary. */
  changes?: string[];
  /** Validation summary items shown above the action bar when present. */
  validationSummary?: string[];
  formError?: string | null;
  noValidate?: boolean;
  /** Compact mode omits the wide-screen sidebar navigator (for drawers/dialogs). */
  compact?: boolean;
  className?: string;
}

function storageKey(kind: string): string {
  return `kubeadp:form-sections:${kind}`;
}

function loadSectionState(kind: string): Record<string, boolean> | null {
  try {
    const raw = localStorage.getItem(storageKey(kind));
    if (!raw) return null;
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === 'object' ? parsed : null;
  } catch {
    return null;
  }
}

function saveSectionState(kind: string, state: Record<string, boolean>): void {
  try {
    localStorage.setItem(storageKey(kind), JSON.stringify(state));
  } catch {
    // ignore storage errors
  }
}

export default function FormShell({
  kind,
  mode,
  title,
  subtitle,
  breadcrumbs,
  headerActions,
  banner,
  sections,
  onSubmit,
  onCancel,
  submitLabel,
  cancelLabel = 'Cancel',
  isSubmitting = false,
  submitDisabled = false,
  isDirty = false,
  changes = [],
  validationSummary = [],
  formError = null,
  noValidate = true,
  compact = false,
  className = '',
}: FormShellProps) {
  const visibleSections = useMemo(
    () => sections.filter((s) => !s.hidden),
    [sections],
  );

  const [openMap, setOpenMap] = useState<Record<string, boolean>>(() => {
    const saved = loadSectionState(kind);
    const initial: Record<string, boolean> = {};
    visibleSections.forEach((sec, idx) => {
      if (sec.hasError) {
        initial[sec.id] = true;
      } else if (saved && typeof saved[sec.id] === 'boolean') {
        initial[sec.id] = saved[sec.id];
      } else {
        initial[sec.id] = idx === 0;
      }
    });
    return initial;
  });

  const [activeSectionId, setActiveSectionId] = useState<string>(
    () => visibleSections[0]?.id ?? '',
  );
  const [showChanges, setShowChanges] = useState(false);

  // Auto-expand any section that acquires a validation error
  useEffect(() => {
    const errorIds = visibleSections.filter((s) => s.hasError).map((s) => s.id);
    if (errorIds.length === 0) return;
    setOpenMap((prev) => {
      let changed = false;
      const next = { ...prev };
      for (const id of errorIds) {
        if (!next[id]) {
          next[id] = true;
          changed = true;
        }
      }
      return changed ? next : prev;
    });
  }, [visibleSections]);

  // Persist collapse state per kind
  useEffect(() => {
    saveSectionState(kind, openMap);
  }, [kind, openMap]);

  // Warn on page unload when form has unsaved changes
  useEffect(() => {
    if (!isDirty || isSubmitting) return;
    const handler = (e: BeforeUnloadEvent) => {
      e.preventDefault();
      e.returnValue = '';
    };
    window.addEventListener('beforeunload', handler);
    return () => window.removeEventListener('beforeunload', handler);
  }, [isDirty, isSubmitting]);

  const setSectionOpen = useCallback((id: string, nextOpen: boolean) => {
    setOpenMap((prev) => ({ ...prev, [id]: nextOpen }));
  }, []);

  const allExpanded = useMemo(
    () => visibleSections.length > 0 && visibleSections.every((s) => !!openMap[s.id]),
    [visibleSections, openMap],
  );

  const handleToggleAll = useCallback(() => {
    const target = !allExpanded;
    const next: Record<string, boolean> = {};
    for (const sec of visibleSections) {
      next[sec.id] = target;
    }
    setOpenMap(next);
  }, [allExpanded, visibleSections]);

  const handleNavClick = useCallback((id: string) => {
    setActiveSectionId(id);
    setOpenMap((prev) => ({ ...prev, [id]: true }));
    const el = document.getElementById(id);
    if (el && typeof el.scrollIntoView === 'function') {
      el.scrollIntoView({ behavior: 'smooth', block: 'start' });
    }
  }, []);

  const effectiveSubmitLabel =
    submitLabel ?? (mode === 'create' ? 'Create' : 'Save Changes');

  const showNav = !compact && visibleSections.length > 1;

  return (
    <div className={`animate-fade-in ${className}`}>
      {breadcrumbs && breadcrumbs.length > 0 && (
        <div className="mb-3">
          <Breadcrumbs items={breadcrumbs} />
        </div>
      )}

      <div className="flex flex-wrap items-start justify-between gap-4 mb-5">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 dark:text-stone-100 tracking-tight">
            {title}
          </h2>
          {subtitle && (
            <p className="mt-1 text-sm text-stone-500 dark:text-stone-400">{subtitle}</p>
          )}
        </div>
        <div className="flex items-center gap-2">
          {visibleSections.length > 1 && (
            <button
              type="button"
              onClick={handleToggleAll}
              className="px-3 py-1.5 text-xs font-medium rounded-lg border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-800 text-stone-600 dark:text-stone-300 hover:bg-stone-50 dark:hover:bg-stone-700 transition-colors"
            >
              {allExpanded ? 'Collapse All' : 'Expand All'}
            </button>
          )}
          {headerActions}
        </div>
      </div>

      {banner && <div className="mb-5">{banner}</div>}

      <form onSubmit={onSubmit} noValidate={noValidate}>
        <div className={showNav ? 'lg:grid lg:grid-cols-[220px_1fr] lg:gap-6 items-start' : ''}>
          {showNav && (
            <nav
              aria-label={mode === 'edit' ? 'Settings sections' : 'Form sections'}
              className="hidden lg:block sticky top-6 rounded-xl border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-800/60 p-2 space-y-0.5"
            >
              {visibleSections.map((sec) => {
                const isActive = activeSectionId === sec.id;
                return (
                  <button
                    key={sec.id}
                    type="button"
                    onClick={() => handleNavClick(sec.id)}
                    className={`w-full flex items-center justify-between gap-2 px-3 py-2 text-xs font-medium rounded-lg text-left transition-colors ${
                      isActive
                        ? 'bg-primary-50 dark:bg-primary-900/30 text-primary-700 dark:text-primary-300'
                        : 'text-stone-600 dark:text-stone-300 hover:bg-stone-50 dark:hover:bg-stone-800'
                    }`}
                  >
                    <span className="truncate">{sec.title}</span>
                    {sec.hasError && (
                      <span
                        className="inline-block w-2 h-2 rounded-full bg-red-500 shrink-0"
                        aria-label="Section has errors"
                      />
                    )}
                  </button>
                );
              })}
            </nav>
          )}

          <div className="space-y-4 min-w-0">
            {visibleSections.map((sec) => (
              <CollapsibleSection
                key={sec.id}
                id={sec.id}
                title={sec.title}
                description={sec.description}
                open={!!openMap[sec.id]}
                onOpenChange={(next) => {
                  setSectionOpen(sec.id, next);
                  if (next) setActiveSectionId(sec.id);
                }}
                hasError={sec.hasError}
                badge={sec.badge}
              >
                {sec.render()}
              </CollapsibleSection>
            ))}

            {formError && (
              <div
                role="alert"
                className="rounded-xl border border-red-200 dark:border-red-800 bg-red-50 dark:bg-red-900/20 px-4 py-3 text-sm text-red-700 dark:text-red-300"
              >
                {formError}
              </div>
            )}

            {validationSummary.length > 0 && (
              <div
                role="alert"
                className="rounded-xl border border-red-200 dark:border-red-800 bg-red-50 dark:bg-red-900/20 px-4 py-3 text-xs text-red-700 dark:text-red-300"
              >
                <p className="font-semibold mb-1">Please fix the following before submitting:</p>
                <ul className="list-disc list-inside space-y-0.5">
                  {validationSummary.map((item) => (
                    <li key={item}>{item}</li>
                  ))}
                </ul>
              </div>
            )}

            {/* Sticky action bar */}
            <div className="sticky bottom-0 z-10 rounded-xl border border-stone-200 dark:border-stone-700 bg-white/95 dark:bg-stone-900/95 backdrop-blur px-4 py-3 shadow-card">
              {mode === 'edit' && showChanges && changes.length > 0 && (
                <div
                  data-testid={`${kind}-edit-changes-summary`}
                  className="mb-3 pb-3 border-b border-stone-100 dark:border-stone-800"
                >
                  <p className="text-xs font-display font-semibold text-stone-700 dark:text-stone-200 mb-1.5">
                    Pending Changes ({changes.length})
                  </p>
                  <ul className="text-xs text-stone-600 dark:text-stone-300 space-y-1 max-h-40 overflow-y-auto">
                    {changes.map((c) => (
                      <li key={c} className="font-mono text-[11px]">
                        • {c}
                      </li>
                    ))}
                  </ul>
                </div>
              )}

              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="flex items-center gap-3 text-xs text-stone-500 dark:text-stone-400">
                  {isDirty && (
                    <span className="inline-flex items-center gap-1.5 text-amber-600 dark:text-amber-400 font-medium">
                      <span className="w-2 h-2 rounded-full bg-amber-500" />
                      Unsaved changes
                    </span>
                  )}
                  {mode === 'edit' && changes.length > 0 && (
                    <button
                      type="button"
                      onClick={() => setShowChanges((prev) => !prev)}
                      className="text-xs font-medium text-primary-600 dark:text-primary-400 hover:underline"
                    >
                      {showChanges ? 'Hide Changes' : `Changes (${changes.length})`}
                    </button>
                  )}
                </div>

                <div className="flex items-center gap-2 ml-auto">
                  <button
                    type="button"
                    onClick={onCancel}
                    disabled={isSubmitting}
                    className="px-4 py-2 text-sm font-medium rounded-lg border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-800 text-stone-700 dark:text-stone-200 hover:bg-stone-50 dark:hover:bg-stone-700 disabled:opacity-50 transition-colors"
                  >
                    {cancelLabel}
                  </button>
                  <button
                    type="submit"
                    disabled={isSubmitting || submitDisabled}
                    className="px-4 py-2 text-sm font-medium rounded-lg bg-primary-500 text-white hover:bg-primary-600 disabled:opacity-50 transition-colors shadow-sm"
                  >
                    {isSubmitting ? 'Saving...' : effectiveSubmitLabel}
                  </button>
                </div>
              </div>
            </div>
          </div>
        </div>
      </form>
    </div>
  );
}
