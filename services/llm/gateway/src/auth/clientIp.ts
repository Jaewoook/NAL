import type { IncomingMessage } from 'node:http';
import net from 'node:net';

function normalizeIp(raw: string): string {
  const trimmed = raw.trim();
  if (trimmed.startsWith('::ffff:')) {
    const mapped = trimmed.slice(7);
    if (net.isIP(mapped) === 4) {
      return mapped;
    }
  }
  return trimmed;
}

export function isTrustedPeer(
  req: Pick<IncomingMessage, 'socket'>,
  trustedProxies: net.BlockList
): boolean {
  const peerIp = normalizeIp(req.socket?.remoteAddress ?? '127.0.0.1');
  const family = net.isIP(peerIp);
  return family !== 0 && trustedProxies.check(peerIp, family === 4 ? 'ipv4' : 'ipv6');
}

export function extractClientIp(
  req: Pick<IncomingMessage, 'headers' | 'socket'>,
  trustedProxies: net.BlockList
): string {
  const peerIp = normalizeIp(req.socket?.remoteAddress ?? '127.0.0.1');

  if (isTrustedPeer(req, trustedProxies)) {
    const cfConnectingIp = req.headers['cf-connecting-ip'];
    if (typeof cfConnectingIp === 'string') {
      const candidate = normalizeIp(cfConnectingIp);
      if (net.isIP(candidate) !== 0) {
        return candidate;
      }
    }

    const xff = req.headers['x-forwarded-for'];
    if (typeof xff === 'string') {
      const parts = xff
        .split(',')
        .map((part) => normalizeIp(part))
        .filter((part) => net.isIP(part) !== 0);
      // Walk right-to-left to find the first untrusted hop appended by our reverse proxy
      for (let i = parts.length - 1; i >= 0; i -= 1) {
        const candidate = parts[i];
        if (!candidate) {
          continue;
        }
        const candFamily = net.isIP(candidate);
        if (
          candFamily !== 0 &&
          !trustedProxies.check(candidate, candFamily === 4 ? 'ipv4' : 'ipv6')
        ) {
          return candidate;
        }
      }
    }
  }

  return peerIp;
}
