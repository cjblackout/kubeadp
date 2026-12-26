import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import Breadcrumbs, { BreadcrumbItem } from './Breadcrumbs';
import ConfirmDialog from './ConfirmDialog';
import CollapsibleSection, { SectionBadge } from './CollapsibleSection';

export interface FormSectionConfig {
  id: string;
  title: string;
  description?: string;
  hasError?: boolean;
  badge?: React.ReactNode;
  hidden?: boolean;
  /**
   * Heading of the card that holds this optional section. Sections without a
   * group are the ones everybody fills in: they stand first and stay open.
   */
  group?: string;
  /** How many values of an optional section are set, see `countSet`. */
  setCount?: number;
  /** Open on the first visit; by default only the first section is. */
  defaultOpen?: boolean;
  /** The few fields that nearly everybody sets. */
  render: () => React.ReactNode;
  /** Everything else of the section, in a closed part named Advanced. */
  advanced?: AdvancedPartConfig;
}

export interface AdvancedPartConfig {
  /** How many of its fields have a value, see `countSet`. */
  setCount: number;
  hasError?: boolean;
  render: () => React.ReactNode;
}

/** A field that has to be filled in or corrected before the form can be sent. */
export interface OpenField {
  /** Element id of its control. */
  id: string;
  label: string;
}

/** The open fields of a form from its errors, in the order of `fields`. */
export function openFields(errors: Record<string, string>, fields: Record<string, [string, string]>): OpenField[] {
  return Object.entries(fields)
    .filter(([key]) => errors[key])
    .map(([, [id, label]]) => ({ id, label }));
}

/** Number of values that are set; blank text, empty lists and empty objects are not. */
export function countSet(...values: unknown[]): number {
  return values.filter((value) => {
    if (value === undefined || value === null || value === false) return false;
    if (typeof value === 'string') return value.trim() !== '';
    if (Array.isArray(value)) return value.length > 0;
    if (typeof value === 'object') return Object.values(value).some((v) => countSet(v) > 0);
    return true;
  }).length;
}

/** The Advanced part of a form section or of an entry in a list. */
export function AdvancedPart({
  id,
  persistKey,
  setCount,
  hasError,
  children,
}: {
  id: string;
  persistKey?: string;
  setCount: number;
  hasError?: boolean;
  children: React.ReactNode;
}) {
  return (
    <CollapsibleSection
      id={id}
      persistKey={persistKey}
      level="subsection"
      title="Advanced"
      hasError={hasError}
      badge={setCount > 0 ? <SectionBadge>{setCount} Set</SectionBadge> : undefined}
    >
      {children}
    </CollapsibleSection>
  );
}

const sectionHasError = (section: FormSectionConfig): boolean =>
  !!section.hasError || !!section.advanced?.hasError;

export interface FormShellProps {
  /** Resource kind identifier used to persist section collapse state per kind. */
  kind: string;
  mode: 'create' | 'edit';
  title: string;
  subtitle?: string;
  breadcrumbs?: BreadcrumbItem[];
  headerActions?: React.ReactNode;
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
  /** Fields that keep the form from being sent; named beside the submit button. */
  open?: OpenField[];
  /** What the form will do, beside the submit button once nothing is open. */
  summary?: React.ReactNode;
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

function findScrollContainer(el: HTMLElement | null): HTMLElement | null {
  let node = el?.parentElement ?? null;
  while (node && node !== document.body && node !== document.documentElement) {
    if (node.classList.contains('main-scroll')) {
      return node;
    }
    const style = window.getComputedStyle(node);
    const overflowY = style.overflowY;
    if (overflowY === 'auto' || overflowY === 'scroll' || overflowY === 'overlay') {
      return node;
    }
    node = node.parentElement;
  }
  return null;
}

function prefersReducedMotion(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-reduced-motion: reduce)').matches
  );
}

export default function FormShell({
  kind,
  mode,
  title,
  subtitle,
  breadcrumbs,
  headerActions,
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
  open = [],
  summary,
  formError = null,
  noValidate = true,
  compact = false,
  className = '',
}: FormShellProps) {
  // The main sections first, then the optional ones by group.
  const visibleSections = useMemo(() => {
    const shown = sections.filter((s) => !s.hidden);
    const groups = [undefined, ...new Set(shown.flatMap((s) => s.group ?? []))];
    return groups.flatMap((g) => shown.filter((s) => s.group === g));
  }, [sections]);
  const grouped = visibleSections.some((s) => s.group);
  const groups = useMemo(() => {
    const out: { name?: string; sections: FormSectionConfig[] }[] = [];
    for (const s of visibleSections) {
      const last = out[out.length - 1];
      if (last && last.name === s.group) last.sections.push(s);
      else out.push({ name: s.group, sections: [s] });
    }
    return out;
  }, [visibleSections]);

  const [openMap, setOpenMap] = useState<Record<string, boolean>>(() => {
    const saved = loadSectionState(kind);
    const initial: Record<string, boolean> = {};
    visibleSections.forEach((sec, idx) => {
      if (sectionHasError(sec)) {
        initial[sec.id] = true;
      } else if (saved && typeof saved[sec.id] === 'boolean') {
        initial[sec.id] = saved[sec.id];
      } else {
        initial[sec.id] = sec.defaultOpen ?? (sec.group === undefined && idx === 0);
      }
    });
    return initial;
  });

  const [activeSectionId, setActiveSectionId] = useState<string>(
    () => visibleSections[0]?.id ?? '',
  );
  const [showChanges, setShowChanges] = useState(false);
  // Any input of a create form counts, also in fields its isDirty does not know.
  const [touched, setTouched] = useState(false);
  const [openDraft, setOpenDraft] = useState('');
  const [confirmDiscard, setConfirmDiscard] = useState(false);
  const summaryRef = useRef<HTMLDivElement | null>(null);
  const hasSummary = validationSummary.length > 0;

  // In a dialog the summary appears after a refused submit, possibly out of view.
  useEffect(() => {
    if (compact && hasSummary) summaryRef.current?.scrollIntoView?.({ block: 'center' });
  }, [compact, hasSummary]);
  const containerRef = useRef<HTMLDivElement | null>(null);
  const suppressSpyRef = useRef(false);
  const suppressTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const scrollRootRef = useRef<HTMLElement | null>(null);

  const visibleSectionIds = useMemo(
    () => visibleSections.map((s) => s.id),
    [visibleSections],
  );

  // Keep activeSectionId valid when visible sections change
  useEffect(() => {
    if (visibleSectionIds.length === 0) return;
    setActiveSectionId((prev) =>
      visibleSectionIds.includes(prev) ? prev : visibleSectionIds[0],
    );
  }, [visibleSectionIds]);

  // Clear suppression timer on unmount
  useEffect(() => {
    return () => {
      if (suppressTimerRef.current !== null) {
        clearTimeout(suppressTimerRef.current);
      }
    };
  }, []);

  // Scroll-spy: track which section is currently in view
  useEffect(() => {
    if (visibleSectionIds.length <= 1) return;

    const scrollRoot = findScrollContainer(containerRef.current);
    scrollRootRef.current = scrollRoot;

    const computeActiveFromGeometry = (): string | null => {
      const elements = visibleSectionIds
        .map((id) => ({ id, el: document.getElementById(id) }))
        .filter((item): item is { id: string; el: HTMLElement } => item.el !== null);

      if (elements.length === 0) return null;

      let rootTop = 0;
      let clientHeight = window.innerHeight || 0;
      let scrollTop = window.scrollY || 0;
      let scrollHeight = document.documentElement.scrollHeight || 0;

      if (scrollRoot) {
        const rect = scrollRoot.getBoundingClientRect();
        rootTop = rect.top;
        clientHeight = scrollRoot.clientHeight;
        scrollTop = scrollRoot.scrollTop;
        scrollHeight = scrollRoot.scrollHeight;
      }

      // Check whether real layout geometry exists (jsdom has zero-sized rects)
      const hasGeometry =
        clientHeight > 0 &&
        elements.some(({ el }) => {
          const r = el.getBoundingClientRect();
          return r.height > 0 || r.top !== 0;
        });

      if (!hasGeometry) return null;

      // Form shorter than viewport or scrolled to the very top -> first section
      if (scrollHeight <= clientHeight + 2 || scrollTop <= 2) {
        return elements[0].id;
      }

      // Scrolled to the very bottom -> last section
      if (scrollTop + clientHeight >= scrollHeight - 2) {
        return elements[elements.length - 1].id;
      }

      const refLine = rootTop + Math.min(120, clientHeight * 0.25);
      let candidate = elements[0].id;
      for (const { id, el } of elements) {
        if (el.getBoundingClientRect().top <= refLine) {
          candidate = id;
        }
      }
      return candidate;
    };

    const intersecting = new Set<string>();
    let observer: IntersectionObserver | null = null;

    if (typeof IntersectionObserver !== 'undefined') {
      observer = new IntersectionObserver(
        (entries) => {
          if (suppressSpyRef.current) return;

          for (const entry of entries) {
            const id = (entry.target as HTMLElement).id;
            if (!id) continue;
            if (entry.isIntersecting) {
              intersecting.add(id);
            } else {
              intersecting.delete(id);
            }
          }

          const geoActive = computeActiveFromGeometry();
          if (geoActive) {
            setActiveSectionId(geoActive);
            return;
          }

          // Fallback when layout geometry is unavailable (e.g. jsdom unit tests)
          const newlyIntersecting = entries
            .filter((e) => e.isIntersecting && (e.target as HTMLElement).id)
            .map((e) => (e.target as HTMLElement).id);

          if (newlyIntersecting.length > 0) {
            setActiveSectionId(newlyIntersecting[newlyIntersecting.length - 1]);
          } else {
            const firstIntersecting = visibleSectionIds.find((id) => intersecting.has(id));
            if (firstIntersecting) {
              setActiveSectionId(firstIntersecting);
            }
          }
        },
        {
          root: scrollRoot,
          rootMargin: '-10% 0px -70% 0px',
          threshold: 0,
        },
      );

      for (const id of visibleSectionIds) {
        const el = document.getElementById(id);
        if (el) observer.observe(el);
      }
    }

    let rafId: number | null = null;
    const onScroll = () => {
      if (suppressSpyRef.current) {
        // Extend settle window while programmatic smooth scroll is still moving
        if (suppressTimerRef.current !== null) {
          clearTimeout(suppressTimerRef.current);
        }
        suppressTimerRef.current = setTimeout(() => {
          suppressSpyRef.current = false;
          suppressTimerRef.current = null;
        }, 150);
        return;
      }

      if (rafId !== null) return;
      rafId = window.requestAnimationFrame(() => {
        rafId = null;
        if (suppressSpyRef.current) return;
        const geoActive = computeActiveFromGeometry();
        if (geoActive) {
          setActiveSectionId(geoActive);
        }
      });
    };

    const scrollTarget: EventTarget = scrollRoot ?? window;
    scrollTarget.addEventListener('scroll', onScroll, { passive: true });

    return () => {
      observer?.disconnect();
      scrollTarget.removeEventListener('scroll', onScroll);
      if (rafId !== null) {
        window.cancelAnimationFrame(rafId);
      }
    };
  }, [visibleSectionIds]);

  // Auto-expand any section that acquires a validation error
  useEffect(() => {
    const errorIds = visibleSections.filter(sectionHasError).map((s) => s.id);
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

  const isFixed = (sec: FormSectionConfig) => grouped && !sec.group;
  const collapsible = visibleSections.filter((s) => !isFixed(s));
  const allExpanded = collapsible.length > 0 && collapsible.every((s) => !!openMap[s.id]);

  const handleToggleAll = useCallback(() => {
    const target = !allExpanded;
    const next: Record<string, boolean> = {};
    for (const sec of visibleSections) {
      next[sec.id] = target;
    }
    setOpenMap(next);
  }, [allExpanded, visibleSections]);

  const goToField = (id: string) => {
    const el = document.getElementById(id);
    const section = el?.closest('section[data-collapsible-level="section"]');
    if (section?.id) setSectionOpen(section.id, true);
    setTimeout(() => {
      el?.scrollIntoView?.({ behavior: prefersReducedMotion() ? 'auto' : 'smooth', block: 'center' });
      el?.focus({ preventScroll: true });
    }, 0);
  };

  const handleSubmit = (e: React.FormEvent<HTMLFormElement>) => {
    // An entry that is still being typed would be lost: it has to be added or cancelled first.
    const draft = e.currentTarget.querySelector<HTMLElement>('[data-open-draft]');
    setOpenDraft(draft?.dataset.openDraft ?? '');
    if (draft) {
      e.preventDefault();
      draft.scrollIntoView?.({ behavior: prefersReducedMotion() ? 'auto' : 'smooth', block: 'center' });
      draft.focus({ preventScroll: true });
      return;
    }
    onSubmit(e);
    if (open.length > 0) goToField(open[0].id);
  };

  const handleNavClick = useCallback((id: string) => {
    setActiveSectionId(id);
    setOpenMap((prev) => ({ ...prev, [id]: true }));

    const reduced = prefersReducedMotion();
    suppressSpyRef.current = true;
    if (suppressTimerRef.current !== null) {
      clearTimeout(suppressTimerRef.current);
    }
    suppressTimerRef.current = setTimeout(
      () => {
        suppressSpyRef.current = false;
        suppressTimerRef.current = null;
      },
      reduced ? 100 : 600,
    );

    const el = document.getElementById(id);
    if (el && typeof el.scrollIntoView === 'function') {
      el.scrollIntoView({ behavior: reduced ? 'auto' : 'smooth', block: 'start' });
    }
  }, []);

  const effectiveSubmitLabel =
    submitLabel ?? (mode === 'create' ? 'Create' : 'Save Changes');

  const showNav = !compact && visibleSections.length > 1;

  return (
    <div ref={containerRef} className={`animate-fade-in ${className}`}>
      {breadcrumbs && breadcrumbs.length > 0 && (
        <div className="mb-3">
          <Breadcrumbs items={breadcrumbs} />
        </div>
      )}

      <div className="flex flex-wrap items-start justify-between gap-4 mb-5">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">
            {title}
          </h2>
          {subtitle && (
            <p className="mt-1 text-sm text-stone-500">{subtitle}</p>
          )}
        </div>
        <div className="flex items-center gap-2">
          {collapsible.length > 1 && (
            <button
              type="button"
              onClick={handleToggleAll}
              className="px-3 py-1.5 text-xs font-medium rounded-lg border border-stone-200 bg-white text-stone-600 hover:bg-stone-50 transition-colors"
            >
              {allExpanded ? 'Collapse All' : 'Expand All'}
            </button>
          )}
          {headerActions}
        </div>
      </div>

      <form onSubmit={handleSubmit} noValidate={noValidate} onChange={() => setTouched(true)}
        onClick={() => openDraft && setOpenDraft('')}>
        <div className={showNav ? 'lg:grid lg:grid-cols-[220px_1fr] lg:gap-6 items-start' : ''}>
          {showNav && (
            <nav
              aria-label={mode === 'edit' ? 'Settings sections' : 'Form sections'}
              className="hidden lg:block sticky top-6 rounded-xl border border-stone-200 bg-white p-2"
            >
              {groups.map((group) => (
                <div key={group.name ?? ''} className="space-y-0.5">
                  {group.name && (
                    <p className="px-3 pt-3 pb-1 text-[11px] font-medium text-stone-500">{group.name}</p>
                  )}
                  {group.sections.map((sec) => {
                    const isActive = activeSectionId === sec.id;
                    return (
                      <button
                        key={sec.id}
                        type="button"
                        aria-current={isActive ? 'location' : undefined}
                        onClick={() => handleNavClick(sec.id)}
                        className={`w-full flex items-center justify-between gap-2 px-3 py-2 text-xs font-medium rounded-lg text-left transition-colors ${
                          isActive
                            ? 'bg-primary-50 dark:bg-primary-900/30 text-primary-700 dark:text-primary-300'
                            : 'text-stone-600 hover:bg-stone-50'
                        }`}
                      >
                        <span className="truncate">{sec.title}</span>
                        {!sectionHasError(sec) && !!sec.setCount && (
                          <span className="text-[11px] tabular-nums text-stone-500">{sec.setCount}</span>
                        )}
                        {sectionHasError(sec) && (
                          <span
                            className="inline-block w-2 h-2 rounded-full bg-red-500 shrink-0"
                            aria-label="Section has errors"
                          />
                        )}
                      </button>
                    );
                  })}
                </div>
              ))}
            </nav>
          )}

          <div className="space-y-4 min-w-0">
            {groups.map((group) => {
              const items = group.sections.map((sec) => (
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
                  hasError={sectionHasError(sec)}
                  badge={sec.badge ?? (sec.setCount ? <SectionBadge>{sec.setCount} Set</SectionBadge> : undefined)}
                  fixed={isFixed(sec)}
                  flat={!!sec.group}
                >
                  {sec.render()}
                  {sec.advanced && (
                    <AdvancedPart
                      id={`${sec.id}-advanced`}
                      persistKey={`${kind}:${sec.id}-advanced`}
                      setCount={sec.advanced.setCount}
                      hasError={sec.advanced.hasError}
                    >
                      {sec.advanced.render()}
                    </AdvancedPart>
                  )}
                </CollapsibleSection>
              ));
              if (!group.name) return <React.Fragment key="">{items}</React.Fragment>;
              return (
                <div key={group.name} role="group" aria-label={group.name}>
                  <p className="mb-2 mt-6 px-1 text-[13px] font-medium text-stone-500">{group.name}</p>
                  <div className="rounded-xl border border-stone-200 bg-white overflow-hidden divide-y divide-stone-100">
                    {items}
                  </div>
                </div>
              );
            })}

            {openDraft && (
              <div
                role="alert"
                className="rounded-xl border border-red-200 dark:border-red-800 bg-red-50 dark:bg-red-900/20 px-4 py-3 text-sm text-red-700 dark:text-red-300"
              >
                The {openDraft} is not added yet. Add or cancel it first.
              </div>
            )}

            {formError && (
              <div
                role="alert"
                className="rounded-xl border border-red-200 dark:border-red-800 bg-red-50 dark:bg-red-900/20 px-4 py-3 text-sm text-red-700 dark:text-red-300"
              >
                {formError}
              </div>
            )}

            {validationSummary.length > 0 && open.length === 0 && (
              <div
                ref={summaryRef}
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
            <div className="sticky bottom-0 z-10 rounded-xl border border-stone-200 bg-white/95 backdrop-blur px-4 py-3 shadow-card">
              {mode === 'edit' && showChanges && changes.length > 0 && (
                <div
                  data-testid={`${kind}-edit-changes-summary`}
                  className="mb-3 pb-3 border-b border-stone-100"
                >
                  <p className="text-xs font-display font-semibold text-stone-700 mb-1.5">
                    Pending Changes ({changes.length})
                  </p>
                  <ul className="text-xs text-stone-600 space-y-1 max-h-40 overflow-y-auto">
                    {changes.map((c) => (
                      <li key={c} className="break-words">
                        • {c}
                      </li>
                    ))}
                  </ul>
                </div>
              )}

              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-1 text-xs text-stone-500">
                  {open.length > 0 ? (
                    <p data-testid="form-open-fields">
                      To complete:{' '}
                      {open.map((f, i) => (
                        <React.Fragment key={f.id}>
                          {i > 0 && ', '}
                          <button
                            type="button"
                            onClick={() => goToField(f.id)}
                            className="font-medium text-stone-700 underline decoration-stone-300 underline-offset-2 hover:decoration-stone-700"
                          >
                            {f.label}
                          </button>
                        </React.Fragment>
                      ))}
                    </p>
                  ) : (
                    summary && <p className="truncate text-stone-600" data-testid="form-summary">{summary}</p>
                  )}
                  {mode === 'edit' && isDirty && (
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
                    onClick={() => (isDirty || (mode === 'create' && touched) ? setConfirmDiscard(true) : onCancel())}
                    disabled={isSubmitting}
                    className="px-4 py-2 text-sm font-medium rounded-lg border border-stone-200 bg-white text-stone-700 hover:bg-stone-50 disabled:opacity-50 transition-colors"
                  >
                    {cancelLabel}
                  </button>
                  <button
                    type="submit"
                    disabled={isSubmitting || submitDisabled}
                    className="px-4 py-2 text-sm font-medium rounded-lg bg-primary-600 text-white hover:bg-primary-700 disabled:opacity-50 transition-colors shadow-sm"
                  >
                    {isSubmitting ? 'Saving...' : effectiveSubmitLabel}
                  </button>
                </div>
              </div>
            </div>
          </div>
        </div>
      </form>
      <ConfirmDialog
        open={confirmDiscard}
        title="Discard Changes"
        message="The changes in this form are lost."
        confirmLabel="Discard"
        cancelLabel="Keep Editing"
        variant="danger"
        onConfirm={() => {
          setConfirmDiscard(false);
          onCancel();
        }}
        onCancel={() => setConfirmDiscard(false)}
      />
    </div>
  );
}
