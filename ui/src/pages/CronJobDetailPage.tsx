import React, { useState } from 'react';
import { useParams, Link } from 'react-router-dom';
import { useHashTab } from '../hooks/useHashTab';
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import { OVERLAP } from '../components/CronJobForm';
import api, { type Job } from '../api/client';
import StatusBadge from '../components/StatusBadge';
import { DisplayName } from '../components/DisplayName';
import { jobStateLabel } from '../utils/jobStatus';
import Labels from '../components/Labels';
import TimeAgo from '../components/TimeAgo';
import ConfirmDialog from '../components/ConfirmDialog';
import ConditionsSection from '../components/ConditionsSection';
import { useToast } from '../contexts/ToastContext';
import { describeCronExpression } from '../utils/cron';
import { SuspendIconButton } from '../components/ActionIconButtons';
import { DeleteActionIcon, ResourceTable, RowActionButton, type ResourceColumn } from '../components/ResourceTable';
import ResourceDetailPage, { DetailGrid, type DetailTab } from '../components/ResourceDetailPage';

const HISTORY_COLUMNS: ResourceColumn<Job>[] = [
  {
    key: 'name',
    label: 'Name',
    mobileRole: 'name',
    render: (job) => (
      <Link to={`/jobs/${job.namespace}/${job.name}`} className="font-medium text-stone-800 hover:text-primary-600 transition-colors">
        <DisplayName name={job.name} displayName={job.displayName} className="break-words" />
      </Link>
    ),
  },
  {
    key: 'status',
    label: 'Status',
    mobileRole: 'state',
    render: (job) => {
      const diff = job.worker?.diff;
      return (
        <span className="inline-flex items-center gap-1.5">
          <StatusBadge phase={jobStateLabel(job)} />
          {diff && ((diff.files ?? 0) > 0 || (diff.additions ?? 0) > 0 || (diff.deletions ?? 0) > 0) && (
            <span className="text-[10px] font-mono text-stone-500">
              <span className="text-emerald-600">+{diff.additions}</span>/<span className="text-rose-600">-{diff.deletions}</span>
            </span>
          )}
        </span>
      );
    },
  },
  {
    key: 'duration',
    label: 'Duration',
    mobileLabel: 'Duration',
    render: (job) => <span className="font-mono text-xs text-stone-400">{job.duration || '—'}</span>,
  },
  {
    key: 'created',
    label: 'Created',
    mobileLabel: 'Created',
    render: (job) => <span className="text-xs text-stone-400"><TimeAgo date={job.createdAt} /></span>,
  },
];

type CronJobTabId = 'overview' | 'history';
const TAB_IDS: readonly CronJobTabId[] = ['overview', 'history'];

function CronJobDetailPage() {
  const { namespace = '', name = '' } = useParams<{ namespace: string; name: string }>();
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [deleteJobName, setDeleteJobName] = useState<string | null>(null);
  const [activeTab, handleTabChange] = useHashTab(TAB_IDS, 'overview');

  const { data: cronJob, isLoading, error } = useQuery({
    queryKey: ['cronjob', namespace, name],
    queryFn: () => api.getCronJob(namespace, name),
    refetchInterval: 3000,
    enabled: !!namespace && !!name,
  });

  const { data: historyData } = useQuery({
    queryKey: ['cronjob-history', namespace, name],
    queryFn: () => api.getCronJobHistory(namespace, name, { limit: 20, sortOrder: 'desc' }),
    refetchInterval: 5000,
    enabled: !!namespace && !!name,
  });

  const triggerMutation = useMutation({
    mutationFn: () => api.triggerCronJob(namespace, name),
    onSuccess: () => {
      addToast(`Cron job "${name}" triggered`, 'success');
      queryClient.invalidateQueries({ queryKey: ['cronjob', namespace, name] });
      queryClient.invalidateQueries({ queryKey: ['cronjob-history', namespace, name] });
    },
    onError: (err: Error) => {
      const status = (err as Error & { status?: number }).status;
      addToast(status === 409 ? `Cron job trigger skipped: ${err.message}` : `Failed to trigger CronJob: ${err.message}`, 'error');
    },
  });

  const suspendMutation = useMutation({
    mutationFn: () => api.suspendCronJob(namespace, name),
    onSuccess: () => {
      addToast(`Cron job "${name}" suspended`, 'success');
      queryClient.invalidateQueries({ queryKey: ['cronjob', namespace, name] });
    },
    onError: (err: Error) => addToast(`Failed to suspend CronJob: ${err.message}`, 'error'),
  });

  const resumeMutation = useMutation({
    mutationFn: () => api.resumeCronJob(namespace, name),
    onSuccess: () => {
      addToast(`Cron job "${name}" resumed`, 'success');
      queryClient.invalidateQueries({ queryKey: ['cronjob', namespace, name] });
    },
    onError: (err: Error) => addToast(`Failed to resume CronJob: ${err.message}`, 'error'),
  });

  const deleteJobMutation = useMutation({
    mutationFn: (job: { namespace: string; name: string }) => api.deleteJob(job.namespace, job.name),
    onSuccess: (_data, variables) => {
      addToast(`Job "${variables.name}" deleted`, 'success');
      queryClient.invalidateQueries({ queryKey: ['cronjob-history', namespace, name] });
      queryClient.invalidateQueries({ queryKey: ['cronjob', namespace, name] });
      queryClient.invalidateQueries({ queryKey: ['jobs'] });
    },
    onError: (err: Error) => addToast(`Failed to delete job: ${err.message}`, 'error'),
  });

  const isAtRetainedLimit =
    cronJob && cronJob.maxRetainedJobs && cronJob.maxRetainedJobs > 0
      ? (historyData?.total ?? historyData?.pagination?.totalCount ?? 0) >= cronJob.maxRetainedJobs
      : false;
  const history = historyData?.jobs || [];

  const tabs: DetailTab<CronJobTabId>[] = [
    { id: 'overview', label: 'Overview' },
    {
      id: 'history',
      label: 'Execution History',
      badge:
        history.length > 0 ? (
          <span className="text-[10px] px-1.5 py-0.5 rounded-full font-medium bg-stone-200 text-stone-700">
            {historyData?.pagination?.totalCount || history.length}
          </span>
        ) : undefined,
    },
  ];

  return (
    <ResourceDetailPage
      breadcrumbs={[{ label: 'Cron Jobs', to: '/cronjobs' }, { label: name }]}
      isLoading={isLoading}
      notFound={!cronJob}
      error={error}
      errorResource="Cron Job"
      notFoundDetail={`The cron job "${name}" in namespace "${namespace}" does not exist.`}
      backTo="/cronjobs"
      backLabel="Cron Jobs"
      title={cronJob?.name}
      titleBadges={
        cronJob && (
          <StatusBadge
            phase={cronJob.suspend ? 'Suspended' : 'Enabled'}
            tone={cronJob.suspend ? 'neutral' : 'ok'}
          />
        )
      }
      namespace={cronJob?.namespace}
      actions={
        cronJob && (
          <>
            <button
              onClick={() => triggerMutation.mutate()}
              disabled={triggerMutation.isPending || !!isAtRetainedLimit}
              title={
                isAtRetainedLimit
                  ? `Cannot be triggered: the limit of ${cronJob.maxRetainedJobs} retained jobs is reached.`
                  : 'Trigger a new job'
              }
              className={`px-3 py-1.5 text-xs font-medium border rounded-lg transition-colors ${
                isAtRetainedLimit
                  ? 'text-stone-400 bg-stone-50 border-stone-200 cursor-not-allowed'
                  : 'text-primary-700 bg-primary-50 border-primary-200 hover:bg-primary-100'
              }`}
            >
              {triggerMutation.isPending ? 'Triggering...' : 'Run Now'}
            </button>
            <SuspendIconButton
              suspended={!!cronJob.suspend}
              onClick={() => (cronJob.suspend ? resumeMutation : suspendMutation).mutate()}
              disabled={resumeMutation.isPending || suspendMutation.isPending}
            />
          </>
        )
      }
      rawAction={
        cronJob
          ? {
              queryKey: ['cronjob', namespace, name],
              loadYaml: () => api.getCronJobYaml(namespace, name),
              resource: 'Cron Job',
              subtitle: `${namespace}/${name}`,
            }
          : undefined
      }
      editTo={cronJob ? `/cronjobs/${cronJob.namespace}/${cronJob.name}/edit` : undefined}
      deleteAction={
        cronJob
          ? {
              title: 'Delete Cron Job',
              message: `Are you sure you want to delete cron job "${name}"? Its jobs are deleted as well. This action cannot be undone.`,
              onDelete: () => api.deleteCronJob(namespace, name),
              successMessage: `Cron job "${name}" deleted`,
              errorPrefix: 'Failed to delete CronJob',
              navigateTo: '/cronjobs',
              invalidateKeys: [['cronjobs']],
            }
          : undefined
      }
      tabs={tabs}
      activeTab={activeTab}
      onTabChange={handleTabChange}
      afterCard={
        <ConfirmDialog
          open={!!deleteJobName}
          title="Delete Job"
          message={
            <>
              Are you sure you want to delete job{' '}
              <DisplayName
                name={deleteJobName ?? ''}
                displayName={history.find((j) => j.name === deleteJobName)?.displayName}
              />
              ? This action cannot be undone.
            </>
          }
          confirmLabel="Delete"
          variant="danger"
          onConfirm={() => {
            if (deleteJobName && namespace) {
              deleteJobMutation.mutate({ namespace, name: deleteJobName });
            }
            setDeleteJobName(null);
          }}
          onCancel={() => setDeleteJobName(null)}
        />
      }
    >
      {cronJob && activeTab === 'overview' && (
        <div className="px-6 py-5 space-y-5">
          {cronJob.labels && Object.keys(cronJob.labels).length > 0 && (
            <div>
              <h3 className="text-xs font-display font-semibold text-stone-500 mb-3">Labels</h3>
              <Labels labels={cronJob.labels} />
            </div>
          )}

          {cronJob.jobTemplate.agentRef && (
            <div>
              <h3 className="text-xs font-display font-semibold text-stone-500 mb-3">Agent</h3>
              <Link
                to={`/agents/${cronJob.namespace}/${cronJob.jobTemplate.agentRef.name}`}
                className="inline-flex items-center gap-2 bg-violet-50 rounded-lg px-4 py-2.5 border border-violet-200 hover:border-violet-300 transition-colors group"
              >
                <span className="text-sm font-medium text-violet-700 group-hover:text-violet-800">
                  {cronJob.jobTemplate.agentRef.name}
                </span>
              </Link>
            </div>
          )}

          <div>
            <h3 className="text-xs font-display font-semibold text-stone-500 mb-4">Schedule</h3>
            <DetailGrid
              fields={[
                {
                  label: 'Cron Expression',
                  value: (
                    <>
                      <span className="font-mono">{cronJob.schedule}</span>
                      {describeCronExpression(cronJob.schedule) && (
                        <p className="mt-0.5 text-xs text-primary-600">{describeCronExpression(cronJob.schedule)}</p>
                      )}
                    </>
                  ),
                },
                { label: 'Time Zone', value: <span className="font-mono">{cronJob.timeZone || 'UTC'}</span> },
                { label: 'Concurrency Policy', value: OVERLAP[cronJob.concurrencyPolicy]?.label ?? cronJob.concurrencyPolicy },
                {
                  label: 'Start Deadline',
                  value: <span className="font-mono">{cronJob.startingDeadlineSeconds}s</span>,
                  hide: cronJob.startingDeadlineSeconds === undefined,
                },
              ]}
            />
          </div>

          <div>
            <h3 className="text-xs font-display font-semibold text-stone-500 mb-4">Execution</h3>
            <DetailGrid
              fields={[
                { label: 'Total Executions', value: <span className="font-mono">{cronJob.totalExecutions}</span> },
                { label: 'Running Jobs', value: <span className="font-mono">{cronJob.active}</span> },
                { label: 'Last Scheduled', value: cronJob.lastScheduleTime ? <TimeAgo date={cronJob.lastScheduleTime} /> : '—' },
                { label: 'Next Schedule', value: cronJob.nextScheduleTime ? <TimeAgo date={cronJob.nextScheduleTime} /> : '—' },
                { label: 'Created', value: <TimeAgo date={cronJob.createdAt} /> },
                {
                  label: 'Retained Jobs',
                  hide: !cronJob.maxRetainedJobs || cronJob.maxRetainedJobs <= 0,
                  value: (
                    <>
                      <span className="font-mono">
                        {historyData?.total ?? historyData?.pagination?.totalCount ?? 0}/{cronJob.maxRetainedJobs}
                      </span>
                      {isAtRetainedLimit && (
                        <p className="mt-1 text-xs text-amber-600">
                          Limit reached. Delete finished jobs or configure cleanup.
                        </p>
                      )}
                    </>
                  ),
                },
              ]}
            />
          </div>

          {cronJob.jobTemplate.description && (
            <div>
              <h3 className="text-xs font-display font-semibold text-stone-500 mb-2">Description</h3>
              <div className="bg-stone-50 rounded-lg p-4 border border-stone-100">
                <pre className="text-sm text-stone-700 whitespace-pre-wrap font-body leading-relaxed">
                  {cronJob.jobTemplate.description}
                </pre>
              </div>
            </div>
          )}

          {cronJob.conditions && cronJob.conditions.length > 0 && (
            <ConditionsSection conditions={cronJob.conditions} />
          )}
        </div>
      )}

      {cronJob && activeTab === 'history' && (
        <div>
          {isAtRetainedLimit && (
            <div className="mx-6 mt-4 flex items-start gap-3 bg-amber-50 border border-amber-200 rounded-lg px-4 py-3">
              <div>
                <p className="text-sm font-medium text-amber-800">
                  Limit of retained jobs reached ({cronJob.maxRetainedJobs})
                </p>
                <p className="text-xs text-amber-600 mt-0.5">
                  New jobs are blocked. Delete finished jobs or configure cleanup under Configuration.
                </p>
              </div>
            </div>
          )}
          {history.length === 0 ? (
            <div className="px-6 py-12 text-center text-stone-400 text-sm">No executions.</div>
          ) : (
            <ResourceTable<Job>
              rows={history}
              columns={HISTORY_COLUMNS}
              getRowKey={(job) => `${job.namespace}/${job.name}`}
              emptyState={null}
              ariaLabel="Execution history"
              rowActions={(job) => (
                <RowActionButton
                  title="Delete job"
                  variant="danger"
                  onClick={() => setDeleteJobName(job.name)}
                  disabled={deleteJobMutation.isPending}
                >
                  <DeleteActionIcon />
                </RowActionButton>
              )}
            />
          )}
          {historyData?.pagination && historyData.pagination.totalCount > 20 && (
            <div className="px-5 py-3 border-t border-stone-100 text-xs text-stone-400">
              Showing {Math.min(20, historyData.pagination.totalCount)} of {historyData.pagination.totalCount} executions
            </div>
          )}
        </div>
      )}
    </ResourceDetailPage>
  );
}

export default CronJobDetailPage;
