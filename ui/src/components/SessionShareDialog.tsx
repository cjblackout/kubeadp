import { useState, useEffect } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import api from '../api/client';
import { useToast } from '../contexts/ToastContext';
import { copyToClipboard } from '../utils/clipboard';
import { formatDateTime } from '../utils/time';
import ConfirmDialog from './ConfirmDialog';
import ListEditor from './ListEditor';
import Dialog from './Dialog';
import FormField from './FormField';
import Select from './Select';
import { monoInputClass } from '../lib/formStyles';
import { addressError } from '../utils/address';

interface SessionShareDialogProps {
  namespace: string;
  sessionName: string;
  open: boolean;
  onClose: () => void;
}

const KEEP = 'keep';
const NEVER = '0';
const LIFETIMES = [
  { value: '1h', label: '1 Hour' },
  { value: '24h', label: '1 Day' },
  { value: '168h', label: '7 Days' },
  { value: '720h', label: '30 Days' },
  { value: NEVER, label: 'No Limit' },
];

export default function SessionShareDialog(props: SessionShareDialogProps) {
  // The settings start from the stored ones each time the dialog opens.
  return props.open ? <OpenShareDialog {...props} /> : null;
}

function OpenShareDialog({ namespace, sessionName, onClose }: SessionShareDialogProps) {
  const { addToast } = useToast();
  const queryClient = useQueryClient();

  const { data: shareToken, refetch } = useQuery({
    queryKey: ['sessionShare', namespace, sessionName],
    queryFn: () => api.getSessionShare(namespace, sessionName),
    refetchInterval: 10000,
  });

  const [lifetime, setLifetime] = useState('24h');
  const [allowedIPs, setAllowedIPs] = useState<string[]>([]);
  const [readOnly, setReadOnly] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);
  const [disableConfirmOpen, setDisableConfirmOpen] = useState(false);
  const [writableConfirmOpen, setWritableConfirmOpen] = useState(false);

  useEffect(() => {
    if (!shareToken) return;
    setAllowedIPs(shareToken.allowedIPs ?? []);
    setReadOnly(shareToken.readOnly ?? true);
    setLifetime(shareToken.enabled ? KEEP : '24h');
  }, [shareToken?.allowedIPs, shareToken?.readOnly, shareToken?.enabled]);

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
      setError(err instanceof Error ? err.message : 'The link could not be saved.');
    } finally {
      setSaving(false);
    }
  };

  const handleDisable = async () => {
    setSaving(true);
    setError(null);
    try {
      await api.deleteSessionShare(namespace, sessionName);
      addToast('Share link deleted', 'success');
      setDisableConfirmOpen(false);
      invalidate();
      await refetch();
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'The link could not be deleted.';
      setError(msg);
      addToast(msg, 'error');
    } finally {
      setSaving(false);
    }
  };

  const handleCopy = async () => {
    if (!shareUrl) return;
    if (await copyToClipboard(shareUrl)) setCopied(true);
    else addToast('The link could not be copied.', 'error');
  };

  useEffect(() => {
    if (!copied) return;
    const timer = setTimeout(() => setCopied(false), 2000);
    return () => clearTimeout(timer);
  }, [copied]);

  // A new link without a limit simply names none.
  const expiresIn = lifetime === KEEP || (!enabled && lifetime === NEVER) ? undefined : lifetime;

  return (
    <>
      <Dialog
        title="Share Session"
        description={
          <>
            Anyone with the link can view the terminal of <span className="font-mono">{sessionName}</span>{' '}
            without authentication.
          </>
        }
        submitLabel={enabled ? 'Save Settings' : 'Create Link'}
        cancelLabel="Close"
        busy={saving}
        error={error}
        onSubmit={() =>
          void applyShare({ enabled: true, readOnly, expiresIn, allowedIPs }, enabled ? 'Share link updated' : 'Share link created')
        }
        onClose={() => {
          if (!disableConfirmOpen && !writableConfirmOpen) onClose();
        }}
        extra={
          enabled && (
            <button
              type="button"
              disabled={saving}
              onClick={() => setDisableConfirmOpen(true)}
              className="rounded-lg border border-red-200 px-4 py-2 text-sm font-medium text-red-700 hover:bg-red-50 disabled:opacity-50"
            >
              Delete Link
            </button>
          )
        }
      >
        {enabled && shareUrl && (
          <FormField
            id="session-share-url"
            label="Link"
            hint={[
              shareToken?.active ? 'Active' : 'Pending',
              shareToken?.expiresAt ? `ends ${formatDateTime(shareToken.expiresAt)}` : 'no expiry',
            ].join(' · ')}
          >
            <div className="flex gap-2">
              <input id="session-share-url" type="text" readOnly value={shareUrl} className={monoInputClass} />
              <button
                type="button"
                onClick={handleCopy}
                className="shrink-0 rounded-lg border border-stone-200 px-3 py-2 text-sm font-medium text-stone-700 hover:bg-stone-50"
              >
                {copied ? 'Copied' : 'Copy Link'}
              </button>
            </div>
          </FormField>
        )}
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <FormField id="session-share-mode" label="Link Permission">
            <Select
              id="session-share-mode"
              value={readOnly ? 'watch' : 'type'}
              onChange={(mode) => {
                if (mode === 'watch') setReadOnly(true);
                else if (readOnly) setWritableConfirmOpen(true);
              }}
              options={[
                { value: 'watch', label: 'View' },
                { value: 'type', label: 'View and Input' },
              ]}
            />
          </FormField>
          <FormField id="session-share-expiry" label="Validity" hint={enabled ? 'Calculated from the current time.' : undefined}>
            <Select
              id="session-share-expiry"
              value={lifetime}
              onChange={setLifetime}
              options={[...(enabled ? [{ value: KEEP, label: 'Unchanged' }] : []), ...LIFETIMES]}
            />
          </FormField>
        </div>
        <FormField id="session-share-ips" label="Allowed Addresses" hint="IP addresses or CIDR ranges. Default: any address.">
          <ListEditor id="session-share-ips" values={allowedIPs} onChange={setAllowedIPs} placeholder="10.0.0.0/8" addLabel="Add Address" mono validate={addressError} />
        </FormField>
      </Dialog>

      <ConfirmDialog
        open={writableConfirmOpen}
        title="Allow Input"
        message="Anyone with the link can send input to this session terminal."
        confirmLabel="Allow Input"
        variant="warning"
        onConfirm={() => {
          setReadOnly(false);
          setWritableConfirmOpen(false);
        }}
        onCancel={() => setWritableConfirmOpen(false)}
      />

      <ConfirmDialog
        open={disableConfirmOpen}
        title="Delete Link"
        message="The link is revoked immediately. A new link has a different address."
        confirmLabel="Delete Link"
        variant="danger"
        busy={saving}
        onConfirm={handleDisable}
        onCancel={() => setDisableConfirmOpen(false)}
      />
    </>
  );
}
