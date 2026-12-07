import { randomBytes } from 'node:crypto';
import type { IncomingMessage } from 'node:http';
import { parseCookie, stringifySetCookie } from 'cookie';
import { jwtVerify, SignJWT } from 'jose';

export const GUEST_SESSION_COOKIE_NAME = 'nal_guest_session';

export interface GuestSession {
  guestId: string;
  issuedAt: number;
  verifiedUntil: number;
}

export interface GuestCookieOptions {
  maxAge: number;
  path: string;
  httpOnly: boolean;
  sameSite: 'lax';
  secure: boolean;
}

export class SessionSigner {
  private readonly secretKey: Uint8Array;
  private readonly windowSeconds: number;
  private readonly verifyTtlSeconds: number;

  constructor(secret: string, windowSeconds: number, verifyTtlSeconds: number) {
    this.secretKey = new TextEncoder().encode(secret);
    this.windowSeconds = windowSeconds;
    this.verifyTtlSeconds = verifyTtlSeconds;
  }

  async parseCookie(
    req: Pick<IncomingMessage, 'headers'> & { cookies?: Record<string, string | undefined> },
    nowMs: number = Date.now()
  ): Promise<GuestSession | null> {
    let cookieValue = req.cookies?.[GUEST_SESSION_COOKIE_NAME];
    if (!cookieValue && typeof req.headers.cookie === 'string' && req.headers.cookie.length > 0) {
      try {
        cookieValue = parseCookie(req.headers.cookie)[GUEST_SESSION_COOKIE_NAME];
      } catch {
        return null;
      }
    }

    if (!cookieValue || cookieValue.trim().length === 0) {
      return null;
    }

    try {
      const { payload } = await jwtVerify(cookieValue, this.secretKey, {
        algorithms: ['HS256'],
        requiredClaims: ['exp'],
        currentDate: new Date(nowMs),
      });

      const { guestId, issuedAt, verifiedUntil } = payload as {
        guestId?: unknown;
        issuedAt?: unknown;
        verifiedUntil?: unknown;
      };

      if (
        typeof guestId !== 'string' ||
        guestId.trim().length === 0 ||
        typeof issuedAt !== 'number' ||
        !Number.isFinite(issuedAt) ||
        typeof verifiedUntil !== 'number' ||
        !Number.isFinite(verifiedUntil)
      ) {
        return null;
      }

      return { guestId: guestId.trim(), issuedAt, verifiedUntil };
    } catch {
      return null;
    }
  }

  async issueCookie(
    existing: GuestSession | null,
    nowMs: number,
    secure: boolean
  ): Promise<{
    cookieValue: string;
    headerValue: string;
    cookieOptions: GuestCookieOptions;
    session: GuestSession;
  }> {
    const nowSec = Math.floor(nowMs / 1000);
    const guestId =
      existing && existing.guestId.trim().length > 0
        ? existing.guestId.trim()
        : randomBytes(16).toString('hex');
    const issuedAt = existing?.issuedAt ?? nowSec;
    const verifiedUntil = nowSec + this.verifyTtlSeconds;

    const session: GuestSession = { guestId, issuedAt, verifiedUntil };
    const cookieValue = await new SignJWT({ guestId, issuedAt, verifiedUntil })
      .setProtectedHeader({ alg: 'HS256' })
      .setExpirationTime(nowSec + this.windowSeconds)
      .sign(this.secretKey);

    const cookieOptions: GuestCookieOptions = {
      maxAge: this.windowSeconds,
      path: '/guest-api',
      httpOnly: true,
      sameSite: 'lax',
      secure,
    };

    const headerValue = stringifySetCookie({
      name: GUEST_SESSION_COOKIE_NAME,
      value: cookieValue,
      ...cookieOptions,
    });
    return { cookieValue, headerValue, cookieOptions, session };
  }

  isVerified(session: GuestSession | null, nowMs: number): boolean {
    return Boolean(session && session.verifiedUntil * 1000 > nowMs);
  }
}
