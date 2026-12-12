import { Link } from 'react-router-dom';
import { ApiError } from '../api/client';

interface ErrorStateProps {
  error: unknown;
  resource?: string;
  notFoundDetail?: string;
  backTo?: string;
  backLabel?: string;
  onRetry?: () => void;
}

function classifyError(error: unknown, resource: string, notFoundDetail?: string) {
  const status = error instanceof ApiError ? error.status : (error as { status?: number })?.status;
  const rawMessage = error instanceof Error ? error.message : 'An unexpected error occurred.';

  if (status === 404) {
    return {
      title: `${resource} Not Found`,
      message: notFoundDetail || `The requested ${resource.toLowerCase()} could not be found.`,
    };
  }
  if (status === 401) {
    return {
      title: 'Session Expired',
      message: 'Your session has expired. Sign in again or retry to refresh.',
    };
  }
  if (status === 403) {
    return {
      title: 'Access Denied',
      message: rawMessage || `You do not have permission to view this ${resource.toLowerCase()}.`,
    };
  }
  return {
    title: 'Connection Problem',
    message: rawMessage || 'Unable to reach the server. Please try again.',
  };
}

export function ErrorState({
  error,
  resource = 'Resource',
  notFoundDetail,
  backTo,
  backLabel,
  onRetry,
}: ErrorStateProps) {
  const { title, message } = classifyError(error, resource, notFoundDetail);

  return (
    <div className="bg-red-50 border border-red-200 rounded-xl p-6 animate-fade-in">
      <h3 className="font-display text-base font-semibold text-red-800 mb-2">{title}</h3>
      <p className="text-sm text-red-600 mb-4">{message}</p>
      <div className="flex flex-wrap items-center gap-3">
        {onRetry && (
          <button
            type="button"
            onClick={onRetry}
            className="inline-flex items-center px-4 py-2 text-sm font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 transition-colors"
          >
            Retry
          </button>
        )}
        {backTo && backLabel && (
          <Link
            to={backTo}
            className="inline-flex items-center px-4 py-2 text-sm font-medium text-red-700 bg-red-100 rounded-lg hover:bg-red-200 transition-colors"
          >
            {backLabel}
          </Link>
        )}
      </div>
    </div>
  );
}

export function InlineConnectionBanner({ onRetry }: { onRetry?: () => void }) {
  return (
    <div
      role="status"
      className="mb-4 flex items-center justify-between gap-3 rounded-lg border border-amber-200 bg-amber-50 px-4 py-2 text-xs text-amber-800"
    >
      <span>Connection problem, retrying…</span>
      {onRetry && (
        <button
          type="button"
          onClick={onRetry}
          className="font-medium underline hover:no-underline"
        >
          Retry
        </button>
      )}
    </div>
  );
}
