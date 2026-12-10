import { describe, it, expect } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import ConditionsSection from '../ConditionsSection';

describe('ConditionsSection', () => {
  it('treats TeamValid=False/NoTeam and InstructionsLoaded=False/NotConfigured as informational', () => {
    render(
      <ConditionsSection
        conditions={[
          { type: 'TeamValid', status: 'False', reason: 'NoTeam', message: 'Agent has no peerGroup' },
          { type: 'InstructionsLoaded', status: 'False', reason: 'NotConfigured', message: 'No global instructions configured' },
        ]}
      />,
    );

    const toggle = screen.getByRole('button', { name: /Conditions/i });
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(screen.getByText('Healthy')).toBeInTheDocument();

    fireEvent.click(toggle);
    expect(screen.getByText('Team composition')).toBeInTheDocument();
    expect(screen.getByText('Instructions loaded')).toBeInTheDocument();
  });
});
