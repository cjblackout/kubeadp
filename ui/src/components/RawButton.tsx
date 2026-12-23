import { useState, useEffect, useCallback, useId } from 'react';
import { useQuery } from '@tanstack/react-query';
import RawYamlPanel from './RawYamlPanel';
import { ErrorState } from './ErrorState';
import { detailIconButtonClasses } from './EditIconButton';

export interface RawButtonProps {
  /** Cache key for react-query; omit to use a unique per-instance key. */
  queryKey?: readonly unknown[];
  /** Loader returning the read-only YAML text for the resource. */
  loadYaml: () => Promise<string> | string;
  /** Resource name passed to ErrorState on failure. */
  resource?: string;
  /** Optional subtitle shown in the drawer header (e.g., namespace/name). */
  subtitle?: string;
  /** Open automatically when the URL hash is #yaml (default: true). */
  listenHash?: boolean;
}

/**
 * Shared "Raw" header button and slide-over read-only YAML drawer.
 * The trigger is the shared detail icon button (code brackets, accessible
 * name "Raw"), identical in size and styling to the Edit icon, with a
 * 40px touch target on phone widths. Supports legacy #yaml deep links,
 * keyboard Escape, copy, loading, and ErrorState.
 */
function RawButton({
  queryKey,
  loadYaml,
  resource = 'Resource',
  subtitle,
  listenHash = true,
}: RawButtonProps) {
  const instanceId = useId();
  const titleId = `raw-drawer-title-${instanceId}`;
  const [open, setOpen] = useState(() =>
    listenHash && typeof window !== 'undefined' && window.location.hash === '#yaml'
  );
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    if (!listenHash) return;
    const onHashChange = () => {
      if (window.location.hash === '#yaml') {
        setOpen(true);
      }
    };
    window.addEventListener('hashchange', onHashChange);
    return () => window.removeEventListener('hashchange', onHashChange);
  }, [listenHash]);

  const handleClose = useCallback(() => {
    setOpen(false);
    if (listenHash && typeof window !== 'undefined' && window.location.hash === '#yaml') {
      window.history.replaceState(null, '', window.location.pathname + window.location.search);
    }
  }, [listenHash]);

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        handleClose();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [open, handleClose]);

  const { data: yaml, isLoading, error, refetch } = useQuery({
    queryKey: queryKey ? [...queryKey, 'raw-yaml'] : ['raw-yaml', instanceId],
    queryFn: async () => await loadYaml(),
    enabled: open,
  });

  const handleCopy = useCallback(() => {
    if (!yaml) return;
    navigator.clipboard.writeText(yaml);
    setCopied(true);
    setTimeout(() => setCopied(false), 1500);
  }, [yaml]);

  return (
    <>
      <button
        type="button"
        onClick={() => setOpen(true)}
        aria-haspopup="dialog"
        aria-expanded={open}
        title="Raw"
        aria-label="Raw"
        data-testid="raw-button"
        className={detailIconButtonClasses}
      >
        <svg
          className="w-4 h-4"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth={2}
          strokeLinecap="round"
          strokeLinejoin="round"
          aria-hidden="true"
        >
          <path d="m16 18 6-6-6-6" />
          <path d="m8 6-6 6 6 6" />
        </svg>
      </button>

      {open && (
        <div className="fixed inset-0 z-50 flex justify-end">
          <div
            className="fixed inset-0 bg-black/50 backdrop-blur-[1px]"
            aria-hidden="true"
            onClick={handleClose}
          />
          <div
            role="dialog"
            aria-modal="true"
            aria-labelledby={titleId}
            className="relative z-10 flex flex-col w-full max-w-3xl h-full bg-white border-l border-stone-200 shadow-modal text-left"
          >
            <div className="flex items-center justify-between gap-3 px-5 py-3.5 border-b border-stone-200 bg-stone-50">
              <div className="min-w-0">
                <h2
                  id={titleId}
                  className="text-base font-display font-semibold text-stone-900"
                >
                  Raw
                </h2>
                {subtitle && (
                  <p className="text-xs text-stone-500 font-mono truncate">
                    {subtitle}
                  </p>
                )}
              </div>
              <div className="flex items-center gap-2 shrink-0">
                <button
                  type="button"
                  onClick={handleCopy}
                  disabled={!yaml}
                  className="inline-flex items-center px-3 py-1.5 text-xs font-medium text-stone-700 bg-white border border-stone-200 rounded-lg hover:bg-stone-100 transition-colors disabled:opacity-40"
                >
                  {copied ? 'Copied' : 'Copy'}
                </button>
                <button
                  type="button"
                  onClick={handleClose}
                  aria-label="Close"
                  className="inline-flex items-center justify-center p-1.5 text-stone-500 hover:text-stone-800 hover:bg-stone-200/70 rounded-lg transition-colors"
                >
                  <svg className="w-5 h-5" fill="none" viewBox="0 0 24 24" stroke="currentColor" strokeWidth={2}>
                    <path strokeLinecap="round" strokeLinejoin="round" d="M6 18L18 6M6 6l12 12" />
                  </svg>
                </button>
              </div>
            </div>

            <div className="flex-1 min-h-0 overflow-auto">
              {isLoading ? (
                <div role="status" className="p-6 text-sm text-stone-500">
                  Loading...
                </div>
              ) : error ? (
                <div className="p-6">
                  <ErrorState
                    error={error}
                    resource={resource}
                    onRetry={() => {
                      refetch();
                    }}
                  />
                </div>
              ) : (
                <RawYamlPanel value={yaml ?? ''} height="100%" />
              )}
            </div>
          </div>
        </div>
      )}
    </>
  );
}

export default RawButton;
