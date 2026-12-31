import type {
  AccessSpec,
  AssemblySkillInput,
  ConfigMapKeySelectorInput,
  ContextItem,
  CredentialSpec,
  MCPServerInput,
  RunGrantsInput,
} from '../api/client';
import { filled, list, text } from '../forms/spec';
import AccessFormSection from './AccessFormSection';
import ContextsEditor, { cleanContextItem } from './ContextsEditor';
import CredentialsEditor, { credentialRows, credentialSpecs, type CredentialRow } from './CredentialsEditor';
import { countSet, type FormSectionConfig } from './FormShell';
import InstructionsEditor from './InstructionsEditor';
import MCPServersEditor from './MCPServersEditor';
import SandboxGrantsEditor from './SandboxGrantsEditor';
import SkillsEditor, { cleanSkill } from './SkillsEditor';

export const INPUT_GROUP = 'Optional Input';
export const SETTINGS_GROUP = 'Optional Settings';

/** What a project, a job, a cron job and a session can be given besides the prompt. */
export interface RunInputs {
  contexts: ContextItem[];
  instructions: ConfigMapKeySelectorInput;
  skills: AssemblySkillInput[];
  mcpServers: MCPServerInput[];
  credentials: CredentialRow[];
  grants: RunGrantsInput;
  access: AccessSpec;
}

/** The same fields as they stand in the spec. */
export interface RunInputsSpec {
  contexts?: ContextItem[];
  instructions?: ConfigMapKeySelectorInput;
  skills?: AssemblySkillInput[];
  mcpServers?: MCPServerInput[];
  credentials?: CredentialSpec[];
  grants?: RunGrantsInput;
  access?: AccessSpec;
}

export function runInputsFromSpec(spec: RunInputsSpec = {}): RunInputs {
  return {
    contexts: (spec.contexts ?? []).map((c) => ({ ...c })),
    instructions: spec.instructions ?? {},
    skills: (spec.skills ?? []).map(cleanSkill),
    mcpServers: spec.mcpServers ?? [],
    credentials: credentialRows(spec.credentials),
    grants: spec.grants ?? {},
    access: { roles: spec.access?.roles ?? [], rules: spec.access?.rules ?? [] },
  };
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

/** The spec fields; a field without a value is undefined. */
export function runInputsToSpec(inputs: RunInputs): RunInputsSpec {
  const { instructions, grants, access } = inputs;
  return {
    contexts: list(inputs.contexts.map(cleanContextItem).filter(hasContent)),
    instructions: filled({
      ...instructions,
      name: text(instructions.name ?? ''),
      key: text(instructions.key ?? ''),
      optional: instructions.optional || undefined,
    }),
    skills: list(inputs.skills),
    mcpServers: list(inputs.mcpServers),
    credentials: credentialSpecs(inputs.credentials),
    grants: filled({
      ...grants,
      roPaths: cleanList(grants.roPaths),
      rwPaths: cleanList(grants.rwPaths),
      env: cleanList(grants.env),
    }),
    access: access.roles?.length || access.rules?.length ? access : undefined,
  };
}

interface RunInputSectionsOptions {
  value: RunInputs;
  onChange: (next: RunInputs) => void;
  namespace: string;
  /** "job" or "session", for the descriptions. */
  noun: string;
  idPrefix: string;
  /** Fields above the grants in the sandbox section, and how many of them are set. */
  sandbox?: { fields: React.ReactNode; setCount: number };
  /** The sandbox is off: there is nothing to grant. */
  hideGrants?: boolean;
}

/** The optional sections that jobs, cron jobs and sessions have in common, by name. */
export function runInputSections({
  value,
  onChange,
  namespace,
  noun,
  idPrefix,
  sandbox,
  hideGrants = false,
}: RunInputSectionsOptions): Record<'contexts' | 'instructions' | 'skills' | 'mcpServers' | 'credentials' | 'sandbox' | 'access', FormSectionConfig> {
  const set = (part: Partial<RunInputs>) => onChange({ ...value, ...part });
  const { grants, access } = value;
  return {
    contexts: {
      id: 'section-contexts',
      group: INPUT_GROUP,
      title: 'Contexts',
      description: 'Text, files, web pages and repositories provided to the agent.',
      setCount: value.contexts.length,
      render: () => <ContextsEditor items={value.contexts} onChange={(contexts) => set({ contexts })} namespace={namespace} />,
    },
    instructions: {
      id: 'section-instructions',
      group: INPUT_GROUP,
      title: 'Instructions',
      description: `Instructions for the ${noun} from a ConfigMap.`,
      setCount: countSet(value.instructions.name),
      render: () => (
        <InstructionsEditor
          value={value.instructions}
          onChange={(instructions) => set({ instructions })}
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
      setCount: value.skills.length,
      render: () => <SkillsEditor items={value.skills} onChange={(skills) => set({ skills })} namespace={namespace} />,
    },
    mcpServers: {
      id: 'section-mcp-servers',
      group: INPUT_GROUP,
      title: 'MCP Servers',
      description: 'External tools available to the agent.',
      setCount: value.mcpServers.length,
      render: () => (
        <MCPServersEditor items={value.mcpServers} onChange={(mcpServers) => set({ mcpServers })} />
      ),
    },
    credentials: {
      id: 'section-credentials',
      group: INPUT_GROUP,
      title: 'Credentials',
      description: `Secrets for the ${noun}, provided as environment variables or files.`,
      setCount: value.credentials.length,
      render: () => (
        <CredentialsEditor items={value.credentials} onChange={(credentials) => set({ credentials })} namespace={namespace} />
      ),
    },
    sandbox: {
      id: 'section-grants',
      group: SETTINGS_GROUP,
      title: 'Sandbox',
      description: `File system, environment and network access of the ${noun}.`,
      setCount:
        (sandbox?.setCount ?? 0) + (hideGrants ? 0 : countSet(grants.roPaths, grants.rwPaths, grants.env)),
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
