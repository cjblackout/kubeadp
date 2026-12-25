import React, { useState } from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import ProjectSpecForm, {
  cleanProjectSpec,
  validateProjectSpec,
} from '../ProjectSpecForm';
import { specPatch } from '../../forms/spec';
import type { ProjectSpec } from '../../api/client';

// A fully-populated stored Project spec. The edit form seeds its state from
// initial.spec, builds cleanProjectSpec(state), and PATCHes the JSON-merge diff
// against cleanProjectSpec(initial.spec). Loading an object and saving it
// unchanged must produce an empty patch; touching one field must send only it.
const STORED_PROJECT_SPEC: ProjectSpec = {
  displayName: 'Demo',
  description: 'Demo project',
  contexts: [
    {
      type: 'Git',
      name: 'app',
      mountPath: 'app',
      git: {
        repository: 'https://example.org/org/app.git',
        ref: 'main',
        secretRef: { name: 'git-creds' },
        sync: { enabled: true, interval: '300s', policy: 'HotReload' },
      },
    },
    { type: 'Text', name: 'notes', text: 'hello' },
  ],
  credentials: [{ name: 'c1', secretRef: { name: 's1', key: 'token' }, env: 'TOKEN' }],
  externalSecrets: [
    { name: 'es1', storeRef: { name: 'vault' }, data: [{ secretKey: 'a', key: 'b', version: 'v1' }] },
  ],
  plugins: [{ name: 'p1', target: 'server' }],
  hindsight: { enabled: true, bank: 'bank', tag: 'backend', autoRecall: true, autoRetain: false, turnSync: true },
};

describe('ProjectSpecForm', () => {
  beforeEach(() => {
    localStorage.clear();
  });

  it('renders unified Project spec sections', () => {
    const onChange = vi.fn();
    render(<ProjectSpecForm value={{}} onChange={onChange} />);

    expect(screen.getByLabelText(/Display Name/i)).toBeInTheDocument();
    expect(screen.getByLabelText(/Description/i)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /^Contexts$/i })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /^Credentials$/i })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /^Hindsight Memory$/i })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /^Plugins$/i })).toBeInTheDocument();
  });

  it('edits MCP servers, instructions, and sandbox grants', () => {
    const onChange = vi.fn();
    function Stateful() {
      const [value, setValue] = useState<ProjectSpec>({});
      return (
        <ProjectSpecForm
          value={value}
          onChange={(next) => {
            onChange(next);
            setValue(next);
          }}
        />
      );
    }
    render(<Stateful />);

    // MCP server: open the section, open the draft, confirm with required fields.
    fireEvent.click(screen.getByRole('button', { name: /MCP Servers/i }));
    fireEvent.click(screen.getByRole('button', { name: /\+ Add MCP Server/i }));
    fireEvent.change(screen.getByPlaceholderText('my-server'), { target: { value: 'fs' } });
    fireEvent.change(screen.getByPlaceholderText('npm package specifier'), { target: { value: '@modelcontextprotocol/server-filesystem' } });
    fireEvent.click(screen.getByRole('button', { name: /^Add MCP Server$/i }));
    expect(onChange).toHaveBeenCalledWith(
      expect.objectContaining({
        mcpServers: [
          expect.objectContaining({
            name: 'fs',
            package: '@modelcontextprotocol/server-filesystem',
          }),
        ],
      }),
    );

    // Instructions: open the section, fill ConfigMap and Key.
    fireEvent.click(screen.getByRole('button', { name: /Instructions/ }));
    fireEvent.change(screen.getByPlaceholderText('run-instructions'), { target: { value: 'run-instructions' } });
    fireEvent.change(screen.getByPlaceholderText('instructions.md'), { target: { value: 'instructions.md' } });
    expect(onChange).toHaveBeenCalledWith(
      expect.objectContaining({
        instructions: expect.objectContaining({ name: 'run-instructions', key: 'instructions.md' }),
      }),
    );

    // Sandbox grants: open the section, add a read-only path.
    fireEvent.click(screen.getByRole('button', { name: /Sandbox Grants/ }));
    fireEvent.change(screen.getByPlaceholderText('/opt/tools'), { target: { value: '/opt/bin' } });
    fireEvent.keyDown(screen.getByPlaceholderText('/opt/tools'), { key: 'Enter', code: 'Enter' });
    expect(onChange).toHaveBeenCalledWith(
      expect.objectContaining({
        grants: expect.objectContaining({ roPaths: ['/opt/bin'] }),
      }),
    );
  });

  it('opens a draft editor without adding a row until confirmed, and discards on Cancel', () => {
    const onChange = vi.fn();
    const onDraftChange = vi.fn();
    render(
      <ProjectSpecForm
        value={{ contexts: [] }}
        onChange={onChange}
        onDraftChange={onDraftChange}
      />,
    );

    fireEvent.click(screen.getByRole('button', { name: /^Contexts$/i }));
    fireEvent.click(screen.getByRole('button', { name: /\+ Add Context/i }));

    // Nothing added to table or form state yet
    expect(onChange).not.toHaveBeenCalled();
    expect(screen.queryByRole('table')).not.toBeInTheDocument();
    expect(onDraftChange).toHaveBeenLastCalledWith(['Context']);

    // Confirm button is disabled until required fields are filled
    const confirmBtn = screen.getByRole('button', { name: /^Add Context$/i });
    expect(confirmBtn).toBeDisabled();

    // Cancel discards the draft
    fireEvent.click(screen.getAllByRole('button', { name: /^Cancel$/i })[0]);
    expect(onChange).not.toHaveBeenCalled();
    expect(onDraftChange).toHaveBeenLastCalledWith([]);
  });

  it('adds a Git context only after required fields are filled and confirmed, and edits existing rows', () => {
    const onChange = vi.fn();
    const { rerender } = render(<ProjectSpecForm value={{ contexts: [] }} onChange={onChange} />);

    fireEvent.click(screen.getByRole('button', { name: /^Contexts$/i }));
    fireEvent.click(screen.getByRole('button', { name: /\+ Add Context/i }));
    fireEvent.change(screen.getByPlaceholderText('my-repo'), { target: { value: 'app' } });
    fireEvent.change(screen.getByPlaceholderText('https://example.org/org/repo.git'), {
      target: { value: 'https://example.org/org/app.git' },
    });

    const confirmBtn = screen.getByRole('button', { name: /^Add Context$/i });
    expect(confirmBtn).not.toBeDisabled();
    fireEvent.click(confirmBtn);

    expect(onChange).toHaveBeenCalledWith(
      expect.objectContaining({
        contexts: [
          expect.objectContaining({
            type: 'Git',
            mountPath: 'app',
            git: expect.objectContaining({ repository: 'https://example.org/org/app.git' }),
          }),
        ],
      }),
    );

    // Edit existing row and save
    rerender(
      <ProjectSpecForm
        value={{
          contexts: [
            {
              type: 'Git',
              name: 'app',
              mountPath: 'app',
              git: { repository: 'https://example.org/org/app.git' },
            },
          ],
        }}
        onChange={onChange}
      />,
    );
    fireEvent.click(screen.getByRole('button', { name: /^Edit$/i }));
    fireEvent.change(screen.getByPlaceholderText('my-repo'), { target: { value: 'app-v2' } });
    fireEvent.click(screen.getByRole('button', { name: /^Save Context$/i }));

    expect(onChange).toHaveBeenLastCalledWith(
      expect.objectContaining({
        contexts: [expect.objectContaining({ mountPath: 'app-v2' })],
      }),
    );
  });

  it('keeps empty mountPath empty in cleaned payload (never injects context.md)', () => {
    const spec: ProjectSpec = {
      contexts: [{ type: 'Text', name: 'notes', text: 'hello', mountPath: '' }],
    };
    expect(validateProjectSpec(spec)).toEqual([]);
    const cleaned = cleanProjectSpec(spec);
    expect(cleaned.contexts?.[0].mountPath).toBeUndefined();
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

  describe('PATCH round-trip', () => {
    it('saving a fully-populated project unchanged produces an empty patch', () => {
      const original = cleanProjectSpec(STORED_PROJECT_SPEC);
      // The form builds its payload from the same spec it was seeded with.
      const built = cleanProjectSpec({ ...STORED_PROJECT_SPEC });
      expect(specPatch(original, built)).toEqual({});
    });

    it('changing one field sends only that field', () => {
      const original = cleanProjectSpec(STORED_PROJECT_SPEC);
      const next: ProjectSpec = {
        ...STORED_PROJECT_SPEC,
        displayName: 'Renamed',
      };
      const built = cleanProjectSpec(next);
      expect(specPatch(original, built)).toEqual({ displayName: 'Renamed' });
    });
  });
});
