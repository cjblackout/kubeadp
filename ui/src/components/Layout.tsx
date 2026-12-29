import React, { useEffect, useRef, useState } from 'react';
import { Outlet, NavLink, useLocation } from 'react-router-dom';
import CreateMenu from './CreateMenu';
import SearchDialog from './SearchDialog';
import PageErrorBoundary from './PageErrorBoundary';
import { useQuery } from '@tanstack/react-query';
import api, { isForbiddenError, type Agent } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useListAll, LIST_PAGE_SIZE } from '../hooks/useListAll';
import NamespaceSelector from './NamespaceSelector';
import ConnectionBanner from './ConnectionBanner';
import ProviderDownBanner from './ProviderDownBanner';
import ToastContainer from './ToastContainer';
import logoImg from '../assets/logo.png';
import { currentSession, FORBIDDEN_EVENT, isSignedIn, logout, SESSION_EVENT } from '../auth';
import { useToast } from '../contexts/ToastContext';
import { useAuthMode } from './AuthGate';
import { applyTheme, getStoredTheme, setStoredTheme, type ThemeMode } from '../utils/theme';
import { runningPillClasses } from '../utils/jobStatus';

interface NavItem {
  to: string;
  label: string;
  end?: boolean;
  matchPrefix?: string;
  icon: React.ReactNode;
}

interface NavSection {
  id: string;
  label: string;
  items: NavItem[];
  bottom?: boolean;
}

const SIDEBAR_SECTIONS_KEY = 'kubeadp:sidebar-collapsed-sections';

const NAV_DASHBOARD: NavItem = {
  to: '/',
  label: 'Dashboard',
  end: true,
  icon: (
    <svg className="w-4 h-4 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" aria-hidden="true">
      <path d="M3 12l2-2m0 0l7-7 7 7M5 10v10a1 1 0 001 1h3m10-11l2 2m-2-2v10a1 1 0 01-1 1h-3m-4 0a1 1 0 01-1-1v-4a1 1 0 011-1h2a1 1 0 011 1v4a1 1 0 01-1 1h-2z" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  ),
};

// Shown in the System section only when the caller may read the control-plane
// logs (GET /api/v1/system/logs).
const LOGS_NAV_ITEM: NavItem = {
  to: '/logs',
  label: 'Logs',
  icon: (
    <svg className="w-4 h-4 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <rect x="3" y="4" width="18" height="16" rx="2" />
      <path d="M7 9l3 3-3 3M13 15h4" />
    </svg>
  ),
};

export const NAV_SECTIONS: NavSection[] = [
  {
    id: 'work',
    label: 'Work',
    items: [
      {
        to: '/jobs',
        label: 'Jobs',
        matchPrefix: '/jobs/',
        icon: (
          <svg className="w-4 h-4 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" aria-hidden="true">
            <path d="M9 5H7a2 2 0 00-2 2v12a2 2 0 002 2h10a2 2 0 002-2V7a2 2 0 00-2-2h-2M9 5a2 2 0 002 2h2a2 2 0 002-2M9 5a2 2 0 012-2h2a2 2 0 012 2" strokeLinecap="round" strokeLinejoin="round" />
          </svg>
        ),
      },
      {
        to: '/cronjobs',
        label: 'Cron Jobs',
        matchPrefix: '/cronjobs/',
        icon: (
          <svg className="w-4 h-4 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <circle cx="12" cy="12" r="10" />
            <polyline points="12 6 12 12 16 14" />
          </svg>
        ),
      },
      {
        to: '/sessions',
        label: 'Sessions',
        matchPrefix: '/sessions/',
        icon: (
          <svg className="w-4 h-4 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <rect x="3" y="4" width="18" height="14" rx="2" />
            <path d="M8 20h8M12 18v2M7 9l3 3-3 3M12 15h5" />
          </svg>
        ),
      },
    ],
  },
  {
    id: 'agents',
    label: 'Agents',
    items: [
      {
        to: '/agents',
        label: 'Agents',
        matchPrefix: '/agents/',
        icon: (
          <svg className="w-4 h-4 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <line x1="12" y1="2" x2="12" y2="6" />
            <circle cx="12" cy="2" r="1" fill="currentColor" />
            <rect x="4" y="6" width="16" height="12" rx="2" />
            <circle cx="9" cy="12" r="1.5" />
            <circle cx="15" cy="12" r="1.5" />
            <line x1="9" y1="16" x2="15" y2="16" />
            <line x1="2" y1="10" x2="4" y2="10" />
            <line x1="20" y1="10" x2="22" y2="10" />
          </svg>
        ),
      },
      {
        to: '/templates',
        label: 'Templates',
        matchPrefix: '/templates/',
        icon: (
          <svg className="w-4 h-4 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <rect x="3" y="3" width="7" height="7" rx="1" />
            <rect x="14" y="3" width="7" height="7" rx="1" />
            <rect x="3" y="14" width="7" height="7" rx="1" />
            <rect x="14" y="14" width="7" height="7" rx="1" />
          </svg>
        ),
      },
      {
        to: '/messaging',
        label: 'Messaging',
        matchPrefix: '/messaging/',
        icon: (
          <svg className="w-4 h-4 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <path d="M16 10a2 2 0 0 1-2 2H6.828a2 2 0 0 0-1.414.586l-2.202 2.202A.71.71 0 0 1 2 14.286V4a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2z" />
            <path d="M20 9a2 2 0 0 1 2 2v10.286a.71.71 0 0 1-1.212.502l-2.202-2.202A2 2 0 0 0 17.172 19H10a2 2 0 0 1-2-2v-1" />
          </svg>
        ),
      },
    ],
  },
  {
    id: 'organisation',
    label: 'Organisation',
    items: [
      {
        to: '/projects',
        label: 'Projects',
        matchPrefix: '/projects/',
        icon: (
          <svg className="w-4 h-4 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z" />
          </svg>
        ),
      },
      {
        to: '/teams',
        label: 'Teams',
        matchPrefix: '/teams/',
        icon: (
          <svg className="w-4 h-4 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <path d="M17 21v-2a4 4 0 0 0-4-4H5a4 4 0 0 0-4 4v2" />
            <circle cx="9" cy="7" r="4" />
            <path d="M23 21v-2a4 4 0 0 0-3-3.87M16 3.13a4 4 0 0 1 0 7.75" />
          </svg>
        ),
      },
    ],
  },
  {
    id: 'system',
    label: 'System',
    bottom: true,
    items: [
      {
        to: '/roles',
        label: 'Roles',
        matchPrefix: '/roles/',
        icon: (
          <svg className="w-4 h-4 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z" /></svg>
        ),
      },
      {
        to: '/config',
        label: 'Configuration',
        icon: (
          <svg className="w-4 h-4 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <circle cx="12" cy="12" r="3" />
            <path d="M19.4 15a1.65 1.65 0 00.33 1.82l.06.06a2 2 0 010 2.83 2 2 0 01-2.83 0l-.06-.06a1.65 1.65 0 00-1.82-.33 1.65 1.65 0 00-1 1.51V21a2 2 0 01-4 0v-.09A1.65 1.65 0 009 19.4a1.65 1.65 0 00-1.82.33l-.06.06a2 2 0 01-2.83-2.83l.06-.06A1.65 1.65 0 004.68 15a1.65 1.65 0 00-1.51-1H3a2 2 0 010-4h.09A1.65 1.65 0 004.6 9a1.65 1.65 0 00-.33-1.82l-.06-.06a2 2 0 012.83-2.83l.06.06A1.65 1.65 0 009 4.68a1.65 1.65 0 001-1.51V3a2 2 0 014 0v.09a1.65 1.65 0 001 1.51 1.65 1.65 0 001.82-.33l.06-.06a2 2 0 012.83 2.83l-.06.06A1.65 1.65 0 0019.4 9a1.65 1.65 0 001.51 1H21a2 2 0 010 4h-.09a1.65 1.65 0 00-1.51 1z" />
          </svg>
        ),
      },
    ],
  },
];

const THEME_LABELS: Record<ThemeMode, string> = {
  system: 'System',
  light: 'Light',
  dark: 'Dark',
};

function isItemActive(item: NavItem, pathname: string): boolean {
  if (item.end) return pathname === item.to;
  if (pathname === item.to) return true;
  if (item.matchPrefix && pathname.startsWith(item.matchPrefix)) return true;
  return false;
}

function loadCollapsedSections(): Record<string, boolean> {
  try {
    const raw = localStorage.getItem(SIDEBAR_SECTIONS_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === 'object' ? parsed : {};
  } catch {
    return {};
  }
}

function useServerInfo() {
  const { data } = useQuery({
    queryKey: ['server-info'],
    queryFn: () => api.getInfo(),
    staleTime: 5 * 60 * 1000,
  });
  return data;
}

function Layout() {
  const [sidebarOpen, setSidebarOpen] = useState(true);
  const [mobileSidebarOpen, setMobileSidebarOpen] = useState(false);
  const [collapsedSections, setCollapsedSections] = useState<Record<string, boolean>>(() =>
    loadCollapsedSections()
  );
  const [theme, setTheme] = useState<ThemeMode>(() => getStoredTheme());
  const { addToast } = useToast();
  const location = useLocation();

  useEffect(() => {
    try {
      localStorage.setItem(SIDEBAR_SECTIONS_KEY, JSON.stringify(collapsedSections));
    } catch {
      // ignore storage errors
    }
  }, [collapsedSections]);

  useEffect(() => {
    applyTheme(theme);
    if (theme !== 'system' || typeof window === 'undefined' || !window.matchMedia) return;
    const mq = window.matchMedia('(prefers-color-scheme: dark)');
    const onChange = () => applyTheme('system');
    mq.addEventListener?.('change', onChange);
    return () => mq.removeEventListener?.('change', onChange);
  }, [theme]);

  const [signedIn, setSignedIn] = useState(isSignedIn());
  useEffect(() => {
    const onForbidden = (e: Event) => {
      const who = currentSession().user ? ` as ${currentSession().user}` : '';
      const detail = (e as CustomEvent<string>).detail;
      addToast(`Signed in${who}, but not permitted: ${detail || 'forbidden'}`, 'error');
    };
    window.addEventListener(FORBIDDEN_EVENT, onForbidden);
    return () => window.removeEventListener(FORBIDDEN_EVENT, onForbidden);
  }, [addToast]);

  useEffect(() => {
    const update = () => setSignedIn(isSignedIn());
    window.addEventListener(SESSION_EVENT, update);
    return () => window.removeEventListener(SESSION_EVENT, update);
  }, []);

  // Leaving a page removes the control that had the focus (after a deletion for
  // example): the keyboard goes on in the new page, not at the logo.
  const mainRef = useRef<HTMLElement>(null);
  useEffect(() => {
    const timer = window.setTimeout(() => {
      if (document.activeElement === document.body) mainRef.current?.focus({ preventScroll: true });
    }, 0);
    return () => window.clearTimeout(timer);
  }, [location.pathname]);

  const serverInfo = useServerInfo();
  const serverVersion = serverInfo?.version || '';
  const ctxAuthMode = useAuthMode();
  const authMode = ctxAuthMode ?? serverInfo?.auth?.mode;
  const authDisabled = authMode === 'disabled' || authMode === 'anonymous';
  const { namespace, setNamespace, ALL_NAMESPACES } = useNamespace();

  const { data: namespacesData } = useQuery({
    queryKey: ['namespaces'],
    queryFn: () => api.getNamespaces(),
  });

  const { data: jobsData } = useQuery({
    queryKey: ['sidebar-jobs', namespace],
    queryFn: () => {
      const params = { limit: 20, sortOrder: 'desc' as const };
      return namespace === ALL_NAMESPACES ? api.listAllJobs(params) : api.listJobs(namespace, params);
    },
    refetchInterval: (query) => (isForbiddenError(query.state.error) ? false : 5000),
  });

  const { data: systemLogSources } = useQuery({
    queryKey: ['system-log-sources'],
    queryFn: () => api.getSystemLogSources(),
    retry: false,
  });
  const { data: sidebarAgentsForLogs } = useListAll<Agent>(
    ['sidebar-agents-for-logs', namespace],
    (offset) =>
      api.listAgents(namespace, { limit: LIST_PAGE_SIZE, offset }).then((res) => ({
        items: res.agents,
        total: res.total,
      })),
    { enabled: namespace !== ALL_NAMESPACES, retry: false },
  );
  // The Logs entry is shown when the caller may read the control-plane logs
  // or at least one agent in the current namespace.
  const canReadAgents = (sidebarAgentsForLogs?.length ?? 0) > 0;
  const canReadSystemLogs = systemLogSources != null || canReadAgents;

  const jobs = jobsData?.jobs || [];
  const runningCount = jobs.filter((t) => t.phase === 'Running').length;

  const isSectionActive = (section: NavSection) =>
    section.items.some((item) => isItemActive(item, location.pathname));

  const isSectionExpanded = (section: NavSection) =>
    isSectionActive(section) || !collapsedSections[section.id];

  const toggleSection = (section: NavSection) => {
    if (isSectionActive(section)) return;
    setCollapsedSections((prev) => ({
      ...prev,
      [section.id]: !prev[section.id],
    }));
  };

  const effectiveSections = NAV_SECTIONS.map((section) =>
    section.id === 'system'
      ? { ...section, items: canReadSystemLogs ? [LOGS_NAV_ITEM, ...section.items] : section.items }
      : section
  );
  const mainSections = effectiveSections.filter((s) => !s.bottom);
  const bottomSections = effectiveSections.filter((s) => s.bottom);

  const renderExpandedLink = (item: NavItem) => {
    const active = isItemActive(item, location.pathname);
    return (
      <NavLink
        key={item.to}
        to={item.to}
        end={item.end}
        onClick={() => setMobileSidebarOpen(false)}
        className={`flex items-center gap-2.5 px-3 py-1.5 rounded-lg text-sm transition-all ${
          active
            ? 'bg-primary-50 text-primary-700 font-medium'
            : 'text-sidebar-muted hover:text-sidebar-text hover:bg-sidebar-hover'
        }`}
      >
        {item.icon}
        <span className="flex-1 truncate">{item.label}</span>
      </NavLink>
    );
  };

  const renderExpandedSection = (section: NavSection) => {
    const expanded = isSectionExpanded(section);
    const active = isSectionActive(section);
    const panelId = `sidebar-section-${section.id}`;
    return (
      <div key={section.id} className="mt-3 first:mt-0">
        <button
          type="button"
          onClick={() => toggleSection(section)}
          aria-expanded={expanded}
          aria-controls={panelId}
          disabled={active && expanded}
          className={`w-full flex items-center justify-between px-3 py-1 text-xs font-display font-semibold text-sidebar-muted rounded transition-colors ${
            active ? 'cursor-default' : 'hover:text-sidebar-text hover:bg-sidebar-hover/60 cursor-pointer'
          }`}
        >
          <span>{section.label}</span>
          <svg
            className={`w-3.5 h-3.5 transition-transform ${expanded ? 'rotate-90' : ''}`}
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="2"
            aria-hidden="true"
          >
            <path d="M9 6l6 6-6 6" strokeLinecap="round" strokeLinejoin="round" />
          </svg>
        </button>
        {expanded && (
          <div id={panelId} className="mt-0.5 space-y-0.5">
            {section.items.map(renderExpandedLink)}
          </div>
        )}
      </div>
    );
  };

  const renderCollapsedLink = (item: NavItem) => {
    const active = isItemActive(item, location.pathname);
    return (
      <NavLink
        key={item.to}
        to={item.to}
        end={item.end}
        title={item.label}
        aria-label={item.label}
        className={`w-9 h-9 rounded-lg flex items-center justify-center transition-colors ${
          active ? 'text-primary-700 bg-primary-50' : 'text-sidebar-muted hover:text-sidebar-text hover:bg-sidebar-hover'
        }`}
      >
        {item.icon}
      </NavLink>
    );
  };

  const sidebarContent = (
    <div className="flex flex-col h-full">
      {/* Logo / Brand */}
      <div className="flex items-center justify-between gap-3 px-4 h-14 shadow-[0_1px_0_0_rgba(0,0,0,0.06)] flex-shrink-0">
        <NavLink to="/" className="flex items-center gap-2.5 group">
          <img src={logoImg} alt="kubeadp" className="w-7 h-7 rounded-lg" />
          <span className="font-display font-semibold text-sm text-sidebar-text tracking-tight">
            kubeadp
          </span>
        </NavLink>
        <button
          type="button"
          onClick={() => setSidebarOpen(!sidebarOpen)}
          aria-label="Collapse sidebar"
          title="Collapse sidebar"
          className="hidden lg:flex items-center justify-center w-6 h-6 rounded text-sidebar-muted hover:text-sidebar-text hover:bg-sidebar-hover transition-colors"
        >
          <svg className="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true">
            <path d="M11 19l-7-7 7-7M17 19l-7-7 7-7" strokeLinecap="round" strokeLinejoin="round" />
          </svg>
        </button>
      </div>

      {/* Create Menu Button */}
      <div className="px-3 pt-3 pb-1 flex-shrink-0">
        <CreateMenu fullWidth />
      </div>

      {/* Navigation */}
      <nav aria-label="Main navigation" className="flex-1 overflow-y-auto px-3 pt-2 pb-3">
        <div className="mb-2">{renderExpandedLink(NAV_DASHBOARD)}</div>
        {mainSections.map(renderExpandedSection)}
      </nav>

      {/* Bottom section (System) */}
      <div className="px-3 pt-2 pb-3 border-t border-sidebar-border/60 flex-shrink-0">
        {bottomSections.map(renderExpandedSection)}
      </div>

      {/* Footer */}
      <div className="px-4 py-3 shadow-[0_-1px_0_0_rgba(0,0,0,0.06)] flex-shrink-0 space-y-2">
        <div className="flex items-center justify-between gap-2 text-[11px] text-sidebar-muted">
          <span>Theme</span>
          <div className="inline-flex rounded border border-sidebar-border overflow-hidden" role="group" aria-label="Theme">
            {(['system', 'light', 'dark'] as ThemeMode[]).map((mode) => (
              <button
                key={mode}
                type="button"
                data-testid={`theme-${mode}`}
                onClick={() => {
                  setTheme(mode);
                  setStoredTheme(mode);
                }}
                className={`px-1.5 py-0.5 ${
                  theme === mode
                    ? 'bg-sidebar-active text-sidebar-text font-semibold'
                    : 'hover:text-sidebar-text'
                }`}
              >
                {THEME_LABELS[mode]}
              </button>
            ))}
          </div>
        </div>
        <div className="flex items-center justify-between gap-2 text-[11px] text-sidebar-muted">
          <div className="flex items-center gap-2 min-w-0">
            <div className="w-1.5 h-1.5 rounded-full bg-emerald-500" />
            <span className="font-display truncate">{serverVersion}</span>
          </div>
          {signedIn && !authDisabled && (
            <button
              type="button"
              onClick={() => void logout()}
              title={currentSession().user}
              className="underline hover:text-sidebar-text shrink-0"
            >
              Sign Out
            </button>
          )}
        </div>
      </div>
    </div>
  );

  return (
    <div className="h-screen flex overflow-hidden bg-surface-50 dark:bg-slate-950 font-body">
      {/* Mobile sidebar backdrop */}
      {mobileSidebarOpen && (
        <div
          className="fixed inset-0 z-30 bg-black/40 backdrop-blur-sm lg:hidden"
          onClick={() => setMobileSidebarOpen(false)}
        />
      )}

      {/* Sidebar */}
      <aside
        className={`
          fixed inset-y-0 left-0 z-40 flex flex-col bg-sidebar shadow-[1px_0_0_0_rgba(0,0,0,0.06)]
          transition-all duration-300 ease-[cubic-bezier(0.16,1,0.3,1)]
          lg:static lg:z-auto
          ${mobileSidebarOpen ? 'translate-x-0' : '-translate-x-full lg:translate-x-0'}
          ${sidebarOpen ? 'w-64' : 'w-0 lg:w-16'}
        `}
      >
        {sidebarOpen ? sidebarContent : (
          <nav aria-label="Main navigation" className="hidden lg:flex flex-col items-center py-3 gap-1.5 h-full shadow-[1px_0_0_0_rgba(0,0,0,0.06)]">
            <NavLink to="/" className="w-9 h-9 rounded-lg flex items-center justify-center mb-1">
              <img src={logoImg} alt="kubeadp" className="w-7 h-7 rounded-lg" />
            </NavLink>
            <button
              type="button"
              onClick={() => setSidebarOpen(true)}
              className="w-9 h-9 rounded-lg flex items-center justify-center text-sidebar-muted hover:text-sidebar-text hover:bg-sidebar-hover transition-colors"
              title="Expand sidebar"
              aria-label="Expand sidebar"
            >
              <svg className="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true">
                <path d="M13 5l7 7-7 7M5 5l7 7-7 7" strokeLinecap="round" strokeLinejoin="round" />
              </svg>
            </button>
            <div className="w-full px-1.5 my-0.5">
              <CreateMenu collapsed fullWidth />
            </div>
            {renderCollapsedLink(NAV_DASHBOARD)}
            {mainSections.map((section) => (
              <React.Fragment key={section.id}>
                <div className="w-7 border-t border-sidebar-border/80 my-1" role="separator" aria-label={section.label} />
                {section.items.map(renderCollapsedLink)}
              </React.Fragment>
            ))}
            <div className="flex-1" />
            {bottomSections.map((section) => (
              <React.Fragment key={section.id}>
                <div className="w-7 border-t border-sidebar-border/80 my-1" role="separator" aria-label={section.label} />
                {section.items.map(renderCollapsedLink)}
              </React.Fragment>
            ))}
            <div className="w-1.5 h-1.5 rounded-full bg-emerald-500 mt-1 mb-1" title={serverVersion} />
          </nav>
        )}
      </aside>

      {/* Main content area */}
      <div className="flex-1 flex flex-col min-w-0">
        {authDisabled && (
          <div
            role="alert"
            className="bg-amber-50 border-b border-amber-200 px-4 py-1.5 text-xs text-amber-900 flex items-center justify-center text-center flex-shrink-0"
          >
            {authMode === 'anonymous'
              ? "Anonymous access is enabled. All users of this dashboard have the permissions of the server."
              : "Authentication is disabled. All users of this dashboard have the permissions of the server."}
          </div>
        )}
        <ConnectionBanner />
        <ProviderDownBanner />
        {/* Top bar */}
        <header className="h-14 flex items-center justify-between gap-3 px-4 lg:px-6 shadow-[0_1px_0_0_rgba(0,0,0,0.06)] dark:shadow-[0_1px_0_0_rgba(255,255,255,0.08)] bg-white/60 backdrop-blur-sm flex-shrink-0 relative z-20">
          <button
            type="button"
            onClick={() => setMobileSidebarOpen(true)}
            aria-label="Open navigation menu"
            title="Open navigation menu"
            className="lg:hidden flex items-center justify-center w-8 h-8 rounded-lg text-slate-500 hover:text-slate-800 hover:bg-slate-100 transition-colors"
          >
            <svg className="w-5 h-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true">
              <path d="M4 6h16M4 12h16M4 18h16" strokeLinecap="round" />
            </svg>
          </button>
          <div className="ml-2 lg:ml-0">
            <NamespaceSelector
              value={namespace}
              onChange={setNamespace}
              namespaces={namespacesData?.namespaces || []}
              allNamespacesValue={ALL_NAMESPACES}
            />
          </div>
          <div className="flex-1" />
          <SearchDialog />
          {runningCount > 0 && (
            <div
              title={`${runningCount} running`}
              className={`flex shrink-0 items-center gap-2 whitespace-nowrap px-3 py-1.5 rounded-full border ${runningPillClasses.surface}`}
            >
              <span className="relative flex h-2 w-2">
                <span className={`animate-ping absolute inline-flex h-full w-full rounded-full ${runningPillClasses.ping} opacity-75`} />
                <span className={`relative inline-flex rounded-full h-2 w-2 ${runningPillClasses.dot}`} />
              </span>
              <span className={`text-xs font-medium ${runningPillClasses.text}`}>
                {runningCount}
                <span className="hidden sm:inline"> running</span>
              </span>
            </div>
          )}
        </header>

        {/* Page content */}
        <main ref={mainRef} tabIndex={-1} className="focus:outline-none flex-1 overflow-y-auto main-scroll">
          <div className="max-w-7xl mx-auto px-4 lg:px-6 py-6 lg:py-8">
            <PageErrorBoundary key={location.pathname}>
              <Outlet />
            </PageErrorBoundary>
          </div>
        </main>
      </div>

      <ToastContainer />
    </div>
  );
}

export default Layout;
