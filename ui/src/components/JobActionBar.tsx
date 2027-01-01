import { useState } from 'react';
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import { downloadFile } from '../auth';
import api, { capabilitiesFor } from '../api/client';
import ConfirmDialog from './ConfirmDialog';
import { useToast } from '../contexts/ToastContext';
import DropdownMenu, { type DropdownMenuItem } from './DropdownMenu';
import { detailIconButtonClasses } from './EditIconButton';
import Checkbox from './Checkbox';
import Dialog from './Dialog';
import FormField from './FormField';
import ModelPicker from './ModelPicker';
import { inputClass } from '../lib/formStyles';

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
  /** The model of the job; a retry or a fork keeps it unless another one is chosen. */
  model?: string;
}

type JobAction =
  | 'retry'
  | 'kill'
  | 'commit'
  | 'discard'
  | 'review'
  | 'interrupt'
  | 'compact'
  | 'fork'
  | 'pause'
  | 'resume'
  | 'unrevert'
  | 'clean'
  | 'message';

/** What is said once the server took the request. */
const REQUESTED: Record<JobAction, string> = {
  retry: 'Retry requested',
  kill: 'Kill requested',
  commit: 'Commit requested',
  discard: 'Deletion requested',
  review: 'Review requested: the new job appears in the list shortly',
  interrupt: 'Interrupt requested',
  compact: 'Compaction requested',
  fork: 'Fork requested: the new job appears in the list shortly',
  pause: 'Pause requested',
  resume: 'Resume requested',
  unrevert: 'Unrevert requested',
  clean: 'Clean requested',
  message: 'Message sent',
};

/** The capability of the engine an action needs, where the names differ. */
const CAPABILITY: Partial<Record<string, string>> = {
  retry: 'job.retry',
  kill: 'job.kill',
  resume: 'job.resume',
};

type TextDialog = 'retry' | 'resume' | 'fork' | 'message' | 'commit' | 'export';

const DIALOGS: Record<TextDialog, { title: string; label: string; submit: string; placeholder: string; missing: string }> = {
  retry: {
    title: 'Retry Job',
    label: 'Prompt',
    submit: 'Retry',
    placeholder: 'Fix the failing test and run it again',
    missing: 'A prompt is required because this job succeeded.',
  },
  resume: {
    title: 'Resume Job',
    label: 'Prompt',
    submit: 'Resume',
    placeholder: 'Continue with the second part',
    missing: 'Prompt is required.',
  },
  fork: {
    title: 'Fork Job',
    label: 'Prompt',
    submit: 'Fork',
    placeholder: 'Use a different library',
    missing: 'Prompt is required.',
  },
  message: {
    title: 'Send Message',
    label: 'Message',
    submit: 'Send',
    placeholder: 'Do not modify the existing files',
    missing: 'Message is required.',
  },
  commit: {
    title: 'Commit Changes',
    label: 'Commit Message',
    submit: 'Commit',
    placeholder: 'fix: check the links',
    missing: 'Commit message is required.',
  },
  export: {
    title: 'Commit and Export',
    label: 'Commit Message',
    submit: 'Commit and Export',
    placeholder: 'fix: check the links',
    missing: 'Commit message is required.',
  },
};

/** The files a job created, from the lines "A  120  notes/plan.md" of the change list. */
export function newFiles(stat: string): string[] {
  return stat.split('\n').flatMap((line) => /^A\s+\d+\s+(.+)$/.exec(line.trim())?.[1] ?? []);
}

export default function JobActionBar({ namespace, name, agentName, jobId, engine, isCompleted, workerStatus, hasUncommitted, compactBeforeRetry = true, model = '' }: JobActionBarProps) {
  const queryClient = useQueryClient();
  const { addToast } = useToast();

  const [confirmAction, setConfirmAction] = useState<'kill' | 'clean' | null>(null);
  const [dialog, setDialog] = useState<TextDialog | 'discard' | null>(null);
  const [text, setText] = useState('');
  const [files, setFiles] = useState<string[]>([]);
  const [compactFirst, setCompactFirst] = useState(true);
  const [chosenModel, setChosenModel] = useState('');
  const [problem, setProblem] = useState<string | null>(null);

  const open = (next: TextDialog | 'discard') => {
    setText(next === 'export' ? `Export ${name}` : '');
    setFiles([]);
    setCompactFirst(compactBeforeRetry);
    setChosenModel(model);
    setProblem(null);
    setDialog(next);
  };

  // A lost job has no worker job to talk to, so skip the worker endpoint entirely.
  const { data: caps } = useQuery({
    queryKey: ['agentWorkerCaps', namespace, agentName],
    queryFn: () => (agentName ? api.getAgentWorkerCapabilities(namespace, agentName) : null),
    enabled: !!agentName && workerStatus !== 'lost',
  });
  const endpoints = capabilitiesFor(caps, engine)?.endpoints || {};
  const support = (action: string) => (caps ? endpoints[CAPABILITY[action] ?? action] : undefined);

  const { data: created, error: filesError, isLoading: filesLoading } = useQuery({
    queryKey: ['jobNewFiles', namespace, name],
    queryFn: async () => newFiles(await api.getJobDiff(namespace, name, true)),
    enabled: dialog === 'discard',
    staleTime: 0,
  });

  const requests: Record<JobAction, () => Promise<unknown>> = {
    // The value is sent only when it differs from what happens anyway.
    retry: () => api.retryJob(namespace, name, text.trim(), compactFirst === compactBeforeRetry ? undefined : compactFirst, chosenModel || undefined),
    kill: () => api.killJob(namespace, name),
    commit: () => api.commitJob(namespace, name, text.trim()),
    discard: () => api.discardJob(namespace, name, files),
    review: () => api.reviewJob(namespace, name),
    interrupt: () => api.interruptJob(namespace, name),
    compact: () => api.compactJob(namespace, name),
    fork: () => api.forkJob(namespace, name, text.trim() || undefined, chosenModel || undefined),
    pause: () => api.pauseJob(namespace, name, true),
    resume: () => api.resumeJob(namespace, name, text.trim() || undefined),
    unrevert: () => api.unrevertJob(namespace, name),
    clean: () => api.cleanJob(namespace, name),
    message: () => api.messageJob(namespace, name, text.trim()),
  };
  const run = useMutation({
    mutationFn: (action: JobAction) => requests[action](),
    onSuccess: (_result, action) => {
      addToast(REQUESTED[action], 'success');
      setDialog(null);
      queryClient.invalidateQueries({ queryKey: ['job', namespace, name] });
    },
    onError: (err: Error) => {
      // In a dialog the message stands next to what was typed.
      if (dialog) setProblem(err.message);
      else addToast(`Action failed: ${err.message}`, 'error');
    },
  });

  const unavailable =
    workerStatus === 'lost'
      ? 'Run actions are unavailable for this job.'
      : !jobId && !workerStatus
        ? 'Actions are available after the job has started.'
        : undefined;

  const download = (message?: string) =>
    downloadFile(api.getJobExportUrl(namespace, name, message), `${name}.tar.gz`).then(
      () => setDialog(null),
      (e: Error) => {
        if (message) setProblem(friendlyExportError(e.message));
        else addToast(`Export failed: ${friendlyExportError(e.message)}`, 'error');
      },
    );

  const mayBeEmpty = dialog === 'fork' || dialog === 'resume' || (dialog === 'retry' && workerStatus !== 'done');
  const submit = () => {
    if (dialog === 'discard') {
      if (files.length === 0) setProblem('Select at least one file.');
      else run.mutate('discard');
      return;
    }
    if (!dialog) return;
    if (!text.trim() && !mayBeEmpty) {
      setProblem(DIALOGS[dialog].missing);
      return;
    }
    if ((dialog === 'fork' || dialog === 'retry') && model && !chosenModel) {
      setProblem('Model is required.');
      return;
    }
    setProblem(null);
    if (dialog === 'export') void download(text.trim());
    else run.mutate(dialog);
  };

  const action = (
    key: JobAction,
    label: string,
    onSelect: () => void,
    options: { show?: boolean; danger?: boolean } = {},
  ): DropdownMenuItem[] =>
    support(key) !== 'unsupported' && options.show !== false
      ? [
          {
            label,
            onSelect,
            disabled: run.isPending && run.variables === key,
            danger: options.danger,
            note: support(key) === 'emulated' ? 'emulated' : undefined,
          },
        ]
      : [];
  const now = (key: JobAction) => () => run.mutate(key);

  const items: DropdownMenuItem[] = [
    ...action('message', 'Message', () => open('message')),
    ...action('retry', 'Retry', () => open('retry')),
    ...action('interrupt', 'Interrupt', now('interrupt'), { show: !isCompleted }),
    ...action('pause', 'Pause', now('pause'), { show: !isCompleted && workerStatus !== 'paused' && workerStatus !== 'interrupted' }),
    ...action('resume', 'Resume', () => open('resume'), { show: workerStatus === 'paused' }),
    ...action('compact', 'Compact', now('compact')),
    ...action('fork', 'Fork', () => open('fork')),
    ...action('review', 'Review', now('review')),
    ...action('commit', 'Commit', () => open('commit')),
    ...action('unrevert', 'Unrevert', now('unrevert')),
    { label: 'Export', onSelect: () => (hasUncommitted ? open('export') : void download()) },
    ...action('discard', 'Delete Untracked Files', () => open('discard'), { danger: true }),
    ...action('clean', 'Clean', () => setConfirmAction('clean'), { danger: true }),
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

      {dialog && dialog !== 'discard' && (
        <Dialog
          title={DIALOGS[dialog].title}
          description={
            dialog === 'retry'
              ? 'Continues the job in its existing worktree and conversation.'
              : dialog === 'resume'
                ? 'Continues the job in its existing worktree and conversation. Queued messages are delivered.'
              : dialog === 'fork'
                ? 'Creates a new job from the worktree and settings of this job.'
              : dialog === 'export'
                ? 'Uncommitted changes are committed before the export.'
                : undefined
          }
          submitLabel={DIALOGS[dialog].submit}
          busy={run.isPending}
          error={problem}
          onSubmit={submit}
          onClose={() => setDialog(null)}
        >
          <FormField
            id="job-action-text"
            label={DIALOGS[dialog].label}
            required={!mayBeEmpty}
            hint={!mayBeEmpty ? undefined : dialog === 'fork' ? 'Default: the prompt of this job.' : dialog === 'resume' ? 'Default: the job continues from the point of interruption.' : 'Default: the previous prompt.'}
          >
            <textarea
              id="job-action-text"
              value={text}
              onChange={(e) => setText(e.target.value)}
              placeholder={DIALOGS[dialog].placeholder}
              rows={dialog === 'commit' || dialog === 'export' ? 2 : 5}
              className={inputClass}
            />
          </FormField>
          {(dialog === 'fork' || dialog === 'retry') && agentName && (
            <ModelPicker id="job-action-model" namespace={namespace} agent={agentName} value={chosenModel} onChange={setChosenModel} />
          )}
          {dialog === 'retry' && (
            <Checkbox
              checked={compactFirst}
              onChange={setCompactFirst}
              label="Compact Before Retry"
              hint="Summarizes the conversation before the retry. The job does not start if the compaction fails."
            />
          )}
        </Dialog>
      )}

      {dialog === 'discard' && (
        <Dialog
          title="Delete Untracked Files"
          description="Uncommitted files created by this job. Deleted files cannot be recovered."
          submitLabel={files.length > 0 ? `Delete ${files.length} ${files.length === 1 ? 'File' : 'Files'}` : 'Delete Files'}
          danger
          submitDisabled={(created ?? []).length === 0}
          busy={run.isPending}
          error={problem ?? (filesError ? `The files could not be loaded: ${filesError.message}` : null)}
          onSubmit={submit}
          onClose={() => setDialog(null)}
        >
          {filesLoading ? (
            <p className="text-sm text-stone-500">Loading files</p>
          ) : (created ?? []).length === 0 ? (
            !filesError && <p className="text-sm text-stone-500">This job has no untracked files.</p>
          ) : (
            <div className="max-h-72 space-y-2 overflow-y-auto">
              {created!.map((file) => (
                <Checkbox
                  key={file}
                  className="flex"
                  checked={files.includes(file)}
                  onChange={(on) => setFiles(on ? [...files, file] : files.filter((f) => f !== file))}
                  label={<span className="font-mono text-xs break-all">{file}</span>}
                />
              ))}
            </div>
          )}
        </Dialog>
      )}

      <ConfirmDialog
        open={confirmAction === 'kill'}
        title="Kill Job"
        message={`This stops the running job "${name}" in "${namespace}" immediately. Work that has not been committed or saved is lost.`}
        confirmLabel="Kill"
        variant="danger"
        onConfirm={() => {
          run.mutate('kill');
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
        onConfirm={() => {
          run.mutate('clean');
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
