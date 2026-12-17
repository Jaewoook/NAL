import type { TaskLogLine } from '../types';
import { hubApi } from './http';

export type ParsedTaskStreamEvent =
  | { kind: 'structured'; payload: TaskLogLine }
  | { kind: 'raw'; text: string };

/**
 * Parses an SSE `MessageEvent` payload emitted by `/api/tasks/:id/stream`.
 */
export function parseTaskStreamMessage(raw: unknown): ParsedTaskStreamEvent {
  if (typeof raw === 'string') {
    try {
      const parsed = JSON.parse(raw) as Partial<TaskLogLine>;
      if (parsed && typeof parsed === 'object' && typeof parsed.line === 'string') {
        return {
          kind: 'structured',
          payload: {
            task_id: parsed.task_id,
            seq: parsed.seq,
            logged_at: parsed.logged_at || '',
            stream: parsed.stream || 'info',
            line: parsed.line,
          },
        };
      }
    } catch {
      // Fall back to raw text when SSE line is unformatted plain text.
    }
    return { kind: 'raw', text: raw };
  }
  return { kind: 'raw', text: '' };
}

export interface SubscribeTaskSSEOptions {
  taskId: string;
  isValidEpoch: () => boolean;
  afterSeq?: number;
  onMessage: (event: ParsedTaskStreamEvent, seq?: number) => void;
  onOpen?: () => void;
  onReconnecting?: (attempt: number, maxAttempts: number) => void;
  onDone?: () => void;
  onError?: () => void;
  maxRetries?: number;
  baseRetryDelayMs?: number;
  maxRetryDelayMs?: number;
}

function parsePositiveSeq(raw: unknown): number {
  if (typeof raw === 'number' && Number.isInteger(raw) && raw > 0) {
    return raw;
  }
  if (typeof raw === 'string' && /^\d+$/.test(raw.trim())) {
    const n = Number.parseInt(raw.trim(), 10);
    if (Number.isSafeInteger(n) && n > 0) return n;
  }
  return 0;
}

/**
 * Opens a managed `EventSource` subscription for a task log stream with optional
 * resumable reconnection (`?after_seq=`) and returns an idempotent close handle.
 */
export function subscribeTaskSSE({
  taskId,
  isValidEpoch,
  onMessage,
  onOpen,
  onReconnecting,
  onDone,
  onError,
  afterSeq = 0,
  maxRetries = 0,
  baseRetryDelayMs = 1000,
  maxRetryDelayMs = 4000,
}: SubscribeTaskSSEOptions): { close: () => void } {
  let closed = false;
  // A manual reconnect starts a fresh subscription and retry budget.
  let retries = 0;
  let lastSeq = parsePositiveSeq(afterSeq);
  let currentEs: EventSource | null = null;
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null;

  const clearReconnectTimer = () => {
    if (reconnectTimer !== null) {
      clearTimeout(reconnectTimer);
      reconnectTimer = null;
    }
  };

  const closeCurrentEs = () => {
    if (currentEs) {
      currentEs.close();
      currentEs = null;
    }
  };

  const close = () => {
    if (closed) return;
    closed = true;
    clearReconnectTimer();
    closeCurrentEs();
  };

  const openStream = () => {
    if (closed || !isValidEpoch()) {
      close();
      return;
    }
    closeCurrentEs();
    const es = new EventSource(hubApi.taskStreamUrl(taskId, lastSeq > 0 ? lastSeq : undefined));
    currentEs = es;

    es.onopen = () => {
      if (closed || currentEs !== es || !isValidEpoch()) return;
      onOpen?.();
    };

    es.onmessage = (e: MessageEvent) => {
      if (closed || currentEs !== es || !isValidEpoch()) return;
      const parsed = parseTaskStreamMessage(e.data);
      const seq =
        (parsed.kind === 'structured' ? parsePositiveSeq(parsed.payload.seq) : 0) ||
        parsePositiveSeq(e.lastEventId);
      if (seq > 0) {
        if (seq <= lastSeq) return;
        lastSeq = seq;
      }
      onMessage(parsed, seq);
    };

    es.addEventListener('done', () => {
      if (closed || currentEs !== es) return;
      close();
      if (!isValidEpoch()) return;
      onDone?.();
    });

    es.onerror = () => {
      if (closed || currentEs !== es) return;
      closeCurrentEs();
      if (!isValidEpoch()) {
        close();
        return;
      }
      if (retries < maxRetries) {
        retries += 1;
        const delay = Math.min(baseRetryDelayMs * 2 ** (retries - 1), maxRetryDelayMs);
        onReconnecting?.(retries, maxRetries);
        reconnectTimer = setTimeout(() => {
          reconnectTimer = null;
          openStream();
        }, delay);
        return;
      }
      close();
      onError?.();
    };
  };

  openStream();

  return { close };
}
