const CONDITION_LABELS: Record<string, string> = {
  WorkerReachable: 'Worker Reachable',
  WorkerSyncStale: 'Worker State Fresh',
  ServerReady: 'Server Ready',
  ServerHealthy: 'Server Healthy',
  ConfigValid: 'Configuration Valid',
  TeamValid: 'Team Composition',
  Suspended: 'Suspended',
  Queued: 'Queued for Capacity',
  JobStalled: 'Stalled',
  JobLost: 'Job Lost',
  Succeeded: 'Succeeded',
  Stopped: 'Stopped',
  InstructionsLoaded: 'Instructions Loaded',
  MountsVisible: 'Mounts Visible',
  SandboxReady: 'Sandbox Ready',
  EngineSetupRequired: 'Engine Setup Required',
  AgentReady: 'Agent Ready',
  Ready: 'Ready',
  Valid: 'Valid',
  Applied: 'Applied',
  Supervised: 'Supervised',
  QuotaDenied: 'Quota Denied',
  QuotaHeld: 'Quota Held',
  GitSyncPending: 'Git Sync Pending',
};

const REASON_LABELS: Record<string, string> = {
  Valid: 'Valid',
  AllMembersSuspended: 'All Members Suspended',
  NoWorker: 'No Worker',
  NoAgents: 'No Agents',
  SingleMember: 'Single Member',
  TeamListError: 'Team List Error',
  NoTeam: 'No Team',
  Loaded: 'Loaded',
  NotConfigured: 'Not Configured',
  Missing: 'Missing',
  Visible: 'Visible',
  Invisible: 'Invisible',
  SetupRequired: 'Setup Required',
  SetupBlocked: 'Setup Blocked',
  JobStalled: 'Job Stalled',
  Timeout: 'Timed Out',
  ActionQueued: 'Action Queued',
  AgentAvailable: 'Agent Available',
  AgentNotFound: 'Agent Not Found',
  OOMKilled: 'OOM Killed',
};

const KNOWN_TYPOS: Record<string, string> = {
  recieved: 'received',
  occured: 'occurred',
  seperate: 'separate',
  unavailabe: 'unavailable',
  authenticaiton: 'authentication',
  configuraton: 'configuration',
  orchetrator: 'orchestrator',
  syncronized: 'synchronized',
  intialized: 'initialized',
  succeded: 'succeeded',
  refernced: 'referenced',
};

const ACRONYMS: Record<string, string> = {
  a2a: 'A2A',
  crd: 'CRD',
  api: 'API',
  url: 'URL',
  http: 'HTTP',
  https: 'HTTPS',
  rbac: 'RBAC',
  oidc: 'OIDC',
  pvc: 'PVC',
  id: 'ID',
  tls: 'TLS',
  dns: 'DNS',
  ip: 'IP',
  ca: 'CA',
  git: 'Git',
  yaml: 'YAML',
  json: 'JSON',
  ui: 'UI',
  cli: 'CLI',
  sso: 'SSO',
  jwt: 'JWT',
};

const MINOR_WORDS = new Set(['for', 'of', 'to', 'in', 'on', 'at', 'by', 'and', 'or']);

function fixTyposInText(input: string): string {
  return input.replace(/\b[a-zA-Z]+\b/g, (word) => {
    const replacement = KNOWN_TYPOS[word.toLowerCase()];
    if (!replacement) return word;
    if (word[0] === word[0].toUpperCase()) {
      return replacement.charAt(0).toUpperCase() + replacement.slice(1);
    }
    return replacement;
  });
}

/** Converts CamelCase, kebab-case, or snake_case into Title Case words. */
export function toTitleCase(input: string): string {
  if (!input) return '';
  const spaced = input
    .replace(/[-_]+/g, ' ')
    .replace(/([a-z])([A-Z])/g, '$1 $2')
    .replace(/([A-Z0-9]+)([A-Z][a-z])/g, '$1 $2')
    .trim();
  if (!spaced) return '';
  return spaced
    .split(/\s+/)
    .map((rawWord, idx) => {
      const lower = rawWord.toLowerCase();
      const fixed = KNOWN_TYPOS[lower] ?? lower;
      if (ACRONYMS[fixed]) return ACRONYMS[fixed];
      if (idx > 0 && MINOR_WORDS.has(fixed)) return fixed;
      return fixed.charAt(0).toUpperCase() + fixed.slice(1);
    })
    .join(' ');
}

export function formatConditionType(type: string): string {
  if (!type) return '';
  return CONDITION_LABELS[type] ?? toTitleCase(type);
}

export function formatReason(reason?: string): string {
  if (!reason) return '';
  return REASON_LABELS[reason] ?? toTitleCase(reason);
}

export function formatStatus(status?: string): string {
  if (!status) return '';
  return toTitleCase(status);
}

export function formatConditionMessage(message?: string): string {
  if (!message) return '';
  const cleaned = fixTyposInText(message.trim());
  if (!cleaned) return '';
  return cleaned.charAt(0).toUpperCase() + cleaned.slice(1);
}

export const conditionLabel = formatConditionType;
export const reasonLabel = formatReason;
