import { describe, it, expect } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import ConditionsSection from '../ConditionsSection';

describe('ConditionsSection', () => {
  it('treats TeamValid=False/NoTeam and InstructionsLoaded=False/NotConfigured as informational', () => {
    render(
      <ConditionsSection
        conditions={[
          { type: 'TeamValid', status: 'False', reason: 'NoTeam', message: 'Agent has no teamRef' },
          { type: 'InstructionsLoaded', status: 'False', reason: 'NotConfigured', message: 'No global instructions configured' },
        ]}
      />,
    );

    const toggle = screen.getByRole('button', { name: /Conditions/i });
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(screen.getByText('Healthy')).toBeInTheDocument();

    fireEvent.click(toggle);
    expect(screen.getByText('Team Composition')).toBeInTheDocument();
    expect(screen.getByText('Instructions Loaded')).toBeInTheDocument();
  });

  it('reads a condition that names a problem the right way round', () => {
    const fresh = { type: 'WorkerSyncStale', status: 'False', reason: 'WorkerSyncFresh' };
    const { rerender } = render(<ConditionsSection conditions={[fresh]} />);
    expect(screen.getByText('Healthy')).toBeInTheDocument();
    rerender(<ConditionsSection conditions={[{ ...fresh, status: 'True', reason: 'WorkerSyncStale' }]} />);
    expect(screen.getByText('Attention')).toBeInTheDocument();
  });

  it('treats EngineSetupRequired=True as unhealthy and False/Ready as healthy', () => {
    const { rerender } = render(
      <ConditionsSection
        conditions={[
          { type: 'EngineSetupRequired', status: 'True', reason: 'SetupRequired', message: 'Terms acceptance is required.' },
        ]}
      />,
    );
    expect(screen.getByText('Attention')).toBeInTheDocument();
    expect(screen.getByText('Engine Setup Required')).toBeInTheDocument();

    rerender(
      <ConditionsSection
        conditions={[
          { type: 'EngineSetupRequired', status: 'False', reason: 'Ready', message: 'Engine setup is complete.' },
        ]}
      />,
    );
    expect(screen.getByText('Healthy')).toBeInTheDocument();
  });
});
