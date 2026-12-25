import React, { useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, {
  Agent,
  agentHostsSessions,
  AgentSession,
  CreateAgentSessionRequest,
  engineDisplayName,
  type AssemblySkillInput,
  type ContextItem,
} from '../api/client';
import { useToast } from '../contexts/ToastContext';
import { useNamespace } from '../contexts/NamespaceContext';
import { specPatch, text, number, list, filled } from '../forms/spec';
import { useListAll, LIST_PAGE_SIZE } from '../hooks/useListAll';
import { useDebouncedValue } from '../hooks/useDebounce';
import FormShell, { FormSectionConfig, countSet } from './FormShell';
import AccessFormSection, { useAccessConfirm } from './AccessFormSection';
import Checkbox from './Checkbox';
import { EngineTermsLink } from './EngineTermsFields';
import TriSelect, { boolToTri, triToBool, TriValue } from './TriSelect';
import ReferencePicker from './ReferencePicker';
import ListEditor from './ListEditor';
import ProjectPicker from './ProjectPicker';
import ContextsEditor, { cleanContextItem } from './ContextsEditor';
import SkillsEditor, { cleanSkill } from './SkillsEditor';
import MCPServersEditor, { mcpRowsToInputs, mcpInputsToRows, MCPServerRow } from './MCPServersEditor';
import { BreadcrumbItem } from './Breadcrumbs';
import type { AgentSessionRawSpec } from '../api/client';
import { labelClass, inputClass, monoInputClass } from '../lib/formStyles';

const errorInputClass =
  'block w-full px-3 py-2 rounded-lg border border-red-500 bg-white shadow-sm text-sm text-stone-700 focus:outline-none focus:ring-2 focus:ring-red-500/30 focus:border-red-500';

const DNS_NAME_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

export interface SessionFormProps {
  mode: 'create' | 'edit';
  /** When provided, the session is bound to this agent and the Agent dropdown is hidden. */
  agent?: string;
  /** Optional namespace; defaults to current NamespaceContext. */
  namespace?: string;
  initial?: AgentSession;
  /** Existing session names on the target agent for uniqueness validation. */
  existingNames?: string[];
  breadcrumbs?: BreadcrumbItem[];
  compact?: boolean;
  onSuccess: (session: AgentSession) => void;
  onCancel: () => void;
}

export default function SessionForm({
  mode,
  agent: fixedAgent,
  namespace: propNamespace,
  initial,
  existingNames: propExistingNames,
  breadcrumbs,
  compact = false,
  onSuccess,
  onCancel,
}: SessionFormProps) {
  const { addToast } = useToast();
  const queryClient = useQueryClient();
  const { namespace: globalNamespace, isAllNamespaces } = useNamespace();

  const isEdit = mode === 'edit';
  const effectiveNamespace =
    initial?.namespace ??
    propNamespace ??
    (isAllNamespaces ? 'default' : globalNamespace || 'default');

  // Agent selection (hidden when `agent` prop is provided)
  const storedAgentRef = initial?.rawSpec?.agentRef?.name ?? '';
  const [selectedAgent, setSelectedAgent] = useState(
    fixedAgent ?? initial?.agentName ?? storedAgentRef ?? '',
  );
  const targetAgent = fixedAgent ?? selectedAgent;

  // The stored nested spec; new sessions start from an empty spec.
  const stored = (initial?.rawSpec ?? {}) as AgentSessionRawSpec;
  const storedGrants = stored.grants ?? {};
  const storedHindsight = stored.hindsight ?? {};
  const storedRepo = stored.repo ?? {};
  const storedInstructions = stored.instructions ?? {};

  // Session fields
  const [displayName, setDisplayName] = useState(initial?.displayName ?? '');
  const [name, setName] = useState(initial?.name ?? '');
  const [sandbox, setSandbox] = useState(stored.sandbox ?? true);
  const [project, setProject] = useState(stored.project ?? '');
  const [acceptTerms, setAcceptTerms] = useState(stored.acceptTerms ?? true);

  // Remote control: tri-state, so a session that never set it stays unset
  // when the form is saved without a change.
  const [remoteControl, setRemoteControl] = useState<TriValue>(boolToTri(stored.remoteControl));

  // Identity
  const [remoteName, setRemoteName] = useState(stored.remoteName ?? '');
  const [sessionId, setSessionId] = useState(stored.sessionId ?? '');
  const [claudeArgs, setClaudeArgs] = useState<string[]>(stored.claudeArgs ?? []);

  // Repository & Instructions
  const [repoURL, setRepoURL] = useState(storedRepo.url ?? '');
  const [repoRef, setRepoRef] = useState(storedRepo.ref ?? '');
  const [repoSecretName, setRepoSecretName] = useState(storedRepo.secretRef?.name ?? '');
  const [instructionsName, setInstructionsName] = useState(storedInstructions.name ?? '');
  const [instructionsKey, setInstructionsKey] = useState(storedInstructions.key ?? '');
  const [instructionsOptional, setInstructionsOptional] = useState(storedInstructions.optional ?? false);

  // Sandbox Grants
  const [grantsROPaths, setGrantsROPaths] = useState<string[]>(storedGrants.roPaths ?? []);
  const [grantsRWPaths, setGrantsRWPaths] = useState<string[]>(storedGrants.rwPaths ?? []);
  const [grantsEnv, setGrantsEnv] = useState<string[]>(storedGrants.env ?? []);

  // Contexts, Skills, MCP Servers
  const [contexts, setContexts] = useState<ContextItem[]>((stored.contexts ?? []).map((c) => ({ ...c })));
  const [skills, setSkills] = useState<AssemblySkillInput[]>((stored.skills ?? []).map((s) => cleanSkill(s)));
  const [mcpServers, setMcpServers] = useState<MCPServerRow[]>(mcpInputsToRows(stored.mcpServers ?? []));

  // Hindsight
  const [hindsightEnabled, setHindsightEnabled] = useState<TriValue>(boolToTri(storedHindsight.enabled));
  const [hindsightTag, setHindsightTag] = useState(storedHindsight.tag ?? '');
  const [hindsightAutoRetain, setHindsightAutoRetain] = useState<TriValue>(boolToTri(storedHindsight.autoRetain));
  const [hindsightTurnSync, setHindsightTurnSync] = useState<TriValue>(
    storedHindsight.turnSync != null ? boolToTri(storedHindsight.turnSync) : '',
  );

  // Lifecycle & Health
  const [readinessPollSecs, setReadinessPollSecs] = useState(
    stored.readinessPollSecs != null ? String(stored.readinessPollSecs) : '',
  );
  const [hangTimeoutSecs, setHangTimeoutSecs] = useState(
    stored.hangTimeoutSecs != null ? String(stored.hangTimeoutSecs) : '',
  );
  const [killGraceSecs, setKillGraceSecs] = useState(
    stored.killGraceSecs != null ? String(stored.killGraceSecs) : '',
  );
  const [maxCrashes, setMaxCrashes] = useState(
    stored.maxCrashes != null ? String(stored.maxCrashes) : '',
  );
  const [crashWindowSecs, setCrashWindowSecs] = useState(
    stored.crashWindowSecs != null ? String(stored.crashWindowSecs) : '',
  );
  const [failedCooldownSecs, setFailedCooldownSecs] = useState(
    stored.failedCooldownSecs != null ? String(stored.failedCooldownSecs) : '',
  );
  const [suspended, setSuspended] = useState(stored.suspended ?? false);
  const [access, setAccess] = useState<{ roles?: import('../api/client').AccessRoleRef[]; rules?: import('../api/client').AccessRule[] }>({
    roles: initial?.access?.roles ?? [],
    rules: initial?.access?.rules ?? [],
  });
  const { requestConfirm: confirmAccess, accessConfirmDialog } = useAccessConfirm();

  const [showValidation, setShowValidation] = useState(false);
  const [isDirty, setIsDirty] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);

  const markDirty = () => {
    if (!isDirty) setIsDirty(true);
  };

  // Fetch agents that host sessions when the Agent dropdown is shown
  const { data: agentsData } = useListAll<Agent>(
    ['agents-for-session-create', effectiveNamespace],
    (offset) =>
      api.listAgents(effectiveNamespace, { limit: LIST_PAGE_SIZE, offset }).then((res) => ({
        items: res.agents,
        total: res.total,
      })),
    { enabled: !fixedAgent && !!effectiveNamespace },
  );

  const orchestratorAgents = useMemo<Agent[]>(
    () => (agentsData ?? []).filter((a) => agentHostsSessions(a)),
    [agentsData],
  );

  const orchestratorOptions = useMemo(
    () => orchestratorAgents.map((a) => ({ value: a.name, label: a.name })),
    [orchestratorAgents],
  );

  // Fetch target agent details for role guard and read-only engine display
  const { data: agentDetail } = useQuery({
    queryKey: ['agent', effectiveNamespace, targetAgent],
    queryFn: () => api.getAgent(effectiveNamespace, targetAgent),
    enabled: !!effectiveNamespace && !!targetAgent,
  });

  const isOrchestrator = agentDetail ? agentHostsSessions(agentDetail) : true;
  const agentEngine = agentDetail?.engine ?? initial?.engine;

  // Fetch existing sessions for uniqueness check if not provided by caller
  const { data: existingSessionsData } = useListAll<AgentSession>(
    ['agentsessions', effectiveNamespace, 'by-agent', targetAgent],
    (offset) =>
      api.listAgentSessions(effectiveNamespace, { limit: LIST_PAGE_SIZE, offset }).then((res) => ({
        items: res.sessions,
        total: res.total,
      })),
    { enabled: !propExistingNames && !!effectiveNamespace && !!targetAgent && !isEdit },
  );

  const existingNames = useMemo(() => {
    if (propExistingNames) return propExistingNames;
    return (existingSessionsData ?? [])
      .filter((s) => s.agentName === targetAgent)
      .map((s) => s.name);
  }, [propExistingNames, existingSessionsData, targetAgent]);

  // The object name the server would derive for the current display name and
  // agent. The preview comes from the server so the naming rule lives in one
  // place; the console never reimplements it.
  // The preview follows the display name with a short delay so typing does not
  // issue a request per keystroke.
  const debouncedDisplayName = useDebouncedValue(displayName, 300);
  const {
    data: previewData,
    isFetching: previewFetching,
    error: previewError,
  } = useQuery({
    queryKey: ['name-preview', effectiveNamespace, 'agentsessions', debouncedDisplayName, targetAgent],
    queryFn: () =>
      api.previewObjectName(
        effectiveNamespace,
        'agentsessions',
        debouncedDisplayName.trim(),
        targetAgent.trim(),
      ),
    enabled: !isEdit && !!targetAgent.trim() && !!debouncedDisplayName.trim(),
    retry: false,
  });
  const previewName = name.trim() ? name.trim() : (previewData?.name ?? '');

  const fieldErrors = useMemo(() => {
    const errs: Record<string, string> = {};
    if (!fixedAgent && !targetAgent.trim()) {
      errs.agent = 'An agent that hosts sessions is required.';
    }
    if (!isOrchestrator) {
      errs.agent = 'Sessions can only be created on agents that host sessions.';
    }
    if (!isEdit) {
      if (!displayName.trim()) {
        errs.displayName = 'Display name is required.';
      }
      if (name.trim() && !DNS_NAME_RE.test(name.trim())) {
        errs.name = 'Name must be lowercase alphanumeric and hyphens (DNS label).';
      } else if (previewName && existingNames.includes(previewName)) {
        errs.name = `A session named "${previewName}" already exists on this agent.`;
      }
    }
    if (!project.trim()) {
      errs.project = 'Project is required.';
    }
    if (!acceptTerms) {
      errs.acceptTerms = 'A session starts only with accepted terms.';
    }
    return errs;
  }, [fixedAgent, targetAgent, isOrchestrator, isEdit, displayName, name, previewName, existingNames, project, acceptTerms]);

  const validationSummary = useMemo(
    () => (showValidation ? Object.values(fieldErrors) : []),
    [showValidation, fieldErrors],
  );

  // The stored nested spec is carried along in every field so that editing one
  // field never drops its neighbours. Only what changed reaches the server.
  const buildSpec = (): AgentSessionRawSpec => {
    const hasGrants = grantsROPaths.length || grantsRWPaths.length || grantsEnv.length;
    const hasHindsight =
      triToBool(hindsightEnabled) !== undefined ||
      hindsightTag.trim() ||
      triToBool(hindsightAutoRetain) !== undefined ||
      triToBool(hindsightTurnSync) !== undefined;
    const cleanedContexts = contexts
      .map((c) => cleanContextItem(c))
      .filter(
        (c) =>
          c.type &&
          (c.name?.trim() ||
            c.text?.trim() ||
            c.configMap?.name?.trim() ||
            c.git?.repository?.trim() ||
            c.url?.source?.trim() ||
            c.skill?.repository?.trim()),
      );
    const mcp = mcpRowsToInputs(mcpServers);
    return {
      ...stored,
      agentRef: { name: targetAgent.trim() },
      project: project.trim(),
      acceptTerms,
      displayName: displayName.trim(),
      sandbox,
      remoteControl: agentEngine === 'opencode' ? undefined : triToBool(remoteControl),
      remoteName: text(remoteName),
      sessionId: text(sessionId),
      claudeArgs: list(claudeArgs.map((a) => a.trim()).filter(Boolean)),
      repo: filled({
        ...storedRepo,
        url: text(repoURL),
        ref: text(repoRef),
        secretRef: text(repoSecretName) ? { name: repoSecretName.trim() } : undefined,
      }),
      instructions: filled({
        ...storedInstructions,
        name: text(instructionsName),
        key: text(instructionsKey),
        optional: instructionsOptional || undefined,
      }),
      grants: hasGrants
        ? {
            ...storedGrants,
            roPaths: list(grantsROPaths.map((p) => p.trim()).filter(Boolean)),
            rwPaths: list(grantsRWPaths.map((p) => p.trim()).filter(Boolean)),
            env: list(grantsEnv.map((v) => v.trim()).filter(Boolean)),
          }
        : undefined,
      contexts: cleanedContexts.length > 0 ? cleanedContexts : undefined,
      skills: skills.length > 0 ? skills : undefined,
      mcpServers: mcp.length > 0 ? mcp : undefined,
      hindsight: hasHindsight
        ? {
            ...storedHindsight,
            enabled: triToBool(hindsightEnabled),
            tag: text(hindsightTag),
            autoRetain: triToBool(hindsightAutoRetain),
            turnSync: triToBool(hindsightTurnSync),
          }
        : undefined,
      readinessPollSecs: number(readinessPollSecs),
      hangTimeoutSecs: number(hangTimeoutSecs),
      killGraceSecs: number(killGraceSecs),
      maxCrashes: number(maxCrashes),
      crashWindowSecs: number(crashWindowSecs),
      failedCooldownSecs: number(failedCooldownSecs),
      suspended,
      access:
        (access.roles?.length ?? 0) > 0 || (access.rules?.length ?? 0) > 0 ? access : undefined,
    };
  };
  const [original] = useState(buildSpec);

  const patchMutation = useMutation({
    mutationFn: () =>
      api.patchAgentSession(effectiveNamespace, initial!.name, {
        generation: initial!.generation,
        spec: specPatch(original, buildSpec()),
      }),
    onSuccess: (saved) => {
      queryClient.invalidateQueries({ queryKey: ['agentsessions', effectiveNamespace] });
      queryClient.invalidateQueries({ queryKey: ['agent-sessions', effectiveNamespace] });
      setIsDirty(false);
      addToast(`Session "${saved.name}" updated`, 'success');
      onSuccess(saved);
    },
    onError: (err: Error & { status?: number }) => {
      const msg =
        err.status === 409
          ? 'The session changed, reload'
          : err.message || 'Failed to save session.';
      setFormError(msg);
      addToast(msg, 'error');
    },
  });

  const createMutation = useMutation({
    mutationFn: (payload: CreateAgentSessionRequest) =>
      api.createAgentSession(effectiveNamespace, payload),
    onSuccess: (created) => {
      queryClient.invalidateQueries({ queryKey: ['agentsessions', effectiveNamespace] });
      queryClient.invalidateQueries({ queryKey: ['agent-sessions', effectiveNamespace] });
      setIsDirty(false);
      addToast(`Session "${created.name}" created`, 'success');
      onSuccess(created);
    },
    onError: (err: Error) => {
      setFormError(err.message || 'Failed to create session.');
      addToast(err.message || 'Failed to create session', 'error');
    },
  });

  const changes = useMemo(() => {
    if (!isEdit) return [];
    return Object.keys(specPatch(original, buildSpec()));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isEdit, buildSpec, original]);

  const isSubmitting = isEdit ? patchMutation.isPending : createMutation.isPending;

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    setFormError(null);
    if (Object.keys(fieldErrors).length > 0) {
      return;
    }

    confirmAccess(access, effectiveNamespace, initial?.access, () => {
      if (isEdit && initial) {
        patchMutation.mutate();
        return;
      }
      const payload: CreateAgentSessionRequest = {
        name: name.trim(),
        displayName: displayName.trim(),
        agentName: targetAgent.trim(),
        spec: buildSpec(),
      };
      createMutation.mutate(payload);
    });
  };

  const sections: FormSectionConfig[] = [
    {
      id: 'section-session',
      title: 'Session',
      description: 'Agent, project and repository.',
      hasError:
        showValidation &&
        (!!fieldErrors.agent || !!fieldErrors.displayName || !!fieldErrors.project || !!fieldErrors.acceptTerms || (!!fieldErrors.name && !name.trim())),
      render: () => (
        <div className="space-y-4">
          {!isOrchestrator && targetAgent && (
            <div
              role="alert"
              className="rounded-lg border border-amber-200 dark:border-amber-800 bg-amber-50 dark:bg-amber-900/20 px-3 py-2 text-xs text-amber-800 dark:text-amber-200"
            >
              Sessions are only supported on agents that host sessions.
            </div>
          )}
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div>
              <label htmlFor="session-display-name" className={labelClass}>
                Display Name {!isEdit && <span className="text-red-500">*</span>}
              </label>
              <input
                id="session-display-name"
                type="text"
                value={displayName}
                onChange={(e) => {
                  setDisplayName(e.target.value);
                  markDirty();
                }}
                placeholder="e.g. Release retro"
                className={showValidation && fieldErrors.displayName ? errorInputClass : inputClass}
              />
              {!isEdit && debouncedDisplayName.trim() && (
                <p className="mt-1 text-xs text-stone-500">
                  {previewFetching ? (
                    'Name: …'
                  ) : previewError ? (
                    <span className="text-red-600 dark:text-red-400">
                      {previewError instanceof Error && previewError.message
                        ? previewError.message
                        : 'Could not compute the object name.'}
                    </span>
                  ) : (
                    <>
                      Name:{' '}
                      <span className="font-mono text-stone-600">
                        {previewName || '…'}
                      </span>
                    </>
                  )}
                </p>
              )}
              {showValidation && fieldErrors.displayName && (
                <p className="mt-1 text-xs text-red-600 dark:text-red-400">{fieldErrors.displayName}</p>
              )}
            </div>
            {!fixedAgent && (
              <div>
                <label htmlFor="session-agent" className={labelClass}>
                  Host Agent <span className="text-red-500">*</span>
                </label>
                {isEdit ? (
                  <div>
                    <input
                      id="session-agent"
                      type="text"
                      value={targetAgent}
                      disabled
                      readOnly
                      className={monoInputClass}
                    />
                    <p className="mt-1 text-xs text-stone-400">
                      Agent reference is immutable after creation.
                    </p>
                  </div>
                ) : (
                  <ReferencePicker
                    id="session-agent"
                    kind="agent"
                    namespace={effectiveNamespace}
                    value={selectedAgent}
                    onChange={(v) => {
                      setSelectedAgent(v);
                      markDirty();
                    }}
                    options={orchestratorOptions}
                    placeholder="Select agent..."
                    emptyHint={`No agents that host sessions in ${effectiveNamespace}. Create one first.`}
                    required
                  />
                )}
                {showValidation && fieldErrors.agent && (
                  <p className="mt-1 text-xs text-red-600 dark:text-red-400">{fieldErrors.agent}</p>
                )}
              </div>
            )}
            <div>
              <ProjectPicker
                namespace={effectiveNamespace}
                agent={agentDetail}
                project={project}
                onProjectChange={(p) => {
                  setProject(p);
                  markDirty();
                }}
              />
              {showValidation && fieldErrors.project && (
                <p className="mt-1 text-xs text-red-600 dark:text-red-400">{fieldErrors.project}</p>
              )}
            </div>
          </div>
          <div>
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
              <Checkbox
                id="session-accept-terms"
                checked={acceptTerms}
                onChange={(checked) => {
                  setAcceptTerms(checked);
                  markDirty();
                }}
                label={
                  <>
                    Accept Terms of Service <span className="text-red-500">*</span>
                  </>
                }
              />
              <EngineTermsLink engine={agentEngine} />
            </div>
            {showValidation && fieldErrors.acceptTerms && (
              <p className="mt-1 text-xs text-red-600 dark:text-red-400">{fieldErrors.acceptTerms}</p>
            )}
          </div>
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div>
              <label htmlFor="session-repo-url" className={labelClass}>
                Repository URL
              </label>
              <input
                id="session-repo-url"
                type="text"
                value={repoURL}
                onChange={(e) => {
                  setRepoURL(e.target.value);
                  markDirty();
                }}
                placeholder="https://github.com/example/repo.git"
                className={monoInputClass}
              />
            </div>
            <div>
              <label htmlFor="session-repo-ref" className={labelClass}>
                Repository Ref
              </label>
              <input
                id="session-repo-ref"
                type="text"
                value={repoRef}
                onChange={(e) => {
                  setRepoRef(e.target.value);
                  markDirty();
                }}
                placeholder="main"
                className={monoInputClass}
              />
            </div>
          </div>
        </div>
      ),
      advanced: {
        setCount: countSet(
          !isEdit && name, !sandbox, remoteControl, remoteName, sessionId, repoSecretName,
          claudeArgs,
        ),
        hasError: showValidation && !!fieldErrors.name && !!name.trim(),
        render: () => (
          <div className="space-y-4">
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <div>
                <label htmlFor="session-name" className={labelClass}>
                  Name {isEdit ? '' : <span className="font-normal normal-case text-stone-400">(optional)</span>}
                </label>
                <input
                  id="session-name"
                  type="text"
                  value={name}
                  disabled={isEdit}
                  onChange={(e) => {
                    setName(e.target.value);
                    markDirty();
                  }}
                  placeholder="e.g. main-session"
                  className={showValidation && fieldErrors.name && name.trim() ? errorInputClass : monoInputClass}
                />
                {isEdit && (
                  <p className="mt-1 text-xs text-stone-400">Session name is immutable after creation.</p>
                )}
                {showValidation && fieldErrors.name && name.trim() && (
                  <p className="mt-1 text-xs text-red-600 dark:text-red-400">{fieldErrors.name}</p>
                )}
              </div>
              <div>
                <label htmlFor="session-engine" className={labelClass}>
                  Engine (Inherited)
                </label>
                <input
                  id="session-engine"
                  type="text"
                  value={agentEngine ? engineDisplayName(agentEngine) : 'Inherited from Agent'}
                  disabled
                  readOnly
                  className={inputClass}
                />
                <p className="mt-1 text-xs text-stone-400">
                  Sessions always run the engine configured on their agent.
                </p>
              </div>
            </div>
            <Checkbox
              id="session-sandbox"
              checked={sandbox}
              onChange={(checked) => {
                setSandbox(checked);
                markDirty();
              }}
              label="Run in Sandbox"
            />
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              {agentEngine !== 'opencode' && (
                <div>
                  <TriSelect
                    id="session-remote-control"
                    value={remoteControl}
                    onChange={(v) => {
                      setRemoteControl(v);
                      markDirty();
                    }}
                    label="Remote Control"
                    effectiveDefault="On"
                  />
                </div>
              )}
              <div>
                <label htmlFor="session-remote-name" className={labelClass}>
                  Remote Name
                </label>
                <input
                  id="session-remote-name"
                  type="text"
                  value={remoteName}
                  onChange={(e) => {
                    setRemoteName(e.target.value);
                    markDirty();
                  }}
                  placeholder="label for a remote session (optional)"
                  className={monoInputClass}
                />
              </div>
              <div>
                <label htmlFor="session-session-id" className={labelClass}>
                  Session ID
                </label>
                <input
                  id="session-session-id"
                  type="text"
                  value={sessionId}
                  onChange={(e) => {
                    setSessionId(e.target.value);
                    markDirty();
                  }}
                  placeholder="bind to an engine session id (optional)"
                  className={monoInputClass}
                />
              </div>
              <div>
                <label htmlFor="session-repo-secret" className={labelClass}>
                  Repository Credential
                </label>
                <input
                  id="session-repo-secret"
                  type="text"
                  value={repoSecretName}
                  onChange={(e) => {
                    setRepoSecretName(e.target.value);
                    markDirty();
                  }}
                  placeholder="git secret name (optional)"
                  className={monoInputClass}
                />
              </div>
            </div>
            <div>
              <label className={labelClass}>Engine Arguments</label>
              <ListEditor
                values={claudeArgs}
                onChange={(items) => {
                  setClaudeArgs(items);
                  markDirty();
                }}
                placeholder="argument"
                addLabel="Add Argument"
                mono
              />
            </div>
          </div>
        ),
      },
    },
    {
      id: 'section-instructions',
      title: 'Instructions',
      description: 'A ConfigMap key with instructions for this session.',
      render: () => (
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div>
              <label htmlFor="session-instructions-name" className={labelClass}>
                Instructions ConfigMap
              </label>
              <input
                id="session-instructions-name"
                type="text"
                value={instructionsName}
                onChange={(e) => {
                  setInstructionsName(e.target.value);
                  markDirty();
                }}
                placeholder="session-instructions"
                className={monoInputClass}
              />
            </div>
            <div>
              <label htmlFor="session-instructions-key" className={labelClass}>
                Instructions Key
              </label>
              <input
                id="session-instructions-key"
                type="text"
                value={instructionsKey}
                onChange={(e) => {
                  setInstructionsKey(e.target.value);
                  markDirty();
                }}
                placeholder="instructions.md"
                className={monoInputClass}
              />
            </div>
          </div>
          <Checkbox
            id="session-instructions-optional"
            checked={instructionsOptional}
            onChange={(checked) => {
              setInstructionsOptional(checked);
              markDirty();
            }}
            label="Continue if Instructions Missing"
          />
        </div>
      ),
    },
    {
      id: 'section-contexts',
      title: 'Contexts',
      description: 'Inline sources injected into the session context.',
      render: () => (
        <ContextsEditor
          items={contexts}
          onChange={(next) => {
            setContexts(next);
            markDirty();
          }}
        />
      ),
    },
    {
      id: 'section-skills',
      title: 'Skills',
      description: 'Git repositories with SKILL.md folders added to the session.',
      render: () => (
        <SkillsEditor
          items={skills}
          onChange={(next) => {
            setSkills(next);
            markDirty();
          }}
        />
      ),
    },
    {
      id: 'section-mcp-servers',
      title: 'MCP Servers',
      description: 'Model Context Protocol servers attached to the session.',
      render: () => (
        <MCPServersEditor
          items={mcpRowsToInputs(mcpServers)}
          onChange={(inputs) => {
            setMcpServers(mcpInputsToRows(inputs));
            markDirty();
          }}
        />
      ),
    },
    {
      id: 'section-grants',
      title: 'Sandbox Grants',
      description: 'Additional paths and environment variables exposed inside the sandbox.',
      hidden: !sandbox,
      render: () => (
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div>
              <label className={labelClass}>Read-Only Paths</label>
              <ListEditor
                values={grantsROPaths}
                onChange={(items) => {
                  setGrantsROPaths(items);
                  markDirty();
                }}
                placeholder="/opt/tools"
                addLabel="Add Path"
                mono
              />
            </div>
            <div>
              <label className={labelClass}>Read-Write Paths</label>
              <ListEditor
                values={grantsRWPaths}
                onChange={(items) => {
                  setGrantsRWPaths(items);
                  markDirty();
                }}
                placeholder="/workspace/cache"
                addLabel="Add Path"
                mono
              />
            </div>
          </div>
          <div>
            <label className={labelClass}>Allowed Environment Variables</label>
            <ListEditor
              values={grantsEnv}
              onChange={(items) => {
                setGrantsEnv(items);
                markDirty();
              }}
              placeholder="MY_VAR"
              addLabel="Add Variable"
              mono
            />
          </div>
        </div>
      ),
    },
    {
      id: 'section-hindsight',
      title: 'Hindsight Memory',
      description: 'Memory of this session; the bank is the one of the project.',
      render: () => (
        <div className="sm:max-w-xs">
          <TriSelect
            id="session-hindsight-enabled"
            value={hindsightEnabled}
            onChange={(v) => {
              setHindsightEnabled(v);
              markDirty();
            }}
            label="Memory"
            hint="Overrides the inherited hindsight setting for this session."
          />
        </div>
      ),
      advanced: {
        setCount: countSet(
          hindsightAutoRetain, hindsightTurnSync, hindsightTag,
        ),
        render: () => (
          <div className="space-y-4">
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <TriSelect
                id="session-hindsight-autoretain"
                value={hindsightAutoRetain}
                onChange={(v) => {
                  setHindsightAutoRetain(v);
                  markDirty();
                }}
                label="Auto Retain"
                hint="Retain new memories from the session automatically."
              />
              <TriSelect
                id="session-hindsight-turnsync"
                value={hindsightTurnSync}
                onChange={(v) => {
                  setHindsightTurnSync(v);
                  markDirty();
                }}
                label="Save After Every Turn"
                hint="On by default when the project has memory."
                effectiveDefault="On"
              />
            </div>
            <div className="sm:max-w-xs">
              <div>
                <label htmlFor="session-hindsight-tag" className={labelClass}>
                  Tag
                </label>
                <input
                  id="session-hindsight-tag"
                  type="text"
                  value={hindsightTag}
                  onChange={(e) => {
                    setHindsightTag(e.target.value);
                    markDirty();
                  }}
                  placeholder="Inherited from agent or project"
                  className={monoInputClass}
                />
              </div>
            </div>
          </div>
        ),
      },
    },
    {
      id: 'section-lifecycle',
      title: 'Lifecycle and Health',
      description: 'Suspension, timeouts and restarts.',
      render: () => (
        <Checkbox
          id="session-suspended"
          checked={suspended}
          onChange={(checked) => {
            setSuspended(checked);
            markDirty();
          }}
          label="Start Suspended"
        />
      ),
      advanced: {
        setCount: countSet(
          readinessPollSecs, hangTimeoutSecs, killGraceSecs, maxCrashes, crashWindowSecs,
          failedCooldownSecs,
        ),
        render: () => (
          <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
            <div>
              <label htmlFor="session-readiness-poll" className={labelClass}>
                Readiness Poll (s)
              </label>
              <input
                id="session-readiness-poll"
                type="number"
                min={1}
                value={readinessPollSecs}
                onChange={(e) => {
                  setReadinessPollSecs(e.target.value);
                  markDirty();
                }}
                className={inputClass}
              />
            </div>
            <div>
              <label htmlFor="session-hang-timeout" className={labelClass}>
                Hang Timeout (s)
              </label>
              <input
                id="session-hang-timeout"
                type="number"
                min={0}
                value={hangTimeoutSecs}
                onChange={(e) => {
                  setHangTimeoutSecs(e.target.value);
                  markDirty();
                }}
                className={inputClass}
              />
            </div>
            <div>
              <label htmlFor="session-kill-grace" className={labelClass}>
                Stop Grace (s)
              </label>
              <input
                id="session-kill-grace"
                type="number"
                min={1}
                value={killGraceSecs}
                onChange={(e) => {
                  setKillGraceSecs(e.target.value);
                  markDirty();
                }}
                className={inputClass}
              />
            </div>
            <div>
              <label htmlFor="session-max-crashes" className={labelClass}>
                Max Restarts
              </label>
              <input
                id="session-max-crashes"
                type="number"
                min={0}
                value={maxCrashes}
                onChange={(e) => {
                  setMaxCrashes(e.target.value);
                  markDirty();
                }}
                className={inputClass}
              />
            </div>
            <div>
              <label htmlFor="session-crash-window" className={labelClass}>
                Restart Window (s)
              </label>
              <input
                id="session-crash-window"
                type="number"
                min={1}
                value={crashWindowSecs}
                onChange={(e) => {
                  setCrashWindowSecs(e.target.value);
                  markDirty();
                }}
                className={inputClass}
              />
            </div>
            <div>
              <label htmlFor="session-failed-cooldown" className={labelClass}>
                Failure Cooldown (s)
              </label>
              <input
                id="session-failed-cooldown"
                type="number"
                min={1}
                value={failedCooldownSecs}
                onChange={(e) => {
                  setFailedCooldownSecs(e.target.value);
                  markDirty();
                }}
                className={inputClass}
              />
            </div>
          </div>
        ),
      },
    },
    {
      id: 'section-access',
      title: 'Access',
      description: 'Kubernetes roles and custom rules granted to this session.',
      render: () => (
        <AccessFormSection
          namespace={effectiveNamespace}
          value={access}
          onChange={(next) => {
            setAccess(next);
            markDirty();
          }}
          idPrefix="session-access"
        />
      ),
    },
  ];

  return (
    <>
    <FormShell
      kind="session"
      mode={mode}
      title={isEdit ? `Edit Session: ${initial?.name ?? ''}` : 'New Session'}
      subtitle={
        fixedAgent
          ? `Create an interactive session on agent ${fixedAgent}, which hosts sessions.`
          : 'Create an interactive session on an agent that hosts sessions.'
      }
      breadcrumbs={breadcrumbs}
      sections={sections}
      onSubmit={handleSubmit}
      onCancel={onCancel}
      submitLabel={isEdit ? 'Save Changes' : 'Create'}
      isSubmitting={isSubmitting}
      submitDisabled={!isOrchestrator}
      isDirty={isEdit ? changes.length > 0 : isDirty}
      changes={isEdit ? changes : undefined}
      validationSummary={validationSummary}
      formError={formError}
      compact={compact}
    />
    {accessConfirmDialog}
    </>
  );
}
