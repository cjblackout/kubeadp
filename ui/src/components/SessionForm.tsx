import React, { useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, {
  Agent,
  AgentSession,
  CreateAgentSessionRequest,
  engineDisplayName,
} from '../api/client';
import { useToast } from '../contexts/ToastContext';
import { useNamespace } from '../contexts/NamespaceContext';
import FormShell, { FormSectionConfig } from './FormShell';
import AccessFormSection, { useAccessConfirm } from './AccessFormSection';
import Checkbox from './Checkbox';
import ReferencePicker from './ReferencePicker';
import ListEditor from './ListEditor';
import ProjectPicker from './ProjectPicker';
import { BreadcrumbItem } from './Breadcrumbs';

const labelClass =
  'block text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider mb-1.5';
const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 bg-white shadow-sm text-sm text-stone-700 focus:outline-none focus:ring-2 focus:ring-primary-500/30 focus:border-primary-500 disabled:bg-stone-50 disabled:text-stone-400';
const monoInputClass = `${inputClass} font-mono`;
const errorInputClass =
  'block w-full px-3 py-2 rounded-lg border border-red-500 bg-white shadow-sm text-sm text-stone-700 focus:outline-none focus:ring-2 focus:ring-red-500/30 focus:border-red-500';

const DNS_NAME_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

export interface SessionFormProps {
  mode: 'create' | 'edit';
  /** When provided, the session is bound to this orchestrator agent and the Agent dropdown is hidden. */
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
  const [selectedAgent, setSelectedAgent] = useState(
    fixedAgent ?? initial?.agentName ?? initial?.spec?.agentRef ?? '',
  );
  const targetAgent = fixedAgent ?? selectedAgent;

  // Session fields
  const [name, setName] = useState(initial?.name ?? '');
  const [sandbox, setSandbox] = useState(initial?.spec?.sandbox ?? true);
  const [project, setProject] = useState(initial?.project ?? initial?.spec?.project ?? '');

  // Repository & Instructions
  const [repoURL, setRepoURL] = useState(initial?.spec?.repoURL ?? '');
  const [repoRef, setRepoRef] = useState(initial?.spec?.repoRef ?? '');
  const [instructionsName, setInstructionsName] = useState(initial?.spec?.instructionsName ?? '');
  const [instructionsKey, setInstructionsKey] = useState(initial?.spec?.instructionsKey ?? '');

  // Sandbox Grants
  const [grantsServiceAccount, setGrantsServiceAccount] = useState(
    initial?.spec?.grantsServiceAccount ?? false,
  );
  const [grantsROPaths, setGrantsROPaths] = useState<string[]>(initial?.spec?.grantsROPaths ?? []);
  const [grantsRWPaths, setGrantsRWPaths] = useState<string[]>(initial?.spec?.grantsRWPaths ?? []);
  const [grantsEnv, setGrantsEnv] = useState<string[]>(initial?.spec?.grantsEnv ?? []);

  // Hindsight
  const [hindsightBank, setHindsightBank] = useState(initial?.hindsightBank ?? '');

  // Lifecycle & Health
  const [readinessPollSecs, setReadinessPollSecs] = useState(
    initial?.spec?.readinessPollSecs != null ? String(initial.spec.readinessPollSecs) : '',
  );
  const [hangTimeoutSecs, setHangTimeoutSecs] = useState(
    initial?.spec?.hangTimeoutSecs != null ? String(initial.spec.hangTimeoutSecs) : '',
  );
  const [killGraceSecs, setKillGraceSecs] = useState(
    initial?.spec?.killGraceSecs != null ? String(initial.spec.killGraceSecs) : '',
  );
  const [maxCrashes, setMaxCrashes] = useState(
    initial?.spec?.maxCrashes != null ? String(initial.spec.maxCrashes) : '',
  );
  const [crashWindowSecs, setCrashWindowSecs] = useState(
    initial?.spec?.crashWindowSecs != null ? String(initial.spec.crashWindowSecs) : '',
  );
  const [failedCooldownSecs, setFailedCooldownSecs] = useState(
    initial?.spec?.failedCooldownSecs != null ? String(initial.spec.failedCooldownSecs) : '',
  );
  const [suspended, setSuspended] = useState(initial?.spec?.suspended ?? false);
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

  // Fetch orchestrator agents when the Agent dropdown is shown
  const { data: agentsData } = useQuery({
    queryKey: ['agents-for-session-create', effectiveNamespace],
    queryFn: () => api.listAgents(effectiveNamespace, { limit: 200 }),
    enabled: !fixedAgent && !!effectiveNamespace,
  });

  const orchestratorAgents = useMemo<Agent[]>(
    () => (agentsData?.agents ?? []).filter((a) => a.role === 'orchestrator'),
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

  const isOrchestrator = agentDetail ? agentDetail.role === 'orchestrator' : true;
  const agentEngine = agentDetail?.engine ?? initial?.engine;

  // Fetch existing sessions for uniqueness check if not provided by caller
  const { data: existingSessionsData } = useQuery({
    queryKey: ['agentsessions', effectiveNamespace, 'by-agent', targetAgent],
    queryFn: () => api.listAgentSessions(effectiveNamespace, { limit: 200 }),
    enabled: !propExistingNames && !!effectiveNamespace && !!targetAgent && !isEdit,
  });

  const existingNames = useMemo(() => {
    if (propExistingNames) return propExistingNames;
    return (existingSessionsData?.sessions ?? [])
      .filter((s) => s.agentName === targetAgent)
      .map((s) => s.name);
  }, [propExistingNames, existingSessionsData, targetAgent]);

  const fieldErrors = useMemo(() => {
    const errs: Record<string, string> = {};
    if (!fixedAgent && !targetAgent.trim()) {
      errs.agent = 'Orchestrator agent is required.';
    }
    if (!isOrchestrator) {
      errs.agent = 'Sessions can only be created on orchestrator agents.';
    }
    if (!isEdit) {
      if (!name.trim()) {
        errs.name = 'Session name is required.';
      } else if (!DNS_NAME_RE.test(name.trim())) {
        errs.name = 'Name must be lowercase alphanumeric and hyphens (DNS label).';
      } else if (existingNames.includes(name.trim())) {
        errs.name = `A session named "${name.trim()}" already exists on this agent.`;
      }
    }
    if (!project.trim()) {
      errs.project = 'Project is required.';
    }
    return errs;
  }, [fixedAgent, targetAgent, isOrchestrator, isEdit, name, existingNames, project]);

  const validationSummary = useMemo(
    () => (showValidation ? Object.values(fieldErrors) : []),
    [showValidation, fieldErrors],
  );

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

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    setFormError(null);
    if (Object.keys(fieldErrors).length > 0) {
      return;
    }

    const payload: CreateAgentSessionRequest = {
      name: name.trim(),
      agentName: targetAgent.trim(),
      project: project.trim(),
      sandbox,
      ...(repoURL.trim() ? { repoURL: repoURL.trim() } : {}),
      ...(repoRef.trim() ? { repoRef: repoRef.trim() } : {}),
      ...(instructionsName.trim() ? { instructionsName: instructionsName.trim() } : {}),
      ...(instructionsKey.trim() ? { instructionsKey: instructionsKey.trim() } : {}),
      ...((access.roles?.length ?? 0) > 0 || (access.rules?.length ?? 0) > 0 ? { access } : {}),
    };
    confirmAccess(access, effectiveNamespace, initial?.access, () => {
      createMutation.mutate(payload);
    });
  };

  const sections: FormSectionConfig[] = [
    {
      id: 'section-session',
      title: 'Session',
      description: 'Target orchestrator agent, session name, engine, and sandbox containment.',
      hasError: showValidation && (!!fieldErrors.name || !!fieldErrors.agent),
      render: () => (
        <div className="space-y-4">
          {!isOrchestrator && targetAgent && (
            <div
              role="alert"
              className="rounded-lg border border-amber-200 dark:border-amber-800 bg-amber-50 dark:bg-amber-900/20 px-3 py-2 text-xs text-amber-800 dark:text-amber-200"
            >
              Sessions are only supported on orchestrator agents.
            </div>
          )}

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            {!fixedAgent && (
              <div>
                <label htmlFor="session-agent" className={labelClass}>
                  Orchestrator Agent <span className="text-red-500">*</span>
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
                    placeholder="Select orchestrator agent..."
                    emptyHint={`No orchestrator agents in ${effectiveNamespace}. Create one first.`}
                    required
                  />
                )}
                {showValidation && fieldErrors.agent && (
                  <p className="mt-1 text-xs text-red-600 dark:text-red-400">{fieldErrors.agent}</p>
                )}
              </div>
            )}

            <div>
              <label htmlFor="session-name" className={labelClass}>
                Session Name {!isEdit && <span className="text-red-500">*</span>}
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
                className={showValidation && fieldErrors.name ? errorInputClass : monoInputClass}
              />
              {isEdit && (
                <p className="mt-1 text-xs text-stone-400">
                  Session name is immutable after creation.
                </p>
              )}
              {showValidation && fieldErrors.name && (
                <p className="mt-1 text-xs text-red-600 dark:text-red-400">{fieldErrors.name}</p>
              )}
            </div>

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
                Sessions always run the engine configured on their orchestrator agent.
              </p>
            </div>

            <div className="flex items-center pt-5">
              <Checkbox
                id="session-sandbox"
                checked={sandbox}
                onChange={(checked) => {
                  setSandbox(checked);
                  markDirty();
                }}
                label="Run in Sandbox"
              />
            </div>
          </div>
        </div>
      ),
    },
    {
      id: 'section-repo-instructions',
      title: 'Repository and Instructions',
      description: 'Optional Git repository clone and per-session instruction ConfigMap.',
      render: () => (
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
      ),
    },
    {
      id: 'section-grants',
      title: 'Sandbox Grants',
      description: 'Additional paths, environment variables, and tokens exposed inside the sandbox.',
      hidden: !sandbox,
      render: () => (
        <div className="space-y-4">
          <Checkbox
            id="session-grants-sa"
            checked={grantsServiceAccount}
            onChange={(checked) => {
              setGrantsServiceAccount(checked);
              markDirty();
            }}
            label="Expose Read-Only Service Account Token"
          />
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
      description: 'Optional Hindsight memory bank override for this session.',
      render: () => (
        <div>
          <label htmlFor="session-hindsight-bank" className={labelClass}>
            Hindsight Bank
          </label>
          <input
            id="session-hindsight-bank"
            type="text"
            value={hindsightBank}
            onChange={(e) => {
              setHindsightBank(e.target.value);
              markDirty();
            }}
            placeholder="Inherited from agent or project"
            className={monoInputClass}
          />
        </div>
      ),
    },
    {
      id: 'section-lifecycle',
      title: 'Lifecycle and Health',
      description: 'Supervisor polling, timeouts, restart thresholds, and suspension.',
      render: () => (
        <div className="space-y-4">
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
          <Checkbox
            id="session-suspended"
            checked={suspended}
            onChange={(checked) => {
              setSuspended(checked);
              markDirty();
            }}
            label="Start Suspended"
          />
        </div>
      ),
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
          ? `Create an interactive session on orchestrator agent ${fixedAgent}.`
          : 'Create an interactive session on an orchestrator agent.'
      }
      breadcrumbs={breadcrumbs}
      sections={sections}
      onSubmit={handleSubmit}
      onCancel={onCancel}
      submitLabel={isEdit ? 'Save Changes' : 'Create Session'}
      isSubmitting={createMutation.isPending}
      submitDisabled={!isOrchestrator}
      isDirty={isDirty}
      validationSummary={validationSummary}
      formError={formError}
      compact={compact}
    />
    {accessConfirmDialog}
    </>
  );
}
