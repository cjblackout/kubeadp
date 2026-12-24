import { describe, it, expect, vi } from 'vitest';
import { render, screen } from '@testing-library/react';
import TeamSpecForm, { cleanTeamSpec, validateTeamSpec } from '../TeamSpecForm';
import type { TeamSpec } from '../../api/client';

describe('TeamSpecForm', () => {
  it('renders the Team spec sections', () => {
    const onChange = vi.fn();
    render(<TeamSpecForm value={{}} onChange={onChange} />);

    expect(screen.getByLabelText(/Display Name/i)).toBeInTheDocument();
    expect(screen.getByLabelText(/Description/i)).toBeInTheDocument();
    expect(screen.getByText(/A2A Communication/i)).toBeInTheDocument();
  });

  it('does not validate removed Team fields', () => {
    const spec = {
      suspend: true,
      a2a: { maxMessageBytes: 0, rateLimit: { requestsPerMinute: 0, burst: 0 } },
      defaults: {
        templateRef: { name: 'default-agent' },
        projects: ['web-app'],
        engine: 'opencode',
        maxConcurrentJobs: 4,
        sandbox: { roPaths: ['/opt/tools'], envAllow: ['GOPROXY'] },
        quota: { fiveHour: { minRemainingPercent: 120 }, weekly: { minRemainingPercent: 101 } },
      },
    } as unknown as TeamSpec;
    expect(validateTeamSpec(spec)).toEqual([]);
  });

  it('produces a clean payload with configured fields and drops removed fields', () => {
    const spec = {
      displayName: '  Platform  ',
      description: '  Core team  ',
      suspend: true,
      a2a: {
        enabled: true,
        maxMessageBytes: 65536,
        rateLimit: { requestsPerMinute: 60, burst: 10 },
      },
      defaults: {
        templateRef: { name: 'default-agent' },
        projects: ['default', 'web-app'],
        engine: 'opencode',
        maxConcurrentJobs: 4,
        sandbox: { roPaths: ['/opt/tools'], envAllow: ['GOPROXY'] },
        quota: { weekly: { minRemainingPercent: 5, pacing: true } },
      },
    } as unknown as TeamSpec;

    expect(validateTeamSpec(spec)).toEqual([]);
    const cleaned = cleanTeamSpec(spec);
    expect(cleaned).toEqual({
      displayName: 'Platform',
      description: 'Core team',
      a2a: { enabled: true },
    });
  });
});
