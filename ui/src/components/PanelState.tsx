import React from 'react';

export interface PanelStateProps {
  isLoading?: boolean;
  loadingText?: string;
  error?: Error | string | null;
  errorPrefix?: string;
  onRetry?: () => void;
  empty?: boolean;
  emptyText?: React.ReactNode;
  children?: React.ReactNode;
}

/**
 * Shared loading, error and empty state renderer for detail panels and tabs.
 */
export default function PanelState({
  isLoading,
  loadingText = 'Loading...',
  error,
  errorPrefix,
  onRetry,
  empty,
  emptyText = 'Nothing to show.',
  children,
}: PanelStateProps) {
  if (isLoading) {
    return (
      <div className="p-6 text-center text-xs text-stone-400">
        <div className="inline-block animate-spin rounded-full h-4 w-4 border-2 border-stone-200 border-t-stone-500 mr-2 align-middle" />
        {loadingText}
      </div>
    );
  }

  if (error) {
    const message = typeof error === 'string' ? error : error.message;
    return (
      <div role="alert" className="m-4 rounded-lg border border-red-200 dark:border-red-800 bg-red-50 dark:bg-red-900/20 p-4 flex items-center justify-between gap-3">
        <p className="text-sm text-red-700 dark:text-red-300">
          {errorPrefix ? `${errorPrefix}: ${message}` : message}
        </p>
        {onRetry && (
          <button
            type="button"
            onClick={onRetry}
            className="shrink-0 px-3 py-1 text-xs font-medium text-red-700 bg-white border border-red-200 rounded-md hover:bg-red-50 transition-colors"
          >
            Retry
          </button>
        )}
      </div>
    );
  }

  if (empty) {
    return <div className="p-6 text-center text-sm text-stone-400">{emptyText}</div>;
  }

  return <>{children}</>;
}
