import { render, screen, fireEvent } from '@testing-library/react';
import { describe, it, expect, vi } from 'vitest';
import EngineTermsFields, { engineHasTermsScreen } from '../EngineTermsFields';

describe('EngineTermsFields', () => {
  it('detects which engines require a terms screen', () => {
    expect(engineHasTermsScreen('antigravity')).toBe(true);
    expect(engineHasTermsScreen('claude-code')).toBe(false);
    expect(engineHasTermsScreen('opencode')).toBe(false);
    expect(engineHasTermsScreen(undefined)).toBe(false);
  });

  it('renders nothing for engines without a terms screen', () => {
    const { container } = render(
      <EngineTermsFields
        engine="opencode"
        value={{ accepted: false, dataSharing: false }}
        onChange={vi.fn()}
      />,
    );
    expect(container.firstChild).toBeNull();
  });

  it('renders Terms Accepted and Data Sharing switches with terms link for Antigravity', () => {
    const onChange = vi.fn();
    render(
      <EngineTermsFields
        engine="antigravity"
        value={{ accepted: false, dataSharing: false }}
        onChange={onChange}
        idPrefix="agent-engine-terms"
      />,
    );

    const link = screen.getByRole('link', { name: /Antigravity Terms of Service/i });
    expect(link).toHaveAttribute('href', 'https://antigravity.google/terms');

    const acceptedSwitch = screen.getByRole('switch', { name: /Terms Accepted/i });
    const dataSharingSwitch = screen.getByRole('switch', { name: /Data Sharing/i });
    expect(acceptedSwitch).toHaveAttribute('aria-checked', 'false');
    expect(dataSharingSwitch).toHaveAttribute('aria-checked', 'false');

    fireEvent.click(acceptedSwitch);
    expect(onChange).toHaveBeenCalledWith({ accepted: true, dataSharing: false });

    fireEvent.click(dataSharingSwitch);
    expect(onChange).toHaveBeenCalledWith({ accepted: false, dataSharing: true });
  });
});
