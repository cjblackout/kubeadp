import React, { useEffect, useId, useRef } from 'react';

interface ConfirmDialogProps {
  open: boolean;
  title: string;
  message: React.ReactNode;
  confirmLabel?: string;
  cancelLabel?: string;
  variant?: 'danger' | 'warning' | 'default';
  /**
   * While a request is running: both buttons are disabled and the dialog
   * cannot be closed (second clicks and Escape are swallowed).
   */
  busy?: boolean;
  /** Shown below the message, e.g. when a request fails, so the object stays
   *  visible and the user can retry or cancel. */
  error?: string | null;
  onConfirm: () => void;
  onCancel: () => void;
}

function ConfirmDialog({
  open,
  title,
  message,
  confirmLabel = 'Confirm',
  cancelLabel = 'Cancel',
  variant = 'default',
  busy = false,
  error,
  onConfirm,
  onCancel,
}: ConfirmDialogProps) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  const confirmRef = useRef<HTMLButtonElement>(null);
  const cancelRef = useRef<HTMLButtonElement>(null);
  const openerRef = useRef<Element | null>(null);
  const id = useId();
  const titleId = `confirm-dialog-title-${id}`;
  const messageId = `confirm-dialog-message-${id}`;

  // Open with showModal: focus trap, Escape handling and an inert background
  // come from the browser. The native "cancel" event (Escape) is turned into
  // onCancel; while busy the dialog must not close, so the event is vetoed.
  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) return;
    if (open) {
      openerRef.current = document.activeElement;
      dialog.showModal();
      // For a destructive action the first focus goes to Cancel so that a
      // second Enter deletes nothing.
      if (variant === 'danger') {
        cancelRef.current?.focus();
      } else {
        confirmRef.current?.focus();
      }
    } else if (dialog.open) {
      dialog.close();
    }
    return () => {
      if (dialog.open) dialog.close();
    };
  }, [open, variant]);

  // Restore focus to the control that opened the dialog once it is closed.
  useEffect(() => {
    if (open) return;
    const opener = openerRef.current;
    openerRef.current = null;
    if (opener instanceof HTMLElement) {
      opener.focus();
    }
  }, [open]);

  // The native "cancel" event (Escape) is not a React synthetic event, so it is
  // attached directly. While busy the close is vetoed so the dialog cannot be
  // dismissed mid-request; otherwise the parent state is synchronised and the
  // browser closes the dialog.
  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog || !open) return;
    const handleCancel = (e: Event) => {
      if (busy) {
        e.preventDefault();
        return;
      }
      onCancel();
    };
    dialog.addEventListener('cancel', handleCancel);
    return () => {
      dialog.removeEventListener('cancel', handleCancel);
    };
  }, [open, busy, onCancel]);

  if (!open) return null;

  const confirmButtonClass =
    variant === 'danger'
      ? 'bg-red-600 hover:bg-red-700 focus:ring-red-500 text-white'
      : variant === 'warning'
        ? 'bg-amber-600 hover:bg-amber-700 focus:ring-amber-500 text-white'
        : 'bg-primary-600 hover:bg-primary-700 focus:ring-primary-500 text-white';

  return (
    <dialog
      ref={dialogRef}
      role="alertdialog"
      aria-modal="true"
      aria-labelledby={titleId}
      aria-describedby={messageId}
      className="fixed inset-0 z-50 !m-auto max-w-md w-[calc(100%-2rem)] rounded-2xl p-6 bg-white shadow-modal border-0 animate-fade-in"
    >
      <h3
        id={titleId}
        className="font-display text-lg font-semibold text-stone-900 mb-2"
      >
        {title}
      </h3>
      <div
        id={messageId}
        className="text-sm text-stone-500 mb-6 leading-relaxed break-words"
      >
        {message}
      </div>
      {error && (
        <p
          role="alert"
          className="text-sm text-red-600 mb-4 leading-relaxed"
        >
          {error}
        </p>
      )}
      <div className="flex justify-end space-x-3">
        <button
          ref={cancelRef}
          type="button"
          onClick={onCancel}
          disabled={busy}
          className="px-4 py-2 text-sm font-medium text-stone-600 bg-white border border-stone-200 shadow-ring rounded-lg hover:shadow-card focus:outline-none focus:ring-2 focus:ring-offset-2 focus:ring-stone-400 transition-all disabled:opacity-50"
        >
          {cancelLabel}
        </button>
        <button
          ref={confirmRef}
          type="button"
          onClick={onConfirm}
          disabled={busy}
          className={`px-4 py-2 text-sm font-medium rounded-lg focus:outline-none focus:ring-2 focus:ring-offset-2 transition-colors disabled:opacity-50 ${confirmButtonClass}`}
        >
          {busy ? 'Processing…' : confirmLabel}
        </button>
      </div>
    </dialog>
  );
}

export default ConfirmDialog;
