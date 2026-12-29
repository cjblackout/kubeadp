import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, fireEvent, waitFor } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import { openSection } from '../../test/forms';
import api, { type Project, type ProjectSpec } from '../../api/client';
import ProjectForm from '../ProjectForm';

const SPEC: ProjectSpec = {
  displayName: 'Demo',
  description: 'Demo project',
  repos: [
    {
      name: 'app',
      baseBranch: 'develop',
      git: { repository: 'https://example.org/org/app.git', secretRef: { name: 'git-creds' }, sync: { enabled: true, interval: '5m' } },
    },
  ],
  contexts: [{ type: 'Text', name: 'notes', text: 'hello\n  indented' }],
  skills: [{ name: 'team-skills', git: { repository: 'https://example.org/org/skills.git' } }],
  credentials: [{ name: 'c1', secretRef: { name: 's1', key: 'token' }, env: 'TOKEN' }],
  externalSecrets: [{ name: 'es1', storeRef: { name: 'vault' }, data: [{ secretKey: 'a', key: 'b', version: 'v1' }] }],
  plugins: [{ name: 'p1', target: 'server' }],
  mcpServers: [{ name: 'fs', package: 'server-fs', args: ['--root'], env: { A: '1' } }],
  instructions: { name: 'rules', key: 'rules.md' },
  grants: { roPaths: ['/opt/tools'] },
  hindsight: { enabled: true, bank: 'bank', autoRetain: false },
};

const PROJECT: Project = { name: 'demo', namespace: 'default', generation: 3, repos: [], agents: [], valid: true, spec: SPEC };

const type = (label: RegExp | string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
const click = (name: string) => fireEvent.click(screen.getByRole('button', { name }));

describe('ProjectForm', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.restoreAllMocks();
    vi.spyOn(api, 'patchProject').mockResolvedValue(PROJECT);
    vi.spyOn(api, 'createProject').mockResolvedValue(PROJECT);
  });

  it('saves only what was changed and keeps every other field', async () => {
    renderWithProviders(<ProjectForm mode="edit" initial={PROJECT} onSuccess={vi.fn()} onCancel={vi.fn()} />);
    type('Display Name', 'Renamed');
    click('Save Changes');
    await waitFor(() =>
      expect(api.patchProject).toHaveBeenCalledWith('default', 'demo', { generation: 3, spec: { displayName: 'Renamed' } }),
    );
  });

  it('creates a project with a repository, an MCP server and a path to read', async () => {
    renderWithProviders(<ProjectForm mode="create" namespace="default" onSuccess={vi.fn()} onCancel={vi.fn()} />);
    type('Display Name', 'Web App');
    expect(screen.getByLabelText(/^Name( \*)?$/)).toHaveValue('web-app');

    click('+ Add Context');
    type(/^Repository/, 'https://example.org/org/Web_App.git');
    click('Add Context');

    openSection('section-mcp-servers');
    click('+ Add MCP Server');
    fireEvent.change(document.getElementById('mcp-name')!, { target: { value: 'fs' } });
    fireEvent.change(document.getElementById('mcp-package')!, { target: { value: 'server-fs' } });
    click('Add MCP Server');

    openSection('section-grants');
    type('Read-Only Paths', '/opt/tools');
    fireEvent.blur(screen.getByLabelText('Read-Only Paths'));

    click('Create');
    await waitFor(() => expect(api.createProject).toHaveBeenCalled());
    expect(JSON.parse(JSON.stringify(vi.mocked(api.createProject).mock.calls[0]))).toEqual([
      'default',
      {
        name: 'web-app',
        displayName: 'Web App',
        repos: [{ name: 'web-app', git: { repository: 'https://example.org/org/Web_App.git' } }],
        mcpServers: [{ name: 'fs', package: 'server-fs' }],
        grants: { roPaths: ['/opt/tools'] },
      },
    ]);
  });

  it('adds a secret from an external store under Credentials', async () => {
    renderWithProviders(<ProjectForm mode="edit" initial={PROJECT} onSuccess={vi.fn()} onCancel={vi.fn()} />);
    openSection('section-credentials');
    expect(screen.getByText('es1')).toBeInTheDocument();

    click('+ Add Credential');
    fireEvent.click(document.getElementById('credential-type')!);
    fireEvent.click(await screen.findByRole('option', { name: 'External Secret' }));
    fireEvent.change(document.getElementById('external-name')!, { target: { value: 'registry' } });
    fireEvent.click(document.getElementById('external-store')!);
    fireEvent.click(await screen.findByRole('option', { name: 'openbao' }));
    fireEvent.change(document.getElementById('external-dataFrom')!, { target: { value: 'team/registry' } });
    fireEvent.blur(document.getElementById('external-dataFrom')!);
    click('Add Credential');

    click('Save Changes');
    await waitFor(() => expect(api.patchProject).toHaveBeenCalled());
    const { spec } = vi.mocked(api.patchProject).mock.calls[0][2];
    expect(JSON.parse(JSON.stringify(spec))).toEqual({
      externalSecrets: [
        ...SPEC.externalSecrets!,
        { name: 'registry', storeRef: { name: 'openbao', kind: 'ClusterSecretStore' }, dataFrom: [{ key: 'team/registry' }] },
      ],
    });
  });

  it('needs a valid name', () => {
    renderWithProviders(<ProjectForm mode="create" namespace="default" onSuccess={vi.fn()} onCancel={vi.fn()} />);
    click('Create');
    expect(screen.getByText('Name is required.')).toBeInTheDocument();
    type(/^Name( \*)?$/, 'web_app');
    expect(screen.getByText('Lowercase letters, digits and hyphens only.')).toBeInTheDocument();
    expect(api.createProject).not.toHaveBeenCalled();
  });
});
