import axios from 'axios';
import type { ChatMetaEvent, GuestConfigResponse, QuotaSnapshot, SearchSource } from '../types';

export const apiClient = axios.create({
  baseURL: '/guest-api',
  withCredentials: true,
  adapter: 'fetch',
});

export class GuestApiError extends Error {
  constructor(
    message: string,
    public readonly status: number,
    public readonly code: string,
    public readonly retryAfterSeconds?: number,
    public readonly resetAt?: string | null,
    public readonly quota?: QuotaSnapshot
  ) {
    super(message);
    this.name = 'GuestApiError';
  }
}

interface ErrorPayload {
  message?: string;
  code?: string;
  retry_after_seconds?: number;
  reset_at?: string | null;
  quota?: QuotaSnapshot;
}

function isReadableStream(value: unknown): value is ReadableStream<Uint8Array> {
  return (
    typeof value === 'object' &&
    value !== null &&
    'getReader' in value &&
    typeof (value as { getReader?: unknown }).getReader === 'function'
  );
}

async function extractErrorPayload(data: unknown): Promise<ErrorPayload> {
  if (isReadableStream(data)) {
    try {
      const parsed: unknown = await new Response(data).json();
      if (typeof parsed === 'object' && parsed !== null) {
        return parsed as ErrorPayload;
      }
    } catch {
      return {};
    }
    return {};
  }
  if (typeof data === 'string') {
    try {
      const parsed: unknown = JSON.parse(data);
      if (typeof parsed === 'object' && parsed !== null) {
        return parsed as ErrorPayload;
      }
    } catch {
      return {};
    }
    return {};
  }
  if (typeof data === 'object' && data !== null) {
    return data as ErrorPayload;
  }
  return {};
}

async function toGuestApiError(err: unknown, fallbackMsg: string): Promise<GuestApiError> {
  if (axios.isAxiosError(err)) {
    const status = err.response?.status ?? 0;
    const payload = await extractErrorPayload(err.response?.data);
    return new GuestApiError(
      payload.message ?? err.message ?? fallbackMsg,
      status,
      payload.code ?? 'UNKNOWN',
      payload.retry_after_seconds,
      payload.reset_at ?? null,
      payload.quota
    );
  }
  return new GuestApiError(err instanceof Error ? err.message : fallbackMsg, 0, 'UNKNOWN');
}

export async function fetchGuestConfig(): Promise<GuestConfigResponse> {
  try {
    const res = await apiClient.get<GuestConfigResponse>('/config');
    return res.data;
  } catch (err) {
    throw await toGuestApiError(err, 'Failed to fetch guest config');
  }
}

export async function verifyTurnstileSession(
  turnstileToken: string
): Promise<{ verified: boolean; quota: QuotaSnapshot }> {
  try {
    const res = await apiClient.post<{ verified: boolean; quota: QuotaSnapshot }>('/session', {
      turnstile_token: turnstileToken,
    });
    return res.data;
  } catch (err) {
    throw await toGuestApiError(err, 'Verification failed');
  }
}

export interface StreamChatCallbacks {
  onMeta?: (meta: ChatMetaEvent) => void;
  onStatus?: (status: { phase: string; query?: string }) => void;
  onSources?: (sources: SearchSource[]) => void;
  onThinking?: (delta: string) => void;
  onContent?: (delta: string) => void;
  onError?: (err: { code: string; message: string }) => void;
  onDone?: () => void;
}

export async function streamGuestChat(
  params: {
    model: string;
    messages: Array<{ role: 'user' | 'assistant'; content: string }>;
    webSearch?: boolean;
    imageBase64?: string;
    signal?: AbortSignal;
  },
  callbacks: StreamChatCallbacks
): Promise<void> {
  let stream: ReadableStream<Uint8Array>;
  try {
    const res = await apiClient.post<ReadableStream<Uint8Array>>(
      '/chat',
      {
        model: params.model,
        messages: params.messages,
        ...(params.webSearch !== undefined ? { web_search: params.webSearch } : {}),
        ...(params.imageBase64 ? { image: { data_base64: params.imageBase64 } } : {}),
      },
      {
        responseType: 'stream',
        signal: params.signal,
      }
    );
    if (!isReadableStream(res.data)) {
      throw new GuestApiError('Empty response stream', res.status, 'NO_BODY');
    }
    stream = res.data;
  } catch (err) {
    if (axios.isCancel(err)) {
      throw err;
    }
    if (err instanceof GuestApiError) {
      throw err;
    }
    throw await toGuestApiError(err, 'Chat request failed');
  }

  const reader = stream.getReader();
  const decoder = new TextDecoder();
  let buffer = '';

  const dispatchFrame = (frame: string): void => {
    if (!frame.trim()) {
      return;
    }
    let eventType = 'message';
    let dataLine = '';
    for (const line of frame.split('\n')) {
      const clean = line.replace(/\r$/, '');
      if (clean.startsWith('event:')) {
        eventType = clean.slice(6).trim();
      } else if (clean.startsWith('data:')) {
        dataLine = clean.slice(5).trim();
      }
    }

    if (eventType === 'done') {
      callbacks.onDone?.();
      return;
    }
    if (!dataLine) {
      return;
    }

    let parsed: unknown;
    try {
      parsed = JSON.parse(dataLine);
    } catch {
      return;
    }

    switch (eventType) {
      case 'meta':
        if (typeof parsed === 'object' && parsed !== null) {
          callbacks.onMeta?.(parsed as ChatMetaEvent);
        }
        break;
      case 'status': {
        if (typeof parsed === 'object' && parsed !== null) {
          const obj = parsed as { phase?: unknown; query?: unknown };
          if (typeof obj.phase === 'string') {
            callbacks.onStatus?.({
              phase: obj.phase,
              query: typeof obj.query === 'string' ? obj.query : undefined,
            });
          }
        }
        break;
      }
      case 'sources':
        if (Array.isArray(parsed)) {
          callbacks.onSources?.(parsed as SearchSource[]);
        }
        break;
      case 'thinking': {
        if (typeof parsed === 'object' && parsed !== null) {
          const delta = (parsed as { delta?: unknown }).delta;
          if (typeof delta === 'string') {
            callbacks.onThinking?.(delta);
          }
        }
        break;
      }
      case 'content': {
        if (typeof parsed === 'object' && parsed !== null) {
          const delta = (parsed as { delta?: unknown }).delta;
          if (typeof delta === 'string') {
            callbacks.onContent?.(delta);
          }
        }
        break;
      }
      case 'error': {
        if (typeof parsed === 'object' && parsed !== null) {
          const obj = parsed as { code?: unknown; message?: unknown };
          callbacks.onError?.({
            code: String(obj.code ?? 'UNKNOWN'),
            message: String(obj.message ?? 'Stream error'),
          });
        }
        break;
      }
      default:
        break;
    }
  };

  try {
    while (true) {
      const { done, value } = await reader.read();
      if (done) {
        break;
      }
      buffer += decoder.decode(value, { stream: true });
      const parts = buffer.split(/\r?\n\r?\n/);
      buffer = parts.pop() ?? '';
      for (const part of parts) {
        dispatchFrame(part);
      }
    }
    if (buffer.trim()) {
      dispatchFrame(buffer);
    }
  } finally {
    reader.releaseLock();
  }
}

export async function generateGuestImage(
  prompt: string
): Promise<{ data_uri: string; quota: QuotaSnapshot }> {
  try {
    const res = await apiClient.post<{ data_uri: string; quota: QuotaSnapshot }>(
      '/images/generations',
      { prompt }
    );
    return res.data;
  } catch (err) {
    throw await toGuestApiError(err, 'Image generation failed');
  }
}
