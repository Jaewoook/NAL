import { Check, Copy, Globe, Sparkles } from 'lucide-react';
import { isValidElement, type ReactNode, useState } from 'react';
import ReactMarkdown from 'react-markdown';
import rehypeSanitize from 'rehype-sanitize';
import remarkGfm from 'remark-gfm';
import type { ChatMessage, SearchSource } from '../types';

export interface MessageListProps {
  messages: ChatMessage[];
  isStreaming: boolean;
}

function safeHref(href: string | undefined): string {
  if (!href) {
    return '#';
  }
  const trimmed = href.trim();
  if (trimmed.startsWith('#') && trimmed.length > 1) {
    return trimmed;
  }
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol === 'http:' || parsed.protocol === 'https:') {
      return parsed.toString();
    }
    return '#';
  } catch {
    return '#';
  }
}

function CodeBlock({ children, className }: { children: ReactNode; className: string }) {
  const [copied, setCopied] = useState(false);
  const language = className ? className.replace('language-', '') : '';

  const rawText = Array.isArray(children)
    ? children.map((c) => (typeof c === 'string' ? c : '')).join('')
    : typeof children === 'string'
      ? children
      : '';

  const handleCopy = () => {
    const text = rawText.replace(/\n$/, '');
    void navigator.clipboard?.writeText(text).then(() => {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 2000);
    });
  };

  return (
    <div className="group relative my-3 overflow-hidden rounded-lg border border-zinc-200 bg-zinc-50 dark:border-zinc-800 dark:bg-zinc-900">
      {language.length > 0 && (
        <div className="border-b border-zinc-200 bg-zinc-100/60 px-4 py-1.5 text-xs tracking-wide text-zinc-500 uppercase dark:border-zinc-800 dark:bg-zinc-900/60 dark:text-zinc-400">
          {language}
        </div>
      )}
      <button
        type="button"
        onClick={handleCopy}
        className="absolute top-2 right-2 z-10 rounded-md bg-zinc-200/80 p-1.5 text-zinc-600 opacity-0 transition-opacity group-hover:opacity-100 focus-visible:opacity-100 hover:text-zinc-900 dark:bg-zinc-800/80 dark:text-zinc-300 dark:hover:text-zinc-100"
        aria-label="Copy code"
      >
        {copied ? (
          <Check className="h-3.5 w-3.5 text-emerald-600 dark:text-emerald-400" />
        ) : (
          <Copy className="h-3.5 w-3.5" />
        )}
      </button>
      <pre className="overflow-x-auto p-4 text-sm text-zinc-800 dark:text-zinc-200">
        <code>{rawText}</code>
      </pre>
    </div>
  );
}

export function SafeMarkdown({ content }: { content: string }) {
  return (
    <div className="space-y-2 text-sm leading-relaxed text-zinc-800 dark:text-zinc-200">
      <ReactMarkdown
        remarkPlugins={[remarkGfm]}
        rehypePlugins={[rehypeSanitize]}
        components={{
          a: ({ href, children }) => {
            const resolved = safeHref(href);
            if (resolved.startsWith('#') && resolved.length > 1) {
              return (
                <a
                  href={resolved}
                  className="break-words text-violet-600 hover:underline dark:text-violet-400"
                >
                  {children}
                </a>
              );
            }
            return (
              <a
                href={resolved}
                target="_blank"
                rel="noopener noreferrer"
                className="break-words text-violet-600 hover:underline dark:text-violet-400"
              >
                {children}
              </a>
            );
          },
          img: () => null,
          pre: ({ children }) => {
            if (isValidElement<{ className?: string; children?: ReactNode }>(children)) {
              return (
                <CodeBlock className={children.props.className ?? ''}>
                  {children.props.children}
                </CodeBlock>
              );
            }
            return <CodeBlock className="">{children}</CodeBlock>;
          },
          code: ({ children }) => (
            <code className="rounded bg-zinc-100 px-1.5 py-0.5 text-[0.85em] text-zinc-800 dark:bg-zinc-800 dark:text-zinc-200">
              {children}
            </code>
          ),
        }}
      >
        {content}
      </ReactMarkdown>
    </div>
  );
}

function SourceChip({ source }: { source: SearchSource }) {
  const href = safeHref(source.url);
  const label = source.title.length > 0 ? source.title : href;
  return (
    <a
      href={href}
      target="_blank"
      rel="noopener noreferrer"
      className="inline-flex max-w-[220px] items-center gap-1 truncate rounded-full border border-zinc-200 bg-zinc-50 px-2 py-0.5 text-xs text-zinc-600 transition-colors hover:bg-zinc-100 hover:text-zinc-900 dark:border-zinc-700 dark:bg-zinc-800/60 dark:text-zinc-300 dark:hover:bg-zinc-800 dark:hover:text-zinc-100"
    >
      <Globe className="h-3 w-3 shrink-0 text-violet-500 dark:text-violet-400" />
      <span className="truncate">{label}</span>
    </a>
  );
}

function AssistantMessage({
  msg,
  streamingIndicator,
}: {
  msg: ChatMessage;
  streamingIndicator: boolean;
}) {
  const thinking = msg.thinking ?? '';
  const sources = msg.sources ?? [];

  return (
    <div className="space-y-2 py-5">
      {thinking.length > 0 && (
        <details className="group mb-2 rounded-lg border border-zinc-200 bg-zinc-50/60 px-3 py-2 dark:border-zinc-800 dark:bg-zinc-900/40">
          <summary className="flex cursor-pointer list-none items-center gap-2 text-xs font-medium text-zinc-500 select-none dark:text-zinc-400">
            <Sparkles className="h-3.5 w-3.5 text-zinc-400" />
            <span>Thinking</span>
          </summary>
          <div className="mt-2 whitespace-pre-wrap text-xs leading-relaxed text-zinc-600 dark:text-zinc-400">
            {thinking}
          </div>
        </details>
      )}
      {msg.content.length > 0 && <SafeMarkdown content={msg.content} />}
      {msg.generatedImageUrl && (
        <div className="mt-2">
          <img
            src={msg.generatedImageUrl}
            alt="Generated result"
            className="max-w-full rounded-lg border border-zinc-200 dark:border-zinc-800"
          />
        </div>
      )}
      {sources.length > 0 && (
        <div className="flex flex-wrap gap-1.5 pt-2">
          <span className="mr-1 self-center text-xs text-zinc-500 dark:text-zinc-400">
            Sources:
          </span>
          {sources.map((s) => (
            <SourceChip key={s.url} source={s} />
          ))}
        </div>
      )}
      {streamingIndicator && (
        <div className="flex items-center gap-1.5 pt-1 text-sm text-zinc-400 dark:text-zinc-500">
          <span className="h-1.5 w-1.5 animate-pulse rounded-full bg-violet-500" />
          <span className="h-1.5 w-1.5 animate-pulse rounded-full bg-violet-500 [animation-delay:0.15s]" />
          <span className="h-1.5 w-1.5 animate-pulse rounded-full bg-violet-500 [animation-delay:0.3s]" />
        </div>
      )}
    </div>
  );
}

function UserMessage({ msg }: { msg: ChatMessage }) {
  return (
    <div className="flex justify-end py-4">
      <div className="flex max-w-[85%] flex-col items-end gap-2">
        {msg.imagePreviewUrl && (
          <img
            src={msg.imagePreviewUrl}
            alt="Attached upload"
            className="h-24 w-24 rounded-lg border border-zinc-200 object-cover dark:border-zinc-700"
          />
        )}
        <div className="rounded-2xl rounded-tr-sm bg-violet-600 px-4 py-2.5 text-white shadow-sm dark:bg-violet-500">
          <p className="whitespace-pre-wrap text-sm leading-relaxed">{msg.content}</p>
        </div>
      </div>
    </div>
  );
}

export function MessageList({ messages, isStreaming }: MessageListProps) {
  if (messages.length === 0) {
    return (
      <div className="flex h-full flex-col items-center justify-center gap-4 px-6 py-16 text-center">
        <div className="flex h-16 w-16 items-center justify-center rounded-2xl border border-violet-200 bg-violet-600/10 dark:border-violet-800 dark:bg-violet-400/10">
          <Sparkles className="h-8 w-8 text-violet-600 dark:text-violet-400" />
        </div>
        <h1 className="text-3xl font-bold tracking-tight text-zinc-900 dark:text-zinc-50">
          Atlas AI
        </h1>
        <p className="max-w-sm text-sm leading-relaxed text-zinc-500 dark:text-zinc-400">
          Try local Atlas models as a guest. Chats stay in your browser only and clear when you
          close this tab.
        </p>
      </div>
    );
  }

  const lastId = messages[messages.length - 1]?.id;

  return (
    <div className="mx-auto max-w-3xl divide-y divide-zinc-100 px-4 py-6 dark:divide-zinc-800/60">
      {messages.map((msg) =>
        msg.role === 'user' ? (
          <UserMessage key={msg.id} msg={msg} />
        ) : (
          <AssistantMessage
            key={msg.id}
            msg={msg}
            streamingIndicator={isStreaming && msg.id === lastId}
          />
        )
      )}
    </div>
  );
}
