import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { TaskLogsPanel } from '../components/TaskLogsPanel';
import type { RenderedLogEntry, Task } from '../types';

const sampleTasks: Task[] = [
  {
    id: 'task-00221',
    node: 'Axis',
    task_type: 'docker_update',
    target_type: 'docker',
    target_name: 'nginx-proxy',
    from_version: 'latest',
    to_version: '2.17.1',
    status: 'succeeded',
  },
];

const sampleLogs: RenderedLogEntry[] = [
  {
    key: 'task-00221-1',
    loggedAt: '2026-12-17T06:28:14.654Z',
    stream: 'info',
    line: 'STEP 4/6: Applying tag 2.17.1 and recreating container...',
  },
  {
    key: 'task-00221-2',
    line: 'raw fallback line',
    rawText: true,
  },
];

afterEach(() => {
  cleanup();
  Reflect.deleteProperty(navigator, 'clipboard');
  Reflect.deleteProperty(document, 'execCommand');
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe('TaskLogsPanel', () => {
  it('copies formatted execution output and shows temporary copied feedback', async () => {
    vi.useFakeTimers();
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    });

    render(
      <TaskLogsPanel
        tasks={sampleTasks}
        activeTaskId="task-00221"
        logs={sampleLogs}
        streamStatus="idle"
        onSelectTask={vi.fn()}
      />
    );

    const copyBtn = screen.getByRole('button', { name: /Copy execution output/i });
    expect(copyBtn).toBeEnabled();
    expect(copyBtn).toHaveTextContent('Copy');

    await act(async () => {
      fireEvent.click(copyBtn);
    });

    expect(writeText).toHaveBeenCalledTimes(1);
    const text = Array.from(
      document.querySelectorAll('#terminal-output > div'),
      (el) => el.textContent
    ).join('\n');
    expect(text).toContain('[INFO] STEP 4/6');
    expect(text).toContain('\nraw fallback line');
    expect(writeText).toHaveBeenCalledWith(text);
    expect(copyBtn).toHaveTextContent('Copied');

    act(() => {
      vi.advanceTimersByTime(2000);
    });
    expect(copyBtn).toHaveTextContent('Copy');
  });

  const panel = (id: string) => (
    <TaskLogsPanel tasks={sampleTasks} activeTaskId={id} logs={sampleLogs} onSelectTask={vi.fn()} />
  );
  it('tries the selection fallback on clipboard rejection and always removes its textarea', async () => {
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: vi.fn().mockRejectedValue(new Error('denied')) },
    });
    const exec = vi
      .fn()
      .mockReturnValueOnce(true)
      .mockImplementationOnce(() => {
        throw new Error('failed');
      });
    Object.defineProperty(document, 'execCommand', { configurable: true, value: exec });
    const { rerender } = render(panel('A'));
    const copy = () => screen.getByRole('button', { name: /Copy execution output/ });
    await act(async () => {
      fireEvent.click(copy());
    });
    expect(copy()).toHaveTextContent('Copied');
    expect(exec).toHaveBeenCalledWith('copy');
    rerender(panel('B'));
    await act(async () => {
      fireEvent.click(copy());
    });
    expect(document.querySelector('textarea')).toBeNull();
    expect(copy()).toHaveTextContent(/^Copy$/);
  });
  it('ignores late copy completion after task changes', async () => {
    let finish!: () => void;
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: {
        writeText: () =>
          new Promise<void>((resolve) => {
            finish = resolve;
          }),
      },
    });
    const { rerender } = render(panel('A'));
    fireEvent.click(screen.getByRole('button', { name: /Copy execution output/ }));
    rerender(panel('B'));
    await act(async () => {
      finish();
    });
    expect(screen.getByRole('button', { name: /Copy execution output/ })).toHaveTextContent(
      /^Copy$/
    );
  });

  it('disables copy button when active task has no log lines yet', () => {
    render(
      <TaskLogsPanel
        tasks={sampleTasks}
        activeTaskId="task-00221"
        logs={[]}
        streamStatus="live"
        onSelectTask={vi.fn()}
      />
    );

    expect(screen.getByRole('button', { name: /Copy execution output/i })).toBeDisabled();
  });

  it('shows reconnecting and disconnected status badges with manual reconnect button', () => {
    const onSelectTask = vi.fn();
    const { rerender } = render(
      <TaskLogsPanel
        tasks={sampleTasks}
        activeTaskId="task-00221"
        logs={sampleLogs}
        streamStatus="reconnecting"
        onSelectTask={onSelectTask}
      />
    );

    expect(screen.getByText('Reconnecting...')).toBeInTheDocument();

    rerender(
      <TaskLogsPanel
        tasks={sampleTasks}
        activeTaskId="task-00221"
        logs={sampleLogs}
        streamStatus="disconnected"
        onSelectTask={onSelectTask}
      />
    );

    expect(screen.getByText('Disconnected')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Reconnect' }));
    expect(onSelectTask).toHaveBeenCalledWith('task-00221');
  });

  it('renders component-first task hierarchy, human status badges, and concise labels', () => {
    const onSelectTask = vi.fn();
    const { rerender } = render(
      <TaskLogsPanel tasks={[]} activeTaskId="" logs={[]} onSelectTask={onSelectTask} />
    );

    expect(screen.getByText('No tasks yet')).toBeInTheDocument();
    expect(screen.getByText('Select a task')).toBeInTheDocument();

    rerender(
      <TaskLogsPanel
        tasks={[
          ...sampleTasks,
          {
            id: 'task-00222',
            node: 'Atlas',
            task_type: 'docker_rollback',
            target_type: 'docker',
            target_name: 'web',
            from_version: '2.0.0',
            to_version: '1.9.0',
            status: 'rolled_back',
          },
        ]}
        activeTaskId="task-00221"
        logs={sampleLogs}
        onSelectTask={onSelectTask}
      />
    );

    expect(screen.getByText('Output · task-00221')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Download' })).toHaveAttribute(
      'href',
      '/api/tasks/task-00221/download'
    );
    expect(screen.getByText('nginx-proxy')).toBeInTheDocument();
    expect(screen.getByText('Succeeded')).toBeInTheDocument();
    expect(screen.getByText('Axis · Update · task-00221')).toBeInTheDocument();
    expect(screen.getByText('latest → 2.17.1')).toBeInTheDocument();
    expect(screen.getByText('Rolled back')).toBeInTheDocument();
    expect(screen.getByText('Atlas · Roll back · task-00222')).toBeInTheDocument();
  });
});
