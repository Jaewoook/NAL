import type { IncomingMessage } from 'node:http';
import { parseCookie } from 'cookie';
import { jwtVerify } from 'jose';

export interface OpenWebUIClaims {
  id: string;
  exp: number;
}

export async function verifyOpenWebUIJwt(
  token: string,
  secret: string,
  nowMs = Date.now()
): Promise<OpenWebUIClaims | null> {
  try {
    const key = new TextEncoder().encode(secret);
    const { payload } = await jwtVerify(token, key, {
      algorithms: ['HS256'],
      currentDate: new Date(nowMs),
    });

    const id = payload.id;
    const exp = payload.exp;
    if (
      typeof id !== 'string' ||
      id.trim().length === 0 ||
      typeof exp !== 'number' ||
      !Number.isFinite(exp) ||
      exp * 1000 <= nowMs
    ) {
      return null;
    }

    return { id: id.trim(), exp };
  } catch {
    return null;
  }
}

export function extractOpenWebUIToken(
  req: Pick<IncomingMessage, 'headers'> & { cookies?: Record<string, string | undefined> }
): string | null {
  if (req.cookies?.token && req.cookies.token.trim().length > 0) {
    return req.cookies.token.trim();
  }

  const cookieHeader = req.headers.cookie;
  if (typeof cookieHeader === 'string' && cookieHeader.length > 0) {
    try {
      const parsed = parseCookie(cookieHeader);
      if (parsed.token && parsed.token.trim().length > 0) {
        return parsed.token.trim();
      }
    } catch {
      // Ignore malformed cookie header
    }
  }

  const authHeader = req.headers.authorization;
  if (typeof authHeader === 'string') {
    const match = /^bearer\s+(.+)$/i.exec(authHeader.trim());
    if (match?.[1] && match[1].trim().length > 0) {
      return match[1].trim();
    }
  }

  return null;
}
