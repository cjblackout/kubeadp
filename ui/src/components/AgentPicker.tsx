import { useMemo } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router-dom';
import { api, agentHostsJobs, agentHostsSessions, engineDisplayName, type Agent } from '../api/client';
import FormField from './FormField';
import Select from './Select';

interface AgentPickerProps {
  id: string;
  /** What the agent has to host. */
  hosts: 'jobs' | 'sessions';
  /** Offer only the agents of this namespace; empty offers the agents of all namespaces. */
  namespace: string;
  /** `namespace/name` of the chosen agent. */
  value: string;
  onChange: (agent: string) => void;
  error?: string;
}

/** All agents, and the one with the key `namespace/name`. */
export function useAgent(key: string): { agents: Agent[]; agent?: Agent; isLoading: boolean } {
  const { data, isLoading } = useQuery({ queryKey: ['agents'], queryFn: () => api.listAllAgents() });
  const agents = data?.agents ?? [];
  return { agents, agent: agents.find((a) => `${a.namespace}/${a.name}` === key), isLoading };
}

/**
 * The agent of a job, cron job or session. It decides the namespace, so the
 * forms do not ask for one.
 */
export default function AgentPicker({ id, hosts, namespace, value, onChange, error }: AgentPickerProps) {
  const { agents, agent, isLoading } = useAgent(value);
  const options = useMemo(
    () =>
      agents
        .filter((a) => (!namespace || a.namespace === namespace) && (hosts === 'jobs' ? agentHostsJobs(a) : agentHostsSessions(a)))
        .sort((a, b) => a.namespace.localeCompare(b.namespace) || a.name.localeCompare(b.name))
        .map((a) => ({
          value: `${a.namespace}/${a.name}`,
          label: a.name,
          group: namespace ? undefined : a.namespace,
        })),
    [agents, namespace, hosts],
  );
  const none = !isLoading && options.length === 0;

  let hint: React.ReactNode;
  if (none) {
    hint = (
      <>
        No agent {namespace ? `in ${namespace} ` : ''}hosts {hosts}.{' '}
        <Link to="/agents/create" className="font-medium text-primary-600 dark:text-primary-400 underline">
          New Agent
        </Link>
      </>
    );
  } else if (agent) {
    hint = [
      agent.engine && engineDisplayName(agent.engine),
      `namespace ${agent.namespace}`,
      hosts === 'jobs' && agent.runningJobs ? `${agent.runningJobs} running` : '',
      agent.suspend ? 'suspended, starts after it is resumed' : '',
    ]
      .filter(Boolean)
      .join(' · ');
  }

  return (
    <FormField id={id} label="Agent" required error={error} hint={hint}>
      <Select
        id={id}
        value={value}
        onChange={onChange}
        options={options}
        placeholder={isLoading ? 'Loading agents' : none ? 'No agents' : 'Select an agent'}
        disabled={none}
      />
    </FormField>
  );
}
