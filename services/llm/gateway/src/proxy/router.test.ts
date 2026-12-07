import { createHmac } from 'node:crypto';
import fs from 'node:fs/promises';
import http from 'node:http';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';
import { WebSocket, WebSocketServer } from 'ws';
import { SessionSigner } from '../auth/session.js';
import { parseTrustedProxyBlockList, type RuntimeConfig } from '../config/config.js';
import { QuotaTracker } from '../quota/tracker.js';
import { createGatewayApp } from './router.js';

function base64url(buf: Buffer): string {
  return buf.toString('base64').replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

function signJwt(payload: Record<string, unknown>, secret: string): string {
  const header = base64url(Buffer.from(JSON.stringify({ alg: 'HS256', typ: 'JWT' })));
  const body = base64url(Buffer.from(JSON.stringify(payload)));
  const sig = base64url(createHmac('sha256', secret).update(`${header}.${body}`).digest());
  return `${header}.${body}.${sig}`;
}

describe('Gateway Edge Router & Open WebUI Proxy', () => {
  const webUISecret = 'super-webui-secret';
  let openWebUIHits: string[] = [];
  let lastProxiedHeaders: http.IncomingHttpHeaders = {};
  let wsUpgrades = 0;
  let mockOpenWebUI: http.Server;
  let mockOpenWebUIUrl = '';
  let staticDir = '';
  let gatewayUrl = '';
  let gatewayPort = 0;
  let app: ReturnType<typeof createGatewayApp>;

  beforeAll(async () => {
    staticDir = await fs.mkdtemp(path.join(os.tmpdir(), 'llm-gw-static-'));
    await fs.writeFile(path.join(staticDir, 'index.html'), '<html><body>Guest UI</body></html>');
    await fs.mkdir(path.join(staticDir, 'assets'), { recursive: true });
    await fs.writeFile(path.join(staticDir, 'assets', 'app.js'), 'console.log("guest");');

    mockOpenWebUI = http.createServer((req, res) => {
      lastProxiedHeaders = req.headers;
      openWebUIHits.push(`${req.method ?? 'GET'} ${req.url ?? '/'}`);
      if (req.url === '/oauth/oidc/login') {
        res.writeHead(302, {
          Location: 'https://auth.jaewook.dev/authorize',
          'Set-Cookie': 'oauth_state=abc; HttpOnly; Path=/',
        });
        res.end();
        return;
      }
      if (req.url === '/oauth/oidc/callback?code=123') {
        res.writeHead(302, {
          Location: '/',
          'Set-Cookie': 'token=signed-session; HttpOnly; Path=/',
        });
        res.end();
        return;
      }
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({ proxied: true, path: req.url }));
    });

    const mockWss = new WebSocketServer({ noServer: true });
    mockOpenWebUI.on('upgrade', (req, socket, head) => {
      wsUpgrades += 1;
      mockWss.handleUpgrade(req, socket, head, (ws: WebSocket) => {
        ws.send('hello-ws');
        ws.close();
      });
    });

    await new Promise<void>((resolve) => {
      mockOpenWebUI.listen(0, '127.0.0.1', () => resolve());
    });
    const owAddr = mockOpenWebUI.address();
    const owPort = typeof owAddr === 'object' && owAddr ? owAddr.port : 0;
    mockOpenWebUIUrl = `http://127.0.0.1:${owPort}`;

    const config: RuntimeConfig = {
      listenHost: '127.0.0.1',
      listenPort: 0,
      openWebUIUrl: mockOpenWebUIUrl,
      aiGatewayUrl: 'http://127.0.0.1:4000',
      guestApiKey: 'sk-openwebui-guest',
      webUISecretKey: webUISecret,
      guestSessionSecret: 'guest-secret',
      turnstileSiteKey: 'site-key',
      turnstileSecretKey: 'secret-key',
      appEnv: 'test',
      turnstileBypassDev: false,
      guestSessionTtlMinutes: 60,
      trustedProxyBlockList: parseTrustedProxyBlockList('172.22.0.3/32'),
      staticDir,
      policy: {
        window_seconds: 10800,
        ip_quota_multiplier: 2,
        burst_rpm: 4,
        global_max_concurrent_chats: 3,
        main_models: [
          {
            id: 'Qwen 3.8 Flash Next (4Bit)',
            display_name: 'Qwen 3.8 Flash Next',
            supports_vision: true,
          },
        ],
        fallback_model: { id: 'Qwen 4 35B A3B (4Bit)', disable_thinking: true },
        tier1: {
          max_messages: 12,
          max_tokens: 2048,
          max_context_messages: 10,
          max_context_chars: 16000,
        },
        tier2: {
          max_messages: 18,
          max_tokens: 1024,
          max_context_messages: 6,
          max_context_chars: 8000,
        },
        web_search: {
          enabled: true,
          max_per_window: 5,
          global_max_per_10m: 15,
          max_results: 5,
          searxng_url: 'http://searxng:8080/search',
        },
        image_upload: {
          enabled: true,
          max_per_window: 5,
          max_bytes: 5 * 1024 * 1024,
          max_dimension: 1024,
          max_source_dimension: 8192,
          max_source_pixels: 8192,
        },
        image_gen: {
          enabled: false,
          model: '',
          max_per_window: 3,
          global_max_concurrent: 1,
          max_prompt_chars: 500,
        },
      },
    };

    app = createGatewayApp({
      config,
      signer: new SessionSigner(config.guestSessionSecret, 10800, 3600),
      turnstile: { verify: vi.fn(async () => undefined) },
      tracker: new QuotaTracker(config.policy),
      searcher: { search: vi.fn(async () => []) },
    });

    gatewayUrl = await app.listen({ host: '127.0.0.1', port: 0 });
    gatewayPort = Number(new URL(gatewayUrl).port);
  });

  afterAll(async () => {
    mockOpenWebUI.closeAllConnections();
    await new Promise<void>((resolve) => mockOpenWebUI.close(() => resolve()));
    app.server.closeAllConnections();
    await app.close();
    await fs.rm(staticDir, { recursive: true, force: true });
  });

  it('proxies valid HS256 cookie and Bearer JWT requests to Open WebUI', async () => {
    openWebUIHits = [];
    const validJwt = signJwt(
      { id: 'user-1', exp: Math.floor(Date.now() / 1000) + 3600 },
      webUISecret
    );

    const cookieRes = await fetch(`${gatewayUrl}/api/v1/chats`, {
      headers: { Cookie: `token=${validJwt}` },
    });
    expect(cookieRes.status).toBe(200);
    expect(await cookieRes.json()).toEqual({ proxied: true, path: '/api/v1/chats' });

    const bearerRes = await fetch(`${gatewayUrl}/api/v1/models`, {
      headers: { Authorization: `Bearer ${validJwt}` },
    });
    expect(bearerRes.status).toBe(200);
    expect(openWebUIHits).toEqual(['GET /api/v1/chats', 'GET /api/v1/models']);
  });

  it('blocks unauthenticated, expired, and opaque sk-... requests on /api/* and WS upgrade without contacting Open WebUI', async () => {
    openWebUIHits = [];
    wsUpgrades = 0;
    const expiredJwt = signJwt(
      { id: 'user-1', exp: Math.floor(Date.now() / 1000) - 60 },
      webUISecret
    );
    const invalidHeaderCases: Array<Record<string, string>> = [
      {},
      { Cookie: `token=${expiredJwt}` },
      { Authorization: 'Bearer sk-personal-openwebui-key' },
    ];

    for (const headers of invalidHeaderCases) {
      const res = await fetch(`${gatewayUrl}/api/v1/chats`, { headers });
      expect(res.status).toBe(401);
    }

    const ollamaRes = await fetch(`${gatewayUrl}/ollama/api/tags`);
    expect(ollamaRes.status).toBe(401);

    // Unauthenticated WebSocket upgrade must receive 401 and NEVER reach mockOpenWebUI
    const wsKey = Buffer.from('1234567890123456').toString('base64');
    const wsUnauthResponse = await new Promise<string>((resolve) => {
      const sock = net.connect(gatewayPort, '127.0.0.1', () => {
        sock.write(
          `GET /ws/socket.io/ HTTP/1.1\r\nHost: llm.jaewook.dev\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: ${wsKey}\r\nSec-WebSocket-Version: 13\r\n\r\n`
        );
      });
      let data = '';
      sock.on('data', (chunk) => {
        data += chunk.toString('utf8');
        if (data.includes('\r\n\r\n')) {
          sock.destroy();
        }
      });
      sock.on('close', () => resolve(data));
    });
    expect(wsUnauthResponse).toContain('HTTP/1.1 401');
    expect(openWebUIHits).toHaveLength(0);
    expect(wsUpgrades).toBe(0);

    // Authenticated WebSocket upgrade must reach mockOpenWebUI and relay messages
    const validJwt = signJwt(
      { id: 'user-1', exp: Math.floor(Date.now() / 1000) + 3600 },
      webUISecret
    );
    const wsMessage = await new Promise<string>((resolve, reject) => {
      const ws = new WebSocket(`ws://127.0.0.1:${gatewayPort}/ws/socket.io/`, {
        headers: { Cookie: `token=${validJwt}` },
      });
      let received = '';
      ws.on('message', (data: Buffer) => {
        received = data.toString('utf8');
      });
      ws.on('close', () => resolve(received));
      ws.on('error', reject);
    });
    expect(wsMessage).toBe('hello-ws');
    expect(wsUpgrades).toBe(1);
  });

  it('serves Guest UI with strict CSP on unauthenticated or expired-cookie GET / and /guest-assets/*', async () => {
    openWebUIHits = [];
    const expiredJwt = signJwt(
      { id: 'user-1', exp: Math.floor(Date.now() / 1000) - 10 },
      webUISecret
    );

    const rootRes = await fetch(`${gatewayUrl}/`, {
      headers: { Cookie: `token=${expiredJwt}` },
    });
    expect(rootRes.status).toBe(200);
    expect(await rootRes.text()).toContain('Guest UI');
    expect(rootRes.headers.get('content-security-policy')).toContain("object-src 'none'");
    expect(rootRes.headers.get('content-security-policy')).toContain("frame-ancestors 'none'");
    expect(rootRes.headers.get('x-content-type-options')).toBe('nosniff');
    expect(rootRes.headers.get('referrer-policy')).toBe('no-referrer');

    const assetRes = await fetch(`${gatewayUrl}/guest-assets/assets/app.js`);
    expect(assetRes.status).toBe(200);
    expect(assetRes.headers.get('content-type')).toContain('javascript');

    // Path traversal blocked (using encoded slash so client does not normalize before hitting gateway)
    const traversalRes = await fetch(`${gatewayUrl}/guest-assets/%2e%2e%2fpackage.json`, {
      redirect: 'manual',
    });
    expect(traversalRes.status).toBe(404);
    expect(openWebUIHits).toHaveLength(0);
  });

  it('allows unauthenticated OAuth login/callback and redirects GET /auth and /admin to /', async () => {
    openWebUIHits = [];
    const loginRes = await fetch(`${gatewayUrl}/oauth/oidc/login`, { redirect: 'manual' });
    expect(loginRes.status).toBe(302);
    expect(loginRes.headers.get('location')).toBe('https://auth.jaewook.dev/authorize');
    expect(loginRes.headers.get('set-cookie')).toContain('oauth_state=abc');
    expect(loginRes.headers.get('cache-control')).toBe('no-store');

    const cbRes = await fetch(`${gatewayUrl}/oauth/oidc/callback?code=123`, { redirect: 'manual' });
    expect(cbRes.status).toBe(302);
    expect(cbRes.headers.get('set-cookie')).toContain('token=signed-session');

    const authRes = await fetch(`${gatewayUrl}/auth`, { redirect: 'manual' });
    expect(authRes.status).toBe(302);
    expect(authRes.headers.get('location')).toBe('/');

    const adminRes = await fetch(`${gatewayUrl}/admin`, { redirect: 'manual' });
    expect(adminRes.status).toBe(302);
    expect(adminRes.headers.get('location')).toBe('/');

    expect(openWebUIHits).toEqual(['GET /oauth/oidc/login', 'GET /oauth/oidc/callback?code=123']);
  });

  it('strips spoofed forwarding headers from untrusted peers and sets x-forwarded-for from the socket', async () => {
    openWebUIHits = [];
    lastProxiedHeaders = {};
    const validJwt = signJwt(
      { id: 'user-1', exp: Math.floor(Date.now() / 1000) + 3600 },
      webUISecret
    );

    const res = await fetch(`${gatewayUrl}/api/v1/chats`, {
      headers: {
        Cookie: `token=${validJwt}`,
        'X-Forwarded-For': '6.6.6.6',
        'CF-Connecting-IP': '7.7.7.7',
      },
    });
    expect(res.status).toBe(200);
    expect(lastProxiedHeaders['cf-connecting-ip']).toBeUndefined();
    expect(lastProxiedHeaders['x-forwarded-for']).toBe('127.0.0.1');
  });

  it('serves Guest UI with 200 and CSP on unauthenticated HEAD / and HEAD /guest-assets/*', async () => {
    openWebUIHits = [];

    const headRoot = await fetch(`${gatewayUrl}/`, { method: 'HEAD' });
    expect(headRoot.status).toBe(200);
    expect(headRoot.headers.get('content-security-policy')).toContain("object-src 'none'");
    expect(await headRoot.text()).toBe('');

    const headAsset = await fetch(`${gatewayUrl}/guest-assets/assets/app.js`, {
      method: 'HEAD',
    });
    expect(headAsset.status).toBe(200);
    expect(headAsset.headers.get('content-security-policy')).toContain("object-src 'none'");
    expect(headAsset.headers.get('content-type')).toContain('javascript');
    expect(await headAsset.text()).toBe('');

    expect(openWebUIHits).toHaveLength(0);
  });

  it('proxies authenticated WebSocket upgrade using Authorization: Bearer without a Cookie header', async () => {
    const validJwt = signJwt(
      { id: 'user-1', exp: Math.floor(Date.now() / 1000) + 3600 },
      webUISecret
    );
    const upgradesBefore = wsUpgrades;

    const wsMessage = await new Promise<string>((resolve, reject) => {
      const ws = new WebSocket(`ws://127.0.0.1:${gatewayPort}/ws/socket.io/`, {
        headers: { Authorization: `Bearer ${validJwt}` },
      });
      let received = '';
      ws.on('message', (data: Buffer) => {
        received = data.toString('utf8');
      });
      ws.on('close', () => resolve(received));
      ws.on('error', reject);
    });
    expect(wsMessage).toBe('hello-ws');
    expect(wsUpgrades).toBe(upgradesBefore + 1);
  });
});
