import { Link } from 'react-router-dom';
import { ApiError } from '../api/client';
import Breadcrumbs, { type BreadcrumbItem } from './Breadcrumbs';
import CopyButton from './CopyButton';

interface ErrorStateProps {
  error: unknown;
  // Replaces the title that is derived from the error.
  title?: string;
  resource?: string;
  notFoundDetail?: string;
  breadcrumbs?: BreadcrumbItem[];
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
  title: ownTitle,
  resource = 'Resource',
  notFoundDetail,
  breadcrumbs,
  backTo,
  backLabel,
  onRetry,
}: ErrorStateProps) {
  const { title, message } = classifyError(error, resource, notFoundDetail);
  const requestId =
    error instanceof ApiError
      ? error.requestId
      : (error as { requestId?: string } | null)?.requestId;

  return (
    <div className="animate-fade-in">
      {breadcrumbs && breadcrumbs.length > 0 && <Breadcrumbs items={breadcrumbs} />}
      <div className="bg-red-50 border border-red-200 rounded-xl p-6">
        <h3 className="font-display text-base font-semibold text-red-800 mb-2">{ownTitle ?? title}</h3>
        <p className="text-sm text-red-600 mb-4">{message}</p>
        {requestId && (
          <div className="mb-4 flex items-center gap-2 text-xs text-red-700">
            <span className="font-medium">Request ID:</span>
            <code className="rounded bg-red-100 px-1.5 py-0.5 font-mono text-red-800">
              {requestId}
            </code>
            <CopyButton text={requestId} label="Copy Request ID" />
          </div>
        )}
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
              className="inline-flex items-center text-sm font-medium text-red-700 hover:text-red-900 underline underline-offset-2 transition-colors"
            >
              {backLabel}
            </Link>
          )}
        </div>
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
