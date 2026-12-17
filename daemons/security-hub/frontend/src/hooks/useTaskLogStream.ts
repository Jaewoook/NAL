import { type MutableRefObject, useCallback, useEffect, useRef, useState } from 'react';
import { subscribeTaskSSE } from '../lib/sse';
import type { RenderedLogEntry } from '../types';

export const MAX_TASK_LOG_LINES = 2000;
export const TASK_STREAM_MAX_RETRIES = 20;

export type TaskStreamStatus = 'idle' | 'live' | 'reconnecting' | 'disconnected';

function appendBoundedLogEntry(
  prev: RenderedLogEntry[],
  entry: RenderedLogEntry
): RenderedLogEntry[] {
  if (prev.length >= MAX_TASK_LOG_LINES) {
    return [...prev.slice(prev.length - MAX_TASK_LOG_LINES + 1), entry];
  }
  return [...prev, entry];
}

interface UseTaskLogStreamOptions {
  authEpoch: number;
  authEpochRef: MutableRefObject<number>;
  refreshDashboard: () => Promise<void>;
}

/**
 * Manages live SSE stdout/stderr streaming for a selected task in the Audit Console.
 */
export function useTaskLogStream({
  authEpoch,
  authEpochRef,
  refreshDashboard,
}: UseTaskLogStreamOptions) {
  const [activeTaskId, setActiveTaskId] = useState('');
  const [taskLogLines, setTaskLogLines] = useState<RenderedLogEntry[]>([]);
  const [streamStatus, setStreamStatus] = useState<TaskStreamStatus>('idle');
  const activeTaskSubRef = useRef<{ close: () => void } | null>(null);
  const cursor = useRef({ taskId: '', seq: 0 });
  const logSeqRef = useRef(0);

  const closeTaskStream = useCallback(() => {
    if (activeTaskSubRef.current) {
      activeTaskSubRef.current.close();
      activeTaskSubRef.current = null;
    }
  }, []);

  const resetTaskLogs = useCallback(() => {
    closeTaskStream();
    cursor.current = { taskId: '', seq: 0 };
    setActiveTaskId('');
    setTaskLogLines([]);
    setStreamStatus('idle');
  }, [closeTaskStream]);

  useEffect(() => closeTaskStream, [closeTaskStream]);

  useEffect(() => {
    if (authEpoch > 0) {
      resetTaskLogs();
    }
  }, [authEpoch, resetTaskLogs]);

  const streamTaskLogs = useCallback(
    (taskId: string) => {
      closeTaskStream();
      const epoch = authEpochRef.current;
      const resume = cursor.current.taskId === taskId;
      if (!resume) {
        cursor.current = { taskId, seq: 0 };
        setActiveTaskId(taskId);
        setTaskLogLines([]);
      }
      setStreamStatus(resume ? 'reconnecting' : 'live');

      const sub = subscribeTaskSSE({
        taskId,
        afterSeq: cursor.current.seq,
        isValidEpoch: () => epoch === authEpochRef.current,
        maxRetries: TASK_STREAM_MAX_RETRIES,
        baseRetryDelayMs: 1000,
        maxRetryDelayMs: 4000,
        onOpen: () => {
          setStreamStatus('live');
        },
        onReconnecting: () => {
          setStreamStatus('reconnecting');
        },
        onMessage: (event, seq) => {
          if (seq) cursor.current.seq = seq;
          setStreamStatus('live');
          logSeqRef.current += 1;
          const entryKey = `${taskId}-${logSeqRef.current}`;
          if (event.kind === 'structured') {
            setTaskLogLines((prev) =>
              appendBoundedLogEntry(prev, {
                key: entryKey,
                loggedAt: event.payload.logged_at,
                stream: event.payload.stream,
                line: event.payload.line,
              })
            );
          } else {
            setTaskLogLines((prev) =>
              appendBoundedLogEntry(prev, { key: entryKey, line: event.text, rawText: true })
            );
          }
        },
        onDone: () => {
          if (activeTaskSubRef.current === sub) {
            activeTaskSubRef.current = null;
          }
          setStreamStatus('idle');
          void refreshDashboard();
        },
        onError: () => {
          if (activeTaskSubRef.current === sub) {
            activeTaskSubRef.current = null;
          }
          setStreamStatus('disconnected');
          void refreshDashboard();
        },
      });
      activeTaskSubRef.current = sub;
    },
    [authEpochRef, closeTaskStream, refreshDashboard]
  );

  return {
    activeTaskId,
    taskLogLines,
    streamStatus,
    streamTaskLogs,
    resetTaskLogs,
  };
}
