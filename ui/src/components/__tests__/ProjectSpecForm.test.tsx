import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import ProjectSpecForm, {
  cleanProjectSpec,
  validateProjectSpec,
} from '../ProjectSpecForm';
import type { ProjectSpec } from '../../api/client';

describe('ProjectSpecForm', () => {
  it('renders all Project spec sections', () => {
    const onChange = vi.fn();
    render(<ProjectSpecForm value={{}} onChange={onChange} />);

    expect(screen.getByLabelText(/Display Name/i)).toBeInTheDocument();
    expect(screen.getByLabelText(/Description/i)).toBeInTheDocument();
    expect(screen.getByText(/Repositories \(0\)/i)).toBeInTheDocument();
    expect(screen.getByText(/Contexts \(0\)/i)).toBeInTheDocument();
    expect(screen.getByText(/Skills \(0\)/i)).toBeInTheDocument();
    expect(screen.getByText(/Plugins \(0\)/i)).toBeInTheDocument();
    expect(screen.getByText(/Credentials \(0\)/i)).toBeInTheDocument();
    expect(screen.getByText(/External Secrets \(0\)/i)).toBeInTheDocument();
    expect(screen.getByText(/Hindsight Memory/i)).toBeInTheDocument();
  });

  it('adds a repository row when Add Repository is clicked', () => {
    const onChange = vi.fn();
    render(<ProjectSpecForm value={{ repos: [] }} onChange={onChange} />);

    fireEvent.click(screen.getByText(/Repositories \(0\)/i));
    fireEvent.click(screen.getByRole('button', { name: /\+ Add Repository/i }));

    expect(onChange).toHaveBeenCalledWith(
      expect.objectContaining({
        repos: [{ name: '', git: { repository: '', ref: 'main' } }],
      })
    );
  });

  it('validates CRD constraints on ProjectSpec', () => {
    const invalid: ProjectSpec = {
      repos: [{ name: 'INVALID_NAME', git: { repository: '' } }],
      contexts: [{ type: 'Git', git: { repository: 'https://example.org/r.git' } }],
      credentials: [{ name: 'c1', secretRef: { name: 's1' }, env: 'TOKEN' }],
      externalSecrets: [{ name: 'es1', storeRef: { name: 'vault' } }],
      hindsight: { bank: 'x'.repeat(65) },
    };
    const errors = validateProjectSpec(invalid);
    expect(errors.some((e) => e.includes('valid DNS label'))).toBe(true);
    expect(errors.some((e) => e.includes('git repository URL is required'))).toBe(true);
    expect(errors.some((e) => e.includes('mount path is required for Git context'))).toBe(true);
    expect(errors.some((e) => e.includes('env can only be set when secret key is specified'))).toBe(true);
    expect(errors.some((e) => e.includes('at least one data mapping or dataFrom entry'))).toBe(true);
    expect(errors.some((e) => e.includes('at most 64 characters'))).toBe(true);
  });

  it('produces clean payload with all configured fields', () => {
    const spec: ProjectSpec = {
      displayName: '  Demo  ',
      description: '  Desc  ',
      repos: [
        {
          name: 'app',
          git: {
            repository: 'https://example.org/org/app.git',
            ref: 'main',
            secretRef: { name: 'git-creds' },
          },
        },
      ],
      plugins: [{ name: 'my-plugin', target: 'server' }],
      hindsight: { bank: 'demo-bank', turnSync: true },
    };
    expect(validateProjectSpec(spec)).toEqual([]);
    const cleaned = cleanProjectSpec(spec);
    expect(cleaned.displayName).toBe('Demo');
    expect(cleaned.repos?.[0].git.secretRef?.name).toBe('git-creds');
    expect(cleaned.plugins?.[0].name).toBe('my-plugin');
    expect(cleaned.hindsight).toEqual({ bank: 'demo-bank', turnSync: true });
  });
});
