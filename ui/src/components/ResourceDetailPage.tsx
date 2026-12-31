import React, { useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { useQueryClient } from '@tanstack/react-query';
import Breadcrumbs, { type BreadcrumbItem } from './Breadcrumbs';
import FactChip from './FactChip';
import ConfirmDialog from './ConfirmDialog';
import { DetailSkeleton } from './Skeleton';
import { ErrorState } from './ErrorState';
import RawButton from './RawButton';
import { EditIconButton } from './EditIconButton';
import { DeleteIconButton } from './ActionIconButtons';
import { useToast } from '../contexts/ToastContext';

const svgProps = {
  className: 'w-3.5 h-3.5',
  viewBox: '0 0 24 24',
  fill: 'none',
  stroke: 'currentColor',
  strokeWidth: 2,
  strokeLinecap: 'round' as const,
  strokeLinejoin: 'round' as const,
};

/** Shared icon map for detail-page tabs, keyed by tab id. */
export const TAB_ICONS: Record<string, React.ReactNode> = {
  overview: (
    <svg {...svgProps}>
      <rect x="3" y="3" width="7" height="7" rx="1" />
      <rect x="14" y="3" width="7" height="7" rx="1" />
      <rect x="3" y="14" width="7" height="7" rx="1" />
      <rect x="14" y="14" width="7" height="7" rx="1" />
    </svg>
  ),
  projects: (
    <svg {...svgProps}>
      <path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z" />
    </svg>
  ),
  files: (
    <svg {...svgProps}>
      <path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z" />
    </svg>
  ),
  sessions: (
    <svg {...svgProps}>
      <rect x="2" y="3" width="20" height="14" rx="2" ry="2" />
      <line x1="8" y1="21" x2="16" y2="21" />
      <line x1="12" y1="17" x2="12" y2="21" />
    </svg>
  ),
  jobs: (
    <svg {...svgProps}>
      <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" />
      <polyline points="14 2 14 8 20 8" />
      <line x1="16" y1="13" x2="8" y2="13" />
      <line x1="16" y1="17" x2="8" y2="17" />
      <polyline points="10 9 9 9 8 9" />
    </svg>
  ),
  terminal: (
    <svg {...svgProps}>
      <polyline points="4 17 10 11 4 5" />
      <line x1="12" y1="19" x2="20" y2="19" />
    </svg>
  ),
  logs: (
    <svg {...svgProps}>
      <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" />
      <polyline points="14 2 14 8 20 8" />
      <line x1="16" y1="13" x2="8" y2="13" />
      <line x1="16" y1="17" x2="8" y2="17" />
    </svg>
  ),
  models: (
    <svg {...svgProps}>
      <rect x="4" y="4" width="16" height="16" rx="2" />
      <rect x="9" y="9" width="6" height="6" />
      <path d="M9 2v2M15 2v2M9 20v2M15 20v2M2 9h2M2 15h2M20 9h2M20 15h2" />
    </svg>
  ),
  quota: (
    <svg {...svgProps}>
      <circle cx="12" cy="12" r="10" />
      <polyline points="12 6 12 12 16 14" />
    </svg>
  ),
  history: (
    <svg {...svgProps}>
      <circle cx="12" cy="12" r="10" />
      <polyline points="12 6 12 12 16 14" />
    </svg>
  ),
  auth: (
    <svg {...svgProps}>
      <rect x="3" y="11" width="18" height="11" rx="2" ry="2" />
      <path d="M7 11V7a5 5 0 0 1 10 0v4" />
    </svg>
  ),
  maintenance: (
    <svg {...svgProps}>
      <path d="M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76z" />
    </svg>
  ),
  diff: (
    <svg {...svgProps}>
      <path d="M16 3h5v5M4 20L21 3M21 16v5h-5M15 15l6 6M4 4l5 5" />
    </svg>
  ),
  todo: (
    <svg {...svgProps}>
      <polyline points="9 11 12 14 22 4" />
      <path d="M21 12v7a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h11" />
    </svg>
  ),
  transcript: (
    <svg {...svgProps}>
      <path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z" />
    </svg>
  ),
  access: (
    <svg {...svgProps}>
      <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z" />
    </svg>
  ),
  agents: (
    <svg {...svgProps}>
      <rect x="5" y="11" width="14" height="10" rx="2" />
      <circle cx="9" cy="16" r="1" />
      <circle cx="15" cy="16" r="1" />
      <path d="M9 7L9 4M15 7L15 4M12 7L12 2" />
    </svg>
  ),
  settings: (
    <svg {...svgProps}>
      <circle cx="12" cy="12" r="3" />
      <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z" />
    </svg>
  ),
};

export interface DetailTab<T extends string = string> {
  id: T;
  label: string;
  icon?: React.ReactNode;
  badge?: React.ReactNode;
}

export interface DetailDeleteDialog {
  open: boolean;
  title: string;
  message: React.ReactNode;
  confirmLabel?: string;
  busy?: boolean;
  onConfirm: () => void;
  onCancel: () => void;
}

export interface DetailDeleteAction {
  title: string;
  message: React.ReactNode;
  confirmLabel?: string;
  onDelete: () => Promise<unknown>;
  successMessage: string;
  errorPrefix?: string;
  navigateTo: string;
  invalidateKeys?: readonly (readonly unknown[])[];
  disabled?: boolean;
  /** Optional label shown while deleting (default: "Deleting <resource>..."). */
  deletingLabel?: string;
  /** Called when deletion starts (true) or fails (false) so callers can pause polling. */
  onDeletingChange?: (deleting: boolean) => void;
}

export interface DetailRawAction {
  queryKey: readonly unknown[];
  loadYaml: () => Promise<string> | string;
  resource: string;
  subtitle?: string;
}

export interface DetailEditAction {
  onClick: () => void;
  label?: string;
}

export interface ResourceDetailPageProps<T extends string = string> {
  breadcrumbs: BreadcrumbItem[];
  isLoading?: boolean;
  notFound?: boolean;
  error?: unknown;
  errorResource?: string;
  notFoundDetail?: string;
  backTo?: string;
  backLabel?: string;
  onRetry?: () => void;
  title?: React.ReactNode;
  titleBadges?: React.ReactNode;
  namespace?: string;
  facts?: React.ReactNode;
  subHeader?: React.ReactNode;
  /** Extra actions rendered before Raw / Edit / Delete. */
  actions?: React.ReactNode;
  rawAction?: DetailRawAction;
  editTo?: string;
  editAction?: DetailEditAction;
  deleteAction?: DetailDeleteAction;
  tabs?: readonly DetailTab<T>[];
  activeTab?: T;
  onTabChange?: (tab: T) => void;
  /** Optional content rendered inside the card after header/tabs. */
  children?: React.ReactNode;
  /** Optional content rendered outside/below the main card. */
  afterCard?: React.ReactNode;
  /** Manual delete dialog when the caller manages its own delete state. */
  deleteDialog?: DetailDeleteDialog;
}

export interface DetailField {
  label: string;
  value: React.ReactNode;
  hide?: boolean;
  span?: 'full' | 'half';
}

export function DetailGrid({
  fields,
  columns = 2,
}: {
  fields: DetailField[];
  columns?: 2 | 3 | 4;
}) {
  const visible = fields.filter((f) => !f.hide);
  const gridClass =
    columns === 4
      ? 'grid-cols-2 sm:grid-cols-4'
      : columns === 3
        ? 'grid-cols-1 sm:grid-cols-3'
        : 'grid-cols-1 sm:grid-cols-2';
  return (
    <dl className={`grid ${gridClass} gap-x-6 gap-y-4 text-sm`}>
      {visible.map((f) => (
        <div key={f.label} className={f.span === 'full' ? 'sm:col-span-full' : undefined}>
          <dt className="text-xs font-medium text-stone-500 mb-1">{f.label}</dt>
          <dd className="text-stone-800 break-words">{f.value}</dd>
        </div>
      ))}
    </dl>
  );
}

export function DetailCard({
  title,
  badge,
  action,
  tone = 'subtle',
  children,
}: {
  title?: string;
  badge?: React.ReactNode;
  action?: React.ReactNode;
  tone?: 'subtle' | 'white';
  children: React.ReactNode;
}) {
  if (tone === 'white') {
    return (
      <div className="bg-white rounded-xl border border-stone-200 overflow-hidden shadow-card">
        {title && (
          <div className="px-5 py-4 border-b border-stone-100 flex items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <h3 className="font-display text-sm font-semibold text-stone-800">{title}</h3>
              {badge}
            </div>
            {action}
          </div>
        )}
        {children}
      </div>
    );
  }
  return (
    <div className="bg-stone-50 rounded-xl p-5 border border-stone-100">
      {title && (
        <div className="flex items-center justify-between gap-2 mb-3">
          <div className="flex items-center gap-2">
            <h3 className="font-display text-sm font-semibold text-stone-800">{title}</h3>
            {badge}
          </div>
          {action}
        </div>
      )}
      {children}
    </div>
  );
}

export default function ResourceDetailPage<T extends string = string>({
  breadcrumbs,
  isLoading,
  notFound,
  error,
  errorResource,
  notFoundDetail,
  backTo,
  backLabel,
  onRetry,
  title,
  titleBadges,
  namespace,
  facts,
  subHeader,
  actions,
  rawAction,
  editTo,
  editAction,
  deleteAction,
  tabs,
  activeTab,
  onTabChange,
  children,
  afterCard,
  deleteDialog,
}: ResourceDetailPageProps<T>) {
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [deleted, setDeleted] = useState(false);

  if (deleting || deleted) {
    const label =
      deleteAction?.deletingLabel ??
      `Deleting ${deleteAction?.title.replace(/^Delete\s+/i, '').toLowerCase() ?? 'resource'}...`;
    return (
      <div className="text-center py-16">
        <div className="inline-block animate-spin rounded-full h-6 w-6 border-2 border-stone-200 border-t-stone-600" />
        <p className="mt-3 text-sm text-stone-400">{label}</p>
      </div>
    );
  }

  if (isLoading) return <DetailSkeleton />;

  if (notFound) {
    return (
      <ErrorState
        error={error}
        resource={errorResource ?? 'Resource'}
        notFoundDetail={notFoundDetail}
        breadcrumbs={breadcrumbs}
        backTo={backTo ?? '/'}
        backLabel={backLabel ?? 'Back'}
        onRetry={onRetry}
      />
    );
  }

  const handleConfirmDelete = async () => {
    if (!deleteAction) return;
    setDeleteOpen(false);
    setDeleting(true);
    deleteAction.onDeletingChange?.(true);
    try {
      if (rawAction?.queryKey) {
        await queryClient.cancelQueries({ queryKey: [...rawAction.queryKey] });
      }
      await deleteAction.onDelete();
      setDeleted(true);
      addToast(deleteAction.successMessage, 'success');
      for (const key of deleteAction.invalidateKeys ?? []) {
        queryClient.invalidateQueries({ queryKey: [...key] });
      }
      navigate(deleteAction.navigateTo);
    } catch (err) {
      setDeleting(false);
      deleteAction.onDeletingChange?.(false);
      addToast(
        `${deleteAction.errorPrefix ?? `Failed to delete ${deleteAction.title.replace(/^Delete\s+/i, '').toLowerCase()}`}: ${(err as Error).message}`,
        'error',
      );
    }
  };

  const activeDeleteDialog: DetailDeleteDialog | undefined =
    deleteDialog ??
    (deleteAction
      ? {
          open: deleteOpen,
          title: deleteAction.title,
          message: deleteAction.message,
          confirmLabel: deleteAction.confirmLabel,
          busy: deleting,
          onConfirm: handleConfirmDelete,
          onCancel: () => setDeleteOpen(false),
        }
      : undefined);

  const hasActions = Boolean(actions || rawAction || editTo || editAction || deleteAction);

  return (
    <div className="animate-fade-in">
      <Breadcrumbs items={breadcrumbs} />

      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
        <div className="px-4 sm:px-6 py-5 border-b border-stone-100">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-[60%] sm:min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
                <h2 className="font-display text-xl font-bold text-stone-900 break-words">
                  {title}
                </h2>
                {titleBadges}
              </div>
              {(namespace || facts) && (
                <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
                  {namespace && <FactChip label="Namespace">{namespace}</FactChip>}
                  {facts}
                </div>
              )}
              {subHeader}
            </div>
            {hasActions && (
              <div className="flex flex-wrap items-center gap-2 w-full sm:w-auto sm:shrink-0">
                {actions}
                {rawAction && (
                  <RawButton
                    queryKey={rawAction.queryKey}
                    loadYaml={rawAction.loadYaml}
                    resource={rawAction.resource}
                    subtitle={rawAction.subtitle}
                  />
                )}
                {editTo && <EditIconButton to={editTo} />}
                {editAction && <EditIconButton onClick={editAction.onClick} label={editAction.label} />}
                {deleteAction && (
                  <DeleteIconButton onClick={() => setDeleteOpen(true)} disabled={deleteAction.disabled || deleting} />
                )}
              </div>
            )}
          </div>
        </div>

        {tabs && tabs.length > 0 && onTabChange && (
          <div className="tabbar">
            <nav className="tabbar-nav" aria-label="Tabs">
              {tabs.map((tab) => {
                const isActive = tab.id === activeTab;
                const icon = tab.icon ?? TAB_ICONS[tab.id];
                return (
                  <button
                    key={tab.id}
                    type="button"
                    onClick={() => onTabChange(tab.id)}
                    aria-current={isActive ? 'page' : undefined}
                    className={`tab ${isActive ? 'tab-active' : 'tab-idle'}`}
                  >
                    {icon && <span className={isActive ? 'text-primary-600' : 'text-stone-400'}>{icon}</span>}
                    {tab.label}
                    {tab.badge}
                  </button>
                );
              })}
            </nav>
          </div>
        )}

        {children}
      </div>

      {afterCard}

      {activeDeleteDialog && (
        <ConfirmDialog
          open={activeDeleteDialog.open}
          title={activeDeleteDialog.title}
          message={activeDeleteDialog.message}
          confirmLabel={activeDeleteDialog.confirmLabel ?? 'Delete'}
          variant="danger"
          busy={activeDeleteDialog.busy}
          onConfirm={activeDeleteDialog.onConfirm}
          onCancel={activeDeleteDialog.onCancel}
        />
      )}
    </div>
  );
}
