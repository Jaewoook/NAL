import { render } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { SafeMarkdown } from '../components/MessageList';

describe('SafeMarkdown XSS & link hardening', () => {
  it('strips raw script tags, img onerror handlers, and javascript: links', () => {
    const hostile = [
      'Hello <script>alert(1)</script> world',
      '<img src="x" onerror="alert(2)" />',
      '![same-origin-trigger](/oauth/oidc/login)',
      '[bad link](javascript:alert(3))',
      '[good link](https://jaewook.dev/docs)',
      '[footnote](#user-content-fn-1)',
      '```\nplain fenced code\n```',
    ].join('\n\n');

    const { container } = render(<SafeMarkdown content={hostile} />);

    expect(container.querySelectorAll('script')).toHaveLength(0);
    // Markdown <img> elements are blocked entirely to prevent same-origin GET triggers
    expect(container.querySelectorAll('img')).toHaveLength(0);
    // Plain language-less fenced code block renders inside <pre> with copy button
    expect(container.querySelector('pre')?.textContent).toContain('plain fenced code');

    const links = Array.from(container.querySelectorAll('a'));
    for (const link of links) {
      expect(link.getAttribute('href') ?? '').not.toMatch(/^javascript:/i);
      if (link.getAttribute('target') === '_blank') {
        expect(link.getAttribute('rel')).toContain('noopener');
        expect(link.getAttribute('rel')).toContain('noreferrer');
      }
    }

    const goodLink = links.find((a) => a.textContent === 'good link');
    expect(goodLink?.getAttribute('href')).toBe('https://jaewook.dev/docs');

    const footnoteLink = links.find((a) => a.textContent === 'footnote');
    expect(footnoteLink?.getAttribute('href')).toBe('#user-content-fn-1');
    expect(footnoteLink?.getAttribute('target')).toBeNull();
  });

  it('wraps GFM tables and code blocks in keyboard-scrollable regions for small viewports', () => {
    const md = [
      '| Column A | Column B | Column C |',
      '| --- | --- | --- |',
      '| Value 1 | Value 2 | Value 3 |',
      '',
      '```ts',
      'const greeting = "hello world";',
      '```',
    ].join('\n');

    const { container } = render(<SafeMarkdown content={md} />);

    const tableRegion = container.querySelector('section[aria-label="Scrollable data table"]');
    expect(tableRegion).not.toBeNull();
    expect(tableRegion?.getAttribute('tabindex')).toBe('0');
    expect(tableRegion?.querySelector('table')).not.toBeNull();

    const codeRegion = container.querySelector('section[aria-label="ts code snippet"]');
    expect(codeRegion).not.toBeNull();
    expect(codeRegion?.getAttribute('tabindex')).toBe('0');
    expect(codeRegion?.querySelector('pre')).not.toBeNull();
  });
});
