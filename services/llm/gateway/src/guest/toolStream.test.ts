import { describe, expect, it } from 'vitest';
import {
  buildAutoSearchSystemPrompt,
  buildFollowUpSystemPrompt,
  extractWebSearchQuery,
  parseInlineToolCallBlock,
  ToolCallAccumulator,
  ToolCallStreamFilter,
} from './toolStream.js';

describe('ToolCallAccumulator', () => {
  it('concatenates chunked arguments, sorts by numeric index, and falls back to default call id', () => {
    const acc = new ToolCallAccumulator();
    acc.addDeltas([
      { index: 1, id: '', function: { name: 'web_search', arguments: '{"query":"second"}' } },
      { index: 0, id: 'call_0', function: { name: 'other_tool', arguments: '{}' } },
      { index: 1, function: { arguments: '' } },
    ]);

    expect(acc.hasAnyCall()).toBe(true);
    expect(acc.getFirstWebSearchCall()).toEqual({
      id: 'call_web_search_1',
      name: 'web_search',
      arguments: '{"query":"second"}',
    });
  });

  it('detects hallucinated non-web_search tool calls via hasAnyCall()', () => {
    const acc = new ToolCallAccumulator();
    acc.addDeltas([{ index: 0, id: 'call_x', function: { name: 'get_weather', arguments: '{}' } }]);

    expect(acc.hasAnyCall()).toBe(true);
    expect(acc.getFirstWebSearchCall()).toBeNull();
  });

  it('enforces call count, name length, and arguments length caps and ignores non-string fields', () => {
    const acc = new ToolCallAccumulator();
    for (let i = 0; i < 12; i += 1) {
      acc.addDeltas([
        {
          index: i,
          id: i as unknown as string,
          function: { name: 'x'.repeat(100), arguments: 'a'.repeat(3000) },
        },
      ]);
    }
    acc.addDeltas([{ index: 99, id: 'dropped', function: { name: 'web_search', arguments: '{}' } }]);

    // Call #99 must be ignored because MAX_TOOL_CALLS = 8 was already reached
    expect(acc.getFirstWebSearchCall()).toBeNull();
    expect(acc.hasAnyCall()).toBe(true);

    const bounded = new ToolCallAccumulator();
    bounded.addDeltas([
      { index: 0, id: 'id_1', function: { name: 'web_search', arguments: 'z'.repeat(5000) } },
    ]);
    expect(bounded.getFirstWebSearchCall()?.arguments.length).toBe(2048);
  });
});

describe('extractWebSearchQuery', () => {
  it('parses valid JSON query, strips control chars, and clamps to 200 chars', () => {
    expect(
      extractWebSearchQuery(JSON.stringify({ query: '  NAL\u0000  latest\tnews  ' }), 'fallback')
    ).toBe('NAL latest news');
    expect(extractWebSearchQuery(JSON.stringify({ query: 'a'.repeat(300) }), 'fallback')).toHaveLength(
      200
    );
  });

  it('falls back to latest user message on malformed JSON or empty query', () => {
    expect(extractWebSearchQuery('{broken json', 'Latest Linux kernel')).toBe('Latest Linux kernel');
    expect(extractWebSearchQuery(JSON.stringify({ query: '   ' }), 'Fallback query')).toBe(
      'Fallback query'
    );
  });
});

describe('system prompt builders', () => {
  it('includes ISO date and distinct Pass 1 vs Pass 2 tool instructions', () => {
    const ts = Date.UTC(2026, 11, 9, 7, 30, 0);
    expect(buildAutoSearchSystemPrompt(ts)).toContain('2026-12-09');
    expect(buildAutoSearchSystemPrompt(ts)).toContain('web_search');
    expect(buildFollowUpSystemPrompt(ts)).toContain('2026-12-09');
    expect(buildFollowUpSystemPrompt(ts)).toContain('Do not output tool calls');
  });
});

describe('parseInlineToolCallBlock & ToolCallStreamFilter', () => {
  it('parses both Qwen3 XML and JSON inline tool_call payloads', () => {
    expect(
      parseInlineToolCallBlock(
        '\n<function=web_search>\n<parameter=query>\nAnthropic news December 2026\n</parameter>\n</function>\n'
      )
    ).toEqual({
      name: 'web_search',
      arguments: JSON.stringify({ query: 'Anthropic news December 2026' }),
    });

    expect(
      parseInlineToolCallBlock('{"name":"web_search","arguments":{"query":"OpenAI news"}}')
    ).toEqual({
      name: 'web_search',
      arguments: JSON.stringify({ query: 'OpenAI news' }),
    });
  });

  it('strips chunk-split <tool_call> blocks and never leaks unclosed blocks', () => {
    const filter = new ToolCallStreamFilter();
    const chunks = [
      'Hello <to',
      'ol_call>\n<function=web_search>\n<parameter=query>Seoul</parameter>\n</function>\n</tool_',
      'call> world</tool_call>!<tool_call>unclosed',
    ];
    let visible = '';
    const captured: string[] = [];
    for (const c of chunks) {
      const res = filter.push(c);
      visible += res.visible;
      captured.push(...res.capturedBlocks);
    }
    const end = filter.flush();
    visible += end.visible;
    captured.push(...end.capturedBlocks);

    expect(visible).toBe('Hello  world!');
    expect(captured).toHaveLength(2);
    expect(captured[0]).toContain('<function=web_search>');
    expect(captured[1]).toBe('unclosed');
  });
});
