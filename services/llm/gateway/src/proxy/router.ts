import fs from 'node:fs/promises';
import path from 'node:path';
import fastifyCookie from '@fastify/cookie';
import fastifyHttpProxy from '@fastify/http-proxy';
import Fastify, { type FastifyInstance } from 'fastify';
import { extractClientIp, isTrustedPeer } from '../auth/clientIp.js';
import { extractOpenWebUIToken, verifyOpenWebUIJwt } from '../auth/jwt.js';
import { type GuestApiDeps, registerGuestApiRoutes } from '../guest/handler.js';

const MIME_TYPES: Record<string, string> = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'application/javascript; charset=utf-8',
  '.mjs': 'application/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.ico': 'image/x-icon',
  '.json': 'application/json; charset=utf-8',
  '.woff2': 'font/woff2',
};

const CSP_HEADER =
  "default-src 'self'; script-src 'self' https://challenges.cloudflare.com; frame-src https://challenges.cloudflare.com; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; connect-src 'self'; font-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'";

function getContentType(filePath: string): string {
  const ext = path.extname(filePath).toLowerCase();
  return MIME_TYPES[ext] ?? 'application/octet-stream';
}

function isApiOrWsPath(pathname: string): boolean {
  return (
    pathname.startsWith('/api/') ||
    pathname === '/api' ||
    pathname.startsWith('/ws/') ||
    pathname === '/ws' ||
    pathname.startsWith('/ollama/') ||
    pathname.startsWith('/openai/') ||
    pathname === '/ollama' ||
    pathname === '/openai'
  );
}

export function createGatewayApp(deps: GuestApiDeps): FastifyInstance {
  const now = (): number => (deps.nowFn ? deps.nowFn() : Date.now());
  const staticRoot = path.resolve(deps.config.staticDir);

  const app = Fastify({
    logger: deps.config.appEnv !== 'test',
    bodyLimit: 64 * 1024,
    requestTimeout: 30_000,
    return503OnClosing: true,
    forceCloseConnections: true,
  });

  app.register(fastifyCookie);

  // Register Guest API routes BEFORE @fastify/http-proxy so /guest-api/* is owned exclusively by llm-gateway
  registerGuestApiRoutes(app, deps);

  app.register(fastifyHttpProxy, {
    upstream: deps.config.openWebUIUrl,
    websocket: true,
    http2: false,
    internalRewriteLocationHeader: false,
    replyOptions: {
      timeout: 120_000,
      rewriteRequestHeaders: (request, headers) => {
        const clientIp = extractClientIp(request.raw, deps.config.trustedProxyBlockList);
        const trusted = isTrustedPeer(request.raw, deps.config.trustedProxyBlockList);
        const next = { ...headers };
        if (!trusted) {
          delete next['x-forwarded-for'];
          delete next['x-forwarded-host'];
          delete next['x-forwarded-proto'];
          delete next['x-forwarded-port'];
          delete next['x-real-ip'];
          delete next['cf-connecting-ip'];
        }
        next['x-forwarded-for'] = clientIp;
        return next;
      },
      rewriteHeaders: (headers, req) => {
        const rawPath = (req?.url ?? '').split('?')[0] ?? '';
        if (rawPath === '/oauth/oidc/login' || rawPath === '/oauth/oidc/callback') {
          return { ...headers, 'cache-control': 'no-store' };
        }
        return headers;
      },
    },
    preHandler: async (req, reply) => {
      let pathname: string;
      try {
        pathname = new URL(req.url, 'http://localhost').pathname;
      } catch {
        return reply.code(400).send({ error: 'Bad Request' });
      }
      const rawPath = req.url.split('?')[0] ?? '';
      const isGetOrHead = req.method === 'GET' || req.method === 'HEAD';

      const token = extractOpenWebUIToken(req);
      const claims = token
        ? await verifyOpenWebUIJwt(token, deps.config.webUISecretKey, now())
        : null;

      // Case 1: Authenticated NAL user -> transparent proxy (HTTP, SSE, WebSocket) to Open WebUI at /
      if (claims !== null && token !== null) {
        // If the verified token came via Authorization: Bearer (no session cookie), mirror it
        // into the cookie header so @fastify/http-proxy's WebSocket client forwards the
        // verified session token to Open WebUI on upgrades.
        if (req.headers.upgrade?.toLowerCase() === 'websocket' && !req.cookies?.token) {
          req.headers.cookie = req.headers.cookie
            ? `${req.headers.cookie}; token=${encodeURIComponent(token)}`
            : `token=${encodeURIComponent(token)}`;
        }
        return;
      }

      // Case 2: Unauthenticated WebSocket upgrades are strictly rejected before proxying
      if (req.headers.upgrade?.toLowerCase() === 'websocket') {
        return reply.code(401).header('Connection', 'close').send({ error: 'Unauthorized' });
      }

      // Case 3: Unauthenticated OAuth allowlist ONLY (strict raw path prevents parser differentials)
      if (
        req.method === 'GET' &&
        (rawPath === '/oauth/oidc/login' || rawPath === '/oauth/oidc/callback')
      ) {
        return;
      }

      // Case 4: Unauthenticated GET/HEAD /auth (e.g. post Sign-Out) -> land cleanly in Guest Mode
      if (isGetOrHead && rawPath === '/auth') {
        return reply.redirect('/');
      }

      // Case 5: Guest UI static assets at / and /guest-assets/*
      if (isGetOrHead && (rawPath === '/' || rawPath.startsWith('/guest-assets/'))) {
        let targetPath: string;
        if (rawPath === '/') {
          targetPath = path.join(staticRoot, 'index.html');
        } else {
          let decodedRel: string;
          try {
            decodedRel = decodeURIComponent(rawPath.slice('/guest-assets/'.length));
          } catch {
            return reply.code(404).send(req.method === 'HEAD' ? '' : { error: 'Not Found' });
          }
          const resolved = path.resolve(staticRoot, decodedRel);
          if (!resolved.startsWith(`${staticRoot}${path.sep}`)) {
            return reply.code(404).send(req.method === 'HEAD' ? '' : { error: 'Not Found' });
          }
          targetPath = resolved;
        }

        reply
          .header('Content-Security-Policy', CSP_HEADER)
          .header('X-Content-Type-Options', 'nosniff')
          .header('Referrer-Policy', 'no-referrer')
          .header('Permissions-Policy', 'camera=(), microphone=(), geolocation=()');

        try {
          const stat = await fs.stat(targetPath);
          if (!stat.isFile()) {
            return reply.code(404).send(req.method === 'HEAD' ? '' : 'Not Found');
          }
          reply
            .header('Content-Type', getContentType(targetPath))
            .header(
              'Cache-Control',
              rawPath === '/' ? 'no-cache' : 'public, max-age=31536000, immutable'
            );
          if (req.method === 'HEAD') {
            reply.header('Content-Length', String(stat.size));
            return reply.code(200).send('');
          }
          const buffer = await fs.readFile(targetPath);
          return reply.code(200).send(buffer);
        } catch {
          return reply.code(404).send(req.method === 'HEAD' ? '' : 'Not Found');
        }
      }

      // Case 6: Block all other unauthenticated Open WebUI API/WS routes
      if (isApiOrWsPath(pathname) || isApiOrWsPath(rawPath)) {
        return reply.code(401).send({ error: 'Unauthorized' });
      }

      // Case 7: All other unauthenticated browser paths redirect to Guest Mode
      return reply.redirect('/');
    },
  });

  return app;
}
