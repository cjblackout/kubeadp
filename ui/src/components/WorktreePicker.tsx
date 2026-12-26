import { useQuery } from '@tanstack/react-query';
import { api } from '../api/client';
import Choice from './Choice';

interface WorktreePickerProps {
  id: string;
  namespace: string;
  /** The worktrees of other agents are not reachable. */
  agent?: string;
  value: string;
  onChange: (worktree: string) => void;
}

/** The worktree of an earlier job of the same agent; the value is its path. */
export default function WorktreePicker({ namespace, agent, ...choice }: WorktreePickerProps) {
  const { data, isLoading } = useQuery({
    queryKey: ['worktrees', namespace, agent],
    queryFn: () => api.listJobs(namespace, { limit: 200, sortOrder: 'desc' }),
    enabled: Boolean(namespace && agent),
    retry: false,
  });
  const options = (data?.jobs ?? []).flatMap((job) =>
    job.agentRef?.name === agent && job.worker?.worktree
      ? [{ value: job.worker.worktree, label: job.displayName || job.name }]
      : [],
  );
  return <Choice {...choice} options={options} loading={isLoading} placeholder="Select a job" example="/workspace/.agent-jobs/web/1a2b3c4d" />;
}
