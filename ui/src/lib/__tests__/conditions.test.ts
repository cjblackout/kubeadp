import { describe, it, expect } from 'vitest';
import { conditionLabel, reasonLabel } from '../conditions';

describe('conditionLabel', () => {
  const knownTypes = [
    'PodPending',
    'WorkerReachable',
    'WorkerSyncStale',
    'ServerReady',
    'ServerHealthy',
    'ConfigValid',
    'TeamValid',
    'Suspended',
    'Queued',
    'JobStalled',
    'JobLost',
    'Succeeded',
    'Stopped',
    'InstructionsLoaded',
    'MountsVisible',
    'AgentReady',
    'Ready',
    'Valid',
    'Applied',
    'Supervised',
    'QuotaDenied',
    'QuotaHeld',
    'GitSyncPending',
  ];

  it.each(knownTypes)('has a formal label for %s', (type) => {
    const label = conditionLabel(type);
    expect(label).toBeTruthy();
    expect(label).not.toBe('');
  });

  it('falls back to Title case words for unknown CamelCase types', () => {
    expect(conditionLabel('CustomConditionName')).toBe('Custom condition name');
  });
});

describe('reasonLabel', () => {
  it('maps known reasons and falls back to Title case words', () => {
    expect(reasonLabel('NoOrchestrator')).toBe('No orchestrator');
    expect(reasonLabel('SomeUnknownReason')).toBe('Some unknown reason');
    expect(reasonLabel(undefined)).toBe('');
  });
});
