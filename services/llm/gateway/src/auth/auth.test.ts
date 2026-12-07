import { createHmac } from 'node:crypto';
import type { IncomingMessage } from 'node:http';
import net from 'node:net';
import { describe, expect, it, vi } from 'vitest';
import { extractClientIp } from './clientIp.js';
import { extractOpenWebUIToken, verifyOpenWebUIJwt } from './jwt.js';
import { SessionSigner } from './session.js';
import { createBypassTurnstileVerifier, createTurnstileVerifier } from './turnstile.js';

function base64url(buffer: Buffer): string {
  return buffer.toString('base64').replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

function createSignedJwt(
  header: Record<string, unknown>,
  payload: Record<string, unknown>,
  secret: string
): string {
  const encodedHeader = base64url(Buffer.from(JSON.stringify(header), 'utf8'));
  const encodedPayload = base64url(Buffer.from(JSON.stringify(payload), 'utf8'));
  const sig = base64url(
    createHmac('sha256', secret).update(`${encodedHeader}.${encodedPayload}`).digest()
  );
  return `${encodedHeader}.${encodedPayload}.${sig}`;
}

describe('JWT Verification', () => {
  const secret = 'test-secret-key';
  const nowMs = 1_700_000_000_000;
  const futureExp = Math.floor(nowMs / 1000) + 3600;
  const pastExp = Math.floor(nowMs / 1000) - 60;

  it('verifies valid HS256 JWT and rejects wrong secret, wrong alg, expired, missing id, opaque sk-', async () => {
    const valid = createSignedJwt(
      { alg: 'HS256', typ: 'JWT' },
      { id: 'user-123', exp: futureExp },
      secret
    );
    expect(await verifyOpenWebUIJwt(valid, secret, nowMs)).toEqual({
      id: 'user-123',
      exp: futureExp,
    });
    expect(await verifyOpenWebUIJwt(valid, 'wrong-secret', nowMs)).toBeNull();

    const algNone = createSignedJwt({ alg: 'none' }, { id: 'user-123', exp: futureExp }, secret);
    expect(await verifyOpenWebUIJwt(algNone, secret, nowMs)).toBeNull();

    const rs256 = createSignedJwt({ alg: 'RS256' }, { id: 'user-123', exp: futureExp }, secret);
    expect(await verifyOpenWebUIJwt(rs256, secret, nowMs)).toBeNull();

    const expired = createSignedJwt({ alg: 'HS256' }, { id: 'user-123', exp: pastExp }, secret);
    expect(await verifyOpenWebUIJwt(expired, secret, nowMs)).toBeNull();

    const missingId = createSignedJwt({ alg: 'HS256' }, { exp: futureExp }, secret);
    expect(await verifyOpenWebUIJwt(missingId, secret, nowMs)).toBeNull();

    expect(await verifyOpenWebUIJwt('sk-personal-key-12345', secret, nowMs)).toBeNull();
  });

  it('extracts token from cookie with precedence over Bearer header (case-insensitive)', () => {
    expect(extractOpenWebUIToken({ headers: { cookie: 'a=1; token=cookie-tok; b=2' } })).toBe(
      'cookie-tok'
    );
    expect(extractOpenWebUIToken({ headers: { authorization: 'bearer bearer-tok' } })).toBe(
      'bearer-tok'
    );
    expect(
      extractOpenWebUIToken({
        headers: { cookie: 'token=cookie-tok', authorization: 'Bearer bearer-tok' },
      })
    ).toBe('cookie-tok');
    expect(extractOpenWebUIToken({ headers: { cookie: 'bad=%E0%A4%A; token=ok' } })).toBe('ok');
  });
});

describe('SessionSigner', () => {
  const secret = 'session-secret';
  const windowSeconds = 10800;
  const verifyTtlSeconds = 3600;
  const signer = new SessionSigner(secret, windowSeconds, verifyTtlSeconds);

  it('preserves guestId across Turnstile session refresh inside 3-hour window', async () => {
    const t0 = 1_700_000_000_000;
    const { headerValue, session: s0 } = await signer.issueCookie(null, t0, true);

    expect(headerValue).toContain(`Max-Age=${windowSeconds}`);
    expect(headerValue).toContain('HttpOnly');
    expect(headerValue).toContain('Secure');
    expect(headerValue).toContain('Path=/guest-api');
    expect(s0.guestId).toMatch(/^[a-f0-9]{32}$/);

    const cookiePair = headerValue.split(';')[0] ?? '';
    const t61m = t0 + 61 * 60 * 1000;
    const parsedAt61m = await signer.parseCookie({ headers: { cookie: cookiePair } }, t61m);

    expect(parsedAt61m).not.toBeNull();
    expect(parsedAt61m?.guestId).toBe(s0.guestId);
    expect(signer.isVerified(parsedAt61m, t61m)).toBe(false);

    const { session: s1 } = await signer.issueCookie(parsedAt61m, t61m, true);
    expect(s1.guestId).toBe(s0.guestId);
    expect(signer.isVerified(s1, t61m)).toBe(true);
    expect(s1.verifiedUntil).toBe(Math.floor(t61m / 1000) + verifyTtlSeconds);
  });

  it('returns null for tampered cookie', async () => {
    const { headerValue } = await signer.issueCookie(null, 1_700_000_000_000, false);
    const rawCookie = (headerValue.split(';')[0] ?? '').slice('nal_guest_session='.length);
    const decoded = decodeURIComponent(rawCookie);
    const payload = decoded.split('.')[0] ?? '';
    const tampered = `${payload.slice(0, -1)}Z.invalidsig`;

    expect(
      await signer.parseCookie(
        { headers: { cookie: `nal_guest_session=${tampered}` } },
        1_700_000_000_000
      )
    ).toBeNull();
  });

  it('returns null once the 3-hour JWT exp has passed', async () => {
    const t0 = 1_700_000_000_000;
    const { headerValue } = await signer.issueCookie(null, t0, true);
    const cookiePair = headerValue.split(';')[0] ?? '';

    expect(await signer.parseCookie({ headers: { cookie: cookiePair } }, t0)).not.toBeNull();
    expect(
      await signer.parseCookie({ headers: { cookie: cookiePair } }, t0 + (windowSeconds + 1) * 1000)
    ).toBeNull();
  });
});

describe('TurnstileVerifier', () => {
  it('posts secret, response, and remoteip and validates success', async () => {
    const mockFetch = vi.fn<typeof fetch>(async (_input, init) => {
      const body = new URLSearchParams(String(init?.body ?? ''));
      expect(body.get('secret')).toBe('my-secret');
      expect(body.get('response')).toBe('my-token');
      expect(body.get('remoteip')).toBe('203.0.113.5');
      return new Response(JSON.stringify({ success: true }), { status: 200 });
    });

    const verifier = createTurnstileVerifier('my-secret', undefined, mockFetch);
    await expect(verifier.verify('my-token', '203.0.113.5')).resolves.toBeUndefined();
    expect(mockFetch).toHaveBeenCalledTimes(1);
  });

  it('rejects empty token, success:false, and non-200 HTTP', async () => {
    const failJson = vi.fn<typeof fetch>(
      async () => new Response(JSON.stringify({ success: false }), { status: 200 })
    );
    await expect(
      createTurnstileVerifier('s', undefined, failJson).verify('   ', '1.1.1.1')
    ).rejects.toThrow();
    await expect(
      createTurnstileVerifier('s', undefined, failJson).verify('tok', '1.1.1.1')
    ).rejects.toThrow();

    const failHttp = vi.fn<typeof fetch>(async () => new Response('err', { status: 500 }));
    await expect(
      createTurnstileVerifier('s', undefined, failHttp).verify('tok', '1.1.1.1')
    ).rejects.toThrow();

    await expect(createBypassTurnstileVerifier().verify('', '')).resolves.toBeUndefined();
  });
});

describe('extractClientIp', () => {
  it('honors CF-Connecting-IP and X-Forwarded-For only from trusted proxies', () => {
    const trusted = new net.BlockList();
    trusted.addSubnet('172.22.0.3', 32, 'ipv4');

    expect(
      extractClientIp(
        {
          headers: { 'cf-connecting-ip': '203.0.113.9' },
          socket: { remoteAddress: '172.22.0.3' } as IncomingMessage['socket'],
        },
        trusted
      )
    ).toBe('203.0.113.9');

    expect(
      extractClientIp(
        {
          headers: { 'cf-connecting-ip': '203.0.113.9' },
          socket: { remoteAddress: '::ffff:172.22.0.3' } as IncomingMessage['socket'],
        },
        trusted
      )
    ).toBe('203.0.113.9');

    // Walks right-to-left skipping trusted proxies, ignoring spoofed leftmost XFF
    expect(
      extractClientIp(
        {
          headers: { 'x-forwarded-for': '6.6.6.6, 198.51.100.7, 172.22.0.3' },
          socket: { remoteAddress: '172.22.0.3' } as IncomingMessage['socket'],
        },
        trusted
      )
    ).toBe('198.51.100.7');

    // Untrusted peer spoofing CF-Connecting-IP must be ignored
    expect(
      extractClientIp(
        {
          headers: { 'cf-connecting-ip': '1.2.3.4' },
          socket: { remoteAddress: '192.168.1.50' } as IncomingMessage['socket'],
        },
        trusted
      )
    ).toBe('192.168.1.50');
  });
});
