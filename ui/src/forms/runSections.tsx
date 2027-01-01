import type { ReactNode } from 'react';
import type {
  AccessSpec,
  AssemblySkillInput,
  ConfigMapKeySelectorInput,
  ContextItem,
  CredentialSpec,
  MCPServerInput,
  RunGrantsInput,
} from '../api/client';
import { filled, list, text } from './spec';
import AccessFormSection from '../components/AccessFormSection';
import ContextsEditor, { cleanContextItem } from '../components/ContextsEditor';
import CredentialsEditor, { credentialRows, credentialSpecs } from '../components/CredentialsEditor';
import { countSet, type FormSectionConfig } from '../components/FormShell';
import InstructionsEditor from '../components/InstructionsEditor';
import MCPServersEditor from '../components/MCPServersEditor';
import SandboxGrantsEditor from '../components/SandboxGrantsEditor';
import SkillsEditor, { cleanSkill } from '../components/SkillsEditor';

export const INPUT_GROUP = 'Optional Input';
export const SETTINGS_GROUP = 'Optional Settings';

/** The input fields common to jobs, cron jobs, sessions and projects. */
export interface RunInputsSpec {
  contexts?: ContextItem[];
  instructions?: ConfigMapKeySelectorInput;
  skills?: AssemblySkillInput[];
  mcpServers?: MCPServerInput[];
  credentials?: CredentialSpec[];
  grants?: RunGrantsInput;
  access?: AccessSpec;
}

const hasContent = (c: ContextItem) =>
  c.type &&
  (c.name?.trim() ||
    c.text?.trim() ||
    c.configMap?.name?.trim() ||
    c.git?.repository?.trim() ||
    c.url?.source?.trim() ||
    c.skill?.repository?.trim());

const cleanList = (values?: string[]) => list((values ?? []).map((v) => v.trim()).filter(Boolean));

/** Cleans every run-input field of a spec for saving while keeping unknown fields intact. */
export function cleanSpec<T extends RunInputsSpec>(spec: T): T {
  const { instructions, grants, access } = spec;
  return {
    ...spec,
    contexts: list((spec.contexts ?? []).map(cleanContextItem).filter(hasContent)),
    instructions: instructions
      ? filled({
          ...instructions,
          name: text(instructions.name ?? ''),
          key: text(instructions.key ?? ''),
          optional: instructions.optional || undefined,
        })
      : undefined,
    skills: list((spec.skills ?? []).map(cleanSkill)),
    mcpServers: list(spec.mcpServers ?? []),
    credentials: credentialSpecs(credentialRows(spec.credentials)),
    grants: grants
      ? filled({
          ...grants,
          roPaths: cleanList(grants.roPaths),
          rwPaths: cleanList(grants.rwPaths),
          env: cleanList(grants.env),
        })
      : undefined,
    access: access?.roles?.length || access?.rules?.length ? access : undefined,
  };
}

export interface RunSectionsOptions<T extends RunInputsSpec> {
  spec: T;
  onChange: (next: T) => void;
  namespace: string;
  /** "job" or "session", for the descriptions. */
  noun: string;
  idPrefix: string;
  /** Fields above the grants in the sandbox section, and how many of them are set. */
  sandbox?: { fields: ReactNode; setCount: number };
  /** The sandbox is off: there is nothing to grant. */
  hideGrants?: boolean;
}

/** The optional run-input sections reading and writing the spec directly. */
export function runSections<T extends RunInputsSpec>({
  spec,
  onChange,
  namespace,
  noun,
  idPrefix,
  sandbox,
  hideGrants = false,
}: RunSectionsOptions<T>): Record<'contexts' | 'instructions' | 'skills' | 'mcpServers' | 'credentials' | 'sandbox' | 'access', FormSectionConfig> {
  const set = (part: Partial<RunInputsSpec>) => onChange({ ...spec, ...part });
  const contexts = spec.contexts ?? [];
  const instructions = spec.instructions ?? {};
  const skills = spec.skills ?? [];
  const mcpServers = spec.mcpServers ?? [];
  const credentials = credentialRows(spec.credentials);
  const grants = spec.grants ?? {};
  const access: AccessSpec = { roles: spec.access?.roles ?? [], rules: spec.access?.rules ?? [] };

  return {
    contexts: {
      id: 'section-contexts',
      group: INPUT_GROUP,
      title: 'Contexts',
      description: 'Text, files, web pages and repositories provided to the agent.',
      setCount: contexts.length,
      render: () => <ContextsEditor items={contexts} onChange={(next) => set({ contexts: next })} namespace={namespace} />,
    },
    instructions: {
      id: 'section-instructions',
      group: INPUT_GROUP,
      title: 'Instructions',
      description: `Instructions for the ${noun} from a ConfigMap.`,
      setCount: countSet(instructions.name),
      render: () => (
        <InstructionsEditor
          value={instructions}
          onChange={(next) => set({ instructions: next })}
          namespace={namespace}
          idPrefix={`${idPrefix}-instructions`}
        />
      ),
    },
    skills: {
      id: 'section-skills',
      group: INPUT_GROUP,
      title: 'Skills',
      description: 'Directories with a SKILL.md file from Git repositories.',
      setCount: skills.length,
      render: () => <SkillsEditor items={skills} onChange={(next) => set({ skills: next })} namespace={namespace} />,
    },
    mcpServers: {
      id: 'section-mcp-servers',
      group: INPUT_GROUP,
      title: 'MCP Servers',
      description: 'External tools available to the agent.',
      setCount: mcpServers.length,
      render: () => <MCPServersEditor items={mcpServers} onChange={(next) => set({ mcpServers: next })} />,
    },
    credentials: {
      id: 'section-credentials',
      group: INPUT_GROUP,
      title: 'Credentials',
      description: `Secrets for the ${noun}, provided as environment variables or files.`,
      setCount: credentials.length,
      render: () => (
        <CredentialsEditor
          items={credentials}
          onChange={(rows) => set({ credentials: credentialSpecs(rows) })}
          namespace={namespace}
        />
      ),
    },
    sandbox: {
      id: 'section-grants',
      group: SETTINGS_GROUP,
      title: 'Sandbox',
      description: `File system, environment and network access of the ${noun}.`,
      setCount: (sandbox?.setCount ?? 0) + (hideGrants ? 0 : countSet(grants.roPaths, grants.rwPaths, grants.env)),
      render: () => (
        <div className="space-y-4">
          {sandbox?.fields}
          {!hideGrants && (
            <SandboxGrantsEditor
              value={grants}
              onChange={(next) => set({ grants: next })}
              idPrefix={`${idPrefix}-grants`}
            />
          )}
        </div>
      ),
    },
    access: {
      id: 'section-access',
      group: SETTINGS_GROUP,
      title: 'Access',
      description: `Kubernetes permissions of the ${noun}. Default: none.`,
      setCount: (access.roles?.length ?? 0) + (access.rules?.length ?? 0),
      render: () => (
        <AccessFormSection
          namespace={namespace}
          value={access}
          onChange={(next) => set({ access: next })}
          idPrefix={`${idPrefix}-access`}
        />
      ),
    },
  };
}
