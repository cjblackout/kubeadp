import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import HindsightMemoryRows from '../HindsightMemoryRows';

describe('HindsightMemoryRows', () => {
  it('renders nothing when no values are present', () => {
    const { container } = render(<HindsightMemoryRows />);
    expect(container.firstChild).toBeNull();
  });

  it('renders nothing when memory object is empty', () => {
    const { container } = render(<HindsightMemoryRows bank="" source="" memory={{}} />);
    expect(container.firstChild).toBeNull();
  });

  it('hides rows without values and shows present ones in title case', () => {
    render(
      <dl>
        <HindsightMemoryRows
          bank="fallback-bank"
          source="project"
          memory={{ waitingItems: 2 }}
        />
      </dl>
    );

    expect(screen.getByText('Memory Bank')).toBeTruthy();
    expect(screen.getByText('fallback-bank')).toBeTruthy();
    expect(screen.getByText('Memory Source')).toBeTruthy();
    expect(screen.getByText('project')).toBeTruthy();
    expect(screen.getByText('Waiting Items')).toBeTruthy();
    expect(screen.getByText('2')).toBeTruthy();
    expect(screen.queryByText('Last Save')).toBeNull();
    expect(screen.queryByText('Last Error')).toBeNull();
  });

  it('prefers memory.bank over fallback bank and renders last save through TimeAgo', () => {
    const ts = new Date(Date.now() - 60_000).toISOString();
    render(
      <dl>
        <HindsightMemoryRows
          bank="agent-bank"
          memory={{
            bank: 'job-bank',
            lastSuccessfulSave: ts,
            waitingItems: 0,
            lastError: 'HTTP 500',
          }}
        />
      </dl>
    );

    expect(screen.getByText('job-bank')).toBeTruthy();
    expect(screen.queryByText('agent-bank')).toBeNull();
    expect(screen.getByText('Last Save')).toBeTruthy();
    expect(screen.getByText('Waiting Items')).toBeTruthy();
    expect(screen.getByText('0')).toBeTruthy();
    expect(screen.getByText('Last Error')).toBeTruthy();
    expect(screen.getByText('HTTP 500')).toBeTruthy();
  });
});
