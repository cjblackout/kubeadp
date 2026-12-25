import { render, screen, fireEvent } from '@testing-library/react';
import { describe, it, expect, vi } from 'vitest';
import DataSharingField, { EngineTermsLink, engineHasTermsScreen } from '../EngineTermsFields';

describe('EngineTermsFields', () => {
  it('knows which engines have terms of their own', () => {
    expect(engineHasTermsScreen('antigravity')).toBe(true);
    expect(engineHasTermsScreen('claude-code')).toBe(false);
    expect(engineHasTermsScreen('opencode')).toBe(false);
    expect(engineHasTermsScreen(undefined)).toBe(false);
  });

  it('renders nothing for other engines', () => {
    const { container } = render(
      <>
        <EngineTermsLink engine="opencode" />
        <DataSharingField id="x" engine="opencode" checked={false} onChange={vi.fn()} />
      </>,
    );
    expect(container).toBeEmptyDOMElement();
  });

  it('renders the terms link and the Data Sharing checkbox for Antigravity', () => {
    const onChange = vi.fn();
    render(
      <>
        <EngineTermsLink engine="antigravity" />
        <DataSharingField id="x" engine="antigravity" checked={false} onChange={onChange} />
      </>,
    );
    expect(screen.getByRole('link', { name: 'Antigravity Terms of Service' })).toHaveAttribute(
      'href',
      'https://antigravity.google/terms',
    );
    fireEvent.click(screen.getByRole('checkbox', { name: /Data Sharing/ }));
    expect(onChange).toHaveBeenCalledWith(true);
  });
});
