import { describe, it, expect, vi } from 'vitest';
import { render, screen } from '@testing-library/react';
import TeamSpecForm, { cleanTeamSpec, validateTeamSpec } from '../TeamSpecForm';
import type { TeamSpec } from '../../api/client';

describe('TeamSpecForm', () => {
  it('renders all Team spec sections', () => {
    const onChange = vi.fn();
    render(<TeamSpecForm value={{}} onChange={onChange} />);

    expect(screen.getByLabelText(/Display Name/i)).toBeInTheDocument();
    expect(screen.getByLabelText(/Description/i)).toBeInTheDocument();
    expect(screen.getByText(/Suspend all team members/i)).toBeInTheDocument();
    expect(screen.getByText(/A2A Communication/i)).toBeInTheDocument();
    expect(screen.getByText(/Member Defaults/i)).toBeInTheDocument();
    expect(screen.getByText(/Provider Quota/i)).toBeInTheDocument();
  });

  it('validates CRD constraints on TeamSpec', () => {
    const invalid: TeamSpec = {
      a2a: { maxMessageBytes: 0, rateLimit: { requestsPerMinute: 0, burst: 0 } },
      defaults: {
        maxConcurrentJobs: 0,
        sandbox: { roPaths: ['relative/path', '/bad/../path'] },
        quota: {
          fiveHour: { minRemainingPercent: 120, reservePercent: -5 },
          weekly: { minRemainingPercent: 101 },
        },
      },
    };
    const errors = validateTeamSpec(invalid);
    expect(errors.some((e) => e.includes('max message bytes'))).toBe(true);
    expect(errors.some((e) => e.includes('requests per minute'))).toBe(true);
    expect(errors.some((e) => e.includes('Max concurrent jobs'))).toBe(true);
    expect(errors.some((e) => e.includes('absolute path without ".."'))).toBe(true);
    expect(errors.some((e) => e.includes('Five-hour quota min remaining percent'))).toBe(true);
    expect(errors.some((e) => e.includes('Weekly quota min remaining percent'))).toBe(true);
  });

  it('produces clean payload with all configured fields', () => {
    const spec: TeamSpec = {
      displayName: '  Platform  ',
      description: '  Core team  ',
      suspend: true,
      a2a: { enabled: true, maxMessageBytes: 65536, rateLimit: { requestsPerMinute: 60, burst: 10 } },
      defaults: {
        templateRef: { name: 'default-agent' },
        projects: ['default', 'web-app'],
        engine: 'opencode',
        maxConcurrentJobs: 4,
        sandbox: { roPaths: ['/opt/tools'], envAllow: ['GOPROXY'] },
        quota: {
          fiveHour: { minRemainingPercent: 10, reservePercent: 5 },
          weekly: { minRemainingPercent: 5, pacing: true, reservePercent: 5 },
        },
      },
    };
    expect(validateTeamSpec(spec)).toEqual([]);
    const cleaned = cleanTeamSpec(spec);
    expect(cleaned.displayName).toBe('Platform');
    expect(cleaned.suspend).toBe(true);
    expect(cleaned.a2a?.rateLimit?.requestsPerMinute).toBe(60);
    expect(cleaned.defaults?.sandbox?.roPaths).toEqual(['/opt/tools']);
    expect(cleaned.defaults?.quota?.weekly?.pacing).toBe(true);
  });
});
