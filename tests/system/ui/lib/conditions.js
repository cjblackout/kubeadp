'use strict';

// Mirrors ui/src/lib/conditions.ts so dashboard specs compare against the exact
// humanized labels and reasons rendered by ConditionsSection.

const CONDITION_LABELS = {
  PodPending: 'Pod scheduled',
  WorkerReachable: 'Worker reachable',
  WorkerSyncStale: 'Worker state fresh',
  ServerReady: 'Server ready',
  ServerHealthy: 'Server healthy',
  ConfigValid: 'Configuration valid',
  TeamValid: 'Team composition',
  Suspended: 'Suspended',
  Queued: 'Queued for capacity',
  JobStalled: 'Stalled',
  JobLost: 'Worker job lost',
  Succeeded: 'Succeeded',
  Stopped: 'Stopped',
  InstructionsLoaded: 'Instructions loaded',
  MountsVisible: 'Mounts visible',
  AgentReady: 'Agent ready',
  Ready: 'Ready',
  Valid: 'Valid',
  Applied: 'Applied',
  Supervised: 'Supervised',
  QuotaDenied: 'Quota denied',
  QuotaHeld: 'Quota held',
  GitSyncPending: 'Git sync pending',
};

const REASON_LABELS = {
  Valid: 'Valid',
  NoOrchestrator: 'No orchestrator',
  NoWorker: 'No worker',
  SingleMember: 'Single member',
  TeamListError: 'Team list error',
  NoTeam: 'No team',
  Loaded: 'Loaded',
  NotConfigured: 'Not configured',
  Missing: 'Missing',
  Visible: 'Visible',
  Invisible: 'Invisible',
  JobStalled: 'Job stalled',
  Timeout: 'Timed out',
  ActionQueued: 'Action queued',
};

function camelToTitleCase(input) {
  if (!input) return '';
  const spaced = input
    .replace(/([a-z0-9])([A-Z])/g, '$1 $2')
    .replace(/([A-Z]+)([A-Z][a-z])/g, '$1 $2');
  return spaced.charAt(0).toUpperCase() + spaced.slice(1).toLowerCase();
}

function conditionLabel(type) {
  return CONDITION_LABELS[type] || camelToTitleCase(type);
}

function reasonLabel(reason) {
  if (!reason) return '';
  return REASON_LABELS[reason] || camelToTitleCase(reason);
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
