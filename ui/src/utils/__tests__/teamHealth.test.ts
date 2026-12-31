import { describe, it, expect } from 'vitest';
import { teamHealth } from '../teamHealth';

describe('teamHealth', () => {
  it('returns Healthy when status is Healthy', () => {
    const res = teamHealth({
      valid: true,
      status: 'Healthy',
      reason: 'All team members are ready',
      members: [{ name: 'a', hosts: ['sessions'], ready: true, suspended: false, activeJobs: 0 }],
      conditions: [],
    });
    expect(res.status).toBe('Healthy');
    expect(res.tone).toBe('ok');
  });

  it('returns Incomplete in amber for a team without members', () => {
    const res = teamHealth({
      valid: false,
      status: 'Incomplete',
      reason: 'No agents reference this team',
      members: [],
      conditions: [],
    });
    expect(res.status).toBe('Incomplete');
    expect(res.tone).toBe('warn');
    expect(res.reason).toContain('No agents reference this team');
  });

  it('returns Unavailable in red and lists not-ready members', () => {
    const res = teamHealth({
      valid: false,
      status: 'Unavailable',
      reason: 'One or more team members are not ready',
      members: [
        { name: 'w1', hosts: ['jobs'], ready: false, suspended: false, activeJobs: 0 },
        { name: 'w2', hosts: ['jobs'], ready: true, suspended: false, activeJobs: 0 },
      ],
      conditions: [],
    });
    expect(res.status).toBe('Unavailable');
    expect(res.tone).toBe('error');
    expect(res.notReadyMembers).toEqual(['w1']);
  });

  it('is Healthy and does not count a suspended member as not ready', () => {
    const res = teamHealth({
      valid: true,
      status: 'Healthy',
      reason: 'All team members are ready',
      members: [
        { name: 'agg', hosts: ['sessions'], ready: false, suspended: true, activeJobs: 0 },
        { name: 'w1', hosts: ['jobs'], ready: true, suspended: false, activeJobs: 0 },
      ],
      conditions: [],
    });
    expect(res.status).toBe('Healthy');
    expect(res.tone).toBe('ok');
    expect(res.notReadyMembers).toEqual([]);
  });
});
