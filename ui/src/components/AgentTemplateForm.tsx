import type { AgentTemplate } from '../api/client';
import AgentKindForm from './AgentKindForm';

export interface AgentTemplateFormProps {
  mode: 'create' | 'edit';
  initial?: AgentTemplate;
  namespace?: string;
  onSuccess: (tmpl: AgentTemplate) => void;
  onCancel: () => void;
}

/** The form of one agent template: availability, engine and shared settings. */
export default function AgentTemplateForm({ onSuccess, ...props }: AgentTemplateFormProps) {
  return <AgentKindForm kind="template" {...props} onSuccess={(saved) => onSuccess(saved as AgentTemplate)} />;
}
