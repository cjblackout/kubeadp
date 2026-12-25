import React, { useState, useEffect, useRef } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import api from '../api/client';
import { useToast } from '../contexts/ToastContext';
import { formatDateTime } from '../utils/time';
import ConfirmDialog from './ConfirmDialog';
import ListEditor from './ListEditor';

interface SessionShareDialogProps {
  namespace: string;
  sessionName: string;
  open: boolean;
  onClose: () => void;
}

export default function SessionShareDialog({
  namespace,
  sessionName,
  open,
  onClose,
}: SessionShareDialogProps) {
  const { addToast } = useToast();
  const queryClient = useQueryClient();
  const dialogRef = useRef<HTMLDialogElement>(null);
  const openerRef = useRef<Element | null>(null);

  const { data: shareToken, refetch } = useQuery({
    queryKey: ['sessionShare', namespace, sessionName],
    queryFn: () => api.getSessionShare(namespace, sessionName),
    enabled: open,
    refetchInterval: open ? 10000 : false,
  });

  const [expiresIn, setExpiresIn] = useState('24h');
  const [allowedIPs, setAllowedIPs] = useState<string[]>([]);
  const [readOnly, setReadOnly] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);
  const [disableConfirmOpen, setDisableConfirmOpen] = useState(false);
  const [writableConfirmOpen, setWritableConfirmOpen] = useState(false);

  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) return;
    if (open) {
      openerRef.current = document.activeElement;
      setError(null);
      if (typeof dialog.showModal === 'function' && !dialog.open) {
        dialog.showModal();
      } else {
        dialog.setAttribute('open', '');
      }
    } else {
      if (typeof dialog.close === 'function' && dialog.open) {
        dialog.close();
      } else {
        dialog.removeAttribute('open');
      }
      if (openerRef.current instanceof HTMLElement) {
        openerRef.current.focus();
      }
      openerRef.current = null;
    }
  }, [open]);

  useEffect(() => {
    if (!shareToken) return;
    setAllowedIPs(shareToken.allowedIPs ?? []);
    setReadOnly(shareToken.readOnly ?? true);
    setExpiresIn(shareToken.enabled ? '' : '24h');
  }, [shareToken?.allowedIPs, shareToken?.readOnly, shareToken?.enabled]);

  if (!open) return null;

  const enabled = shareToken?.enabled ?? false;
  const shareUrl = shareToken?.path ? `${window.location.origin}${shareToken.path}` : '';

  const invalidate = () => {
    queryClient.invalidateQueries({ queryKey: ['sessionShare', namespace, sessionName] });
    queryClient.invalidateQueries({ queryKey: ['agentSessions', namespace] });
  };

  const applyShare = async (
    next: { enabled: boolean; readOnly: boolean; expiresIn?: string; allowedIPs: string[] },
    successMessage: string,
  ) => {
    setSaving(true);
    setError(null);
    try {
      await api.updateSessionShare(namespace, sessionName, {
        enabled: next.enabled,
        readOnly: next.readOnly,
        ...(next.expiresIn ? { expiresIn: next.expiresIn } : {}),
        allowedIPs: next.allowedIPs,
      });
      addToast(successMessage, 'success');
      invalidate();
      await refetch();
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Failed to update share link';
      setError(msg);
      addToast(msg, 'error');
    } finally {
      setSaving(false);
    }
  };

  const handleDisable = async () => {
    setSaving(true);
    setError(null);
    try {
      await api.deleteSessionShare(namespace, sessionName);
      addToast('Share link disabled', 'success');
      setDisableConfirmOpen(false);
      invalidate();
      await refetch();
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Failed to disable share link';
      setError(msg);
      addToast(msg, 'error');
    } finally {
      setSaving(false);
    }
  };

  const handleReadOnlyToggle = (checked: boolean) => {
    if (!checked && readOnly) {
      setWritableConfirmOpen(true);
      return;
    }
    setReadOnly(checked);
  };

  const handleCopy = () => {
    if (!shareUrl) return;
    navigator.clipboard.writeText(shareUrl);
    setCopied(true);
    setTimeout(() => setCopied(false), 2000);
  };

  return (
    <>
      <dialog
        ref={dialogRef}
        aria-label="Share Link"
        onCancel={(e) => {
          e.preventDefault();
          if (saving || disableConfirmOpen || writableConfirmOpen) return;
          onClose();
        }}
        className="fixed inset-0 z-50 m-auto p-0 bg-transparent backdrop:bg-black/40 w-full max-w-lg"
      >
        <div className="bg-white rounded-xl border border-stone-200 shadow-xl p-5 space-y-4">
          <div className="flex items-center justify-between gap-3">
            <h3 className="text-base font-semibold text-stone-900">
              Share Link — <span className="font-mono text-sm">{sessionName}</span>
            </h3>
            <button
              type="button"
              onClick={onClose}
              aria-label="Close"
              className="text-stone-400 hover:text-stone-700 p-1 rounded"
            >
              ×
            </button>
          </div>

          <div className="flex items-center justify-between rounded-lg bg-stone-50 border border-stone-200 px-3 py-2 text-xs">
            <span className="flex items-center gap-2 font-medium text-stone-700">
              <span className={`w-2 h-2 rounded-full ${!enabled ? 'bg-stone-300' : shareToken?.active ? 'bg-emerald-500' : 'bg-amber-500'}`} />
              {!enabled ? 'Disabled' : shareToken?.active ? 'Active' : 'Provisioning'}
            </span>
            {enabled && shareToken?.readOnly !== false && (
              <span className="px-2 py-0.5 rounded bg-stone-200 text-stone-700 font-medium">Read-Only</span>
            )}
            {enabled && shareToken?.readOnly === false && (
              <span className="px-2 py-0.5 rounded bg-amber-100 text-amber-800 font-medium">Read-Write</span>
            )}
          </div>

          {error && (
            <div role="alert" className="rounded-lg bg-rose-50 border border-rose-200 px-3 py-2 text-xs text-rose-700">
              {error}
            </div>
          )}

          {enabled && shareUrl && (
            <div className="space-y-1">
              <label className="block text-xs font-medium text-stone-700">Link URL</label>
              <div className="flex gap-2">
                <input
                  type="text"
                  readOnly
                  value={shareUrl}
                  aria-label="Share Link URL"
                  className="flex-1 text-xs font-mono px-2.5 py-1.5 bg-stone-50 border border-stone-200 rounded-lg text-stone-700"
                />
                <button
                  type="button"
                  onClick={handleCopy}
                  className="px-3 py-1.5 text-xs font-medium rounded-lg border border-stone-200 hover:bg-stone-50 text-stone-700"
                >
                  {copied ? 'Copied' : 'Copy Link'}
                </button>
              </div>
              {shareToken?.expiresAt && (
                <p className="text-[11px] text-stone-500">
                  Expires: <span title={new Date(shareToken.expiresAt).toISOString()}>{formatDateTime(shareToken.expiresAt)}</span>
                </p>
              )}
            </div>
          )}

          <div className="space-y-3">
            <div>
              <label htmlFor="session-share-expiry" className="block text-xs font-medium text-stone-700 mb-1">
                Expires In
              </label>
              <input
                id="session-share-expiry"
                type="text"
                value={expiresIn}
                onChange={(e) => setExpiresIn(e.target.value)}
                placeholder={enabled ? 'Unchanged (0 to remove)' : 'e.g. 1h, 24h'}
                className="w-full text-xs font-mono px-2.5 py-1.5 border border-stone-200 rounded-lg"
              />
            </div>

            <div>
              <label className="block text-xs font-medium text-stone-700 mb-1">
                Allowed Addresses
              </label>
              <ListEditor
                aria-label="Allowed Addresses"
                values={allowedIPs}
                onChange={setAllowedIPs}
                placeholder="e.g. 10.0.0.0/8"
              />
            </div>

            <label className="flex items-center gap-2 text-xs text-stone-700 cursor-pointer">
              <input
                type="checkbox"
                checked={readOnly}
                onChange={(e) => handleReadOnlyToggle(e.target.checked)}
              />
              <span className="font-medium">Read-Only</span>
            </label>
          </div>

          <div className="flex items-center justify-between pt-2 border-t border-stone-100">
            <div>
              {enabled && (
                <button
                  type="button"
                  disabled={saving}
                  onClick={() => setDisableConfirmOpen(true)}
                  className="px-3 py-1.5 text-xs font-medium rounded-lg text-rose-700 border border-rose-200 hover:bg-rose-50 disabled:opacity-50"
                >
                  Disable Share Link
                </button>
              )}
            </div>
            <div className="flex gap-2">
              <button
                type="button"
                onClick={onClose}
                className="px-3 py-1.5 text-xs font-medium rounded-lg border border-stone-200 text-stone-700 hover:bg-stone-50"
              >
                Close
              </button>
              <button
                type="button"
                disabled={saving}
                onClick={() =>
                  applyShare(
                    { enabled: true, readOnly, expiresIn: expiresIn.trim() || undefined, allowedIPs },
                    enabled ? 'Share link updated' : 'Share link enabled',
                  )
                }
                className="px-3 py-1.5 text-xs font-medium rounded-lg bg-primary-600 text-white hover:bg-primary-700 disabled:opacity-50"
              >
                {enabled ? 'Save Settings' : 'Enable Share Link'}
              </button>
            </div>
          </div>
        </div>
      </dialog>

      <ConfirmDialog
        open={writableConfirmOpen}
        title="Allow Typing"
        message="Everybody with the link can then type into this session terminal."
        confirmLabel="Allow Typing"
        variant="warning"
        onConfirm={() => {
          setReadOnly(false);
          setWritableConfirmOpen(false);
        }}
        onCancel={() => setWritableConfirmOpen(false)}
      />

      <ConfirmDialog
        open={disableConfirmOpen}
        title="Disable Share Link"
        message={`Disable the share link for "${sessionName}"?`}
        confirmLabel="Disable Share Link"
        variant="danger"
        busy={saving}
        onConfirm={handleDisable}
        onCancel={() => setDisableConfirmOpen(false)}
      />
    </>
  );
}
