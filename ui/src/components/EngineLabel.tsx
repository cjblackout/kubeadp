import React from 'react';
import { engineDisplayName } from '../api/client';
import { resolveEngineLogoPath } from '../assets/engines/paths';

export interface EngineLogoProps {
  engine?: string | null;
  className?: string;
  /** Decorative by default when shown next to the engine name. */
  decorative?: boolean;
}

/**
 * Single-color engine logo sized to the surrounding text (1em) using currentColor.
 * Returns null for unknown engine identifiers.
 */
export function EngineLogo({ engine, className = '', decorative = true }: EngineLogoProps) {
  const path = resolveEngineLogoPath(engine);
  if (!path) return null;
  const label = engineDisplayName(engine);

  return (
    <svg
      fill="currentColor"
      fillRule="evenodd"
      viewBox="0 0 24 24"
      width="1em"
      height="1em"
      style={{ flex: 'none', lineHeight: 1 }}
      className={`shrink-0 ${className}`}
      {...(decorative ? { 'aria-hidden': true } : { role: 'img', 'aria-label': label })}
    >
      <path d={path} />
    </svg>
  );
}

export interface EngineLabelProps {
  engine?: string | null;
  className?: string;
}

/**
 * Renders the engine logo beside its canonical display name from engineDisplayName.
 * Unknown engines render their name without a logo.
 */
export function EngineLabel({ engine, className = '' }: EngineLabelProps) {
  const label = engineDisplayName(engine);
  const path = resolveEngineLogoPath(engine);

  return (
    <span className={`inline-flex items-center gap-1.5 whitespace-nowrap align-middle ${className}`}>
      {path && <EngineLogo engine={engine} decorative />}
      <span>{label}</span>
    </span>
  );
}

export default EngineLabel;
