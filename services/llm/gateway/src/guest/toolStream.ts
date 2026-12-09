export const WEB_SEARCH_TOOL = {
  type: 'function' as const,
  function: {
    name: 'web_search',
    description:
      'Search the live web for current events, recent news, real-time facts, or information that may have changed since your training cutoff. Do not call for timeless knowledge, math, coding help, or casual conversation.',
    parameters: {
      type: 'object',
      properties: {
        query: {
          type: 'string',
          description: 'A concise search query (max 200 characters).',
        },
      },
      required: ['query'],
    },
  },
};

const MAX_TOOL_CALLS = 8;
const MAX_TOOL_NAME_LEN = 64;
const MAX_TOOL_ARGS_LEN = 2048;
const MAX_PARALLEL_SEARCHES = 3;

const TOOL_CALL_OPEN = '<tool_call>';
const TOOL_CALL_CLOSE = '</tool_call>';

export interface AccumulatedToolCall {
  id: string;
  name: string;
  arguments: string;
}

export interface UpstreamToolCallDelta {
  index?: unknown;
  id?: unknown;
  type?: unknown;
  function?: { name?: unknown; arguments?: unknown };
}

export interface UpstreamStreamChunk {
  choices?: Array<{
    delta?: {
      content?: string;
      reasoning_content?: string;
      tool_calls?: UpstreamToolCallDelta[];
    };
    finish_reason?: string | null;
  }>;
}

export class ToolCallAccumulator {
  private readonly calls = new Map<number, AccumulatedToolCall>();
  private nextSyntheticIndex = 1000;

  addDeltas(deltas: UpstreamToolCallDelta[]): void {
    for (const delta of deltas) {
      const index =
        typeof delta.index === 'number' && Number.isInteger(delta.index) && delta.index >= 0
          ? delta.index
          : 0;
      const existing = this.calls.get(index);
      if (!existing && this.calls.size >= MAX_TOOL_CALLS) {
        continue;
      }

      const id = existing?.id || (typeof delta.id === 'string' ? delta.id.slice(0, 128) : '');
      const nameChunk = typeof delta.function?.name === 'string' ? delta.function.name : '';
      const argsChunk =
        typeof delta.function?.arguments === 'string' ? delta.function.arguments : '';

      const baseName = existing?.name ?? '';
      const name =
        baseName.length < MAX_TOOL_NAME_LEN
          ? (baseName + nameChunk).slice(0, MAX_TOOL_NAME_LEN)
          : baseName;

      const baseArgs = existing?.arguments ?? '';
      const args =
        baseArgs.length < MAX_TOOL_ARGS_LEN
          ? (baseArgs + argsChunk).slice(0, MAX_TOOL_ARGS_LEN)
          : baseArgs;

      this.calls.set(index, { id, name, arguments: args });
    }
  }

  addParsedInlineCall(name: string, args: string): void {
    if (this.calls.size >= MAX_TOOL_CALLS) {
      return;
    }
    const idx = this.nextSyntheticIndex;
    this.nextSyntheticIndex += 1;
    this.calls.set(idx, {
      id: `call_inline_${idx}`,
      name: name.slice(0, MAX_TOOL_NAME_LEN),
      arguments: args.slice(0, MAX_TOOL_ARGS_LEN),
    });
  }

  hasAnyCall(): boolean {
    return this.calls.size > 0;
  }

  getWebSearchCalls(maxCalls = MAX_PARALLEL_SEARCHES): AccumulatedToolCall[] {
    const sorted = [...this.calls.entries()].sort((a, b) => a[0] - b[0]);
    const results: AccumulatedToolCall[] = [];
    for (const [, call] of sorted) {
      if (call.name === 'web_search') {
        const id = call.id.length > 0 ? call.id : `call_web_search_${results.length + 1}`;
        results.push({ id, name: call.name, arguments: call.arguments });
        if (results.length >= maxCalls) {
          break;
        }
      }
    }
    return results;
  }

  getFirstWebSearchCall(): AccumulatedToolCall | null {
    return this.getWebSearchCalls(1)[0] ?? null;
  }
}

/**
 * Parse the interior of a raw `<tool_call>...</tool_call>` block emitted inside
 * `delta.content` by models/servers that did not parse tool calls out-of-band.
 * Supports both JSON (`{"name":"web_search","arguments":{"query":"..."}}`) and
 * Qwen3 XML (`<function=web_search><parameter=query>...</parameter></function>`).
 */
export function parseInlineToolCallBlock(
  rawBlock: string
): { name: string; arguments: string } | null {
  const trimmed = rawBlock.trim();
  if (trimmed.length === 0) {
    return null;
  }

  // 1. JSON format: {"name": "web_search", "arguments": {"query": "..."}}
  if (trimmed.startsWith('{')) {
    try {
      const parsed: unknown = JSON.parse(trimmed);
      if (parsed !== null && typeof parsed === 'object' && 'name' in parsed) {
        const obj = parsed as { name?: unknown; arguments?: unknown };
        if (typeof obj.name === 'string' && obj.name.trim().length > 0) {
          const argsStr =
            typeof obj.arguments === 'string'
              ? obj.arguments
              : obj.arguments !== undefined
                ? JSON.stringify(obj.arguments)
                : '{}';
          return { name: obj.name.trim(), arguments: argsStr };
        }
      }
    } catch {
      // Fall through to XML parser
    }
  }

  // 2. Qwen3 XML format: <function=web_search><parameter=query>...</parameter></function>
  const fnMatch = /<function\s*=\s*([^\s>]+)\s*>([\s\S]*?)(?:<\/function>|$)/i.exec(trimmed);
  if (fnMatch?.[1]) {
    const name = fnMatch[1].trim();
    const body = fnMatch[2] ?? '';
    const params: Record<string, string> = {};
    const paramRegex = /<parameter\s*=\s*([^\s>]+)\s*>([\s\S]*?)<\/parameter>/gi;
    let match = paramRegex.exec(body);
    while (match !== null) {
      const key = match[1]?.trim();
      const val = (match[2] ?? '').trim();
      if (key) {
        params[key] = val;
      }
      match = paramRegex.exec(body);
    }
    return { name, arguments: JSON.stringify(params) };
  }

  return null;
}

/**
 * Streaming filter that strips `<tool_call>...</tool_call>` blocks (including
 * blocks split across SSE chunks) from visible assistant text so raw tool-call
 * XML/JSON never leaks to the user, while capturing each block for optional
 * Pass 1 tool execution.
 */
export class ToolCallStreamFilter {
  private inToolCall = false;
  private tagBuffer = '';
  private blockBuffer = '';

  push(raw: string): { visible: string; capturedBlocks: string[] } {
    let out = this.tagBuffer + raw;
    this.tagBuffer = '';
    let visible = '';
    const capturedBlocks: string[] = [];

    while (out.length > 0) {
      if (this.inToolCall) {
        const closeIdx = out.indexOf(TOOL_CALL_CLOSE);
        if (closeIdx === -1) {
          let hold = 0;
          const maxHold = Math.min(TOOL_CALL_CLOSE.length - 1, out.length);
          for (let l = maxHold; l >= 1; l -= 1) {
            if (out.endsWith(TOOL_CALL_CLOSE.slice(0, l))) {
              hold = l;
              break;
            }
          }
          const consumeLen = out.length - hold;
          if (this.blockBuffer.length < MAX_TOOL_ARGS_LEN * 2) {
            this.blockBuffer += out.slice(0, consumeLen);
          }
          this.tagBuffer = out.slice(consumeLen);
          out = '';
        } else {
          if (this.blockBuffer.length < MAX_TOOL_ARGS_LEN * 2) {
            this.blockBuffer += out.slice(0, closeIdx);
          }
          capturedBlocks.push(this.blockBuffer);
          this.blockBuffer = '';
          this.inToolCall = false;
          out = out.slice(closeIdx + TOOL_CALL_CLOSE.length);
        }
      } else {
        const openIdx = out.indexOf(TOOL_CALL_OPEN);
        if (openIdx === -1) {
          let hold = 0;
          const maxHold = Math.min(TOOL_CALL_OPEN.length - 1, out.length);
          for (let l = maxHold; l >= 1; l -= 1) {
            if (out.endsWith(TOOL_CALL_OPEN.slice(0, l))) {
              hold = l;
              break;
            }
          }
          const emitLen = out.length - hold;
          visible += out.slice(0, emitLen);
          this.tagBuffer = out.slice(emitLen);
          out = '';
        } else {
          visible += out.slice(0, openIdx);
          this.inToolCall = true;
          this.blockBuffer = '';
          out = out.slice(openIdx + TOOL_CALL_OPEN.length);
        }
      }
    }

    // Strip any stray orphaned closing tags if the model emitted one without an opening tag
    if (visible.includes(TOOL_CALL_CLOSE)) {
      visible = visible.split(TOOL_CALL_CLOSE).join('');
    }

    return { visible, capturedBlocks };
  }

  flush(): { visible: string; capturedBlocks: string[] } {
    const capturedBlocks: string[] = [];
    if (this.inToolCall) {
      const remaining = this.blockBuffer + this.tagBuffer;
      if (remaining.trim().length > 0) {
        capturedBlocks.push(remaining);
      }
      this.inToolCall = false;
      this.blockBuffer = '';
      this.tagBuffer = '';
      // Never leak an unclosed <tool_call> block to visible user output
      return { visible: '', capturedBlocks };
    }

    const pending = this.tagBuffer.split(TOOL_CALL_CLOSE).join('');
    this.tagBuffer = '';
    return { visible: pending, capturedBlocks };
  }
}

function stripControlChars(input: string): string {
  let out = '';
  for (let i = 0; i < input.length; i += 1) {
    const code = input.charCodeAt(i);
    if ((code >= 0x20 && code !== 0x7f) || code === 0x09 || code === 0x0a || code === 0x0d) {
      out += input[i];
    } else {
      out += ' ';
    }
  }
  return out;
}

export function extractWebSearchQuery(rawArgs: string, fallbackQuery: string): string {
  let query = fallbackQuery;
  try {
    const parsed: unknown = JSON.parse(rawArgs);
    if (
      parsed !== null &&
      typeof parsed === 'object' &&
      'query' in parsed &&
      typeof (parsed as { query: unknown }).query === 'string'
    ) {
      const candidate = stripControlChars((parsed as { query: string }).query).trim();
      if (candidate.length > 0) {
        query = candidate;
      }
    }
  } catch {
    // Malformed JSON arguments fall back to latest user message
  }
  return stripControlChars(query).replace(/\s+/g, ' ').trim().slice(0, 200);
}

export function buildAutoSearchSystemPrompt(nowMs: number): string {
  const date = new Date(nowMs).toISOString().slice(0, 10);
  return `Today is ${date}. You have access to a web_search tool for up-to-date or real-time web information. Call web_search only when live or recent information is needed; answer directly without searching for general knowledge, coding, math, or conversation.`;
}

export function buildFollowUpSystemPrompt(nowMs: number): string {
  const date = new Date(nowMs).toISOString().slice(0, 10);
  return `Today is ${date}. Answer the user's question directly using the provided information or your own knowledge. Do not output tool calls, function calls, or XML tags.`;
}
