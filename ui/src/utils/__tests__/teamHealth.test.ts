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
    expect(res.badgeClass).toContain('emerald');
  });

  it('returns Incomplete in amber when workers-only', () => {
    const res = teamHealth({
      valid: false,
      status: 'Incomplete',
      reason: 'No orchestrator in this team: jobs run, sessions need an orchestrator',
      members: [{ name: 'w1', hosts: ['jobs'], ready: true, suspended: false, activeJobs: 0 }],
      conditions: [],
    });
    expect(res.status).toBe('Incomplete');
    expect(res.badgeClass).toContain('amber');
    expect(res.reason).toContain('No orchestrator in this team');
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
    expect(res.badgeClass).toContain('red');
    expect(res.notReadyMembers).toEqual(['w1']);
  });
});
