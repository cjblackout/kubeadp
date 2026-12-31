import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { DisplayName, displayNameText } from '../DisplayName';

describe('DisplayName', () => {
  it('renders only the object name when there is no display name', () => {
    render(<DisplayName name="fix-auth-bug" />);
    expect(screen.getByText('fix-auth-bug')).toBeInTheDocument();
    expect(screen.queryByText(/\(/)).not.toBeInTheDocument();
  });

  it('renders only the object name when display name equals the name', () => {
    render(<DisplayName name="main" displayName="main" />);
    expect(screen.getByText('main')).toBeInTheDocument();
    expect(screen.queryByText(/\(/)).not.toBeInTheDocument();
  });

  it('shows only the display name, with the object name as its tooltip', () => {
    render(<DisplayName name="fix-auth-bug" displayName="Auth hotfix" />);
    expect(screen.getByTitle('fix-auth-bug')).toHaveTextContent(/^Auth hotfix$/);
  });
});

describe('displayNameText', () => {
  it('returns the object name when there is no display name', () => {
    expect(displayNameText('fix-auth-bug')).toBe('fix-auth-bug');
  });

  it('returns the display name when it differs from the object name', () => {
    expect(displayNameText('fix-auth-bug', 'Auth hotfix')).toBe('Auth hotfix');
  });

  it('returns the object name when display name equals it', () => {
    expect(displayNameText('main', 'main')).toBe('main');
  });
});
