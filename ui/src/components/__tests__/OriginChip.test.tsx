import { describe, expect, it } from 'vitest';
import { act, screen } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import OriginChip from '../OriginChip';
import type { Job } from '../../api/client';

const job = (labels?: Record<string, string>) =>
  ({ name: 'j', namespace: 'test', agentRef: { name: 'pod-agent' }, labels }) as unknown as Job;

describe('OriginChip', () => {
  it.each([
    ['session', 'Started by session s1', 'A session started this job on the agent.'],
    ['external', 'Started by another job', 'Another job started this job on the agent.'],
  ])('links the session of a %s job and explains the origin', (origin, label, text) => {
    renderWithProviders(<OriginChip job={job({ 'kubeadp.io/origin': origin, 'kubeadp.io/origin-session': 's1' })} />);
    const chip = screen.getByText(label);
    const link = chip.closest('a') as HTMLAnchorElement;
    expect(link).toHaveAttribute('href', '/agents/test/pod-agent?session=s1');
    const tooltip = screen.getByRole('tooltip');
    expect(tooltip).toHaveTextContent(text);
    expect(chip.closest('[aria-describedby]')).toHaveAttribute('aria-describedby', tooltip.getAttribute('id'));
    act(() => link.focus());
    expect(tooltip.className).toContain('opacity-100');
  });

  it('is reachable by keyboard without a session', () => {
    renderWithProviders(<OriginChip job={job({ 'kubeadp.io/origin': 'external' })} />);
    const chip = screen.getByText('Started by another job');
    expect(chip.closest('a')).toBeNull();
    expect(chip).toHaveAttribute('tabindex', '0');
    expect(screen.getByRole('tooltip').className).toContain('opacity-0');
    act(() => chip.focus());
    expect(screen.getByRole('tooltip').className).toContain('opacity-100');
  });

  it('says that a job without origin was submitted', () => {
    renderWithProviders(<OriginChip job={job()} />);
    expect(screen.getByText('Submitted')).toBeInTheDocument();
  });
});
