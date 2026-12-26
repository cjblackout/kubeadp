import React, { useEffect, useState } from 'react';
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import { downloadFile } from '../auth';
import api, { capabilitiesFor } from '../api/client';
import ConfirmDialog from './ConfirmDialog';
import { useToast } from '../contexts/ToastContext';
import DropdownMenu, { type DropdownMenuItem } from './DropdownMenu';
import { detailIconButtonClasses } from './EditIconButton';

interface JobActionBarProps {
  namespace: string;
  name: string;
  agentName?: string;
  jobId?: string;
  engine?: string;
  isCompleted?: boolean;
  /** Worker status of the bound job (a job that finished successfully can only be retried with a follow-up prompt). */
  workerStatus?: string;
  /** True when the job's worktree has uncommitted changes (job.worker.diff.files > 0). */
  hasUncommitted?: boolean;
  /** The effective Compact Before Retry value (job spec.compaction.beforeRetry or the agent default). */
  compactBeforeRetry?: boolean;
}

export default function JobActionBar({ namespace, name, agentName, jobId, engine, isCompleted, workerStatus, hasUncommitted, compactBeforeRetry = true }: JobActionBarProps) {
  const queryClient = useQueryClient();
  const { addToast } = useToast();

  const [confirmAction, setConfirmAction] = useState<string | null>(null);
  const [promptText, setPromptText] = useState('');
  const [showPromptModal, setShowPromptModal] = useState<string | null>(null);
  const [retryCompact, setRetryCompact] = useState(true);

  // Preset the "Compact First" checkbox to the effective value each time the
  // retry dialog opens, and only send `compact` when the user changed it.
  useEffect(() => {
    if (showPromptModal === 'retry') {
      setRetryCompact(compactBeforeRetry);
    }
  }, [showPromptModal, compactBeforeRetry]);

  // Fetch agent worker capabilities if agentName is present.
  // A lost job has no worker job to talk to, so skip the worker endpoint entirely.
  const { data: caps } = useQuery({
    queryKey: ['agentWorkerCaps', namespace, agentName],
    queryFn: () => (agentName ? api.getAgentWorkerCapabilities(namespace, agentName) : null),
    enabled: !!agentName && workerStatus !== 'lost',
  });

  const endpoints = capabilitiesFor(caps, engine)?.endpoints || {};
  // UI action -> worker capability key; actions without a key are always offered.
  const capabilityKey: Record<string, string> = {
    retry: 'job.retry',
    kill: 'job.kill',
    interrupt: 'interrupt',
    compact: 'compact',
    fork: 'fork',
    revert: 'revert',
    pause: 'pause',
    resume: 'job.resume',
    unrevert: 'unrevert',
  };

  // Mutations
  const retryMut = useMutation({
    mutationFn: ({ prompt, compact }: { prompt: string; compact?: boolean }) =>
      api.retryJob(namespace, name, prompt, compact),
    onSuccess: () => {
      addToast('Retry requested', 'success');
      queryClient.invalidateQueries({ queryKey: ['job', namespace, name] });
    },
    onError: (err: any) => addToast(`Action failed: ${err.message}`, 'error'),
  });

  const killMut = useMutation({
    mutationFn: () => api.killJob(namespace, name),
    onSuccess: () => {
      addToast('Kill requested', 'success');
      queryClient.invalidateQueries({ queryKey: ['job', namespace, name] });
    },
    onError: (err: any) => addToast(`Action failed: ${err.message}`, 'error'),
  });

  const commitMut = useMutation({
    mutationFn: (msg: string) => api.commitJob(namespace, name, msg),
    onSuccess: () => {
      addToast('Commit requested', 'success');
      queryClient.invalidateQueries({ queryKey: ['job', namespace, name] });
    },
    onError: (err: any) => addToast(`Action failed: ${err.message}`, 'error'),
  });

  const discardMut = useMutation({
    mutationFn: (paths: string[]) => api.discardJob(namespace, name, paths),
    onSuccess: () => {
      addToast('Discard requested', 'success');
      queryClient.invalidateQueries({ queryKey: ['job', namespace, name] });
    },
    onError: (err: any) => addToast(`Action failed: ${err.message}`, 'error'),
  });

  const reviewMut = useMutation({
    mutationFn: () => api.reviewJob(namespace, name),
    onSuccess: () => {
      addToast('Review requested: the new job appears in the list shortly', 'success');
      queryClient.invalidateQueries({ queryKey: ['job', namespace, name] });
    },
    onError: (err: any) => addToast(`Action failed: ${err.message}`, 'error'),
  });

  const interruptMut = useMutation({
    mutationFn: () => api.interruptJob(namespace, name),
    onSuccess: () => {
      addToast('Interrupt requested', 'success');
      queryClient.invalidateQueries({ queryKey: ['job', namespace, name] });
    },
    onError: (err: any) => addToast(`Action failed: ${err.message}`, 'error'),
  });

  const compactMut = useMutation({
    mutationFn: () => api.compactJob(namespace, name),
    onSuccess: () => {
      addToast('Compaction requested', 'success');
      queryClient.invalidateQueries({ queryKey: ['job', namespace, name] });
    },
    onError: (err: any) => addToast(`Action failed: ${err.message}`, 'error'),
  });

  const forkMut = useMutation({
    mutationFn: () => api.forkJob(namespace, name),
    onSuccess: () => {
      addToast('Fork requested: the new job appears in the list shortly', 'success');
      queryClient.invalidateQueries({ queryKey: ['job', namespace, name] });
    },
    onError: (err: any) => addToast(`Action failed: ${err.message}`, 'error'),
  });

  const pauseMut = useMutation({
    mutationFn: () => api.pauseJob(namespace, name, true),
    onSuccess: () => {
      addToast('Pause requested', 'success');
      queryClient.invalidateQueries({ queryKey: ['job', namespace, name] });
    },
    onError: (err: any) => addToast(`Action failed: ${err.message}`, 'error'),
  });

  const resumeMut = useMutation({
    mutationFn: () => api.resumeJob(namespace, name),
    onSuccess: () => {
      addToast('Resume requested', 'success');
      queryClient.invalidateQueries({ queryKey: ['job', namespace, name] });
    },
    onError: (err: any) => addToast(`Action failed: ${err.message}`, 'error'),
  });

  const unrevertMut = useMutation({
    mutationFn: () => api.unrevertJob(namespace, name),
    onSuccess: () => {
      addToast('Unrevert requested', 'success');
      queryClient.invalidateQueries({ queryKey: ['job', namespace, name] });
    },
    onError: (err: any) => addToast(`Action failed: ${err.message}`, 'error'),
  });

  const cleanMut = useMutation({
    mutationFn: () => api.cleanJob(namespace, name),
    onSuccess: () => {
      addToast('Clean requested', 'success');
      queryClient.invalidateQueries({ queryKey: ['job', namespace, name] });
    },
    onError: (err: any) => addToast(`Action failed: ${err.message}`, 'error'),
  });

  const messageMut = useMutation({
    mutationFn: (text: string) => api.messageJob(namespace, name, text),
    onSuccess: () => {
      addToast('Message sent', 'success');
      queryClient.invalidateQueries({ queryKey: ['job', namespace, name] });
    },
    onError: (err: any) => addToast(`Action failed: ${err.message}`, 'error'),
  });

  const isSupported = (endpoint: string) => {
    if (!caps) return true; // optimistic if not loaded yet
    return endpoints[capabilityKey[endpoint] ?? endpoint] !== 'unsupported';
  };

  const isEmulated = (endpoint: string) => caps && endpoints[capabilityKey[endpoint] ?? endpoint] === 'emulated';

  const unavailable =
    workerStatus === 'lost'
      ? 'Run actions are unavailable for this job.'
      : !jobId && !workerStatus
        ? 'Actions become available once the job has started on its agent.'
        : undefined;

  const exportJob = () => {
    if (hasUncommitted) {
      setPromptText(`Export ${name}`);
      setShowPromptModal('export');
      return;
    }
    downloadFile(api.getJobExportUrl(namespace, name), `${name}.tar.gz`).catch((e: Error) =>
      addToast(`Export failed: ${e.message}`, 'error'),
    );
  };

  const action = (
    key: string,
    label: string,
    onSelect: () => void,
    options: { show?: boolean; pending?: boolean; danger?: boolean } = {},
  ): DropdownMenuItem[] =>
    isSupported(key) && options.show !== false
      ? [
          {
            label,
            onSelect,
            disabled: options.pending,
            danger: options.danger,
            note: isEmulated(key) ? 'emulated' : undefined,
          },
        ]
      : [];

  const items: DropdownMenuItem[] = [
    ...action('message', 'Message', () => setShowPromptModal('message')),
    ...action('retry', 'Retry', () => setShowPromptModal('retry')),
    ...action('interrupt', 'Interrupt', () => interruptMut.mutate(), {
      show: !isCompleted,
      pending: interruptMut.isPending,
    }),
    ...action('pause', 'Pause', () => pauseMut.mutate(), {
      show: !isCompleted && workerStatus !== 'paused',
      pending: pauseMut.isPending,
    }),
    ...action('resume', 'Resume', () => resumeMut.mutate(), {
      show: workerStatus === 'paused',
      pending: resumeMut.isPending,
    }),
    ...action('compact', 'Compact', () => compactMut.mutate(), { pending: compactMut.isPending }),
    ...action('fork', 'Fork', () => forkMut.mutate(), { pending: forkMut.isPending }),
    ...action('review', 'Review', () => reviewMut.mutate(), { pending: reviewMut.isPending }),
    ...action('commit', 'Commit', () => setShowPromptModal('commit')),
    ...action('unrevert', 'Unrevert', () => unrevertMut.mutate(), { pending: unrevertMut.isPending }),
    { label: 'Export', onSelect: exportJob },
    ...action('discard', 'Discard', () => setShowPromptModal('discard'), { danger: true }),
    ...action('clean', 'Clean', () => setConfirmAction('clean'), { pending: cleanMut.isPending, danger: true }),
    ...action('kill', 'Kill', () => setConfirmAction('kill'), { show: !isCompleted, danger: true }),
  ];

  return (
    <>
      <DropdownMenu
        items={items}
        label="Actions"
        menuLabel="Job actions"
        title={unavailable}
        disabled={Boolean(unavailable)}
        triggerClassName={`${detailIconButtonClasses.replace('w-10', 'px-3')} gap-1.5 text-xs font-medium disabled:opacity-50 disabled:cursor-not-allowed`}
      >
        Actions
        <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true">
          <path d="M6 9l6 6 6-6" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      </DropdownMenu>

      {/* Prompt / text input modal */}
      {showPromptModal && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4">
          <div className="bg-white rounded-xl shadow-xl max-w-md w-full p-5 space-y-4">
            <h3 className="font-semibold text-stone-900 text-sm">
              {showPromptModal === 'retry' && 'Retry with prompt'}
              {showPromptModal === 'message' && 'Send message to job'}
              {showPromptModal === 'commit' && 'Commit changes'}
              {showPromptModal === 'discard' && 'Delete untracked files'}
              {showPromptModal === 'export' && 'Commit changes to export'}
            </h3>
            {showPromptModal === 'retry' && workerStatus === 'done' && (
              <p className="text-xs text-stone-500">
                This job finished successfully. A retry needs a follow-up prompt that tells it what to do next.
              </p>
            )}
            {showPromptModal === 'export' && (
              <p className="text-xs text-stone-500">
                This job has uncommitted changes. They are committed with the message below before the archive is
                exported.
              </p>
            )}
            {showPromptModal === 'discard' && (
              <p className="text-xs text-stone-500">
                The listed untracked files are permanently deleted and cannot be recovered.
              </p>
            )}
            <textarea
              value={promptText}
              onChange={(e) => setPromptText(e.target.value)}
              placeholder={
                showPromptModal === 'commit'
                  ? 'Commit message'
                  : showPromptModal === 'export'
                    ? 'Commit message'
                    : showPromptModal === 'discard'
                      ? 'One untracked file path per line'
                      : 'Enter text...'
              }
              rows={4}
              className="w-full text-xs font-mono p-2 border border-stone-200 rounded-lg focus:outline-none focus:ring-1 focus:ring-primary-500"
            />
            {showPromptModal === 'retry' && (
              <label className="flex items-center gap-2 text-xs text-stone-700">
                <input
                  type="checkbox"
                  checked={retryCompact}
                  onChange={(e) => setRetryCompact(e.target.checked)}
                 
                />
                Compact First
              </label>
            )}
            <div className="flex justify-end gap-2">
              <button
                onClick={() => {
                  setShowPromptModal(null);
                  setPromptText('');
                }}
                className="px-3 py-1.5 text-xs font-medium text-stone-600 bg-stone-100 rounded-lg hover:bg-stone-200"
              >
                Cancel
              </button>
              <button
                onClick={() => {
                  if (showPromptModal === 'retry')
                    retryMut.mutate({
                      prompt: promptText,
                      compact: retryCompact === compactBeforeRetry ? undefined : retryCompact,
                    });
                  if (showPromptModal === 'message') messageMut.mutate(promptText);
                  if (showPromptModal === 'commit') commitMut.mutate(promptText);
                  if (showPromptModal === 'export') {
                    const message = promptText.trim();
                    const url =
                      message.length > 0
                        ? api.getJobExportUrl(namespace, name, message)
                        : api.getJobExportUrl(namespace, name);
                    downloadFile(url, `${name}.tar.gz`).catch((e: Error) =>
                      addToast(`Export failed: ${friendlyExportError(e.message)}`, 'error'),
                    );
                  }
                  if (showPromptModal === 'discard') {
                    discardMut.mutate(promptText.split('\n').map((l) => l.trim()).filter(Boolean));
                  }
                  setShowPromptModal(null);
                  setPromptText('');
                }}
                disabled={
                  !promptText.trim() &&
                  (showPromptModal === 'message' ||
                    showPromptModal === 'discard' ||
                    (showPromptModal === 'retry' && workerStatus === 'done'))
                }
                className="px-3 py-1.5 text-xs font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-40"
              >
                Submit
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Destructive confirm dialogs */}
      <ConfirmDialog
        open={confirmAction === 'kill'}
        title="Kill Job"
        message={`This stops the running job "${name}" in "${namespace}" immediately. Work that has not been committed or saved is lost.`}
        confirmLabel="Kill"
        variant="danger"
        onConfirm={() => {
          killMut.mutate();
          setConfirmAction(null);
        }}
        onCancel={() => setConfirmAction(null)}
      />
      <ConfirmDialog
        open={confirmAction === 'clean'}
        title="Clean Job"
        message={`This removes the worktree, branch and record of job "${name}" in "${namespace}". Uncommitted and unmerged work is lost and cannot be recovered.`}
        confirmLabel="Clean"
        variant="danger"
        busy={cleanMut.isPending}
        onConfirm={() => {
          cleanMut.mutate();
          setConfirmAction(null);
        }}
        onCancel={() => setConfirmAction(null)}
      />
    </>
  );
}

/**
 * Maps a worker export error to a dashboard-appropriate message. The worker's
 * export_uncommitted error text names CLI commands (kubeadp-cli commit, -m/--message),
 * which are meaningless on the dashboard, so replace it with plain wording.
 */
function friendlyExportError(message: string): string {
  const lower = message.toLowerCase();
  if (
    lower.includes('export_uncommitted') ||
    lower.includes('uncommitted changes') ||
    lower.includes('kubeadp-cli') ||
    lower.includes('--message') ||
    lower.includes('-m/--message')
  ) {
    return 'This job has uncommitted changes; add a commit message to export it.';
  }
  return message;
}
