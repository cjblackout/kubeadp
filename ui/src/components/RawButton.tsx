import { useState, useEffect, useCallback, useId } from 'react';
import { useQuery } from '@tanstack/react-query';
import RawYamlPanel from './RawYamlPanel';
import { ErrorState } from './ErrorState';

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
  /** Optional extra classes for the trigger button. */
  className?: string;
}

/**
 * Shared "Raw" header button and slide-over read-only YAML drawer.
 * Supports legacy #yaml deep links, keyboard Escape, copy, loading, and ErrorState.
 */
function RawButton({
  queryKey,
  loadYaml,
  resource = 'Resource',
  subtitle,
  listenHash = true,
  className,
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
        className={
          className ||
          'inline-flex items-center px-3 py-1.5 text-sm font-medium text-stone-700 dark:text-stone-200 bg-white dark:bg-stone-800 border border-stone-300 dark:border-stone-600 rounded-lg hover:bg-stone-50 dark:hover:bg-stone-700 transition-colors'
        }
      >
        Raw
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
            className="relative z-10 flex flex-col w-full max-w-3xl h-full bg-white dark:bg-stone-900 border-l border-stone-200 dark:border-stone-700 shadow-2xl"
          >
            <div className="flex items-center justify-between gap-3 px-5 py-3.5 border-b border-stone-200 dark:border-stone-700 bg-stone-50 dark:bg-stone-800/80">
              <div className="min-w-0">
                <h2
                  id={titleId}
                  className="text-base font-display font-semibold text-stone-900 dark:text-stone-100"
                >
                  Raw
                </h2>
                {subtitle && (
                  <p className="text-xs text-stone-500 dark:text-stone-400 font-mono truncate">
                    {subtitle}
                  </p>
                )}
              </div>
              <div className="flex items-center gap-2 shrink-0">
                <button
                  type="button"
                  onClick={handleCopy}
                  disabled={!yaml}
                  className="inline-flex items-center px-3 py-1.5 text-xs font-medium text-stone-700 dark:text-stone-200 bg-white dark:bg-stone-700 border border-stone-300 dark:border-stone-600 rounded-lg hover:bg-stone-100 dark:hover:bg-stone-600 transition-colors disabled:opacity-40"
                >
                  {copied ? 'Copied' : 'Copy'}
                </button>
                <button
                  type="button"
                  onClick={handleClose}
                  aria-label="Close"
                  className="inline-flex items-center justify-center p-1.5 text-stone-500 dark:text-stone-400 hover:text-stone-800 dark:hover:text-stone-100 hover:bg-stone-200/70 dark:hover:bg-stone-700 rounded-lg transition-colors"
                >
                  <svg className="w-5 h-5" fill="none" viewBox="0 0 24 24" stroke="currentColor" strokeWidth={2}>
                    <path strokeLinecap="round" strokeLinejoin="round" d="M6 18L18 6M6 6l12 12" />
                  </svg>
                </button>
              </div>
            </div>

            <div className="flex-1 min-h-0 overflow-auto">
              {isLoading ? (
                <div role="status" className="p-6 text-sm text-stone-500 dark:text-stone-400">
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
