// Copyright Contributors to the kubeadp project

import React from 'react';
import { detailIconButtonBox } from './EditIconButton';

const iconProps = {
  className: 'w-4 h-4',
  viewBox: '0 0 24 24',
  fill: 'none',
  stroke: 'currentColor',
  strokeWidth: 2,
  strokeLinecap: 'round',
  strokeLinejoin: 'round',
  'aria-hidden': true,
} as const;

const tones = {
  neutral: 'border-stone-200 bg-white text-stone-700 hover:bg-stone-50',
  warning: 'border-amber-200 bg-amber-50 text-amber-700 hover:bg-amber-100',
  success: 'border-emerald-200 bg-emerald-50 text-emerald-700 hover:bg-emerald-100',
  danger: 'border-red-200 bg-red-50 text-red-600 hover:bg-red-100',
  active: 'border-primary-300 bg-primary-50 text-primary-700 hover:bg-primary-100',
};

export const DeleteIcon = () => (
  <svg {...iconProps}>
    <path d="M3 6h18M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2m3 0v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6M10 11v6M14 11v6" />
  </svg>
);
export const PauseIcon = () => (
  <svg {...iconProps}>
    <path d="M8 5v14M16 5v14" />
  </svg>
);
export const PlayIcon = () => (
  <svg {...iconProps}>
    <path d="M7 4.5v15l12-7.5z" />
  </svg>
);
export const StopIcon = () => (
  <svg {...iconProps}>
    <rect x="6" y="6" width="12" height="12" rx="1" />
  </svg>
);
export const LinkIcon = () => (
  <svg {...iconProps}>
    <path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71" />
  </svg>
);
export const RestartIcon = () => (
  <svg {...iconProps}>
    <path d="M23 4v6h-6M20.49 15a9 9 0 1 1-2.12-9.36L23 10" />
  </svg>
);
export const ShareIcon = () => (
  <svg {...iconProps}>
    <circle cx="18" cy="5" r="3" />
    <circle cx="6" cy="12" r="3" />
    <circle cx="18" cy="19" r="3" />
    <path d="m8.59 13.51 6.83 3.98M15.41 6.51l-6.82 3.98" />
  </svg>
);

interface IconButtonProps {
  label: string;
  onClick: () => void;
  disabled?: boolean;
}

/** An icon button of a detail header, the same box as Raw and Edit. */
export function ActionIconButton({
  label,
  onClick,
  disabled,
  tone = 'neutral',
  pressed,
  children,
}: IconButtonProps & { tone?: keyof typeof tones; pressed?: boolean; children: React.ReactNode }) {
  return (
    <button
      type="button"
      onClick={onClick}
      disabled={disabled}
      title={label}
      aria-label={label}
      aria-pressed={pressed}
      className={`${detailIconButtonBox} ${pressed ? tones.active : tones[tone]} disabled:opacity-50 disabled:cursor-not-allowed`}
    >
      {children}
    </button>
  );
}

export function DeleteIconButton({ label = 'Delete', ...props }: Omit<IconButtonProps, 'label'> & { label?: string }) {
  return (
    <ActionIconButton label={label} tone="danger" {...props}>
      <DeleteIcon />
    </ActionIconButton>
  );
}

/** Play icon to run a cron job now; not green, which is Resume beside it. */
export function PlayIconButton({ label = 'Run Now', ...props }: Omit<IconButtonProps, 'label'> & { label?: string }) {
  return (
    <ActionIconButton label={label} {...props}>
      <PlayIcon />
    </ActionIconButton>
  );
}

/** Share icon for a link others without an account can open. */
export function ShareIconButton({ label = 'Share', ...props }: Omit<IconButtonProps, 'label'> & { label?: string }) {
  return (
    <ActionIconButton label={label} {...props}>
      <ShareIcon />
    </ActionIconButton>
  );
}

/** Pause icon to suspend, play icon to resume. */
export function SuspendIconButton({ suspended, ...props }: Omit<IconButtonProps, 'label'> & { suspended: boolean }) {
  return (
    <ActionIconButton label={suspended ? 'Resume' : 'Suspend'} tone={suspended ? 'success' : 'warning'} {...props}>
      {suspended ? <PlayIcon /> : <PauseIcon />}
    </ActionIconButton>
  );
}
