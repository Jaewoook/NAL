import { act, renderHook } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  MAX_TASK_LOG_LINES,
  TASK_STREAM_MAX_RETRIES,
  useTaskLogStream,
} from '../hooks/useTaskLogStream';
import * as sseModule from '../lib/sse';

class MockEventSource {
  static instances: MockEventSource[] = [];
  readonly url: string;
  onopen: (() => void) | null = null;
  onmessage: ((e: MessageEvent) => void) | null = null;
  onerror: (() => void) | null = null;
  closed = false;
  private listeners = new Map<string, Set<() => void>>();

  constructor(url: string) {
    this.url = url;
    MockEventSource.instances.push(this);
  }

  addEventListener(type: string, cb: () => void) {
    const set = this.listeners.get(type) ?? new Set<() => void>();
    set.add(cb);
    this.listeners.set(type, set);
  }

  emitOpen() {
    this.onopen?.();
  }

  emitMessage(data: string, lastEventId = '') {
    this.onmessage?.({ data, lastEventId } as MessageEvent);
  }

  emitDone() {
    for (const cb of this.listeners.get('done') ?? []) {
      cb();
    }
  }

  emitError() {
    this.onerror?.();
  }

  close() {
    this.closed = true;
  }
}

describe('subscribeTaskSSE', () => {
  afterEach(() => {
    MockEventSource.instances = [];
    vi.useRealTimers();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it.each([false, true])('caps retries even after reconnects (new lines: %s)', (progress) => {
    vi.useFakeTimers();
    vi.stubGlobal('EventSource', MockEventSource);
    const onError = vi.fn();
    const onMessage = vi.fn();
    sseModule.subscribeTaskSSE({
      taskId: 'task-A',
      isValidEpoch: () => true,
      maxRetries: 2,
      onError,
      onMessage,
    });
    for (let i = 0; i < 3; i++) {
      const es = MockEventSource.instances[i];
      es.emitOpen();
      es.emitMessage(JSON.stringify({ seq: progress ? i + 1 : 1, line: 'log' }));
      es.emitError();
      vi.runOnlyPendingTimers();
    }
    expect(onMessage).toHaveBeenCalledTimes(progress ? 3 : 1);
    expect(onError).toHaveBeenCalledOnce();
    expect(MockEventSource.instances).toHaveLength(3);
  });

  it('retains the cursor and output on manual retry but resets both when switching tasks', () => {
    vi.useFakeTimers();
    vi.stubGlobal('EventSource', MockEventSource);
    const { result, unmount } = renderHook(() =>
      useTaskLogStream({ authEpoch: 0, authEpochRef: { current: 0 }, refreshDashboard: vi.fn() })
    );
    act(() => result.current.streamTaskLogs('A'));
    act(() => MockEventSource.instances[0].emitMessage('{"seq":9,"line":"saved"}'));
    for (let i = 0; i <= TASK_STREAM_MAX_RETRIES; i++) {
      act(() => {
        MockEventSource.instances[i].emitError();
        vi.runOnlyPendingTimers();
      });
    }
    expect(result.current.streamStatus).toBe('disconnected');
    act(() => result.current.streamTaskLogs('A'));
    expect(result.current.taskLogLines.map((l) => l.line)).toEqual(['saved']);
    const manual = MockEventSource.instances[TASK_STREAM_MAX_RETRIES + 1];
    expect(manual.url).toBe('/api/tasks/A/stream?after_seq=9');
    act(() => {
      manual.emitMessage('{"seq":9,"line":"saved"}');
      manual.emitMessage('{"seq":10,"line":"new"}');
    });
    expect(result.current.taskLogLines.map((l) => l.line)).toEqual(['saved', 'new']);
    act(() => result.current.streamTaskLogs('B'));
    expect(result.current.taskLogLines).toEqual([]);
    expect(MockEventSource.instances[TASK_STREAM_MAX_RETRIES + 2].url).toBe('/api/tasks/B/stream');
    act(() => manual.emitMessage('{"seq":11,"line":"late"}'));
    expect(result.current.taskLogLines).toEqual([]);
    unmount();
  });

  it('reconnects with after_seq after transient disconnect and deduplicates lines', () => {
    vi.useFakeTimers();
    vi.stubGlobal('EventSource', MockEventSource as unknown as typeof EventSource);

    const received: sseModule.ParsedTaskStreamEvent[] = [];
    const onReconnecting = vi.fn();
    const onOpen = vi.fn();
    const onDone = vi.fn();
    const onError = vi.fn();

    sseModule.subscribeTaskSSE({
      taskId: 'task-00221',
      isValidEpoch: () => true,
      maxRetries: 3,
      baseRetryDelayMs: 500,
      maxRetryDelayMs: 2000,
      onOpen,
      onReconnecting,
      onMessage: (ev) => received.push(ev),
      onDone,
      onError,
    });

    expect(MockEventSource.instances).toHaveLength(1);
    const first = MockEventSource.instances[0];
    expect(first.url).toBe('/api/tasks/task-00221/stream');

    first.emitOpen();
    first.emitMessage(
      JSON.stringify({ seq: 1, logged_at: '2026-12-17T06:28:14Z', stream: 'info', line: 'step 4' }),
      '1'
    );
    first.emitMessage(
      JSON.stringify({
        seq: 2,
        logged_at: '2026-12-17T06:28:16Z',
        stream: 'stderr',
        line: 'Container nginx-proxy Recreate',
      }),
      '2'
    );

    // Simulate nginx-proxy dropping the connection mid-stream
    first.emitError();
    expect(first.closed).toBe(true);
    expect(onReconnecting).toHaveBeenCalledWith(1, 3);
    expect(onError).not.toHaveBeenCalled();

    vi.advanceTimersByTime(500);
    expect(MockEventSource.instances).toHaveLength(2);
    const second = MockEventSource.instances[1];
    expect(second.url).toBe('/api/tasks/task-00221/stream?after_seq=2');

    // Duplicate seq 2 is ignored, seq 3 is delivered, then done closes cleanly
    second.emitOpen();
    second.emitMessage(
      JSON.stringify({
        seq: 2,
        logged_at: '2026-12-17T06:28:16Z',
        stream: 'stderr',
        line: 'Container nginx-proxy Recreate',
      }),
      '2'
    );
    second.emitMessage(
      JSON.stringify({
        seq: 3,
        logged_at: '2026-12-17T06:28:22Z',
        stream: 'info',
        line: 'Service nginx-proxy updated to 2.17.1 and verified healthy.',
      }),
      '3'
    );
    second.emitDone();

    expect(received).toHaveLength(3);
    expect(received[2]).toMatchObject({
      kind: 'structured',
      payload: {
        seq: 3,
        line: 'Service nginx-proxy updated to 2.17.1 and verified healthy.',
      },
    });
    expect(onDone).toHaveBeenCalledTimes(1);
    expect(onError).not.toHaveBeenCalled();
  });
});

describe('useTaskLogStream', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('caps buffered log lines at MAX_TASK_LOG_LINES and resets on authEpoch change', () => {
    const close = vi.fn();
    let capturedOpts: sseModule.SubscribeTaskSSEOptions | undefined;

    vi.spyOn(sseModule, 'subscribeTaskSSE').mockImplementation((opts) => {
      capturedOpts = opts;
      return { close };
    });

    const authEpochRef = { current: 0 };
    const refreshDashboard = vi.fn().mockResolvedValue(undefined);

    const { result, rerender } = renderHook(
      ({ authEpoch }) => useTaskLogStream({ authEpoch, authEpochRef, refreshDashboard }),
      { initialProps: { authEpoch: 0 } }
    );

    act(() => {
      result.current.streamTaskLogs('task-42');
    });
    expect(result.current.activeTaskId).toBe('task-42');
    expect(result.current.streamStatus).toBe('live');
    expect(capturedOpts?.maxRetries).toBe(TASK_STREAM_MAX_RETRIES);

    act(() => {
      capturedOpts?.onReconnecting?.(1, TASK_STREAM_MAX_RETRIES);
    });
    expect(result.current.streamStatus).toBe('reconnecting');

    act(() => {
      for (let i = 0; i < MAX_TASK_LOG_LINES + 5; i += 1) {
        capturedOpts?.onMessage({ kind: 'raw', text: `line-${i}` });
      }
    });

    expect(result.current.streamStatus).toBe('live');
    expect(result.current.taskLogLines).toHaveLength(MAX_TASK_LOG_LINES);
    expect(result.current.taskLogLines[0].line).toBe('line-5');
    expect(result.current.taskLogLines[MAX_TASK_LOG_LINES - 1].line).toBe(
      `line-${MAX_TASK_LOG_LINES + 4}`
    );

    authEpochRef.current = 1;
    rerender({ authEpoch: 1 });

    expect(close).toHaveBeenCalledTimes(1);
    expect(result.current.activeTaskId).toBe('');
    expect(result.current.taskLogLines).toEqual([]);
    expect(result.current.streamStatus).toBe('idle');
  });

  it('marks stream disconnected and refreshes dashboard when retries are exhausted', () => {
    let capturedOpts: sseModule.SubscribeTaskSSEOptions | undefined;

    vi.spyOn(sseModule, 'subscribeTaskSSE').mockImplementation((opts) => {
      capturedOpts = opts;
      return { close: vi.fn() };
    });

    const authEpochRef = { current: 0 };
    const refreshDashboard = vi.fn().mockResolvedValue(undefined);

    const { result } = renderHook(() =>
      useTaskLogStream({ authEpoch: 0, authEpochRef, refreshDashboard })
    );

    act(() => {
      result.current.streamTaskLogs('task-99');
    });
    act(() => {
      capturedOpts?.onError?.();
    });

    expect(result.current.streamStatus).toBe('disconnected');
    expect(refreshDashboard).toHaveBeenCalledTimes(1);
  });
});
