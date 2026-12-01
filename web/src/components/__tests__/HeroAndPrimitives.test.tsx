import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { Hero } from '../Hero';
import { NalLogo } from '../NalLogo';
import { SketchBox } from '../SketchBox';

describe('SketchBox, NalLogo, and Hero', () => {
  it('renders SketchBox children safely even with 0x0 layout dimensions', () => {
    render(
      <SketchBox seed={7}>
        <span>Notebook content</span>
      </SketchBox>
    );
    expect(screen.getByText('Notebook content')).toBeInTheDocument();
  });

  it('draws Rough.js SVG paths when SketchBox has non-zero dimensions', () => {
    const originalRect = HTMLElement.prototype.getBoundingClientRect;
    HTMLElement.prototype.getBoundingClientRect = () =>
      ({
        width: 160,
        height: 60,
        top: 0,
        left: 0,
        bottom: 60,
        right: 160,
        x: 0,
        y: 0,
        toJSON: () => ({}),
      }) as DOMRect;

    try {
      const { container } = render(
        <SketchBox seed={11} fill="#F5F5F7">
          <span>Sized box</span>
        </SketchBox>
      );
      const svg = container.querySelector('svg');
      expect(svg).toHaveAttribute('viewBox', '0 0 160 60');
      expect(svg?.querySelectorAll('path').length).toBeGreaterThanOrEqual(2);
    } finally {
      HTMLElement.prototype.getBoundingClientRect = originalRect;
    }
  });

  it('supports as="span" for valid HTML5 phrasing content inside buttons and links', () => {
    const { container } = render(
      <button type="button">
        <SketchBox as="span" seed={9}>
          <span>Inline pill</span>
        </SketchBox>
      </button>
    );
    expect(container.querySelector('button div')).toBeNull();
    expect(screen.getByText('Inline pill')).toBeInTheDocument();
  });

  it('links hand-drawn NalLogo to nal.jaewook.dev using valid phrasing content', () => {
    const { container } = render(<NalLogo />);
    const link = screen.getByRole('link', { name: /NAL — Network Attached Laboratory/i });
    expect(link).toHaveAttribute('href', 'https://nal.jaewook.dev');
    expect(container.querySelector('a div')).toBeNull();
  });

  it('renders Hero with Network Attached Laboratory title, GitHub link, architecture CTA, and zero sign-in controls', () => {
    render(<Hero />);
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(/Network Attached/i);
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(/Laboratory\./i);
    const ghLinks = screen.getAllByRole('link', { name: /GitHub/i });
    expect(ghLinks.length).toBeGreaterThanOrEqual(1);
    for (const gh of ghLinks) {
      expect(gh).toHaveAttribute('href', 'https://github.com/Jaewoook/NAL');
    }
    expect(screen.getByRole('link', { name: /Explore Architecture/i })).toHaveAttribute(
      'href',
      '#architecture'
    );
    expect(screen.queryByText(/sign in|login|request access/i)).not.toBeInTheDocument();
  });
});
