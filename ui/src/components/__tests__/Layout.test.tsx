// Copyright Contributors to the kubeadp project
import { describe, it, expect } from 'vitest';
import { NAV_SECTIONS } from '../Layout';

describe('Layout navigation', () => {
  it('places Roles in the Configuration section, not at the bottom of System', () => {
    const configuration = NAV_SECTIONS.find((s) => s.id === 'configuration');
    expect(configuration).toBeTruthy();
    expect(configuration!.items.some((i) => i.to === '/roles')).toBe(true);
    // The old bottom "system" section must no longer exist.
    expect(NAV_SECTIONS.find((s) => s.id === 'system')).toBeUndefined();
  });
});
