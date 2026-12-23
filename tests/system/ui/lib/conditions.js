'use strict';

// Mirrors ui/src/lib/conditions.ts so dashboard specs compare against the exact
// humanized labels and reasons rendered by ConditionsSection.

const CONDITION_LABELS = {
  PodPending: 'Pod Scheduled',
  WorkerReachable: 'Worker Reachable',
  WorkerSyncStale: 'Worker State Fresh',
  ServerReady: 'Server Ready',
  ServerHealthy: 'Server Healthy',
  ConfigValid: 'Configuration Valid',
  TeamValid: 'Team Composition',
  Suspended: 'Suspended',
  Queued: 'Queued for Capacity',
  JobStalled: 'Stalled',
  JobLost: 'Worker Job Lost',
  Succeeded: 'Succeeded',
  Stopped: 'Stopped',
  InstructionsLoaded: 'Instructions Loaded',
  MountsVisible: 'Mounts Visible',
  AgentReady: 'Agent Ready',
  Ready: 'Ready',
  Valid: 'Valid',
  Applied: 'Applied',
  Supervised: 'Supervised',
  QuotaDenied: 'Quota Denied',
  QuotaHeld: 'Quota Held',
  GitSyncPending: 'Git Sync Pending',
};

const REASON_LABELS = {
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
  JobStalled: 'Job Stalled',
  Timeout: 'Timed Out',
  ActionQueued: 'Action Queued',
  AgentAvailable: 'Agent Available',
  AgentNotFound: 'Agent Not Found',
};

const KNOWN_TYPOS = {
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

const ACRONYMS = {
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

function toTitleCase(input) {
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
      const fixed = KNOWN_TYPOS[lower] || lower;
      if (ACRONYMS[fixed]) return ACRONYMS[fixed];
      if (idx > 0 && MINOR_WORDS.has(fixed)) return fixed;
      return fixed.charAt(0).toUpperCase() + fixed.slice(1);
    })
    .join(' ');
}

function conditionLabel(type) {
  if (!type) return '';
  return CONDITION_LABELS[type] || toTitleCase(type);
}

function reasonLabel(reason) {
  if (!reason) return '';
  return REASON_LABELS[reason] || toTitleCase(reason);
}

function parseReasonFromText(text) {
  const m = (text || '').match(/Reason:\s*(.+?)(?:\s+(?:Message|Updated):|$)/);
  return m ? m[1].trim() : null;
}

module.exports = {
  conditionLabel,
  reasonLabel,
  parseReasonFromText,
};
