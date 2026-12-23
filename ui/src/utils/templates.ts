import { engineDisplayName, type AgentTemplate } from '../api/client';

export type TemplateScopeInput = Pick<AgentTemplate, 'teamRef' | 'projectRef'>;

/** Who may use a template, as shown to the user. */
export function templateScope(t: TemplateScopeInput): string {
  if (t.teamRef?.name) return `Team ${t.teamRef.name}`;
  if (t.projectRef?.name) return `Project ${t.projectRef.name}`;
  return 'Every Agent';
}

/**
 * Why an agent with these settings may not use the template, or null when it may.
 * The same rules as in the controller; settings that are still empty match everything.
 */
export function templateMismatch(
  t: Pick<AgentTemplate, 'engine' | 'role' | 'teamRef' | 'projectRef'>,
  agent: { engine?: string; role?: string; team?: string; projects?: string[] },
): string | null {
  const engine = t.engine ?? 'opencode';
  if (agent.engine && agent.engine !== engine) return `is for ${engineDisplayName(engine)}`;
  if (agent.role && agent.role !== (t.role ?? 'worker')) {
    return `is for ${t.role === 'orchestrator' ? 'orchestrators' : 'workers'}`;
  }
  if (t.teamRef?.name && agent.team && agent.team !== t.teamRef.name) {
    return `is only for the team ${t.teamRef.name}`;
  }
  if (t.projectRef?.name && agent.projects && !agent.projects.includes(t.projectRef.name)) {
    return `is only for the project ${t.projectRef.name}`;
  }
  return null;
}

const FIELD_LABELS: Record<string, string> = {
  caBundle: 'CA Bundle',
  config: 'Engine Configuration',
  configRef: 'Engine Configuration',
  contexts: 'Context',
  credentials: 'Credential',
  extraEnv: 'Variable',
  extraPorts: 'Port',
  extraVolumes: 'Volume',
  extraVolumeMounts: 'Volume Mount',
  imagePullSecrets: 'Pull Secret',
  kubeadpImage: 'Image',
  plugins: 'Plugin',
  podSpec: 'Pod',
  skills: 'Skill',
  workspaceDir: 'Workspace Directory',
};

function label(key: string): string {
  return (
    FIELD_LABELS[key] ?? key.replace(/([a-z])([A-Z])/g, '$1 $2').replace(/^./, (c) => c.toUpperCase())
  );
}

/** "credentials/github" becomes "Credential: github", "podSpec.resources" "Pod Resources". */
export function inheritedLabel(field: string): string {
  const slash = field.indexOf('/');
  const path = slash < 0 ? field : field.slice(0, slash);
  const text = path
    .split('.')
    .map(label)
    .filter((part, i, all) => !(all.length > 1 && i === 0 && slash >= 0))
    .join(' ');
  return slash < 0 ? text : `${text}: ${field.slice(slash + 1)}`;
}
