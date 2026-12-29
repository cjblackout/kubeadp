import { describe, it, expect } from 'vitest';
import { render, screen } from '@testing-library/react';
import SessionPanel from '../SessionPanel';
import type { SessionInfo } from '../../api/client';

describe('SessionPanel', () => {
  it('shows input and output tokens in separate tiles', () => {
    render(
      <SessionPanel
        session={{
          summary: {
            messageCount: 5,
            tokenUsage: { input: 45200, output: 18300 },
            cost: '0.0842',
          },
        }}
      />
    );

    expect(screen.getByText('Messages')).toBeInTheDocument();
    expect(screen.getByText('Input')).toBeInTheDocument();
    expect(screen.getByText('Output')).toBeInTheDocument();
    expect(screen.getByText('45.2k')).toBeInTheDocument();
    expect(screen.getByText('18.3k')).toBeInTheDocument();
    // The old single "Tokens" tile with its total is gone.
    expect(screen.queryByText('Tokens')).not.toBeInTheDocument();
    expect(screen.queryByText('63.5k')).not.toBeInTheDocument();
  });

  it('shows the cached count under input only when it is above zero', () => {
    const { unmount } = render(
      <SessionPanel
        session={{
          summary: {
            messageCount: 5,
            tokenUsage: { input: 45200, output: 18300, cache: 12800 },
          },
        }}
      />
    );
    expect(screen.getByText('+ 12.8k cached')).toBeInTheDocument();
    unmount();

    render(
      <SessionPanel
        session={{
          summary: {
            messageCount: 5,
            tokenUsage: { input: 45200, output: 18300 },
          },
        }}
      />
    );
    expect(screen.queryByText(/cached/)).not.toBeInTheDocument();
  });

  it('renders small counts without k/M formatting', () => {
    render(
      <SessionPanel
        session={{
          summary: {
            messageCount: 1,
            tokenUsage: { input: 900, output: 40 },
          },
        }}
      />
    );
    expect(screen.getByText('900')).toBeInTheDocument();
    expect(screen.getByText('40')).toBeInTheDocument();
  });

  it('falls back to zero values when token usage is missing', () => {
    render(
      <SessionPanel
        session={{
          summary: {
            messageCount: 2,
            tokenUsage: {},
          },
        }}
      />
    );
    // Both the Input and Output tiles fall back to 0.
    expect(screen.getAllByText('0')).toHaveLength(2);
  });

  it('renders nothing without a summary', () => {
    const { container } = render(<SessionPanel session={{}} />);
    expect(container.firstChild).toBeNull();
  });

  const minimalSummary = { messageCount: 1, tokenUsage: { input: 1, output: 1 } };

  it('shows the remote control state, name and a new-tab link while the connection is up', () => {
    render(
      <SessionPanel
        session={{ summary: minimalSummary }}
        remoteControl={{ state: 'On', name: 'rc-name', url: 'https://rc.example/sessions/rc' }}
      />
    );
    expect(screen.getByText('rc-name')).toBeInTheDocument();
    const link = screen.getByRole('link', { name: /Open remote control/i });
    expect(link).toHaveAttribute('href', 'https://rc.example/sessions/rc');
    expect(link).toHaveAttribute('target', '_blank');
  });

  it('does not render a link for a remote control address that is not https', () => {
    render(
      <SessionPanel
        session={{ summary: minimalSummary }}
        remoteControl={{ state: 'On', url: 'http://rc.example/sessions/rc' }}
      />
    );
    expect(screen.queryByRole('link', { name: /Open remote control/i })).not.toBeInTheDocument();
  });

  it('hides the remote control for engines that do not support it', () => {
    render(
      <SessionPanel
        session={{ summary: minimalSummary }}
        remoteControl={{ state: 'NotSupported' }}
      />
    );
    expect(screen.queryByText('Remote Control')).not.toBeInTheDocument();
  });

  it('shows the remote control reason as the chip tooltip when unavailable', () => {
    render(
      <SessionPanel
        session={{ summary: minimalSummary }}
        remoteControl={{ state: 'Unavailable', message: 'no connection' }}
      />
    );
    expect(screen.getByText('Unavailable')).toHaveAttribute('title', 'no connection');
  });
});
