import type { FastifyInstance, FastifyReply } from 'fastify';
import { z } from 'zod';
import { extractClientIp } from '../auth/clientIp.js';
import { GUEST_SESSION_COOKIE_NAME, type SessionSigner } from '../auth/session.js';
import type { TurnstileVerifier } from '../auth/turnstile.js';
import type { ModelConfig, RuntimeConfig, TierConfig } from '../config/config.js';
import { sanitizeImage } from '../media/sanitizer.js';
import type { ChatQuotaDecision, QuotaTracker } from '../quota/tracker.js';
import { formatSearchContext, type Searcher, type SearchSource } from '../search/searxng.js';

export interface GuestApiDeps {
  config: RuntimeConfig;
  signer: SessionSigner;
  turnstile: TurnstileVerifier;
  tracker: QuotaTracker;
  searcher: Searcher;
  fetchFn?: typeof fetch;
  nowFn?: () => number;
}

const SessionBodySchema = z.object({
  turnstile_token: z.string().max(4096).optional().default(''),
});

const ChatBodySchema = z.object({
  model: z.string().min(1).max(256),
  messages: z
    .array(
      z.object({
        role: z.string().max(32),
        content: z.string(),
      })
    )
    .min(1)
    .max(200),
  web_search: z.boolean().optional().default(false),
  image: z
    .object({
      data_base64: z.string().optional(),
    })
    .optional(),
});

const ImageGenBodySchema = z.object({
  prompt: z.string().trim().min(1),
});

type OutgoingMessage =
  | { role: 'system' | 'user' | 'assistant'; content: string }
  | {
      role: 'user';
      content: Array<
        { type: 'text'; text: string } | { type: 'image_url'; image_url: { url: string } }
      >;
    };

interface UpstreamStreamChunk {
  choices?: Array<{
    delta?: {
      content?: string;
      reasoning_content?: string;
    };
  }>;
}

const THINK_OPEN = '<think>';
const THINK_CLOSE = '</think>';

function sseEvent(name: string, payload: unknown): string {
  return `event: ${name}\ndata: ${JSON.stringify(payload)}\n\n`;
}

interface ThinkStreamState {
  inThinking: boolean;
  tagBuffer: string;
  /** True once any non-whitespace visible content has been emitted. */
  hasEmittedContent: boolean;
}

function parseThinkStream(
  raw: string,
  state: ThinkStreamState
): { thinking: string; content: string } {
  let out = state.tagBuffer + raw;
  state.tagBuffer = '';
  let thinking = '';
  let content = '';

  while (out.length > 0) {
    if (state.inThinking) {
      const closeIdx = out.indexOf(THINK_CLOSE);
      if (closeIdx === -1) {
        let hold = 0;
        const maxHold = Math.min(THINK_CLOSE.length - 1, out.length);
        for (let l = maxHold; l >= 1; l -= 1) {
          if (out.endsWith(THINK_CLOSE.slice(0, l))) {
            hold = l;
            break;
          }
        }
        const emitLen = out.length - hold;
        thinking += out.slice(0, emitLen);
        state.tagBuffer = out.slice(emitLen);
        out = '';
      } else {
        thinking += out.slice(0, closeIdx);
        state.inThinking = false;
        out = out.slice(closeIdx + THINK_CLOSE.length);
      }
    } else if (state.hasEmittedContent) {
      // `<think>` may ONLY open at the very start of the visible output. Once
      // real content has begun, never search for the tag or hold characters
      // back — everything else is literal content.
      content += out;
      out = '';
    } else {
      const trimmedStart = out.trimStart();
      const leadingWsLen = out.length - trimmedStart.length;
      if (trimmedStart.length === 0) {
        // Only leading whitespace so far; keep it but don't mark content begun.
        content += out;
        out = '';
      } else if (trimmedStart.startsWith(THINK_OPEN)) {
        // Discard leading whitespace + opening tag and switch to thinking.
        content += out.slice(0, leadingWsLen);
        state.inThinking = true;
        out = trimmedStart.slice(THINK_OPEN.length);
      } else if (THINK_OPEN.startsWith(trimmedStart)) {
        // Could still be the start of a split `<think>` tag at position 0.
        state.tagBuffer = out;
        out = '';
      } else {
        // Visible non-think content has begun; `<think>` can no longer open.
        state.hasEmittedContent = true;
        content += out;
        out = '';
      }
    }
  }

  return { thinking, content };
}

function flushThinkStream(state: ThinkStreamState): {
  thinking: string;
  content: string;
} {
  const pending = state.tagBuffer;
  state.tagBuffer = '';
  return state.inThinking ? { thinking: pending, content: '' } : { thinking: '', content: pending };
}

function clampMessages(
  messages: Array<{ role: 'user' | 'assistant'; content: string }>,
  maxMessages: number,
  maxChars: number
): Array<{ role: 'user' | 'assistant'; content: string }> {
  let windowed = messages.slice(Math.max(0, messages.length - maxMessages));

  while (windowed.length > 1) {
    const total = windowed.reduce((sum, m) => sum + m.content.length, 0);
    if (total <= maxChars) {
      break;
    }
    windowed = windowed.slice(1);
  }

  // Never let a clamped window start with an orphaned `assistant` message.
  while (windowed.length > 1 && windowed[0]?.role !== 'user') {
    windowed = windowed.slice(1);
  }

  const last = windowed[windowed.length - 1];
  if (last) {
    const othersChars = windowed
      .slice(0, windowed.length - 1)
      .reduce((sum, m) => sum + m.content.length, 0);
    const remaining = Math.max(0, maxChars - othersChars);
    if (last.content.length > remaining) {
      windowed = [
        ...windowed.slice(0, windowed.length - 1),
        { role: last.role, content: last.content.slice(0, remaining) },
      ];
    }
  }

  return windowed;
}

/**
 * Read an upstream OpenAI-style SSE stream, split `<think>` reasoning from
 * visible content, and write normalized `thinking`/`content`/`done`/`error`
 * SSE events to the hijacked reply. Always ends the raw response.
 */
async function pipeUpstreamSse(
  upstreamBody: ReadableStream<Uint8Array>,
  reply: FastifyReply,
  streamState: ThinkStreamState
): Promise<void> {
  const reader = upstreamBody.getReader();
  let sseBuffer = '';

  const handleDataLine = (payload: string): void => {
    if (payload === '' || payload === '[DONE]') {
      return;
    }
    let chunk: UpstreamStreamChunk;
    try {
      chunk = JSON.parse(payload) as UpstreamStreamChunk;
    } catch {
      return;
    }

    const delta = chunk.choices?.[0]?.delta;
    if (!delta) {
      return;
    }

    if (typeof delta.reasoning_content === 'string' && delta.reasoning_content.length > 0) {
      reply.raw.write(sseEvent('thinking', { delta: delta.reasoning_content }));
    }

    if (typeof delta.content === 'string' && delta.content.length > 0) {
      const parsed = parseThinkStream(delta.content, streamState);
      if (parsed.thinking.length > 0) {
        reply.raw.write(sseEvent('thinking', { delta: parsed.thinking }));
      }
      if (parsed.content.length > 0) {
        reply.raw.write(sseEvent('content', { delta: parsed.content }));
      }
    }
  };

  try {
    const decoder = new TextDecoder();
    while (true) {
      const { done, value } = await reader.read();
      if (done) {
        break;
      }
      sseBuffer += decoder.decode(value, { stream: true });
      let newlineIdx = sseBuffer.indexOf('\n');
      while (newlineIdx !== -1) {
        const line = sseBuffer.slice(0, newlineIdx).replace(/\r$/, '');
        sseBuffer = sseBuffer.slice(newlineIdx + 1);
        if (line.startsWith('data:')) {
          handleDataLine(line.slice(5).trim());
        }
        newlineIdx = sseBuffer.indexOf('\n');
      }
    }

    const trailing = sseBuffer.trim();
    if (trailing.startsWith('data:')) {
      handleDataLine(trailing.slice(5).trim());
    }

    const flushed = flushThinkStream(streamState);
    if (flushed.thinking.length > 0) {
      reply.raw.write(sseEvent('thinking', { delta: flushed.thinking }));
    }
    if (flushed.content.length > 0) {
      reply.raw.write(sseEvent('content', { delta: flushed.content }));
    }

    reply.raw.write(sseEvent('done', {}));
  } catch (err) {
    if (!(err instanceof Error && err.name === 'AbortError') && !reply.raw.writableEnded) {
      reply.raw.write(
        sseEvent('error', {
          code: 'stream_error',
          message: 'Response stream interrupted.',
        })
      );
    }
  } finally {
    reader.releaseLock();
    if (!reply.raw.writableEnded) {
      reply.raw.end();
    }
  }
}

function findModel(models: ModelConfig[], id: unknown): ModelConfig | undefined {
  if (typeof id !== 'string') {
    return undefined;
  }
  return models.find((m) => m.id === id);
}

export function registerGuestApiRoutes(app: FastifyInstance, deps: GuestApiDeps): void {
  const now = (): number => (deps.nowFn ? deps.nowFn() : Date.now());
  const fetchFn = deps.fetchFn ?? fetch;

  /** Shared 429 (burst-limited / quota-exhausted) responder for chat decisions. */
  const sendChatDenial = (
    reply: FastifyReply,
    decision: ChatQuotaDecision
  ): ReturnType<FastifyReply['send']> => {
    reply.header('Retry-After', String(decision.retryAfterSeconds));
    if (decision.burstLimited) {
      return reply.code(429).send({
        code: 'burst_limited',
        retry_after_seconds: decision.retryAfterSeconds,
        quota: decision.snapshot,
      });
    }
    return reply.code(429).send({
      code: 'quota_exceeded',
      retry_after_seconds: decision.retryAfterSeconds,
      reset_at: decision.resetAt,
      quota: decision.snapshot,
    });
  };

  app.get('/guest-api/health', async () => {
    return { status: 'ok' };
  });

  app.get('/guest-api/config', async (req, reply) => {
    const nowMs = now();
    reply.header('Cache-Control', 'no-store');
    reply.header('X-Content-Type-Options', 'nosniff');
    const session = await deps.signer.parseCookie(req, nowMs);
    const clientIp = extractClientIp(req.raw, deps.config.trustedProxyBlockList);
    const verified = deps.signer.isVerified(session, nowMs);
    const quota = deps.tracker.getSnapshot(session?.guestId ?? 'anonymous', clientIp, nowMs);

    return {
      turnstile_site_key: deps.config.turnstileSiteKey,
      turnstile_bypass_dev: deps.config.turnstileBypassDev,
      models: deps.config.policy.main_models,
      fallback_model: deps.config.policy.fallback_model,
      web_search_enabled: deps.config.policy.web_search.enabled,
      image_upload_enabled: deps.config.policy.image_upload.enabled,
      image_upload_max_bytes: deps.config.policy.image_upload.max_bytes,
      image_upload_max_dimension: deps.config.policy.image_upload.max_dimension,
      image_gen_enabled: deps.config.policy.image_gen.enabled,
      verified,
      quota,
    };
  });

  app.post('/guest-api/session', { bodyLimit: 16 * 1024 }, async (req, reply) => {
    const nowMs = now();
    reply.header('Cache-Control', 'no-store');
    reply.header('X-Content-Type-Options', 'nosniff');
    const clientIp = extractClientIp(req.raw, deps.config.trustedProxyBlockList);
    const sessionLimit = deps.tracker.consumeSessionAttempt(clientIp, nowMs);
    if (!sessionLimit.allowed) {
      reply.header('Retry-After', String(sessionLimit.retryAfterSeconds));
      return reply.code(429).send({
        code: 'session_rate_limited',
        retry_after_seconds: sessionLimit.retryAfterSeconds,
        message: 'Too many verification attempts. Please wait a moment.',
      });
    }

    const existing = await deps.signer.parseCookie(req, nowMs);
    const parsedBody = SessionBodySchema.safeParse(req.body ?? {});
    const token = parsedBody.success ? parsedBody.data.turnstile_token : '';

    try {
      await deps.turnstile.verify(token, clientIp);
    } catch {
      return reply.code(403).send({
        code: 'turnstile_failed',
        message: 'Human verification failed. Please try again.',
      });
    }

    const secure = deps.config.appEnv !== 'development' && deps.config.appEnv !== 'test';
    const { cookieValue, cookieOptions, headerValue, session } = await deps.signer.issueCookie(
      existing,
      nowMs,
      secure
    );
    if (typeof reply.setCookie === 'function') {
      reply.setCookie(GUEST_SESSION_COOKIE_NAME, cookieValue, cookieOptions);
    } else {
      reply.header('Set-Cookie', headerValue);
    }
    const quota = deps.tracker.getSnapshot(session.guestId, clientIp, nowMs);

    return { verified: true, quota };
  });

  app.post(
    '/guest-api/chat',
    {
      bodyLimit: Math.max(
        8 * 1024 * 1024,
        Math.ceil(deps.config.policy.image_upload.max_bytes * 1.4) + 1024 * 1024
      ),
    },
    async (req, reply) => {
      const nowMs = now();
      const clientIp = extractClientIp(req.raw, deps.config.trustedProxyBlockList);
      const session = await deps.signer.parseCookie(req, nowMs);

      if (!session || !deps.signer.isVerified(session, nowMs)) {
        return reply.code(403).send({
          code: 'turnstile_required',
          message: 'Please complete verification before chatting.',
        });
      }

      const parsedBody = ChatBodySchema.safeParse(req.body);
      if (!parsedBody.success) {
        return reply.code(400).send({
          code: 'invalid_request',
          message: 'Invalid chat request payload.',
        });
      }
      const body = parsedBody.data;
      const selectedModel = findModel(deps.config.policy.main_models, body.model);
      if (!selectedModel) {
        return reply.code(400).send({
          code: 'invalid_model',
          message: 'Model is not available in guest mode.',
        });
      }

      const filtered: Array<{ role: 'user' | 'assistant'; content: string }> = body.messages
        .filter(
          (m): m is { role: 'user' | 'assistant'; content: string } =>
            m.role === 'user' || m.role === 'assistant'
        )
        .map((m) => ({ role: m.role, content: m.content }));

      const lastFiltered = filtered[filtered.length - 1];
      if (lastFiltered?.role !== 'user' || lastFiltered.content.trim().length === 0) {
        return reply.code(400).send({
          code: 'invalid_messages',
          message: 'The latest message must be a non-empty user message.',
        });
      }

      const policy = deps.config.policy;
      const rawImageBase64 =
        typeof body.image?.data_base64 === 'string' && body.image.data_base64.length > 0
          ? body.image.data_base64
          : null;

      if (
        rawImageBase64 !== null &&
        (!policy.image_upload.enabled || !selectedModel.supports_vision)
      ) {
        return reply.code(400).send({
          code: 'image_upload_unsupported',
          message: 'Image upload is not enabled for this model.',
        });
      }

      // Acquire global concurrency gate BEFORE burst/quota check and BEFORE decoding images
      const releaseSlot = deps.tracker.acquireChatSlot();
      if (!releaseSlot) {
        return reply.code(503).send({
          code: 'server_busy',
          message: 'Atlas is busy right now. Try again shortly or sign in with your NAL account.',
        });
      }

      try {
        // Pre-check burst, tier exhaustion, and image-upload sub-quota BEFORE CPU-heavy image decode or consuming chat quota
        const preCheck = deps.tracker.checkChatAllowed(session.guestId, clientIp, nowMs);
        if (preCheck.burstLimited || preCheck.tier === 'exhausted') {
          return sendChatDenial(reply, preCheck);
        }

        let sanitizedDataUri: string | null = null;
        if (preCheck.tier === 'standard' && rawImageBase64 !== null) {
          if (preCheck.snapshot.image_upload_remaining <= 0) {
            return reply.code(429).send({
              code: 'image_upload_limit_reached',
              reset_at: preCheck.snapshot.reset_at,
              quota: preCheck.snapshot,
            });
          }
          // Cheap reject BEFORE decoding: base64 of an over-limit image is
          // ~4/3 the raw byte size (plus line-wrapping slack).
          const maxBase64Len = Math.ceil((policy.image_upload.max_bytes * 4) / 3) + 64;
          if (rawImageBase64.length > maxBase64Len) {
            return reply.code(400).send({
              code: 'invalid_image',
              message: 'Image exceeds max_bytes limit',
            });
          }
          try {
            const decoded = Buffer.from(rawImageBase64, 'base64');
            const sanitized = await sanitizeImage(decoded, policy.image_upload);
            sanitizedDataUri = sanitized.dataUri;
          } catch (err) {
            return reply.code(400).send({
              code: 'invalid_image',
              message: err instanceof Error ? err.message : 'Invalid image upload.',
            });
          }
        }

        const decision = deps.tracker.consumeChat(session.guestId, clientIp, nowMs);
        if (decision.burstLimited || decision.tier === 'exhausted') {
          return sendChatDenial(reply, decision);
        }

        let effectiveModel: string;
        let thinkingEnabled: boolean;
        let tierCfg: TierConfig;

        if (decision.tier === 'standard') {
          effectiveModel = selectedModel.id;
          thinkingEnabled = true;
          tierCfg = policy.tier1;
        } else {
          effectiveModel = policy.fallback_model.id;
          thinkingEnabled = !policy.fallback_model.disable_thinking;
          tierCfg = policy.tier2;
        }

        const clamped = clampMessages(
          filtered,
          tierCfg.max_context_messages,
          tierCfg.max_context_chars
        );
        let outgoingMessages: OutgoingMessage[] = clamped.map((m) => ({
          role: m.role,
          content: m.content,
        }));

        // Image upload consumption (standard tier only; silently ignored in fallback tier)
        if (decision.tier === 'standard' && sanitizedDataUri !== null) {
          const imgDecision = deps.tracker.consumeImageUpload(session.guestId, clientIp, nowMs);
          if (!imgDecision.allowed) {
            deps.tracker.refundChat(session.guestId, clientIp, nowMs);
            return reply.code(429).send({
              code: 'image_upload_limit_reached',
              reset_at: imgDecision.resetAt,
              quota: deps.tracker.getSnapshot(session.guestId, clientIp, nowMs),
            });
          }

          for (let i = outgoingMessages.length - 1; i >= 0; i -= 1) {
            const msg = outgoingMessages[i];
            if (msg && msg.role === 'user' && typeof msg.content === 'string') {
              outgoingMessages[i] = {
                role: 'user',
                content: [
                  { type: 'text', text: msg.content },
                  { type: 'image_url', image_url: { url: sanitizedDataUri } },
                ],
              };
              break;
            }
          }
        }

        const abortController = new AbortController();
        reply.raw.on('close', () => {
          abortController.abort();
        });

        // Web search (standard tier only; ignored in fallback tier)
        let sources: SearchSource[] = [];
        let webSearchUsed = false;
        let webSearchLimitReached = false;

        if (decision.tier === 'standard' && body.web_search === true && policy.web_search.enabled) {
          const wsDecision = deps.tracker.consumeWebSearch(session.guestId, clientIp, nowMs);
          if (wsDecision.allowed) {
            const latestUser = [...clamped].reverse().find((m) => m.role === 'user');
            if (latestUser) {
              sources = await deps.searcher.search(latestUser.content, abortController.signal);
              if (sources.length > 0) {
                outgoingMessages = [
                  { role: 'system', content: formatSearchContext(sources) },
                  ...outgoingMessages,
                ];
                webSearchUsed = true;
              }
            }
          } else {
            webSearchLimitReached = true;
          }
        }

        const doUpstream = async (modelId: string, withThinking: boolean): Promise<Response> => {
          const payload: Record<string, unknown> = {
            model: modelId,
            messages: outgoingMessages,
            stream: true,
            max_tokens: tierCfg.max_tokens,
          };
          if (!withThinking) {
            payload.chat_template_kwargs = { enable_thinking: false };
          }
          return fetchFn(`${deps.config.aiGatewayUrl}/v1/chat/completions`, {
            method: 'POST',
            headers: {
              'Content-Type': 'application/json',
              Authorization: `Bearer ${deps.config.guestApiKey}`,
            },
            body: JSON.stringify(payload),
            signal: AbortSignal.any([abortController.signal, AbortSignal.timeout(120_000)]),
          });
        };

        let upstream: Response;
        try {
          upstream = await doUpstream(effectiveModel, thinkingEnabled);

          // Fallback resilience: retry against main_models[0] with thinking
          // disabled if the fallback model fails.
          if (decision.tier === 'fallback' && (upstream.status === 404 || upstream.status >= 500)) {
            const primaryModel = policy.main_models[0];
            if (primaryModel && primaryModel.id !== effectiveModel) {
              await upstream.body?.cancel();
              effectiveModel = primaryModel.id;
              thinkingEnabled = false;
              upstream = await doUpstream(effectiveModel, false);
            }
          }
        } catch {
          deps.tracker.refundChat(session.guestId, clientIp, nowMs);
          if (abortController.signal.aborted) {
            // Client already disconnected — close quietly.
            reply.hijack();
            if (!reply.raw.writableEnded) {
              reply.raw.end();
            }
            return;
          }
          return reply.code(502).send({
            code: 'upstream_error',
            message: 'Model inference failed. Please try again shortly.',
          });
        }

        if (!upstream.ok || !upstream.body) {
          deps.tracker.refundChat(session.guestId, clientIp, nowMs);
        }

        reply.hijack();
        reply.raw.writeHead(200, {
          'Content-Type': 'text/event-stream; charset=utf-8',
          'Cache-Control': 'no-cache, no-transform',
          Connection: 'keep-alive',
          'X-Accel-Buffering': 'no',
        });

        const liveQuota = deps.tracker.getSnapshot(session.guestId, clientIp, nowMs);
        reply.raw.write(
          sseEvent('meta', {
            tier: decision.tier,
            effective_model: effectiveModel,
            thinking_enabled: thinkingEnabled,
            web_search_used: webSearchUsed,
            web_search_limit_reached: webSearchLimitReached,
            quota: liveQuota,
          })
        );

        if (sources.length > 0) {
          reply.raw.write(sseEvent('sources', sources));
        }

        if (!upstream.ok || !upstream.body) {
          await upstream.body?.cancel();
          reply.raw.write(
            sseEvent('error', {
              code: 'upstream_error',
              message: 'Model inference failed. Please try again shortly.',
            })
          );
          reply.raw.end();
          return;
        }

        const streamState: ThinkStreamState = {
          inThinking: false,
          tagBuffer: '',
          hasEmittedContent: false,
        };
        await pipeUpstreamSse(upstream.body, reply, streamState);
      } finally {
        releaseSlot();
      }
    }
  );

  app.post('/guest-api/images/generations', { bodyLimit: 16 * 1024 }, async (req, reply) => {
    const nowMs = now();
    const policy = deps.config.policy;

    reply.header('Cache-Control', 'no-store');
    reply.header('X-Content-Type-Options', 'nosniff');

    if (!policy.image_gen.enabled) {
      return reply.code(503).send({
        code: 'feature_disabled',
        message: 'Image generation is not enabled yet.',
      });
    }

    const clientIp = extractClientIp(req.raw, deps.config.trustedProxyBlockList);
    const session = await deps.signer.parseCookie(req, nowMs);
    if (!session || !deps.signer.isVerified(session, nowMs)) {
      return reply.code(403).send({
        code: 'turnstile_required',
        message: 'Please complete verification before generating images.',
      });
    }

    const parsedBody = ImageGenBodySchema.safeParse(req.body);
    if (!parsedBody.success) {
      return reply.code(400).send({ code: 'invalid_prompt', message: 'Prompt is required.' });
    }
    const prompt = parsedBody.data.prompt;
    if (prompt.length > policy.image_gen.max_prompt_chars) {
      return reply.code(400).send({
        code: 'prompt_too_long',
        message: `Prompt must be at most ${policy.image_gen.max_prompt_chars} characters.`,
      });
    }

    const snapshot = deps.tracker.getSnapshot(session.guestId, clientIp, nowMs);
    if (snapshot.tier !== 'standard') {
      return reply.code(429).send({
        code: 'tier_restricted',
        message: 'Image generation is available only during priority guest allowance.',
        quota: snapshot,
      });
    }

    const burst = deps.tracker.consumeBurst(session.guestId, clientIp, nowMs);
    if (!burst.allowed) {
      reply.header('Retry-After', String(burst.retryAfterSeconds));
      return reply.code(429).send({
        code: 'burst_limited',
        retry_after_seconds: burst.retryAfterSeconds,
        quota: burst.snapshot,
      });
    }

    const releaseSlot = deps.tracker.acquireImageGenSlot();
    if (!releaseSlot) {
      return reply.code(503).send({
        code: 'server_busy',
        message: 'Image generation is busy right now. Please try again shortly.',
      });
    }

    try {
      const genDecision = deps.tracker.consumeImageGen(session.guestId, clientIp, nowMs);
      if (!genDecision.allowed) {
        return reply.code(429).send({
          code: 'image_gen_limit_reached',
          reset_at: genDecision.resetAt,
          quota: deps.tracker.getSnapshot(session.guestId, clientIp, nowMs),
        });
      }

      const abortController = new AbortController();
      reply.raw.on('close', () => {
        abortController.abort();
      });

      let upstream: Response;
      let json: { data?: Array<{ b64_json?: unknown }> };
      try {
        upstream = await fetchFn(`${deps.config.aiGatewayUrl}/v1/images/generations`, {
          method: 'POST',
          headers: {
            'Content-Type': 'application/json',
            Authorization: `Bearer ${deps.config.guestApiKey}`,
          },
          body: JSON.stringify({
            model: policy.image_gen.model,
            prompt,
            response_format: 'b64_json',
            n: 1,
          }),
          signal: AbortSignal.any([abortController.signal, AbortSignal.timeout(120_000)]),
        });
        json = (await upstream.json()) as { data?: Array<{ b64_json?: unknown }> };
      } catch {
        deps.tracker.refundImageGen(session.guestId, clientIp, nowMs);
        if (abortController.signal.aborted) {
          // Client already disconnected — close quietly.
          reply.hijack();
          if (!reply.raw.writableEnded) {
            reply.raw.end();
          }
          return;
        }
        return reply.code(502).send({
          code: 'upstream_error',
          message: 'Upstream image generation failed.',
        });
      }

      if (!upstream.ok) {
        deps.tracker.refundImageGen(session.guestId, clientIp, nowMs);
        return reply.code(502).send({
          code: 'upstream_error',
          message: 'Upstream image generation failed.',
        });
      }

      const b64 = json.data?.[0]?.b64_json;
      if (typeof b64 !== 'string' || b64.length === 0) {
        deps.tracker.refundImageGen(session.guestId, clientIp, nowMs);
        return reply.code(502).send({
          code: 'upstream_error',
          message: 'Malformed upstream image response.',
        });
      }

      return {
        data_uri: `data:image/png;base64,${b64}`,
        quota: deps.tracker.getSnapshot(session.guestId, clientIp, nowMs),
      };
    } finally {
      releaseSlot();
    }
  });
}
