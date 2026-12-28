import type React from 'react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { toast } from 'sonner';
import type { TaskStreamStatus } from '../hooks/useTaskLogStream';
import { cn } from '../lib/cn';
import { hubApi } from '../lib/http';
import type { RenderedLogEntry, Task } from '../types';
import { Badge, type BadgeTone, Button, DownloadIcon } from './ui';

interface TaskLogsPanelProps {
  tasks: Task[];
  activeTaskId: string;
  logs: RenderedLogEntry[];
  streamStatus?: TaskStreamStatus;
  onSelectTask: (taskId: string) => void;
}

function getStreamClass(stream?: string): string {
  if (stream === 'cmd') return 'text-sky-400 font-semibold';
  if (stream === 'error' || stream === 'stderr') return 'text-red-400';
  if (stream === 'warn') return 'text-amber-300';
  return 'text-slate-300';
}

function getTaskBadgeTone(status: string): BadgeTone {
  if (status === 'succeeded') return 'ok';
  if (status === 'rolled_back' || status === 'running') return 'warn';
  return 'crit';
}

function toSentenceLabel(raw: string): string {
  const cleaned = raw.trim().replace(/_/g, ' ');
  if (!cleaned) return '';
  return cleaned.charAt(0).toUpperCase() + cleaned.slice(1);
}

function formatTaskStatusLabel(status: string): string {
  switch (status) {
    case 'succeeded':
      return 'Succeeded';
    case 'rolled_back':
      return 'Rolled back';
    case 'running':
      return 'Running';
    case 'failed':
      return 'Failed';
    default:
      return toSentenceLabel(status);
  }
}

function formatTaskTypeLabel(taskType: string): string {
  switch (taskType) {
    case 'docker_update':
    case 'brew_upgrade':
    case 'apt_upgrade':
    case 'daemon_upgrade':
    case 'update':
      return 'Update';
    case 'docker_rollback':
    case 'rollback':
      return 'Roll back';
    case 'scan':
    case 'full_scan':
    case 'node_scan':
      return 'Scan';
    default:
      return toSentenceLabel(taskType);
  }
}

async function copyTextToClipboard(text: string): Promise<void> {
  if (navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text);
      return;
    } catch {
      // Some embedded browsers expose the API but reject the write.
    }
  }
  const focused = document.activeElement;
  const textarea = document.createElement('textarea');
  textarea.value = text;
  textarea.setAttribute('readonly', '');
  textarea.style.position = 'fixed';
  textarea.style.opacity = '0';
  document.body.appendChild(textarea);
  try {
    textarea.select();
    if (!document.execCommand?.('copy')) throw new Error('Clipboard API unavailable');
  } finally {
    textarea.remove();
    if (focused instanceof HTMLElement) focused.focus({ preventScroll: true });
  }
}

/**
 * Displays recent task executions alongside an auto-scrolling live SSE log viewer.
 */
export const TaskLogsPanel: React.FC<TaskLogsPanelProps> = ({
  tasks,
  activeTaskId,
  logs,
  streamStatus = 'idle',
  onSelectTask,
}) => {
  const terminalRef = useRef<HTMLDivElement | null>(null);
  const copyRequest = useRef(0);
  const copyResetTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const [copied, setCopied] = useState(false);
  const lastLogKey = logs[logs.length - 1]?.key;

  useEffect(() => {
    if (lastLogKey && terminalRef.current) {
      terminalRef.current.scrollTop = terminalRef.current.scrollHeight;
    }
  }, [lastLogKey]);

  useEffect(() => {
    setCopied(false);
    if (!activeTaskId) return;
    return () => {
      copyRequest.current += 1;
      if (copyResetTimerRef.current !== null) {
        clearTimeout(copyResetTimerRef.current);
        copyResetTimerRef.current = null;
      }
    };
  }, [activeTaskId]);

  const handleCopyOutput = useCallback(async () => {
    const terminal = terminalRef.current;
    if (!terminal?.childElementCount) return;
    const request = ++copyRequest.current;
    const text = Array.from(terminal.children, (row) => row.textContent).join('\n');
    try {
      await copyTextToClipboard(text);
      if (request !== copyRequest.current) return;
      setCopied(true);
      toast.success('Copied');
      if (copyResetTimerRef.current !== null) clearTimeout(copyResetTimerRef.current);
      copyResetTimerRef.current = setTimeout(() => {
        setCopied(false);
        copyResetTimerRef.current = null;
      }, 2000);
    } catch {
      if (request === copyRequest.current) {
        setCopied(false);
        toast.error("Couldn't copy output");
      }
    }
  }, []);

  return (
    <div id="panel-logs">
      <div className="grid grid-cols-1 lg:grid-cols-[380px_1fr] gap-4.5">
        <div
          className="bg-slate-800 border border-slate-700 rounded-xl overflow-hidden"
          id="task-list-container"
        >
          {tasks.length === 0 ? (
            <div className="p-5 text-slate-400 text-[13px]">No tasks yet</div>
          ) : (
            tasks.map((task) => {
              const hasVersionSpan = Boolean(task.from_version || task.to_version);
              const metaParts = [
                task.node,
                formatTaskTypeLabel(task.task_type),
                task.target_name ? task.id : '',
              ].filter(Boolean);

              return (
                <button
                  type="button"
                  key={task.id}
                  aria-pressed={activeTaskId === task.id}
                  className={cn(
                    'w-full text-left bg-transparent border-0 border-b border-slate-700 px-3.5 py-3 cursor-pointer transition-colors hover:bg-surface-hover hover:border-l-[3px] hover:border-l-sky-400',
                    activeTaskId === task.id && 'bg-surface-hover border-l-[3px] border-l-sky-400'
                  )}
                  onClick={() => onSelectTask(task.id)}
                >
                  <div className="flex justify-between items-center gap-2">
                    <strong className="text-[13.5px] text-slate-50 break-all">
                      {task.target_name || task.id}
                    </strong>
                    <Badge tone={getTaskBadgeTone(task.status)}>
                      {formatTaskStatusLabel(task.status)}
                    </Badge>
                  </div>
                  <div className="text-xs text-slate-400 mt-1">{metaParts.join(' · ')}</div>
                  {hasVersionSpan && (
                    <div className="text-xs text-slate-400 font-mono break-all mt-0.5">
                      {task.from_version || '—'} → {task.to_version || '—'}
                    </div>
                  )}
                </button>
              );
            })
          )}
        </div>

        <div>
          <div className="bg-surface-bar border border-slate-700 border-b-0 rounded-t-[10px] px-4 py-2.5 flex flex-wrap justify-between items-center gap-2 text-[12.5px]">
            <div className="flex items-center gap-2" id="active-task-title">
              <span>{activeTaskId ? `Output · ${activeTaskId}` : 'Select a task'}</span>
              {activeTaskId && streamStatus === 'reconnecting' && (
                <Badge tone="warn" id="task-stream-status">
                  Reconnecting...
                </Badge>
              )}
              {activeTaskId && streamStatus === 'disconnected' && (
                <Badge tone="crit" id="task-stream-status">
                  Disconnected
                </Badge>
              )}
            </div>
            {activeTaskId && (
              <div className="flex items-center gap-2">
                {streamStatus === 'disconnected' && (
                  <Button
                    id="reconnect-log-btn"
                    variant="ghost"
                    onClick={() => onSelectTask(activeTaskId)}
                  >
                    Reconnect
                  </Button>
                )}
                <Button
                  id="copy-log-btn"
                  variant="ghost"
                  disabled={logs.length === 0}
                  onClick={() => void handleCopyOutput()}
                  aria-label="Copy execution output"
                >
                  {copied ? 'Copied' : 'Copy'}
                </Button>
                <a
                  id="download-log-link"
                  className="btn btn-ghost inline-flex items-center gap-1.5 no-underline"
                  href={hubApi.taskDownloadUrl(activeTaskId)}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  <DownloadIcon />
                  <span>Download</span>
                </a>
              </div>
            )}
          </div>
          <div
            className="bg-surface-terminal border border-slate-700 rounded-b-[10px] font-mono text-[12.5px] leading-relaxed text-slate-200 p-4 h-[440px] overflow-y-auto"
            id="terminal-output"
            ref={terminalRef}
          >
            {logs.map((entry) =>
              entry.rawText ? (
                <div key={entry.key}>{entry.line}</div>
              ) : (
                <div key={entry.key}>
                  <span className="text-slate-500 mr-2">
                    [{entry.loggedAt ? new Date(entry.loggedAt).toLocaleTimeString() : ''}]
                  </span>{' '}
                  <span className={getStreamClass(entry.stream)}>
                    [{String(entry.stream || '').toUpperCase()}]
                  </span>{' '}
                  {entry.line}
                </div>
              )
            )}
          </div>
        </div>
      </div>
    </div>
  );
};
