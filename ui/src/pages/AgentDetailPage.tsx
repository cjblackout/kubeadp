import React, { useState, useRef, useEffect, useCallback } from 'react';
import { useParams, Link, useNavigate, useLocation, useSearchParams } from 'react-router-dom';
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import api, { ShareTokenResponse, Agent, Team, engineDisplayName } from '../api/client';
import { useToast } from '../contexts/ToastContext';
import Labels from '../components/Labels';
import AgentStatusBadge from '../components/AgentStatusBadge';
import ConditionsSection from '../components/ConditionsSection';
import CopyButton from '../components/CopyButton';
import ConfirmDialog from '../components/ConfirmDialog';
import Breadcrumbs from '../components/Breadcrumbs';
import { ErrorState } from '../components/ErrorState';
import RawButton from '../components/RawButton';
import { EditIconButton } from '../components/EditIconButton';
import { LogView } from '../components/LogView';
import TerminalPanel from '../components/TerminalPanel';
import { AgentWorkerTabs } from '../components/AgentWorkerTabs';
import { EnforcementBadge } from '../components/QuotaPanel';
import { DetailSkeleton } from '../components/Skeleton';
import SessionDrawer from '../components/SessionDrawer';
import AgentTemplateCard from '../components/AgentTemplateCard';
import MessagingCard from '../components/messaging/MessagingCard';
import AgentPodLogsViewer from '../components/AgentPodLogsViewer';
import AccessTab from '../components/AccessTab';
import MultiSelect from '../components/MultiSelect';
import ListEditor from '../components/ListEditor';

type TabId = 'overview' | 'logs' | 'sessions' | 'models' | 'quota' | 'projects' | 'jobs' | 'auth' | 'maintenance' | 'terminal' | 'share' | 'access';

function conditionLabel(condition: { type: string; status: string; reason?: string; message?: string }): string | undefined {
  switch (condition.type) {
    case 'InstructionsLoaded': {
      if (condition.status === 'True') {
        return 'Global instructions: loaded';
      }
      if (condition.reason === 'NotConfigured') {
        return 'Global instructions: not configured';
      }
      if (condition.reason === 'Missing') {
        return 'Global instructions: configured but unreadable';
      }
      return 'Global instructions';
    }
    case 'MountsVisible': {
      if (condition.status === 'True') {
        return 'Mounted files and env vars: visible to jobs';
      }
      if (condition.reason === 'Invisible') {
        return 'Mounted files or env vars hidden from jobs';
      }
      return 'Mounted files and env vars';
    }
    case 'SandboxReady':
      return condition.status === 'True' ? 'Sandbox: ready' : 'Sandbox: cannot start';
    default:
      return condition.type;
  }
}

// formatBytes renders a byte count as a human-readable size (B, KiB, MiB, GiB, TiB).
function formatBytes(bytes: number | undefined): string {
  if (bytes === undefined || bytes === null) return '-';
  if (bytes < 1024) return `${bytes} B`;
  const units = ['KiB', 'MiB', 'GiB', 'TiB'];
  let value = bytes;
  let i = -1;
  while (value >= 1024 && i < units.length - 1) {
    value /= 1024;
    i += 1;
  }
  return `${value.toFixed(1)} ${units[i]}`;
}

function SuspendResumeButton({ namespace, name, suspended, onSuccess }: { namespace: string; name: string; suspended: boolean; onSuccess: () => void }) {
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [optimisticSuspended, setOptimisticSuspended] = useState<boolean | null>(null);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const displaySuspended = optimisticSuspended !== null ? optimisticSuspended : suspended;

  useEffect(() => {
    return () => {
      if (timerRef.current) clearTimeout(timerRef.current);
    };
  }, []);

  const handleClick = async () => {
    if (timerRef.current) clearTimeout(timerRef.current);
    setLoading(true);
    setError('');
    const newState = !displaySuspended;
    try {
      if (displaySuspended) {
        await api.resumeAgent(namespace, name);
      } else {
        await api.suspendAgent(namespace, name);
      }
      setOptimisticSuspended(newState);
      timerRef.current = setTimeout(() => {
        onSuccess();
        setOptimisticSuspended(null);
        setLoading(false);
      }, 1500);
    } catch (err: unknown) {
      setOptimisticSuspended(null);
      setLoading(false);
      const isConflict = err instanceof Error && (err.message.includes('409') || err.message.includes('running jobs'));
      setError(isConflict ? 'Cannot suspend: agent has running jobs' : (newState ? 'Failed to suspend' : 'Failed to resume'));
      setTimeout(() => setError(''), 5000);
    }
  };
  return (
    <div className="flex items-center gap-2">
      <button
        onClick={handleClick}
        disabled={loading}
        className={`px-3 py-1.5 rounded-lg text-xs font-medium transition-colors ${
          displaySuspended
            ? 'bg-emerald-600 text-white hover:bg-emerald-700'
            : 'bg-amber-600 text-white hover:bg-amber-700'
        } disabled:opacity-50`}
      >
        {loading ? '...' : displaySuspended ? 'Resume' : 'Suspend'}
      </button>
      {error && <span className="text-xs text-red-500">{error}</span>}
    </div>
  );
}

function ServerConnectCommands({ namespace, agentName }: { namespace: string; agentName: string }) {
  const kocCmd = `kubeadp-cli agent attach ${agentName} -n ${namespace}`;

  return (
    <div>
      <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-3">Quick Connect</h3>
      <div className="space-y-3">
        <div>
          <p className="text-xs text-stone-500 mb-1.5">
            Attach from a terminal:
          </p>
          <div className="always-dark flex items-center gap-2 bg-stone-900 rounded-lg px-4 py-2.5 border border-stone-700">
            <code className="text-xs text-emerald-400 font-mono flex-1">{kocCmd}</code>
            <CopyButton text={kocCmd} />
          </div>
        </div>
      </div>
    </div>
  );
}

// Validate a comma-separated list of CIDR/IP entries.
// Returns null if valid, or an error string if invalid.
function validateAllowedIPs(input: string): string | null {
  if (!input.trim()) return null;
  const entries = input.split(',').map(s => s.trim()).filter(Boolean);
  for (const entry of entries) {
    // Match IPv4 with optional CIDR prefix
    if (!/^\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}(\/\d{1,2})?$/.test(entry)) {
      return `Invalid format: "${entry}". Expected IPv4 or CIDR (e.g. 10.0.0.0/8)`;
    }
    // Validate each octet
    const ipPart = entry.split('/')[0];
    const octets = ipPart.split('.').map(Number);
    if (octets.some(o => o < 0 || o > 255)) {
      return `Invalid IP: "${entry}". Each octet must be 0-255`;
    }
    // Validate CIDR prefix length
    if (entry.includes('/')) {
      const prefix = Number(entry.split('/')[1]);
      if (prefix < 0 || prefix > 32) {
        return `Invalid CIDR prefix: "${entry}". Must be 0-32`;
      }
    }
  }
  return null;
}

function ShareLinkSection({ namespace, name, shareStatus }: {
  namespace: string;
  name: string;
  shareStatus?: { enabled: boolean; active: boolean; expiresAt?: string; allowedIPs?: string[] };
}) {
  const { addToast } = useToast();
  const queryClient = useQueryClient();
  const [loading, setLoading] = useState(false);
  const [showConfig, setShowConfig] = useState(false);
  const [expiresIn, setExpiresIn] = useState('');
  const [allowedIPs, setAllowedIPs] = useState<string[]>(shareStatus?.allowedIPs ?? []);
  const [ipError, setIpError] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);
  const [disableShareOpen, setDisableShareOpen] = useState(false);

  const enabled = shareStatus?.enabled || false;

  const { data: shareToken, refetch: refetchToken } = useQuery({
    queryKey: ['agentShare', namespace, name],
    queryFn: () => api.getAgentShare(namespace, name),
    enabled: enabled,
    // The controller provisions the token asynchronously: poll until it is active.
    refetchInterval: (query) => (query.state.data?.active ? false : 3000),
  });

  const invalidate = useCallback(() => {
    queryClient.invalidateQueries({ queryKey: ['agent', namespace, name] });
    queryClient.invalidateQueries({ queryKey: ['agentShare', namespace, name] });
  }, [queryClient, namespace, name]);

  const handleToggle = async () => {
    if (enabled) {
      // Disabling deletes the token, and the old link cannot be restored, so
      // require an explicit confirmation first.
      setDisableShareOpen(true);
      return;
    }
    const err = validateAllowedIPs(allowedIPs.join(', '));
    if (err) { setIpError(err); return; }
    setLoading(true);
    try {
      await api.updateAgentShare(namespace, name, {
        enabled: true,
        expiresIn: expiresIn || undefined,
        allowedIPs: allowedIPs.length > 0 ? allowedIPs : undefined,
      });
      addToast('Share link enabled', 'success');
      setTimeout(() => { invalidate(); setLoading(false); }, 1500);
    } catch (err) {
      addToast(`Failed: ${(err as Error).message}`, 'error');
      setLoading(false);
    }
  };

  const handleDisableShare = async () => {
    setLoading(true);
    try {
      await api.deleteAgentShare(namespace, name);
      addToast('Share link disabled', 'success');
      setDisableShareOpen(false);
      setTimeout(() => { invalidate(); setLoading(false); }, 1500);
    } catch (err) {
      addToast(`Failed: ${(err as Error).message}`, 'error');
      setLoading(false);
    }
  };

  const handleUpdateConfig = async () => {
    const err = validateAllowedIPs(allowedIPs.join(', '));
    if (err) { setIpError(err); return; }
    setLoading(true);
    try {
      await api.updateAgentShare(namespace, name, {
        enabled: true,
        expiresIn: expiresIn || undefined,
        allowedIPs: allowedIPs.length > 0 ? allowedIPs : undefined,
      });
      addToast('Share config updated', 'success');
      setTimeout(() => { invalidate(); setLoading(false); setShowConfig(false); }, 1500);
    } catch (err) {
      addToast(`Failed: ${(err as Error).message}`, 'error');
      setLoading(false);
    }
  };

  const handleAllowedIPsChange = (values: string[]) => {
    setAllowedIPs(values);
    if (ipError) setIpError(null);
  };

  const shareUrl = shareToken?.path ? `${window.location.origin}${shareToken.path}` : '';

  const handleCopy = () => {
    if (shareUrl) {
      navigator.clipboard.writeText(shareUrl);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    }
  };

  return (
    <div>
      <div className="flex items-center justify-between gap-3 mb-3">
        <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider">Share Link</h3>
        <button
          onClick={handleToggle}
          disabled={loading}
          className={`relative inline-flex h-5 w-9 items-center rounded-full transition-colors ${
            enabled ? 'bg-emerald-500' : 'bg-stone-300'
          } disabled:opacity-50`}
        >
          <span className={`inline-block h-3.5 w-3.5 transform rounded-full bg-white transition-transform ${
            enabled ? 'translate-x-[18px]' : 'translate-x-[3px]'
          }`} />
        </button>
      </div>

      {!enabled ? (
        <div className="bg-stone-50 rounded-lg p-4 border border-stone-100">
          <p className="text-xs text-stone-500">
            Enable to generate a shareable URL. Anyone with the link can access this agent's terminal without Kubernetes credentials.
          </p>
          <div className="mt-3 space-y-2">
            <div>
              <label className="text-xs text-stone-500">Expires in</label>
              <input
                type="text"
                value={expiresIn}
                onChange={e => setExpiresIn(e.target.value)}
                placeholder="e.g., 24h, 168h (empty = no expiry)"
                className="mt-0.5 w-full px-2.5 py-1.5 text-xs border border-stone-200 rounded-md bg-white"
              />
            </div>
            <div>
              <label className="text-xs text-stone-500">Allowed IPs (CIDR)</label>
              <div className="mt-1">
                <ListEditor
                  values={allowedIPs}
                  onChange={handleAllowedIPsChange}
                  placeholder="e.g., 10.0.0.0/8"
                  addLabel="Add CIDR"
                  emptyText="All IPs allowed"
                  mono
                  validate={(v) => validateAllowedIPs(v)}
                  aria-label="Allowed IPs (CIDR)"
                />
              </div>
              {ipError && <p className="mt-1 text-[11px] text-red-500">{ipError}</p>}
            </div>
          </div>
        </div>
      ) : (
        <div className="space-y-3">
          <div className="bg-emerald-50 rounded-lg p-4 border border-emerald-200">
            <div className="flex items-center gap-2 mb-2">
              <span className={`w-2 h-2 rounded-full ${shareToken?.active ? 'bg-emerald-500' : 'bg-amber-500'}`} />
              <span className="text-xs font-medium text-emerald-800">
                {shareToken?.active ? 'Active' : 'Provisioning link…'}
              </span>
            </div>
            <div className="flex items-center gap-3 text-[11px] text-stone-500 mb-2">
              <span>
                {shareStatus?.expiresAt
                  ? `Expires: ${new Date(shareStatus.expiresAt).toLocaleString()}`
                  : 'No expiration'}
              </span>
              <span className="text-stone-300 dark:text-stone-400">|</span>
              <span>
                {shareStatus?.allowedIPs && shareStatus.allowedIPs.length > 0
                  ? `IPs: ${shareStatus.allowedIPs.join(', ')}`
                  : 'All IPs allowed'}
              </span>
            </div>
            {shareUrl && (
              <div className="always-dark flex items-center gap-2 bg-stone-900 rounded-lg px-3 py-2 border border-stone-700">
                <code className="text-xs text-emerald-400 font-mono flex-1 truncate">{shareUrl}</code>
                <button
                  onClick={handleCopy}
                  className="shrink-0 p-1 rounded hover:bg-white/10 transition-colors"
                  title="Copy share URL"
                >
                  {copied ? (
                    <svg className="w-3.5 h-3.5 text-emerald-400" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                      <polyline points="20 6 9 17 4 12" />
                    </svg>
                  ) : (
                    <svg className="w-3.5 h-3.5 text-stone-400 hover:text-stone-200" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                      <rect x="9" y="9" width="13" height="13" rx="2" ry="2" />
                      <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
                    </svg>
                  )}
                </button>
                <a
                  href={shareUrl}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="shrink-0 p-1 rounded hover:bg-white/10 transition-colors"
                  title="Open in new tab"
                >
                  <svg className="w-3.5 h-3.5 text-stone-400 hover:text-stone-200" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                    <path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6" />
                    <polyline points="15 3 21 3 21 9" />
                    <line x1="10" y1="14" x2="21" y2="3" />
                  </svg>
                </a>
              </div>
            )}
          </div>

          <button
            onClick={() => setShowConfig(!showConfig)}
            className="text-xs text-stone-500 hover:text-stone-700 flex items-center gap-1"
          >
            <svg className={`w-3 h-3 transition-transform ${showConfig ? 'rotate-90' : ''}`} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
              <path d="M9 5l7 7-7 7" />
            </svg>
            Configure
          </button>

          {showConfig && (
            <div className="bg-stone-50 rounded-lg p-4 border border-stone-100 space-y-3">
              <div>
                <label className="text-xs text-stone-500">New expiry (from now)</label>
                <input
                  type="text"
                  value={expiresIn}
                  onChange={e => setExpiresIn(e.target.value)}
                  placeholder="e.g., 24h, 168h (empty = keep current)"
                  className="mt-0.5 w-full px-2.5 py-1.5 text-xs border border-stone-200 rounded-md bg-white"
                />
              </div>
              <div>
                <label className="text-xs text-stone-500">Allowed IPs (CIDR)</label>
                <div className="mt-1">
                  <ListEditor
                    values={allowedIPs}
                    onChange={handleAllowedIPsChange}
                    placeholder="e.g., 10.0.0.0/8"
                    addLabel="Add CIDR"
                    emptyText="All IPs allowed"
                    mono
                    validate={(v) => validateAllowedIPs(v)}
                    aria-label="Allowed IPs (CIDR)"
                  />
                </div>
                {ipError && <p className="mt-1 text-[11px] text-red-500">{ipError}</p>}
              </div>
              <button
                onClick={handleUpdateConfig}
                disabled={loading || !!ipError}
                className="px-3 py-1.5 text-xs font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-50"
              >
                {loading ? 'Saving...' : 'Save Changes'}
              </button>
            </div>
          )}
        </div>
      )}

      <ConfirmDialog
        open={disableShareOpen}
        title="Disable Share Link"
        variant="danger"
        confirmLabel="Disable Share Link"
        busy={loading}
        onConfirm={handleDisableShare}
        onCancel={() => setDisableShareOpen(false)}
        message={`This stops the share link of agent "${name}" in "${namespace}" immediately. The current shared URL stops working and cannot be restored.`}
      />
    </div>
  );
}

const TABS: { id: TabId; label: string; icon: React.ReactNode }[] = [
  {
    id: 'overview',
    label: 'Overview',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <rect x="3" y="3" width="7" height="7" rx="1" />
        <rect x="14" y="3" width="7" height="7" rx="1" />
        <rect x="3" y="14" width="7" height="7" rx="1" />
        <rect x="14" y="14" width="7" height="7" rx="1" />
      </svg>
    ),
  },
  {
    id: 'logs',
    label: 'Logs',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" />
        <polyline points="14 2 14 8 20 8" />
        <line x1="16" y1="13" x2="8" y2="13" />
        <line x1="16" y1="17" x2="8" y2="17" />
      </svg>
    ),
  },
  {
    id: 'models',
    label: 'Models',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <rect x="4" y="4" width="16" height="16" rx="2" />
        <rect x="9" y="9" width="6" height="6" />
        <path d="M9 2v2M15 2v2M9 20v2M15 20v2M2 9h2M2 15h2M20 9h2M20 15h2" />
      </svg>
    ),
  },
  {
    id: 'quota',
    label: 'Quota',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <circle cx="12" cy="12" r="10" />
        <polyline points="12 6 12 12 16 14" />
      </svg>
    ),
  },
  {
    id: 'projects',
    label: 'Projects',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z" />
      </svg>
    ),
  },
  {
    id: 'sessions',
    label: 'Orchestrator Sessions',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <rect x="2" y="3" width="20" height="14" rx="2" ry="2" />
        <line x1="8" y1="21" x2="16" y2="21" />
        <line x1="12" y1="17" x2="12" y2="21" />
      </svg>
    ),
  },
  {
    id: 'jobs',
    label: 'Jobs',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" />
        <polyline points="14 2 14 8 20 8" />
        <line x1="16" y1="13" x2="8" y2="13" />
        <line x1="16" y1="17" x2="8" y2="17" />
        <polyline points="10 9 9 9 8 9" />
      </svg>
    ),
  },
  {
    id: 'auth',
    label: 'Auth',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <rect x="3" y="11" width="18" height="11" rx="2" ry="2" />
        <path d="M7 11V7a5 5 0 0 1 10 0v4" />
      </svg>
    ),
  },
  {
    id: 'maintenance',
    label: 'Maintenance',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <path d="M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76z" />
      </svg>
    ),
  },
  {
    id: 'terminal',
    label: 'Terminal',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <polyline points="4 17 10 11 4 5" />
        <line x1="12" y1="19" x2="20" y2="19" />
      </svg>
    ),
  },
  {
    id: 'share',
    label: 'Share',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71" />
        <path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71" />
      </svg>
    ),
  },
  {
    id: 'access',
    label: 'Access',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z" />
      </svg>
    ),
  },
];

// TeamPanel shows the team (peer group) an agent belongs to: the group name,
// the shared Secret, the other members with their role and readiness, and a
// short explanation of how agents join and leave a team.
function TeamPanel({ agent }: { agent: Agent }) {
  const { data, isLoading } = useQuery({
    queryKey: ['teams', agent.namespace],
    queryFn: () => api.listTeams(agent.namespace, { limit: 100 }),
  });

  const team: Team | undefined = data?.teams.find((t) => t.members.some((m) => m.name === agent.name));
  if (!team) return null;

  return (
    <div className="rounded-lg border border-stone-200 p-4">
      <div className="flex items-center justify-between mb-2">
        <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider">Team</h3>
        <Link
          to={`/teams/${agent.namespace}/${team.group}`}
          className="text-xs text-primary-600 hover:text-primary-700 hover:underline focus:outline-none focus:ring-2 focus:ring-primary-500 rounded"
        >
          View team
        </Link>
      </div>
      {isLoading ? (
        <p className="text-sm text-stone-400">Loading team…</p>
      ) : (
        <div className="space-y-3">
          <div>
            <dt className="text-xs text-stone-400">Team</dt>
            <dd className="mt-0.5 text-sm text-stone-700 font-mono">{team.group}</dd>
          </div>
          <ul className="space-y-1">
            {team.members.map((m) => (
              <li key={m.name} className="flex items-center gap-2 text-sm">
                <span
                  className={`inline-block w-2 h-2 rounded-full ${m.ready ? 'bg-emerald-500' : 'bg-stone-300'}`}
                  title={m.ready ? 'Ready' : 'Not ready'}
                />
                <Link
                  to={`/agents/${agent.namespace}/${m.name}`}
                  className="font-medium text-stone-800 hover:text-primary-600 focus:outline-none focus:ring-2 focus:ring-primary-500 rounded"
                >
                  {m.name}
                </Link>
                <span
                  className={`px-1.5 py-0.5 rounded text-[11px] font-semibold ${
                    m.role === 'orchestrator' ? 'bg-indigo-100 text-indigo-700' : 'bg-stone-100 text-stone-600'
                  }`}
                >
                  {m.role}
                </span>
                <span className="text-xs text-stone-400">{m.ready ? 'ready' : 'not ready'}</span>
              </li>
            ))}
          </ul>
          <p className="text-xs text-stone-500 leading-relaxed">
            Agents with the same team name can collaborate and share jobs.
          </p>
        </div>
      )}
    </div>
  );
}

function AgentDetailPage() {
  const { namespace, name } = useParams<{ namespace: string; name: string }>();
  const navigate = useNavigate();
  const location = useLocation();
  const { addToast } = useToast();
  const [showDeleteDialog, setShowDeleteDialog] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [showUpdateDialog, setShowUpdateDialog] = useState(false);

  // Determine initial tab from URL hash
  const hashTab = location.hash.replace('#', '') as TabId;
  const validTabs: TabId[] = ['overview', 'logs', 'sessions', 'models', 'quota', 'projects', 'jobs', 'auth', 'maintenance', 'terminal', 'share'];
  const initialTab: TabId = validTabs.includes(hashTab) ? hashTab : 'overview';
  const [activeTab, setActiveTab] = useState<TabId>(initialTab);

  const handleTabChange = (tab: TabId) => {
    setActiveTab(tab);
    // Update URL hash without creating a new history entry
    window.history.replaceState(null, '', `${location.pathname}#${tab}`);
  };

  const { data: agent, isLoading, error, refetch } = useQuery({
    queryKey: ['agent', namespace, name],
    queryFn: () => api.getAgent(namespace!, name!),
    enabled: !!namespace && !!name,
    refetchInterval: (query) => {
      const a = query.state.data;
      // Poll every 3s while agent is in a transitional state (starting/stopping)
      if (a && !a.serverStatus?.suspended && !a.serverStatus?.ready) return 3000;
      return false;
    },
  });

  const [searchParams] = useSearchParams();
  const initialSession = searchParams.get('session');
  const [createSignal, setCreateSignal] = useState(0);

  // A ?session=X in the URL expands that session on the Sessions tab;
  // ?create=1 opens the "new session" form there.
  useEffect(() => {
    const wantsSession = searchParams.get('session');
    const wantsCreate = searchParams.get('create');
    if (wantsSession || wantsCreate) {
      setActiveTab('sessions');
      if (wantsCreate) setCreateSignal((n) => n + 1);
      window.history.replaceState(null, '', location.pathname);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  if (isLoading) {
    return <DetailSkeleton />;
  }

  if (!agent) {
    return (
      <ErrorState
        error={error}
        resource="Agent"
        notFoundDetail={`The agent "${name}" in namespace "${namespace}" does not exist.`}
        breadcrumbs={[{ label: 'Agents', to: '/agents' }, { label: name || '' }]}
        backTo="/agents"
        backLabel="Agents"
        onRetry={() => refetch()}
      />
    );
  }

  const terminalReady = !!(agent.serverStatus && agent.serverStatus.ready);
  const updatePending = (agent.conditions ?? []).find(
    (c) => c.type === 'UpdatePending' && c.status === 'True'
  );
  const hasCredentials = agent.credentials && agent.credentials.length > 0;
  const hasSkills = agent.skills && agent.skills.length > 0;
  const hasPlugins = agent.plugins && agent.plugins.length > 0;
  const hasConfig = agent.config && Object.keys(agent.config).length > 0;
  const hasContexts = agent.contexts && agent.contexts.length > 0;


  return (
    <div className="animate-fade-in">
      <Breadcrumbs items={[
        { label: 'Agents', to: '/agents' },
        { label: namespace!, isNamespace: true },
        { label: name! },
      ]} />

      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
        {/* Header */}
        <div className="px-6 py-5 border-b border-stone-100">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-[60%] sm:min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
                <h2 className="font-display text-xl font-bold text-stone-900">{agent.name}</h2>
                <span className="text-xs px-2 py-0.5 rounded bg-stone-100 text-stone-800 font-mono font-medium border border-stone-200">
                  {engineDisplayName(agent.engine || 'opencode')}
                  {agent.engineSource === 'default' && (
                    <span className="text-stone-500 ml-1">(default)</span>
                  )}
                </span>
                <AgentStatusBadge
                  suspended={agent.serverStatus?.suspended}
                  ready={agent.serverStatus?.ready}
                />
              </div>
              {(() => {
                const blockingConditions = (agent.conditions ?? []).filter(
                  (c) =>
                    c.status === 'False' &&
                    ['TeamValid', 'ConfigValid', 'SandboxReady'].includes(c.type)
                );
                if (blockingConditions.length === 0) return null;
                return (
                  <div
                    role="alert"
                    data-testid="agent-blocking-conditions"
                    className="mt-2 space-y-1"
                  >
                    {blockingConditions.map((c) => (
                      <div
                        key={c.type}
                        className="inline-flex flex-wrap items-center gap-1.5 px-2.5 py-1 rounded-md bg-red-50 dark:bg-red-950/40 border border-red-200 dark:border-red-800 text-xs text-red-700 dark:text-red-300"
                      >
                        <span className="font-semibold">{c.type}</span>
                        {c.reason && <span className="font-mono text-[11px] opacity-80">({c.reason})</span>}
                        {c.message && <span>— {c.message}</span>}
                      </div>
                    ))}
                  </div>
                );
              })()}
              {updatePending && (
                <div
                  role="status"
                  data-testid="agent-update-pending"
                  className="mt-2 inline-flex flex-wrap items-center gap-2 px-2.5 py-1 rounded-md bg-amber-50 dark:bg-amber-950/40 border border-amber-200 dark:border-amber-800 text-xs text-amber-700 dark:text-amber-300"
                >
                  <span>{updatePending.message}</span>
                  <button
                    type="button"
                    onClick={() => setShowUpdateDialog(true)}
                    className="px-2 py-0.5 rounded font-medium border border-amber-300 dark:border-amber-700 hover:bg-amber-100 dark:hover:bg-amber-900/60 transition-colors"
                  >
                    Update Now
                  </button>
                </div>
              )}
              <p className="text-xs text-stone-400 mt-0.5 font-mono">{agent.namespace}</p>
              {agent.profile && (
                <p className="mt-2 text-sm text-stone-500 leading-relaxed">{agent.profile}</p>
              )}
            </div>
            <div className="flex flex-wrap items-center gap-2 w-full sm:w-auto sm:shrink-0">
              {agent.serverStatus && (
                <SuspendResumeButton
                  namespace={agent.namespace}
                  name={agent.name}
                  suspended={agent.serverStatus.suspended}
                  onSuccess={() => refetch()}
                />
              )}
              {agent.role === 'orchestrator' ? (
                <button
                  type="button"
                  onClick={() => {
                    setActiveTab('sessions');
                    setCreateSignal((n) => n + 1);
                  }}
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium text-primary-700 bg-primary-50 border border-primary-200 rounded-lg hover:bg-primary-100 transition-colors"
                >
                  New Session
                </button>
              ) : (
                <Link
                  to={`/jobs/create?agent=${agent.namespace}/${agent.name}`}
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 transition-colors"
                >
                  <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
                    <path d="M12 5v14M5 12h14" strokeLinecap="round" />
                  </svg>
                  Create Job
                </Link>
              )}
              <button
                onClick={() => setShowDeleteDialog(true)}
                className="px-3 py-1.5 rounded-lg text-xs font-medium text-red-600 bg-red-50 border border-red-200 hover:bg-red-100 transition-colors"
              >
                Delete
              </button>
              <RawButton
                queryKey={['agent', namespace!, name!]}
                loadYaml={() => api.getAgentYaml(namespace!, name!)}
                resource="Agent"
                subtitle={`${namespace}/${name}`}
              />
              <EditIconButton to={`/agents/${agent.namespace}/${agent.name}/edit`} />
            </div>
          </div>
        </div>

        {/* Tab Bar */}
        <div className="tabbar">
          <nav className="tabbar-nav" aria-label="Tabs">
            {TABS.filter((tab) => {
            const isOrchestrator = agent.role === 'orchestrator';
            if (tab.id === 'jobs' && isOrchestrator) return false;
            if (tab.id === 'sessions' && !isOrchestrator) return false;
            return true;
          }).map((tab) => {
              const isActive = activeTab === tab.id;
              // Hide terminal tab if server not ready or dashboard terminal is disabled
              if (tab.id === 'terminal' && (!terminalReady || agent.webTerminal?.enabled === false)) return null;
              // Hide share tab if server not available
              if (tab.id === 'share' && !agent.serverStatus) return null;
              return (
                <button
                  key={tab.id}
                  onClick={() => handleTabChange(tab.id)}
                  className={`tab ${
                    isActive
                      ? 'tab-active'
                      : 'tab-idle'
                  }`}
                >
                  <span className={isActive ? 'text-primary-600' : 'text-stone-400'}>{tab.icon}</span>
                  {tab.label}
                  {tab.id === 'share' && agent.share?.enabled && (
                    <span className={`w-1.5 h-1.5 rounded-full ${
                      isActive ? 'bg-emerald-500' : 'bg-emerald-400'
                    }`} />
                  )}
                </button>
              );
            })}
          </nav>
        </div>

        {/* Tab Content */}
        {activeTab === 'overview' && (
          <div className="px-6 py-5 space-y-6">
            {/* Labels */}
            {agent.labels && Object.keys(agent.labels).length > 0 && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-3">Labels</h3>
                <Labels labels={agent.labels} />
              </div>
            )}

            {/* Team */}
            {agent.teamRef?.name && (
              <TeamPanel agent={agent} />
            )}

            {/* Projects */}
            <AgentProjectsPanel agent={agent} />

            <MessagingCard namespace={agent.namespace} agent={agent.name} team={agent.teamRef?.name} />

            <AgentTemplateCard agent={agent} />

            {/* Storage */}
            {(() => {
              const persistence = agent.persistence;
              const storage = agent.workerStatus?.storage;
              const volumes = [
                {
                  label: 'Sessions',
                  pvc: `${agent.name}-server-sessions`,
                  size: persistence?.sessions?.size || '1Gi',
                  storageClassName: persistence?.sessions?.storageClassName,
                  usedBytes: storage?.sessions?.usedBytes,
                  requestedBytes: storage?.sessions?.requestedBytes,
                },
                {
                  label: 'Workspace',
                  pvc: `${agent.name}-server-workspace`,
                  size: persistence?.workspace?.size || '10Gi',
                  storageClassName: persistence?.workspace?.storageClassName,
                  usedBytes: storage?.workspace?.usedBytes,
                  requestedBytes: storage?.workspace?.requestedBytes,
                },
              ];
              return (
                <div>
                  <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-4">Storage</h3>
                  {volumes.length > 0 ? (
                    <div className="space-y-2">
                      {volumes.map((vol) => (
                        <div key={vol.label} className="bg-stone-50 rounded-lg p-3 border border-stone-100">
                          <div className="flex items-center justify-between gap-3">
                            <span className="text-sm font-medium text-stone-800">{vol.label}</span>
                            <span className="text-xs text-stone-500 font-mono">{vol.size}</span>
                          </div>
                          {vol.usedBytes !== undefined && (
                            <p className="text-xs text-stone-700 mt-1.5 font-mono">
                              <span className="text-stone-400 not-italic">Used</span> {formatBytes(vol.usedBytes)}
                              {vol.requestedBytes !== undefined && (
                                <>
                                  {' '}
                                  <span className="text-stone-400">· Requested</span> {formatBytes(vol.requestedBytes)}
                                </>
                              )}
                            </p>
                          )}
                          <p className="text-xs text-stone-500 mt-1 font-mono break-all">
                            PVC {vol.pvc}
                            {vol.storageClassName ? ` · storageClass ${vol.storageClassName}` : ' · default storage class'}
                          </p>
                        </div>
                      ))}
                    </div>
                  ) : (
                    <div className="bg-stone-50 rounded-lg p-3 border border-stone-100 text-xs text-stone-600">
                      Default storage volumes are provisioned automatically for this Agent.
                      files are lost when the server Pod restarts.
                    </div>
                  )}
                </div>
              );
            })()}

            {/* Runtime */}
            {agent.workspaceDir && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-4">Runtime</h3>
                <div className="grid grid-cols-2 gap-x-6 gap-y-4">
                  {agent.workspaceDir && (
                    <div>
                      <dt className="text-xs text-stone-400">Workspace Directory</dt>
                      <dd className="mt-1 text-sm text-stone-700 font-mono">{agent.workspaceDir}</dd>
                    </div>
                  )}
                  {agent.worker && Object.keys(agent.worker).length > 0 && (
                    <div className="col-span-2">
                      <dt className="text-xs text-stone-400">Worker Settings</dt>
                      <dd className="mt-1 text-xs text-stone-700 font-mono bg-stone-50 px-3 py-2 rounded-lg border border-stone-100 whitespace-pre-wrap">
                        {JSON.stringify(agent.worker, null, 2)}
                      </dd>
                    </div>
                  )}
                </div>
              </div>
            )}

            {/* Job Management */}
            {(agent.maxConcurrentJobs || agent.quota || agent.quotaStatus || agent.standby) && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-4">Job Management</h3>
                <div className="grid grid-cols-2 gap-x-6 gap-y-4">
                  {agent.maxConcurrentJobs && (
                    <div>
                      <dt className="text-xs text-stone-400">Max Concurrent Jobs</dt>
                      <dd className="mt-1 text-sm text-stone-700 font-mono">{agent.maxConcurrentJobs}</dd>
                    </div>
                  )}
                  {agent.quota && (
                    <div>
                      <dt className="text-xs text-stone-400">Quota</dt>
                      <dd className="mt-1 text-sm text-stone-700">
                        Max <span className="font-mono font-medium text-stone-800">{agent.quota.maxJobStarts}</span> starts per{' '}
                        <span className="font-mono font-medium text-stone-800">{agent.quota.windowSeconds}</span>s
                      </dd>
                    </div>
                  )}
                  {agent.quotaStatus && agent.quotaStatus.enforcement && (
                    <div>
                      <dt className="text-xs text-stone-400">Provider Quota</dt>
                      <dd className="mt-1 flex items-center gap-2 text-sm text-stone-700">
                        <EnforcementBadge mode={agent.quotaStatus.enforcement} />
                        {agent.quotaStatus.canUsePercent !== undefined && (
                          <span className="font-mono text-stone-600">{agent.quotaStatus.canUsePercent}% can use</span>
                        )}
                      </dd>
                    </div>
                  )}
                  {agent.standby && (
                    <div>
                      <dt className="text-xs text-stone-400">Standby</dt>
                      <dd className="mt-1 text-sm text-stone-700">
                        Auto-suspend after <span className="font-mono font-medium text-stone-800">{agent.standby.idleTimeout}</span> idle
                      </dd>
                    </div>
                  )}
                </div>
              </div>
            )}

            {/* Worker Daemon Status */}
            {agent.workerStatus && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-4">
                  Worker Live State
                </h3>
                <div className="grid grid-cols-2 md:grid-cols-4 gap-4">
                  <div className="bg-stone-50 p-3 rounded-lg border border-stone-100">
                    <dt className="text-[11px] text-stone-400">Worker Version</dt>
                    <dd className="mt-1 text-xs font-mono font-semibold text-stone-800">
                      {agent.workerStatus.version || '-'}
                    </dd>
                  </div>
                  <div className="bg-stone-50 p-3 rounded-lg border border-stone-100">
                    <dt className="text-[11px] text-stone-400">Readiness</dt>
                    <dd className="mt-1 text-xs font-semibold">
                      {agent.workerStatus.ready ? (
                        <span className="text-emerald-600">Ready (/readyz)</span>
                      ) : (
                        <span className="text-rose-600">Not Ready</span>
                      )}
                    </dd>
                  </div>
                  <div className="bg-stone-50 p-3 rounded-lg border border-stone-100">
                    <dt className="text-[11px] text-stone-400">Job Capacity</dt>
                    <dd className="mt-1 text-xs font-mono text-stone-800">
                      {agent.workerStatus.capacity ? `${agent.workerStatus.capacity.running ?? 0} running / ${agent.workerStatus.capacity.maxParallel ?? 4} max` : '-'}
                    </dd>
                  </div>
                  <div className="bg-stone-50 p-3 rounded-lg border border-stone-100">
                    <dt className="text-[11px] text-stone-400">Storage Free</dt>
                    <dd className="mt-1 text-xs font-mono text-stone-800">
                      {agent.workerStatus.disk?.totalBytes !== undefined
                        ? `${((agent.workerStatus.disk.freeBytes ?? 0) / 1024 / 1024 / 1024).toFixed(1)} GB`
                        : '-'}
                    </dd>
                  </div>
                </div>
              </div>
            )}

            {/* Server Status */}
            <div>
              <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-3">Server Status</h3>
              {agent.serverStatus ? (
                <div className="grid grid-cols-2 gap-x-6 gap-y-4">
                  <div>
                    <dt className="text-xs text-stone-400">Deployment</dt>
                    <dd className="mt-1 text-sm text-stone-700 font-mono">{agent.serverStatus.deploymentName}</dd>
                  </div>
                  <div>
                    <dt className="text-xs text-stone-400">Service</dt>
                    <dd className="mt-1 text-sm text-stone-700 font-mono">{agent.serverStatus.serviceName}</dd>
                  </div>
                  <div>
                    <dt className="text-xs text-stone-400">URL</dt>
                    <dd className="mt-1 flex items-center gap-1.5">
                      <span className="text-sm text-stone-700 font-mono break-all">{agent.serverStatus.url}</span>
                      <CopyButton text={agent.serverStatus.url || ''} />
                    </dd>
                  </div>
                  <div>
                    <dt className="text-xs text-stone-400">Status</dt>
                    <dd className="mt-1 text-sm font-mono">
                      {agent.serverStatus.suspended ? (
                        <span className="text-amber-600">Suspended</span>
                      ) : agent.serverStatus.ready ? (
                        <span className="text-emerald-600">Ready</span>
                      ) : (
                        <span className="text-stone-500">Not Ready</span>
                      )}
                    </dd>
                  </div>
                </div>
              ) : (
                <div className="bg-amber-50 rounded-lg p-4 border border-amber-200">
                  <div className="flex items-center gap-2">
                    <span className="w-2 h-2 rounded-full bg-amber-500 animate-pulse" />
                    <p className="text-sm text-amber-700 font-medium">Server not ready</p>
                  </div>
                  <p className="text-xs text-amber-600 mt-1">
                    The server deployment has not been created yet or is still starting up. Check controller logs for errors.
                  </p>
                </div>
              )}
            </div>

            {/* Git Sync Status */}
            {agent.serverStatus?.gitSyncStatuses && agent.serverStatus.gitSyncStatuses.length > 0 && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-3">Git Sync</h3>
                <div className="space-y-2">
                  {agent.serverStatus.gitSyncStatuses.map((gs, idx) => (
                    <div key={idx} className="bg-stone-50 rounded-lg p-3 border border-stone-100">
                      <div className="flex items-center justify-between gap-3">
                        <span className="font-medium text-sm text-stone-800">{gs.name}</span>
                        {gs.commitHash && (
                          <span className="text-[11px] font-mono text-stone-500 bg-stone-100 px-2 py-0.5 rounded">
                            {gs.commitHash.substring(0, 12)}
                          </span>
                        )}
                      </div>
                      {gs.lastSynced && (
                        <p className="text-xs text-stone-400 mt-1">
                          Last synced: {new Date(gs.lastSynced).toLocaleString()}
                        </p>
                      )}
                    </div>
                  ))}
                </div>
                {agent.conditions?.some(c => c.type === 'GitSyncPending' && c.status === 'True') && (
                  <div className="mt-2 bg-amber-50 rounded-lg p-3 border border-amber-200">
                    <div className="flex items-center gap-2">
                      <span className="w-2 h-2 rounded-full bg-amber-500 animate-pulse" />
                      <p className="text-sm text-amber-700 font-medium">Rollout pending</p>
                    </div>
                    <p className="text-xs text-amber-600 mt-1">
                      {agent.conditions.find(c => c.type === 'GitSyncPending')?.message}
                    </p>
                  </div>
                )}
              </div>
            )}

            {/* Quick Connect */}
            {agent.serverStatus && (
              <ServerConnectCommands
                namespace={agent.namespace}
                agentName={agent.name}
              />
            )}

            {/* Conditions */}
            <ConditionsSection conditions={agent.conditions} />

            {/* Credentials */}
            {hasCredentials && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-3">
                  Credentials ({agent.credentials!.length})
                </h3>
                <div className="space-y-2">
                  {agent.credentials!.map((cred, idx) => (
                    <div key={idx} className="bg-stone-50 rounded-lg p-3 border border-stone-100">
                      <div className="flex items-center justify-between gap-3">
                        <span className="font-medium text-sm text-stone-800">{cred.name}</span>
                        <span className="text-xs text-stone-400 font-mono">{cred.secretRef}</span>
                      </div>
                      {(cred.env || cred.mountPath) && (
                        <div className="mt-1 text-xs text-stone-500 space-x-3">
                          {cred.env && <span>ENV: <span className="font-mono">{cred.env}</span></span>}
                          {cred.mountPath && <span>Mount: <span className="font-mono">{cred.mountPath}</span></span>}
                        </div>
                      )}
                    </div>
                  ))}
                </div>
              </div>
            )}

            {/* Skills */}
            {hasSkills && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-3">
                  Skills ({agent.skills!.length})
                </h3>
                <div className="space-y-2">
                  {agent.skills!.map((skill, idx) => (
                    <div key={idx} className="bg-stone-50 rounded-lg p-3 border border-stone-100">
                      <div className="flex items-center justify-between gap-3">
                        <span className="font-medium text-sm text-stone-800">
                          {skill.name}
                        </span>
                        <span className="text-[11px] px-2 py-0.5 rounded-md bg-violet-50 text-violet-600 border border-violet-200 font-medium">
                          Git
                        </span>
                      </div>
                      {skill.git && (
                        <p className="mt-1 text-[11px] text-stone-400 font-mono truncate">
                          {skill.git.repository}
                          {skill.git.ref && skill.git.ref !== 'HEAD' ? `@${skill.git.ref}` : ''}
                          {skill.git.path ? ` / ${skill.git.path}` : ''}
                        </p>
                      )}
                      {skill.git?.names && skill.git.names.length > 0 && (
                        <div className="mt-1.5 flex flex-wrap gap-1">
                          {skill.git.names.map((sname, i) => (
                            <span key={i} className="text-[10px] px-1.5 py-0.5 rounded bg-violet-50 text-violet-500 border border-violet-100">
                              {sname}
                            </span>
                          ))}
                        </div>
                      )}
                    </div>
                  ))}
                </div>
              </div>
            )}

            {/* Plugins */}
            {hasPlugins && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-3">
                  Plugins ({agent.plugins!.length})
                </h3>
                <div className="space-y-2">
                  {agent.plugins!.map((plugin, idx) => (
                    <div key={idx} className="bg-stone-50 rounded-lg p-3 border border-stone-100">
                      <div className="flex items-center justify-between gap-3">
                        <span className="font-medium text-sm text-stone-800 font-mono">
                          {plugin.name}
                        </span>
                        {plugin.target && (
                          <span className={`text-[11px] px-2 py-0.5 rounded-md border font-medium ${
                            plugin.target === 'tui'
                              ? 'bg-amber-50 text-amber-600 border-amber-200'
                              : 'bg-teal-50 text-teal-600 border-teal-200'
                          }`}>
                            {plugin.target}
                          </span>
                        )}
                      </div>
                      {plugin.options && Object.keys(plugin.options).length > 0 && (
                        <pre className="mt-2 text-[11px] text-stone-500 font-mono bg-stone-100 rounded p-2 overflow-x-auto">
                          {JSON.stringify(plugin.options, null, 2)}
                        </pre>
                      )}
                    </div>
                  ))}
                </div>
              </div>
            )}

            {/* OpenCode Config */}
            {hasConfig && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-3">
                  OpenCode Config
                </h3>
                <pre className="text-xs text-stone-600 font-mono bg-stone-50 rounded-lg p-4 border border-stone-100 overflow-x-auto">
                  {JSON.stringify(agent.config, null, 2)}
                </pre>
              </div>
            )}

            {/* Contexts */}
            {hasContexts && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-3">
                  Contexts ({agent.contexts!.length})
                </h3>
                <div className="space-y-2">
                  {agent.contexts!.map((ctx, idx) => (
                    <div key={idx} className="bg-stone-50 rounded-lg p-3 border border-stone-100">
                      <div className="flex items-center justify-between gap-3">
                        <span className="font-medium text-sm text-stone-800">
                          {ctx.name || `Context ${idx + 1}`}
                        </span>
                        <span className="text-[11px] px-2 py-0.5 rounded-md bg-red-50 text-red-600 border border-red-200 font-medium">
                          {ctx.type}
                        </span>
                      </div>
                      {ctx.description && (
                        <p className="mt-1 text-xs text-stone-500">{ctx.description}</p>
                      )}
                      {ctx.mountPath && (
                        <p className="mt-1 text-[11px] text-stone-400 font-mono">
                          mount: {ctx.mountPath}
                        </p>
                      )}
                      {ctx.sync && ctx.sync.enabled && (
                        <div className="mt-1.5 flex items-center gap-2">
                          <span className="text-[11px] px-1.5 py-0.5 rounded bg-emerald-50 text-emerald-600 border border-emerald-200 font-medium">
                            sync: {ctx.sync.policy || 'HotReload'}
                          </span>
                          {ctx.sync.interval && (
                            <span className="text-[11px] text-stone-400">
                              every {ctx.sync.interval}
                            </span>
                          )}
                        </div>
                      )}
                    </div>
                  ))}
                </div>
              </div>
            )}
          </div>
        )}

        {agent.role === 'orchestrator' && activeTab === 'overview' && (
          <div className="px-6 py-4 border-t border-stone-100 space-y-4">
            <h3 className="text-sm font-medium text-stone-800">Orchestrator Configuration &amp; Status</h3>
            <div className="grid grid-cols-1 md:grid-cols-2 gap-4 text-xs text-stone-600">
              <div className="rounded-lg bg-stone-50 border border-stone-200 p-3 space-y-1">
                <div className="font-medium text-stone-800">Settings</div>
                <div>Role: <span className="text-stone-900 font-medium">{agent.role}</span></div>
                <div>A2A: {agent.orchestrator?.a2a?.enabled !== false ? 'enabled' : 'disabled'} (port {agent.orchestrator?.a2a?.port ?? 8002})</div>
                <div>Dashboard terminal: {agent.webTerminal?.enabled !== false ? 'enabled' : 'disabled'}</div>
                <div>Repo Sync Period: {agent.orchestrator?.repoSync?.periodSeconds ?? 60}s</div>
                <div>Storage: {agent.orchestrator?.persistence?.enabled ? `enabled (${agent.orchestrator?.persistence?.size ?? 'default'})` : 'default'}</div>
              </div>
              <div className="rounded-lg bg-stone-50 border border-stone-200 p-3 space-y-1">
                <div className="font-medium text-stone-800">Live Component Status</div>
                <div>Deployment Ready: {agent.orchestratorStatus?.deploymentReady === undefined ? 'unknown' : agent.orchestratorStatus?.deploymentReady ? 'Yes' : 'No'}</div>
                <div>Repo-Sync Sidecar Ready: {agent.orchestratorStatus?.repoSyncReady === undefined ? 'unknown' : agent.orchestratorStatus?.repoSyncReady ? 'Yes' : 'No'}</div>
                <div>Services: {agent.orchestratorStatus?.services === undefined ? 'unknown' : agent.orchestratorStatus?.services?.join(', ') || 'None'}</div>
                <div>PVCs: {agent.orchestratorStatus?.pvcs === undefined ? 'unknown' : agent.orchestratorStatus?.pvcs?.join(', ') || 'None'}</div>
              </div>
            </div>
          </div>
        )}

        {activeTab === 'logs' && (
          <AgentControlLogsPanel namespace={agent.namespace} name={agent.name} />
        )}

        {activeTab === 'sessions' && agent.role === 'orchestrator' && (
          <SessionDrawer
            namespace={agent.namespace}
            agentName={agent.name}
            initialOpenSession={initialSession}
            createSignal={createSignal}
          />
        )}

        {['models', 'quota', 'projects', 'jobs', 'auth', 'maintenance'].includes(activeTab) && (
          <AgentWorkerTabs agent={agent} tab={activeTab} />
        )}

        {activeTab === 'terminal' && terminalReady && (
          <div className="p-4">
            <TerminalPanel namespace={agent.namespace} agentName={agent.name} defaultMode="expanded" />
          </div>
        )}

        {activeTab === 'share' && agent.serverStatus && (
          <div className="px-6 py-5">
            <ShareLinkSection
              namespace={agent.namespace}
              name={agent.name}
              shareStatus={agent.share}
            />
          </div>
        )}

        {activeTab === 'logs' && (
          <div className="p-4">
            <AgentPodLogsViewer namespace={namespace!} agentName={name!} />
          </div>
        )}

        {activeTab === 'access' && (
          <div className="px-6 py-5">
            <AccessTab
              ownerKind="agents"
              namespace={agent.namespace}
              name={agent.name}
              access={agent.access}
              accessStatus={agent.accessStatus}
              generation={agent.generation}
            />
          </div>
        )}
      </div>

      <ConfirmDialog
        open={showDeleteDialog}
        title="Delete Agent"
        message={`Are you sure you want to delete Agent "${name}"? This will remove the deployment, service, and all associated resources. This action cannot be undone.`}
        confirmLabel="Delete"
        variant="danger"
        onConfirm={async () => {
          setShowDeleteDialog(false);
          setDeleting(true);
          try {
            await api.deleteAgent(namespace!, name!);
            addToast(`Agent "${name}" deleted`, 'success');
            navigate('/agents');
          } catch (err) {
            addToast(`Failed to delete agent: ${(err as Error).message}`, 'error');
            setDeleting(false);
          }
        }}
        onCancel={() => setShowDeleteDialog(false)}
      />

      <ConfirmDialog
        open={showUpdateDialog}
        title="Update Now"
        message="The agent restarts now. Running jobs are interrupted and continue afterwards."
        confirmLabel="Update Now"
        variant="warning"
        onConfirm={async () => {
          setShowUpdateDialog(false);
          try {
            await api.updateAgentNow(namespace!, name!);
            addToast('The agent updates now', 'success');
            await refetch();
          } catch (err) {
            addToast(`Could not start the update: ${(err as Error).message}`, 'error');
          }
        }}
        onCancel={() => setShowUpdateDialog(false)}
      />
    </div>
  );
}

export default AgentDetailPage;

const AgentControlLogsPanel: React.FC<{ namespace: string; name: string }> = ({ namespace, name }) => {
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const [jobFilter, setJobFilter] = useState(searchParams.get('job') ?? '');
  const [levelFilter, setLevelFilter] = useState('');
  const [follow, setFollow] = useState(true);

  const { data } = useQuery({
    queryKey: ['agent-control-logs', namespace, name, jobFilter, levelFilter],
    queryFn: () =>
      api.getAgentWorkerLogs(namespace, name, {
        plane: 'control',
        job: jobFilter || undefined,
        level: levelFilter || undefined,
      }),
    refetchInterval: follow ? 3000 : false,
  });

  const entries = data?.entries ?? [];

  const handleDownload = () => {
    const text = entries.map((e) => `${e.ts ?? ''} [${e.level}] [${e.job_id}] ${e.text}`).join('\n');
    const blob = new Blob([text], { type: 'text/plain' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `${name}-control.log`;
    a.click();
    URL.revokeObjectURL(url);
  };

  return (
    <LogView
      entries={entries}
      mode="control"
      followTail={follow}
      onToggleFollow={() => setFollow((f) => !f)}
      onDownload={handleDownload}
      onJobClick={(jobId) => navigate(`/namespaces/${namespace}/jobs/${jobId}`)}
      emptyMessage="No control-plane log events."
      toolbarExtras={
        <>
          <input
            type="text"
            value={jobFilter}
            onChange={(e) => setJobFilter(e.target.value)}
            placeholder="Filter by job ID..."
            aria-label="Filter by job ID"
            className="h-8 w-44 px-2.5 text-xs rounded-md border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-900 text-stone-800 dark:text-stone-100 placeholder:text-stone-400 focus:outline-none focus:ring-2 focus:ring-primary-500/30 focus:border-primary-500"
          />
          <select
            value={levelFilter}
            onChange={(e) => setLevelFilter(e.target.value)}
            aria-label="Filter by level"
            className="h-8 px-2.5 text-xs rounded-md border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-900 text-stone-800 dark:text-stone-100 focus:outline-none focus:ring-2 focus:ring-primary-500/30 focus:border-primary-500"
          >
            <option value="">All levels</option>
            <option value="trace">trace</option>
            <option value="debug">debug</option>
            <option value="info">info</option>
            <option value="warn">warn</option>
            <option value="error">error</option>
            <option value="fatal">fatal</option>
          </select>
        </>
      }
    />
  );
};

const AgentProjectsPanel: React.FC<{ agent: Agent }> = ({ agent }) => {
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const currentProjects =
    agent.projects && agent.projects.length > 0
      ? agent.projects.map((p) => p.name)
      : ['default'];
  const [editing, setEditing] = useState(false);
  const [selected, setSelected] = useState<string[]>(currentProjects);

  useEffect(() => {
    setSelected(
      agent.projects && agent.projects.length > 0
        ? agent.projects.map((p) => p.name)
        : ['default'],
    );
  }, [agent.projects]);

  const { data: projectsData } = useQuery({
    queryKey: ['projects', agent.namespace],
    queryFn: () => api.listProjects(agent.namespace),
    enabled: editing,
  });

  const allProjectNames = Array.from(
    new Set([
      'default',
      ...currentProjects,
      ...(projectsData?.projects || []).map((p) => p.name),
    ]),
  ).sort();

  const updateMutation = useMutation({
    mutationFn: (nextProjects: string[]) =>
      api.patchAgent(agent.namespace, agent.name, {
        generation: agent.generation,
        spec: { projects: nextProjects.map((name) => ({ name })) },
      }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['agent', agent.namespace, agent.name] });
      addToast('Agent projects updated', 'success');
      setEditing(false);
    },
    onError: (err: Error) => {
      addToast(`Failed to update projects: ${err.message}`, 'error');
    },
  });

  return (
    <div data-testid="agent-projects-panel">
      <div className="flex items-center justify-between gap-2 mb-3">
        <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider">Projects</h3>
        {!editing && (
          <button
            type="button"
            onClick={() => setEditing(true)}
            className="text-xs font-medium text-primary-600 hover:text-primary-700 hover:underline"
          >
            Edit Projects
          </button>
        )}
      </div>
      {!editing ? (
        <div className="flex flex-wrap items-center gap-2">
          {currentProjects.map((proj) => (
            <Link
              key={proj}
              to={`/projects/${agent.namespace}/${proj}`}
              className="inline-flex items-center gap-1.5 px-3 py-1 rounded-full text-xs font-medium bg-stone-100 dark:bg-stone-800 text-stone-700 dark:text-stone-200 border border-stone-200 dark:border-stone-700 hover:border-primary-300 hover:text-primary-700 dark:hover:text-primary-300 transition-colors"
            >
              <span className="font-mono">{proj}</span>
            </Link>
          ))}
        </div>
      ) : (
        <div className="space-y-2.5 bg-stone-50 dark:bg-stone-800/60 p-3.5 rounded-lg border border-stone-200 dark:border-stone-700">
          <div className="flex flex-wrap items-center gap-2">
            <MultiSelect
              label="Projects"
              allLabel="Select projects"
              options={allProjectNames.map((name) => ({ value: name, label: name }))}
              selected={selected}
              onChange={setSelected}
            />
            <button
              type="button"
              disabled={selected.length === 0 || updateMutation.isPending}
              onClick={() => updateMutation.mutate(selected)}
              className="px-3 py-1.5 text-xs font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-40 transition-colors"
            >
              {updateMutation.isPending ? 'Saving...' : 'Save Projects'}
            </button>
            <button
              type="button"
              onClick={() => {
                setSelected(currentProjects);
                setEditing(false);
              }}
              className="px-3 py-1.5 text-xs font-medium text-stone-600 dark:text-stone-300 bg-white dark:bg-stone-900 border border-stone-200 dark:border-stone-700 rounded-lg hover:bg-stone-100 dark:hover:bg-stone-800 transition-colors"
            >
              Cancel
            </button>
          </div>
          {selected.length === 0 && (
            <p className="text-xs text-red-600" role="alert">
              Select at least one project.
            </p>
          )}
        </div>
      )}
    </div>
  );
};
