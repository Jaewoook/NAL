import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { App } from '../App';

describe('NAL App integration', () => {
  it('renders all 4 hardware cards and focuses Atlas in the diagram without breaking on Aegis', () => {
    render(<App />);
    expect(screen.getByText(/Apple Mac Studio \(Atlas\)/i)).toBeInTheDocument();
    expect(screen.getByText('8GB ECC')).toBeInTheDocument();
    expect(screen.getByText(/Raspberry Pi 3B\+ \(Aegis\)/i)).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: /Inspect Atlas in architecture/i }));
    expect(screen.getByTestId('field-note-inspector')).toHaveTextContent(/Atlas/i);
    expect(document.activeElement).toBe(document.getElementById('architecture-heading'));

    // Aegis has no diagram node button and does not corrupt diagram selection
    expect(screen.queryByRole('button', { name: /Inspect Aegis/i })).not.toBeInTheDocument();
    expect(screen.getByTestId('field-note-inspector')).toHaveTextContent(/Atlas/i);
  });

  it('renders public Lab Services with external links and zero Homebrew copy snippets or status probes', () => {
    render(<App />);
    const brewLink = screen.getByRole('link', { name: /Visit Tap — Homebrew NAL Tap/i });
    expect(brewLink).toHaveAttribute('href', 'https://homebrew-nal.jaewook.dev');
    expect(brewLink).toHaveAttribute('rel', expect.stringContaining('noopener'));

    const drawLink = screen.getByRole('link', { name: /Open Docs — DRAW/i });
    expect(drawLink).toHaveAttribute('href', 'https://draw-docs.jaewook.dev');
    expect(drawLink).toHaveAttribute('rel', expect.stringContaining('noopener'));
    expect(screen.getByText(/Drawing Read Analysis Write/i)).toBeInTheDocument();

    expect(screen.queryByRole('button', { name: /copy/i })).not.toBeInTheDocument();
    expect(screen.queryByText(/all systems operational|live status/i)).not.toBeInTheDocument();
  });

  it('places global footer landmark outside main for valid ARIA structure', () => {
    const { container } = render(<App />);
    const footer = container.querySelector('footer');
    const main = container.querySelector('main');
    expect(footer).not.toBeNull();
    expect(main).not.toBeNull();
    expect(main?.contains(footer)).toBe(false);
  });

  it('respects prefers-reduced-motion when scrolling from HardwareSection to architecture', () => {
    const scrollIntoView = vi.fn();
    const originalMatchMedia = window.matchMedia;
    window.matchMedia = vi.fn().mockImplementation((query: string) => ({
      matches: query === '(prefers-reduced-motion: reduce)',
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    }));

    try {
      render(<App />);
      const arch = document.getElementById('architecture');
      expect(arch).not.toBeNull();
      if (arch) {
        arch.scrollIntoView = scrollIntoView;
      }

      fireEvent.click(screen.getByRole('button', { name: /Inspect Atlas in architecture/i }));
      expect(scrollIntoView).toHaveBeenCalledWith({ behavior: 'auto', block: 'start' });
    } finally {
      window.matchMedia = originalMatchMedia;
    }
  });
});
