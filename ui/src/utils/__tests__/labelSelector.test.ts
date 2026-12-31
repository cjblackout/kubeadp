import { describe, expect, it } from 'vitest';
import { labelSelectorError } from '../labels';

describe('labelSelectorError', () => {
  it.each(['', 'app', '!app', 'app=x', 'app==x', 'app!=x', 'app=', 'kubeadp.io/agent=a,tier in (a, b)', 'x notin (y)'])('accepts "%s"', (v) => {
    expect(labelSelectorError(v)).toBeNull();
  });
  it.each(['a b', '=x', 'app=x,', 'app in a', 'app=x y', '-app=x'])('refuses "%s"', (v) => {
    expect(labelSelectorError(v)).toMatch(/label selector/);
  });
});
