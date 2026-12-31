import React, { useEffect, useId, useRef } from 'react';

interface DialogProps {
  title: string;
  /** What happens, in one line. */
  description?: React.ReactNode;
  children: React.ReactNode;
  submitLabel: string;
  cancelLabel?: string;
  danger?: boolean;
  busy?: boolean;
  submitDisabled?: boolean;
  error?: string | null;
  onSubmit: () => void;
  onClose: () => void;
  /** A further action, on the left of the button row. */
  extra?: React.ReactNode;
}

/**
 * A small form on top of the page. Render it only while it is open: the
 * browser keeps the focus inside, closes on Escape and gives the focus back.
 */
export default function Dialog({
  title,
  description,
  children,
  submitLabel,
  cancelLabel = 'Cancel',
  danger = false,
  busy = false,
  submitDisabled = false,
  error,
  onSubmit,
  onClose,
  extra,
}: DialogProps) {
  const ref = useRef<HTMLDialogElement>(null);
  const id = useId();

  useEffect(() => {
    const dialog = ref.current;
    const opener = document.activeElement;
    dialog?.showModal();
    dialog?.querySelector<HTMLElement>('[data-dialog-body] :is(input, textarea, button):not(:disabled)')?.focus();
    return () => {
      dialog?.close();
      if (opener instanceof HTMLElement) opener.focus();
    };
  }, []);

  return (
    <dialog
      ref={ref}
      aria-labelledby={`${id}-title`}
      aria-describedby={description ? `${id}-description` : undefined}
      onCancel={(e) => {
        // A question on top of this dialog reports its own Escape here too.
        if (e.target !== ref.current) return;
        e.preventDefault();
        if (!busy) onClose();
      }}
      className="fixed inset-0 z-50 !m-auto w-[calc(100%-2rem)] max-w-lg rounded-2xl border-0 bg-white p-6 shadow-modal"
    >
      <form
        noValidate
        onSubmit={(e) => {
          e.preventDefault();
          e.stopPropagation();
          if (!busy) onSubmit();
        }}
        className="space-y-5"
      >
        <div>
          <h3 id={`${id}-title`} className="font-display text-lg font-semibold text-stone-900">
            {title}
          </h3>
          {description && (
            <p id={`${id}-description`} className="mt-1 text-sm text-stone-500">
              {description}
            </p>
          )}
        </div>
        <div data-dialog-body className="space-y-4">
          {children}
        </div>
        {error && (
          <p role="alert" className="text-sm text-red-600 dark:text-red-400">
            {error}
          </p>
        )}
        <div className="flex flex-wrap items-center justify-end gap-3">
          {extra && <div className="mr-auto">{extra}</div>}
          <button
            type="button"
            onClick={onClose}
            disabled={busy}
            className="rounded-lg border border-stone-200 bg-white px-4 py-2 text-sm font-medium text-stone-600 hover:bg-stone-50 focus:outline-none focus-visible:ring-2 focus-visible:ring-primary-500 disabled:opacity-50"
          >
            {cancelLabel}
          </button>
          <button
            type="submit"
            disabled={busy || submitDisabled}
            className={`rounded-lg px-4 py-2 text-sm font-medium text-white focus:outline-none focus-visible:ring-2 focus-visible:ring-offset-2 disabled:opacity-50 ${
              danger ? 'bg-red-600 hover:bg-red-700 focus-visible:ring-red-500' : 'bg-primary-600 hover:bg-primary-700 focus-visible:ring-primary-500'
            }`}
          >
            {submitLabel}
          </button>
        </div>
      </form>
    </dialog>
  );
}
