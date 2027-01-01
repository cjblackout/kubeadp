import type { Agent, AgentHost } from '../api/client';
import AgentKindForm, { HOSTS } from './AgentKindForm';
import type { BreadcrumbItem } from './Breadcrumbs';

export { HOSTS };

export interface AgentFormProps {
  mode: 'create' | 'edit';
  initial?: Agent;
  initialNamespace?: string;
  initialTemplate?: string;
  breadcrumbs?: BreadcrumbItem[];
  onSuccess: (agent: Agent) => void;
  onCancel: () => void;
}

/** The form of one agent: name, projects, team, engine and the settings of jobs and sessions. */
export default function AgentForm(props: AgentFormProps) {
  const { onSuccess, ...rest } = props;
  return <AgentKindForm kind="agent" {...rest} onSuccess={(saved) => onSuccess(saved as Agent)} />;
}
