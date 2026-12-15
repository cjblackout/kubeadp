import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import ProjectSpecForm, {
  cleanProjectSpec,
  validateProjectSpec,
} from '../ProjectSpecForm';
import type { ProjectSpec } from '../../api/client';

describe('ProjectSpecForm', () => {
  it('renders unified Project spec sections', () => {
    const onChange = vi.fn();
    render(<ProjectSpecForm value={{}} onChange={onChange} />);

    expect(screen.getByLabelText(/Display Name/i)).toBeInTheDocument();
    expect(screen.getByLabelText(/Description/i)).toBeInTheDocument();
    expect(screen.getByText(/Contexts \(0\)/i)).toBeInTheDocument();
    expect(screen.getByText(/Credentials \(0\)/i)).toBeInTheDocument();
    expect(screen.getByText('Hindsight Memory')).toBeInTheDocument();
    expect(screen.getByText(/Plugins \(0\)/i)).toBeInTheDocument();
  });

  it('adds a Git context row when Add Context is clicked', () => {
    const onChange = vi.fn();
    render(<ProjectSpecForm value={{ contexts: [] }} onChange={onChange} />);

    fireEvent.click(screen.getByRole('button', { name: /\+ Add Context/i }));

    expect(onChange).toHaveBeenCalledWith(
      expect.objectContaining({
        contexts: [{ type: 'Git', name: '', mountPath: '', git: { repository: '', ref: 'main' } }],
      })
    );
  });

  it('validates CRD constraints on ProjectSpec including Skill context and Hindsight', () => {
    const invalid: ProjectSpec = {
      contexts: [
        { type: 'Git', git: { repository: '' } },
        { type: 'Skill', name: 'INVALID_SKILL', skill: { repository: '' } },
      ],
      credentials: [{ name: 'c1', secretRef: { name: 's1' }, env: 'TOKEN' }],
      externalSecrets: [{ name: 'es1', storeRef: { name: 'vault' } }],
      hindsight: { bank: 'x'.repeat(65), tag: 'y'.repeat(65) },
    };
    const errors = validateProjectSpec(invalid);
    expect(errors.some((e) => e.includes('git repository URL is required'))).toBe(true);
    expect(errors.some((e) => e.includes('mount path is required for Git context'))).toBe(true);
    expect(errors.some((e) => e.includes('skill name must be a valid DNS label'))).toBe(true);
    expect(errors.some((e) => e.includes('env can only be set when secret key is specified'))).toBe(true);
    expect(errors.some((e) => e.includes('at least one data mapping or dataFrom entry'))).toBe(true);
    expect(errors.some((e) => e.includes('Hindsight bank must be at most 64 characters'))).toBe(true);
    expect(errors.some((e) => e.includes('Hindsight tag must be at most 64 characters'))).toBe(true);
  });

  it('migrates legacy repos and skills into unified contexts and preserves expanded Hindsight fields', () => {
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
      skills: [
        {
          name: 'team-skills',
          git: {
            repository: 'https://example.org/org/skills.git',
            ref: 'main',
          },
        },
      ],
      plugins: [{ name: 'my-plugin', target: 'server' }],
      hindsight: {
        enabled: true,
        bank: 'demo-bank',
        tag: 'backend',
        autoRecall: true,
        autoRetain: false,
        turnSync: true,
      },
    };
    expect(validateProjectSpec(spec)).toEqual([]);
    const cleaned = cleanProjectSpec(spec);
    expect(cleaned.displayName).toBe('Demo');
    expect(cleaned.repos).toBeUndefined();
    expect(cleaned.skills).toBeUndefined();
    expect(cleaned.contexts).toHaveLength(2);
    expect(cleaned.contexts?.[0].type).toBe('Git');
    expect(cleaned.contexts?.[0].mountPath).toBe('app');
    expect(cleaned.contexts?.[0].git?.secretRef?.name).toBe('git-creds');
    expect(cleaned.contexts?.[1].type).toBe('Skill');
    expect(cleaned.contexts?.[1].skill?.repository).toBe('https://example.org/org/skills.git');
    expect(cleaned.plugins?.[0].name).toBe('my-plugin');
    expect(cleaned.hindsight).toEqual({
      enabled: true,
      bank: 'demo-bank',
      tag: 'backend',
      autoRecall: true,
      autoRetain: false,
      turnSync: true,
    });
  });
});
