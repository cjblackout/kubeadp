import { describe, it, expect } from 'vitest';
import { render, screen } from '@testing-library/react';
import QuotaCreateWarning, { quotaCreateOutcome } from '../QuotaCreateWarning';

describe('quotaCreateOutcome', () => {
  it('denies for strict with zero available', () => {
    expect(quotaCreateOutcome({ enforcement: 'Strict', canUsePercent: 0 })).toBe('denied');
  });

  it('does not deny for strict with capacity available', () => {
    expect(quotaCreateOutcome({ enforcement: 'Strict', canUsePercent: 40 })).toBeNull();
  });

  it('holds for warn with a violation or zero available', () => {
    expect(quotaCreateOutcome({ enforcement: 'Warn', violation: true })).toBe('held');
    expect(quotaCreateOutcome({ enforcement: 'Warn', canUsePercent: 0 })).toBe('held');
  });

  it('does not hold for warn without a violation and with capacity', () => {
    expect(quotaCreateOutcome({ enforcement: 'Warn', canUsePercent: 30 })).toBeNull();
  });

  it('records for audit', () => {
    expect(quotaCreateOutcome({ enforcement: 'Audit', canUsePercent: 40 })).toBe('recorded');
  });

  it('stays silent for off or missing status', () => {
    expect(quotaCreateOutcome({ enforcement: 'Off', canUsePercent: 0 })).toBeNull();
    expect(quotaCreateOutcome(undefined)).toBeNull();
  });
});

describe('QuotaCreateWarning', () => {
  it('shows the strict denial warning', () => {
    render(
      <QuotaCreateWarning
        quotaStatus={{ enforcement: 'Strict', canUsePercent: 0 }}
        agentLabel="prod-agent"
      />
    );
    const status = screen.getByRole('status');
    expect(status).toHaveTextContent('prod-agent');
    expect(status).toHaveTextContent(/will be denied/);
  });

  it('shows the warn held warning', () => {
    render(
      <QuotaCreateWarning
        quotaStatus={{ enforcement: 'Warn', violation: true }}
        agentLabel="opencode-agent"
      />
    );
    expect(screen.getByRole('status')).toHaveTextContent(/will be held/);
  });

  it('shows the audit recorded warning', () => {
    render(
      <QuotaCreateWarning
        quotaStatus={{ enforcement: 'Audit', canUsePercent: 40 }}
        agentLabel="audit-agent"
      />
    );
    expect(screen.getByRole('status')).toHaveTextContent(/will start/);
    expect(screen.getByRole('status')).toHaveTextContent(/recorded/);
  });

  it('renders nothing when there is no relevant status', () => {
    const { container } = render(
      <QuotaCreateWarning quotaStatus={{ enforcement: 'Off' }} agentLabel="x" />
    );
    expect(container).toBeEmptyDOMElement();
  });
});
