import { describe, it, expect } from 'vitest';
import {
  formatConditionType,
  formatReason,
  formatStatus,
  formatConditionMessage,
} from '../conditions';

describe('conditions formatting', () => {
  it('formats known condition types in Title Case', () => {
    expect(formatConditionType('PodPending')).toBe('Pod Scheduled');
    expect(formatConditionType('WorkerReachable')).toBe('Worker Reachable');
    expect(formatConditionType('GitSyncPending')).toBe('Git Sync Pending');
    expect(formatConditionType('Queued')).toBe('Queued for Capacity');
  });

  it('formats unknown CamelCase, kebab-case, and snake_case types in Title Case', () => {
    expect(formatConditionType('A2AReady')).toBe('A2A Ready');
    expect(formatConditionType('custom-kebab_status')).toBe('Custom Kebab Status');
  });

  it('formats reasons and fixes known typos', () => {
    expect(formatReason('NoAgents')).toBe('No Agents');
    expect(formatReason('AllMembersSuspended')).toBe('All Members Suspended');
    expect(formatReason('ActionQueued')).toBe('Action Queued');
    expect(formatReason('Syncronized')).toBe('Synchronized');
  });

  it('formats statuses in Title Case', () => {
    expect(formatStatus('True')).toBe('True');
    expect(formatStatus('active')).toBe('Active');
    expect(formatStatus('allow')).toBe('Allow');
  });

  it('capitalizes messages sentence-style and fixes typos', () => {
    expect(formatConditionMessage('no agents reference this team')).toBe(
      'No agents reference this team'
    );
    expect(formatConditionMessage('configuraton recieved')).toBe(
      'Configuration received'
    );
  });
});
