import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import SkillsEditor, { cleanSkill } from '../SkillsEditor';
import type { AssemblySkillInput } from '../../api/client';

describe('SkillsEditor', () => {
  it('renders the skill table from items', () => {
    const items: AssemblySkillInput[] = [
      { name: 'team-skills', git: { repository: 'https://example.org/org/skills.git', ref: 'main' } },
    ];
    render(<SkillsEditor items={items} onChange={() => {}} />);
    expect(screen.getByText('team-skills')).toBeInTheDocument();
    expect(screen.getByText('https://example.org/org/skills.git')).toBeInTheDocument();
    expect(screen.getByText('main')).toBeInTheDocument();
  });

  it('shows the empty state and add label', () => {
    render(<SkillsEditor items={[]} onChange={() => {}} />);
    expect(screen.getByText(/No skills\./i)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /\+ Add Skill/i })).toBeInTheDocument();
  });

  it('confirms a draft into items', () => {
    const onChange = vi.fn();
    render(<SkillsEditor items={[]} onChange={onChange} />);
    fireEvent.click(screen.getByRole('button', { name: /\+ Add Skill/i }));
    fireEvent.change(screen.getByPlaceholderText('team-skills'), {
      target: { value: 'team-skills' },
    });
    fireEvent.change(screen.getByPlaceholderText('https://example.org/org/skills.git'), {
      target: { value: 'https://example.org/org/skills.git' },
    });
    expect(onChange).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: /Add skill/i }));
    expect(onChange).toHaveBeenCalledWith([
      { name: 'team-skills', git: { repository: 'https://example.org/org/skills.git' } },
    ]);
  });

  it('keeps the draft open when required fields are missing', () => {
    const onChange = vi.fn();
    render(<SkillsEditor items={[]} onChange={onChange} />);
    fireEvent.click(screen.getByRole('button', { name: /\+ Add Skill/i }));
    fireEvent.click(screen.getByRole('button', { name: /Add skill/i }));
    expect(onChange).not.toHaveBeenCalled();
    expect(screen.getByText('Name is required.')).toBeInTheDocument();
    expect(screen.getByText('Repository is required.')).toBeInTheDocument();
  });

  it('round-trips a full skill through cleanSkill', () => {
    const skill: AssemblySkillInput = {
      name: 'design',
      git: {
        repository: 'https://example.org/skills.git',
        ref: 'v1',
        path: 'skills',
        names: ['frontend-design'],
        depth: 1,
        recurseSubmodules: true,
        secretRef: { name: 'git-creds' },
      },
    };
    expect(cleanSkill(skill)).toEqual(skill);
  });

  it('drops empty optional fields in cleanSkill', () => {
    const cleaned = cleanSkill({
      name: '  design  ',
      git: {
        repository: ' https://example.org/skills.git ',
        names: [' '],
        recurseSubmodules: false,
      },
    });
    expect(cleaned.name).toBe('design');
    expect(cleaned.git?.repository).toBe('https://example.org/skills.git');
    expect(cleaned.git?.names).toBeUndefined();
    expect(cleaned.git?.recurseSubmodules).toBeUndefined();
    expect(cleaned.git?.secretRef).toBeUndefined();
  });
});
