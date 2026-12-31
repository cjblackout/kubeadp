const octet = '(25[0-5]|2[0-4]\\d|1\\d\\d|[1-9]?\\d)';
const IPV4 = new RegExp(`^${octet}(\\.${octet}){3}$`);

function isIPv6(address: string): boolean {
  if (!/^[0-9a-f:]+$/i.test(address) || !address.includes(':')) return false;
  const halves = address.split('::');
  if (halves.length > 2) return false;
  const groups = halves.flatMap((h) => (h ? h.split(':') : []));
  if (groups.some((g) => !/^[0-9a-f]{1,4}$/i.test(g))) return false;
  return halves.length === 2 ? groups.length < 8 : groups.length === 8;
}

/** The message for a value that is neither an IP address nor a CIDR range; null when it is one. */
export function addressError(value: string): string | null {
  const [address, prefix, ...rest] = value.split('/');
  const v4 = IPV4.test(address);
  const prefixOk = prefix === undefined || (/^\d{1,3}$/.test(prefix) && Number(prefix) <= (v4 ? 32 : 128));
  if (rest.length === 0 && prefixOk && (v4 || isIPv6(address))) return null;
  return 'Not an IP address or CIDR range, for example 10.0.0.0/8.';
}
