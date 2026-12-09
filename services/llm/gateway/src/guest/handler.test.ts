import fastifyCookie from '@fastify/cookie';
import Fastify from 'fastify';
import sharp from 'sharp';
import { describe, expect, it, vi } from 'vitest';
import { SessionSigner } from '../auth/session.js';
import type { TurnstileVerifier } from '../auth/turnstile.js';
import { parseTrustedProxyBlockList, type RuntimeConfig } from '../config/config.js';
import { QuotaTracker } from '../quota/tracker.js';
import type { Searcher } from '../search/searxng.js';
import { registerGuestApiRoutes } from './handler.js';

function createTestConfig(
  overrides?: Partial<RuntimeConfig['policy']['image_gen']>
): RuntimeConfig {
  return {
    listenHost: '127.0.0.1',
    listenPort: 0,
    openWebUIUrl: 'http://127.0.0.1:9999',
    aiGatewayUrl: 'http://aigateway.test:4000',
    guestApiKey: 'sk-openwebui-guest',
    webUISecretKey: 'webui-secret',
    guestSessionSecret: 'guest-session-secret',
    turnstileSiteKey: 'site-key-123',
    turnstileSecretKey: 'secret-key-123',
    appEnv: 'test',
    turnstileBypassDev: false,
    guestSessionTtlMinutes: 60,
    trustedProxyBlockList: parseTrustedProxyBlockList('172.22.0.3/32'),
    staticDir: './dist/public',
    policy: {
      window_seconds: 10800,
      ip_quota_multiplier: 2,
      burst_rpm: 100,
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
        max_results: 5,
        searxng_url: 'http://searxng:8080/search',
      },
      image_upload: {
        enabled: true,
        max_per_window: 5,
        max_bytes: 5 * 1024 * 1024,
        max_dimension: 1024,
        max_source_dimension: 4096,
        max_source_pixels: 4096,
      },
      image_gen: {
        enabled: false,
        model: 'flux-local',
        max_per_window: 3,
        global_max_concurrent: 1,
        max_prompt_chars: 500,
        ...overrides,
      },
    },
  };
}

function makeSseResponse(lines: string[]): Response {
  const encoder = new TextEncoder();
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      for (const line of lines) {
        controller.enqueue(encoder.encode(`${line}\n`));
      }
      controller.close();
    },
  });
  return new Response(stream, {
    status: 200,
    headers: { 'Content-Type': 'text/event-stream' },
  });
}

function parseSseEvents(raw: string): Array<{ event: string; data: unknown }> {
  const events: Array<{ event: string; data: unknown }> = [];
  for (const block of raw.split('\n\n')) {
    const trimmed = block.trim();
    if (!trimmed) {
      continue;
    }
    let event = '';
    let dataStr = '';
    for (const line of trimmed.split('\n')) {
      if (line.startsWith('event:')) {
        event = line.slice(6).trim();
      } else if (line.startsWith('data:')) {
        dataStr = line.slice(5).trim();
      }
    }
    if (event) {
      events.push({ event, data: dataStr ? JSON.parse(dataStr) : null });
    }
  }
  return events;
}

describe('Guest API routes', () => {
  it('serves /guest-api/health and /guest-api/config with live quota snapshot', async () => {
    const config = createTestConfig();
    const app = Fastify({ logger: false });
    await app.register(fastifyCookie);
    const signer = new SessionSigner(config.guestSessionSecret, 10800, 3600);
    const turnstile: TurnstileVerifier = { verify: vi.fn(async () => undefined) };
    const tracker = new QuotaTracker(config.policy);
    const searcher: Searcher = { search: vi.fn(async () => []) };

    registerGuestApiRoutes(app, { config, signer, turnstile, tracker, searcher });

    const healthRes = await app.inject({ method: 'GET', url: '/guest-api/health' });
    expect(healthRes.statusCode).toBe(200);
    expect(healthRes.json()).toEqual({ status: 'ok' });

    const cfgRes = await app.inject({ method: 'GET', url: '/guest-api/config' });
    expect(cfgRes.statusCode).toBe(200);
    const cfgBody = cfgRes.json();
    expect(cfgBody.verified).toBe(false);
    expect(cfgBody.image_gen_enabled).toBe(false);
    expect(cfgBody.image_upload_max_bytes).toBe(5 * 1024 * 1024);
    expect(cfgBody.image_upload_max_dimension).toBe(1024);
    expect(cfgBody.models[0].id).toBe('Qwen 3.8 Flash Next (4Bit)');
    expect(cfgBody.quota.tier1_remaining).toBe(12);
    expect(cfgBody.quota.tier2_remaining).toBe(18);
  });

  it('preserves guest quota across Turnstile refresh at minute 61', async () => {
    let nowMs = 1_700_000_000_000;
    const config = createTestConfig();
    const app = Fastify({ logger: false });
    await app.register(fastifyCookie);
    const signer = new SessionSigner(config.guestSessionSecret, 10800, 3600);
    const turnstile: TurnstileVerifier = { verify: vi.fn(async () => undefined) };
    const tracker = new QuotaTracker(config.policy);
    const searcher: Searcher = { search: vi.fn(async () => []) };
    const mockFetch = vi.fn<typeof fetch>(async () =>
      makeSseResponse(['data: {"choices":[{"delta":{"content":"hi"}}]}', 'data: [DONE]'])
    );

    registerGuestApiRoutes(app, {
      config,
      signer,
      turnstile,
      tracker,
      searcher,
      fetchFn: mockFetch,
      nowFn: () => nowMs,
    });

    const sess1 = await app.inject({
      method: 'POST',
      url: '/guest-api/session',
      payload: { turnstile_token: 'ok-token' },
    });
    expect(sess1.statusCode).toBe(200);
    const cookie1 = String(sess1.headers['set-cookie']).split(';')[0] ?? '';

    for (let i = 0; i < 5; i++) {
      const chatRes = await app.inject({
        method: 'POST',
        url: '/guest-api/chat',
        headers: { cookie: cookie1 },
        payload: {
          model: 'Qwen 3.8 Flash Next (4Bit)',
          messages: [{ role: 'user', content: `hello ${i}` }],
        },
      });
      expect(chatRes.statusCode).toBe(200);
    }

    // Advance 61 minutes: Turnstile verification expired, 3h window still active
    nowMs += 61 * 60 * 1000;
    const blockedRes = await app.inject({
      method: 'POST',
      url: '/guest-api/chat',
      headers: { cookie: cookie1 },
      payload: {
        model: 'Qwen 3.8 Flash Next (4Bit)',
        messages: [{ role: 'user', content: 'after expiry' }],
      },
    });
    expect(blockedRes.statusCode).toBe(403);
    expect(blockedRes.json().code).toBe('turnstile_required');

    // Re-verify with existing cookie -> must preserve guestId and 7 remaining Tier 1 messages
    const sess2 = await app.inject({
      method: 'POST',
      url: '/guest-api/session',
      headers: { cookie: cookie1 },
      payload: { turnstile_token: 'ok-token-2' },
    });
    expect(sess2.statusCode).toBe(200);
    expect(sess2.json().quota.tier1_remaining).toBe(7);
  });

  it('streams Tier 1 chat with automatic LLM-decided web search tool call, thinking tokens, and sanitized vision upload', async () => {
    const config = createTestConfig();
    const app = Fastify({ logger: false });
    await app.register(fastifyCookie);
    const signer = new SessionSigner(config.guestSessionSecret, 10800, 3600);
    const turnstile: TurnstileVerifier = { verify: vi.fn(async () => undefined) };
    const tracker = new QuotaTracker(config.policy);
    const searcher: Searcher = {
      search: vi.fn(async () => [
        { title: 'NAL Docs', url: 'https://jaewook.dev/', snippet: 'Atlas runs M5 Max' },
      ]),
    };

    const capturedBodies: Array<Record<string, unknown>> = [];
    let capturedAuth = '';
    let callCount = 0;
    const mockFetch = vi.fn<typeof fetch>(async (_input, init) => {
      callCount += 1;
      capturedAuth = String((init?.headers as Record<string, string>)?.Authorization ?? '');
      capturedBodies.push(JSON.parse(String(init?.body ?? '{}')) as Record<string, unknown>);
      if (callCount === 1) {
        // Pass 1: model decides to call `web_search` with chunked JSON arguments
        return makeSseResponse([
          'data: {"choices":[{"delta":{"reasoning_content":"pondering"}}]}',
          'data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_ws_1","type":"function","function":{"name":"web_search","arguments":"{\\"qu"}}]}}]}',
          'data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"ery\\":\\"NAL Atlas specs\\"}"}}]}}]}',
          'data: [DONE]',
        ]);
      }
      // Pass 2: model answers using the tool result (tools omitted)
      return makeSseResponse([
        'data: {"choices":[{"delta":{"content":"<think>more</think>Answer [1]"}}]}',
        'data: [DONE]',
      ]);
    });

    registerGuestApiRoutes(app, {
      config,
      signer,
      turnstile,
      tracker,
      searcher,
      fetchFn: mockFetch,
    });

    const sess = await app.inject({
      method: 'POST',
      url: '/guest-api/session',
      payload: { turnstile_token: 'ok' },
    });
    const cookie = String(sess.headers['set-cookie']).split(';')[0] ?? '';

    const jpegBuf = await sharp({
      create: { width: 64, height: 64, channels: 3, background: { r: 100, g: 50, b: 25 } },
    })
      .jpeg()
      .toBuffer();

    const res = await app.inject({
      method: 'POST',
      url: '/guest-api/chat',
      headers: { cookie },
      payload: {
        model: 'Qwen 3.8 Flash Next (4Bit)',
        image: { data_base64: jpegBuf.toString('base64') },
        messages: [
          { role: 'system', content: 'CLIENT_INJECTED_SYSTEM_SHOULD_BE_STRIPPED' },
          { role: 'user', content: 'What is in this image?' },
        ],
      },
    });

    expect(res.statusCode).toBe(200);
    expect(capturedAuth).toBe('Bearer sk-openwebui-guest');
    expect(capturedBodies).toHaveLength(2);
    expect(capturedBodies[0]?.max_tokens).toBe(2048);
    expect(capturedBodies[0]?.tool_choice).toBe('auto');
    expect(Array.isArray(capturedBodies[0]?.tools)).toBe(true);
    // Hard cap: pass 2 never offers tools so it cannot loop
    expect(capturedBodies[1]?.tools).toBeUndefined();
    expect(capturedBodies[1]?.tool_choice).toBeUndefined();

    expect(searcher.search).toHaveBeenCalledTimes(1);
    expect(searcher.search).toHaveBeenCalledWith('NAL Atlas specs', expect.anything());

    const pass1Msgs = capturedBodies[0]?.messages as Array<{ role: string; content: unknown }>;
    expect(pass1Msgs[0]?.role).toBe('system');
    expect(String(pass1Msgs[0]?.content)).not.toContain('CLIENT_INJECTED_SYSTEM_SHOULD_BE_STRIPPED');
    expect(Array.isArray(pass1Msgs[1]?.content)).toBe(true);

    const pass2Msgs = capturedBodies[1]?.messages as Array<{
      role: string;
      content: unknown;
    }>;
    // Pass 2 must use plain system context (no role=tool / tool_calls history)
    expect(pass2Msgs[0]?.role).toBe('system');
    expect(String(pass2Msgs[0]?.content)).toContain('Do not output tool calls');
    expect(String(pass2Msgs[0]?.content)).toContain('NAL Docs');
    expect(pass2Msgs.some((m) => m.role === 'tool')).toBe(false);

    const events = parseSseEvents(res.body);
    expect(
      events.some((e) => e.event === 'status' && (e.data as { phase: string }).phase === 'searching')
    ).toBe(true);
    expect(
      events.some((e) => e.event === 'status' && (e.data as { phase: string }).phase === 'answering')
    ).toBe(true);
    const metaEvents = events.filter((e) => e.event === 'meta');
    expect(metaEvents[metaEvents.length - 1]?.data).toMatchObject({
      tier: 'standard',
      effective_model: 'Qwen 3.8 Flash Next (4Bit)',
      thinking_enabled: true,
      web_search_used: true,
    });
    expect(events.find((e) => e.event === 'sources')?.data).toHaveLength(1);
    const thinkingText = events
      .filter((e) => e.event === 'thinking')
      .map((e) => (e.data as { delta: string }).delta)
      .join('');
    const contentText = events
      .filter((e) => e.event === 'content')
      .map((e) => (e.data as { delta: string }).delta)
      .join('');
    expect(thinkingText).toBe('pondering\n\nmore');
    expect(contentText).toBe('Answer [1]');
    expect(events.some((e) => e.event === 'done')).toBe(true);
  });

  it('skips SearXNG when the model answers directly, and retries without tools on 400/422', async () => {
    const config = createTestConfig();
    const app = Fastify({ logger: false });
    await app.register(fastifyCookie);
    const signer = new SessionSigner(config.guestSessionSecret, 10800, 3600);
    const turnstile: TurnstileVerifier = { verify: vi.fn(async () => undefined) };
    const tracker = new QuotaTracker(config.policy);
    const searcher: Searcher = { search: vi.fn(async () => []) };

    const seenPayloads: Array<Record<string, unknown>> = [];
    let rejectToolsStatus: number | null = null;
    const mockFetch = vi.fn<typeof fetch>(async (_input, init) => {
      const body = JSON.parse(String(init?.body ?? '{}')) as Record<string, unknown>;
      seenPayloads.push(body);
      if (rejectToolsStatus !== null && Array.isArray(body.tools)) {
        const status = rejectToolsStatus;
        rejectToolsStatus = null;
        return new Response('tools unsupported', { status });
      }
      return makeSseResponse([
        'data: {"choices":[{"delta":{"content":"direct answer"}}]}',
        'data: [DONE]',
      ]);
    });

    registerGuestApiRoutes(app, {
      config,
      signer,
      turnstile,
      tracker,
      searcher,
      fetchFn: mockFetch,
    });

    const sess = await app.inject({
      method: 'POST',
      url: '/guest-api/session',
      payload: { turnstile_token: 'ok' },
    });
    const cookie = String(sess.headers['set-cookie']).split(';')[0] ?? '';

    const directRes = await app.inject({
      method: 'POST',
      url: '/guest-api/chat',
      headers: { cookie },
      payload: {
        model: 'Qwen 3.8 Flash Next (4Bit)',
        messages: [{ role: 'user', content: 'What is 2 + 2?' }],
      },
    });
    expect(directRes.statusCode).toBe(200);
    expect(searcher.search).not.toHaveBeenCalled();
    const directMeta = parseSseEvents(directRes.body).find((e) => e.event === 'meta')?.data as {
      web_search_used: boolean;
    };
    expect(directMeta.web_search_used).toBe(false);

    // If upstream rejects `tools` with 422, retry without tools AND strip auto-search system prompt
    rejectToolsStatus = 422;
    const compatRes = await app.inject({
      method: 'POST',
      url: '/guest-api/chat',
      headers: { cookie },
      payload: {
        model: 'Qwen 3.8 Flash Next (4Bit)',
        messages: [{ role: 'user', content: 'Hello again' }],
      },
    });
    expect(compatRes.statusCode).toBe(200);
    const retriedBody = seenPayloads[seenPayloads.length - 1];
    expect(retriedBody?.tools).toBeUndefined();
    expect(retriedBody?.tool_choice).toBeUndefined();
    expect((retriedBody?.messages as Array<{ role: string }>)?.[0]?.role).toBe('user');
    expect(parseSseEvents(compatRes.body).some((e) => e.event === 'content')).toBe(true);
  });

  it('executes parallel Pass 1 web_search calls, strips leaked raw <tool_call> XML, refunds on Pass 2 500, and recovers from hallucinated tools', async () => {
    const config = createTestConfig();
    const app = Fastify({ logger: false });
    await app.register(fastifyCookie);
    const signer = new SessionSigner(config.guestSessionSecret, 10800, 3600);
    const turnstile: TurnstileVerifier = { verify: vi.fn(async () => undefined) };
    const tracker = new QuotaTracker(config.policy);
    const searcher: Searcher = {
      search: vi.fn(async (q: string) => [
        {
          title: `Result for ${q}`,
          url: `https://example.com/${encodeURIComponent(q)}`,
          snippet: `Fresh info about ${q}`,
        },
      ]),
    };

    let scenario: 'parallel_and_strip' | 'inline_xml_pass1' | 'pass2_500' | 'hallucinated_tool' =
      'parallel_and_strip';
    let pass = 0;
    const mockFetch = vi.fn<typeof fetch>(async (_input, init) => {
      pass += 1;
      const body = JSON.parse(String(init?.body ?? '{}')) as {
        messages: Array<{ role: string; content: unknown }>;
      };

      if (scenario === 'parallel_and_strip') {
        if (pass === 1) {
          // Stray leading newline + 2 parallel web_search calls (exact Qwen 3.8 behavior)
          return makeSseResponse([
            'data: {"choices":[{"delta":{"content":"\\n"}}]}',
            'data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"web_search","arguments":"{\\"query\\":\\"OpenAI news\\"}"}}]}}]}',
            'data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"c2","function":{"name":"web_search","arguments":"{\\"query\\":\\"Anthropic news\\"}"}}]}}]}',
            'data: [DONE]',
          ]);
        }
        // Pass 2 must contain BOTH search results and zero role=tool messages
        expect(body.messages.some((m) => m.role === 'tool')).toBe(false);
        expect(String(body.messages[0]?.content)).toContain('OpenAI news');
        expect(String(body.messages[0]?.content)).toContain('Anthropic news');
        // Even if Pass 2 tries to leak raw <tool_call> XML, it must be stripped
        return makeSseResponse([
          'data: {"choices":[{"delta":{"content":"Clean answer<tool_call>\\n<function=web_search>\\n<parameter=query>extra</parameter>\\n</function>\\n</tool_call> [1][2]"}}]}',
          'data: [DONE]',
        ]);
      }

      if (scenario === 'inline_xml_pass1') {
        if (pass === 1) {
          return makeSseResponse([
            'data: {"choices":[{"delta":{"content":"<tool_call>\\n<function=web_search>\\n<parameter=query>Seoul weather</parameter>\\n</function>\\n</tool_call>"}}]}',
            'data: [DONE]',
          ]);
        }
        expect(String(body.messages[0]?.content)).toContain('Seoul weather');
        return makeSseResponse([
          'data: {"choices":[{"delta":{"content":"Sunny in Seoul [1]"}}]}',
          'data: [DONE]',
        ]);
      }

      if (scenario === 'pass2_500') {
        if (pass === 1) {
          return makeSseResponse([
            'data: {"choices":[{"delta":{"reasoning_content":"need search"}}]}',
            'data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c2","function":{"name":"web_search","arguments":"{\\"query\\":\\"fail\\"}"}}]}}]}',
            'data: [DONE]',
          ]);
        }
        return new Response('upstream down', { status: 500 });
      }

      // scenario === 'hallucinated_tool'
      if (pass === 1) {
        return makeSseResponse([
          'data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c3","function":{"name":"unknown_tool","arguments":"{}"}}]}}]}',
          'data: [DONE]',
        ]);
      }
      return makeSseResponse([
        'data: {"choices":[{"delta":{"content":"recovered directly"}}]}',
        'data: [DONE]',
      ]);
    });

    registerGuestApiRoutes(app, {
      config,
      signer,
      turnstile,
      tracker,
      searcher,
      fetchFn: mockFetch,
    });

    const sess = await app.inject({
      method: 'POST',
      url: '/guest-api/session',
      payload: { turnstile_token: 'ok' },
    });
    const cookie = String(sess.headers['set-cookie']).split(';')[0] ?? '';

    // 1. Parallel web_search calls + stripped raw <tool_call> in Pass 2 + no stray leading "\n"
    const res1 = await app.inject({
      method: 'POST',
      url: '/guest-api/chat',
      headers: { cookie },
      payload: {
        model: 'Qwen 3.8 Flash Next (4Bit)',
        messages: [{ role: 'user', content: 'News about OpenAI and Anthropic?' }],
      },
    });
    expect(res1.statusCode).toBe(200);
    const content1 = parseSseEvents(res1.body)
      .filter((e) => e.event === 'content')
      .map((e) => (e.data as { delta: string }).delta)
      .join('');
    expect(content1).toBe('Clean answer [1][2]');
    expect(content1).not.toContain('<tool_call>');

    // 2. Inline Qwen3 XML <tool_call> in Pass 1 content is intercepted and never leaked
    scenario = 'inline_xml_pass1';
    pass = 0;
    const resInline = await app.inject({
      method: 'POST',
      url: '/guest-api/chat',
      headers: { cookie },
      payload: {
        model: 'Qwen 3.8 Flash Next (4Bit)',
        messages: [{ role: 'user', content: 'Seoul weather?' }],
      },
    });
    const contentInline = parseSseEvents(resInline.body)
      .filter((e) => e.event === 'content')
      .map((e) => (e.data as { delta: string }).delta)
      .join('');
    expect(contentInline).toBe('Sunny in Seoul [1]');
    expect(contentInline).not.toContain('<tool_call>');

    // 3. Pass 2 returns 500 after Pass 1 thinking -> refunds chat quota and emits error
    scenario = 'pass2_500';
    pass = 0;
    const res2 = await app.inject({
      method: 'POST',
      url: '/guest-api/chat',
      headers: { cookie },
      payload: {
        model: 'Qwen 3.8 Flash Next (4Bit)',
        messages: [{ role: 'user', content: 'Trigger 500' }],
      },
    });
    const events2 = parseSseEvents(res2.body);
    expect(events2.some((e) => e.event === 'error')).toBe(true);
    const lastMeta2 = events2.filter((e) => e.event === 'meta').pop()?.data as {
      quota: { tier1_remaining: number };
    };
    // 2 chats (res1 + resInline) consumed; res2 refunded so 10 remain
    expect(lastMeta2.quota.tier1_remaining).toBe(10);

    // 4. Hallucinated tool name recovers cleanly without leaving an empty response
    scenario = 'hallucinated_tool';
    pass = 0;
    const res3 = await app.inject({
      method: 'POST',
      url: '/guest-api/chat',
      headers: { cookie },
      payload: {
        model: 'Qwen 3.8 Flash Next (4Bit)',
        messages: [{ role: 'user', content: 'Weather?' }],
      },
    });
    expect(
      parseSseEvents(res3.body)
        .filter((e) => e.event === 'content')
        .map((e) => (e.data as { delta: string }).delta)
        .join('')
    ).toBe('recovered directly');
  });

  it('auto-downgrades Tier 2, retries primary without thinking if fallback 404s, and returns 429 on Tier 3', async () => {
    const config = createTestConfig();
    const app = Fastify({ logger: false });
    await app.register(fastifyCookie);
    const signer = new SessionSigner(config.guestSessionSecret, 10800, 3600);
    const turnstile: TurnstileVerifier = { verify: vi.fn(async () => undefined) };
    const tracker = new QuotaTracker(config.policy);
    const searcher: Searcher = { search: vi.fn(async () => []) };

    const upstreamModels: Array<{ model: unknown; kwargs: unknown; maxTokens: unknown }> = [];
    let simulateFallback404 = false;
    const mockFetch = vi.fn<typeof fetch>(async (_input, init) => {
      const body = JSON.parse(String(init?.body ?? '{}')) as Record<string, unknown>;
      upstreamModels.push({
        model: body.model,
        kwargs: body.chat_template_kwargs,
        maxTokens: body.max_tokens,
      });
      if (simulateFallback404 && body.model === 'Qwen 4 35B A3B (4Bit)') {
        return new Response('not found', { status: 404 });
      }
      return makeSseResponse(['data: {"choices":[{"delta":{"content":"ok"}}]}', 'data: [DONE]']);
    });

    registerGuestApiRoutes(app, {
      config,
      signer,
      turnstile,
      tracker,
      searcher,
      fetchFn: mockFetch,
    });

    const sess = await app.inject({
      method: 'POST',
      url: '/guest-api/session',
      payload: { turnstile_token: 'ok' },
    });
    const cookie = String(sess.headers['set-cookie']).split(';')[0] ?? '';

    // Consume 12 Tier 1 messages
    for (let i = 0; i < 12; i++) {
      const r = await app.inject({
        method: 'POST',
        url: '/guest-api/chat',
        headers: { cookie },
        payload: {
          model: 'Qwen 3.8 Flash Next (4Bit)',
          messages: [{ role: 'user', content: `t1-${i}` }],
        },
      });
      expect(r.statusCode).toBe(200);
    }

    // Message 13 -> Tier 2 fallback model with thinking disabled, web_search ignored
    const m13 = await app.inject({
      method: 'POST',
      url: '/guest-api/chat',
      headers: { cookie },
      payload: {
        model: 'Qwen 3.8 Flash Next (4Bit)',
        web_search: true,
        messages: [{ role: 'user', content: 't2-first' }],
      },
    });
    expect(m13.statusCode).toBe(200);
    expect(upstreamModels[12]).toEqual({
      model: 'Qwen 4 35B A3B (4Bit)',
      kwargs: { enable_thinking: false },
      maxTokens: 1024,
    });
    expect(searcher.search).not.toHaveBeenCalled();

    // Message 14 -> simulate fallback 404 -> retries main model with enable_thinking: false
    simulateFallback404 = true;
    const m14 = await app.inject({
      method: 'POST',
      url: '/guest-api/chat',
      headers: { cookie },
      payload: {
        model: 'Qwen 3.8 Flash Next (4Bit)',
        messages: [{ role: 'user', content: 't2-retry' }],
      },
    });
    expect(m14.statusCode).toBe(200);
    const m14Meta = parseSseEvents(m14.body).find((e) => e.event === 'meta')?.data as Record<
      string,
      unknown
    >;
    expect(m14Meta.tier).toBe('fallback');
    expect(m14Meta.effective_model).toBe('Qwen 3.8 Flash Next (4Bit)');
    expect(m14Meta.thinking_enabled).toBe(false);

    // Exhaust remaining 16 Tier 2 messages
    simulateFallback404 = false;
    for (let i = 0; i < 16; i++) {
      await app.inject({
        method: 'POST',
        url: '/guest-api/chat',
        headers: { cookie },
        payload: {
          model: 'Qwen 3.8 Flash Next (4Bit)',
          messages: [{ role: 'user', content: `t2-rest-${i}` }],
        },
      });
    }

    // Message 31 -> Tier 3 exhausted 429
    const m31 = await app.inject({
      method: 'POST',
      url: '/guest-api/chat',
      headers: { cookie },
      payload: {
        model: 'Qwen 3.8 Flash Next (4Bit)',
        messages: [{ role: 'user', content: 'over limit' }],
      },
    });
    expect(m31.statusCode).toBe(429);
    expect(m31.json().code).toBe('quota_exceeded');
    expect(m31.json().retry_after_seconds).toBeGreaterThan(0);
  });

  it('releases concurrency slot when upstream stream aborts/fails', async () => {
    const config = createTestConfig();
    config.policy.global_max_concurrent_chats = 1;
    const app = Fastify({ logger: false });
    await app.register(fastifyCookie);
    const signer = new SessionSigner(config.guestSessionSecret, 10800, 3600);
    const turnstile: TurnstileVerifier = { verify: vi.fn(async () => undefined) };
    const tracker = new QuotaTracker(config.policy);
    const searcher: Searcher = { search: vi.fn(async () => []) };

    const mockFetch = vi.fn<typeof fetch>(async () => {
      const stream = new ReadableStream<Uint8Array>({
        start(controller) {
          controller.error(new Error('network drop'));
        },
      });
      return new Response(stream, { status: 200 });
    });

    registerGuestApiRoutes(app, {
      config,
      signer,
      turnstile,
      tracker,
      searcher,
      fetchFn: mockFetch,
    });

    const sess = await app.inject({
      method: 'POST',
      url: '/guest-api/session',
      payload: { turnstile_token: 'ok' },
    });
    const cookie = String(sess.headers['set-cookie']).split(';')[0] ?? '';

    const res = await app.inject({
      method: 'POST',
      url: '/guest-api/chat',
      headers: { cookie },
      payload: {
        model: 'Qwen 3.8 Flash Next (4Bit)',
        messages: [{ role: 'user', content: 'disconnect test' }],
      },
    });
    expect(res.statusCode).toBe(200);

    // Concurrency slot must be free immediately after stream ends
    const slot = tracker.acquireChatSlot();
    expect(slot).not.toBeNull();
    slot?.();
  });

  it('enforces feature flag and caps on /guest-api/images/generations', async () => {
    const disabledCfg = createTestConfig({ enabled: false });
    const appDisabled = Fastify({ logger: false });
    registerGuestApiRoutes(appDisabled, {
      config: disabledCfg,
      signer: new SessionSigner(disabledCfg.guestSessionSecret, 10800, 3600),
      turnstile: { verify: vi.fn(async () => undefined) },
      tracker: new QuotaTracker(disabledCfg.policy),
      searcher: { search: vi.fn(async () => []) },
    });

    const disabledRes = await appDisabled.inject({
      method: 'POST',
      url: '/guest-api/images/generations',
      payload: { prompt: 'a cat' },
    });
    expect(disabledRes.statusCode).toBe(503);
    expect(disabledRes.json().code).toBe('feature_disabled');

    const enabledCfg = createTestConfig({ enabled: true, model: 'flux-local' });
    const appEnabled = Fastify({ logger: false });
    const mockFetch = vi.fn<typeof fetch>(
      async () =>
        new Response(JSON.stringify({ data: [{ b64_json: 'iVBORw0KGgo=' }] }), { status: 200 })
    );
    registerGuestApiRoutes(appEnabled, {
      config: enabledCfg,
      signer: new SessionSigner(enabledCfg.guestSessionSecret, 10800, 3600),
      turnstile: { verify: vi.fn(async () => undefined) },
      tracker: new QuotaTracker(enabledCfg.policy),
      searcher: { search: vi.fn(async () => []) },
      fetchFn: mockFetch,
    });

    const sess = await appEnabled.inject({
      method: 'POST',
      url: '/guest-api/session',
      payload: { turnstile_token: 'ok' },
    });
    const cookie = String(sess.headers['set-cookie']).split(';')[0] ?? '';

    const okRes = await appEnabled.inject({
      method: 'POST',
      url: '/guest-api/images/generations',
      headers: { cookie },
      payload: { prompt: 'a mountain sunrise' },
    });
    expect(okRes.statusCode).toBe(200);
    expect(okRes.json().data_uri).toBe('data:image/png;base64,iVBORw0KGgo=');
  });

  it('returns 502 upstream_error and refunds chat quota when upstream fetch rejects', async () => {
    const config = createTestConfig();
    const app = Fastify({ logger: false });
    await app.register(fastifyCookie);
    const signer = new SessionSigner(config.guestSessionSecret, 10800, 3600);
    const turnstile: TurnstileVerifier = { verify: vi.fn(async () => undefined) };
    const tracker = new QuotaTracker(config.policy);
    const searcher: Searcher = { search: vi.fn(async () => []) };
    const mockFetch = vi.fn<typeof fetch>(async () => {
      throw new Error('connect ECONNREFUSED');
    });

    registerGuestApiRoutes(app, {
      config,
      signer,
      turnstile,
      tracker,
      searcher,
      fetchFn: mockFetch,
    });

    const sess = await app.inject({
      method: 'POST',
      url: '/guest-api/session',
      payload: { turnstile_token: 'ok' },
    });
    const cookie = String(sess.headers['set-cookie']).split(';')[0] ?? '';

    const res = await app.inject({
      method: 'POST',
      url: '/guest-api/chat',
      headers: { cookie },
      payload: {
        model: 'Qwen 3.8 Flash Next (4Bit)',
        messages: [{ role: 'user', content: 'will upstream refuse?' }],
      },
    });
    expect(res.statusCode).toBe(502);
    expect(res.json().code).toBe('upstream_error');

    // Burned Tier 1 message must be refunded back to the full allowance
    // (verified via a session refresh, which returns a live quota snapshot).
    const sessRes = await app.inject({
      method: 'POST',
      url: '/guest-api/session',
      headers: { cookie },
      payload: { turnstile_token: 'ok-refresh' },
    });
    expect(sessRes.json().quota.tier1_remaining).toBe(12);
  });

  it('emits a mid-response literal  tag after visible text as content, not thinking', async () => {
    const config = createTestConfig();
    const app = Fastify({ logger: false });
    await app.register(fastifyCookie);
    const signer = new SessionSigner(config.guestSessionSecret, 10800, 3600);
    const turnstile: TurnstileVerifier = { verify: vi.fn(async () => undefined) };
    const tracker = new QuotaTracker(config.policy);
    const searcher: Searcher = { search: vi.fn(async () => []) };
    const mockFetch = vi.fn<typeof fetch>(async () =>
      makeSseResponse([
        'data: {"choices":[{"delta":{"content":"In Qwen, the <think> tag starts reasoning"}}]}',
        'data: [DONE]',
      ])
    );

    registerGuestApiRoutes(app, {
      config,
      signer,
      turnstile,
      tracker,
      searcher,
      fetchFn: mockFetch,
    });

    const sess = await app.inject({
      method: 'POST',
      url: '/guest-api/session',
      payload: { turnstile_token: 'ok' },
    });
    const cookie = String(sess.headers['set-cookie']).split(';')[0] ?? '';

    const res = await app.inject({
      method: 'POST',
      url: '/guest-api/chat',
      headers: { cookie },
      payload: {
        model: 'Qwen 3.8 Flash Next (4Bit)',
        messages: [{ role: 'user', content: 'explain chat template tags' }],
      },
    });
    expect(res.statusCode).toBe(200);

    const events = parseSseEvents(res.body);
    const thinkingText = events
      .filter((e) => e.event === 'thinking')
      .map((e) => (e.data as { delta: string }).delta)
      .join('');
    const contentText = events
      .filter((e) => e.event === 'content')
      .map((e) => (e.data as { delta: string }).delta)
      .join('');
    expect(thinkingText).toBe('');
    expect(contentText).toBe('In Qwen, the <think> tag starts reasoning');
  });

  it('never forwards an orphaned leading assistant message when Tier 2 clamps the window', async () => {
    const config = createTestConfig(); // tier2.max_context_messages = 6
    const app = Fastify({ logger: false });
    await app.register(fastifyCookie);
    const signer = new SessionSigner(config.guestSessionSecret, 10800, 3600);
    const turnstile: TurnstileVerifier = { verify: vi.fn(async () => undefined) };
    const tracker = new QuotaTracker(config.policy);
    const searcher: Searcher = { search: vi.fn(async () => []) };

    const capturedMessageThreads: Array<Array<{ role: string; content: unknown }>> = [];
    const mockFetch = vi.fn<typeof fetch>(async (_input, init) => {
      const body = JSON.parse(String(init?.body ?? '{}')) as Record<string, unknown>;
      capturedMessageThreads.push(body.messages as Array<{ role: string; content: unknown }>);
      return makeSseResponse(['data: {"choices":[{"delta":{"content":"ok"}}]}', 'data: [DONE]']);
    });

    registerGuestApiRoutes(app, {
      config,
      signer,
      turnstile,
      tracker,
      searcher,
      fetchFn: mockFetch,
    });

    const sess = await app.inject({
      method: 'POST',
      url: '/guest-api/session',
      payload: { turnstile_token: 'ok' },
    });
    const cookie = String(sess.headers['set-cookie']).split(';')[0] ?? '';

    // Consume all 12 Tier 1 messages to enter Tier 2.
    for (let i = 0; i < 12; i++) {
      const r = await app.inject({
        method: 'POST',
        url: '/guest-api/chat',
        headers: { cookie },
        payload: {
          model: 'Qwen 3.8 Flash Next (4Bit)',
          messages: [{ role: 'user', content: `t1-${i}` }],
        },
      });
      expect(r.statusCode).toBe(200);
    }

    // Tier 2 request with a 7-message alternating thread. A naive slice to the
    // last 6 messages would start with an orphaned `assistant` message.
    const sevenMessageThread = [
      { role: 'user', content: 'u1' },
      { role: 'assistant', content: 'a1' },
      { role: 'user', content: 'u2' },
      { role: 'assistant', content: 'a2' },
      { role: 'user', content: 'u3' },
      { role: 'assistant', content: 'a3' },
      { role: 'user', content: 'u4' },
    ];
    const t2Res = await app.inject({
      method: 'POST',
      url: '/guest-api/chat',
      headers: { cookie },
      payload: {
        model: 'Qwen 3.8 Flash Next (4Bit)',
        messages: sevenMessageThread,
      },
    });
    expect(t2Res.statusCode).toBe(200);

    const forwarded = capturedMessageThreads[capturedMessageThreads.length - 1];
    expect(forwarded).toBeDefined();
    expect(forwarded?.length).toBeLessThanOrEqual(6);
    expect(forwarded?.[0]?.role).toBe('user');
  });

  it('refunds chat quota if consumeImageUpload fails after consumeChat in a concurrent race', async () => {
    const app = Fastify({ logger: false });
    await app.register(fastifyCookie);
    const config = createTestConfig();
    config.policy.image_upload.max_per_window = 1;
    const signer = new SessionSigner(
      config.guestSessionSecret,
      config.policy.window_seconds,
      config.guestSessionTtlMinutes * 60
    );
    const tracker = new QuotaTracker(config.policy);
    const turnstile: TurnstileVerifier = { verify: vi.fn(async () => {}) };
    const searcher: Searcher = { search: vi.fn(async () => []) };
    const mockFetch = vi.fn<typeof fetch>(async () =>
      makeSseResponse(['data: {"choices":[{"delta":{"content":"ok"}}]}', 'data: [DONE]'])
    );

    registerGuestApiRoutes(app, {
      config,
      signer,
      turnstile,
      tracker,
      searcher,
      fetchFn: mockFetch,
    });

    const sess = await app.inject({
      method: 'POST',
      url: '/guest-api/session',
      payload: { turnstile_token: 'ok' },
    });
    const cookie = String(sess.headers['set-cookie']).split(';')[0] ?? '';

    const pngBuf = await sharp({
      create: { width: 4, height: 4, channels: 4, background: { r: 255, g: 0, b: 0, alpha: 1 } },
    })
      .png()
      .toBuffer();
    const imagePayload = { data_base64: pngBuf.toString('base64') };

    // Simulate a concurrent request exhausting image_upload between preCheck and consumeImageUpload.
    const originalConsumeChat = tracker.consumeChat.bind(tracker);
    const consumeChatSpy = vi.spyOn(tracker, 'consumeChat').mockImplementation((gid, ip, now) => {
      tracker.consumeImageUpload(gid, ip, now);
      return originalConsumeChat(gid, ip, now);
    });

    const res = await app.inject({
      method: 'POST',
      url: '/guest-api/chat',
      headers: { cookie },
      payload: {
        model: 'Qwen 3.8 Flash Next (4Bit)',
        messages: [{ role: 'user', content: 'describe this' }],
        image: imagePayload,
      },
    });

    consumeChatSpy.mockRestore();
    expect(res.statusCode).toBe(429);
    const body = res.json() as { code: string; quota: { tier1_remaining: number } };
    expect(body.code).toBe('image_upload_limit_reached');
    // Chat quota consumed right before consumeImageUpload must be refunded.
    expect(body.quota.tier1_remaining).toBe(config.policy.tier1.max_messages);
  });
});
