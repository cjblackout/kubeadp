import { describe, expect, it } from 'vitest';
import { addressError } from '../address';

describe('addressError', () => {
  it.each(['10.0.0.0/8', '192.168.1.1', '::1', 'fe80::/10', '2001:db8:0:0:0:0:0:1', '0.0.0.0/0'])('accepts %s', (v) => {
    expect(addressError(v)).toBeNull();
  });
  it.each(['abc', '10.0.0', '10.0.0.0/33', '256.1.1.1', '1::2::3', 'fe80::/129', '10.0.0.0/', '10.0.0.0/8/1', '1:2:3'])('refuses %s', (v) => {
    expect(addressError(v)).toMatch(/CIDR/);
  });
});
