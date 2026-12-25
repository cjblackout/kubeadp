import { describe, it, expect } from 'vitest';
import { render, screen } from '@testing-library/react';
import EffectiveSettingsPanel from '../EffectiveSettingsPanel';
import type { RunEffectiveSettings } from '../../api/client';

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
    expect(screen.getByText('Project')).toBeInTheDocument();
    expect(screen.getByText('Agent')).toBeInTheDocument();
    expect(screen.getByText('Job')).toBeInTheDocument();
    expect(screen.getByText('Config')).toBeInTheDocument();

    // Types
    expect(screen.getByText('Grants')).toBeInTheDocument();
    expect(screen.getByText('Credential')).toBeInTheDocument();
    expect(screen.getByText('Context')).toBeInTheDocument();
    expect(screen.getByText('Skill')).toBeInTheDocument();
    expect(screen.getByText('MCP Server')).toBeInTheDocument();

    // Names are shown exactly as stored
    expect(screen.getByText('gh')).toBeInTheDocument();
    expect(screen.getByText('app')).toBeInTheDocument();
    expect(screen.getByText('team')).toBeInTheDocument();
    expect(screen.getByText('fs')).toBeInTheDocument();
  });
});
