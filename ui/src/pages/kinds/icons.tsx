// Copyright Contributors to the kubeadp project

import React from 'react';

/** Small shared tab-bar icons. Stroke-based, sized to the current font. */
type P = { className?: string };

function base(className: string | undefined, children: React.ReactNode) {
  return (
    <svg
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.8}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      className={className ?? 'h-4 w-4'}
    >
      {children}
    </svg>
  );
}

export function iconGrid({ className }: P = {}) {
  return base(className, (
    <>
      <rect x="3" y="3" width="7" height="7" rx="1" />
      <rect x="14" y="3" width="7" height="7" rx="1" />
      <rect x="3" y="14" width="7" height="7" rx="1" />
      <rect x="14" y="14" width="7" height="7" rx="1" />
    </>
  ));
}
export function iconGear({ className }: P = {}) {
  return base(className, (
    <>
      <circle cx="12" cy="12" r="3" />
      <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z" />
    </>
  ));
}
export function iconFolder({ className }: P = {}) {
  return base(className, (
    <path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7z" />
  ));
}
export function iconMonitor({ className }: P = {}) {
  return base(className, (
    <>
      <rect x="2" y="4" width="20" height="13" rx="2" />
      <path d="M8 21h8M12 17v4" />
    </>
  ));
}
export function iconFile({ className }: P = {}) {
  return base(className, (
    <path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8l-5-5zM14 3v5h5" />
  ));
}
export function iconTerminal({ className }: P = {}) {
  return base(className, (
    <>
      <path d="M4 17l6-5-6-5M12 17h8" />
    </>
  ));
}
export function iconLog({ className }: P = {}) {
  return base(className, (
    <>
      <path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8l-5-5z" />
      <path d="M9 12h6M9 16h6" />
    </>
  ));
}
export function iconList({ className }: P = {}) {
  return base(className, (
    <>
      <path d="M8 6h13M8 12h13M8 18h13" />
      <path d="M3 6h.01M3 12h.01M3 18h.01" />
    </>
  ));
}
export function iconLock({ className }: P = {}) {
  return base(className, (
    <>
      <rect x="4" y="11" width="16" height="10" rx="2" />
      <path d="M8 11V7a4 4 0 0 1 8 0v4" />
    </>
  ));
}
export function iconClock({ className }: P = {}) {
  return base(className, (
    <>
      <circle cx="12" cy="12" r="9" />
      <path d="M12 7v5l3 2" />
    </>
  ));
}
export function iconRobot({ className }: P = {}) {
  return base(className, (
    <>
      <rect x="4" y="8" width="16" height="11" rx="2" />
      <path d="M12 8V4M9 13h.01M15 13h.01M9 17h6" />
      <circle cx="12" cy="4" r="1" />
    </>
  ));
}
export function iconFilePlus({ className }: P = {}) {
  return base(className, (
    <>
      <path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8l-5-5zM14 3v5h5" />
      <path d="M12 12v6M9 15h6" />
    </>
  ));
}
export function iconWrench({ className }: P = {}) {
  return base(className, (
    <path d="M14.5 6.5a4 4 0 0 1 5-5L17 4l-1 3 3 1 2.5-2.5a4 4 0 0 1-5 5L13 12l-1-1 2.5-4.5zM6 14l9-9 4 4-9 9-5 1-1-5z" />
  ));
}
export function iconDiff({ className }: P = {}) {
  return base(className, (
    <>
      <path d="M12 3v18M3 12h18" />
      <path d="M8 8l4-4 4 4M8 16l4 4 4-4" />
    </>
  ));
}
