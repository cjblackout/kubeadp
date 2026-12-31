import { describe, it, expect } from 'vitest';
import { render, screen } from '@testing-library/react';
import EffectiveSettingsPanel from '../EffectiveSettingsPanel';
import type { RunEffectiveSettings } from '../../api/client';
import { columnTexts } from '../../test/forms';

const EFFECTIVE: RunEffectiveSettings = {
  grantsOrigin: 'project',
  grants: { roPaths: ['/opt/tools'] },
  credentials: [{ name: 'gh', origin: 'agent' }],
  contexts: [{ name: 'app', origin: 'project' }],
  skills: [{ name: 'team', origin: 'job' }],
  mcpServers: [{ name: 'fs', origin: 'config' }],
};

describe('EffectiveSettingsPanel', () => {
  it('renders nothing without effective settings', () => {
    const { container } = render(<EffectiveSettingsPanel effective={undefined} />);
    expect(container).toBeEmptyDOMElement();
  });

  it('renders nothing when effective has no entries', () => {
    const { container } = render(<EffectiveSettingsPanel effective={{}} />);
    expect(container).toBeEmptyDOMElement();
  });

  it('lists every setting with its type and source', () => {
    render(<EffectiveSettingsPanel effective={EFFECTIVE} />);

    expect(screen.getByRole('heading', { name: 'Effective Settings' })).toBeInTheDocument();

    const rows = screen.getAllByRole('row');
    // header + 5 entries
    expect(rows).toHaveLength(6);

    expect(screen.getByRole('columnheader', { name: 'Name' })).toBeInTheDocument();
    expect(screen.getByRole('columnheader', { name: 'Type' })).toBeInTheDocument();
    expect(screen.getByRole('columnheader', { name: 'Source' })).toBeInTheDocument();

    // Source values are shown Title Case
    expect(columnTexts(2)).toEqual(['Project', 'Agent', 'Project', 'Job', 'Config']);
    expect(columnTexts(1)).toEqual(['Grants', 'Credential', 'Context', 'Skill', 'MCP Server']);

    // Names are shown exactly as stored
    expect(screen.getByText('gh')).toBeInTheDocument();
    expect(screen.getByText('app')).toBeInTheDocument();
    expect(screen.getByText('team')).toBeInTheDocument();
    expect(screen.getByText('fs')).toBeInTheDocument();
  });
});
