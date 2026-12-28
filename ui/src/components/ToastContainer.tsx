import React from 'react';
import { useToast } from '../contexts/ToastContext';

function ToastContainer() {
  const { toasts, removeToast } = useToast();

  if (toasts.length === 0) return null;

  return (
    <div aria-live="polite" className="fixed bottom-4 right-4 z-50 flex flex-col space-y-2">
      {toasts.map((toast) => {
        const styles = {
          success: 'bg-emerald-900 border-emerald-700',
          error: 'bg-red-900 border-red-700',
          info: 'bg-stone-900 border-stone-700',
        };

        return (
          <div
            key={toast.id}
            role={toast.type === 'error' ? 'alert' : 'status'}
            className={`always-dark ${styles[toast.type]} text-white px-4 py-3 rounded-xl border shadow-2xl flex items-center space-x-3 min-w-[280px] max-w-md animate-slide-in backdrop-blur-sm`}
          >
            <span className="min-w-0 flex-1 break-words text-sm">{toast.message}</span>
            <button
              type="button"
              aria-label="Dismiss"
              onClick={() => removeToast(toast.id)}
              className="text-white/50 hover:text-white flex-shrink-0 transition-colors"
            >
              <svg className="w-4 h-4" fill="none" viewBox="0 0 24 24" stroke="currentColor">
                <path strokeLinecap="round" strokeLinejoin="round" strokeWidth={2} d="M6 18L18 6M6 6l12 12" />
              </svg>
            </button>
          </div>
        );
      })}
    </div>
  );
}

export default ToastContainer;
